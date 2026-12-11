package model

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestPublicTaskVideoSecondBillingWan3VODAndAli(t *testing.T) {
	vodRef := &Task{
		TaskID: "task_wan3_ref",
		Action: constant.TaskActionImage2Video,
		Status: TaskStatusSuccess,
		Quota:  8505000, // 0.405 * 1 * 2 * 21 * 500000
		Properties: Properties{
			OriginModelName:   "wan3.0-video",
			UpstreamModelName: "vod/Wan/3.0",
		},
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingContext: &TaskBillingContext{
				OriginModelName: "wan3.0-video",
				BillingCurrency: "CNY",
				ModelPrice:      0.405,
				GroupRatio:      1,
				PerCallBilling:  true,
			},
		},
		Data: []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Image","Usage":"Reference"},{"Category":"Video","Usage":"Reference"},{"Category":"Audio","Usage":"Reference"}],"OutputConfig":{"Duration":10,"Resolution":"720P"}},"Output":{"Usage":{"InputSeconds":11,"OutputSeconds":10,"TotalSeconds":21}}}}}`),
	}
	require.Equal(t, map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          "720p",
		"output_seconds":      10.0,
		"input_video_seconds": 11.0,
		"total_seconds":       21.0,
		"currency":            "CNY",
		"output_price_cny":    0.81,
		"settled_amount_cny":  17.01,
	}, PublicTaskVideoSecondBilling(vodRef))
	require.Equal(t, constant.TaskActionReferenceGenerate, PublicTaskAction(vodRef))

	// Historical VOD reference tasks stored with legacy generate/textGenerate also remap.
	for _, legacyAction := range []string{"", constant.TaskActionGenerate, constant.TaskActionTextGenerate} {
		legacyVOD := *vodRef
		legacyVOD.Action = legacyAction
		require.Equal(t, constant.TaskActionReferenceGenerate, PublicTaskAction(&legacyVOD))
	}

	// Frame-only VOD task stays image2video and omits input_video_seconds.
	vodFrame := &Task{
		Action:     constant.TaskActionImage2Video,
		Status:     TaskStatusSuccess,
		Quota:      2025000, // 0.405 * 1 * 2 * 5 * 500000
		Properties: Properties{OriginModelName: "wan3.0-video"},
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingContext: &TaskBillingContext{
				OriginModelName: "wan3.0-video",
				BillingCurrency: "CNY",
				ModelPrice:      0.405,
				GroupRatio:      1,
			},
		},
		Data: []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Image","Usage":"FirstFrame"}],"OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"Usage":{"InputSeconds":0,"OutputSeconds":5,"TotalSeconds":5}}}}}`),
	}
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "720p",
		"output_seconds":     5.0,
		"total_seconds":      5.0,
		"currency":           "CNY",
		"output_price_cny":   0.81,
		"settled_amount_cny": 4.05,
	}, PublicTaskVideoSecondBilling(vodFrame))
	require.Equal(t, constant.TaskActionImage2Video, PublicTaskAction(vodFrame))

	// Positive InputSeconds without explicit reference FileInfos must not mislabel action.
	noFileInfos := *vodFrame
	noFileInfos.Action = constant.TaskActionTextGenerate
	noFileInfos.Quota = common.QuotaFromFloat(0.405 * 1 * 1 * 8.5 * common.QuotaPerUnit)
	noFileInfos.Data = []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Resolution":"480P"}},"Output":{"Usage":{"InputSeconds":3.5,"OutputSeconds":5,"TotalSeconds":8.5}}}}}`)
	require.Equal(t, constant.TaskActionTextGenerate, PublicTaskAction(&noFileInfos))

	// Global USD market uses output_price_usd and never labels USD as CNY.
	vodGlobal := *vodRef
	vodGlobal.Quota = common.QuotaFromFloat(0.05972218 * 1 * 1 * 8.5 * common.QuotaPerUnit)
	vodGlobal.PrivateData = TaskPrivateData{
		WalletMarket: WalletMarketGlobal,
		BillingContext: &TaskBillingContext{
			OriginModelName: "wan3.0-video",
			BillingCurrency: "USD",
			ModelPrice:      0.05972218,
			GroupRatio:      1,
		},
	}
	vodGlobal.Data = []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Resolution":"480P"}},"Output":{"Usage":{"InputSeconds":3.5,"OutputSeconds":5,"TotalSeconds":8.5}}}}}`)
	gotGlobal := PublicTaskVideoSecondBilling(&vodGlobal)
	require.Equal(t, map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          "480p",
		"output_seconds":      5.0,
		"input_video_seconds": 3.5,
		"total_seconds":       8.5,
		"currency":            "USD",
		"output_price_usd":    0.059722,
		"settled_amount_usd":  0.507638,
	}, gotGlobal)
	require.NotContains(t, gotGlobal, "output_price_cny")

	// Mismatched split falls back cleanly to total_seconds only.
	vodMismatch := *vodFrame
	vodMismatch.Quota = common.QuotaFromFloat(0.405 * 1 * 4 * 12 * common.QuotaPerUnit)
	vodMismatch.Data = []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Resolution":"1080P"}},"Output":{"Usage":{"InputSeconds":4,"OutputSeconds":5,"TotalSeconds":12}}}}}`)
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "1080p",
		"total_seconds":      12.0,
		"currency":           "CNY",
		"output_price_cny":   1.62,
		"settled_amount_cny": 19.44,
	}, PublicTaskVideoSecondBilling(&vodMismatch))

	// Ali Wan 3 usage (total duration + SR, int or string). Historical Ali poll
	// payloads carry no input media metadata, so their stored action stays intact.
	for _, sr := range []string{`720`, `"720"`} {
		aliTask := &Task{
			Action:     constant.TaskActionGenerate,
			Status:     TaskStatusSuccess,
			Quota:      common.QuotaFromFloat(0.33907 * 0.8 * 2 * 6.5 * common.QuotaPerUnit),
			Properties: Properties{OriginModelName: "wan3.0-video"},
			PrivateData: TaskPrivateData{
				WalletMarket: WalletMarketDomestic,
				BillingContext: &TaskBillingContext{
					OriginModelName: "wan3.0-video",
					ModelPrice:      0.33907,
					GroupRatio:      0.8,
				},
			},
			Data: []byte(`{"output":{"task_status":"SUCCEEDED"},"usage":{"duration":6.5,"SR":` + sr + `}}`),
		}
		require.Equal(t, map[string]any{
			"billing_mode":       "video_seconds",
			"resolution":         "720p",
			"total_seconds":      6.5,
			"currency":           "CNY",
			"output_price_cny":   0.542512,
			"settled_amount_cny": 3.526328,
		}, PublicTaskVideoSecondBilling(aliTask))
		require.Equal(t, constant.TaskActionGenerate, PublicTaskAction(aliTask))
	}

	// Partial stored Wan 3 VideoSecondBilling falls back instead of returning an incomplete receipt.
	partialStored := *vodRef
	partialStored.PrivateData.BillingContext = &TaskBillingContext{
		OriginModelName:    "wan3.0-video",
		BillingCurrency:    "CNY",
		ModelPrice:         0.405,
		GroupRatio:         1,
		VideoSecondBilling: map[string]any{"billing_mode": "video_seconds", "resolution": "720p"},
	}
	require.Equal(t, 21.0, PublicTaskVideoSecondBilling(&partialStored)["total_seconds"])

	// Funding shortfall or quota mismatch suppresses breakdown so it never contradicts charged_quota.
	shortfallHistorical := *vodRef
	shortfallHistorical.PrivateData.BillingShortfallQuota = 500000
	require.Nil(t, PublicTaskVideoSecondBilling(&shortfallHistorical))

	shortfallStored := *vodRef
	shortfallStored.PrivateData.BillingShortfallQuota = 500000
	shortfallStored.PrivateData.BillingContext = &TaskBillingContext{
		OriginModelName: "wan3.0-video",
		VideoSecondBilling: map[string]any{
			"billing_mode":     "video_seconds",
			"resolution":       "720p",
			"total_seconds":    21.0,
			"output_price_cny": 0.81,
		},
	}
	require.Nil(t, PublicTaskVideoSecondBilling(&shortfallStored))

	mismatchedQuota := *vodRef
	mismatchedQuota.Quota = 7000000
	require.Nil(t, PublicTaskVideoSecondBilling(&mismatchedQuota))

	// Non-terminal / failed tasks never emit settled Wan 3 seconds.
	for _, status := range []TaskStatus{TaskStatusQueued, TaskStatusInProgress, TaskStatusFailure} {
		pending := *vodRef
		pending.Status = status
		require.Nil(t, PublicTaskVideoSecondBilling(&pending))
	}

	// Combined reference + output seconds > 30s (e.g. 16s input + 15s output = 31s)
	// must build and project receipts cleanly, while values > 46s or NaN are rejected.
	vodRef31 := *vodRef
	vodRef31.Quota = common.QuotaFromFloat(0.405 * 1 * 2 * 31 * common.QuotaPerUnit)
	vodRef31.Data = []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Video","Usage":"Reference"}],"OutputConfig":{"Duration":15,"Resolution":"720P"}},"Output":{"Usage":{"InputSeconds":16,"OutputSeconds":15,"TotalSeconds":31}}}}}`)
	require.Equal(t, map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          "720p",
		"output_seconds":      15.0,
		"input_video_seconds": 16.0,
		"total_seconds":       31.0,
		"currency":            "CNY",
		"output_price_cny":    0.81,
		"settled_amount_cny":  25.11,
	}, PublicTaskVideoSecondBilling(&vodRef31))

	aliRef31 := &Task{
		Action:     constant.TaskActionGenerate,
		Status:     TaskStatusSuccess,
		Quota:      common.QuotaFromFloat(0.405 * 1 * 2 * 31 * common.QuotaPerUnit),
		Properties: Properties{OriginModelName: "wan3.0-video"},
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingContext: &TaskBillingContext{
				OriginModelName: "wan3.0-video",
				BillingCurrency: "CNY",
				ModelPrice:      0.405,
				GroupRatio:      1,
			},
		},
		Data: []byte(`{"output":{"task_status":"SUCCEEDED"},"usage":{"duration":31,"SR":720}}`),
	}
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "720p",
		"total_seconds":      31.0,
		"currency":           "CNY",
		"output_price_cny":   0.81,
		"settled_amount_cny": 25.11,
	}, PublicTaskVideoSecondBilling(aliRef31))

	vodOverCap := *vodRef
	vodOverCap.Quota = common.QuotaFromFloat(0.405 * 1 * 2 * 47 * common.QuotaPerUnit)
	vodOverCap.Data = []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Resolution":"720P"}},"Output":{"Usage":{"InputSeconds":17,"OutputSeconds":30,"TotalSeconds":47}}}}}`)
	require.Nil(t, PublicTaskVideoSecondBilling(&vodOverCap))

	aliOverCap := *aliRef31
	aliOverCap.Quota = common.QuotaFromFloat(0.405 * 1 * 2 * 47 * common.QuotaPerUnit)
	aliOverCap.Data = []byte(`{"output":{"task_status":"SUCCEEDED"},"usage":{"duration":47,"SR":720}}`)
	require.Nil(t, PublicTaskVideoSecondBilling(&aliOverCap))

	require.Nil(t, BuildWan3VideoSecondBillingForServedModel(vodRef.PrivateData.BillingContext, WalletMarketEnterprise, "720P", "", 47, nil, nil))
	require.Nil(t, BuildWan3VideoSecondBillingForServedModel(vodRef.PrivateData.BillingContext, WalletMarketEnterprise, "720P", "", math.NaN(), nil, nil))
}

func TestSanitizeVideoSecondBillingPreservesPerSecondAndDropsInternalModes(t *testing.T) {
	// tokenhub / fal / vod vega retain per_second_cny while stripping internal keys.
	vega := &Task{
		PrivateData: TaskPrivateData{
			BillingContext: &TaskBillingContext{
				VideoSecondBilling: map[string]any{
					"billing_mode":    "video_seconds",
					"resolution":      "720p",
					"output_seconds":  5,
					"currency":        "CNY",
					"per_second_cny":  1.2,
					"reference_count": 2,
					"provider":        "tokenhub",
				},
			},
		},
	}
	require.Equal(t, map[string]any{
		"billing_mode":   "video_seconds",
		"resolution":     "720p",
		"output_seconds": 5,
		"currency":       "CNY",
		"per_second_cny": 1.2,
	}, PublicTaskVideoSecondBilling(vega))

	// Internal invoice / MPS supplier modes and mode-less maps carrying prices or
	// procurement keys fail closed on customer projections.
	for _, internal := range []map[string]any{
		{"billing_mode": "fal_invoice", "usd_cny": 7.1, "reserve_usd": 0.6, "markup": 1.5, "currency": "CNY"},
		{"billing_mode": "mps_video_seconds", "rate_cny_per_minute": 3.0, "markup": 1.5, "output_seconds": 6, "output_price_cny": 0.45, "output_ext": "mp4"},
		{"output_price_cny": 0.5, "provider": "laoli", "markup": 1.5},
		{"output_price_cny": 0.5, "output_seconds": 5},
	} {
		task := &Task{PrivateData: TaskPrivateData{BillingContext: &TaskBillingContext{VideoSecondBilling: internal}}}
		require.Nil(t, PublicTaskVideoSecondBilling(task))
	}
}

func TestFormatUserLogsSanitizesVideoSecondBillingAcrossAllCustomerEndpoints(t *testing.T) {
	laoliLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"video_second_billing": map[string]any{
				"billing_mode":     "video_seconds",
				"resolution":       "720p",
				"output_seconds":   4,
				"output_price_cny": 0.99,
				"provider":         "laoli",
				"price_version":    "internal-v1",
				"input_price_cny":  0.55,
			},
		}),
	}
	tokenhubLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"video_second_billing": map[string]any{
				"billing_mode":    "video_seconds",
				"resolution":      "1080p",
				"output_seconds":  5,
				"currency":        "CNY",
				"per_second_cny":  1.2,
				"reference_count": 1,
			},
		}),
	}
	falLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"video_second_billing": map[string]any{
				"billing_mode": "fal_invoice",
				"usd_cny":      7.1,
				"reserve_usd":  0.6,
				"markup":       1.5,
				"currency":     "CNY",
			},
		}),
	}
	mpsLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"video_second_billing": map[string]any{
				"billing_mode":        "mps_video_seconds",
				"rate_cny_per_minute": 3.0,
				"markup":              1.5,
				"output_seconds":      6,
				"output_price_cny":    0.45,
			},
		}),
	}
	invalidLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketDomestic,
		Other:  `{"video_second_billing":"corrupt"}`,
	}
	shortfallLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"billing_shortfall_quota": 500000,
			"video_second_billing": map[string]any{
				"billing_mode":     "video_seconds",
				"resolution":       "720p",
				"total_seconds":    21,
				"output_price_cny": 0.81,
			},
		}),
	}

	formatUserLogs([]*Log{laoliLog, tokenhubLog, falLog, mpsLog, invalidLog, shortfallLog}, 0)

	laoliOther, err := common.StrToMap(laoliLog.Other)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"billing_mode":     "video_seconds",
		"resolution":       "720p",
		"output_seconds":   float64(4),
		"output_price_cny": 0.99,
	}, laoliOther["video_second_billing"])
	require.NotContains(t, laoliLog.Other, "laoli")
	require.NotContains(t, laoliLog.Other, "price_version")
	require.NotContains(t, laoliLog.Other, "input_price_cny")

	tokenhubOther, err := common.StrToMap(tokenhubLog.Other)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"billing_mode":   "video_seconds",
		"resolution":     "1080p",
		"output_seconds": float64(5),
		"currency":       "CNY",
		"per_second_cny": 1.2,
	}, tokenhubOther["video_second_billing"])

	for _, scrubbed := range []*Log{falLog, mpsLog, invalidLog, shortfallLog} {
		other, err := common.StrToMap(scrubbed.Other)
		require.NoError(t, err)
		require.NotContains(t, other, "video_second_billing")
		for _, forbidden := range []string{"fal_invoice", "usd_cny", "reserve_usd", "markup", "mps_video_seconds", "rate_cny_per_minute"} {
			require.NotContains(t, scrubbed.Other, forbidden)
		}
	}
}

func TestProjectTaskUsageLogsProjectsWan3SecondBilling(t *testing.T) {
	db := setupConsumeLogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))

	task := Task{
		TaskID:    "task_wan3_usage",
		UserId:    2,
		ChannelId: 459,
		Group:     "企业",
		Quota:     8505000,
		Status:    TaskStatusSuccess,
		Action:    constant.TaskActionImage2Video,
		Properties: Properties{
			OriginModelName:   "wan3.0-video",
			UpstreamModelName: "vod/Wan/3.0",
		},
		PrivateData: TaskPrivateData{
			WalletMarket:     WalletMarketEnterprise,
			TokenId:          9,
			FundingRequestID: "legacy-req-wan3",
			BillingState:     TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "wan3.0-video",
				BillingCurrency: "CNY",
				ModelPrice:      0.405,
				GroupRatio:      1,
				PerCallBilling:  true,
			},
		},
		Data: []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":10,"Resolution":"720P"}},"Output":{"Usage":{"InputSeconds":11,"OutputSeconds":10,"TotalSeconds":21}}}}}`),
	}
	require.NoError(t, db.Create(&task).Error)

	falTask := Task{
		TaskID:     "task_fal_live",
		UserId:     2,
		ChannelId:  445,
		Group:      "企业",
		Quota:      100000,
		Status:     TaskStatusSuccess,
		Properties: Properties{OriginModelName: "topaz-video"},
		PrivateData: TaskPrivateData{
			WalletMarket:     WalletMarketEnterprise,
			TokenId:          9,
			FundingRequestID: "req-fal-live",
			BillingState:     TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "topaz-video",
				VideoSecondBilling: map[string]any{
					"billing_mode": "fal_invoice",
					"usd_cny":      7.1,
					"markup":       1.5,
				},
			},
		},
	}
	require.NoError(t, db.Create(&falTask).Error)

	// (a) Modern video_submission reserve log with live Wan 3 task.
	t.Run("video_submission_live_task", func(t *testing.T) {
		reserveKey := "video-reserve:task_wan3_usage"
		log := &Log{
			UserId:     2,
			ChannelId:  459,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "http-req-wan3",
			Type:       LogTypeConsume,
			Quota:      12150000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_wan3_usage"}`,
			BillingKey: &reserveKey,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{log}))
		require.Equal(t, 8505000, log.Quota)
		other, err := common.StrToMap(log.Other)
		require.NoError(t, err)
		require.Equal(t, map[string]any{
			"billing_mode":        "video_seconds",
			"resolution":          "720p",
			"output_seconds":      10.0,
			"input_video_seconds": 11.0,
			"total_seconds":       21.0,
			"currency":            "CNY",
			"output_price_cny":    0.81,
			"settled_amount_cny":  17.01,
		}, other["video_second_billing"])
	})

	// (b) Legacy is_task log matched via request_id / FundingRequestID.
	t.Run("legacy_is_task_live_task", func(t *testing.T) {
		log := &Log{
			UserId:    2,
			ChannelId: 459,
			TokenId:   9,
			Group:     "企业",
			Market:    WalletMarketEnterprise,
			RequestId: "legacy-req-wan3",
			Type:      LogTypeConsume,
			Quota:     12150000,
			Other:     `{"is_task":true}`,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{log}))
		require.Equal(t, 8505000, log.Quota)
		other, err := common.StrToMap(log.Other)
		require.NoError(t, err)
		require.Equal(t, 21.0, other["video_second_billing"].(map[string]any)["total_seconds"])
	})

	// (c) Live task whose sanitized receipt is nil deletes stale raw video_second_billing.
	t.Run("live_task_deletes_internal_video_second_billing", func(t *testing.T) {
		reserveKey := "video-reserve:task_fal_live"
		log := &Log{
			UserId:     2,
			ChannelId:  445,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-fal-live",
			Type:       LogTypeConsume,
			Quota:      200000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_fal_live","video_second_billing":{"billing_mode":"fal_invoice","usd_cny":7.1,"markup":1.5}}`,
			BillingKey: &reserveKey,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{log}))
		other, err := common.StrToMap(log.Other)
		require.NoError(t, err)
		require.NotContains(t, other, "video_second_billing")
	})

	// (d) Pruned task with adjustment carrying raw private billing fields keeps allow-list only.
	t.Run("pruned_task_adjustment_sanitizes_raw_map", func(t *testing.T) {
		reserveKey := "video-reserve:task_pruned_sec"
		termKey := "video-terminal:task_pruned_sec"
		reserve := Log{
			UserId:     2,
			ChannelId:  55,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-pruned-sec",
			Type:       LogTypeConsume,
			Quota:      2000000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_pruned_sec","video_second_billing":{"billing_mode":"video_seconds","output_seconds":4,"output_price_cny":0.99,"provider":"laoli"}}`,
			BillingKey: &reserveKey,
		}
		term := Log{
			UserId:     2,
			ChannelId:  55,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-pruned-sec",
			Type:       LogTypeRefund,
			Quota:      20000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_pruned_sec","actual_quota":1980000,"video_second_billing":{"billing_mode":"video_seconds","resolution":"720p","output_seconds":4,"output_price_cny":0.99,"provider":"laoli","markup":1.5}}`,
			BillingKey: &termKey,
		}
		require.NoError(t, db.Create(&reserve).Error)
		require.NoError(t, db.Create(&term).Error)
		require.NoError(t, projectTaskUsageLogs([]*Log{&reserve}))
		require.Equal(t, 1980000, reserve.Quota)
		other, err := common.StrToMap(reserve.Other)
		require.NoError(t, err)
		require.Equal(t, map[string]any{
			"billing_mode":     "video_seconds",
			"resolution":       "720p",
			"output_seconds":   float64(4),
			"output_price_cny": 0.99,
		}, other["video_second_billing"])
		require.NotContains(t, reserve.Other, "laoli")
		require.NotContains(t, reserve.Other, "markup")
	})

	// (d2) Pruned task adjustment with billing shortfall suppresses video_second_billing.
	t.Run("pruned_task_shortfall_suppresses_breakdown", func(t *testing.T) {
		reserveKey := "video-reserve:task_pruned_shortfall"
		termKey := "video-terminal:task_pruned_shortfall"
		reserve := Log{
			UserId:     2,
			ChannelId:  459,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-pruned-shortfall",
			Type:       LogTypeConsume,
			Quota:      1000000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_pruned_shortfall"}`,
			BillingKey: &reserveKey,
		}
		term := Log{
			UserId:     2,
			ChannelId:  459,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-pruned-shortfall",
			Type:       LogTypeConsume,
			Quota:      500000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_pruned_shortfall","actual_quota":2000000,"billing_shortfall_quota":500000,"video_second_billing":{"billing_mode":"video_seconds","resolution":"720p","total_seconds":21,"output_price_cny":0.81}}`,
			BillingKey: &termKey,
		}
		require.NoError(t, db.Create(&reserve).Error)
		require.NoError(t, db.Create(&term).Error)
		require.NoError(t, projectTaskUsageLogs([]*Log{&reserve}))
		other, err := common.StrToMap(reserve.Other)
		require.NoError(t, err)
		require.NotContains(t, other, "video_second_billing")
	})

	// (e) Pruned task with NO adjustment still scrubs private fields on reserve row.
	t.Run("pruned_task_without_adjustment_fails_closed", func(t *testing.T) {
		reserveKey := "video-reserve:task_pruned_no_adj"
		reserve := &Log{
			UserId:     2,
			ChannelId:  445,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-pruned-no-adj",
			Type:       LogTypeConsume,
			Quota:      500000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_pruned_no_adj","video_second_billing":{"billing_mode":"fal_invoice","usd_cny":7.1,"reserve_usd":0.6,"markup":1.5}}`,
			BillingKey: &reserveKey,
		}
		require.NoError(t, projectTaskUsageLogs([]*Log{reserve}))
		other, err := common.StrToMap(reserve.Other)
		require.NoError(t, err)
		require.NotContains(t, other, "video_second_billing")
		require.NotContains(t, reserve.Other, "fal_invoice")
		require.NotContains(t, reserve.Other, "usd_cny")
	})

	// (f) Admin projection retains raw operator billing forensics while still filling Wan 3 fallback.
	t.Run("admin_projection_retains_operator_billing_evidence", func(t *testing.T) {
		falKey := "video-reserve:task_fal_live"
		falLog := &Log{
			UserId:     2,
			ChannelId:  445,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "req-fal-live",
			Type:       LogTypeConsume,
			Quota:      200000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_fal_live"}`,
			BillingKey: &falKey,
		}
		wanKey := "video-reserve:task_wan3_usage"
		wanLog := &Log{
			UserId:     2,
			ChannelId:  459,
			TokenId:    9,
			Group:      "企业",
			Market:     WalletMarketEnterprise,
			RequestId:  "http-req-wan3",
			Type:       LogTypeConsume,
			Quota:      12150000,
			Other:      `{"is_task":true,"video_submission":true,"task_id":"task_wan3_usage"}`,
			BillingKey: &wanKey,
		}
		require.NoError(t, projectTaskUsageLogsForAdmin([]*Log{falLog, wanLog}))
		falOther, err := common.StrToMap(falLog.Other)
		require.NoError(t, err)
		require.Equal(t, map[string]any{
			"billing_mode": "fal_invoice",
			"usd_cny":      7.1,
			"markup":       1.5,
		}, falOther["video_second_billing"])
		wanOther, err := common.StrToMap(wanLog.Other)
		require.NoError(t, err)
		require.Equal(t, 21.0, wanOther["video_second_billing"].(map[string]any)["total_seconds"])
	})
}

func TestPublicTaskVideoSecondBillingAllChannelsTokenAndMPS(t *testing.T) {
	// BytePlus / Doubao token-billed Seedance historical task.
	byteplusTask := &Task{
		TaskID:   "task_byteplus_seedance",
		Platform: constant.TaskPlatform("54"),
		Action:   constant.TaskActionGenerate,
		Status:   TaskStatusSuccess,
		Quota:    1342500, // int(120946 * 11.1)
		Properties: Properties{
			OriginModelName:   "seedance-2.0-fast",
			UpstreamModelName: "dreamina-seedance-2-0-fast-260128",
		},
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingState: TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "seedance-2.0-fast",
				BillingCurrency: "CNY",
				ModelRatio:      11.1,
				GroupRatio:      1,
			},
		},
		Data: []byte(`{"resolution":"480p","duration":5,"usage":{"total_tokens":120946,"completion_tokens":120946}}`),
	}
	require.Equal(t, map[string]any{
		"billing_mode":          "video_tokens",
		"resolution":            "480p",
		"output_seconds":        5.0,
		"total_tokens":          120946,
		"currency":              "CNY",
		"price_per_million_cny": 22.2,
		"settled_amount_cny":    2.685,
	}, PublicTaskVideoSecondBilling(byteplusTask))

	// Global USD token-billed video uses price_per_million_usd and settled_amount_usd.
	usdTokenTask := &Task{
		TaskID:   "task_bp_seedance_usd",
		Platform: constant.TaskPlatform("54"),
		Status:   TaskStatusSuccess,
		Quota:    211655, // int(120946 * 1.75)
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketGlobal,
			BillingState: TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "seedance-2.0-fast",
				BillingCurrency: "USD",
				ModelRatio:      1.75,
				GroupRatio:      1,
			},
		},
		Data: []byte(`{"resolution":"720p","duration":5,"usage":{"total_tokens":120946}}`),
	}
	gotUSDToken := PublicTaskVideoSecondBilling(usdTokenTask)
	require.Equal(t, map[string]any{
		"billing_mode":          "video_tokens",
		"resolution":            "720p",
		"output_seconds":        5.0,
		"total_tokens":          120946,
		"currency":              "USD",
		"price_per_million_usd": 3.5,
		"settled_amount_usd":    0.42331,
	}, gotUSDToken)
	require.NotContains(t, gotUSDToken, "price_per_million_cny")

	// Shortfall or mismatched quota suppresses token breakdown.
	bpShortfall := *byteplusTask
	bpShortfall.PrivateData.BillingShortfallQuota = 100
	require.Nil(t, PublicTaskVideoSecondBilling(&bpShortfall))
	bpMismatch := *byteplusTask
	bpMismatch.Quota = 999999
	require.Nil(t, PublicTaskVideoSecondBilling(&bpMismatch))

	// Historical Tencent WAND Vega Pro (1.5-pro) Seedance: uses 24fps pixel tokens
	// (1280*720*5*24/1024 = 108000), ignoring upstream CompletionTokens (594000),
	// and projects referenceGenerate / firstTailGenerate from explicit FileInfos.
	wandTask := &Task{
		TaskID:   "task_wand_seedance",
		Platform: constant.TaskPlatform("23"),
		Action:   constant.TaskActionImage2Video,
		Status:   TaskStatusSuccess,
		Quota:    3780000, // 108000 * (38.5 * 0.9090909090909091) = 108000 * 35
		Properties: Properties{
			OriginModelName:   "seedance-2.5",
			UpstreamModelName: "vod/wand-vega-video/1.5-pro",
		},
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingState: TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "seedance-2.5",
				BillingCurrency: "CNY",
				ModelRatio:      38.5,
				GroupRatio:      1,
				OtherRatios:     map[string]float64{"video_token_tier": 35.0 / 38.5},
			},
		},
		Data: []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","FileInfos":[{"Category":"Image","Usage":"Reference"}],"OutputConfig":{"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.invalid/out.mp4","MetaData":{"Width":1280,"Height":720}}],"Usage":{"InputSeconds":0,"OutputSeconds":5,"TotalSeconds":5,"CompletionTokens":594000}}}}}`),
	}
	require.Equal(t, map[string]any{
		"billing_mode":          "video_tokens",
		"resolution":            "720p",
		"output_seconds":        5.0,
		"total_tokens":          108000,
		"currency":              "CNY",
		"price_per_million_cny": 70.0,
		"settled_amount_cny":    7.56,
	}, PublicTaskVideoSecondBilling(wandTask))
	require.Equal(t, constant.TaskActionReferenceGenerate, PublicTaskAction(wandTask))

	// Historical WAND first + last frame projects firstTailGenerate.
	wandFirstLast := *wandTask
	wandFirstLast.Data = []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"wand-vega-video","ModelVersion":"1.5-pro","FileInfos":[{"Category":"Image","Usage":"FirstFrame"},{"Category":"Image","Usage":"LastFrame"}]}}}}`)
	require.Equal(t, constant.TaskActionFirstTailGenerate, PublicTaskAction(&wandFirstLast))

	// Settled MPS video processing converts to customer-safe video_seconds without leaking mps/markup.
	mpsTask := &Task{
		TaskID:   "task_mps_erase",
		Platform: constant.TaskPlatform("mps_subtitle_erase"),
		Action:   "subtitle_erase",
		Status:   TaskStatusSuccess,
		Quota:    188800, // 0.3776 * 500000
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingState: TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "video-subtitle-erase",
				BillingCurrency: "CNY",
				VideoSecondBilling: map[string]any{
					"billing_mode":        "mps_video_seconds",
					"resolution":          "720p",
					"rate_cny_per_minute": 1.5,
					"markup":              1.0,
					"output_seconds":      15.104,
					"output_price_cny":    0.3776,
					"output_ext":          "mp4",
				},
			},
		},
	}
	gotMPS := PublicTaskVideoSecondBilling(mpsTask)
	require.Equal(t, map[string]any{
		"billing_mode":       "video_seconds",
		"resolution":         "720p",
		"output_seconds":     15.104,
		"total_seconds":      15.104,
		"currency":           "CNY",
		"output_price_cny":   0.025,
		"settled_amount_cny": 0.3776,
	}, gotMPS)
	require.NotContains(t, gotMPS, "markup")
	require.NotContains(t, gotMPS, "rate_cny_per_minute")

	// Pending or mismatched MPS task still fails closed.
	mpsPending := *mpsTask
	mpsPending.Status = TaskStatusInProgress
	require.Nil(t, PublicTaskVideoSecondBilling(&mpsPending))
	mpsMismatch := *mpsTask
	mpsMismatch.Quota = 999999
	require.Nil(t, PublicTaskVideoSecondBilling(&mpsMismatch))
}

func TestPublicTaskVideoSecondBillingFailsClosedOnRefundedFailedAndMismatched(t *testing.T) {
	stored := map[string]any{
		"billing_mode":     "video_seconds",
		"resolution":       "720p",
		"output_seconds":   5.0,
		"total_seconds":    5.0,
		"currency":         "CNY",
		"output_price_cny": 0.81,
	}
	for _, tc := range []struct {
		name string
		task *Task
	}{
		{
			name: "failed status",
			task: &Task{
				Status: TaskStatusFailure,
				Quota:  0,
				PrivateData: TaskPrivateData{
					BillingContext: &TaskBillingContext{VideoSecondBilling: stored},
				},
			},
		},
		{
			name: "refunded state",
			task: &Task{
				Status: TaskStatusSuccess,
				Quota:  2025000,
				PrivateData: TaskPrivateData{
					BillingState:   TaskBillingRefunded,
					BillingContext: &TaskBillingContext{VideoSecondBilling: stored},
				},
			},
		},
		{
			name: "settled quota mismatch",
			task: &Task{
				Status: TaskStatusSuccess,
				Quota:  500000,
				PrivateData: TaskPrivateData{
					BillingState:   TaskBillingSettled,
					BillingContext: &TaskBillingContext{VideoSecondBilling: stored},
				},
			},
		},
		{
			name: "settled zero quota",
			task: &Task{
				Status: TaskStatusSuccess,
				Quota:  0,
				PrivateData: TaskPrivateData{
					BillingState:   TaskBillingSettled,
					BillingContext: &TaskBillingContext{VideoSecondBilling: stored},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Nil(t, PublicTaskVideoSecondBilling(tc.task))
		})
	}

	// Historical TokenBox receipt without public output_price_cny reconstructs
	// cleanly from video_second_prices and respects the 4s reference floor.
	tokenBoxRef := &Task{
		TaskID: "task_tokenbox_ref",
		Status: TaskStatusSuccess,
		Quota:  common.QuotaFromFloat(9 * 0.36 * common.QuotaPerUnit), // (5 + max(2,4)) * 0.36 = 3.24
		PrivateData: TaskPrivateData{
			WalletMarket: WalletMarketEnterprise,
			BillingState: TaskBillingSettled,
			BillingContext: &TaskBillingContext{
				OriginModelName: "seedance-2.0",
				VideoSecondBilling: map[string]any{
					"billing_mode":        "video_seconds",
					"resolution":          "720p",
					"output_seconds":      5,
					"input_video_seconds": 2,
					"video_second_prices": map[string]any{
						"output_720p_cny":  1.188,
						"output_1080p_cny": 2.976,
						"input_720p_cny":   0.36,
						"input_1080p_cny":  0.60,
					},
				},
			},
		},
	}
	gotTB := PublicTaskVideoSecondBilling(tokenBoxRef)
	require.Equal(t, map[string]any{
		"billing_mode":           "video_seconds",
		"resolution":             "720p",
		"output_seconds":         5.0,
		"input_video_seconds":    2.0,
		"billable_input_seconds": 4.0,
		"total_seconds":          9.0,
		"currency":               "CNY",
		"output_price_cny":       0.36,
		"settled_amount_cny":     3.24,
	}, gotTB)
	require.NotContains(t, gotTB, "video_second_prices")

	// Mismatched TokenBox quota fails closed.
	tbMismatch := *tokenBoxRef
	tbMismatch.Quota = 12345
	require.Nil(t, PublicTaskVideoSecondBilling(&tbMismatch))

	// PublicTaskPlatform hides supplier names for all MPS and fal media platforms.
	require.Equal(t, "media_processing", PublicTaskPlatform(constant.TaskPlatform("mps_subtitle_erase")))
	require.Equal(t, "media_processing", PublicTaskPlatform(constant.TaskPlatform("mps_watermark_erase")))
	require.Equal(t, "media_processing", PublicTaskPlatform(constant.TaskPlatform("mps_privacy_protect")))
	require.Equal(t, "media_upscale", PublicTaskPlatform(constant.TaskPlatform("mps_upscale")))
	require.Equal(t, "media_upscale", PublicTaskPlatform(constant.TaskPlatformFalUpscale))
	require.Equal(t, "video", PublicTaskPlatform(constant.TaskPlatform("fal_video")))
	require.Equal(t, "23", PublicTaskPlatform(constant.TaskPlatform("23")))

	// Shared WAND pixel-token helper and shared media-action classifier.
	require.Equal(t, 108000, WandVegaBillableTokens(1280, 720, 5, 0))
	require.Equal(t, 0, WandVegaBillableTokens(0, 720, 5, 0))
	require.Equal(t, constant.TaskActionText2Video, ClassifyVideoTaskAction(nil, false))
	require.Equal(t, constant.TaskActionGenerate, ClassifyVideoTaskAction(nil, true))
	require.Equal(t, constant.TaskActionImage2Video, ClassifyVideoTaskAction([]VideoActionMedia{{Kind: "image", Role: "first_frame"}}, false))
	require.Equal(t, constant.TaskActionFirstTailGenerate, ClassifyVideoTaskAction([]VideoActionMedia{{Kind: "image", Role: "first_frame"}, {Kind: "image", Role: "last_frame"}}, false))
	require.Equal(t, constant.TaskActionReferenceGenerate, ClassifyVideoTaskAction([]VideoActionMedia{{Kind: "image"}, {Kind: "image"}}, false))
	require.Equal(t, constant.TaskActionReferenceGenerate, ClassifyVideoTaskAction([]VideoActionMedia{{Kind: "video"}}, false))

	// Log sanitizer strips failed/refunded/incomplete video_second_billing.
	failedLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"task_usage_state":     "failed",
			"video_second_billing": stored,
		}),
	}
	incompleteLog := &Log{
		Type:   LogTypeConsume,
		Market: WalletMarketEnterprise,
		Other: common.MapToJsonStr(map[string]any{
			"video_second_billing": map[string]any{"billing_mode": "video_seconds", "resolution": "720p"},
		}),
	}
	formatUserLogs([]*Log{failedLog, incompleteLog}, 0)
	for _, l := range []*Log{failedLog, incompleteLog} {
		other, err := common.StrToMap(l.Other)
		require.NoError(t, err)
		require.NotContains(t, other, "video_second_billing")
	}
}

func TestPublicTaskVideoTokenReceiptForVODSeedance25Flash(t *testing.T) {
	// Both wand-vega-video/1.5-flash and VS/2.5-flash reconstruct retail video_tokens receipts.
	tokens := WandVegaBillableTokens(1920, 1080, 4, 4.5)
	ratePerMillion := 19.0
	quota := common.QuotaFromFloat((float64(tokens) / 1e6) * ratePerMillion * common.QuotaPerUnit)
	for _, tc := range []struct {
		modelName, version, upstream string
	}{
		{"wand-vega-video", "1.5-flash", "vod/wand-vega-video/1.5-flash"},
		{"VS", "2.5-flash", "vod/VS/2.5-flash"},
	} {
		task := &Task{
			TaskID: "task_flash_" + tc.version,
			Action: constant.TaskActionGenerate,
			Status: TaskStatusSuccess,
			Quota:  quota,
			Properties: Properties{
				OriginModelName:   "seedance-2.5-flash",
				UpstreamModelName: tc.upstream,
			},
			PrivateData: TaskPrivateData{
				WalletMarket: WalletMarketEnterprise,
				BillingContext: &TaskBillingContext{
					OriginModelName: "seedance-2.5-flash",
					BillingCurrency: "CNY",
					ModelRatio:      ratePerMillion / 2,
					GroupRatio:      1,
					WandVideoBilling: &commonRelay.WandVideoBilling{
						Version:           tc.version,
						InputVideoCount:   1,
						InputVideoSeconds: 4.5,
					},
				},
			},
			Data: []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"` + tc.modelName + `","ModelVersion":"` + tc.version + `","FileInfos":[{"Category":"Video","Usage":"Reference"}],"OutputConfig":{"Duration":4,"Resolution":"1080P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/out.mp4","UsageType":"","MetaData":{"Width":1920,"Height":1080,"VideoDuration":4.042,"VideoStreamSet":[{"Width":1920,"Height":1080,"Fps":24}]}}],"Usage":{"InputSeconds":4,"OutputSeconds":4,"TotalSeconds":8}}}}}`),
		}
		require.Equal(t, constant.TaskActionReferenceGenerate, PublicTaskAction(task), tc.upstream)
		got := PublicTaskVideoSecondBilling(task)
		require.NotNil(t, got, tc.upstream)
		require.Equal(t, "video_tokens", got["billing_mode"])
		require.Equal(t, "1080p", got["resolution"])
		require.Equal(t, tokens, got["total_tokens"])
		require.Equal(t, 4.0, got["output_seconds"])
		require.Equal(t, 4.5, got["input_video_seconds"])
	}

	// 2K official token-per-second display helper & Seedance 2.5 Flash official price defaults.
	tps2k, ok := OfficialVideoTokensPerSecond("2k")
	require.True(t, ok)
	require.Equal(t, 86400.0, tps2k)
	official, ok := OfficialPriceForModel("seedance-2.5-flash", DefaultOfficialDisplayPrices())
	require.True(t, ok)
	require.Len(t, official.VideoTokenRates, 2)
}
