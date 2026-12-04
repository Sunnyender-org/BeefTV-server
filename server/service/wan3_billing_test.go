package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"math"
	"testing"
)

func TestWan3FinalBillingUsesFrozenMarketPrice(t *testing.T) {
	for _, tc := range []struct {
		market                string
		base, group, expected float64
	}{
		{"domestic", .33907, .8, 2.71256}, {"global", .0425, 1, .425}, {"enterprise", .305163, 1, 3.05163},
	} {
		task := &model.Task{Quota: 999999, Status: model.TaskStatusSuccess}
		task.PrivateData.WalletMarket = tc.market
		task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: "wan3.0-video", PerCallBilling: true, ModelPrice: tc.base, GroupRatio: tc.group}
		result := &rc.TaskInfo{Status: model.TaskStatusSuccess, BillableSeconds: 5, BillingResolution: "720P"}
		quota, err := wan3FinalQuota(task, result)
		require.NoError(t, err)
		require.InDelta(t, tc.expected*common.QuotaPerUnit, quota, 1)
		actual, _ := taskBillingOnCompleteQuota(&mockAdaptor{adjustReturn: 1}, task, result)
		require.Equal(t, quota, actual)
		require.Equal(t, tc.market, task.PrivateData.WalletMarket)
		result.BillableSeconds = 12.5 // reference and output sum, replacing the reservation
		quota, err = wan3FinalQuota(task, result)
		require.NoError(t, err)
		require.InDelta(t, tc.expected*2.5*common.QuotaPerUnit, quota, 1)
	}
}

func TestWan3CannotPublishSuccessWithoutUsage(t *testing.T) {
	task := &model.Task{Status: model.TaskStatusSuccess}
	task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: "wan3.0-video", PerCallBilling: true, ModelPrice: .05, GroupRatio: .8}
	for _, r := range []*rc.TaskInfo{nil, {}, {BillableSeconds: 5, BillingResolution: "4k"}, {BillableSeconds: math.NaN(), BillingResolution: "480P"}, {BillableSeconds: math.Inf(1), BillingResolution: "480P"}, {BillableSeconds: 47, BillingResolution: "480P"}} {
		ok, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, r)
		require.Error(t, err)
		require.False(t, ok)
	}
	_, err := wan3FinalQuota(task, &rc.TaskInfo{BillableSeconds: 47, BillingResolution: "480P"})
	require.ErrorContains(t, err, "47.00")
	require.ErrorContains(t, err, "46")
}

func TestWan3ReferenceVideoCombinedSecondsOver30SettlesAndBuildsReceipt(t *testing.T) {
	// seedAtomicBillingTask reserves 3000 quota (exact 30s at 0.0001 * 2 * 500000 = 100/s) out of 10000 wallet (7000 remaining).
	// Settling at 31s (15s output + 16s input = 3100 quota) exercises supplemental deduction on an existing 30s-reserved task.
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		OriginModelName: "wan3.0-video",
		BillingCurrency: "CNY",
		PerCallBilling:  true,
		ModelPrice:      .0001,
		GroupRatio:      1,
		PreConsumed:     true,
	}
	require.NoError(t, task.Update())

	outSec, inSec := 15.0, 16.0
	task.Status = model.TaskStatusSuccess
	result := &rc.TaskInfo{
		Status:                model.TaskStatusSuccess,
		BillableSeconds:       31.0,
		BillableOutputSeconds: &outSec,
		BillableInputSeconds:  &inSec,
		BillingResolution:     "720P",
	}
	won, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, result)
	require.NoError(t, err)
	require.True(t, won)

	persisted := readTask(t, task.ID)
	// 0.0001 * 1 * 2 (720P) * 31 * 500000 = 3100
	require.Equal(t, 3100, persisted.Quota)
	require.Equal(t, 6900, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
	require.Equal(t, 6900, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.Equal(t, map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          "720p",
		"output_seconds":      15.0,
		"input_video_seconds": 16.0,
		"total_seconds":       31.0,
		"currency":            "CNY",
		"output_price_cny":    0.0002,
		"settled_amount_cny":  0.0062,
	}, persisted.PrivateData.BillingContext.VideoSecondBilling)
	persisted.Data = nil
	require.Equal(t, persisted.PrivateData.BillingContext.VideoSecondBilling, model.PublicTaskVideoSecondBilling(persisted))
}

func TestWan3ActualSecondsFinalizeWalletOnce(t *testing.T) {
	for _, market := range []string{model.WalletMarketDomestic, model.WalletMarketGlobal, model.WalletMarketEnterprise} {
		t.Run(market, func(t *testing.T) {
			task := seedAtomicBillingTask(t, market)
			// Small frozen rate exercises real ledger/CAS without needing large fixtures.
			task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: "wan3.0-video", PerCallBilling: true, ModelPrice: .001, GroupRatio: 1, PreConsumed: true}
			require.NoError(t, task.Update())
			stale := *task
			task.Status = model.TaskStatusSuccess
			outSec, inSec := 1.5, 1.0
			result := &rc.TaskInfo{
				Status:                model.TaskStatusSuccess,
				BillableSeconds:       2.5,
				BillableOutputSeconds: &outSec,
				BillableInputSeconds:  &inSec,
				BillingResolution:     "480P",
			}
			won, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, result)
			require.NoError(t, err)
			require.True(t, won)
			persisted := readTask(t, task.ID)
			require.Equal(t, 1250, persisted.Quota)
			wantCurrency, wantPriceKey, wantSettledKey := "CNY", "output_price_cny", "settled_amount_cny"
			if market == model.WalletMarketGlobal {
				wantCurrency, wantPriceKey, wantSettledKey = "USD", "output_price_usd", "settled_amount_usd"
			}
			require.Equal(t, map[string]any{
				"billing_mode":        "video_seconds",
				"resolution":          "480p",
				"output_seconds":      1.5,
				"input_video_seconds": 1.0,
				"total_seconds":       2.5,
				"currency":            wantCurrency,
				wantPriceKey:          0.001,
				wantSettledKey:        0.0025,
			}, persisted.PrivateData.BillingContext.VideoSecondBilling)
			// Public receipt reads directly from the frozen settlement record without task.Data.
			persisted.Data = nil
			require.Equal(t, persisted.PrivateData.BillingContext.VideoSecondBilling, model.PublicTaskVideoSecondBilling(persisted))
			require.Equal(t, 8750, atomicWalletQuota(t, task, market))
			require.Equal(t, 8750, getTokenRemainQuota(t, task.PrivateData.TokenId))
			stale.Status = model.TaskStatusSuccess
			won, err = FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, &stale, model.TaskStatusInProgress, result)
			require.NoError(t, err)
			require.False(t, won)
			require.Equal(t, 8750, atomicWalletQuota(t, task, market))
			if market != model.WalletMarketDomestic {
				require.Equal(t, 10000, getUserQuota(t, task.UserId))
			}
		})
	}
}

func TestWan3SettlementKeepsHistoricalFrozenPriceAfterConfigChange(t *testing.T) {
	models, groups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(models))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	task := &model.Task{}
	task.PrivateData.WalletMarket = model.WalletMarketDomestic
	task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: "wan3.0-video", PerCallBilling: true, ModelPrice: .05, GroupRatio: .8}
	result := &rc.TaskInfo{Status: model.TaskStatusSuccess, BillableSeconds: 2, BillingResolution: "480P"}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"wan3.0-video":0.33907}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"wan":0.9}`))
	quota, err := wan3FinalQuota(task, result)
	require.NoError(t, err)
	require.Equal(t, 40000, quota, "an old task must retain its original CNY price and discount")
	require.Equal(t, model.WalletMarketDomestic, task.PrivateData.WalletMarket)
}

func TestVideoTokenSettlementFreezesBillingReceipt(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	task.Platform = "54"
	task.Quota = 2500000
	task.PrivateData.WalletPreConsumed = 2500000
	task.PrivateData.OriginalReservedQuota = 2500000
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		OriginModelName: "seedance-2.0-fast",
		BillingCurrency: "CNY",
		ModelRatio:      11.1,
		GroupRatio:      1,
		PreConsumed:     true,
	}
	require.NoError(t, task.Update())

	outSec, inSec := 5.0, 4.0
	task.Status = model.TaskStatusSuccess
	result := &rc.TaskInfo{
		Status:                model.TaskStatusSuccess,
		TotalTokens:           100000,
		BillingResolution:     "480p",
		BillableSeconds:       9.0,
		BillableOutputSeconds: &outSec,
		BillableInputSeconds:  &inSec,
	}
	won, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, result)
	require.NoError(t, err)
	require.True(t, won)

	persisted := readTask(t, task.ID)
	require.Equal(t, 1110000, persisted.Quota)
	require.Equal(t, map[string]any{
		"billing_mode":          "video_tokens",
		"resolution":            "480p",
		"output_seconds":        5.0,
		"input_video_seconds":   4.0,
		"total_tokens":          float64(100000),
		"currency":              "CNY",
		"price_per_million_cny": 22.2,
		"settled_amount_cny":    2.22,
	}, persisted.PrivateData.BillingContext.VideoSecondBilling)
	persisted.Data = nil
	require.Equal(t, persisted.PrivateData.BillingContext.VideoSecondBilling, model.PublicTaskVideoSecondBilling(persisted))

	// Submission/settlement log helper labels video_tokens as token-billed, not per-second.
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.VideoQuotaProjection{}, &model.QuotaData{}))
	sub := &model.VideoSubmission{
		ID:        "sub_token_log",
		Market:    model.WalletMarketEnterprise,
		RequestID: "req_token_log",
	}
	require.NoError(t, writeVideoSubmissionLog(sub, persisted, "video-settle:", "视频任务最终费用调整", model.LogTypeConsume, persisted.Quota))
	var logRow model.Log
	require.NoError(t, model.LOG_DB.Where("billing_key = ?", "video-settle:"+persisted.TaskID).First(&logRow).Error)
	require.Contains(t, logRow.Content, "（按 Token 计费）")
	require.NotContains(t, logRow.Content, "（按秒计费）")
}
