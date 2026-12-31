package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestArkSeedAudioFinalQuotaUSD(t *testing.T) {
	prev := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prev })

	task := &model.Task{
		Platform: constant.TaskPlatformArkSeedAudio,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "ark-task-1",
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":        ratio_setting.ArkSeedAudioBillingMode,
					"rate_usd_per_minute": 0.22,
				},
			},
		},
	}
	q, err := arkSeedAudioFinalQuota(task, &relaycommon.TaskInfo{TaskID: "ark-task-1", BillableSeconds: 30})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(0.11*500000), q)
	require.InDelta(t, 0.11, task.PrivateData.BillingContext.VideoSecondBilling["output_price_usd"], 1e-6)
	_, hasCNY := task.PrivateData.BillingContext.VideoSecondBilling["output_price_cny"]
	require.False(t, hasCNY)

	// Missing rate_usd_per_minute must fail closed (never fall back to CNY).
	badTask := &model.Task{
		Platform: constant.TaskPlatformArkSeedAudio,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "ark-task-2",
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":        ratio_setting.ArkSeedAudioBillingMode,
					"rate_cny_per_minute": 1.0,
				},
			},
		},
	}
	_, err = arkSeedAudioFinalQuota(badTask, &relaycommon.TaskInfo{TaskID: "ark-task-2", BillableSeconds: 30})
	require.Error(t, err)
}

func TestMPSVideoFinalQuotaUSD(t *testing.T) {
	prev := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prev })

	task := &model.Task{
		Platform: constant.TaskPlatformMPSUpscale,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "mps-task-1",
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":        MPSVideoBillingMode,
					"rate_usd_per_minute": 0.30,
					"markup":              0.214,
					"source_seconds":      60.0,
				},
			},
		},
	}
	q, err := mpsVideoFinalQuota(task, &relaycommon.TaskInfo{TaskID: "mps-task-1", BillableSeconds: 30})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(0.15*500000), q)
	require.InDelta(t, 0.15, task.PrivateData.BillingContext.VideoSecondBilling["output_price_usd"], 1e-6)
	_, hasCNY := task.PrivateData.BillingContext.VideoSecondBilling["output_price_cny"]
	require.False(t, hasCNY)

	badTask := &model.Task{
		Platform: constant.TaskPlatformMPSUpscale,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "mps-task-2",
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":        MPSVideoBillingMode,
					"rate_cny_per_minute": 1.4,
					"markup":              1.0,
					"source_seconds":      60.0,
				},
			},
		},
	}
	_, err = mpsVideoFinalQuota(badTask, &relaycommon.TaskInfo{TaskID: "mps-task-2", BillableSeconds: 30})
	require.Error(t, err)
}

func TestTokenHub3DAndPrevisFinalQuotaUSD(t *testing.T) {
	prev := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prev })

	task3D := &model.Task{
		Platform: constant.TaskPlatformTokenHub3D,
		Data:     []byte(`{"result_credit_consumed": 10}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":     TokenHub3DBillingMode,
					"credit_price_usd": 0.025,
				},
			},
		},
	}
	q3D, err := tokenHub3DFinalQuota(task3D)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(0.25*500000), q3D)
	require.InDelta(t, 0.25, task3D.PrivateData.BillingContext.VideoSecondBilling["output_price_usd"], 1e-6)
	_, hasCNY := task3D.PrivateData.BillingContext.VideoSecondBilling["output_price_cny"]
	require.False(t, hasCNY)

	bad3D := &model.Task{
		Platform: constant.TaskPlatformTokenHub3D,
		Data:     []byte(`{"result_credit_consumed": 10}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":     TokenHub3DBillingMode,
					"credit_price_cny": 0.12,
				},
			},
		},
	}
	_, err = tokenHub3DFinalQuota(bad3D)
	require.Error(t, err)

	taskPrevis := &model.Task{
		Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisLiteModel},
		Data:       []byte(`{"render_duration": 60, "usage": {"input_tokens": 1000000, "cached_read_tokens": 0, "cache_write_tokens": 0, "output_tokens": 1000000}}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":          TokenHubPrevisBillingMode,
					"input_usd_per_m":       0.15,
					"cache_write_usd_per_m": 0.30,
					"cache_hit_usd_per_m":   0.015,
					"output_usd_per_m":      0.75,
					"render_usd_per_min":    0.05,
				},
			},
		},
	}
	qPrevis, err := tokenHubPrevisFinalQuota(taskPrevis, nil)
	require.NoError(t, err)
	// 0.15 + 0.75 + 0.05 = 0.95 USD
	require.Equal(t, common.QuotaFromFloat(0.95*500000), qPrevis)
	require.InDelta(t, 0.95, taskPrevis.PrivateData.BillingContext.VideoSecondBilling["output_price_usd"], 1e-6)
	_, hasCNY = taskPrevis.PrivateData.BillingContext.VideoSecondBilling["output_price_cny"]
	require.False(t, hasCNY)

	badPrevis := &model.Task{
		Properties: model.Properties{OriginModelName: ratio_setting.WandVegaPrevisLiteModel},
		Data:       []byte(`{"render_duration": 60, "usage": {"input_tokens": 1000000, "output_tokens": 1000000}}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":          TokenHubPrevisBillingMode,
					"input_cny_per_m":       0.7,
					"cache_write_cny_per_m": 1.4,
					"cache_hit_cny_per_m":   0.07,
					"output_cny_per_m":      3.5,
					"render_cny_per_min":    0.21,
				},
			},
		},
	}
	_, err = tokenHubPrevisFinalQuota(badPrevis, nil)
	require.Error(t, err)
}

func TestKlingV4FinalQuotaPreservesUSDCurrency(t *testing.T) {
	prev := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prev })

	task := &model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: "kling-4.5-preview",
				BillingCurrency: "USD",
				PreConsumed:     true,
				GroupRatio:      1,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "1080p",
					"output_seconds":   10.0,
					"output_price_usd": 0.22,
				},
			},
		},
	}
	q, receipt, err := klingV4FinalQuota(task, nil)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(2.2*500000), q)
	require.Equal(t, "USD", receipt["currency"])
	require.InDelta(t, 2.2, receipt["settled_amount_usd"], 1e-6)
	require.InDelta(t, 0.22, receipt["per_second_usd"], 1e-6)
	_, hasCNY := receipt["settled_amount_cny"]
	require.False(t, hasCNY)

	// USD task missing output_price_usd must fail closed (never fall back to output_price_cny).
	badTask := &model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: "kling-4.5-preview",
				BillingCurrency: "USD",
				PreConsumed:     true,
				GroupRatio:      1,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "1080p",
					"output_seconds":   10.0,
					"output_price_cny": 1.2,
				},
			},
		},
	}
	_, _, err = klingV4FinalQuota(badTask, nil)
	require.Error(t, err)
}

func TestGlobalUSDVideoEmptyPricebookFailsClosed(t *testing.T) {
	prev := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(prev)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{}`))

	_, ok := ratio_setting.ResolveGlobalUSDVideoModel("kling-4.5-preview")
	require.False(t, ok)
	_, ok = ratio_setting.ResolveGlobalUSDModelPrice("deepseek-v4-pro")
	require.False(t, ok)
}

func TestArkSeed3DGlobalUSDPricingAndFinalQuota(t *testing.T) {
	prevQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQuota })

	prevPB := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(prevPB)) })
	// GlobalUSDPricebook stores USD per 1M tokens (unit="million_tokens"), e.g. $12 / 1M tokens -> $0.012 / 1K tokens.
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"doubao-seed3d-3.0": {"mode": "per_request", "per_request_usd": 12.0}
	}`))

	perK, ok := ratio_setting.ArkSeed3DTokenPricePerKForMarket(ratio_setting.ArkSeed3DModel, model.WalletMarketGlobal)
	require.True(t, ok)
	require.InDelta(t, 0.012, perK, 1e-9)

	taskUSD := &model.Task{
		TaskID:   "task_seed3d_usd",
		Platform: constant.TaskPlatformArkSeed3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"id":"cgt_usd","status":"succeeded","content":{"file_url":"https://tos.example.com/a.zip"},"usage":{"total_tokens":58000,"completion_tokens_details":{"geometry_tokens":34000,"texture_tokens":24000}}}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":          ArkSeed3DBillingMode,
					"token_price_per_k_usd": perK,
				},
			},
		},
	}
	q, err := ArkSeed3DFinalQuota(taskUSD)
	require.NoError(t, err)
	// 58k tokens * $0.012 / 1k = $0.696
	require.Equal(t, common.QuotaFromFloat(0.696*500000), q)
	require.InDelta(t, 0.696, taskUSD.PrivateData.BillingContext.VideoSecondBilling["output_price_usd"], 1e-6)
	_, hasCNY := taskUSD.PrivateData.BillingContext.VideoSecondBilling["output_price_cny"]
	require.False(t, hasCNY)

	// Missing token_price_per_k_usd must fail closed (never fall back to CNY).
	badUSD := &model.Task{
		TaskID:   "task_seed3d_usd_bad",
		Platform: constant.TaskPlatformArkSeed3D,
		Status:   model.TaskStatusSuccess,
		Data:     taskUSD.Data,
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "USD",
				VideoSecondBilling: map[string]any{
					"billing_mode":          ArkSeed3DBillingMode,
					"token_price_per_k_cny": 0.08,
				},
			},
		},
	}
	_, err = ArkSeed3DFinalQuota(badUSD)
	require.Error(t, err)
}
