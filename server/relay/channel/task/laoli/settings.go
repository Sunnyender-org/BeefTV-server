package laoli

import (
	"fmt"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"math"
)

// Spec overlays only this provider's request and price contract. The public
// catalog remains the union of capabilities, with Ark's actual-token pricing.
func Spec(base ratio_setting.VideoModelSpec, settings *dto.LaoliVideoSettings, enterprise bool) (ratio_setting.VideoModelSpec, error) {
	if settings == nil {
		return base, fmt.Errorf("Laoli pricing is not configured")
	}
	prices := settings.Prices
	if enterprise {
		prices = settings.EnterprisePrices
	}
	rates := prices[base.ID]
	maxSeconds, maxImages, maxVideo, maxAudio := 15, 9, 3, 3
	var resolutions []string
	switch base.ID {
	case "seedance-2.0":
		resolutions = []string{"720p", "1080p"}
	case "seedance-2.5":
		resolutions = []string{"720p", "480p"}
		maxSeconds, maxImages, maxVideo, maxAudio = 30, 30, 10, 10
	default:
		return base, fmt.Errorf("unsupported Laoli public model")
	}
	base.Payload = "laoli"
	base.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{}}
	base.Resolutions = nil
	for _, r := range resolutions {
		v := rates[r]
		if v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
			base.Resolutions = append(base.Resolutions, r)
			base.Pricing.Rates[r] = ratio_setting.VideoRate{Output: v}
		}
	}
	if len(base.Resolutions) == 0 {
		return base, fmt.Errorf("Laoli price is not configured for this market")
	}
	fallback := 4
	if base.Seconds != nil && base.Seconds.Default >= 4 {
		fallback = base.Seconds.Default
	}
	base.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: maxSeconds, Default: fallback}
	base.Images = ratio_setting.VideoReferenceLimits{Max: maxImages, MaxBytes: 30 << 20}
	base.Videos = ratio_setting.VideoReferenceLimits{Max: maxVideo, MaxBytes: 100 << 20}
	base.Audios = ratio_setting.VideoReferenceLimits{Max: maxAudio, MaxBytes: 15 << 20}
	base.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}
	return base, nil
}

func IsPublicModel(name string) bool { return name == "seedance-2.0" || name == "seedance-2.5" }
