package ratio_setting

import (
	"math"
	"strings"
)

const (
	ArkSeed3DModel         = "doubao-seed3d-3.0"
	ArkSeed3DUpstreamModel = "doubao-seed3d-3-0-261128"

	// Volcengine Ark Doubao-Seed3D-3.0 official token rate (1.0x original price):
	// ¥0.08 / 1,000 tokens (¥80 / 1M tokens) for both geometry_tokens and texture_tokens.
	ArkSeed3DTokenPricePerKCNY = 0.08
	ArkSeed3DTokenPricePerMCNY = 80.0
)

type ArkSeed3DModelSpec struct {
	ID                 string   `json:"id"`
	Label              string   `json:"label"`
	PricePerKCNY       float64  `json:"price_per_k_cny"`
	PricePerMCNY       float64  `json:"price_per_m_cny"`
	GeometryQualities  []string `json:"geometry_qualities"`
	TextureResolutions []string `json:"texture_resolutions"`
	FileFormats        []string `json:"file_formats"`
	MaxImages          int      `json:"max_images"`
	MinReserveCNY      float64  `json:"min_reserve_cny"`
	MaxReserveCNY      float64  `json:"max_reserve_cny"`
}

func AllArkSeed3DModels() []ArkSeed3DModelSpec {
	return []ArkSeed3DModelSpec{
		{
			ID:                 ArkSeed3DModel,
			Label:              "豆包 Seed3D 3.0",
			PricePerKCNY:       ArkSeed3DTokenPricePerKCNY,
			PricePerMCNY:       ArkSeed3DTokenPricePerMCNY,
			GeometryQualities:  []string{"low", "medium", "high", "xhigh", "ultra"},
			TextureResolutions: []string{"4k", "8k"},
			FileFormats:        []string{"glb", "obj", "usd", "usdz", "fbx", "stl", "3mf"},
			MaxImages:          6,
			MinReserveCNY:      ArkSeed3DReserveCNY("low", false, ""),
			MaxReserveCNY:      ArkSeed3DReserveCNY("ultra", true, "8k"),
		},
	}
}

func ArkSeed3DForModel(id string) (ArkSeed3DModelSpec, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, spec := range AllArkSeed3DModels() {
		if spec.ID == norm {
			return spec, true
		}
	}
	return ArkSeed3DModelSpec{}, false
}

func IsArkSeed3DUpstreamModel(names ...string) bool {
	for _, raw := range names {
		norm := strings.ToLower(strings.TrimSpace(raw))
		if norm == "" {
			continue
		}
		if _, ok := ArkSeed3DForModel(norm); ok {
			return true
		}
		if strings.HasPrefix(norm, "doubao-seed3d-3-0") || strings.HasPrefix(norm, "doubao-seed3d-3.0") {
			return true
		}
	}
	return false
}

func IsAny3DModel(id string) bool {
	if _, ok := Hy3DForModel(id); ok {
		return true
	}
	_, ok := ArkSeed3DForModel(id)
	return ok
}

// ArkSeed3DReserveTokens returns a conservative pre-authorization token ceiling
// by geometry tier and texture option; unused reserve is refunded upon completion.
// Official Doubao-Seed3D-3.0 nominal token counts:
//   - geometry: low 14k, medium 18k, high 34k, xhigh 42k, ultra 182k
//   - texture:  4k 24k, 8k 36k (max ultra+8k = 218k tokens = ¥17.44)
func ArkSeed3DReserveTokens(geometryQuality string, texture bool, textureResolution string) int {
	geom := 16000
	switch strings.ToLower(strings.TrimSpace(geometryQuality)) {
	case "medium":
		geom = 24000
	case "high":
		geom = 40000
	case "xhigh":
		geom = 50000
	case "ultra":
		geom = 200000
	}
	tex := 0
	if texture {
		switch strings.ToLower(strings.TrimSpace(textureResolution)) {
		case "8k":
			tex = 44000
		default:
			tex = 28000
		}
	}
	return geom + tex
}

func ArkSeed3DTokenCost(tokens int, pricePerK float64) float64 {
	if tokens <= 0 || pricePerK <= 0 || math.IsNaN(pricePerK) || math.IsInf(pricePerK, 0) {
		return 0
	}
	return math.Round((float64(tokens)/1000.0)*pricePerK*10000) / 10000
}

func ArkSeed3DReserveCNY(geometryQuality string, texture bool, textureResolution string) float64 {
	return ArkSeed3DTokenCost(ArkSeed3DReserveTokens(geometryQuality, texture, textureResolution), ArkSeed3DTokenPricePerKCNY)
}

// ArkSeed3DTokenPricePerKForMarket returns the per-1K-token unit price in the
// requested wallet market ("global" stores USD per 1M tokens in GlobalUSDPricebook
// to match pricing.go unit="million_tokens", so divide by 1,000; enterprise/default returns CNY).
func ArkSeed3DTokenPricePerKForMarket(id, market string) (float64, bool) {
	spec, ok := ArkSeed3DForModel(id)
	if !ok {
		return 0, false
	}
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		if price, exists := GetGlobalUSDModelPrice(spec.ID); exists && price.Mode == GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 && !math.IsNaN(price.PerRequestUSD) && !math.IsInf(price.PerRequestUSD, 0) {
			return price.PerRequestUSD / 1000.0, true
		}
		return 0, false
	}
	return ArkSeed3DTokenPricePerKCNY, true
}
