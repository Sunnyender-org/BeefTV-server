package service

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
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

func TestWan3PrimeDowngradeSettlementAndReceipt(t *testing.T) {
	// Prime reserved at 0.0002 * 2 (720P) * 5s * 500000 = 1000 quota, downgraded to standard 0.0001 -> 500 quota.
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	task.Properties.OriginModelName = ratio_setting.Wan3VideoPrimeModel
	task.Properties.UpstreamModelName = ratio_setting.Wan3VideoPrimeModel
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		OriginModelName:     ratio_setting.Wan3VideoPrimeModel,
		BillingCurrency:     "CNY",
		PerCallBilling:      true,
		ModelPrice:          0.0002,
		DowngradeModelPrice: 0.0001,
		GroupRatio:          1,
		PreConsumed:         true,
	}
	task.Data = []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/v.mp4"},"usage":{"duration":5.0,"output_video_duration":5.0,"input_video_duration":0.0,"SR":720,"served_model":"wan3.0-video"}}`)
	require.NoError(t, task.Update())

	outSec, inSec := 5.0, 0.0
	task.Status = model.TaskStatusSuccess
	result := &rc.TaskInfo{
		Status:                model.TaskStatusSuccess,
		BillableSeconds:       5.0,
		BillableOutputSeconds: &outSec,
		BillableInputSeconds:  &inSec,
		BillingResolution:     "720P",
		ServedModel:           ratio_setting.Wan3VideoModel,
	}
	won, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, result)
	require.NoError(t, err)
	require.True(t, won)

	persisted := readTask(t, task.ID)
	// Downgraded standard rate: 0.0001 * 2 * 5 * 500000 = 500 (seed reserved 3000 -> refund 2500 -> wallet 9500).
	require.Equal(t, 500, persisted.Quota)
	require.Equal(t, 9500, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "720p",
		"output_seconds":     5.0,
		"total_seconds":      5.0,
		"currency":           "CNY",
		"served_model":       "wan3.0-video",
		"output_price_cny":   0.0002,
		"settled_amount_cny": 0.001,
	}, persisted.PrivateData.BillingContext.VideoSecondBilling)
	require.Equal(t, persisted.PrivateData.BillingContext.VideoSecondBilling, model.PublicTaskVideoSecondBilling(persisted))

	// Historical fallback reconstruction from task.Data must match the downgraded charge.
	persisted.PrivateData.BillingContext.VideoSecondBilling = nil
	reconstructed := model.PublicTaskVideoSecondBilling(persisted)
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "720p",
		"output_seconds":     5.0,
		"total_seconds":      5.0,
		"currency":           "CNY",
		"served_model":       "wan3.0-video",
		"output_price_cny":   0.0002,
		"settled_amount_cny": 0.001,
	}, reconstructed)

	// Non-downgraded Prime settles at Prime ModelPrice without served_model downgrade marker.
	primeTask := &model.Task{
		Status: model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName:   ratio_setting.Wan3VideoPrimeModel,
			UpstreamModelName: ratio_setting.Wan3VideoPrimeModel,
		},
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			BillingContext: &model.TaskBillingContext{
				OriginModelName:     ratio_setting.Wan3VideoPrimeModel,
				BillingCurrency:     "CNY",
				PerCallBilling:      true,
				ModelPrice:          0.0002,
				DowngradeModelPrice: 0.0001,
				GroupRatio:          1,
			},
		},
	}
	qPrime, err := wan3FinalQuota(primeTask, &rc.TaskInfo{
		Status:            model.TaskStatusSuccess,
		BillableSeconds:   5.0,
		BillingResolution: "720P",
		ServedModel:       ratio_setting.Wan3VideoPrimeModel,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, qPrime)

	// Guard: misconfigured DowngradeModelPrice >= ModelPrice must never overcharge.
	primeTask.PrivateData.BillingContext.DowngradeModelPrice = 0.0005
	qGuarded, err := wan3FinalQuota(primeTask, &rc.TaskInfo{
		Status:            model.TaskStatusSuccess,
		BillableSeconds:   5.0,
		BillingResolution: "720P",
		ServedModel:       ratio_setting.Wan3VideoModel,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, qGuarded)
}

func TestResolveWan3PrimeDowngradeModelPrice(t *testing.T) {
	previousEnterprise := ratio_setting.EnterpriseCNYPricebookJSON()
	previousGlobal := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousEnterprise))
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousGlobal))
	})

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wan3.0-video": {"fixed_cny": 0.25},
		"wan3.0-video-prime": {"fixed_cny": 0.40}
	}`))
	info := &rc.RelayInfo{OriginModelName: ratio_setting.Wan3VideoPrimeModel}
	info.PriceData.ModelPrice = 0.40
	require.InDelta(t, 0.25, ResolveWan3PrimeDowngradeModelPrice(ratio_setting.EnterpriseCNYPricebookID, info), 1e-9)

	// Non-prime never resolves a downgrade price.
	stdInfo := &rc.RelayInfo{OriginModelName: ratio_setting.Wan3VideoModel}
	stdInfo.PriceData.ModelPrice = 0.25
	require.Zero(t, ResolveWan3PrimeDowngradeModelPrice(ratio_setting.EnterpriseCNYPricebookID, stdInfo))

	// Standard price >= Prime price returns 0 so downgrade never increases charge.
	info.PriceData.ModelPrice = 0.20
	require.Zero(t, ResolveWan3PrimeDowngradeModelPrice(ratio_setting.EnterpriseCNYPricebookID, info))

	// Global USD pricebook resolves standard wan3.0-video USD price.
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"wan3.0-video": {"mode": "per_request", "per_request_usd": 0.04},
		"wan3.0-video-prime": {"mode": "per_request", "per_request_usd": 0.06}
	}`))
	info.PriceData.ModelPrice = 0.06
	require.InDelta(t, 0.04, ResolveWan3PrimeDowngradeModelPrice(ratio_setting.GlobalUSDPricebookID, info), 1e-9)
}

func TestWan3PrimeBatchAcceptancePreservesFrozenDowngradePriceAndServedModelUsage(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoSubmission{}, &model.VideoBatch{}, &model.VideoBatchItem{}))

	previousEnterprise := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousEnterprise))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wan3.0-video": {"fixed_cny": 0.0001},
		"wan3.0-video-prime": {"fixed_cny": 0.0002}
	}`))

	submission := &model.VideoSubmission{
		ID:           "sub-batch-prime-1",
		UserID:       task.UserId,
		Market:       model.WalletMarketEnterprise,
		RequestID:    "req-batch-prime-1",
		PublicTaskID: task.TaskID,
		State:        "submitting",
	}
	require.NoError(t, model.DB.Create(submission).Error)

	batch := &model.VideoBatch{
		ID:             "batch-prime-1",
		SubmissionID:   submission.ID,
		UserID:         task.UserId,
		Market:         model.WalletMarketEnterprise,
		RequestedCount: 2,
		ModelName:      ratio_setting.Wan3VideoPrimeModel,
		RoutingGroup:   ratio_setting.EnterpriseBillingGroup,
	}
	require.NoError(t, model.DB.Create(batch).Error)

	task.Status = model.TaskStatusSubmitting
	task.Properties.OriginModelName = ratio_setting.Wan3VideoPrimeModel
	task.Properties.UpstreamModelName = ratio_setting.Wan3VideoPrimeModel
	task.PrivateData.VideoSubmissionID = submission.ID
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		OriginModelName:     ratio_setting.Wan3VideoPrimeModel,
		BillingCurrency:     "CNY",
		PricebookID:         ratio_setting.EnterpriseCNYPricebookID,
		PerCallBilling:      true,
		ModelPrice:          0.0002,
		DowngradeModelPrice: 0.0001,
		GroupRatio:          1,
		PreConsumed:         true,
	}
	require.NoError(t, task.Update())
	require.NoError(t, model.DB.Create(&model.VideoBatchItem{
		BatchID:      batch.ID,
		ItemIndex:    0,
		TaskID:       task.ID,
		PublicTaskID: task.TaskID,
		DispatchedAt: 1,
	}).Error)

	// Simulate batch dispatch where gin.Context lacks pricebook_id AND live pricebook drifted after submit.
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wan3.0-video": {"fixed_cny": 0.00019},
		"wan3.0-video-prime": {"fixed_cny": 0.0002}
	}`))
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c.Set(VideoSubmissionContextKey, submission)
	c.Set(VideoBatchContextKey, batch.ID)
	SetReservedVideoTask(c, task)

	info := &rc.RelayInfo{
		OriginModelName: ratio_setting.Wan3VideoPrimeModel,
		WalletMarket:    model.WalletMarketEnterprise,
		UserId:          task.UserId,
		UsingGroup:      ratio_setting.EnterpriseBillingGroup,
		ChannelMeta:     &rc.ChannelMeta{UpstreamModelName: ratio_setting.Wan3VideoPrimeModel, ChannelId: task.ChannelId},
		TaskRelayInfo:   &rc.TaskRelayInfo{Action: constant.TaskActionText2Video},
	}
	info.PriceData.UsePrice = true
	info.PriceData.ModelPrice = 0.0002
	info.PriceData.GroupRatioInfo.GroupRatio = 1

	require.NoError(t, AcceptVideoTask(c, info, "upstream-prime-batch-1", []byte(`{}`), task.Quota))
	require.InDelta(t, 0.0001, task.PrivateData.BillingContext.DowngradeModelPrice, 1e-12, "acceptance must preserve submission-frozen DowngradeModelPrice")

	// Settle with Ali served_model downgrade to wan3.0-video (0.0001 * 2 * 5 * 500000 = 500 quota).
	outSec, inSec := 5.0, 0.0
	task.Status = model.TaskStatusSuccess
	result := &rc.TaskInfo{
		Status:                model.TaskStatusSuccess,
		BillableSeconds:       5.0,
		BillableOutputSeconds: &outSec,
		BillableInputSeconds:  &inSec,
		BillingResolution:     "720P",
		ServedModel:           ratio_setting.Wan3VideoModel,
	}
	won, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusNotStart, result)
	require.NoError(t, err)
	require.True(t, won)

	persisted := readTask(t, task.ID)
	require.Equal(t, 500, persisted.Quota)
	require.Equal(t, 9500, atomicWalletQuota(t, task, model.WalletMarketEnterprise))

	usageRaw := projectManagedMediaTaskUsage(context.Background(), persisted)
	require.NotEmpty(t, usageRaw)
	var usage map[string]any
	require.NoError(t, json.Unmarshal(usageRaw, &usage))
	require.Equal(t, "video_seconds", usage["billing_mode"])
	require.Equal(t, "720p", usage["resolution"])
	require.Equal(t, ratio_setting.Wan3VideoModel, usage["served_model"])
	require.InDelta(t, 5.0, usage["total_seconds"], 1e-9)
}

func TestEstimateRequestTokenSkipsHostFetchForStreamingOmniMediaURLs(t *testing.T) {
	prevCountToken, prevGetMediaToken := constant.CountToken, constant.GetMediaToken
	constant.CountToken = true
	constant.GetMediaToken = true
	t.Cleanup(func() {
		constant.CountToken = prevCountToken
		constant.GetMediaToken = prevGetMediaToken
	})

	fetched := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	raw := `{
		"model": "qwen3.8-omni-flash",
		"stream": true,
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "video_url", "video_url": {"url": "` + srv.URL + `/clip.mp4", "fps": 2}},
					{"type": "input_audio", "input_audio": {"data": "` + srv.URL + `/voice.wav", "format": "wav"}},
					{"type": "image_url", "image_url": {"url": "` + srv.URL + `/frame.jpg"}},
					{"type": "text", "text": "describe"}
				]
			}
		]
	}`
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal([]byte(raw), &req))
	meta := req.GetTokenCountMeta()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "qwen3.8-omni-flash")

	info := &rc.RelayInfo{
		IsStream:        true,
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "qwen3.8-omni-flash",
	}
	tokens, err := EstimateRequestToken(c, meta, info)
	require.NoError(t, err)
	require.False(t, fetched, "streaming video/audio/non-OpenAI image URLs must not be fetched by API host during token estimation")
	require.Greater(t, tokens, 4096*2+256+520)
}

func TestHappyWanAndPrimeSplitRateSettlementAndReceipts(t *testing.T) {
	// 1. happywan standard: 45s output + 45s input = 90s @ 720p (¥0.60/s -> ¥54.00).
	out45, in45 := 45.0, 45.0
	stdTask := &model.Task{
		Status: model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName:   ratio_setting.HappyWanVideoModel,
			UpstreamModelName: ratio_setting.HappyWanVideoModel,
		},
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: ratio_setting.HappyWanVideoModel,
				BillingCurrency: "CNY",
				ModelPrice:      0.30,
				GroupRatio:      1.0,
				PerCallBilling:  true,
			},
		},
	}
	stdRes := &rc.TaskInfo{
		BillableSeconds:       90.0,
		BillableOutputSeconds: &out45,
		BillableInputSeconds:  &in45,
		BillingResolution:     "720P",
	}
	stdQuota, err := wan3FinalQuota(stdTask, stdRes)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(54.0*common.QuotaPerUnit), stdQuota)
	stdTask.Quota = stdQuota
	attachWan3VideoSecondBilling(stdTask, stdRes, stdQuota)
	stdReceipt := model.PublicTaskVideoSecondBilling(stdTask)
	require.NotNil(t, stdReceipt)
	require.Equal(t, 0.6, stdReceipt["output_price_cny"])
	require.NotContains(t, stdReceipt, "video_input_price_cny")
	require.Equal(t, 54.0, stdReceipt["settled_amount_cny"])

	// Exceeding 91s cap fails closed.
	_, err = wan3FinalQuota(stdTask, &rc.TaskInfo{BillableSeconds: 92.0, BillingResolution: "480P"})
	require.Error(t, err)

	// 2. happywan-prime with reference video: 5s output @ ¥0.90/s + 10s input @ ¥0.54/s = ¥9.90.
	out5, in10 := 5.0, 10.0
	primeTask := &model.Task{
		Status: model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName:   ratio_setting.HappyWanVideoPrimeModel,
			UpstreamModelName: ratio_setting.HappyWanVideoPrimeModel,
		},
		Data: []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/v.mp4"},"usage":{"duration":15.0,"output_video_duration":5.0,"input_video_duration":10.0,"SR":720}}`),
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			BillingContext: &model.TaskBillingContext{
				OriginModelName:     ratio_setting.HappyWanVideoPrimeModel,
				BillingCurrency:     "CNY",
				ModelPrice:          0.45,
				DowngradeModelPrice: 0.30,
				GroupRatio:          1.0,
				PerCallBilling:      true,
			},
		},
	}
	primeRes := &rc.TaskInfo{
		BillableSeconds:       15.0,
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in10,
		BillingResolution:     "720P",
	}
	primeQuota, err := wan3FinalQuota(primeTask, primeRes)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(9.90*common.QuotaPerUnit), primeQuota)
	primeTask.Quota = primeQuota
	attachWan3VideoSecondBilling(primeTask, primeRes, primeQuota)
	primeReceipt := model.PublicTaskVideoSecondBilling(primeTask)
	require.NotNil(t, primeReceipt)
	require.Equal(t, "720p", primeReceipt["resolution"])
	require.Equal(t, 5.0, primeReceipt["output_seconds"])
	require.Equal(t, 10.0, primeReceipt["input_video_seconds"])
	require.Equal(t, 0.9, primeReceipt["output_price_cny"])
	require.Equal(t, 0.54, primeReceipt["video_input_price_cny"])
	require.Equal(t, 9.9, primeReceipt["settled_amount_cny"])

	// Historical fallback (without persisted VideoSecondBilling) reconciles the same split receipt.
	primeTask.PrivateData.BillingContext.VideoSecondBilling = nil
	reconstructed := model.PublicTaskVideoSecondBilling(primeTask)
	require.NotNil(t, reconstructed)
	require.Equal(t, 0.9, reconstructed["output_price_cny"])
	require.Equal(t, 0.54, reconstructed["video_input_price_cny"])
	require.Equal(t, 9.9, reconstructed["settled_amount_cny"])

	// 3. happywan-prime without reference video omits video_input_price_cny.
	in0 := 0.0
	noRefRes := &rc.TaskInfo{
		BillableSeconds:       5.0,
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in0,
		BillingResolution:     "1080P",
	}
	noRefQuota, err := wan3FinalQuota(primeTask, noRefRes)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(9.0*common.QuotaPerUnit), noRefQuota)
	primeTask.Quota = noRefQuota
	attachWan3VideoSecondBilling(primeTask, noRefRes, noRefQuota)
	noRefReceipt := model.PublicTaskVideoSecondBilling(primeTask)
	require.NotNil(t, noRefReceipt)
	require.Equal(t, 1.8, noRefReceipt["output_price_cny"])
	require.NotContains(t, noRefReceipt, "video_input_price_cny")

	// 4. happywan-prime fail-closed when positive input_video_duration lacks output_video_duration.
	_, err = wan3FinalQuota(primeTask, &rc.TaskInfo{
		BillableSeconds:      15.0,
		BillableInputSeconds: &in10,
		BillingResolution:    "720P",
	})
	require.Error(t, err)

	// 5. happywan-prime downgrade to happywan applies only when strictly cheaper.
	downgradedOutOnly, err := wan3FinalQuota(primeTask, &rc.TaskInfo{
		BillableSeconds:       5.0,
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in0,
		BillingResolution:     "720P",
		ServedModel:           ratio_setting.HappyWanVideoModel,
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(3.0*common.QuotaPerUnit), downgradedOutOnly)

	out2, in40 := 2.0, 40.0
	inputHeavyDowngrade, err := wan3FinalQuota(primeTask, &rc.TaskInfo{
		BillableSeconds:       42.0,
		BillableOutputSeconds: &out2,
		BillableInputSeconds:  &in40,
		BillingResolution:     "720P",
		ServedModel:           ratio_setting.HappyWanVideoModel,
	})
	require.NoError(t, err)
	// Prime: 2*0.90 + 40*0.54 = ¥23.40; standard would be 42*0.60 = ¥25.20 -> must NOT overcharge.
	require.Equal(t, common.QuotaFromFloat(23.40*common.QuotaPerUnit), inputHeavyDowngrade)

	// 6. Rate-equal models (happywan / wan3.0-video) never fail settlement when split sum drifts slightly.
	outDrift, inDrift := 4.83, 5.03
	driftQuota, err := wan3FinalQuota(stdTask, &rc.TaskInfo{
		BillableSeconds:       9.87,
		BillableOutputSeconds: &outDrift,
		BillableInputSeconds:  &inDrift,
		BillingResolution:     "720P",
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(9.87*0.60*common.QuotaPerUnit), driftQuota)

	// 7. Split-rate happywan-prime with a submitted reference video fails closed when upstream omits split usage.
	primeRefTask := *primeTask
	primeRefTask.PrivateData.ReferenceMediaKinds = []string{"video"}
	_, err = wan3FinalQuota(&primeRefTask, &rc.TaskInfo{
		BillableSeconds:   15.0,
		BillingResolution: "720P",
	})
	require.Error(t, err)

	// 8. Managed media task projection exposes validated https last_frame_url and strips hidden tasks.
	mediaResp := &dto.MediaTaskProjection{}
	lastFrameTask := &model.Task{
		Platform: constant.TaskPlatform("ali"),
		PrivateData: model.TaskPrivateData{
			LastFrameURL: "https://oss.example.com/last.jpg",
		},
	}
	attachManagedTaskLastFrameURL(mediaResp, lastFrameTask)
	require.Equal(t, `"https://oss.example.com/last.jpg"`, string(mediaResp.Metadata["last_frame_url"]))

	hiddenBody, err := ApplyVideoDeliveryResponse(
		[]byte(`{"status":"completed","video_url":"https://oss.example.com/v.mp4","metadata":{"url":"https://oss.example.com/v.mp4","last_frame_url":"https://oss.example.com/last.jpg"}}`),
		&model.Task{
			Platform:   constant.TaskPlatform("ali"),
			Status:     model.TaskStatusSuccess,
			Properties: model.Properties{Deleted: true},
		},
		"https://beeftv.cn/v1",
	)
	require.NoError(t, err)
	require.NotContains(t, string(hiddenBody), "last_frame_url")
}

func TestHappyWanPrime4KSDRAndHDRSettlementAndReceipts(t *testing.T) {
	// 1. 4K HDR 2s without reference video: 2 * 3.40 = ¥6.80.
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	task.Properties.OriginModelName = ratio_setting.HappyWanVideoPrimeModel
	task.Properties.UpstreamModelName = ratio_setting.HappyWanVideoPrimeModel
	task.Quota = 4000000 // ¥8.00 reserved
	task.PrivateData.WalletPreConsumed = 4000000
	task.PrivateData.OriginalReservedQuota = 4000000
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		OriginModelName:     ratio_setting.HappyWanVideoPrimeModel,
		BillingCurrency:     "CNY",
		PerCallBilling:      true,
		ModelPrice:          0.40,
		DowngradeModelPrice: 0.24,
		GroupRatio:          1,
		OtherRatios:         map[string]float64{"resolution-4K-HDR": 8.5, "seconds": 2},
		PreConsumed:         true,
	}
	task.Data = []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/4k-hdr.mp4"},"usage":{"duration":2.0,"output_video_duration":2.0,"input_video_duration":0.0,"SR":2160,"dynamic_range":"hdr"}}`)
	require.NoError(t, task.Update())

	out2, in0 := 2.0, 0.0
	task.Status = model.TaskStatusSuccess
	resultHDR := &rc.TaskInfo{
		Status:                model.TaskStatusSuccess,
		BillableSeconds:       2.0,
		BillableOutputSeconds: &out2,
		BillableInputSeconds:  &in0,
		BillingResolution:     "4K",
		BillingDynamicRange:   "hdr",
	}
	won, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, resultHDR)
	require.NoError(t, err)
	require.True(t, won)

	persisted := readTask(t, task.ID)
	require.Equal(t, common.QuotaFromFloat(6.80*common.QuotaPerUnit), persisted.Quota)
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "4k",
		"dynamic_range":      "hdr",
		"output_seconds":     2.0,
		"total_seconds":      2.0,
		"currency":           "CNY",
		"output_price_cny":   3.4,
		"settled_amount_cny": 6.8,
	}, persisted.PrivateData.BillingContext.VideoSecondBilling)
	require.Equal(t, persisted.PrivateData.BillingContext.VideoSecondBilling, model.PublicTaskVideoSecondBilling(persisted))

	// Historical reconstruction from task.Data (SR=2160 + dynamic_range=hdr) matches identically.
	persisted.PrivateData.BillingContext.VideoSecondBilling = nil
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "4k",
		"dynamic_range":      "hdr",
		"output_seconds":     2.0,
		"total_seconds":      2.0,
		"currency":           "CNY",
		"output_price_cny":   3.4,
		"settled_amount_cny": 6.8,
	}, model.PublicTaskVideoSecondBilling(persisted))

	// 2. 4K HDR 5s output + 5s reference video: 5*3.40 + 5*1.77 = ¥25.85 (NO HDR surcharge on input video).
	primeRef := &model.Task{
		Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			WalletMarket:        model.WalletMarketEnterprise,
			ReferenceMediaKinds: []string{"video"},
			BillingContext: &model.TaskBillingContext{
				OriginModelName:     ratio_setting.HappyWanVideoPrimeModel,
				BillingCurrency:     "CNY",
				PerCallBilling:      true,
				ModelPrice:          0.40,
				DowngradeModelPrice: 0.24,
				GroupRatio:          1,
			},
		},
	}
	out5, in5 := 5.0, 5.0
	hdrRefQuota, err := wan3FinalQuota(primeRef, &rc.TaskInfo{
		BillableSeconds:       10.0,
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in5,
		BillingResolution:     "4K",
		BillingDynamicRange:   "hdr",
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat((5*3.40+5*1.77)*common.QuotaPerUnit), hdrRefQuota)

	receipt := model.BuildWan3VideoSecondBillingForServedModelWithDynamicRange(
		primeRef.PrivateData.BillingContext,
		model.WalletMarketEnterprise,
		"4K", "hdr", "", 10.0, &out5, &in5,
	)
	require.Equal(t, "4k", receipt["resolution"])
	require.Equal(t, "hdr", receipt["dynamic_range"])
	require.Equal(t, 3.4, receipt["output_price_cny"])
	require.Equal(t, 1.77, receipt["video_input_price_cny"])

	// 3. 4K SDR 5s output + 5s reference video: 5*2.95 + 5*1.77 = ¥23.60.
	sdrRefQuota, err := wan3FinalQuota(primeRef, &rc.TaskInfo{
		BillableSeconds:       10.0,
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in5,
		BillingResolution:     "4K",
		BillingDynamicRange:   "sdr",
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat((5*2.95+5*1.77)*common.QuotaPerUnit), sdrRefQuota)

	// 4. Downgrade guard: 4K task on happywan-prime must NEVER downgrade to standard happywan.
	noDowngrade4K, err := wan3FinalQuota(primeRef, &rc.TaskInfo{
		BillableSeconds:       5.0,
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in0,
		BillingResolution:     "4K",
		BillingDynamicRange:   "sdr",
		ServedModel:           ratio_setting.HappyWanVideoModel,
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat((5*2.95)*common.QuotaPerUnit), noDowngrade4K)

	// 5. Fallback to frozen HDR reservation marker only when upstream omits dynamic_range.
	fallbackTask := &model.Task{
		Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: ratio_setting.HappyWanVideoPrimeModel,
				BillingCurrency: "CNY",
				PerCallBilling:  true,
				ModelPrice:      0.40,
				GroupRatio:      1,
				OtherRatios:     map[string]float64{"resolution-4K-HDR": 8.5},
			},
		},
	}
	fallbackQuota, err := wan3FinalQuota(fallbackTask, &rc.TaskInfo{
		BillableSeconds:       2.0,
		BillableOutputSeconds: &out2,
		BillableInputSeconds:  &in0,
		BillingResolution:     "4K",
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(6.80*common.QuotaPerUnit), fallbackQuota)

	// 6. Fail-closed checks: standard happywan rejects 4K; 1080P rejects hdr; invalid dynamic_range fails.
	stdTask := &model.Task{
		Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: ratio_setting.HappyWanVideoModel,
				BillingCurrency: "CNY",
				PerCallBilling:  true,
				ModelPrice:      0.24,
				GroupRatio:      1,
			},
		},
	}
	_, err = wan3FinalQuota(stdTask, &rc.TaskInfo{BillableSeconds: 5.0, BillingResolution: "4K"})
	require.Error(t, err)
	_, err = wan3FinalQuota(primeRef, &rc.TaskInfo{BillableSeconds: 5.0, BillableOutputSeconds: &out5, BillableInputSeconds: &in0, BillingResolution: "1080P", BillingDynamicRange: "hdr"})
	require.Error(t, err)
	_, err = wan3FinalQuota(primeRef, &rc.TaskInfo{BillableSeconds: 5.0, BillableOutputSeconds: &out5, BillableInputSeconds: &in0, BillingResolution: "4K", BillingDynamicRange: "dolby"})
	require.Error(t, err)
}
