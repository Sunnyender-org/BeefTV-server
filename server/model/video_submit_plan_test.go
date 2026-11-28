package model

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClaimVideoSubmitPlanIsOnceOnly(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-once", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	plan := &VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: row.ID, UserID: 1, TokenID: task.PrivateData.TokenId,
		Market: WalletMarketDomestic, ChannelID: 254, Platform: "63", ModelName: "grok-imagine-video-1.5",
		ContentType: "application/json", Payload: []byte(`{"model":"grok-imagine-video-1.5"}`),
	}
	require.NoError(t, SaveVideoSubmitPlan(ctx, plan, task))

	won, claimed, stored, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, task.ID, claimed.TaskID)
	require.Equal(t, task.ID, stored.ID)
	require.NotZero(t, claimed.DispatchedAt)

	won, _, _, err = ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.False(t, won)
}

func TestRecoverStaleLeavesRecentUnclaimedPlanForDispatch(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-recent", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: row.ID, UserID: 1, ChannelID: 254, Platform: "63",
		Payload: []byte(`{}`),
	}, task))
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)

	_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	require.False(t, result.Won)
	require.NoError(t, DB.First(task, task.ID).Error)
	require.Equal(t, TaskStatusSubmitting, task.Status)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota)
}

func TestRecoverStaleClaimedPlanNeverResubmitsOrRefunds(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-claimed", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: row.ID, UserID: 1, ChannelID: 254, Platform: "63",
		Payload: []byte(`{}`),
	}, task))
	won, _, _, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)

	_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Unix())
	require.NoError(t, err)
	require.False(t, result.Won)
	require.NoError(t, DB.First(task, task.ID).Error)
	require.Equal(t, TaskStatusReconciling, task.Status)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota)
}

func TestRecoverStaleLeavesRecentlyClaimedPlanInFlight(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-inflight", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: row.ID, UserID: 1, ChannelID: 254, Platform: "63",
		Payload: []byte(`{}`),
	}, task))
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	won, _, _, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)

	_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	require.False(t, result.Won)
	require.NoError(t, DB.First(task, task.ID).Error)
	require.Equal(t, TaskStatusSubmitting, task.Status)
}

func TestSaveVideoSubmitPlanAndStaleRefundAreMutuallyExclusive(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-race", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	plan := &VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: row.ID, UserID: 1, ChannelID: 254, Platform: "63",
		Payload: []byte(`{}`),
	}
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	cutoff := time.Now().Add(-10 * time.Minute).Unix()

	var saved, refunded atomic.Bool
	start := make(chan struct{})
	failures := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		err := SaveVideoSubmitPlan(ctx, plan, task)
		if err == nil {
			saved.Store(true)
		} else if !errors.Is(err, errVideoSubmitClaimUnavailable) {
			failures <- err
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, cutoff)
		if err != nil {
			failures <- err
		}
		if result.Won {
			refunded.Store(true)
		}
	}()
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}

	require.NotEqual(t, saved.Load(), refunded.Load(), "either a durable plan or a refund wins, never both")
	require.NoError(t, DB.First(task, task.ID).Error)
	var planCount int64
	require.NoError(t, DB.Model(&VideoSubmitPlan{}).Where("task_id = ?", task.ID).Count(&planCount).Error)
	won, _, _, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	if refunded.Load() {
		require.False(t, won)
		require.EqualValues(t, TaskStatusFailure, task.Status)
		require.Zero(t, planCount)
		var user User
		require.NoError(t, DB.First(&user, 1).Error)
		require.Equal(t, 5000, user.Quota)
		return
	}
	require.True(t, won)
	require.EqualValues(t, TaskStatusSubmitting, task.Status)
	require.EqualValues(t, 1, planCount)
}

func TestVideoSubmitPlanFrozenFieldsSurviveStorage(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-roundtrip", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	funding := task.PrivateData
	// The request may retain an old snapshot. Saving its media must not replace
	// the funding ownership already committed by reservation.
	task.PrivateData.WalletPreConsumed = 99
	task.PrivateData.WalletMarket = WalletMarketGlobal
	task.PrivateData.ReferenceVideoObjectKeys = []string{"reference-object"}
	task.PrivateData.ResultObjectKey = "result-object"
	task.PrivateData.ExternalVideoOutput = true
	plan := &VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: row.ID, UserID: 1, TokenID: row.TokenID,
		Market: row.Market, RequestID: "request-roundtrip", ChannelID: 254, ChannelKeyIndex: 1,
		CredentialFingerprint: strings.Repeat("a", 64), Platform: "63", RoutingGroup: "video-route",
		ModelName: "public-model", UpstreamModelName: "provider-model", OriginTaskID: "source-task",
		RequestMethod: "POST", RequestPath: "/v1/videos/source-task/remix", IsModelMapped: true,
		ContentType: "multipart/form-data; boundary=test", Payload: bytes.Repeat([]byte{0, 0xff, 1, '\n'}, 18000),
	}
	require.NoError(t, SaveVideoSubmitPlan(ctx, plan, task))
	var stored VideoSubmitPlan
	require.NoError(t, DB.First(&stored, "task_id = ?", task.ID).Error)
	require.Equal(t, *plan, stored, "the deferred sender must reload the exact frozen request")
	var storedTask Task
	require.NoError(t, DB.First(&storedTask, task.ID).Error)
	funding.ReferenceVideoObjectKeys = []string{"reference-object"}
	funding.ResultObjectKey = "result-object"
	funding.ExternalVideoOutput = true
	require.Equal(t, funding, storedTask.PrivateData)
}

func TestVideoSubmitPlanConcurrentClaimsHaveOneWinner(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-concurrent", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{TaskID: task.ID, SubmissionID: row.ID, Payload: []byte(`{}`)}, task))
	start := make(chan struct{})
	failures := make(chan error, 8)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			won, _, _, err := ClaimVideoSubmitPlan(ctx, task.ID)
			failures <- err
			if won {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, wins.Load())
	ids, err := UndispatchedVideoSubmitTaskIDs(ctx, 8)
	require.NoError(t, err)
	require.NotContains(t, ids, task.ID)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota, "competing senders do not reserve money again")
}

func TestChannelKeyAtPreservesReservationIndex(t *testing.T) {
	channel := &Channel{Key: "alpha\nbeta\ngamma", ChannelInfo: ChannelInfo{IsMultiKey: true}}
	key, ok := channel.KeyAt(1)
	require.True(t, ok)
	require.Equal(t, "beta", key)
	_, ok = channel.KeyAt(9)
	require.False(t, ok)
	single := &Channel{Key: "only"}
	key, ok = single.KeyAt(0)
	require.True(t, ok)
	require.Equal(t, "only", key)
}

func TestSaveVideoSubmitPlanRejectsAlreadyRefundedTask(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-after-refund", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	require.True(t, result.Won)
	// Caller still holds its original SUBMITTING snapshot after refund won.
	err = SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{TaskID: task.ID, SubmissionID: row.ID, Payload: []byte(`{}`)}, task)
	require.Error(t, err)
	var count int64
	require.NoError(t, DB.Model(&VideoSubmitPlan{}).Where("task_id = ?", task.ID).Count(&count).Error)
	require.Zero(t, count)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}

func TestDurableQueuedVideoIsNotRefundedAsInterrupted(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "plan-queued-old", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{TaskID: task.ID, SubmissionID: row.ID, Payload: []byte(`{}`)}, task))
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	require.NoError(t, DB.Model(&VideoSubmitPlan{}).Where("task_id = ?", task.ID).Update("created_at", time.Now().Add(-time.Hour).Unix()).Error)
	_, result, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	require.False(t, result.Won)
	won, _, stored, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, TaskStatusSubmitting, stored.Status)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota)
}

func TestStaleSweepDoesNotStealFreshDispatchOfOldQueuedTask(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "old-queue-new-dispatch", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, SaveVideoSubmitPlan(ctx, &VideoSubmitPlan{TaskID: task.ID, SubmissionID: row.ID, Payload: []byte(`{}`)}, task))
	require.NoError(t, DB.Model(task).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	won, _, claimed, err := ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	// Match MarkVideoDispatch's persisted state, before a known local proxy
	// setup failure: no provider HTTP request has happened yet.
	claimed.PrivateData.VideoDispatchStarted = true
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", claimed.PrivateData).Error)
	_, recovered, err := RecoverStaleVideoSubmission(ctx, task.ID, time.Now().Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	require.False(t, recovered.Won)
	claimed.Status = TaskStatusFailure
	result, err := CompleteTaskBillingContext(ctx, claimed, TaskStatusSubmitting, 0, true)
	require.NoError(t, err)
	require.True(t, result.Won)
	result, err = CompleteTaskBillingContext(ctx, claimed, TaskStatusSubmitting, 0, true)
	require.NoError(t, err)
	require.False(t, result.Won)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}

func TestPruneTerminalVideoSubmitPlanPayloads(t *testing.T) {
	videoFundingDB(t)
	ctx := context.Background()
	now := time.Now().Unix()
	cutoff := now - int64(VideoSubmitPlanPayloadRetention.Seconds())
	oldTS := cutoff - 3600
	recentTS := cutoff + 3600

	seed := func(id int64, status TaskStatus, dispatchedAt, createdAt int64, payload []byte) {
		require.NoError(t, DB.Create(&Task{ID: id, TaskID: "t-" + string(rune('a'+id)), Status: status}).Error)
		require.NoError(t, DB.Create(&VideoSubmitPlan{
			TaskID:       id,
			SubmissionID: "sub-" + string(rune('a'+id)),
			UserID:       1,
			ModelName:    "seedance-2.0-fast",
			Payload:      payload,
			DispatchedAt: dispatchedAt,
			CreatedAt:    createdAt,
		}).Error)
	}

	seed(1, TaskStatusSuccess, oldTS, oldTS, []byte("old-success-blob"))
	seed(2, TaskStatusFailure, oldTS, oldTS+10, []byte("old-failure-blob"))
	seed(3, TaskStatusSuccess, recentTS, recentTS, []byte("recent-success-blob"))
	seed(4, TaskStatusInProgress, oldTS, oldTS, []byte("active-in-progress-blob"))
	seed(5, TaskStatusFailure, 0, oldTS, []byte("undispatched-failure-blob"))

	pruned, err := PruneTerminalVideoSubmitPlanPayloads(ctx, cutoff, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, pruned)

	pruned, err = PruneTerminalVideoSubmitPlanPayloads(ctx, cutoff, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, pruned)

	pruned, err = PruneTerminalVideoSubmitPlanPayloads(ctx, cutoff, 10)
	require.NoError(t, err)
	require.Zero(t, pruned)

	load := func(id int64) VideoSubmitPlan {
		var p VideoSubmitPlan
		require.NoError(t, DB.First(&p, "task_id = ?", id).Error)
		return p
	}
	p1 := load(1)
	require.Nil(t, p1.Payload)
	require.Equal(t, "seedance-2.0-fast", p1.ModelName)
	require.Nil(t, load(2).Payload)
	require.Equal(t, []byte("recent-success-blob"), load(3).Payload)
	require.Equal(t, []byte("active-in-progress-blob"), load(4).Payload)
	require.Equal(t, []byte("undispatched-failure-blob"), load(5).Payload)
}
