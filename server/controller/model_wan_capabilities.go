package controller

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	wan3PromptMaxChars          = 20000
	wan3MaxImageBytes           = 20 * 1024 * 1024
	wan3MaxVideoBytes           = ratio_setting.Wan3MaxVideoBytes
	wan3MaxAudioBytes           = 15 * 1024 * 1024
	wan3MinMediaDurationSeconds = 1
	wan3MaxMediaDurationSeconds = ratio_setting.Wan3MaxReferenceVideoDuration
)

func enterpriseWanPerSecondRates(fixedCNY float64) (map[string]float64, bool) {
	if fixedCNY <= 0 {
		return nil, false
	}
	shape, ok := ratio_setting.ResolveVideoUSDShape(ratio_setting.Wan3VideoModel)
	if !ok || len(shape.ResolutionMultipliers) == 0 {
		return nil, false
	}
	perSecond := make(map[string]float64, len(shape.ResolutionMultipliers))
	for res, mul := range shape.ResolutionMultipliers {
		perSecond[res] = fixedCNY * mul
	}
	return perSecond, true
}

// Wan uses its existing per-request pricebook, not the CNY video catalog.
// Only project models already admitted by the caller's model/market filter.
func projectWanVideoCapabilities(entry *dto.OpenAIModels, group string) bool {
	if !ratio_setting.IsWan3VideoModel(entry.Id) {
		return false
	}
	if entry.DisplayName == "" {
		if entry.Id == ratio_setting.Wan3VideoPrimeModel {
			entry.DisplayName = "Wan 3.0 Prime"
		} else {
			entry.DisplayName = "Wan 3.0"
		}
	}
	if group == ratio_setting.EnterpriseBillingGroup {
		if price, ok := ratio_setting.EnterpriseCNYModelPriceFor(entry.Id); ok && price.FixedCNY != nil && *price.FixedCNY > 0 {
			if perSecond, hasRates := enterpriseWanPerSecondRates(*price.FixedCNY); hasRates {
				rates := make(map[string]ratio_setting.VideoRate, len(perSecond))
				for res, perSec := range perSecond {
					rates[res] = ratio_setting.VideoRate{Output: perSec, Input: perSec}
				}
				entry.VideoPricing = map[string]any{"currency": "CNY", "mode": "combined_seconds", "rates": rates}
			}
		}
	}
	limits := ratio_setting.Wan3MediaLimits()
	resolutions := []string{}
	for _, resolution := range []string{"480p", "720p", "1080p"} {
		if _, priced := ratio_setting.Wan3ResolutionRatio(resolution); priced {
			resolutions = append(resolutions, resolution)
		}
	}
	setVideoModelCapabilities(entry, map[string]any{
		"references": map[string]any{"promptMaxChars": wan3PromptMaxChars, "promptMaxUtf16Units": 0,
			"minImages": 0, "maxImages": limits["reference_image"], "maxImageBytes": wan3MaxImageBytes,
			"maxVideos": limits["reference_video"], "maxVideoBytes": wan3MaxVideoBytes, "minVideoDurationSeconds": wan3MinMediaDurationSeconds, "maxVideoDurationSeconds": wan3MaxMediaDurationSeconds, "maxVideoTotalDurationSeconds": wan3MaxMediaDurationSeconds,
			"maxAudios": limits["reference_audio"], "maxAudioBytes": wan3MaxAudioBytes, "minAudioDurationSeconds": wan3MinMediaDurationSeconds, "maxAudioDurationSeconds": wan3MaxMediaDurationSeconds, "maxAudioTotalDurationSeconds": wan3MaxMediaDurationSeconds},
		"duration": map[string]any{"selection": "range", "min": ratio_setting.Wan3MinDuration, "max": ratio_setting.Wan3MaxDuration, "step": 1, "default": ratio_setting.Wan3DefaultDuration},
		"ratios":   wanRatiosForGroup(group, entry.Id), "defaultRatio": ratio_setting.Wan3DefaultRatio,
		"resolutions": resolutions, "defaultResolution": ratio_setting.Wan3DefaultResolution,
		"generateAudio": map[string]any{"supported": true, "default": ratio_setting.Wan3DefaultAudio},
		"watermark":     map[string]any{"supported": true, "default": false},
		"operations":    []string{"text_to_video", "image_to_video", "reference_to_video"}, "defaultOperation": "text_to_video",
		"operationReferences": map[string]any{
			"text_to_video":      map[string]any{"maxImages": 0, "maxVideos": 0, "maxAudios": 0},
			"image_to_video":     map[string]any{"maxImages": limits["first_frame"] + limits["last_frame"], "maxVideos": 0, "maxAudios": 0},
			"reference_to_video": map[string]any{"maxImages": limits["reference_image"], "maxVideos": limits["reference_video"], "maxAudios": limits["reference_audio"]},
		},
		"taskTypeConstraints": false,
	})
	return true
}

// Ali Wan accepts 21:9, while Tencent VOD Wan rejects 21:9 at submit time.
// Follow the group's active route and stay conservative on virtual, unreadable,
// or mixed pools; standalone callers without a DB or Wan ability rows keep the
// full static spec.
func wanRatiosForGroup(group, modelName string) []string {
	if model.DB == nil {
		return ratio_setting.Wan3Ratios()
	}
	if group == "" || group == "auto" {
		if modelName == ratio_setting.Wan3VideoPrimeModel {
			return ratio_setting.Wan3Ratios()
		}
		return ratio_setting.Wan3VODRatios()
	}
	abilities, err := model.GetEnabledAbilitiesWithChannels(group, modelName)
	if err != nil {
		if modelName == ratio_setting.Wan3VideoPrimeModel {
			return ratio_setting.Wan3Ratios()
		}
		return ratio_setting.Wan3VODRatios()
	}
	if len(abilities) == 0 {
		return ratio_setting.Wan3Ratios()
	}
	var top int64
	for i, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	aliCount := 0
	for _, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		if ability.ChannelType != constant.ChannelTypeAli {
			return ratio_setting.Wan3VODRatios()
		}
		aliCount++
	}
	if aliCount > 0 {
		return ratio_setting.Wan3Ratios()
	}
	return ratio_setting.Wan3VODRatios()
}
