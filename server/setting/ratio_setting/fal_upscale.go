package ratio_setting

import (
	"fmt"
	"math"
	"net/url"
	"strings"
)

type FalUpscaleModel struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	MediaType       string  `json:"media_type"`
	Endpoint        string  `json:"endpoint"`
	ProviderModel   string  `json:"provider_model"`
	PollRoot        string  `json:"poll_root,omitempty"`
	Mode            string  `json:"mode,omitempty"`
	SelfHosted      bool    `json:"self_hosted,omitempty"`
	MaxVideoSeconds float64 `json:"max_video_seconds,omitempty"`
}

const (
	// New Topaz tasks sell at supplier cost plus 100%; existing tasks keep their snapshot.
	FalUpscaleMarkup = 2.0
	TopazStandard    = "topaz-standard-v2"
	TopazWonder      = "topaz-wonder-3.5"
	TopazProteus     = "topaz-proteus"
	TopazStarlight   = "topaz-starlight-fast-2"

	FlashVSRPlusBeefTV      = "flashvsr-plus-beeftv"
	SeedVR2BeefTV           = "seedvr2-beeftv"
	FlashVSRMaxVideoSeconds = 60.0

	FlashVSRDefaultRate1080pCNY = 0.05
	FlashVSRDefaultRate2KCNY    = 0.08
	FlashVSRDefaultRate4KCNY    = 0.15
	SeedVR2DefaultPerImageCNY   = 0.08
)

// FalUpscaleModels returns the four Topaz invoice-billed fal models.
// Existing Topaz invoice tests iterate this slice directly.
func FalUpscaleModels() []FalUpscaleModel {
	return []FalUpscaleModel{
		{ID: TopazStandard, Label: "Topaz Standard V2", MediaType: "image", Endpoint: "topaz/upscale/image/precision", ProviderModel: "Standard V2", PollRoot: "topaz/upscale/requests/", Mode: "precision"},
		{ID: TopazWonder, Label: "Topaz Wonder 3.5", MediaType: "image", Endpoint: "topaz/upscale/image/generative", ProviderModel: "Wonder 3.5", PollRoot: "topaz/upscale/requests/", Mode: "generative"},
		{ID: TopazProteus, Label: "Topaz Proteus", MediaType: "video", Endpoint: "topaz/upscale/video/precision", ProviderModel: "Proteus", PollRoot: "topaz/upscale/requests/", Mode: "precision"},
		{ID: TopazStarlight, Label: "Topaz Starlight Fast 2", MediaType: "video", Endpoint: "topaz/upscale/video/generative", ProviderModel: "Starlight Fast 2", PollRoot: "topaz/upscale/requests/", Mode: "generative"},
	}
}

// SelfHostedUpscaleModels returns BeefTV self-hosted upscale models served over
// the FAL-compatible gateway protocol with fixed CNY pricing (never official fal.ai).
func SelfHostedUpscaleModels() []FalUpscaleModel {
	return []FalUpscaleModel{
		{
			ID:              FlashVSRPlusBeefTV,
			Label:           "短视频超分",
			MediaType:       "video",
			Endpoint:        "openimaginglab/flashvsr-plus",
			ProviderModel:   "flashvsr-plus",
			PollRoot:        "openimaginglab/flashvsr-plus/requests/",
			Mode:            "generative",
			SelfHosted:      true,
			MaxVideoSeconds: FlashVSRMaxVideoSeconds,
		},
		{
			ID:            SeedVR2BeefTV,
			Label:         "高清图片超分",
			MediaType:     "image",
			Endpoint:      "bytedance/seedvr2",
			ProviderModel: "seedvr2-3b",
			PollRoot:      "bytedance/seedvr2/requests/",
			Mode:          "generative",
			SelfHosted:    true,
		},
	}
}

func AllFalUpscaleModels() []FalUpscaleModel {
	topaz := FalUpscaleModels()
	self := SelfHostedUpscaleModels()
	out := make([]FalUpscaleModel, 0, len(topaz)+len(self))
	out = append(out, topaz...)
	out = append(out, self...)
	return out
}

func (m FalUpscaleModel) EffectivePollRoot() string {
	if m.PollRoot != "" {
		return m.PollRoot
	}
	return "topaz/upscale/requests/"
}

func FalUpscaleForModel(id string) (FalUpscaleModel, bool) {
	for _, spec := range AllFalUpscaleModels() {
		if spec.ID == id {
			return spec, true
		}
	}
	return FalUpscaleModel{}, false
}

// IsOfficialFalHost reports whether rawURL points at official fal.ai or fal.run.
func IsOfficialFalHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	return host == "fal.run" || strings.HasSuffix(host, ".fal.run") || host == "fal.ai" || strings.HasSuffix(host, ".fal.ai")
}

// ValidateSelfHostedFalBaseURL ensures a self-hosted FAL-protocol model has an
// explicit, valid http(s) custom gateway base URL and never targets official fal.
func ValidateSelfHostedFalBaseURL(rawBase string) error {
	trimmed := strings.TrimSpace(rawBase)
	if trimmed == "" {
		return fmt.Errorf("self-hosted fal model requires a custom gateway base_url")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return fmt.Errorf("self-hosted fal model base_url must be a valid http(s) URL without credentials")
	}
	if IsOfficialFalHost(trimmed) {
		return fmt.Errorf("self-hosted fal model cannot route to official fal.ai")
	}
	return nil
}

// ValidateSelfHostedUpscaleVideoPricing reports whether price is a valid
// EnterpriseCNYPricebook seconds-mode tier override for a self-hosted video upscale model.
func ValidateSelfHostedUpscaleVideoPricing(name string, p EnterpriseCNYModelPrice) bool {
	spec, ok := FalUpscaleForModel(name)
	if !ok || !spec.SelfHosted || spec.MediaType != "video" {
		return false
	}
	if p.VideoPricing == nil || p.VideoPricing.Mode != "seconds" || p.VideoPricing.FalReference != nil {
		return false
	}
	for _, tier := range []string{"1080p", "2k", "4k"} {
		rate, exists := p.VideoPricing.Rates[tier]
		if !exists || math.IsNaN(rate.Output) || math.IsInf(rate.Output, 0) || rate.Output <= 0 {
			return false
		}
	}
	return true
}

// FalUpscaleSelfHostedRates returns the CNY sell rates for a self-hosted upscale model,
// preferring EnterpriseCNYPricebook seconds-mode overrides when populated.
func FalUpscaleSelfHostedRates(id string) map[string]float64 {
	if id == FlashVSRPlusBeefTV {
		rates := map[string]float64{
			"1080p": FlashVSRDefaultRate1080pCNY,
			"2k":    FlashVSRDefaultRate2KCNY,
			"4k":    FlashVSRDefaultRate4KCNY,
		}
		if price, ok := EnterpriseCNYModelPriceFor(id); ok && ValidateSelfHostedUpscaleVideoPricing(id, price) {
			for tier := range rates {
				if override, exists := price.VideoPricing.Rates[tier]; exists && override.Output > 0 && !math.IsNaN(override.Output) && !math.IsInf(override.Output, 0) {
					rates[tier] = override.Output
				}
			}
		}
		return rates
	}
	return nil
}

// FalUpscaleSelfHostedImagePriceCNY returns the per-image CNY sell price for a
// self-hosted image upscale model (EnterpriseCNYPricebook FixedCNY override or default).
func FalUpscaleSelfHostedImagePriceCNY(id string) float64 {
	if price, ok := EnterpriseCNYModelPriceFor(id); ok && price.FixedCNY != nil && *price.FixedCNY > 0 && !math.IsNaN(*price.FixedCNY) && !math.IsInf(*price.FixedCNY, 0) {
		return *price.FixedCNY
	}
	return SeedVR2DefaultPerImageCNY
}

// FalUpscaleSelfHostedRatesForMarket returns per-second sell rates for a
// self-hosted video upscale model ("global" reads USD from GlobalUSDPricebook).
func FalUpscaleSelfHostedRatesForMarket(id, market string) map[string]float64 {
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		spec, ok := FalUpscaleForModel(id)
		if !ok || !spec.SelfHosted || spec.MediaType != "video" {
			return nil
		}
		price, exists := GetGlobalUSDModelPrice(spec.ID)
		if !exists || price.Mode != GlobalUSDPriceModeVideo || price.VideoPricing == nil || price.VideoPricing.Mode != "seconds" {
			return nil
		}
		rates := make(map[string]float64, 3)
		for _, tier := range []string{"1080p", "2k", "4k"} {
			rate, ok := price.VideoPricing.Rates[tier]
			if !ok || math.IsNaN(rate.Output) || math.IsInf(rate.Output, 0) || rate.Output <= 0 {
				return nil
			}
			rates[tier] = rate.Output
		}
		return rates
	}
	return FalUpscaleSelfHostedRates(id)
}

// FalUpscaleSelfHostedImagePriceForMarket returns the per-image sell price for a
// self-hosted image upscale model ("global" reads USD from GlobalUSDPricebook).
func FalUpscaleSelfHostedImagePriceForMarket(id, market string) (float64, bool) {
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		spec, ok := FalUpscaleForModel(id)
		if !ok || !spec.SelfHosted || spec.MediaType != "image" {
			return 0, false
		}
		if price, exists := GetGlobalUSDModelPrice(spec.ID); exists && price.Mode == GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 && !math.IsNaN(price.PerRequestUSD) && !math.IsInf(price.PerRequestUSD, 0) {
			return price.PerRequestUSD, true
		}
		return 0, false
	}
	return FalUpscaleSelfHostedImagePriceCNY(id), true
}

// FalUpscaleSelfHostedCostForMarket computes the exact fixed charge and resolved
// tier for a self-hosted upscale model in the requested wallet market.
func FalUpscaleSelfHostedCostForMarket(id, market string, width, height int, factor, durationSeconds float64) (float64, string, error) {
	spec, ok := FalUpscaleForModel(id)
	if !ok || !spec.SelfHosted {
		return 0, "", fmt.Errorf("unsupported self-hosted upscale model %q", id)
	}
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < 1 || factor > 4 {
		return 0, "", fmt.Errorf("upscale_factor must be between 1 and 4")
	}
	if spec.MediaType == "image" {
		cost, ok := FalUpscaleSelfHostedImagePriceForMarket(spec.ID, market)
		if !ok || cost <= 0 {
			return 0, "", fmt.Errorf("self-hosted upscale image price is unavailable for %s", spec.ID)
		}
		return math.Round(cost*10000) / 10000, "image", nil
	}
	if width <= 0 || height <= 0 {
		return 0, "", fmt.Errorf("video dimensions must be positive")
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds <= 0 {
		return 0, "", fmt.Errorf("video duration_seconds must be positive")
	}
	if spec.MaxVideoSeconds > 0 && durationSeconds > spec.MaxVideoSeconds {
		return 0, "", fmt.Errorf("video duration_seconds must be at most %d seconds", int(spec.MaxVideoSeconds))
	}
	shortEdge := width
	if height < width {
		shortEdge = height
	}
	targetShort := int(math.Round(float64(shortEdge) * factor))
	tier := "4k"
	switch {
	case targetShort <= 1080:
		tier = "1080p"
	case targetShort <= 1440:
		tier = "2k"
	}
	rates := FalUpscaleSelfHostedRatesForMarket(spec.ID, market)
	rate := rates[tier]
	if rate <= 0 {
		return 0, "", fmt.Errorf("self-hosted upscale tier %q price is unavailable", tier)
	}
	cost := math.Round(durationSeconds*rate*10000) / 10000
	floor := 0.01
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		floor = 0.0001
	}
	if cost < floor {
		cost = floor
	}
	return cost, tier, nil
}

// FalUpscaleSelfHostedCost computes the exact fixed CNY charge and resolved tier
// for a self-hosted upscale model.
func FalUpscaleSelfHostedCost(id string, width, height int, factor, durationSeconds float64) (float64, string, error) {
	return FalUpscaleSelfHostedCostForMarket(id, "enterprise", width, height, factor, durationSeconds)
}

func FalUpscaleReservation(name string, fx, usd float64) (float64, error) {
	spec, ok := FalUpscaleForModel(name)
	if !ok || spec.SelfHosted || math.IsNaN(fx) || math.IsInf(fx, 0) || fx < 5 || fx > 10 || math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 || usd > 100 {
		return 0, fmt.Errorf("Topaz requires a reviewed USD reservation and USD/CNY rate")
	}
	return usd * fx * FalUpscaleMarkup, nil
}

const (
	falUnitPriceUSD                   = 0.01
	falImageUnitsPerBlock             = 8.0
	falImageOutputPixelBlock          = 24_000_000.0
	falWonderImageOutputPixelBlock    = 8_000_000.0
	falVideoSecondsPerBlock           = 10.0
	falVideoUnits1080pPer10s          = 10.0
	falVideoUnits1440pPer10s          = 20.0
	falVideoUnits4KPer10s             = 60.0
	falStarlightVideoUnits1080pPer10s = 60.0
	falStarlightVideoUnits4KPer10s    = 130.0
)

func EstimateFalUpscaleReserveUSD(name string, factor float64, width, height int, durationSeconds, maxReserveUSD float64, frameRate ...float64) float64 {
	spec, ok := FalUpscaleForModel(name)
	if !ok || spec.SelfHosted {
		return maxReserveUSD
	}
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < 1 {
		factor = 2
	}
	var estimated float64
	if spec.MediaType == "image" {
		blocks := 1.0
		pixelBlock := falImageOutputPixelBlock
		if spec.ID == TopazWonder {
			pixelBlock = falWonderImageOutputPixelBlock
		}
		if width > 0 && height > 0 {
			outputPixels := float64(width) * float64(height) * factor * factor
			if b := math.Ceil(outputPixels / pixelBlock); b > 1 {
				blocks = b
			}
		} else if factor > 2 {
			if b := math.Ceil((factor * factor) / 4); b > 1 {
				blocks = b
			}
		}
		estimated = blocks * falImageUnitsPerBlock * falUnitPriceUSD
	} else {
		blocks := 1.0
		if durationSeconds > 0 && !math.IsNaN(durationSeconds) && !math.IsInf(durationSeconds, 0) {
			if b := math.Ceil(durationSeconds / falVideoSecondsPerBlock); b > 1 {
				blocks = b
			}
		}
		unitsPerBlock := falVideoUnits1080pPer10s
		if spec.ID == TopazStarlight {
			unitsPerBlock = falStarlightVideoUnits1080pPer10s
			if width > 0 && height > 0 {
				outputPixels := float64(width) * float64(height) * factor * factor
				if outputPixels > 1920*1080 {
					unitsPerBlock = falStarlightVideoUnits4KPer10s
				}
			} else if factor > 2 {
				unitsPerBlock = falStarlightVideoUnits4KPer10s
			}
			if len(frameRate) > 0 && frameRate[0] > 30.0+1e-3 && !math.IsNaN(frameRate[0]) && !math.IsInf(frameRate[0], 0) {
				if fpsBlocks := math.Ceil((frameRate[0] - 1e-3) / 30.0); fpsBlocks > 1 {
					unitsPerBlock *= fpsBlocks
				}
			}
		} else if width > 0 && height > 0 {
			outputPixels := float64(width) * float64(height) * factor * factor
			if outputPixels > 2560*1440 {
				unitsPerBlock = falVideoUnits4KPer10s
			} else if outputPixels > 1920*1080 {
				unitsPerBlock = falVideoUnits1440pPer10s
			}
		} else if factor > 2 {
			unitsPerBlock = falVideoUnits4KPer10s
		}
		estimated = blocks * unitsPerBlock * falUnitPriceUSD
	}
	if !math.IsNaN(maxReserveUSD) && !math.IsInf(maxReserveUSD, 0) && maxReserveUSD > 0 && estimated > maxReserveUSD {
		return maxReserveUSD
	}
	return math.Round(estimated*100) / 100
}
