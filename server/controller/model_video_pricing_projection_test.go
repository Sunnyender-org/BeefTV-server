package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSeedanceFastAndMiniProjectVideoPricing(t *testing.T) {
	for _, id := range []string{"seedance-2.0-fast", "seedance-2.0-mini"} {
		t.Run(id, func(t *testing.T) {
			spec := ratio_setting.VideoTemplate("seedance")
			spec.ID, spec.Label = id, id
			spec.Resolutions = []string{"480p", "720p"}
			spec.Pricing = ratio_setting.VideoPricing{
				Mode: "tokens",
				Rates: map[string]ratio_setting.VideoRate{
					"480p": {Output: 30, Input: 18},
					"720p": {Output: 30, Input: 18},
				},
			}
			entry := dto.OpenAIModels{Id: id}
			projectVideoModelCapabilitiesForGroup(&entry, spec, "企业")
			require.Equal(t, id, entry.DisplayName)
			require.NotNil(t, entry.VideoPricing)
			require.Equal(t, "tokens", entry.VideoPricing["mode"])
			rates, ok := entry.VideoPricing["rates"].(map[string]ratio_setting.VideoRate)
			require.True(t, ok)
			require.Equal(t, 30.0, rates["720p"].Output)
			require.Equal(t, 18.0, rates["720p"].Input)
			require.NotEmpty(t, entry.VideoPricing["display_lines"])
		})
	}

	emptySpec := ratio_setting.VideoTemplate("seedance")
	emptySpec.ID = "seedance-2.0-mini"
	emptySpec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{}}
	emptyEntry := dto.OpenAIModels{Id: emptySpec.ID}
	projectVideoModelCapabilitiesForGroup(&emptyEntry, emptySpec, "企业")
	require.Nil(t, emptyEntry.VideoPricing)
}

func TestSeedanceCombinedSecondsProjectsMinReferenceSeconds(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label = "seedance-combined-fixture", "Seedance Combined"
	spec.Resolutions = []string{"720p", "1080p"}
	spec.Pricing = ratio_setting.VideoPricing{
		Mode:                "combined_seconds",
		MinReferenceSeconds: 4,
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 0.48, Input: 0.48},
			"1080p": {Output: 0.6, Input: 0.5},
		},
	}
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilitiesForGroup(&entry, spec, "企业")
	require.NotNil(t, entry.VideoPricing)
	require.Equal(t, "combined_seconds", entry.VideoPricing["mode"])
	require.Equal(t, 4, entry.VideoPricing["min_reference_seconds"])
	lines, ok := entry.VideoPricing["display_lines"].([]string)
	require.True(t, ok)
	require.Contains(t, lines, "720p：¥0.48 / 秒")
	require.Contains(t, lines, "1080p：¥0.6 / 秒，含参考视频按合计秒数 ¥0.5 / 秒")
	require.Contains(t, lines, "参考视频不足 4 秒按 4 秒计费")
}
