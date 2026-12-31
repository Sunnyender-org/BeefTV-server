package controller

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseDisplayKindSeparatesAudioFromImages(t *testing.T) {
	require.Equal(t, "audio", enterpriseDisplayKind("minimax-music-v3.0", enterpriseModelPrice{Mode: "per_request"}))
	require.Equal(t, "audio", enterpriseDisplayKind("minimax-speech-2.8-hd", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "audio", enterpriseDisplayKind("seed-audio-1.0", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "audio", enterpriseDisplayKind("hy-asr-3.0-preview", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "image", enterpriseDisplayKind("gpt-image-2", enterpriseModelPrice{Mode: "per_request"}))
	require.Equal(t, "image", enterpriseDisplayKind("hy-image-v3", enterpriseModelPrice{Mode: "per_request"}))
	require.Equal(t, "text", enterpriseDisplayKind("claude-sonnet-4-6", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "video", enterpriseDisplayKind("seedance-2.0", enterpriseModelPrice{Mode: "video_tokens"}))
}

func TestEnterprisePricesProjectTokenAndVideoUnits(t *testing.T) {
	cache := 0.1
	rows := enterprisePriceRows([]model.Pricing{{ModelName: "example-text", ModelRatio: 1, CompletionRatio: 3, CacheRatio: &cache}, {ModelName: "example-video", GroupVideoSecondPrices: map[string]ratio_setting.TokenBoxVideoPrice{"enterprise": {Output720p: 1, Output1080p: 2, Input720p: .1, Input1080p: .2}}}, {ModelName: "example-token-video", GroupVideoTokenPrices: map[string][]ratio_setting.VideoTokenRate{"enterprise": {{Resolution: "720p", InputCNY: 1, OutputCNY: 2}}}}})
	require.Equal(t, 2.0, *rows[0].Input)
	require.Equal(t, 6.0, *rows[0].Output)
	require.InDelta(t, .2, *rows[0].CacheRead, .000001)
	require.Equal(t, 2.0, rows[1].PerSecond["1080p"])
	require.Equal(t, .2, rows[1].VideoInputPerSecond["1080p"])
	require.Equal(t, "video_tokens", rows[2].Mode)
	require.Nil(t, rows[2].PerRequest)
	require.Equal(t, videoTokenReferencePricingNote, rows[2].Note)
}

func TestEnterprisePricesAttachOfficialDiscountAndSeedanceSeconds(t *testing.T) {
	rows := enterprisePriceRows([]model.Pricing{
		{
			ModelName:       "claude-fable-5",
			ModelRatio:      5,
			CompletionRatio: 5,
		},
		{
			ModelName: "seedance-2.0",
			GroupVideoTokenPrices: map[string][]ratio_setting.VideoTokenRate{
				"enterprise": {{Resolution: "720p", InputCNY: 22.4, OutputCNY: 36.8}},
				"seedance":   {{Resolution: "720p", InputCNY: 22.4, OutputCNY: 36.8}},
			},
		},
	})
	require.Len(t, rows, 2)
	if rows[0].OfficialPriceRatios == nil {
		t.Fatal("expected official token ratios for claude-fable-5")
	}
	require.NotEmpty(t, rows[1].VideoOfficial)
	fact := rows[1].VideoOfficial[0]
	require.Equal(t, "720p", fact.Resolution)
	require.NotNil(t, fact.OutputRatio)
	require.InDelta(t, 0.8, *fact.OutputRatio, 0.000001)
	require.NotNil(t, fact.InputRatio)
	require.InDelta(t, 0.8, *fact.InputRatio, 0.000001)
	require.NotNil(t, fact.OutputPerSecondCNY)
	require.InDelta(t, 0.79488, *fact.OutputPerSecondCNY, 0.000001)
	require.NotNil(t, fact.InputPerSecondCNY)
	require.InDelta(t, 0.48384, *fact.InputPerSecondCNY, 0.000001)
}

func TestEnterprisePricesShowUpscalingAsInvoiceBilling(t *testing.T) {
	old := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(old)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"topaz-standard-v2":{"fixed_cny":27.1256},
		"topaz-wonder-3.5":{"fixed_cny":27.1256},
		"topaz-proteus":{"fixed_cny":27.1256},
		"topaz-starlight-fast-2":{"fixed_cny":27.1256}
	}`))
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "topaz-standard-v2", QuotaType: 1, ModelPrice: 0.05},
		{ModelName: "topaz-proteus", QuotaType: 1, ModelPrice: 0.05},
	})
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Nil(t, row.PerRequest, row.ModelName)
		require.Equal(t, "upscale", row.DisplayKind, row.ModelName)
		require.NotNil(t, row.InvoiceBilling, row.ModelName)
		require.NotNil(t, row.InvoiceBilling.ReservationCNY, row.ModelName)
		require.InDelta(t, 27.1256, *row.InvoiceBilling.ReservationCNY, 1e-9)
	}
	require.Equal(t, "image", rows[0].InvoiceBilling.MediaType)
	require.Equal(t, "video", rows[1].InvoiceBilling.MediaType)
	payload, err := json.Marshal(rows[0])
	require.NoError(t, err)
	require.Contains(t, string(payload), `"invoice_billing":{"media_type":"image","reservation_cny":27.1256}`)
	require.NotContains(t, string(payload), `"per_request_cny"`)
}

func TestEnterpriseWan3PricesAreSecondsAtSavedDiscount(t *testing.T) {
	old := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(old)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"wan3.0-video":{"fixed_cny":0.305163}}`))
	rows := enterprisePriceRows([]model.Pricing{{ModelName: "wan3.0-video", QuotaType: 1, ModelPrice: 0.05}})
	require.Len(t, rows, 1)
	require.Nil(t, rows[0].PerRequest)
	require.InDelta(t, 0.305163, rows[0].PerSecond["480p"], 1e-9)
	require.InDelta(t, 0.610326, rows[0].PerSecond["720p"], 1e-9)
	require.InDelta(t, 1.220652, rows[0].PerSecond["1080p"], 1e-9)
	require.Equal(t, "video", rows[0].DisplayKind)
}

func TestEnterpriseVideoTokenPricingNoteRequiresReferenceRate(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
	})
	fast := ratio_setting.VideoTemplate("seedance")
	fast.ID, fast.Label = "seedance-2.0-fast", "Seedance 2.0 Fast"
	fast.Resolutions = []string{"480p", "720p"}
	fast.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"480p": {Output: 11.1, Input: 6.6},
		"720p": {Output: 11.1, Input: 6.6},
	}}
	noRef := fast
	noRef.ID, noRef.Label = "seedance-no-ref", "Seedance No Ref"
	noRef.Resolutions = []string{"720p"}
	noRef.Videos = ratio_setting.VideoReferenceLimits{}
	noRef.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"720p": {Output: 11.1, Input: 0},
	}}
	catalogJSON, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{
		fast.ID:  fast,
		noRef.ID: noRef,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogJSON)))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"seedance-2.0-fast":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":11.1,"reference_video":6.6},"720p":{"output":11.1,"reference_video":6.6}}}},
		"seedance-no-ref":{"video_pricing":{"mode":"tokens","rates":{"720p":{"output":11.1,"reference_video":0}}}}
	}`))
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "seedance-2.0-fast"},
		{ModelName: "seedance-no-ref"},
	})
	require.Len(t, rows, 2)
	require.Equal(t, videoTokenReferencePricingNote, rows[0].Note)
	require.Empty(t, rows[1].Note)
}

func TestEnterpriseSeedAudio15OriginalCNYMinutePricing(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	oldFX := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.7814
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = oldFX
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"seed-audio-1.5":{"fixed_cny":1.01721},
		"seed-audio-1.5-stem-separation":{"fixed_cny":0.33907},
		"seed-audio-1.5-video-dubbing":{"fixed_cny":6.10326},
		"seed-audio-1.5-video-translation":{"fixed_cny":4.06884}
	}`))
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "seed-audio-1.5"},
		{ModelName: "seed-audio-1.5-stem-separation"},
		{ModelName: "seed-audio-1.5-video-dubbing"},
		{ModelName: "seed-audio-1.5-video-translation"},
	})
	require.Len(t, rows, 4)
	expected := []float64{1.01721, 0.33907, 6.10326, 4.06884}
	for i, row := range rows {
		require.Equal(t, "per_request", row.Mode, row.ModelName)
		require.Equal(t, "minute", row.Unit, row.ModelName)
		require.Equal(t, "audio", row.DisplayKind, row.ModelName)
		require.NotNil(t, row.PerRequest, row.ModelName)
		require.InDelta(t, expected[i], *row.PerRequest, 1e-6, row.ModelName)
	}
}

func TestEnterprisePricesOfficialComparisonsClassificationAndAdminOverrides(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	oldCatalog := ratio_setting.VideoCatalogJSON()
	oldFX := operation_setting.USDExchangeRate
	oldMap := common.OptionMap
	operation_setting.USDExchangeRate = 6.7814
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = oldFX
		common.OptionMap = oldMap
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
	})

	h3Beef := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	h3Beef.ID, h3Beef.Label = ratio_setting.FalH3BeefTVModel, "MiniMax H3 BeefTV"
	h3Beef.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	h3Beef.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 * 1024 * 1024, MaxTotalSeconds: 15}
	h3Beef.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	h3Beef.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 15, Default: 5}
	h3Beef.Resolutions = []string{"480p", "768p", "1080p"}
	h3Beef.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.05},
			"768p":  {Output: 0.08},
			"1080p": {Output: 0.30},
		},
		FreeReferenceImages: 9,
	}
	h3Base := h3Beef
	h3Base.ID, h3Base.Label = ratio_setting.FalH3BaseModel, "MiniMax H3"
	h3Base.Resolutions = []string{"480p", "768p", "2k", "4k"}
	h3Base.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p": {Output: 0.508605},
			"768p": {Output: 0.610326},
			"2k":   {Output: 1.322373},
			"4k":   {Output: 1.627536},
		},
		ReferenceImage:      0.813768,
		FreeReferenceImages: 5,
	}
	kling := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	kling.ID, kling.Label = "kling-video-v3", "Kling V3"
	kling.Pricing = ratio_setting.VideoPricing{
		Mode:  "seconds",
		Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 0.90}},
	}
	catJSON, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{
		h3Beef.ID: h3Beef,
		h3Base.ID: h3Base,
		kling.ID:  kling,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catJSON)))

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"minimax-h3-beeftv":{"video_pricing":{"mode":"seconds","rates":{"480p":{"output":0.05},"768p":{"output":0.08},"1080p":{"output":0.30}},"free_reference_images":9}},
		"minimax-h3":{"video_pricing":{"mode":"seconds","rates":{"480p":{"output":0.508605},"768p":{"output":0.610326},"2k":{"output":1.322373},"4k":{"output":1.627536}},"reference_image":0.813768,"free_reference_images":5}},
		"kling-video-v3":{"video_pricing":{"mode":"seconds","rates":{"720p":{"output":0.90}}}},
		"wan3.0-video":{"fixed_cny":0.405},
		"birefnet-beeftv":{"fixed_cny":0.02},
		"scene-3d-beeftv":{"fixed_cny":0.02},
		"hy-image-v3":{"fixed_cny":0.20},
		"qwen3-tts-beeftv":{"input_cny":20,"output_cny":0,"cache_read_cny":0,"cache_write_cny":0}
	}`))

	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "minimax-h3-beeftv"},
		{ModelName: "minimax-h3"},
		{ModelName: "kling-video-v3"},
		{ModelName: "wan3.0-video"},
		{ModelName: "flashvsr-plus-beeftv"},
		{ModelName: "seedvr2-beeftv"},
		{ModelName: "birefnet-beeftv"},
		{ModelName: "scene-3d-beeftv"},
		{ModelName: "hy-image-v3"},
		{ModelName: "qwen3-tts-beeftv"},
	})
	byName := map[string]enterpriseModelPrice{}
	for _, row := range rows {
		byName[row.ModelName] = row
	}

	// Self-hosted H3: 480p ~0.147x, 768p ~0.197x, 1080p ~0.521x (vs H3 768p + FlashVSR+ 1080p)
	require.Equal(t, "video", byName["minimax-h3-beeftv"].DisplayKind)
	require.NotEmpty(t, byName["minimax-h3-beeftv"].OfficialSource)
	h3BeefRatios := map[string]*float64{}
	for _, item := range byName["minimax-h3-beeftv"].VideoOfficial {
		h3BeefRatios[item.Resolution] = item.OutputRatio
	}
	require.NotNil(t, h3BeefRatios["480p"])
	require.InDelta(t, 0.05/(0.05*6.7814), *h3BeefRatios["480p"], 1e-4)
	require.NotNil(t, h3BeefRatios["768p"])
	require.InDelta(t, 0.08/(0.06*6.7814), *h3BeefRatios["768p"], 1e-4)
	require.NotNil(t, h3BeefRatios["1080p"])
	require.InDelta(t, 0.30/(0.06*6.7814+1920.0*1080.0*24.0/1_000_000.0*0.0005*6.7814), *h3BeefRatios["1080p"], 1e-4)

	// Base H3: 1.5x across all 4 tiers
	for _, item := range byName["minimax-h3"].VideoOfficial {
		require.NotNil(t, item.OutputRatio, item.Resolution)
		require.InDelta(t, 1.5, *item.OutputRatio, 1e-4, item.Resolution)
	}
	// Kling V3: 1.0x
	require.Len(t, byName["kling-video-v3"].VideoOfficial, 1)
	require.InDelta(t, 1.0, *byName["kling-video-v3"].VideoOfficial[0].OutputRatio, 1e-6)
	// Wan 3.0: 1.35x across all 3 tiers
	require.Len(t, byName["wan3.0-video"].VideoOfficial, 3)
	for _, item := range byName["wan3.0-video"].VideoOfficial {
		require.InDelta(t, 1.35, *item.OutputRatio, 1e-6, item.Resolution)
	}
	// FlashVSR+ & SeedVR2 classified as upscale; BiRefNet classified as media_processing
	require.Equal(t, "upscale", byName["flashvsr-plus-beeftv"].DisplayKind)
	require.NotEmpty(t, byName["flashvsr-plus-beeftv"].VideoOfficial)
	require.NotNil(t, byName["flashvsr-plus-beeftv"].VideoOfficial[0].OutputRatio)
	require.Less(t, *byName["flashvsr-plus-beeftv"].VideoOfficial[0].OutputRatio, 0.35)
	require.Equal(t, "upscale", byName["seedvr2-beeftv"].DisplayKind)
	require.Equal(t, "image", byName["seedvr2-beeftv"].Unit)
	require.Equal(t, "media_processing", byName["birefnet-beeftv"].DisplayKind)
	require.Equal(t, "image", byName["birefnet-beeftv"].Unit)
	require.Equal(t, "media_processing", byName["scene-3d-beeftv"].DisplayKind)
	require.Equal(t, "image", byName["scene-3d-beeftv"].Unit)
	// Hy-Image v3 (1.0x) and Qwen3-TTS (0.25x)
	require.InDelta(t, 1.0, byName["hy-image-v3"].OfficialPriceRatios["每张图像"], 1e-6)
	require.InDelta(t, 0.25, byName["qwen3-tts-beeftv"].OfficialPriceRatios["输入"], 1e-6)

	// Admin display overrides take effect immediately
	common.OptionMap[model.EnterprisePricingDisplayOptionKey] = `{"birefnet-beeftv":{"display_kind":"upscale","sort_order":1,"display_name":"自定义抠图","feature_project":"人像抠图"}}`
	rowsOverridden := enterprisePriceRows([]model.Pricing{{ModelName: "birefnet-beeftv"}})
	require.Len(t, rowsOverridden, 1)
	require.Equal(t, "upscale", rowsOverridden[0].DisplayKind)
	require.True(t, rowsOverridden[0].DisplayKindOverride)
	require.NotNil(t, rowsOverridden[0].SortOrder)
	require.Equal(t, 1, *rowsOverridden[0].SortOrder)
	require.Equal(t, "自定义抠图", rowsOverridden[0].DisplayName)
	require.Equal(t, "人像抠图", rowsOverridden[0].FeatureProject)

	// Admin per_second override on a video_tokens model takes effect on OutputRatio
	// and does not mix stale built-in VideoTokenRates InputRatio for that resolution.
	tokenVideoRow := enterpriseModelPrice{
		ModelName: "seedance-2.0",
		Mode:      "video_tokens",
		VideoTokenRates: []ratio_setting.VideoTokenRate{
			{Resolution: "720p", OutputCNY: 46, InputCNY: 28},
		},
	}
	common.OptionMap[model.OfficialModelPricesOptionKey] = `{"seedance-2.0":{"per_second":{"720p":1.9872},"source":"https://example.com/seedance"}}`
	attachOfficialComparison(&tokenVideoRow, model.OfficialPricesForDisplay())
	require.Len(t, tokenVideoRow.VideoOfficial, 1)
	require.NotNil(t, tokenVideoRow.VideoOfficial[0].OutputRatio)
	require.InDelta(t, 0.5, *tokenVideoRow.VideoOfficial[0].OutputRatio, 1e-6)
	require.Nil(t, tokenVideoRow.VideoOfficial[0].InputRatio)
	require.Equal(t, "https://example.com/seedance", tokenVideoRow.OfficialSource)

	// Admin display_name override wins over pre-populated video model DisplayName on /v1/models,
	// while models without an admin override keep their pre-populated DisplayName.
	common.OptionMap[model.EnterprisePricingDisplayOptionKey] = `{"minimax-h3":{"display_name":"MiniMax H3 定制名"}}`
	videoEntry := dto.OpenAIModels{Id: "minimax-h3", DisplayName: "MiniMax H3"}
	applyEnterpriseModelDisplayName(&videoEntry)
	require.Equal(t, "MiniMax H3 定制名", videoEntry.DisplayName)

	untouchedVideo := dto.OpenAIModels{Id: "wan3.0-video", DisplayName: "Wan 3.0"}
	applyEnterpriseModelDisplayName(&untouchedVideo)
	require.Equal(t, "Wan 3.0", untouchedVideo.DisplayName)
}

func TestWandVegaPrevisDefaultsTo3DDisplayKindAndAllowsOverride(t *testing.T) {
	oldMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = oldMap })

	row := enterpriseModelPrice{
		ModelName: "wand-vega-previs-1.0-flash",
		Mode:      "tokens",
	}
	require.Equal(t, "3d", enterpriseDisplayKind(row.ModelName, row))

	applyEnterpriseDisplayOverride(&row, map[string]model.EnterprisePricingDisplayOverride{
		"wand-vega-previs-1.0-flash": {DisplayKind: "video"},
	})
	require.Equal(t, "video", row.DisplayKind)
	require.True(t, row.DisplayKindOverride)
}
