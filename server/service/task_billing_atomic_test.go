package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedAtomicBillingTask(t *testing.T, market string) *model.Task {
	t.Helper()
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserWallet{}, &model.SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM user_wallets")
		model.DB.Exec("DELETE FROM subscription_pre_consume_records")
	})
	const id = 91001
	seedUser(t, id, 10000)
	seedToken(t, id, id, "atomic-task-token", 7000)
	seedChannel(t, id)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", id).Updates(map[string]interface{}{
		"site_scope": market, "used_quota": 3000,
	}).Error)
	if market == model.WalletMarketGlobal || market == model.WalletMarketEnterprise {
		require.NoError(t, model.DB.Create(&model.UserWallet{UserID: id, Market: market, Quota: 7000}).Error)
	} else {
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Update("quota", 7000).Error)
	}
	task := makeTask(id, id, 3000, id, BillingSourceWallet, 0)
	task.Platform = constant.TaskPlatformGptImage
	task.PrivateData.WalletMarket = market
	task.SubmitTime = time.Now().Unix()
	require.NoError(t, task.Insert())
	return task
}

func readTask(t *testing.T, id int64) *model.Task {
	t.Helper()
	var task model.Task
	require.NoError(t, model.DB.First(&task, id).Error)
	return &task
}

func atomicWalletQuota(t *testing.T, task *model.Task, market string) int {
	t.Helper()
	quota, err := model.GetUserQuotaForMarket(task.UserId, market, true)
	require.NoError(t, err)
	return quota
}

func TestTaskBillingGlobalRefundAndLegacyTokenMarket(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			task := seedAtomicBillingTask(t, model.WalletMarketGlobal)
			if legacy {
				task.PrivateData.WalletMarket = ""
				require.NoError(t, task.Update())
			}
			require.NoError(t, RefundAsync(task))
			require.Equal(t, 10000, getUserQuota(t, task.UserId))
			require.Equal(t, 10000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
			require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
			log := getLastLog(t)
			require.Equal(t, model.WalletMarketGlobal, log.Market)
			require.Equal(t, 3000, log.Quota)
			require.Equal(t, model.TaskBillingRefunded, readTask(t, task.ID).PrivateData.BillingState)
		})
	}
}

func TestTaskBillingFailureRollsBackAndRetriesOnce(t *testing.T) {
	for _, table := range []string{"user_wallets", "tokens", "tasks"} {
		t.Run(table, func(t *testing.T) {
			task := seedAtomicBillingTask(t, model.WalletMarketGlobal)
			stale := *task
			callback := "test:atomic-task-failure"
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					tx.AddError(errors.New("injected task billing write failure"))
				}
			}))
			err := RefundAsync(task)
			require.NoError(t, model.DB.Callback().Update().Remove(callback))
			require.ErrorContains(t, err, "injected")
			require.EqualValues(t, model.TaskStatusInProgress, task.Status, "same in-memory task must remain retryable")
			require.EqualValues(t, model.TaskStatusInProgress, readTask(t, task.ID).Status)
			require.Empty(t, readTask(t, task.ID).PrivateData.BillingState)
			require.Equal(t, 7000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
			require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
			require.Zero(t, countLogs(t), "rollback must not emit a refunded log")
			require.Len(t, model.GetTimedOutUnfinishedTasks(time.Now().Unix()+60, 100), 1)
			require.NoError(t, RefundAsync(task))
			require.NoError(t, RefundAsync(&stale))
			require.Equal(t, 10000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
			require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
			require.EqualValues(t, 1, countLogs(t))
		})
	}
}

func TestTaskBillingGlobalOverrunAndRefundUseActualCharge(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketGlobal)
	require.NoError(t, SettleAsync(task, 4500))
	require.Equal(t, 5500, atomicWalletQuota(t, task, model.WalletMarketGlobal))
	require.Equal(t, 10000, getUserQuota(t, task.UserId))
	require.Equal(t, 4500, readTask(t, task.ID).Quota)
	stale := *task
	require.NoError(t, RefundAsync(task))
	require.NoError(t, RefundAsync(&stale))
	require.Equal(t, 10000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.Equal(t, 4500, getLastLog(t).Quota)
}

func TestTaskBillingSubscriptionSnapshotSurvivesPeriodReset(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketDomestic)
	seedSubscription(t, 91001, task.UserId, 10000, 3000)
	requestID := "async-original-subscription-request"
	record := &model.SubscriptionPreConsumeRecord{RequestId: requestID, UserId: task.UserId, UserSubscriptionId: 91001, PreConsumed: 3000, PeriodEpoch: 0, Status: "consumed"}
	require.NoError(t, model.DB.Create(record).Error)
	// Exercise the same capture at Task.Insert used by video/image submission.
	require.NoError(t, model.DB.Delete(task).Error)
	task.ID = 0
	task.PrivateData.BillingSource = BillingSourceSubscription
	task.PrivateData.SubscriptionId = 91001
	task.PrivateData.FundingRequestID = requestID
	require.NoError(t, task.Insert())
	require.NotNil(t, task.PrivateData.SubscriptionPeriodEpoch)
	require.Zero(t, *task.PrivateData.SubscriptionPeriodEpoch)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", 91001).Updates(map[string]interface{}{
		"reset_epoch": 1, "amount_used": 1000, "last_reset_time": time.Now().Unix() + 1,
	}).Error)
	require.NoError(t, RefundAsync(task))
	require.EqualValues(t, 1000, getSubscriptionUsed(t, 91001))
	require.Zero(t, task.PrivateData.BillingAppliedDelta)
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.NoError(t, model.DB.First(record, record.Id).Error)
	require.Equal(t, "refunded", record.Status)
	require.Zero(t, getLastLog(t).Quota, "a reset-absorbed refund is not credited to the new period")
}

func TestTaskBillingUnknownLegacyFundingFailsClosed(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		t.Run(source, func(t *testing.T) {
			task := seedAtomicBillingTask(t, model.WalletMarketDomestic)
			task.PrivateData.WalletMarket = ""
			task.PrivateData.TokenId = 0
			task.PrivateData.BillingSource = source
			if source == BillingSourceSubscription {
				seedSubscription(t, 91001, task.UserId, 10000, 1000)
				require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", 91001).Update("reset_epoch", 1).Error)
				task.PrivateData.SubscriptionId = 91001
			}
			require.NoError(t, task.Update())
			require.ErrorContains(t, RefundAsync(task), "unknown")
			require.EqualValues(t, model.TaskStatusInProgress, readTask(t, task.ID).Status)
			require.Equal(t, 7000, getUserQuota(t, task.UserId))
		})
	}
}

func TestTaskBillingConcurrentRefundHasOneWinner(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketGlobal)
	var wg sync.WaitGroup
	winners := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			copy := *task
			copy.Status = model.TaskStatusFailure
			won, err := FinalizeTaskBilling(context.Background(), &copy, model.TaskStatusInProgress, 0, "race refund")
			winners <- err == nil && won
		}()
	}
	wg.Wait()
	close(winners)
	count := 0
	for won := range winners {
		if won {
			count++
		}
	}
	require.Equal(t, 1, count)
	require.Equal(t, 10000, atomicWalletQuota(t, task, model.WalletMarketGlobal))
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestTaskBillingSubscriptionShortfallIsNotRefundableCredit(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketDomestic)
	seedSubscription(t, 91001, task.UserId, 3000, 3000)
	task.PrivateData.BillingSource = BillingSourceSubscription
	task.PrivateData.SubscriptionId = 91001
	require.NoError(t, task.Update())
	require.NoError(t, SettleAsync(task, 4500))
	require.EqualValues(t, 1500, task.PrivateData.BillingShortfallQuota)
	require.EqualValues(t, 3000, getSubscriptionUsed(t, 91001))
	require.NoError(t, RefundAsync(task))
	require.Zero(t, getSubscriptionUsed(t, 91001))
	require.Equal(t, 7000, getUserQuota(t, task.UserId), "subscription shortfall never becomes wallet credit")
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestTaskBillingTokenRecalculationUsesFrozenMarketPrice(t *testing.T) {
	task := &model.Task{Quota: 3000, Group: "global", PrivateData: model.TaskPrivateData{
		WalletMarket:   model.WalletMarketGlobal,
		BillingContext: &model.TaskBillingContext{OriginModelName: "not-in-domestic-price-map", ModelRatio: 0.75, GroupRatio: 0.2, OtherRatios: map[string]float64{"duration": 3}},
	}}
	quota, _ := taskQuotaByTokens(task, 100)
	require.Equal(t, 45, quota)
	task.PrivateData.BillingContext = nil
	quota, _ = taskQuotaByTokens(task, 100)
	require.Equal(t, 3000, quota, "missing historical pricing cannot be replaced with current domestic rates")
}

func TestTaskBillingSettledSubscriptionArtifactRefundAfterResetIsIdempotent(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketDomestic)
	seedSubscription(t, 91001, task.UserId, 10000, 3000)
	epoch := int64(0)
	task.PrivateData.BillingSource = BillingSourceSubscription
	task.PrivateData.SubscriptionId = 91001
	task.PrivateData.SubscriptionPeriodEpoch = &epoch
	require.NoError(t, task.Update())
	require.NoError(t, SettleAsync(task, 4500))
	require.EqualValues(t, 4500, getSubscriptionUsed(t, 91001))
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", 91001).Updates(map[string]interface{}{"reset_epoch": 1, "amount_used": 1000}).Error)
	stale := *task
	require.NoError(t, RefundAsync(task))
	require.NoError(t, RefundAsync(&stale))
	require.EqualValues(t, 1000, getSubscriptionUsed(t, 91001))
	require.Equal(t, 10000, getTokenRemainQuota(t, task.PrivateData.TokenId))
}

func TestEnterpriseAsyncRefundAndSettlementStayInWallet(t *testing.T) {
	for _, refund := range []bool{false, true} {
		t.Run(fmt.Sprint(refund), func(t *testing.T) {
			task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
			stale := *task
			if refund {
				require.NoError(t, RefundAsync(task))
				require.NoError(t, RefundAsync(&stale))
				require.Equal(t, 10000, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
			} else {
				require.NoError(t, SettleAsync(task, 4500))
				require.NoError(t, SettleAsync(&stale, 4500))
				require.Equal(t, 5500, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
			}
			require.Equal(t, 10000, getUserQuota(t, task.UserId))
			require.Equal(t, model.WalletMarketEnterprise, getLastLog(t).Market)
		})
	}
}
