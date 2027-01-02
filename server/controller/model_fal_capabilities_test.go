package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestFalH3ProjectsBeefTVCatalogCapabilities(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.Pricing.Rates["768p"] = ratio_setting.VideoRate{Output: 0.2441304}
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, spec.Label, entry.DisplayName)
	require.NotEmpty(t, entry.VideoCapabilitiesVersion)
	capability := entry.VideoCapabilities
	require.Equal(t, "768p", capability["defaultResolution"])
	require.Equal(t, map[string]any{"supported": false, "default": true}, capability["generateAudio"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, capability["watermark"])
	require.Equal(t, []string{"text_to_video", "image_to_video", "audio_to_video"}, capability["operations"])
	require.Equal(t, "CNY", entry.VideoPricing["currency"])
	require.Equal(t, []string{"768p：¥0.2441 / 秒"}, entry.VideoPricing["display_lines"])
}

func TestBeefTVFalH3DeclarativeCapabilitiesAndDisplayLines(t *testing.T) {
	t.Run("minimax-h3 base", func(t *testing.T) {
		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
		spec.ID = ratio_setting.FalH3BaseModel
		spec.Label = "MiniMax H3"
		spec.Resolutions = []string{"768p", "480p", "2k", "4k"}
		spec.Pricing = ratio_setting.VideoPricing{
			Mode:                "seconds",
			FreeReferenceImages: 5,
			ReferenceImage:      0.813768,
			Rates: map[string]ratio_setting.VideoRate{
				"4k":   {Output: 1.627536},
				"768p": {Output: 0.610326},
				"480p": {Output: 0.508605},
				"2k":   {Output: 1.322373},
			},
		}
		entry := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilities(&entry, spec)
		cap := entry.VideoCapabilities
		require.Contains(t, cap["operations"], "reference_to_video")
		require.Equal(t, false, cap["middleFrame"])
		require.Equal(t, false, cap["referenceOrder"])
		require.Equal(t, true, cap["frameRatioAdaptive"])
		require.Equal(t, true, cap["preferReferenceMode"])
		require.NotContains(t, cap, "scenePresets")
		require.Equal(t, map[string]any{
			"image_to_video": map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 1},
		}, cap["operationReferences"])
		require.Equal(t, map[string]any{
			"seed":                 true,
			"promptExpansionModes": []string{"disabled", "fast", "balanced", "quality"},
		}, cap["controls"])
		require.Equal(t, []string{
			"480p：¥0.5086 / 秒",
			"768p：¥0.6103 / 秒",
			"2k：¥1.3224 / 秒",
			"4k：¥1.6275 / 秒",
			"前 5 张参考图免费，之后 ¥0.8138 / 张",
		}, entry.VideoPricing["display_lines"])
		require.Equal(t, 0.813768, entry.VideoPricing["reference_image"])
		require.Equal(t, 5, entry.VideoPricing["free_reference_images"])
	})

	t.Run("minimax-h3-beeftv self-hosted", func(t *testing.T) {
		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
		spec.ID = ratio_setting.FalH3BeefTVModel
		spec.Label = "MiniMax H3 BeefTV"
		spec.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
		spec.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 * 1024 * 1024, MaxTotalSeconds: 15}
		spec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
		spec.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 10, Default: 5}
		spec.Resolutions = []string{"768p", "480p", "1080p"}
		spec.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"}
		spec.Pricing = ratio_setting.VideoPricing{
			Mode:                "seconds",
			FreeReferenceImages: 9,
			ReferenceImage:      0,
			Rates: map[string]ratio_setting.VideoRate{
				"1080p": {Output: 0.30},
				"768p":  {Output: 0.15},
				"480p":  {Output: 0.10},
			},
		}
		entry := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilities(&entry, spec)
		cap := entry.VideoCapabilities
		require.Equal(t, "MiniMax H3 BeefTV", entry.DisplayName)
		require.Contains(t, cap["operations"], "reference_to_video")
		require.Contains(t, cap["operations"], "inpaint")
		require.Contains(t, cap["operations"], "replace_element")
		opRefs := cap["operationReferences"].(map[string]any)
		require.Equal(t, map[string]any{"maxImages": 0, "maxVideos": 1, "maxAudios": 0}, opRefs["inpaint"])
		require.Equal(t, map[string]any{"maxImages": 0, "maxVideos": 1, "maxAudios": 0}, opRefs["replace_element"])
		require.Equal(t, false, cap["middleFrame"])
		require.Equal(t, false, cap["referenceOrder"])
		require.Equal(t, false, cap["frameRatioAdaptive"])
		require.Equal(t, true, cap["preferReferenceMode"])
		require.Equal(t, ratio_setting.FalH3BeefTVScenePresets(), cap["scenePresets"])
		require.Equal(t, []string{
			"480p：¥0.1 / 秒",
			"768p：¥0.15 / 秒",
			"1080p：¥0.3 / 秒",
		}, entry.VideoPricing["display_lines"])
		require.NotContains(t, entry.VideoPricing, "reference_invoice")
		require.NotContains(t, entry.VideoPricing, "reference_image")

		prevCatalog := ratio_setting.VideoCatalogJSON()
		prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog))
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
		})
		catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))
		require.Equal(t, "video", enterpriseUnpricedBilling(spec.ID, model.Pricing{}))

		bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
			spec.ID: {VideoPricing: &spec.Pricing},
		})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

		enterpriseEntry := dto.OpenAIModels{Id: spec.ID}
		applyEnterpriseVideoModelCapabilities(&enterpriseEntry)
		require.Equal(t, "MiniMax H3 BeefTV", enterpriseEntry.DisplayName)
		require.NotEmpty(t, enterpriseEntry.VideoCapabilitiesVersion)
		require.Contains(t, enterpriseEntry.VideoCapabilities["operations"], "reference_to_video")
		require.Equal(t, []string{"480p：¥0.1 / 秒", "768p：¥0.15 / 秒", "1080p：¥0.3 / 秒"}, enterpriseEntry.VideoPricing["display_lines"])
	})

	t.Run("minimax-h3-max with and without reference invoice", func(t *testing.T) {
		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
		spec.ID = ratio_setting.FalH3MaxModel
		spec.Label = "MiniMax H3 Max"
		spec.Pricing = ratio_setting.VideoPricing{
			Mode: "seconds",
			Rates: map[string]ratio_setting.VideoRate{
				"1080p": {Output: 0.9765216},
				"480p":  {Output: 0.305163},
				"768p":  {Output: 0.4882608},
			},
		}
		withoutRef := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilities(&withoutRef, spec)
		require.NotContains(t, withoutRef.VideoCapabilities["operations"], "reference_to_video")
		require.Equal(t, false, withoutRef.VideoCapabilities["middleFrame"])
		require.Equal(t, false, withoutRef.VideoCapabilities["referenceOrder"])

		spec.Pricing.FalReference = &ratio_setting.FalReferencePricing{USDCNY: 6.7814, ReserveUSD: 2}
		entry := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilities(&entry, spec)
		cap := entry.VideoCapabilities
		require.Contains(t, cap["operations"], "reference_to_video")
		require.Equal(t, true, cap["middleFrame"])
		require.Equal(t, true, cap["referenceOrder"])
		require.Equal(t, false, cap["preferReferenceMode"])
		require.Equal(t, map[string]any{
			"image_to_video": map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 1},
		}, cap["operationReferences"])
		require.Equal(t, map[string]any{
			"seed":                 true,
			"promptExpansionModes": []string{"disabled", "balanced", "quality"},
		}, cap["controls"])
		require.Equal(t, []string{
			"480p：普通生成 ¥0.3052 / 秒",
			"768p：普通生成 ¥0.4883 / 秒",
			"1080p：普通生成 ¥0.9765 / 秒",
			"参考生成：实际美元账单 × 6.7814 × 1.5；预留 ¥20.3442，出账后结算",
		}, entry.VideoPricing["display_lines"])
		require.Equal(t, spec.Pricing.FalReference, entry.VideoPricing["reference_invoice"])
		require.NotEqual(t, withoutRef.VideoCapabilitiesVersion, entry.VideoCapabilitiesVersion)
	})

	t.Run("minimax-h3-max-turbo without and with reference invoice", func(t *testing.T) {
		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
		spec.ID = ratio_setting.FalH3Model
		spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
			"1080p": {Output: 0.4882608},
			"480p":  {Output: 0.1525815},
			"768p":  {Output: 0.2441304},
		}
		entry := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilities(&entry, spec)
		cap := entry.VideoCapabilities
		require.Equal(t, []string{"text_to_video", "image_to_video", "audio_to_video"}, cap["operations"])
		require.Equal(t, false, cap["middleFrame"])
		require.Equal(t, false, cap["referenceOrder"])
		require.Equal(t, false, cap["preferReferenceMode"])
		require.Equal(t, map[string]any{
			"image_to_video": map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 1},
		}, cap["operationReferences"])
		require.Equal(t, map[string]any{
			"seed":                 true,
			"promptExpansionModes": []string{"disabled", "balanced", "quality"},
		}, cap["controls"])
		require.Equal(t, []string{
			"480p：¥0.1526 / 秒",
			"768p：¥0.2441 / 秒",
			"1080p：¥0.4883 / 秒",
		}, entry.VideoPricing["display_lines"])

		spec.Pricing.FalReference = &ratio_setting.FalReferencePricing{USDCNY: 6.7814, ReserveUSD: 1}
		withRef := dto.OpenAIModels{Id: spec.ID}
		projectVideoModelCapabilities(&withRef, spec)
		withRefCap := withRef.VideoCapabilities
		require.Equal(t, []string{"text_to_video", "image_to_video", "audio_to_video", "reference_to_video"}, withRefCap["operations"])
		require.Equal(t, false, withRefCap["middleFrame"])
		require.Equal(t, true, withRefCap["referenceOrder"])
		require.Equal(t, false, withRefCap["preferReferenceMode"])
		require.NotEqual(t, entry.VideoCapabilitiesVersion, withRef.VideoCapabilitiesVersion)
	})

	t.Run("H3 styles and VHS damageLevels", func(t *testing.T) {
		versions := map[string]string{}
		for _, id := range []string{"minimax-h3-max-style-hand-drawn", "minimax-h3-max-style-vhs"} {
			spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
			spec.ID = id
			spec.Label = id
			spec.Images.Max = 1
			spec.Audios.Max = 0
			spec.Seconds.Min = 5
			spec.Resolutions = []string{"768p"}
			spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"768p": {Output: 0.4882608}}
			entry := dto.OpenAIModels{Id: id}
			projectVideoModelCapabilities(&entry, spec)
			cap := entry.VideoCapabilities
			require.Equal(t, false, cap["middleFrame"])
			require.Equal(t, false, cap["referenceOrder"])
			require.Equal(t, false, cap["preferReferenceMode"])
			require.Equal(t, map[string]any{
				"image_to_video": map[string]any{"maxImages": 1, "maxVideos": 0, "maxAudios": 0},
			}, cap["operationReferences"])
			if id == "minimax-h3-max-style-vhs" {
				require.Equal(t, map[string]any{
					"seed":         true,
					"damageLevels": []string{"light", "medium", "heavy"},
				}, cap["controls"])
			} else {
				require.Equal(t, map[string]any{"seed": true}, cap["controls"])
			}
			versions[id] = entry.VideoCapabilitiesVersion
		}
		require.NotEqual(t, versions["minimax-h3-max-style-hand-drawn"], versions["minimax-h3-max-style-vhs"], "controls must affect VideoCapabilitiesVersion")
	})
}

func TestFalH3FractionalDurationKeepsOlderClientCatalogReadable(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.Seconds.FractionalMin = .92
	spec.Seconds.Step = .01
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)
	data, err := common.Marshal(entry.VideoCapabilities)
	require.NoError(t, err)
	var legacy struct {
		Duration struct{ Min, Max, Step, Default int } `json:"duration"`
	}
	require.NoError(t, common.Unmarshal(data, &legacy))
	require.Equal(t, 1, legacy.Duration.Min)
	require.Equal(t, 1, legacy.Duration.Step)
	duration := entry.VideoCapabilities["duration"].(map[string]any)
	require.Equal(t, .92, duration["fractionalMin"])
	require.Equal(t, true, duration["continuous"])
}
