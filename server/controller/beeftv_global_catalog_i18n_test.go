package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestLocalizeOpenAIModelForGlobalStripsHanAndRewritesPreviewURLs(t *testing.T) {
	entry := dto.OpenAIModels{
		Id:          "test-model",
		DisplayName: "混元 3D 3.6 Flash",
		ReasoningEfforts: []dto.ReasoningEffortOption{
			{ID: "none", Value: "none", Label: "关闭"},
			{ID: "low", Value: "low", Label: "轻量", Default: true},
			{ID: "high", Value: "high", Label: "深度"},
		},
		VideoCapabilities: map[string]any{
			"scenePresets": ratio_setting.FalH3BeefTVScenePresets(),
		},
		MediaCapabilities: map[string]dto.MediaTaskCapability{
			"audio": {
				Controls: map[string]dto.MediaTaskControl{
					"emotion": {Labels: map[string]string{"happy": "开心", "angry": "生气"}},
					"voice": {
						Labels: map[string]string{"audiobook_female_1": "女有声书 1"},
						PreviewURLs: map[string]string{
							"audiobook_female_1": "https://beeftv.cn/v1/audio/voice-previews/minimax-speech/audiobook_female_1.mp3",
						},
					},
				},
			},
		},
	}

	localizeOpenAIModelForGlobal(&entry, "https://api.beeftv.ai/v1")

	require.Equal(t, "Hunyuan 3D 3.6 Flash", entry.DisplayName)
	require.Equal(t, "Off", entry.ReasoningEfforts[0].Label)
	require.Equal(t, "Low", entry.ReasoningEfforts[1].Label)
	require.Equal(t, "High", entry.ReasoningEfforts[2].Label)

	presets, ok := entry.VideoCapabilities["scenePresets"].([]ratio_setting.VideoScenePreset)
	require.True(t, ok)
	for _, p := range presets {
		require.False(t, service.ContainsHan(p.Label), "label=%q", p.Label)
		require.False(t, service.ContainsHan(p.ShortLabel), "shortLabel=%q", p.ShortLabel)
		require.False(t, service.ContainsHan(p.Description), "desc=%q", p.Description)
	}

	audioControls := entry.MediaCapabilities["audio"].Controls
	require.Equal(t, "Happy", audioControls["emotion"].Labels["happy"])
	require.Equal(t, "Female Audiobook 1", audioControls["voice"].Labels["audiobook_female_1"])
	require.Equal(t, "https://api.beeftv.ai/v1/audio/voice-previews/minimax-speech/audiobook_female_1.mp3", audioControls["voice"].PreviewURLs["audiobook_female_1"])
}

func TestFormatVideoPricingDisplayLinesUSDHasNoHan(t *testing.T) {
	vp := ratio_setting.VideoPricing{
		Mode: "combined_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p": {Output: 0.05},
			"720p": {Output: 0.1},
		},
		MinReferenceSeconds: 2,
	}
	usdLines := formatVideoPricingDisplayLinesForCurrency(vp, "USD")
	require.NotEmpty(t, usdLines)
	for _, line := range usdLines {
		require.False(t, service.ContainsHan(line), "line=%q", line)
		require.NotContains(t, line, "：")
	}
	cnLines := formatVideoPricingDisplayLinesForCurrency(vp, "CNY")
	require.Contains(t, cnLines[0], "¥")
}

func TestLocalizeVendorsAndDescForGlobal(t *testing.T) {
	vendors := localizeVendorsForGlobal([]model.PricingVendor{
		{ID: 1, Name: "字节跳动"},
		{ID: 2, Name: "Cursor", Description: "Cursor 自研模型与 Cursor Grok。编码 Agent 主力。"},
	})
	require.Equal(t, "ByteDance", vendors[0].Name)
	require.Equal(t, "Cursor models and Cursor Grok for coding agents.", vendors[1].Description)
	require.Equal(t, "Official Volcengine channel with up to 99% prompt cache hit rate.", localizeModelDescriptionForGlobal("火山引擎官方渠道，缓存命中可达99%"))
}
