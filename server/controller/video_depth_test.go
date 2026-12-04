package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSelfHostedVideoDepthPricingEstimateAndManagedRequest(t *testing.T) {
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	prevGroupJSON, err := common.Marshal(ratio_setting.GetGroupRatioCopy())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(prevGroupJSON)))
	})

	groups := ratio_setting.GetGroupRatioCopy()
	groups[ratio_setting.EnterpriseBillingGroup] = 1
	nextGroupJSON, err := common.Marshal(groups)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(nextGroupJSON)))

	// 1. Endpoint classification & video-only route.
	route, ok := common.VideoOnlyTaskRoute(ratio_setting.VideoDepthSmallBeefTV)
	require.True(t, ok)
	require.Equal(t, "/v1/videos", route)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, common.GetEndpointTypesByChannelType(constant.ChannelTypeFal, ratio_setting.VideoDepthSmallBeefTV))

	// 2. Default pricing works even without explicit pricebook override.
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"gpt-5.6-sol":{"input_cny":10,"output_cny":30,"cache_read_cny":0,"cache_write_cny":0}}`))
	grp, priced := ratio_setting.EnterprisePricedModelSourceGroup(ratio_setting.VideoDepthSmallBeefTV)
	require.True(t, priced)
	require.Equal(t, ratio_setting.EnterpriseBillingGroup, grp)

	rows := enterprisePriceRows([]model.Pricing{{ModelName: ratio_setting.VideoDepthSmallBeefTV}})
	require.Len(t, rows, 1)
	require.Equal(t, "per_request", rows[0].Mode)
	require.Equal(t, "second", rows[0].Unit)
	require.Equal(t, "media_processing", rows[0].DisplayKind)
	require.NotNil(t, rows[0].PerRequest)
	require.InDelta(t, 0.02, *rows[0].PerRequest, 1e-9)

	// 3. Pricing estimate works with or without resolution, and enforces ¥0.01 min charge.
	table, valid := pricingTableFromEnterpriseRow(rows[0])
	require.True(t, valid)

	item10s := quotePricingTarget(table, PricingEstimateTarget{
		Model:   ratio_setting.VideoDepthSmallBeefTV,
		Kind:    "video",
		Seconds: 10,
	})
	require.NotNil(t, item10s.Amount)
	require.InDelta(t, 0.20, *item10s.Amount, 1e-9)

	itemShort := quotePricingTarget(table, PricingEstimateTarget{
		Model:      ratio_setting.VideoDepthSmallBeefTV,
		Kind:       "video",
		Resolution: "1080p",
		Seconds:    0.2,
	})
	require.NotNil(t, itemShort.Amount)
	require.InDelta(t, 0.01, *itemShort.Amount, 1e-9)

	itemNoSeconds := quotePricingTarget(table, PricingEstimateTarget{
		Model: ratio_setting.VideoDepthSmallBeefTV,
		Kind:  "video",
	})
	require.Nil(t, itemNoSeconds.Amount)
	require.True(t, itemNoSeconds.Variable)
	require.Contains(t, itemNoSeconds.Basis, "最长 60 秒")

	itemTooLong := quotePricingTarget(table, PricingEstimateTarget{
		Model:   ratio_setting.VideoDepthSmallBeefTV,
		Kind:    "video",
		Seconds: 65,
	})
	require.Nil(t, itemTooLong.Amount)
	require.Contains(t, itemTooLong.Basis, "60")

	// 4. Rate is code-owned and never silently overridden by FixedCNY pricebook entries.
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"video-depth-anything-small-beeftv":{"fixed_cny":0.03}}`))
	rows2 := enterprisePriceRows([]model.Pricing{{ModelName: ratio_setting.VideoDepthSmallBeefTV}})
	require.Len(t, rows2, 1)
	require.NotNil(t, rows2[0].PerRequest)
	require.InDelta(t, 0.02, *rows2[0].PerRequest, 1e-9)

	// 5. Managed media request decoder accepts depth_capture (with optional mp4 output_format) and rejects invalid inputs.
	decodedReq, body, relayPath, err := service.DecodeMediaTaskRequest([]byte(`{
		"task_ref":"depth-test-01",
		"media_type":"video",
		"model":"video-depth-anything-small-beeftv",
		"operation":"depth_capture",
		"input":{"references":[{"kind":"video","role":"source","url":"https://media.example.com/in.mp4"}]},
		"options":{"output_format":"mp4"}
	}`))
	require.NoError(t, err)
	require.Equal(t, "depth_capture", decodedReq.Operation)
	require.Equal(t, "/v1/videos", relayPath)
	require.Contains(t, string(body), `"video_url":"https://media.example.com/in.mp4"`)
	require.NotContains(t, string(body), `"output_format"`)

	_, _, _, err = service.DecodeMediaTaskRequest([]byte(`{
		"task_ref":"depth-test-bad-fmt",
		"media_type":"video",
		"model":"video-depth-anything-small-beeftv",
		"operation":"depth_capture",
		"input":{"references":[{"kind":"video","role":"source","url":"https://media.example.com/in.mp4"}]},
		"options":{"output_format":"mov"}
	}`))
	require.Error(t, err)

	_, _, _, err = service.DecodeMediaTaskRequest([]byte(`{
		"task_ref":"depth-test-02",
		"media_type":"video",
		"model":"video-depth-anything-small-beeftv",
		"operation":"text_to_video",
		"input":{"prompt":"hi"}
	}`))
	require.Error(t, err)

	_, _, _, err = service.DecodeMediaTaskRequest([]byte(`{
		"task_ref":"depth-test-03",
		"media_type":"video",
		"model":"minimax-h3-beeftv",
		"operation":"depth_capture",
		"input":{"references":[{"kind":"video","role":"source","url":"https://media.example.com/in.mp4"}]}
	}`))
	require.Error(t, err)

	// 6. Capability declaration exposes depth_capture exclusively.
	spec, hasSpec := ratio_setting.VideoDepthForModel(ratio_setting.VideoDepthSmallBeefTV)
	require.True(t, hasSpec)
	capSpec := service.ManagedVideoDepthCapability(spec)
	require.Equal(t, []string{"depth_capture"}, capSpec.Operations)
	require.Equal(t, []string{"video"}, capSpec.ReferenceKinds)
	require.Equal(t, []string{"mp4"}, capSpec.OutputFormats)
}
