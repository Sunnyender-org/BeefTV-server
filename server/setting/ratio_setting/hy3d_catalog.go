package ratio_setting

import (
	"math"
	"strings"
)

const (
	Hy3DModel      = "hy-3d-3.6"
	Hy3DFlashModel = "hy-3d-3.6-flash"

	// TokenHub Hunyuan 3D official credit rate: 1 积分 = 0.12 元人民币 (1.0x 原价).
	Hy3DCreditPriceCNY = 0.12
)

type Hy3DModelSpec struct {
	ID         string  `json:"id"`
	Label      string  `json:"label"`
	MinCredits int     `json:"min_credits"`
	MaxCredits int     `json:"max_credits"`
	ReserveCNY float64 `json:"reserve_cny"`
}

func AllHy3DModels() []Hy3DModelSpec {
	return []Hy3DModelSpec{
		{
			ID:         Hy3DFlashModel,
			Label:      "混元 3D 3.6 Flash",
			MinCredits: 10,
			MaxCredits: 30,
			ReserveCNY: Hy3DCreditCostCNY(30),
		},
		{
			ID:         Hy3DModel,
			Label:      "混元 3D 3.6",
			MinCredits: 25,
			MaxCredits: 75,
			ReserveCNY: Hy3DCreditCostCNY(75),
		},
	}
}

func Hy3DForModel(id string) (Hy3DModelSpec, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, spec := range AllHy3DModels() {
		if spec.ID == norm {
			return spec, true
		}
	}
	return Hy3DModelSpec{}, false
}

func IsHy3DUpstreamModel(names ...string) bool {
	for _, raw := range names {
		if _, ok := Hy3DForModel(raw); ok {
			return true
		}
	}
	return false
}

// Hy3DCreditPriceForMarket returns the per-credit unit price in the requested
// wallet market ("global" reads USD from GlobalUSDPricebook; otherwise CNY).
func Hy3DCreditPriceForMarket(id, market string) (float64, bool) {
	spec, ok := Hy3DForModel(id)
	if !ok {
		return 0, false
	}
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		if price, exists := GetGlobalUSDModelPrice(spec.ID); exists && price.Mode == GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 && !math.IsNaN(price.PerRequestUSD) && !math.IsInf(price.PerRequestUSD, 0) {
			return price.PerRequestUSD, true
		}
		return 0, false
	}
	return Hy3DCreditPriceCNY, true
}

func Hy3DCreditCostCNY(credits int) float64 {
	if credits <= 0 {
		return 0
	}
	return math.Round(float64(credits)*Hy3DCreditPriceCNY*10000) / 10000
}
