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
		{constant.ChannelTypeTencent, "seedance-2.5-flash", "/v1/videos"},
		{constant.ChannelTypeDoubaoVideo, "seedance-2.0-mini", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.0-lite", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.0-pro", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.5-pro", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/wand-vega-video/1.5-flash", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/VS/2.5-flash", "/v1/videos"},
		{constant.ChannelTypeAli, "wan3.0-video", "/v1/videos"},
		{constant.ChannelTypeTencent, "kling-video-v3", "/v1/videos"},
		{constant.ChannelTypeTencent, "magi-2", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/MAGI/2.0", "/v1/videos"},
		{constant.ChannelTypeTencent, "kling-4.0", "/v1/videos"},
		{constant.ChannelTypeTencent, "kling-4.0-flash", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/Kling/4.0", "/v1/videos"},
		{constant.ChannelTypeTencent, "vod/Kling/4.0-flash", "/v1/videos"},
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
		[]constant.EndpointType{constant.EndpointTypeOpenAIVideo},
		GetEndpointTypesByChannelType(constant.ChannelTypeTencent, "custom-model-magi-v2"),
	)
	_, ok := VideoOnlyTaskRoute("custom-model-magi-v2")
	require.False(t, ok, "upstream TokenHub MAGI model ID must not be advertised as a public route")

	require.Equal(
		t,
		[]constant.EndpointType{constant.EndpointTypeOpenAI},
		GetEndpointTypesByChannelType(constant.ChannelTypeTencent, "wand-vega-vl-1.0-lite"),
	)
	_, ok = VideoOnlyTaskRoute("wand-vega-vl-1.0-lite")
	require.False(t, ok)
}

func TestSingleSourceVideoImageAudioAndProviderEndpoints(t *testing.T) {
	// Video-only models across Gemini/Vertex Veo, MiniMax Hailuo, and Ali Wan 2.x.
	for _, tc := range []struct {
		channelType int
		modelName   string
	}{
		{constant.ChannelTypeGemini, "veo-2.0-generate-001"},
		{constant.ChannelTypeGemini, "veo-3.0-generate-001"},
		{constant.ChannelTypeVertexAi, "veo-3.1-fast-generate-preview"},
		{constant.ChannelTypeMiniMax, "MiniMax-Hailuo-2.3"},
		{constant.ChannelTypeMiniMax, "MiniMax-Hailuo-2.3-Fast"},
		{constant.ChannelTypeMiniMax, "MiniMax-Hailuo-02"},
		{constant.ChannelTypeMiniMax, "T2V-01"},
		{constant.ChannelTypeMiniMax, "T2V-01-Director"},
		{constant.ChannelTypeMiniMax, "I2V-01"},
		{constant.ChannelTypeMiniMax, "I2V-01-live"},
		{constant.ChannelTypeMiniMax, "S2V-01"},
		{constant.ChannelTypeAli, "wan2.5-i2v-preview"},
		{constant.ChannelTypeAli, "wan2.2-i2v-flash"},
		{constant.ChannelTypeAli, "wan2.2-t2v-plus"},
		{constant.ChannelTypeAli, "wan2.2-s2v"},
		{constant.ChannelTypeAli, "wan2.2-kf2v-flash"},
		{constant.ChannelTypeAli, "wan2.6-v2v"},
		{constant.ChannelTypeAli, "wanx2.1-i2v-plus"},
		{constant.ChannelTypeAli, "wanx2.1-t2v-turbo"},
		{constant.ChannelTypeAli, "wanx2.1-kf2v-plus"},
	} {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(tc.channelType, tc.modelName), "%d/%s", tc.channelType, tc.modelName)
		route, ok := VideoOnlyTaskRoute(tc.modelName)
		require.True(t, ok, tc.modelName)
		require.Equal(t, "/v1/videos", route, tc.modelName)
	}

	// Pure image models must NOT retain text endpoints on non-OpenRouter channels.
	for _, tc := range []struct {
		channelType int
		modelName   string
	}{
		{constant.ChannelTypeOpenAI, "dola-seedream-5-0-flash-260915"},
		{constant.ChannelTypeVolcEngine, "doubao-seededit-3-0-i2i-250628"},
		{constant.ChannelTypeGemini, "imagen-3.0-generate-002"},
		{constant.ChannelTypeVertexAi, "imagen-3.0-generate-002"},
		{constant.ChannelTypeGptImage, "gpt-image-1"},
		{constant.ChannelTypeAzure, "gpt-image-1"},
		{constant.ChannelTypeMidjourney, "mj_imagine"},
		{constant.ChannelTypeMidjourneyPlus, "mj_imagine"},
		{constant.ChannelTypeXai, "grok-imagine-image"},
		{constant.ChannelTypeXai, "grok-2-image-1212"},
		{constant.ChannelTypeMiniMax, "image-01"},
		{constant.ChannelTypeMiniMax, "image-01-live"},
		{constant.ChannelTypeAli, "wan2.6-t2i"},
		{constant.ChannelTypeAli, "wan2.6-i2i"},
		{constant.ChannelTypeAli, "wanx2.1-t2i-turbo"},
		{constant.ChannelTypeAli, "qwen-image-plus"},
		{constant.ChannelTypeZhipu, "cogview-4"},
		{constant.ChannelTypeZhipu_v4, "cogview-3-plus"},
		{constant.ChannelTypeJimeng, "jimeng_high_aes_general_v21_L"},
	} {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, GetEndpointTypesByChannelType(tc.channelType, tc.modelName), "%d/%s", tc.channelType, tc.modelName)
		_, isVideo := VideoOnlyTaskRoute(tc.modelName)
		require.False(t, isVideo, tc.modelName)
	}

	// OpenRouter dual-mode image models and Gemini multimodal image models keep text endpoints.
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenRouter, "black-forest-labs/flux-schnell"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeGemini, "gemini-2.5-flash-image"))

	// Jina embeddings vs rerank.
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeEmbeddings}, GetEndpointTypesByChannelType(constant.ChannelTypeJina, "jina-embeddings-v3"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeEmbeddings}, GetEndpointTypesByChannelType(constant.ChannelTypeJina, "jina-clip-v1"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeJinaRerank}, GetEndpointTypesByChannelType(constant.ChannelTypeJina, "jina-reranker-v2-base-multilingual"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeJinaRerank, constant.EndpointTypeEmbeddings}, GetEndpointTypesByChannelType(constant.ChannelTypeJina, "jina-custom-v1"))

	// Jimeng video vs fallback, Kling/Vidu video-only, MiniMax embeddings vs chat.
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeJimeng, "jimeng_video_v3"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeJimeng, "jimeng_custom"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeKling, "kling-v2"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeVidu, "vidu-q1"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeEmbeddings}, GetEndpointTypesByChannelType(constant.ChannelTypeMiniMax, "embo-01"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeMiniMax, "MiniMax-M2.7"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIResponse, constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeVolcEngine, "coze-2-2-turbo-261215"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIResponse, constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeVolcEngine, "coze-2-2-turbo"))
}
