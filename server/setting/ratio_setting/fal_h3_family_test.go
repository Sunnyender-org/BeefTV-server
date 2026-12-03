package ratio_setting

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFalH3FamilyCatalogPricesFreeImageAllowance(t *testing.T) {
	data, err := os.ReadFile("../../docs/runbooks/fal-h3-family-catalog.json")
	require.NoError(t, err)
	rows, err := ParseVideoCatalog(string(data))
	require.NoError(t, err)
	require.Len(t, rows, 8)
	for name, usd := range map[string]float64{FalH3Model: .024, FalH3MaxModel: .048, FalH3BaseModel: .06} {
		require.InDelta(t, usd*6.7814*1.5, rows[name].Pricing.Rates["768p"].Output, 1e-12)
	}
	base := rows[FalH3BaseModel]
	require.Equal(t, "2k", base.DefaultResolution())
	for _, count := range []int{0, 2, 5, 6, 9} {
		cost, err := base.Pricing.Cost("2k", 5, 0, count)
		require.NoError(t, err)
		require.InDelta(t, (5*.13+float64(max(0, count-5))*.08)*6.7814*1.5, cost, 1e-12)
	}
}

func TestFalH3BeefTVModelCatalogValidationAndPricing(t *testing.T) {
	raw := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"videos": {"max": 3, "min": 0, "maxBytes": 52428800, "maxTotalSeconds": 15},
			"audios": {"max": 3, "min": 0, "maxBytes": 15000000, "maxTotalSeconds": 15},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p", "480p", "1080p"],
			"ratios": ["16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"],
			"sizes": [],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {
					"1080p": {"output": 0.30, "reference_video": 0},
					"768p": {"output": 0.15, "reference_video": 0},
					"480p": {"output": 0.10, "reference_video": 0}
				},
				"reference_image": 0,
				"free_reference_images": 9,
				"min_reference_seconds": 0
			}
		}
	}`
	rows, err := ParseVideoCatalog(raw)
	require.NoError(t, err)
	spec := rows[FalH3BeefTVModel]
	require.True(t, IsFalH3BaseModel(spec.ID))
	require.Equal(t, "768p", spec.DefaultResolution())
	for _, count := range []int{0, 1, 5, 9} {
		cost, err := spec.Pricing.Cost("768p", 5, 0, count)
		require.NoError(t, err)
		require.InDelta(t, 0.75, cost, 1e-12)
		cost1080, err := spec.Pricing.Cost("1080p", 5, 0, count)
		require.NoError(t, err)
		require.InDelta(t, 1.50, cost1080, 1e-12)
	}

	withInvoice := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p"],
			"ratios": ["16:9"],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {"768p": {"output": 0.15, "reference_video": 0}},
				"fal_reference": {"usd_cny": 6.78, "reserve_usd": 1}
			}
		}
	}`
	_, err = ParseVideoCatalog(withInvoice)
	require.Error(t, err)

	require.Equal(t, []string{"480p", "768p", "1080p"}, FalH3AllowedResolutions(FalH3BeefTVModel))
	require.Equal(t, []string{"480p", "768p", "2k", "4k"}, FalH3AllowedResolutions(FalH3BaseModel))
	require.Equal(t, []string{"480p", "768p", "1080p"}, FalH3AllowedResolutions(FalH3Model))
	require.Equal(t, []string{"480p", "768p", "1080p"}, FalH3AllowedResolutions(FalH3MaxModel))

	for _, disallowed := range []string{"2k", "4k"} {
		badCatalog := `{
			"minimax-h3-beeftv": {
				"id": "minimax-h3-beeftv",
				"label": "MiniMax H3 BeefTV",
				"family": "minimax",
				"payload": "fal-h3",
				"source_group": "企业",
				"images": {"max": 9, "min": 0, "maxBytes": 31457280},
				"seconds": {"min": 5, "max": 10, "fallback": 5},
				"resolutions": ["768p", "` + disallowed + `"],
				"ratios": ["16:9"],
				"audio": true,
				"pricing": {
					"mode": "seconds",
					"rates": {"768p": {"output": 0.15}, "` + disallowed + `": {"output": 0.50}}
				}
			}
		}`
		_, err = ParseVideoCatalog(badCatalog)
		require.Error(t, err, disallowed)
	}

	shortMin := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"seconds": {"min": 1, "max": 10, "fallback": 3},
			"resolutions": ["768p"],
			"ratios": ["16:9"],
			"audio": true,
			"pricing": {"mode": "seconds", "rates": {"768p": {"output": 0.15}}}
		}
	}`
	_, err = ParseVideoCatalog(shortMin)
	require.Error(t, err)

	previousCatalog := VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, UpdateVideoCatalog(previousCatalog)) })
	require.NoError(t, UpdateVideoCatalog(raw))

	_, err = ParseEnterpriseCNYPricebook(`{
		"minimax-h3-beeftv": {
			"video_pricing": {
				"mode": "seconds",
				"rates": {"768p": {"output": 0.15}, "480p": {"output": 0.10}},
				"fal_reference": {"usd_cny": 6.78, "reserve_usd": 1}
			}
		}
	}`)
	require.Error(t, err)

	_, ok := ResolveEnterpriseVideoModelFromPrice(FalH3BeefTVModel, EnterpriseCNYModelPrice{
		VideoPricing: &VideoPricing{
			Mode:         "seconds",
			Rates:        map[string]VideoRate{"768p": {Output: 0.15}, "480p": {Output: 0.10}},
			FalReference: &FalReferencePricing{USDCNY: 6.78, ReserveUSD: 1},
		},
	})
	require.False(t, ok)

	_, ok = ResolveEnterpriseVideoModelFromPrice(FalH3BeefTVModel, EnterpriseCNYModelPrice{
		VideoPricing: &VideoPricing{
			Mode:                "seconds",
			Rates:               map[string]VideoRate{"768p": {Output: 0.15}, "480p": {Output: 0.10}},
			ReferenceImage:      0,
			FreeReferenceImages: 9,
		},
	})
	require.False(t, ok)

	resolved, ok := ResolveEnterpriseVideoModelFromPrice(FalH3BeefTVModel, EnterpriseCNYModelPrice{
		VideoPricing: &VideoPricing{
			Mode:                "seconds",
			Rates:               map[string]VideoRate{"1080p": {Output: 0.30}, "768p": {Output: 0.15}, "480p": {Output: 0.10}},
			ReferenceImage:      0,
			FreeReferenceImages: 9,
		},
	})
	require.True(t, ok)
	require.Equal(t, 0.30, resolved.Pricing.Rates["1080p"].Output)
	require.Equal(t, 0.15, resolved.Pricing.Rates["768p"].Output)
	require.Nil(t, resolved.Pricing.FalReference)
}

func TestUpdateVideoCatalogResilientKeepsValidModelsWhenOneEntryIsUnsupported(t *testing.T) {
	previousCatalog := VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, UpdateVideoCatalog(previousCatalog)) })

	mixed := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p", "480p"],
			"ratios": ["16:9"],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {"768p": {"output": 0.15}, "480p": {"output": 0.10}},
				"free_reference_images": 9
			}
		},
		"future-unknown-model": {
			"id": "future-unknown-model",
			"label": "Future Model",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 2, "min": 0, "maxBytes": 10485760},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p"],
			"ratios": ["16:9"],
			"audio": true,
			"pricing": {"mode": "seconds", "rates": {"768p": {"output": 0.20}}}
		}
	}`
	// Strict parser still rejects unknown models on admin save.
	_, strictErr := ParseVideoCatalog(mixed)
	require.Error(t, strictErr)

	// Resilient DB load preserves valid models and reports skipped ones.
	skipped, err := UpdateVideoCatalogResilient(mixed)
	require.NoError(t, err)
	require.Contains(t, skipped, "future-unknown-model")
	require.Len(t, skipped, 1)
	spec, ok := ConfiguredVideoModel(FalH3BeefTVModel)
	require.True(t, ok)
	require.Equal(t, "MiniMax H3 BeefTV", spec.Label)
	_, unknownPresent := ConfiguredVideoModel("future-unknown-model")
	require.False(t, unknownPresent)

	// All-invalid non-empty catalog returns an error and preserves the existing catalog.
	onlyInvalid := `{"future-unknown-model":{"id":"future-unknown-model","label":"Future","payload":"fal-h3","source_group":"企业"}}`
	skippedInvalid, err := UpdateVideoCatalogResilient(onlyInvalid)
	require.Error(t, err)
	require.Contains(t, skippedInvalid, "future-unknown-model")
	stillThere, ok := ConfiguredVideoModel(FalH3BeefTVModel)
	require.True(t, ok)
	require.Equal(t, "MiniMax H3 BeefTV", stillThere.Label)
}
