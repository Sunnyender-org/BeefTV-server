package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The three OpenAI-compatible create aliases all carry the batch contract.
var videoBatchCreateAliases = []string{"/v1/videos", "/v1/videos/generations", "/v1/video/generations"}

func submitPath(t *testing.T, url, key, body string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	payload, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp, payload
}

// P2 gate at the HTTP boundary: one POST asking for two videos persists its
// batch, positions and reservations before provider calls, then sends asynchronously.
// replaying the same Idempotency-Key returns that same receipt without a second
// batch or a second provider call.
func TestVideoBatchHTTPAcceptanceReceiptAndReplay(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_BATCH_ENABLED", "true")
	t.Setenv("VIDEO_BATCH_DISPATCH_CONCURRENCY", "1")
	db := setupArtifactControllerTestDB(t)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	oldLog, oldRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB = db
	common.RedisEnabled = false
	t.Cleanup(func() { model.LOG_DB = oldLog; common.RedisEnabled = oldRedis })
	require.NoError(t, db.AutoMigrate(
		&model.Log{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoBatch{}, &model.VideoBatchItem{},
		&model.Token{}, &model.Channel{}, &model.UserWallet{}, &model.VideoQuotaProjection{}, &model.QuotaData{},
	))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	token := model.Token{Id: 1, UserId: 1, Key: "synthetic-batch-http-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}
	require.NoError(t, db.Create(&token).Error)

	var calls atomic.Int32
	type acceptanceSnapshot struct {
		batch model.VideoBatch
		items []model.VideoBatchItem
		tasks []model.Task
		quota int
		err   error
	}
	var snapshots []acceptanceSnapshot
	var snapshotsMu sync.Mutex
	originalDispatcher := service.VideoBatchDispatcher
	require.NotNil(t, originalDispatcher)
	var dispatches atomic.Int32
	var dispatchWG sync.WaitGroup
	dispatchStarted := make(chan struct{})
	var dispatchStartedOnce sync.Once
	service.RegisterVideoBatchDispatcher(func(ctx context.Context, batchID string) {
		dispatchWG.Add(1)
		dispatches.Add(1)
		dispatchStartedOnce.Do(func() { close(dispatchStarted) })
		defer dispatchWG.Done()
		originalDispatcher(ctx, batchID)
	})
	t.Cleanup(func() {
		defer service.RegisterVideoBatchDispatcher(originalDispatcher)
		select {
		case <-dispatchStarted:
		case <-time.After(5 * time.Second):
			t.Error("batch dispatcher did not start")
			return
		}
		// Acceptance can precede its log publication. Wait for the owned sender
		// to return before the shared helper restores model.DB and closes it.
		dispatchDone := make(chan struct{})
		go func() { dispatchWG.Wait(); close(dispatchDone) }()
		select {
		case <-dispatchDone:
			require.EqualValues(t, len(videoBatchCreateAliases), dispatches.Load(), "each fresh alias request schedules once and receipt replay schedules none")
		case <-time.After(5 * time.Second):
			t.Error("batch dispatcher did not finish before database cleanup")
		}
	})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ordinal := calls.Add(1)
		// Observe durability at the provider boundary. Client response processing
		// can happen after dispatch starts and cannot establish this ordering.
		var snapshot acceptanceSnapshot
		snapshot.err = db.First(&snapshot.batch).Error
		if snapshot.err == nil {
			snapshot.err = db.Where("batch_id = ?", snapshot.batch.ID).Order("item_index").Find(&snapshot.items).Error
		}
		if snapshot.err == nil {
			snapshot.err = db.Order("id").Find(&snapshot.tasks).Error
		}
		if snapshot.err == nil {
			var user model.User
			snapshot.err = db.First(&user, 1).Error
			snapshot.quota = user.Quota
		}
		snapshotsMu.Lock()
		snapshots = append(snapshots, snapshot)
		snapshotsMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, `{"id":"provider-batch-task-`+string(rune('0'+ordinal))+`","status":"queued"}`)
	}))
	defer upstream.Close()
	ch := model.Channel{Id: 303, Type: constant.ChannelTypeOpenAI, Name: "synthetic-batch-video", Key: "synthetic-provider-key", BaseURL: &upstream.URL, Models: ratio_setting.TokenBoxVideoModel, Group: ratio_setting.TokenBoxVideoGroup, Status: 1}
	require.NoError(t, db.Create(&ch).Error)
	service.InitHttpClient()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("token_id", 1)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUsingGroup, ratio_setting.TokenBoxVideoGroup)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.TokenBoxVideoModel)
	})
	router.Use(middleware.VideoSubmissionGuard())
	submitOn := func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &ch, ratio_setting.TokenBoxVideoModel))
		RelayTask(c)
	}
	for _, alias := range videoBatchCreateAliases {
		router.POST(alias, middleware.VideoBatchEntry(), submitOn)
	}
	router.GET("/v1/video/batches/:batch_id", GetVideoBatch)
	server := httptest.NewServer(router)
	defer server.Close()

	submit := func(key, body string) (*http.Response, []byte) {
		return submitPath(t, server.URL+"/v1/videos", key, body)
	}
	readBatch := func(batchID string) (int, []byte) {
		t.Helper()
		resp, err := http.Get(server.URL + "/v1/video/batches/" + batchID)
		require.NoError(t, err)
		payload, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode, payload
	}

	const body = `{"model":"doubao-seedance-2-0-260128","prompt":"cup","seconds":"4","n":2}`
	resp, payload := submit("video-batch-http", body)
	require.Equal(t, http.StatusAccepted, resp.StatusCode, string(payload))

	var receipt service.VideoBatchReceipt
	require.NoError(t, json.Unmarshal(payload, &receipt))
	require.Equal(t, "video.batch", receipt.Object)
	require.Equal(t, 2, receipt.RequestedCount)
	require.Len(t, receipt.Items, 2)
	require.Equal(t, "/v1/video/batches/"+receipt.BatchID, resp.Header.Get("Location"))
	require.Equal(t, receipt.StatusURL, resp.Header.Get("Location"))
	require.NotEqual(t, receipt.Items[0].TaskID, receipt.Items[1].TaskID, "each position keeps its own identity")

	// Both positions reach the provider on their own request. The send is
	// asynchronous by design, so wait for the accepted state rather than the call
	// count alone: the receipt is what the caller reads next.
	require.Eventually(t, func() bool {
		var accepted int64
		// A condition must not fail the test from its own goroutine.
		_ = db.Model(&model.VideoBatchItem{}).Where("batch_id = ? AND accepted_at > 0", receipt.BatchID).Count(&accepted).Error
		return accepted == 2
	}, 5*time.Second, 20*time.Millisecond)
	require.EqualValues(t, 2, calls.Load())
	// Every provider POST sees the complete accepted batch and both fixed
	// identities funded already. Assert here, not from the HTTP goroutine.
	snapshotsMu.Lock()
	observed := append([]acceptanceSnapshot(nil), snapshots...)
	snapshotsMu.Unlock()
	require.Len(t, observed, 2)
	for _, snapshot := range observed {
		require.NoError(t, snapshot.err)
		require.Equal(t, receipt.BatchID, snapshot.batch.ID)
		require.Equal(t, 2, snapshot.batch.RequestedCount)
		require.Equal(t, 1, snapshot.batch.UserID)
		require.Equal(t, 1, snapshot.batch.TokenID)
		require.Len(t, snapshot.items, 2)
		require.Len(t, snapshot.tasks, 2)
		for i, item := range snapshot.items {
			require.Equal(t, i, item.ItemIndex)
			require.Equal(t, receipt.Items[i].TaskID, item.PublicTaskID)
			require.Equal(t, item.TaskID, snapshot.tasks[i].ID)
			require.Equal(t, item.PublicTaskID, snapshot.tasks[i].TaskID)
			require.Equal(t, 1, snapshot.tasks[i].UserId)
			require.Equal(t, 1, snapshot.tasks[i].PrivateData.TokenId)
			require.Equal(t, 2376000, snapshot.tasks[i].Quota)
		}
		require.Equal(t, 20000000-2*2376000, snapshot.quota, "both videos are funded before any provider result")
	}
	var tasks []model.Task
	require.NoError(t, db.Order("id").Find(&tasks).Error)
	require.Len(t, tasks, 2)
	for _, task := range tasks {
		require.Equal(t, model.TaskStatusNotStart, task.Status)
		require.NotEmpty(t, task.PrivateData.UpstreamTaskID)
	}
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 20000000-2*2376000, user.Quota, "one reservation per video")

	// The read path returns the same identity and per-position state.
	status, readPayload := readBatch(receipt.BatchID)
	require.Equal(t, http.StatusOK, status, string(readPayload))
	var stored service.VideoBatchReceipt
	require.NoError(t, json.Unmarshal(readPayload, &stored))
	require.Equal(t, receipt.BatchID, stored.BatchID)
	require.Equal(t, 2, stored.RequestedCount)
	require.Len(t, stored.Items, 2)
	require.ElementsMatch(t, []string{receipt.Items[0].TaskID, receipt.Items[1].TaskID}, []string{stored.Items[0].TaskID, stored.Items[1].TaskID})
	// Each position reports its own money: what was reserved for this video and
	// what has actually been charged so far.
	for _, entry := range stored.Items {
		require.NotNil(t, entry.Usage, "a position without its cost projection leaves the caller guessing")
		require.Equal(t, 2376000, entry.Usage.ReservedQuota)
		require.LessOrEqual(t, entry.Usage.ChargedQuota, entry.Usage.ReservedQuota)
	}

	// Replay returns the stored receipt and generates nothing again.
	replayResp, replayPayload := submit("video-batch-http", body)
	require.Equal(t, http.StatusAccepted, replayResp.StatusCode, string(replayPayload))
	require.Equal(t, "true", replayResp.Header.Get("Idempotency-Replayed"))
	require.Equal(t, payload, replayPayload, "the receipt is replayed, not rebuilt")
	require.EqualValues(t, 2, calls.Load(), "a replay never calls the provider again")
	var batches int64
	require.NoError(t, db.Model(&model.VideoBatch{}).Count(&batches).Error)
	require.EqualValues(t, 1, batches)
	var taskCount int64
	require.NoError(t, db.Model(&model.Task{}).Count(&taskCount).Error)
	require.EqualValues(t, 2, taskCount)
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 20000000-2*2376000, user.Quota, "a replay never charges again")

	// A06: concurrent replays of the same key all return the stored receipt and
	// still generate nothing new.
	replay := func() (int, string) {
		req, _ := http.NewRequest("POST", server.URL+"/v1/videos", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "video-batch-http")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		payload, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return 0, readErr.Error()
		}
		return resp.StatusCode, string(payload)
	}
	type replayResult struct {
		code int
		body string
	}
	results := make([]replayResult, 16)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			code, payload := replay()
			results[slot] = replayResult{code: code, body: payload}
		}(i)
	}
	wg.Wait()
	for _, result := range results {
		require.Equal(t, http.StatusAccepted, result.code)
		require.Equal(t, string(payload), result.body, "every concurrent replay sees the same receipt")
	}
	require.EqualValues(t, 2, calls.Load(), "concurrent replays never call the provider")
	require.NoError(t, db.Model(&model.VideoBatch{}).Count(&batches).Error)
	require.EqualValues(t, 1, batches)
	require.NoError(t, db.Model(&model.Task{}).Count(&taskCount).Error)
	require.EqualValues(t, 2, taskCount)
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 20000000-2*2376000, user.Quota)

	// A09: if the stored receipt is lost, a replay rebuilds it from the persisted
	// batch instead of answering with a single-video document or starting a new
	// batch.
	require.NoError(t, db.Exec("UPDATE video_submissions SET response_code = 0, response_body = ''").Error)
	lostResp, lostPayload := submit("video-batch-http", body)
	require.Equal(t, http.StatusAccepted, lostResp.StatusCode, string(lostPayload))
	var rebuilt service.VideoBatchReceipt
	require.NoError(t, json.Unmarshal(lostPayload, &rebuilt))
	require.Equal(t, "video.batch", rebuilt.Object, "a lost receipt is rebuilt, not downgraded")
	require.Equal(t, receipt.BatchID, rebuilt.BatchID)
	require.Len(t, rebuilt.Items, 2)
	require.EqualValues(t, 2, calls.Load())
	require.NoError(t, db.Model(&model.VideoBatch{}).Count(&batches).Error)
	require.EqualValues(t, 1, batches, "a lost receipt never creates a second batch")

	// A16: the other two create aliases carry the same contract end to end.
	for _, alias := range []string{"/v1/videos/generations", "/v1/video/generations"} {
		aliasKey := "video-batch-alias-" + strings.Trim(alias, "/")
		aliasResp, aliasPayload := submitPath(t, server.URL+alias, aliasKey, body)
		require.Equal(t, http.StatusAccepted, aliasResp.StatusCode, alias+": "+string(aliasPayload))
		var aliasReceipt service.VideoBatchReceipt
		require.NoError(t, json.Unmarshal(aliasPayload, &aliasReceipt), alias)
		require.Equal(t, "video.batch", aliasReceipt.Object, alias)
		require.Equal(t, 2, aliasReceipt.RequestedCount, alias)
		require.Len(t, aliasReceipt.Items, 2, alias)
		require.Equal(t, aliasReceipt.StatusURL, aliasResp.Header.Get("Location"), alias)
		require.Eventually(t, func() bool {
			var accepted int64
			_ = db.Model(&model.VideoBatchItem{}).Where("batch_id = ? AND accepted_at > 0", aliasReceipt.BatchID).Count(&accepted).Error
			return accepted == 2
		}, 5*time.Second, 20*time.Millisecond, alias)
		aliasStatus, aliasRead := readBatch(aliasReceipt.BatchID)
		require.Equal(t, http.StatusOK, aliasStatus, alias+": "+string(aliasRead))
	}
	require.EqualValues(t, 6, calls.Load(), "each accepted batch sent exactly its own two positions")

	// An unknown batch id is not another account's batch.
	status, _ = readBatch("batch_does_not_exist")
	require.Equal(t, http.StatusNotFound, status)
}
