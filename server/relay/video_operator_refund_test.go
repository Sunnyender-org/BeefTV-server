package relay

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func seedOperatorRefund(t *testing.T) (*model.Task, model.VideoPoll) {
	t.Helper()
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}, &model.VideoPoll{}, &model.VideoDelivery{}, &model.VideoReconciliation{}, &model.OnlineTaskOperation{}))
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 2).Updates(map[string]any{"site_scope": model.WalletMarketEnterprise, "remain_quota": 7000, "used_quota": 3000}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 7000}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketGlobal, Quota: 9000}).Error)
	task := &model.Task{TaskID: "task-original", Platform: "54", UserId: 1, ChannelId: 343, Quota: 3000,
		Status: model.TaskStatusInProgress, Progress: "50%", SubmitTime: time.Now().Add(-9 * time.Hour).Unix(),
		Properties: model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "cgt-original", TokenId: 2, WalletMarket: model.WalletMarketEnterprise,
			BillingSource: service.BillingSourceWallet, WalletPreConsumed: 3000}}
	require.NoError(t, db.Create(task).Error)
	poll := model.VideoPoll{TaskID: task.ID, ChannelID: 343, Active: true, Failures: 100, LastHTTPCode: 200,
		LastErrorCode: "permission_error", LeaseID: "old-worker", LeaseUntil: time.Now().Add(time.Minute).UnixMilli()}
	require.NoError(t, db.Create(&poll).Error)
	return task, poll
}

func TestOperatorRefundPreservesIdentityFundingAndFencesOldPublishers(t *testing.T) {
	task, poll := seedOperatorRefund(t)
	ctx := context.Background()
	before, err := model.ReadVideoHealth(ctx, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 1, before.StalledInFlight)
	require.EqualValues(t, 1, before.PollsWithConsecutiveErrors)
	stale := *task
	refunded, result, err := model.RefundUnresolvedVideoTask(ctx, task.TaskID, "cgt-original", "Owner approved platform refund; supplier outcome unknown", 99)
	require.NoError(t, err)
	require.True(t, result.Won)
	require.EqualValues(t, -3000, result.AppliedDelta)
	service.RecordTaskBillingCommit(ctx, &refunded, result, model.VideoResultUnavailableRefundedMessage)
	require.Equal(t, task.TaskID, refunded.TaskID)
	require.Equal(t, "cgt-original", refunded.GetUpstreamTaskID())
	require.EqualValues(t, model.TaskStatusFailure, refunded.Status)
	require.Equal(t, model.TaskBillingRefunded, refunded.PrivateData.BillingState)
	require.Zero(t, refunded.Quota)
	receipt := TaskModel2Dto(&refunded)
	require.Zero(t, receipt.ChargedQuota)
	require.Equal(t, 3000, receipt.ReservedQuota)
	require.Equal(t, -3000, receipt.AdjustmentQuota)
	require.Equal(t, model.TaskUsageFailed, receipt.UsageState)
	require.Equal(t, model.VideoResultUnavailableRefundedMessage, receipt.FailReason)
	converter := GetTaskAdaptor(task.Platform).(channel.OpenAIVideoConverter)
	body, err := converter.ConvertToOpenAIVideo(&refunded)
	require.NoError(t, err)
	var output map[string]any
	require.NoError(t, common.Unmarshal(body, &output))
	require.Equal(t, "failed", output["status"])
	problem := output["error"].(map[string]any)
	require.Equal(t, model.VideoResultUnavailableRefunded, problem["code"])
	require.Equal(t, model.VideoResultUnavailableRefundedMessage, problem["message"])
	require.NotContains(t, string(body), "Owner")
	_, again, err := model.RefundUnresolvedVideoTask(ctx, task.TaskID, "cgt-original", "same Owner approved decision", 99)
	require.Error(t, err)
	require.False(t, again.Won)
	stale.Status, stale.Progress = model.TaskStatusSuccess, "100%"
	late, err := model.CompleteTaskBillingContext(ctx, &stale, model.TaskStatusInProgress, 4000, false)
	require.NoError(t, err)
	require.False(t, late.Won, "an old success cannot recharge an operator refund")
	leasedCtx := model.WithVideoPollLease(ctx, poll)
	_, err = model.CompleteTaskBillingContext(leasedCtx, &stale, model.TaskStatusInProgress, 4000, false)
	require.ErrorIs(t, err, model.ErrVideoPollLeaseLost)
	require.ErrorIs(t, model.FinishVideoPoll(ctx, poll, time.Now().UnixMilli(), 5, 200, "permission_error", "", false), model.ErrVideoPollLeaseLost)
	for market, want := range map[string]int{model.WalletMarketDomestic: 5000, model.WalletMarketGlobal: 9000, model.WalletMarketEnterprise: 10000} {
		got, err := model.GetUserQuotaForMarket(1, market, true)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	var token model.Token
	require.NoError(t, model.DB.First(&token, 2).Error)
	require.Equal(t, 10000, token.RemainQuota)
	require.Zero(t, token.UsedQuota)
	var audits []model.VideoReconciliation
	require.NoError(t, model.DB.Find(&audits).Error)
	require.Len(t, audits, 1)
	require.Equal(t, 99, audits[0].AdminID)
	require.False(t, audits[0].ConfirmedFailure)
	require.Contains(t, audits[0].Reason, "provider outcome unknown")
	var refunds int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
	require.EqualValues(t, 1, refunds)
	var refundLog model.Log
	require.NoError(t, model.DB.Where("type = ?", model.LogTypeRefund).First(&refundLog).Error)
	require.Equal(t, model.VideoResultUnavailableRefundedMessage, refundLog.Content)
	require.NoError(t, model.DB.First(&poll, "task_id = ?", task.ID).Error)
	require.False(t, poll.Active)
	require.Empty(t, poll.LeaseID)
	after, err := model.ReadVideoHealth(ctx, time.Now())
	require.NoError(t, err)
	require.Zero(t, after.StalledInFlight)
	require.Zero(t, after.PollsWithConsecutiveErrors)
}

func TestOperatorRefundRejectsChangedOrIneligibleTasks(t *testing.T) {
	for _, kind := range []string{"fresh", "wrong_identity", "no_actor", "terminal", "settled", "rate_limited", "timeout", "upstream_http", "transient", "inactive", "online"} {
		t.Run(kind, func(t *testing.T) {
			task, poll := seedOperatorRefund(t)
			upstream, actor := "cgt-original", 99
			switch kind {
			case "fresh":
				task.SubmitTime = time.Now().Unix()
			case "wrong_identity":
				upstream = "cgt-other"
			case "no_actor":
				actor = 0
			case "terminal":
				task.Status = model.TaskStatusSuccess
			case "settled":
				task.PrivateData.BillingState = model.TaskBillingSettled
			case "rate_limited":
				poll.LastErrorCode = "rate_limited"
			case "timeout":
				poll.LastErrorCode = "timeout"
			case "upstream_http":
				poll.LastErrorCode = "upstream_http"
			case "transient":
				poll.Failures = 4
			case "inactive":
				poll.Active = false
			case "online":
				require.NoError(t, model.DB.Create(&model.OnlineTaskOperation{TaskID: task.TaskID, UserId: 1}).Error)
			}
			require.NoError(t, model.DB.Save(task).Error)
			require.NoError(t, model.DB.Save(&poll).Error)
			_, result, err := model.RefundUnresolvedVideoTask(context.Background(), task.TaskID, upstream, "approved platform exception decision", actor)
			require.Error(t, err)
			require.False(t, result.Won)
			balance, err := model.GetUserQuotaForMarket(1, model.WalletMarketEnterprise, true)
			require.NoError(t, err)
			require.Equal(t, 7000, balance)
			var count int64
			require.NoError(t, model.DB.Model(&model.VideoReconciliation{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
	for _, errCode := range []string{"query_error", "empty_output"} {
		t.Run("accepts_"+errCode, func(t *testing.T) {
			task, poll := seedOperatorRefund(t)
			poll.LastErrorCode = errCode
			require.NoError(t, model.DB.Save(&poll).Error)
			refunded, result, err := model.RefundUnresolvedVideoTask(context.Background(), task.TaskID, "cgt-original", "approved platform exception decision", 99)
			require.NoError(t, err)
			require.True(t, result.Won)
			require.EqualValues(t, model.TaskStatusFailure, refunded.Status)
			require.Equal(t, model.TaskBillingRefunded, refunded.PrivateData.BillingState)
		})
	}
}

func TestOperatorRefundRollsBackAllWritesWhenAuditFails(t *testing.T) {
	task, poll := seedOperatorRefund(t)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER reject_operator_audit BEFORE INSERT ON video_reconciliations BEGIN SELECT RAISE(ABORT, 'injected audit failure'); END;`).Error)
	_, result, err := model.RefundUnresolvedVideoTask(context.Background(), task.TaskID, "cgt-original", "approved platform exception decision", 99)
	require.Error(t, err)
	require.False(t, result.Won)
	require.NoError(t, model.DB.First(task, task.ID).Error)
	require.EqualValues(t, model.TaskStatusInProgress, task.Status)
	require.Empty(t, task.PrivateData.BillingState)
	balance, err := model.GetUserQuotaForMarket(1, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 7000, balance)
	require.NoError(t, model.DB.First(&poll, "task_id = ?", task.ID).Error)
	require.True(t, poll.Active)
	require.Equal(t, "old-worker", poll.LeaseID)
	var token model.Token
	require.NoError(t, model.DB.First(&token, 2).Error)
	require.Equal(t, 7000, token.RemainQuota)
}
