package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTencentOGCatalogUsesImagesEndpoint(t *testing.T) {
	for _, name := range []string{"hy-image-v3", "gpt-image-2.6-sunburst", "custom-model-og-v2", "custom-model-og-v2.5-f", "custom-model-og-v2.5-s", "custom-model-og-v2.6-f", "custom-model-og-v2.6-s", "tencent-og-image2.6-flare", "tencent-og-image2.6-sunburst", "vod/OG/image2_medium/1K", "vod/OG/image2.6_flare"} {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, name))
	}
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "gpt-image-2.6-sunburst"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenRouter, "black-forest-labs/flux-schnell"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, "kling-video-v3"))
	for _, mpsModel := range []string{"video-subtitle-erase", "video-subtitle-erase-mega", "video-watermark-erase", "video-privacy-protect", "tencent-video-enhance-real", "tencent-video-restore", "tencent-video-enhance-anime", "tencent-video-enhance-seedance2"} {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, mpsModel))
	}
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeVolcEngine, "seedance-2.0-fast"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeDoubaoVideo, "seedance-2.5"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "custom-model-og-v2"))
}
