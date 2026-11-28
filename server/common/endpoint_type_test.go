package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestTencentAndGrokVideoModelsAdvertiseOnlyVideoEndpoint(t *testing.T) {
	for _, tc := range []struct {
		channelType int
		modelName   string
		expected    string
	}{
		{constant.ChannelTypeTencent, "minimax-h3", "/v1/videos"},
		{constant.ChannelTypeTencent, "minimax-h3-max", "/v1/videos"},
		{constant.ChannelTypeTencent, "minimax-h3-max-turbo", "/v1/videos"},
		{constant.ChannelTypeTencent, "seedance-2.0", "/v1/videos"},
		{constant.ChannelTypeVolcEngine, "seedance-2.5", "/v1/videos"},
		{constant.ChannelTypeDoubaoVideo, "seedance-2.0-mini", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.0-lite", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.0-pro", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.5-pro", "/v1/videos"},
		{constant.ChannelTypeAli, "wan3.0-video", "/v1/videos"},
		{constant.ChannelTypeTencent, "kling-video-v3", "/v1/videos"},
		{constant.ChannelTypeGrokBuild, "grok-imagine-video-1.5", "/v1/videos"},
		{constant.ChannelTypeXai, "grok-imagine-video", "/v1/videos/edits"},
		{constant.ChannelTypeOpenAI, "sora-2", "/v1/videos"},
		{constant.ChannelTypeTencent, "tencent-video-enhance-seedance2", "/v1/media-upscale/tasks"},
		{constant.ChannelTypeFal, "topaz-proteus", "/v1/media-upscale/tasks"},
		{constant.ChannelTypeTencent, "video-subtitle-erase", "/v1/video-subtitle-erase/tasks"},
		{constant.ChannelTypeTencent, "video-watermark-erase", "/v1/video-smart-erase/tasks"},
	} {
		got := GetEndpointTypesByChannelType(tc.channelType, tc.modelName)
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, got, "%d/%s", tc.channelType, tc.modelName)
		route, ok := VideoOnlyTaskRoute(tc.modelName)
		require.True(t, ok, tc.modelName)
		require.Equal(t, tc.expected, route, tc.modelName)
	}

	require.Equal(
		t,
		[]constant.EndpointType{constant.EndpointTypeOpenAI},
		GetEndpointTypesByChannelType(constant.ChannelTypeTencent, "wand-vega-vl-1.0-lite"),
	)
	_, ok := VideoOnlyTaskRoute("wand-vega-vl-1.0-lite")
	require.False(t, ok)
}
