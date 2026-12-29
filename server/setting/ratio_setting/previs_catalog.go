package ratio_setting

import (
	"math"
	"strings"
)

const (
	PayloadTokenHubPrevis = "tokenhub-previs"

	WandVegaPrevisProModel   = "wand-vega-previs-1.0-pro"
	WandVegaPrevisFlashModel = "wand-vega-previs-1.0-flash"
	WandVegaPrevisLiteModel  = "wand-vega-previs-1.0-lite"

	TokenHubPrevisRenderCNYPerMinute = 0.21
)

// TokenHubPrevisPricing defines exact 1.0x TokenHub CNY unit rates for WAND Previs.
type TokenHubPrevisPricing struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	InputCNYPerM    float64 `json:"input_cny_per_m"`
	CacheWritePerM  float64 `json:"cache_write_cny_per_m"`
	CacheHitPerM    float64 `json:"cache_hit_cny_per_m"`
	OutputCNYPerM   float64 `json:"output_cny_per_m"`
	RenderCNYPerMin float64 `json:"render_cny_per_min"`
	ReserveCNY      float64 `json:"reserve_cny"`
	OutputsBlender  bool    `json:"outputs_blender"`
}

// TokenHubPrevisUsage captures token and cloud-render usage reported by /v1/wand/videos/previs/query.
type TokenHubPrevisUsage struct {
	InputTokens      int
	CachedReadTokens int
	CacheWriteTokens int
	OutputTokens     int
	TotalTokens      int
	RenderDuration   float64
}

func AllTokenHubPrevisModels() []TokenHubPrevisPricing {
	return []TokenHubPrevisPricing{
		{
			ID:              WandVegaPrevisProModel,
			Label:           "WAND-Vega-Previs 1.0 Pro",
			InputCNYPerM:    70.0,
			CacheWritePerM:  87.5,
			CacheHitPerM:    7.0,
			OutputCNYPerM:   350.0,
			RenderCNYPerMin: TokenHubPrevisRenderCNYPerMinute,
			ReserveCNY:      15.00,
			OutputsBlender:  true,
		},
		{
			ID:              WandVegaPrevisFlashModel,
			Label:           "WAND-Vega-Previs 1.0 Flash",
			InputCNYPerM:    14.0,
			CacheWritePerM:  28.0,
			CacheHitPerM:    0.7,
			OutputCNYPerM:   70.0,
			RenderCNYPerMin: TokenHubPrevisRenderCNYPerMinute,
			ReserveCNY:      5.00,
			OutputsBlender:  true,
		},
		{
			ID:              WandVegaPrevisLiteModel,
			Label:           "WAND-Vega-Previs 1.0 Lite",
			InputCNYPerM:    0.7,
			CacheWritePerM:  1.4,
			CacheHitPerM:    0.07,
			OutputCNYPerM:   3.5,
			RenderCNYPerMin: TokenHubPrevisRenderCNYPerMinute,
			ReserveCNY:      1.00,
			OutputsBlender:  false,
		},
	}
}

func TokenHubPrevisPricingFor(id string) (TokenHubPrevisPricing, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, spec := range AllTokenHubPrevisModels() {
		if spec.ID == norm {
			return spec, true
		}
	}
	return TokenHubPrevisPricing{}, false
}

// TokenHubPrevisPricingForMarket returns the Previs unit pricing in the requested
// wallet market ("global" reads USD rates from GlobalUSDPricebook; otherwise CNY).
func TokenHubPrevisPricingForMarket(id, market string) (TokenHubPrevisPricing, bool) {
	base, ok := TokenHubPrevisPricingFor(id)
	if !ok {
		return TokenHubPrevisPricing{}, false
	}
	if !strings.EqualFold(strings.TrimSpace(market), "global") {
		return base, true
	}
	price, exists := GetGlobalUSDModelPrice(base.ID)
	if !exists || price.Mode != GlobalUSDPriceModeToken || price.InputUSD <= 0 {
		return TokenHubPrevisPricing{}, false
	}
	cacheHit := price.InputUSD * 0.1
	if price.CacheReadUSD != nil && *price.CacheReadUSD >= 0 {
		cacheHit = *price.CacheReadUSD
	}
	cacheWrite := price.InputUSD * 2.0
	if price.CacheWriteUSD != nil && *price.CacheWriteUSD >= 0 {
		cacheWrite = *price.CacheWriteUSD
	}
	renderPerMin := 0.05
	if price.RenderUSDPerMin != nil && *price.RenderUSDPerMin >= 0 {
		renderPerMin = *price.RenderUSDPerMin
	}
	reserveUSD := 1.00
	switch base.ID {
	case WandVegaPrevisLiteModel:
		reserveUSD = 0.25
	case WandVegaPrevisFlashModel:
		reserveUSD = 1.00
	case WandVegaPrevisProModel:
		reserveUSD = 3.00
	}
	return TokenHubPrevisPricing{
		ID:              base.ID,
		Label:           base.Label,
		InputCNYPerM:    price.InputUSD,
		CacheWritePerM:  cacheWrite,
		CacheHitPerM:    cacheHit,
		OutputCNYPerM:   price.OutputUSD,
		RenderCNYPerMin: renderPerMin,
		ReserveCNY:      reserveUSD,
		OutputsBlender:  base.OutputsBlender,
	}, true
}

// ComputeCostCNY returns the exact 1.0x TokenHub CNY cost for 4-bucket planning tokens + cloud rendering.
// Live TokenHub responses report input_tokens inclusive of cached_read_tokens and cache_write_tokens
// (verified: input_tokens + output_tokens == total_tokens), so uncached input is input - hit - write.
func (p TokenHubPrevisPricing) ComputeCostCNY(u TokenHubPrevisUsage) float64 {
	in := max(0, u.InputTokens)
	hit := max(0, u.CachedReadTokens)
	write := max(0, u.CacheWriteTokens)
	out := max(0, u.OutputTokens)
	uncachedIn := max(0, in-hit-write)
	tokenCost := (float64(uncachedIn)*p.InputCNYPerM +
		float64(write)*p.CacheWritePerM +
		float64(hit)*p.CacheHitPerM +
		float64(out)*p.OutputCNYPerM) / 1_000_000.0
	renderSec := u.RenderDuration
	if math.IsNaN(renderSec) || math.IsInf(renderSec, 0) || renderSec < 0 {
		renderSec = 0
	}
	renderCost := (renderSec / 60.0) * p.RenderCNYPerMin
	total := tokenCost + renderCost
	if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
		return 0
	}
	return total
}

func WandVegaPrevisTemplate(modelID string) VideoModelSpec {
	p, ok := TokenHubPrevisPricingFor(modelID)
	if !ok {
		p, _ = TokenHubPrevisPricingFor(WandVegaPrevisProModel)
	}
	return VideoModelSpec{
		ID:          p.ID,
		Label:       p.Label,
		Family:      "wand-previs",
		Payload:     PayloadTokenHubPrevis,
		SourceGroup: "企业",
		Images:      VideoReferenceLimits{Max: 30, MaxBytes: 30 * 1024 * 1024},
		Videos:      VideoReferenceLimits{},
		Audios:      VideoReferenceLimits{},
		Resolutions: []string{"720p"},
		Ratios:      []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
		Sizes:       []string{},
		Audio:       false,
		Pricing: VideoPricing{
			Mode: "tokens",
			Rates: map[string]VideoRate{
				"720p": {
					Output: p.OutputCNYPerM,
					Input:  p.InputCNYPerM,
				},
			},
		},
	}
}
