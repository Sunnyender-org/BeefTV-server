package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestPixVerseV7CapabilitiesPricingAndPricebook(t *testing.T) {
	spec := ratio_setting.PixVerseV7Template()
	spec.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.188, Input: 0.188},
			"720p":  {Output: 0.3752, Input: 0.3752},
			"1080p": {Output: 0.7512, Input: 0.7512},
			"2k":    {Output: 1.408, Input: 1.408},
		},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	oldCatalog := ratio_setting.VideoCatalogJSON()
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })

	require.True(t, ratio_setting.VideoSpecAllowsChannel(spec, constant.ChannelTypeTencent))
	require.False(t, ratio_setting.VideoSpecAllowsChannel(spec, constant.ChannelTypeKlingV4))

	entry := &dto.OpenAIModels{Id: ratio_setting.PixVerseV7Model}
	projectVideoModelCapabilities(entry, spec)
	require.NotNil(t, entry.VideoCapabilities)
	require.NotNil(t, entry.VideoPricing)
	require.Equal(t, "seconds", entry.VideoPricing["mode"])
	require.Equal(t, "PixVerse V7", entry.DisplayName)
	cap := entry.VideoCapabilities
	require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video"}, cap["operations"])
	require.Equal(t, "text_to_video", cap["defaultOperation"])
	require.Equal(t, true, cap["frameRatioAdaptive"])
	require.Equal(t, []string{"1080p", "720p", "480p", "2k"}, cap["resolutions"])
	require.Equal(t, "1080p", cap["defaultResolution"])
	require.Equal(t, "16:9", cap["defaultRatio"])
	dur := cap["duration"].(map[string]any)
	require.Equal(t, 3, dur["min"])
	require.Equal(t, 60, dur["max"])
	require.Equal(t, 5, dur["default"])
	genAudio := cap["generateAudio"].(map[string]any)
	require.Equal(t, true, genAudio["supported"])
	require.Equal(t, true, genAudio["default"])
	refs := cap["references"].(map[string]any)
	require.Equal(t, 20000, refs["promptMaxChars"])
	require.Equal(t, 30, refs["maxImages"])
	require.Equal(t, 5, refs["maxVideos"])
	require.Equal(t, 5, refs["maxAudios"])
	require.Equal(t, 3, refs["minVideoDurationSeconds"])
	require.Equal(t, 30, refs["maxVideoTotalDurationSeconds"])
	opRefs := cap["operationReferences"].(map[string]any)
	require.Equal(t, 1, opRefs["image_to_video"].(map[string]any)["maxImages"])
	require.Equal(t, 30, opRefs["reference_to_video"].(map[string]any)["maxImages"])
	require.Equal(t, 5, opRefs["reference_to_video"].(map[string]any)["maxVideos"])
	require.Equal(t, 5, opRefs["reference_to_video"].(map[string]any)["maxAudios"])

	// Enterprise pricebook resolves the PixVerse template even when the catalog has no stored row.
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"pixverse-v7": {"video_pricing": {"mode": "seconds", "rates": {
			"480p": {"output": 0.188, "reference_video": 0.188},
			"720p": {"output": 0.3752, "reference_video": 0.3752},
			"1080p": {"output": 0.7512, "reference_video": 0.7512},
			"2k": {"output": 1.408, "reference_video": 1.408}
		}}}
	}`))
	resolved, ok := ratio_setting.ResolveEnterpriseVideoModel("pixverse-v7")
	require.True(t, ok)
	require.InDelta(t, 0.7512, resolved.Pricing.Rates["1080p"].Output, 1e-9)

	// Official display reference price.
	official := model.DefaultOfficialDisplayPrices()
	pixOfficial, ok := official["pixverse-v7"]
	require.True(t, ok)
	require.InDelta(t, 0.939, pixOfficial.PerSecond["1080p"], 1e-9)
	require.InDelta(t, 1.76, pixOfficial.PerSecond["2k"], 1e-9)
}
