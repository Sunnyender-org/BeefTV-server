package model

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestOnlineVideoFundingReusesExistingTaskAndRefundsUnsentCrashOnce(t *testing.T) {
	videoFundingDB(t)
	require.NoError(t, DB.AutoMigrate(&OnlineTaskOperation{}))
	ctx := context.Background()
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		t.Run(market, func(t *testing.T) {
			if market != WalletMarketDomestic {
				require.NoError(t, DB.Create(&UserWallet{UserID: 1, Market: market, Quota: 5000}).Error)
			}
			id := "online-" + market
			queued := &Task{TaskID: id, UserId: 1, Status: TaskStatusQueued, Platform: "63", PrivateData: TaskPrivateData{WalletMarket: market}}
			require.NoError(t, DB.Create(queued).Error)
			op := &OnlineTaskOperation{TaskID: id, UserId: 1, ArtifactPublicID: id, IdempotencyKeyHash: id, RequestHash: id, DispatchPhase: OnlineTaskDispatchPhaseVideoExecuting}
			require.NoError(t, DB.Create(op).Error)
			row := &VideoSubmission{ID: id, PublicTaskID: id, UserID: 1, Market: market, State: "submitting", ChannelID: 254}
			require.NoError(t, DB.Create(row).Error)
			require.NoError(t, DB.Create(&VideoAdmissionGate{ID: 1}).Error)
			reserved := *queued
			reserved.ChannelId = 254
			reserved.Quota = 1000
			reserved.SubmitTime = time.Now().Add(-time.Hour).Unix()
			require.NoError(t, ReserveOnlineVideoTask(ctx, row.ID, &reserved, "wallet_only", ""))
			var count int64
			require.NoError(t, DB.Model(&Task{}).Where("task_id = ?", id).Count(&count).Error)
			require.Equal(t, int64(1), count)
			replay := reserved
			require.Error(t, ReserveOnlineVideoTask(ctx, row.ID, &replay, "wallet_only", ""))
			quota, err := GetUserQuotaForMarket(1, market, true)
			require.NoError(t, err)
			require.Equal(t, 4000, quota)
			_, refund, err := RecoverStaleVideoSubmission(ctx, reserved.ID, time.Now().Unix())
			require.NoError(t, err)
			require.True(t, refund.Won)
			_, refund, err = RecoverStaleVideoSubmission(ctx, reserved.ID, time.Now().Unix())
			require.NoError(t, err)
			require.False(t, refund.Won)
			quota, err = GetUserQuotaForMarket(1, market, true)
			require.NoError(t, err)
			require.Equal(t, 5000, quota)
			require.NoError(t, DB.Delete(&VideoAdmissionGate{}, 1).Error)
		})
	}
}

func TestOnlineVideoRecoveryFenceBlocksLateFunding(t *testing.T) {
	videoFundingDB(t)
	require.NoError(t, DB.AutoMigrate(&OnlineTaskOperation{}))
	queued := &Task{TaskID: "late-online", UserId: 1, Status: TaskStatusQueued, PrivateData: TaskPrivateData{WalletMarket: WalletMarketDomestic}}
	require.NoError(t, DB.Create(queued).Error)
	require.NoError(t, DB.Create(&OnlineTaskOperation{TaskID: queued.TaskID, UserId: 1, ArtifactPublicID: "late", IdempotencyKeyHash: "late", RequestHash: "late", DispatchPhase: OnlineTaskDispatchPhaseVideoFinishing}).Error)
	require.NoError(t, DB.Create(&VideoSubmission{ID: "late", UserID: 1, PublicTaskID: queued.TaskID, State: "submitting", ChannelID: 254}).Error)
	reserved := *queued
	reserved.ChannelId = 254
	reserved.Quota = 1000
	require.Error(t, ReserveOnlineVideoTask(context.Background(), "late", &reserved, "wallet_only", ""))
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}

func TestLegacyOnlineVideoCrashWithoutSendFenceDoesNotRefund(t *testing.T) {
	videoFundingDB(t)
	require.NoError(t, DB.AutoMigrate(&OnlineTaskOperation{}))
	legacy := &Task{TaskID: "legacy-online", UserId: 1, Status: TaskStatusSubmitting, SubmitTime: 1, Quota: 1000, PrivateData: TaskPrivateData{WalletPreConsumed: 1000}}
	require.NoError(t, DB.Create(legacy).Error)
	require.NoError(t, DB.Create(&OnlineTaskOperation{TaskID: legacy.TaskID, UserId: 1, ArtifactPublicID: "legacy", IdempotencyKeyHash: "legacy", RequestHash: "legacy", DispatchPhase: OnlineTaskDispatchPhaseLinked}).Error)
	_, refund, err := RecoverStaleVideoSubmission(context.Background(), legacy.ID, time.Now().Unix())
	require.NoError(t, err)
	require.False(t, refund.Won)
	require.NoError(t, DB.First(legacy, legacy.ID).Error)
	require.Equal(t, TaskStatusReconciling, legacy.Status)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}
