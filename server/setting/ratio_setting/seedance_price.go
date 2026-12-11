package ratio_setting

import (
	"fmt"
	"strings"
)

// SeedancePriceTier expresses token prices relative to the model's configured
// non-video 480p/720p ModelRatio. Both billing and price display use these ratios.
// Supplier table: https://ai.tokenspace.net.cn/apiDoc.html, checked 2026-08-31.
type SeedancePriceTier struct {
	Resolution string  `json:"resolution"`
	TextRatio  float64 `json:"text_ratio"`
	VideoRatio float64 `json:"video_ratio"`
}

const WhatsTokenSeedanceMiniModel = "seedance-2.0-mini"

var seedancePriceTiers = map[string][]SeedancePriceTier{
	// WhatsToken lists USD 3.5/M without video and USD 2.1/M with video.
	WhatsTokenSeedanceMiniModel: {{"480p", 1, 0.6}, {"720p", 1, 0.6}},
	"doubao-seedance-2-0-260128": {
		{"480p", 1, 28.0 / 46}, {"720p", 1, 28.0 / 46},
		{"1080p", 51.0 / 46, 31.0 / 46}, {"4k", 26.0 / 46, 16.0 / 46},
	},
	"doubao-seedance-2-0-fast-260128": {
		{"480p", 1, 22.0 / 37}, {"720p", 1, 22.0 / 37},
	},
	"doubao-seedance-2-0-mini-260615": {
		{"480p", 1, 14.0 / 23}, {"720p", 1, 14.0 / 23},
	},
	"doubao-seedance-2-5-260628": {
		{"480p", 1, 42.0 / 70}, {"720p", 1, 42.0 / 70},
		{"1080p", 77.0 / 70, 46.0 / 70},
	},
	"doubao-seedance-2-5-flash-261115": {
		{"480p", 1, 28.0 / 46}, {"720p", 1, 28.0 / 46},
	},
}

// Catalog names such as seedance-2.0 share the official token-tier shape.
// Only SeedancePriceTiersForDisplay may follow these aliases. Billing still
// uses SeedancePriceTiers / SeedanceTokenPriceRatio on the exact stored id.
var seedanceDisplayAliases = map[string]string{
	"seedance-2.0":       "doubao-seedance-2-0-260128",
	"seedance-2.0-fast":  "doubao-seedance-2-0-fast-260128",
	"seedance-2.5":       "doubao-seedance-2-5-260628",
	"seedance-2.5-flash": "doubao-seedance-2-5-flash-261115",
}

func SeedancePriceTiers(model string) []SeedancePriceTier {
	return append([]SeedancePriceTier(nil), seedancePriceTiers[model]...)
}

func SeedancePriceTiersForDisplay(model string) []SeedancePriceTier {
	if tiers := SeedancePriceTiers(model); len(tiers) > 0 {
		return tiers
	}
	if alias, ok := seedanceDisplayAliases[model]; ok {
		return SeedancePriceTiers(alias)
	}
	return nil
}

func SeedanceTokenPriceRatio(model, resolution string, videoInput bool) (float64, error) {
	tiers := seedancePriceTiers[model]
	if len(tiers) == 0 {
		return 1, nil // Preserve earlier Seedance models without these tiers.
	}
	resolution = strings.ToLower(strings.TrimSpace(resolution))
	if resolution == "" {
		resolution = "480p"
	}
	for _, tier := range tiers {
		if tier.Resolution == resolution {
			if videoInput {
				return tier.VideoRatio, nil
			}
			return tier.TextRatio, nil
		}
	}
	return 0, fmt.Errorf("resolution %q has no configured video token price for %s", resolution, model)
}
