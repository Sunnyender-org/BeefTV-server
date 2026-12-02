package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestArkSeedAudioFinalQuotaAndPublicBillingProjection(t *testing.T) {
	prevUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	defer func() { common.QuotaPerUnit = prevUnit }()

	rate := 0.60 * 6.7814 // $0.60/min @ 6.7814 = ¥4.06884/min
	task := &model.Task{
		TaskID:   "task_sa_bill_1",
		Platform: constant.TaskPlatformArkSeedAudio,
		Status:   model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "local:task_sa_bill_1",
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "CNY",
				OriginModelName: ratio_setting.SeedAudio15VideoTranslation,
				VideoSecondBilling: map[string]any{
					"billing_mode":        ratio_setting.ArkSeedAudioBillingMode,
					"rate_cny_per_minute": rate,
					"currency":            "CNY",
				},
			},
		},
	}

	quota, err := arkSeedAudioFinalQuota(task, &relaycommon.TaskInfo{
		TaskID:          "local:task_sa_bill_1",
		Status:          model.TaskStatusSuccess,
		BillableSeconds: 15.0, // 0.25 min => ¥1.01721
	})
	require.NoError(t, err)
	expectedCNY := (15.0 / 60.0) * rate
	expectedQuota := common.QuotaFromFloat(expectedCNY * common.QuotaPerUnit)
	require.Equal(t, expectedQuota, quota)

	task.Quota = quota
	publicBilling := model.PublicTaskVideoSecondBilling(task)
	require.NotNil(t, publicBilling)
	require.Equal(t, "video_seconds", publicBilling["billing_mode"])
	require.Equal(t, "CNY", publicBilling["currency"])
	require.NotContains(t, publicBilling, "rate_cny_per_minute")
	require.InDelta(t, 15.0, publicBilling["output_seconds"], 1e-4)
}

func TestSeedAudioArtifactsAndURLScrubbing(t *testing.T) {
	env := &SeedAudioOutputEnvelope{
		RequestID:       "local:task_trans_2",
		UpstreamID:      "cgt-123",
		Status:          "COMPLETED",
		Operation:       "video_translation",
		TargetLanguage:  "ja",
		UsageDurationMs: 9500,
		OutputVideo: &SeedAudioFile{
			URL:         "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/v.mp4?X-Tos-Signature=s1",
			ContentType: "video/mp4",
		},
		Audio: &SeedAudioFile{
			URL:         "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/a.wav?X-Tos-Signature=s2",
			ContentType: "audio/wav",
		},
		Subtitles: &SeedAudioFile{
			URL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/ja.srt?X-Tos-Signature=s3",
		},
	}

	primaryKey := common.COSPrimaryVideoPrefix + "abcdef0123456789"
	arts, err := seedAudioArtifactsFromEnvelope(env, primaryKey)
	require.NoError(t, err)
	require.Len(t, arts, 2)
	require.Equal(t, "video", arts[0].Kind)
	require.Equal(t, primaryKey, arts[0].ObjectKey)
	require.Equal(t, "audio", arts[1].Kind)
	require.NotEqual(t, primaryKey, arts[1].ObjectKey)

	scrubbed := scrubSeedAudioEnvelopeURLs(env)
	require.NotContains(t, string(scrubbed), "X-Tos-Signature")
	require.NotContains(t, string(scrubbed), "volces.com")
	require.Contains(t, string(scrubbed), "cgt-123")
}

func TestSeedAudioSubtitleRejectsUntrustedHost(t *testing.T) {
	task := &model.Task{TaskID: "task_sub_ssrf", Platform: constant.TaskPlatformArkSeedAudio}
	_, err := downloadSeedAudioSubtitleText(context.Background(), task, "https://evil.example.com/sub.srt")
	require.Error(t, err)
	require.Contains(t, err.Error(), "official BytePlus/Ark")
}

func TestDescribeArkSeedAudioErrorSanitizesRequestID(t *testing.T) {
	msg := DescribeArkSeedAudioError(400, []byte(`{"error":{"code":"InvalidEndpointOrModel.NotFound","message":"Model dola-seed-audio-1-5-261128 not found Request id: 021796222706287718115c"}}`))
	require.NotContains(t, msg, "021796222706287718115c")
	require.NotContains(t, msg, "dola-seed-audio-1-5")
	require.NotContains(t, msg, "Request id")

	rateMsg := DescribeArkSeedAudioError(429, []byte(`{"error":{"code":"RateLimitExceeded","message":"too many requests"}}`))
	require.Contains(t, rateMsg, "并发")
}
