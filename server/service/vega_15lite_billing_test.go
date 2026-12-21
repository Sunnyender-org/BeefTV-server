package service

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestWandVega15LiteFinalQuotaAutoAndFixed(t *testing.T) {
	makeTask := func(frozenOut, frozenIn float64, isAuto bool) *model.Task {
		return &model.Task{
			Properties: model.Properties{UpstreamModelName: "vod/wand-vega-video/1.5-lite"},
			PrivateData: model.TaskPrivateData{
				BillingContext: &model.TaskBillingContext{
					OriginModelName: constant.WandVegaVideo15LiteModel,
					PreConsumed:     true,
					VideoSecondBilling: map[string]any{
						"billing_mode":          "video_seconds",
						"resolution":            "480p",
						"output_seconds":        frozenOut,
						"input_video_seconds":   frozenIn,
						"is_auto_duration":      isAuto,
						"output_price_cny":      0.27,
						"video_input_price_cny": 0.27,
					},
				},
			},
		}
	}

	// Fixed duration keeps strict cap (4s actual ok, 5s rejected).
	out4 := 4.0
	in8 := 8.0
	quota, snap, err := vega15LiteFinalQuota(makeTask(4, 8, false), &rc.TaskInfo{
		BillingResolution:     "480P",
		BillableOutputSeconds: &out4,
		BillableInputSeconds:  &in8,
	})
	require.NoError(t, err)
	require.Greater(t, quota, 0)
	require.Equal(t, 4.0, snap["output_seconds"])
	require.Equal(t, 8.0, snap["input_video_seconds"])

	out5 := 5.0
	_, _, err = vega15LiteFinalQuota(makeTask(4, 8, false), &rc.TaskInfo{
		BillingResolution:     "480P",
		BillableOutputSeconds: &out5,
		BillableInputSeconds:  &in8,
	})
	require.Error(t, err)

	// Auto duration allows actual output > estimate as long as input+output <= 30s.
	out10 := 10.0
	quotaAuto, snapAuto, err := vega15LiteFinalQuota(makeTask(8, 8, true), &rc.TaskInfo{
		BillingResolution:     "480P",
		BillableOutputSeconds: &out10,
		BillableInputSeconds:  &in8,
	})
	require.NoError(t, err)
	require.Greater(t, quotaAuto, quota)
	require.Equal(t, 10.0, snapAuto["output_seconds"])

	// Auto duration still rejects combined input+output > 30s.
	out23 := 23.0
	_, _, err = vega15LiteFinalQuota(makeTask(8, 8, true), &rc.TaskInfo{
		BillingResolution:     "480P",
		BillableOutputSeconds: &out23,
		BillableInputSeconds:  &in8,
	})
	require.Error(t, err)
}

func TestWandVega15LiteMarginAndMediaHelpers(t *testing.T) {
	oldPB := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { _ = ratio_setting.UpdateEnterpriseCNYPricebook(oldPB) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wand-vega-video-1.5-lite": {
			"video_pricing": {
				"mode": "seconds",
				"rates": {
					"480p": {"output": 0.27, "reference_video": 0.27},
					"720p": {"output": 0.54, "reference_video": 0.54},
					"1080p": {"output": 1.08, "reference_video": 1.08},
					"2k": {"output": 1.296, "reference_video": 1.08},
					"4k": {"output": 1.5552, "reference_video": 1.08}
				}
			}
		}
	}`))
	key, label, prodCode, prodName := CanonicalTencentModelKey(constant.WandVegaVideo15LiteModel)
	require.Equal(t, constant.WandVegaVideo15LiteModel, key)
	require.Equal(t, constant.WandVegaVideo15LiteModel, label)
	require.Equal(t, "p_vod", prodCode)
	require.Equal(t, "点播VOD", prodName)
	require.True(t, isManagedVideoOutputFormatSupported(constant.WandVegaVideo15LiteModel))
}
