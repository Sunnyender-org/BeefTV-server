package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSelfHostedUpscaleSettlesFixedCNYWithoutInvoice(t *testing.T) {
	for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
			setupPollSchedulerTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}))
			task.FinishTime = time.Now().Unix()
			task.Platform = constant.TaskPlatformFalUpscale
			task.Action = "upscale_" + spec.MediaType
			task.Properties.OriginModelName = spec.ID
			task.Properties.UpstreamModelName = spec.ID
			task.PrivateData.UpstreamTaskID = "up_selfhosted_1"
			task.PrivateData.ResultURL = "https://media.example.invalid/selfhosted/output." + map[string]string{"image": "png", "video": "mp4"}[spec.MediaType]
			task.PrivateData.BillingContext = &model.TaskBillingContext{
				BillingCurrency: "CNY",
				OriginModelName: spec.ID,
				PerCallBilling:  true,
				VideoSecondBilling: map[string]any{
					"billing_mode": "selfhosted_fixed_cny",
					"media_type":   spec.MediaType,
					"currency":     "CNY",
				},
			}
			require.NoError(t, task.Update())
			task.Status = model.TaskStatusSuccess
			result := &rc.TaskInfo{
				TaskID: "up_selfhosted_1",
				Status: string(model.TaskStatusSuccess),
				Url:    task.PrivateData.ResultURL,
			}
			won, err := FinalizePolledTaskBilling(context.Background(), nil, task, model.TaskStatusInProgress, result)
			require.NoError(t, err)
			require.True(t, won)

			persisted := readTask(t, task.ID)
			require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), persisted.Status)
			require.Equal(t, model.TaskBillingSettled, persisted.PrivateData.BillingState)
			require.False(t, persisted.FalUpscaleInvoicePending())
			require.Equal(t, task.Quota, persisted.Quota)
		})
	}
}

func TestSelfHostedUpscaleRecoverySettlesPendingPublishedTask(t *testing.T) {
	task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
	setupPollSchedulerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}))
	task.Status = model.TaskStatusSuccess
	task.FinishTime = time.Now().Unix()
	task.Platform = constant.TaskPlatformFalUpscale
	task.Action = "upscale_video"
	// Use a removed/renamed model ID to prove settlement relies ONLY on the
	// frozen selfhosted_fixed_cny billing_mode and never calls api.fal.ai.
	task.Properties.OriginModelName = "removed-selfhosted-upscale-model"
	task.Properties.UpstreamModelName = "removed-selfhosted-upscale-model"
	task.PrivateData.UpstreamTaskID = "up_recover_1"
	task.PrivateData.ResultURL = "https://media.example.invalid/selfhosted/recover.mp4"
	task.PrivateData.BillingState = ""
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		OriginModelName: "removed-selfhosted-upscale-model",
		PerCallBilling:  true,
		VideoSecondBilling: map[string]any{
			"billing_mode":     SelfHostedUpscaleBillingMode,
			"media_type":       "video",
			"tier":             "1080p",
			"resolution":       "1080p",
			"output_seconds":   5.0,
			"per_second_cny":   0.05,
			"output_price_cny": 0.25,
			"currency":         "CNY",
		},
	}
	task.Quota = 125000
	require.NoError(t, task.Update())
	require.True(t, task.FalUpscaleInvoicePending())

	require.NoError(t, reconcileFalUpscaleInvoice(context.Background(), task))
	persisted := readTask(t, task.ID)
	require.Equal(t, model.TaskBillingSettled, persisted.PrivateData.BillingState)
	require.False(t, persisted.FalUpscaleInvoicePending())
	require.Equal(t, 125000, persisted.Quota)

	publicBilling := model.PublicTaskVideoSecondBilling(persisted)
	require.NotNil(t, publicBilling)
	require.Equal(t, "video_seconds", publicBilling["billing_mode"])
	require.Equal(t, "1080p", publicBilling["resolution"])
	require.InDelta(t, 5.0, publicBilling["output_seconds"], 1e-6)
	require.InDelta(t, 0.05, publicBilling["output_price_cny"], 1e-6)
}

func TestSelfHostedUpscaleChannelGateBlocksOfficialFalHosts(t *testing.T) {
	official := "https://queue.fal.run"
	custom := "https://198.51.100.7"
	empty := ""
	require.False(t, VideoChannelAllowsRequest(nil, "企业", ratio_setting.FlashVSRPlusBeefTV, &model.Channel{Type: constant.ChannelTypeFal, BaseURL: &official}))
	require.False(t, VideoChannelAllowsRequest(nil, "企业", ratio_setting.FlashVSRPlusBeefTV, &model.Channel{Type: constant.ChannelTypeFal, BaseURL: &empty}))
	require.False(t, VideoChannelAllowsRequest(nil, "企业", ratio_setting.SeedVR2BeefTV, &model.Channel{Type: constant.ChannelTypeFal}))
	require.True(t, VideoChannelAllowsRequest(nil, "企业", ratio_setting.FlashVSRPlusBeefTV, &model.Channel{Type: constant.ChannelTypeFal, BaseURL: &custom}))
	require.True(t, VideoChannelAllowsRequest(nil, "企业", ratio_setting.SeedVR2BeefTV, &model.Channel{Type: constant.ChannelTypeFal, BaseURL: &custom}))
}
