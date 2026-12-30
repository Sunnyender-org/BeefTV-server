package ratio_setting

import (
	"fmt"
	"math"
	"strings"
)

type VideoDepthModel struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	Endpoint        string  `json:"endpoint"`
	ProviderModel   string  `json:"provider_model"`
	MaxVideoSeconds float64 `json:"max_video_seconds"`
	DefaultRateCNY  float64 `json:"default_rate_cny"`
	SelfHosted      bool    `json:"self_hosted"`
}

const (
	VideoDepthSmallBeefTV          = "video-depth-anything-small-beeftv"
	VideoDepthSmallEndpoint        = "depth-anything/video-depth-anything-small"
	VideoDepthMaxSeconds           = 60.0
	VideoDepthMaxDurationTolerance = 0.1
	VideoDepthSmallDefaultRateCNY  = 0.02
	VideoDepthMinChargeCNY         = 0.01
	VideoDepthMinChargeUSD         = 0.01
)

func VideoDepthModels() []VideoDepthModel {
	return []VideoDepthModel{
		{
			ID:              VideoDepthSmallBeefTV,
			Label:           "Video Depth Anything Small (BeefTV 自部署)",
			Endpoint:        VideoDepthSmallEndpoint,
			ProviderModel:   VideoDepthSmallBeefTV,
			MaxVideoSeconds: VideoDepthMaxSeconds,
			DefaultRateCNY:  VideoDepthSmallDefaultRateCNY,
			SelfHosted:      true,
		},
	}
}

func VideoDepthForModel(id string) (VideoDepthModel, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(id))
	for _, spec := range VideoDepthModels() {
		if spec.ID == trimmed {
			return spec, true
		}
	}
	return VideoDepthModel{}, false
}

func IsSelfHostedVideoDepthModel(id string) bool {
	spec, ok := VideoDepthForModel(id)
	return ok && spec.SelfHosted
}

// IsSelfHostedFalModel reports whether id is a BeefTV self-hosted model served
// over the FAL-compatible gateway protocol.
func IsSelfHostedFalModel(id string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(id))
	if trimmed == "" {
		return false
	}
	if trimmed == FalH3BeefTVModel || IsSelfHostedVideoDepthModel(trimmed) {
		return true
	}
	if spec, ok := FalUpscaleForModel(trimmed); ok && spec.SelfHosted {
		return true
	}
	return false
}

// SelfHostedQwen3TTSModelID identifies BeefTV's self-hosted Qwen3-TTS model
// served on the utility gateway channel (OpenAI protocol, type 1).
const SelfHostedQwen3TTSModelID = "qwen3-tts-beeftv"

// IsSelfHostedBatchToolModel reports whether id is a self-hosted batchable
// utility model (depth capture, video/image upscaling, Qwen3-TTS) that defaults
// to low priority for external API callers so bursts queue in the reservoir.
func IsSelfHostedBatchToolModel(id string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(id))
	if trimmed == "" {
		return false
	}
	if trimmed == SelfHostedQwen3TTSModelID || IsSelfHostedVideoDepthModel(trimmed) {
		return true
	}
	if spec, ok := FalUpscaleForModel(trimmed); ok && spec.SelfHosted {
		return true
	}
	return false
}

// SelfHostedBatchToolModelIDs returns the lowercase model IDs classified as
// self-hosted batchable tools for priority-aware queue slicing.
func SelfHostedBatchToolModelIDs() []string {
	seen := make(map[string]struct{})
	var ids []string
	add := func(raw string) {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, spec := range VideoDepthModels() {
		if spec.SelfHosted {
			add(spec.ID)
		}
	}
	for _, spec := range AllFalUpscaleModels() {
		if spec.SelfHosted {
			add(spec.ID)
		}
	}
	add(SelfHostedQwen3TTSModelID)
	return ids
}

// VideoDepthRateCNY returns the code-owned per-second CNY sell rate for a
// self-hosted video depth model.
func VideoDepthRateCNY(id string) float64 {
	spec, ok := VideoDepthForModel(id)
	if !ok {
		return 0
	}
	return spec.DefaultRateCNY
}

// VideoDepthRateForMarket returns the per-second rate in the requested wallet market
// ("global" reads USD from GlobalUSDPricebook; otherwise CNY code-owned rate).
func VideoDepthRateForMarket(id, market string) (float64, bool) {
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		spec, ok := VideoDepthForModel(id)
		if !ok {
			return 0, false
		}
		if price, exists := GetGlobalUSDModelPrice(spec.ID); exists && price.Mode == GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 && !math.IsNaN(price.PerRequestUSD) && !math.IsInf(price.PerRequestUSD, 0) {
			return price.PerRequestUSD, true
		}
		return 0, false
	}
	r := VideoDepthRateCNY(id)
	return r, r > 0
}

// VideoDepthCostForMarket computes the fixed charge and effective per-second rate
// in the requested wallet market ("global" USD, otherwise CNY).
func VideoDepthCostForMarket(id, market string, durationSeconds float64) (float64, float64, error) {
	spec, ok := VideoDepthForModel(id)
	if !ok || !spec.SelfHosted {
		return 0, 0, fmt.Errorf("unsupported video depth model %q", id)
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds <= 0 {
		return 0, 0, fmt.Errorf("video duration_seconds must be positive")
	}
	if spec.MaxVideoSeconds > 0 && durationSeconds > spec.MaxVideoSeconds+VideoDepthMaxDurationTolerance {
		return 0, 0, fmt.Errorf("video duration_seconds must be at most %d seconds", int(spec.MaxVideoSeconds))
	}
	rate, ok := VideoDepthRateForMarket(spec.ID, market)
	if !ok || math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return 0, 0, fmt.Errorf("video depth rate is unavailable")
	}
	cost := math.Round(durationSeconds*rate*10000) / 10000
	floor := VideoDepthMinChargeCNY
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		floor = VideoDepthMinChargeUSD
	}
	if cost < floor {
		cost = floor
	}
	return cost, rate, nil
}

// VideoDepthCost computes the fixed CNY charge and effective per-second rate
// for a self-hosted video depth capture request.
func VideoDepthCost(id string, durationSeconds float64) (float64, float64, error) {
	return VideoDepthCostForMarket(id, "enterprise", durationSeconds)
}
