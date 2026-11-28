package service

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func setupOnlineImageGlobalWallet(t *testing.T, domestic, global int) (*gorm.DB, OnlineExperienceTaskSubmitCommand) {
	t.Helper()
	db := setupOnlineExperienceWorkerDB(t)
	restoreStore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	t.Cleanup(restoreStore)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
	user := model.User{Id: 1, Username: "global-image-user", Password: "password", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "member", Quota: domestic, Setting: `{"billing_preference":"subscription_only"}`}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketGlobal, Quota: global}).Error)
	plan := model.SubscriptionPlan{Title: "domestic plan", PriceAmount: 1, Currency: "CNY", DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1, Enabled: true, TotalAmount: 10000, QuotaResetPeriod: model.SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, PlanId: plan.Id, AmountTotal: 10000, Status: "active", StartTime: common.GetTimestamp() - 60, EndTime: common.GetTimestamp() + 86400}).Error)
	seedOnlineExperienceWorkerChannel(t, db, 601, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 601).Update("group", GlobalUserGroup).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 601).Update("group", GlobalUserGroup).Error)
	group := GlobalUserGroup
	return db, OnlineExperienceTaskSubmitCommand{UserID: 1, WalletMarket: model.WalletMarketGlobal, IdempotencyKey: "global-image-wallet-0001", Request: dto.OnlineExperienceTaskSubmitRequest{Operation: "generate", Model: "gpt-image-2", Group: &group, Prompt: "a cat"}, EstimatedQuota: 100, Pricing: OnlineExperienceTaskPricingSnapshot{ModelPrice: -1, ModelRatio: 1, GroupRatio: 1, CompletionRatio: 1, QuotaPerUnit: common.QuotaPerUnit}}
}

func requireOnlineImageWallets(t *testing.T, db *gorm.DB, domestic, global int) {
	t.Helper()
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, domestic, user.Quota)
	wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, global, wallet.Quota)
	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", 1).First(&subscription).Error)
	require.Zero(t, subscription.AmountUsed)
}

func TestOnlineImageGlobalWalletSettlementAndStats(t *testing.T) {
	for _, actual := range []int{60, 140, 1200} {
		t.Run(fmt.Sprintf("actual_%d", actual), func(t *testing.T) {
			db, command := setupOnlineImageGlobalWallet(t, -77, 1000)
			previousLogs, previousExport := common.LogConsumeEnabled, common.DataExportEnabled
			common.LogConsumeEnabled = true
			common.DataExportEnabled = true
			t.Cleanup(func() { common.LogConsumeEnabled = previousLogs; common.DataExportEnabled = previousExport })
			result, err := SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			require.Equal(t, model.WalletMarketGlobal, result.Task.PrivateData.WalletMarket)
			require.Equal(t, model.WalletMarketGlobal, result.Task.SiteMarket)
			require.Equal(t, model.OnlineTaskFundingSourceWallet, result.Ledger.FundingSource)
			require.Zero(t, result.Ledger.SubscriptionReserved)
			requireOnlineImageWallets(t, db, -77, 900)
			replay, err := SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			require.True(t, replay.Replayed)
			require.Equal(t, result.Task.TaskID, replay.Task.TaskID)
			requireOnlineImageWallets(t, db, -77, 900)
			worker := &OnlineExperienceTaskWorker{WorkerID: "global-wallet-worker", LeaseDuration: time.Minute, ObjectStore: NewLocalObjectStore(t.TempDir()), Executor: func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
				return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nresult"), MimeType: "image/png", Usage: dto.Usage{PromptTokens: actual, TotalTokens: actual}}, nil
			}}
			worked, err := worker.RunOnce(context.Background())
			require.NoError(t, err)
			require.True(t, worked)
			requireOnlineImageWallets(t, db, -77, 1000-actual)
			snapshot, err := GetOnlineExperienceTaskSnapshot(1, result.Task.TaskID)
			require.NoError(t, err)
			require.Equal(t, model.OnlineTaskBillingStateSettled, snapshot.Ledger.State)
			require.EqualValues(t, actual, snapshot.Ledger.ActualQuota)
			wallet, err := model.GetUserWalletForMarket(1, model.WalletMarketGlobal)
			require.NoError(t, err)
			require.Equal(t, actual, wallet.UsedQuota)
			require.Equal(t, 1, wallet.RequestCount)
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Zero(t, user.UsedQuota)
			require.Zero(t, user.RequestCount)
			var channel model.Channel
			require.NoError(t, db.First(&channel, 601).Error)
			require.Zero(t, channel.UsedQuota)
			require.EqualValues(t, actual, channel.UsedQuotaGlobal)
			var log model.Log
			require.NoError(t, db.Where("request_id = ?", result.Task.TaskID).First(&log).Error)
			require.Equal(t, model.WalletMarketGlobal, log.Market)
			var other map[string]interface{}
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			require.Equal(t, model.WalletMarketGlobal, other["market"])
			var bucket model.QuotaData
			require.NoError(t, db.First(&bucket).Error)
			require.Equal(t, model.WalletMarketGlobal, bucket.Market)
			require.Equal(t, actual, bucket.Quota)
			replay, err = SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			require.True(t, replay.Replayed)
			_, err = FlushOnlineExperienceTaskUsageLogs(context.Background(), 10)
			require.NoError(t, err)
			var count int64
			require.NoError(t, db.Model(&model.Log{}).Where("request_id = ?", result.Task.TaskID).Count(&count).Error)
			require.EqualValues(t, 1, count)
			requireOnlineImageWallets(t, db, -77, 1000-actual)
			crossSite := command
			crossSite.WalletMarket = model.WalletMarketDomestic
			_, err = SubmitOnlineExperienceTask(crossSite)
			require.ErrorIs(t, err, ErrOnlineExperienceIdempotencyConflict)
			requireOnlineImageWallets(t, db, -77, 1000-actual)
		})
	}
}

func TestOnlineImageGlobalWalletRefundsFailureCancelAndRecovery(t *testing.T) {
	for _, mode := range []string{"failure", "cancel", "recovery"} {
		t.Run(mode, func(t *testing.T) {
			db, command := setupOnlineImageGlobalWallet(t, 5000, 1000)
			result, err := SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			requireOnlineImageWallets(t, db, 5000, 900)
			switch mode {
			case "cancel":
				_, err = CancelOnlineExperienceTask(context.Background(), 1, result.Task.TaskID)
				require.NoError(t, err)
				_, err = CancelOnlineExperienceTask(context.Background(), 1, result.Task.TaskID)
				require.NoError(t, err)
			case "failure":
				lease, err := ClaimOnlineExperienceTask(context.Background(), "failing-global-worker", time.Minute)
				require.NoError(t, err)
				require.NotNil(t, lease)
				worker := &OnlineExperienceTaskWorker{}
				require.NoError(t, worker.finishFailure(context.Background(), lease, "UPSTREAM_FAILED", "failed"))
				require.ErrorIs(t, worker.finishFailure(context.Background(), lease, "UPSTREAM_FAILED", "failed"), ErrOnlineExperienceTaskLeaseLost)
			case "recovery":
				lease, err := ClaimOnlineExperienceTask(context.Background(), "crashed-global-worker", time.Minute)
				require.NoError(t, err)
				require.NotNil(t, lease)
				marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 601, time.Minute)
				require.NoError(t, err)
				require.True(t, marked)
				now := common.GetTimestamp()
				require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", result.Task.TaskID).Update("lease_expires_at", now-1).Error)
				recovery, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
				require.NoError(t, err)
				require.Equal(t, 1, recovery.StaleExecutingFailed)
				recovery, err = ReconcileStaleOnlineExperienceTasks(context.Background(), now+1, 10)
				require.NoError(t, err)
				require.Zero(t, recovery.StaleExecutingFailed)
			}
			requireOnlineImageWallets(t, db, 5000, 1000)
			snapshot, err := GetOnlineExperienceTaskSnapshot(1, result.Task.TaskID)
			require.NoError(t, err)
			require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
			require.EqualValues(t, 1, snapshot.Ledger.Version)
			replay, err := SubmitOnlineExperienceTask(command)
			require.NoError(t, err)
			require.True(t, replay.Replayed)
			requireOnlineImageWallets(t, db, 5000, 1000)
		})
	}
}

func TestOnlineImageGlobalWalletCannotSpendDomesticSubscriptionOrBalance(t *testing.T) {
	for _, balance := range []int{-1, 0, 99} {
		t.Run(fmt.Sprintf("global_%d", balance), func(t *testing.T) {
			db, command := setupOnlineImageGlobalWallet(t, 5000, balance)
			_, err := SubmitOnlineExperienceTask(command)
			require.ErrorIs(t, err, model.ErrInsufficientWalletQuota)
			requireOnlineImageWallets(t, db, 5000, balance)
			var count int64
			require.NoError(t, db.Model(&model.Task{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}
