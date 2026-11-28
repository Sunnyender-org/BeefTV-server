package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type fakeVideoUpstream struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
	fail     map[int]int // request ordinal (1-based) -> HTTP status
}

func newFakeVideoUpstream(t *testing.T) *fakeVideoUpstream {
	t.Helper()
	upstream := &fakeVideoUpstream{fail: map[int]int{}}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upstream.mu.Lock()
		upstream.requests = append(upstream.requests, string(body))
		ordinal := len(upstream.requests)
		status := upstream.fail[ordinal]
		upstream.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"provider refused this item"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"cgt-fake-%d"}`, ordinal)))
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (f *fakeVideoUpstream) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func setupVideoBatchDispatchDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedis, previousConsume := common.RedisEnabled, common.LogConsumeEnabled
	common.RedisEnabled = false
	common.LogConsumeEnabled = true
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	service.InitHttpClient()
	// One position at a time keeps the in-memory SQLite writer from deadlocking
	// itself; the dispatcher's own SQLite guard does the same in production.
	t.Setenv("VIDEO_BATCH_DISPATCH_CONCURRENCY", "1")
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.Log{},
		&model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.VideoSubmitPlan{},
		&model.VideoQuotaProjection{}, &model.QuotaData{},
	))
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled, common.LogConsumeEnabled = previousRedis, previousConsume
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "batch-owner", Quota: 5000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "video-token", Key: "sk-batch-test", Status: common.TokenStatusEnabled, Group: "seedance", SiteScope: "domestic", RemainQuota: 5000}).Error)
	return db
}

// acceptedVideoBatch claims one submission and reserves a batch of `count`
// videos the way the relay does, with a fake provider behind the channel.
func acceptedVideoBatch(t *testing.T, upstream *fakeVideoUpstream, count int, perVideoQuota int) (*model.VideoBatch, []model.VideoBatchItem, []model.Task) {
	t.Helper()
	db := model.DB
	baseURL := upstream.server.URL
	require.NoError(t, db.Create(&model.Channel{
		Id: 343, Type: 54, Name: "fake-whatstoken", Key: "sk-provider-key", Status: 1,
		BaseURL: &baseURL, Models: "seedance-2.0-fast", Group: "seedance",
	}).Error)

	ctx := context.Background()
	submission := &model.VideoSubmission{ID: "sub-batch-e2e", RequestHash: "hash", UserID: 1, TokenID: 2, Market: "domestic", PublicTaskID: "task-primary"}
	won, err := model.ClaimVideoSubmission(ctx, submission)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, model.AdmitVideoBatchSubmission(ctx, submission, 343, count, 0, 0))

	tasks := make([]*model.Task, 0, count)
	items := make([]model.VideoBatchItem, 0, count)
	for i := 0; i < count; i++ {
		public := fmt.Sprintf("task-batch-%d", i)
		if i == 0 {
			public = submission.PublicTaskID
		}
		tasks = append(tasks, &model.Task{
			TaskID: public, Platform: "54", UserId: 1, ChannelId: 343, Quota: perVideoQuota,
			SubmitTime: time.Now().Unix(), Progress: "0%",
			Properties: model.Properties{OriginModelName: "seedance-2.0-fast", UpstreamModelName: "seedance-2.0-fast"},
			PrivateData: model.TaskPrivateData{
				TokenId: 2, WalletMarket: "domestic",
				BillingContext: &model.TaskBillingContext{PricebookID: "VideoModelCatalog", PricingVersion: "v1", BillingCurrency: "CNY", ModelRatio: 15.19, GroupRatio: 1, OtherRatios: map[string]float64{"seconds": 4}, OriginModelName: "seedance-2.0-fast"},
			},
		})
		items = append(items, model.VideoBatchItem{ItemIndex: i, PublicTaskID: public})
	}
	batch := &model.VideoBatch{
		ID: model.GenerateVideoBatchID(), SubmissionID: submission.ID, RequestedCount: count,
		ChannelID: 343, Platform: "54", RoutingGroup: "seedance", ModelName: "seedance-2.0-fast",
		Payload: []byte(`{"model":"seedance-2.0-fast","prompt":"cube","seconds":4,"resolution":"720p"}`),
	}
	require.NoError(t, model.ReserveVideoBatch(ctx, submission.ID, batch, tasks, items, "wallet_only", ""))
	stored, storedItems, err := model.GetVideoBatchBySubmission(ctx, submission.ID)
	require.NoError(t, err)
	storedTasks := make([]model.Task, 0, count)
	for _, item := range storedItems {
		var task model.Task
		require.NoError(t, db.First(&task, item.TaskID).Error)
		storedTasks = append(storedTasks, task)
	}
	return stored, storedItems, storedTasks
}

// The P2 gate: a batch of two is accepted, then both positions reach the provider
// on their own request, and the stored receipt reflects per-position state.
func TestDispatchVideoBatchSendsEveryPositionOnce(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, items, tasks := acceptedVideoBatch(t, upstream, 2, 100)

	// Acceptance already paid for both videos and touched no provider.
	require.Empty(t, upstream.calls())
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.Equal(t, 4800, user.Quota)

	DispatchVideoBatch(context.Background(), batch.ID)

	calls := upstream.calls()
	require.Len(t, calls, 2, "one provider call per position")
	require.Equal(t, calls[0], calls[1], "every position sends the same frozen payload")
	require.Contains(t, calls[0], `"prompt":"cube"`)

	// Positions are independent: which one is sent first is not part of the
	// contract, but both must be accepted exactly once.
	upstreamIDs := map[string]bool{}
	for _, item := range items {
		var stored model.VideoBatchItem
		require.NoError(t, model.DB.First(&stored, item.ID).Error)
		require.NotZero(t, stored.DispatchedAt, "the dispatch fence is persisted")
		require.NotZero(t, stored.AcceptedAt, "acceptance is recorded on the position")
		var task model.Task
		require.NoError(t, model.DB.First(&task, item.TaskID).Error)
		require.Equal(t, model.TaskStatusNotStart, task.Status)
		require.NotEmpty(t, task.PrivateData.UpstreamTaskID)
		upstreamIDs[task.PrivateData.UpstreamTaskID] = true
	}
	require.Equal(t, map[string]bool{"cgt-fake-1": true, "cgt-fake-2": true}, upstreamIDs, "each position accepted its own provider task")

	receipt, err := service.VideoBatchReceiptFor(context.Background(), batch, items)
	require.NoError(t, err)
	require.Equal(t, "processing", receipt.Status)
	require.Len(t, receipt.Items, 2)
	for _, entry := range receipt.Items {
		require.Equal(t, "pending", entry.Status, "accepted but not generating yet")
	}

	// A second pass sends nothing: the fence and the accepted state both hold.
	DispatchVideoBatch(context.Background(), batch.ID)
	require.Len(t, upstream.calls(), 2)

	require.Len(t, tasks, 2)
}

// One refused position refunds only itself: its sibling keeps its reservation,
// its provider call and its own money.
func TestDispatchVideoBatchRefundsOnlyTheRefusedPosition(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	upstream.fail[1] = http.StatusBadRequest
	batch, items, _ := acceptedVideoBatch(t, upstream, 2, 100)

	DispatchVideoBatch(context.Background(), batch.ID)

	require.Len(t, upstream.calls(), 2, "the sibling is still sent")

	failed, accepted := 0, 0
	for _, item := range items {
		var task model.Task
		require.NoError(t, model.DB.First(&task, item.TaskID).Error)
		switch task.Status {
		case model.TaskStatusFailure:
			failed++
		case model.TaskStatusNotStart:
			accepted++
		}
	}
	require.Equal(t, 1, failed, "exactly the refused position fails")
	require.Equal(t, 1, accepted, "the sibling keeps its reservation and its provider task")

	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.Equal(t, 4900, user.Quota, "only the refused position is refunded")

	receipt, err := service.VideoBatchReceiptFor(context.Background(), batch, items)
	require.NoError(t, err)
	require.Equal(t, "processing", receipt.Status)
	statuses := []string{receipt.Items[0].Status, receipt.Items[1].Status}
	require.ElementsMatch(t, []string{"failed", "pending"}, statuses)
	for _, entry := range receipt.Items {
		if entry.Status == "failed" {
			require.NotNil(t, entry.Error, "a failed position explains itself")
		}
	}
}

// A crash between acceptance and dispatch must not double-charge, double-send or
// guess. A position already handed to the provider becomes reconcilable and keeps
// its money; a position that never left is fenced and refunded. Neither is sent
// again by the recovery pass.
func TestVideoBatchRecoverySeparatesSentFromUnsentPositions(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, items, tasks := acceptedVideoBatch(t, upstream, 2, 100)

	stale := time.Now().Add(-time.Hour).Unix()
	sent := tasks[0]
	sent.PrivateData.VideoDispatchStarted = true
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", sent.ID).
		Updates(map[string]any{"private_data": sent.PrivateData, "submit_time": stale}).Error)
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", tasks[1].ID).
		Update("submit_time", stale).Error)

	require.NoError(t, service.RecoverVideoSubmissions(context.Background()))
	require.Empty(t, upstream.calls(), "recovery never calls the provider")

	var recoveredSent, recoveredUnsent model.Task
	require.NoError(t, model.DB.First(&recoveredSent, sent.ID).Error)
	require.NoError(t, model.DB.First(&recoveredUnsent, tasks[1].ID).Error)
	require.Equal(t, model.TaskStatusReconciling, recoveredSent.Status, "an unknown provider answer keeps its reservation")
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), recoveredUnsent.Status, "a position that never left is refunded")

	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.Equal(t, 4900, user.Quota, "only the position that never reached the provider is refunded")

	// Nothing is claimable afterwards: one position waits for reconciliation and
	// the other is terminal.
	claims, err := model.ClaimVideoBatchItems(context.Background(), batch.ID, 8)
	require.NoError(t, err)
	require.Empty(t, claims)

	receipt, err := service.VideoBatchReceiptFor(context.Background(), batch, items)
	require.NoError(t, err)
	require.Equal(t, "needs_attention", receipt.Status)
	statuses := []string{receipt.Items[0].Status, receipt.Items[1].Status}
	require.ElementsMatch(t, []string{"reconciling", "failed"}, statuses)
}

// Rolling back means switching new batches off, never abandoning accepted ones:
// an already-accepted batch keeps dispatching, reading and settling while the
// switch is off. Only a new multi-video request is refused.
func TestAcceptedVideoBatchSurvivesTheFeatureSwitch(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, items, _ := acceptedVideoBatch(t, upstream, 2, 100)

	t.Setenv("VIDEO_BATCH_ENABLED", "false")
	require.False(t, VideoBatchEnabled())

	DispatchVideoBatch(context.Background(), batch.ID)
	require.Len(t, upstream.calls(), 2, "the switch stops new acceptance, not an accepted batch")

	receipt, err := service.VideoBatchReceiptFor(context.Background(), batch, items)
	require.NoError(t, err)
	require.Equal(t, batch.ID, receipt.BatchID)
	require.Len(t, receipt.Items, 2)
}

// A04: when every position is refused, the batch ends fully failed and the net
// charge is zero — each position refunds its own share exactly once.
func TestDispatchVideoBatchAllPositionsRefusedRefundsEverything(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	upstream.fail[1] = http.StatusBadRequest
	upstream.fail[2] = http.StatusBadRequest
	batch, items, _ := acceptedVideoBatch(t, upstream, 2, 100)

	DispatchVideoBatch(context.Background(), batch.ID)

	require.Len(t, upstream.calls(), 2)
	for _, item := range items {
		var task model.Task
		require.NoError(t, model.DB.First(&task, item.TaskID).Error)
		require.Equal(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
		require.NotZero(t, task.FinishTime)
	}
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota, "a fully refused batch costs nothing")

	receipt, err := service.VideoBatchReceiptFor(context.Background(), batch, items)
	require.NoError(t, err)
	require.Equal(t, "failed", receipt.Status)
	require.Equal(t, 2, receipt.FailedCount)
	require.Zero(t, receipt.CompletedCount)
	for _, entry := range receipt.Items {
		require.Equal(t, "failed", entry.Status)
		require.NotNil(t, entry.Error)
	}
}

// A09 for batches: the provider answered, but recording that acceptance failed.
// The position must keep the provider's identity and its money, and wait for
// reconciliation instead of being refunded and silently replaced.
func TestVideoBatchPositionKeepsProviderEvidenceWhenAcceptanceFails(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, items, _ := acceptedVideoBatch(t, upstream, 1, 100)

	callback := "test:video-batch-acceptance-write-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "video_batch_items" {
			return
		}
		// Only the acceptance write fails: the dispatch fence before it must still
		// be persisted, otherwise the provider would never be called at all.
		if dest, ok := tx.Statement.Dest.(map[string]interface{}); ok {
			if _, isAcceptance := dest["accepted_at"]; isAcceptance {
				tx.AddError(errors.New("injected batch acceptance write failure"))
			}
		}
	}))
	DispatchVideoBatch(context.Background(), batch.ID)
	require.NoError(t, model.DB.Callback().Update().Remove(callback))

	require.Len(t, upstream.calls(), 1, "the provider was called exactly once")
	var task model.Task
	require.NoError(t, model.DB.First(&task, items[0].TaskID).Error)
	require.Equal(t, model.TaskStatusReconciling, task.Status, "an unrecorded acceptance is unknown, not failed")
	require.Equal(t, "cgt-fake-1", task.PrivateData.UpstreamTaskID, "the provider's identity survives for reconciliation")

	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.Equal(t, 4900, user.Quota, "an unknown acceptance keeps the reservation")

	// Reconciliation is the only way forward: the position is not claimable again.
	claims, err := model.ClaimVideoBatchItems(context.Background(), batch.ID, 8)
	require.NoError(t, err)
	require.Empty(t, claims)
}

// P2's "readable and accountable" gate: once the poller settles a position, the
// batch receipt shows the finished video and that position's own money — each
// position refunds or charges its own share, and the batch completes when the
// last position does.
func TestVideoBatchReceiptShowsSettledPositionsAndPerPositionMoney(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	batch, items, _ := acceptedVideoBatch(t, upstream, 2, 100)
	DispatchVideoBatch(context.Background(), batch.ID)
	require.Len(t, upstream.calls(), 2)

	ctx := context.Background()
	// The poller's terminal transition, once per position: the first video costs
	// 80 of its 100 reservation, the second keeps its full reservation.
	for i, item := range items {
		var task model.Task
		require.NoError(t, model.DB.First(&task, item.TaskID).Error)
		actual := 100
		if i == 0 {
			actual = 80
		}
		// The poller marks the terminal status first, then settles against the
		// status it came from.
		from := task.Status
		task.Status = model.TaskStatus(model.TaskStatusSuccess)
		task.FinishTime = time.Now().Unix()
		won, err := service.FinalizeTaskBilling(ctx, &task, from, actual, "provider reported success")
		require.NoError(t, err)
		require.True(t, won)
	}

	receipt, err := service.VideoBatchReceiptFor(ctx, batch, items)
	require.NoError(t, err)
	require.Equal(t, "completed", receipt.Status)
	require.Equal(t, 2, receipt.CompletedCount)
	require.Zero(t, receipt.FailedCount)
	for _, entry := range receipt.Items {
		require.Equal(t, "completed", entry.Status)
		require.NotNil(t, entry.VideoURL, "a finished position is readable")
		require.NotNil(t, entry.Usage)
	}
	// Position 0 cost 80 of its 100 reservation, position 1 its full 100: the
	// wallet ends at 5000 - 180, and each position reports its own number.
	require.Equal(t, 80, receipt.Items[0].Usage.ChargedQuota)
	require.Equal(t, 100, receipt.Items[1].Usage.ChargedQuota)
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.Equal(t, 4820, user.Quota, "each position settles only its own share")
}

// A batch freezes one upstream body for every position, but each position is a
// separate provider task: replaying position 0's signed callback URL would make
// the provider call back with the wrong identity, and the fence would refuse the
// real one — stranding the position this recovery path exists to save.
func TestDispatchVideoBatchPointsEachPositionAtItsOwnCallback(t *testing.T) {
	setupVideoBatchDispatchDB(t)
	upstream := newFakeVideoUpstream(t)
	restoreKey := service.SetVideoCallbackSigningKeyForTest("batch-callback-test-key")
	t.Cleanup(restoreKey)
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.example.test")

	batch, items, _ := acceptedVideoBatch(t, upstream, 2, 100)
	DispatchVideoBatch(context.Background(), batch.ID)

	calls := upstream.calls()
	require.Len(t, calls, 2, "one provider call per position")
	require.NotEqual(t, calls[0], calls[1], "the frozen body is re-pointed per position")

	for index, item := range items {
		var task model.Task
		require.NoError(t, model.DB.First(&task, item.TaskID).Error)
		own := service.VideoCallbackURL(task.TaskID)
		require.NotEmpty(t, own)
		matches := 0
		for _, call := range calls {
			if strings.Contains(call, own) {
				matches++
			}
		}
		require.Equal(t, 1, matches, "position %d carries exactly its own callback URL", index)
	}

	// Only the callback URL may differ; the rest of the frozen body is shared.
	for _, call := range calls {
		require.Contains(t, call, `"prompt":"cube"`)
	}
}
