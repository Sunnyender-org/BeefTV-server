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

// VideoDepthRateCNY returns the code-owned per-second CNY sell rate for a
// self-hosted video depth model.
func VideoDepthRateCNY(id string) float64 {
	spec, ok := VideoDepthForModel(id)
	if !ok {
		return 0
	}
	return spec.DefaultRateCNY
}

// VideoDepthCost computes the fixed CNY charge and effective per-second rate
// for a self-hosted video depth capture request.
func VideoDepthCost(id string, durationSeconds float64) (float64, float64, error) {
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
	rate := VideoDepthRateCNY(spec.ID)
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return 0, 0, fmt.Errorf("video depth rate is unavailable")
	}
	cost := math.Round(durationSeconds*rate*10000) / 10000
	if cost < VideoDepthMinChargeCNY {
		cost = VideoDepthMinChargeCNY
	}
	return cost, rate, nil
}
