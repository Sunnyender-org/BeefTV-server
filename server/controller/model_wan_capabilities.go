package controller

import (
	"fmt"
	"math"
	"strings"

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

func enterpriseAliOmniVideoRates(modelName string, fixedCNY float64) (map[string]ratio_setting.VideoRate, bool) {
	if fixedCNY <= 0 {
		return nil, false
	}
	shape, ok := ratio_setting.ResolveVideoUSDShape(modelName)
	if !ok || len(shape.ResolutionMultipliers) == 0 {
		return nil, false
	}
	inputRatio := ratio_setting.AliOmniInputVideoRatio(modelName)
	rates := make(map[string]ratio_setting.VideoRate, len(shape.ResolutionMultipliers))
	for res, mul := range shape.ResolutionMultipliers {
		outRate := fixedCNY * mul
		hdrRate := 0.0
		if hdrMul, hasHDR := shape.HDRMultipliers[res]; hasHDR && hdrMul > 0 {
			hdrRate = fixedCNY * hdrMul
		}
		rates[res] = ratio_setting.VideoRate{
			Output: outRate,
			Input:  outRate * inputRatio,
			HDR:    hdrRate,
		}
	}
	return rates, true
}

func formatAliOmniPricingDisplayLines(modelID string, rates map[string]ratio_setting.VideoRate) []string {
	return formatAliOmniPricingDisplayLinesForCurrency(modelID, rates, "CNY")
}

func formatAliOmniPricingDisplayLinesForCurrency(modelID string, rates map[string]ratio_setting.VideoRate, currency string) []string {
	isUSD := strings.EqualFold(strings.TrimSpace(currency), "USD")
	sym := currencySymbol(currency)
	resolutions := sortedVideoPricingResolutions(rates)
	lines := make([]string, 0, len(resolutions)+1)
	splitInput := ratio_setting.AliOmniInputVideoRatio(modelID) != 1.0
	for _, res := range resolutions {
		rate := rates[res]
		if splitInput {
			if rate.HDR > 0 {
				if isUSD {
					lines = append(lines, fmt.Sprintf("%s: SDR output %s%s/s, HDR output %s%s/s (HDR +%s%s/s), reference video input %s%s/s", res, sym, trimFloat4(rate.Output), sym, trimFloat4(rate.Output+rate.HDR), sym, trimFloat4(rate.HDR), sym, trimFloat4(rate.Input)))
				} else {
					lines = append(lines, fmt.Sprintf("%s：SDR 输出 %s%s / 秒，HDR 输出 %s%s / 秒（HDR +%s%s / 秒），参考视频输入 %s%s / 秒", res, sym, trimFloat4(rate.Output), sym, trimFloat4(rate.Output+rate.HDR), sym, trimFloat4(rate.HDR), sym, trimFloat4(rate.Input)))
				}
			} else {
				if isUSD {
					lines = append(lines, fmt.Sprintf("%s: output %s%s/s, reference video input %s%s/s", res, sym, trimFloat4(rate.Output), sym, trimFloat4(rate.Input)))
				} else {
					lines = append(lines, fmt.Sprintf("%s：输出 %s%s / 秒，参考视频输入 %s%s / 秒", res, sym, trimFloat4(rate.Output), sym, trimFloat4(rate.Input)))
				}
			}
		} else {
			if isUSD {
				lines = append(lines, fmt.Sprintf("%s: %s%s/s", res, sym, trimFloat4(rate.Output)))
			} else {
				lines = append(lines, fmt.Sprintf("%s：%s%s / 秒", res, sym, trimFloat4(rate.Output)))
			}
		}
	}
	if !splitInput {
		if isUSD {
			lines = append(lines, "Reference video input is billed at the output rate (combined seconds)")
		} else {
			lines = append(lines, "参考视频输入与输出同价，按合计秒数结算")
		}
	}
	return lines
}

// Wan 3.0 and HappyWan use the per-request pricebook (480p base CNY/s), not
// the legacy CNY video catalog. Only project models already admitted by the
// caller's model/market filter.
func projectWanVideoCapabilities(entry *dto.OpenAIModels, group string) bool {
	if !ratio_setting.IsAliOmniVideoModel(entry.Id) {
		return false
	}
	if ratio_setting.IsHappyWanVideoModel(entry.Id) {
		return projectHappyWanVideoCapabilities(entry, group)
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
			if rates, hasRates := enterpriseAliOmniVideoRates(entry.Id, *price.FixedCNY); hasRates {
				entry.VideoPricing = map[string]any{"currency": "CNY", "mode": "combined_seconds", "rates": rates}
			}
		}
	} else if group == ratio_setting.GlobalUSDPricebookGroup {
		if price, ok := ratio_setting.GetGlobalUSDModelPrice(entry.Id); ok && price.Mode == ratio_setting.GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 {
			if rates, hasRates := enterpriseAliOmniVideoRates(entry.Id, price.PerRequestUSD); hasRates {
				entry.VideoPricing = map[string]any{"currency": "USD", "mode": "combined_seconds", "rates": rates}
			}
		}
	}
	limits := ratio_setting.Wan3MediaLimits()
	resolutions := []string{}
	for _, resolution := range ratio_setting.AliOmniSupportedResolutions(entry.Id) {
		if _, priced := ratio_setting.AliOmniResolutionRatio(entry.Id, resolution); priced {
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
		"frameRatioAdaptive":  false,
	})
	return true
}

func projectHappyWanVideoCapabilities(entry *dto.OpenAIModels, group string) bool {
	if entry.DisplayName == "" {
		if entry.Id == ratio_setting.HappyWanVideoPrimeModel {
			entry.DisplayName = "HappyWan Prime"
		} else {
			entry.DisplayName = "HappyWan"
		}
	}
	if group == ratio_setting.EnterpriseBillingGroup {
		if price, ok := ratio_setting.EnterpriseCNYModelPriceFor(entry.Id); ok && price.FixedCNY != nil && *price.FixedCNY > 0 {
			if rates, hasRates := enterpriseAliOmniVideoRates(entry.Id, *price.FixedCNY); hasRates {
				inputRatio := ratio_setting.AliOmniInputVideoRatio(entry.Id)
				pricingMode := "combined_seconds"
				if math.Abs(inputRatio-1.0) > 1e-9 {
					pricingMode = "seconds"
				}
				entry.VideoPricing = map[string]any{
					"currency":      "CNY",
					"mode":          pricingMode,
					"rates":         rates,
					"display_lines": formatAliOmniPricingDisplayLines(entry.Id, rates),
				}
			}
		}
	} else if group == ratio_setting.GlobalUSDPricebookGroup {
		if price, ok := ratio_setting.GetGlobalUSDModelPrice(entry.Id); ok && price.Mode == ratio_setting.GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 {
			if rates, hasRates := enterpriseAliOmniVideoRates(entry.Id, price.PerRequestUSD); hasRates {
				inputRatio := ratio_setting.AliOmniInputVideoRatio(entry.Id)
				pricingMode := "combined_seconds"
				if math.Abs(inputRatio-1.0) > 1e-9 {
					pricingMode = "seconds"
				}
				entry.VideoPricing = map[string]any{
					"currency":      "USD",
					"mode":          pricingMode,
					"rates":         rates,
					"display_lines": formatAliOmniPricingDisplayLinesForCurrency(entry.Id, rates, "USD"),
				}
			}
		}
	}
	limits := ratio_setting.HappyWanMediaLimits()
	resolutions := []string{}
	for _, resolution := range ratio_setting.AliOmniSupportedResolutions(entry.Id) {
		if _, priced := ratio_setting.AliOmniResolutionRatio(entry.Id, resolution); priced {
			resolutions = append(resolutions, resolution)
		}
	}
	durationValues := make([]int, 0, ratio_setting.HappyWanMaxDuration-ratio_setting.HappyWanMinDuration+2)
	durationValues = append(durationValues, -1)
	for sec := ratio_setting.HappyWanMinDuration; sec <= ratio_setting.HappyWanMaxDuration; sec++ {
		durationValues = append(durationValues, sec)
	}
	capability := map[string]any{
		"references": map[string]any{
			"promptMaxChars":               ratio_setting.HappyWanPromptMaxChars,
			"promptMaxUtf16Units":          0,
			"minImages":                    0,
			"maxImages":                    limits["reference_image"],
			"maxImageBytes":                ratio_setting.HappyWanMaxImageBytes,
			"maxVideos":                    limits["reference_video"],
			"maxVideoBytes":                ratio_setting.HappyWanMaxVideoBytes,
			"minVideoDurationSeconds":      ratio_setting.HappyWanMinMediaDurationSeconds,
			"maxVideoDurationSeconds":      ratio_setting.HappyWanMaxReferenceVideoDuration,
			"maxVideoTotalDurationSeconds": ratio_setting.HappyWanMaxReferenceVideoDuration,
			"maxAudios":                    limits["reference_audio"],
			"maxAudioBytes":                ratio_setting.HappyWanMaxAudioBytes,
			"minAudioDurationSeconds":      ratio_setting.HappyWanMinMediaDurationSeconds,
			"maxAudioDurationSeconds":      ratio_setting.HappyWanMaxReferenceVideoDuration,
			"maxAudioTotalDurationSeconds": ratio_setting.HappyWanMaxReferenceVideoDuration,
		},
		"duration":          map[string]any{"selection": "enum", "values": durationValues, "default": ratio_setting.HappyWanDefaultDuration},
		"ratios":            ratio_setting.HappyWanRatios(),
		"defaultRatio":      ratio_setting.HappyWanDefaultRatio,
		"resolutions":       resolutions,
		"defaultResolution": ratio_setting.HappyWanDefaultResolution,
		"generateAudio":     map[string]any{"supported": true, "default": ratio_setting.HappyWanDefaultAudio},
		"returnLastFrame":   map[string]any{"supported": true, "default": false},
		"watermark":         map[string]any{"supported": true, "default": false},
		"operations":        []string{"text_to_video", "image_to_video", "reference_to_video", "extend", "inpaint", "replace_element", "style_transfer"},
		"defaultOperation":  "text_to_video",
		"operationReferences": map[string]any{
			"text_to_video":      map[string]any{"maxImages": 0, "maxVideos": 0, "maxAudios": 0},
			"image_to_video":     map[string]any{"maxImages": limits["first_frame"] + limits["last_frame"], "maxVideos": 0, "maxAudios": 0},
			"reference_to_video": map[string]any{"maxImages": limits["reference_image"], "maxVideos": limits["reference_video"], "maxAudios": limits["reference_audio"]},
			"extend":             map[string]any{"maxImages": 0, "maxVideos": limits["reference_video"], "maxAudios": 0},
			"inpaint":            map[string]any{"maxImages": limits["reference_image"], "maxVideos": limits["reference_video"], "maxAudios": limits["reference_audio"]},
			"replace_element":    map[string]any{"maxImages": limits["reference_image"], "maxVideos": limits["reference_video"], "maxAudios": limits["reference_audio"]},
			"style_transfer":     map[string]any{"maxImages": limits["reference_image"], "maxVideos": limits["reference_video"], "maxAudios": limits["reference_audio"]},
		},
		"taskTypeConstraints": true,
		"frameRatioAdaptive":  false,
		"lastFrameOnly":       true,
	}
	if ratio_setting.AliOmniSupports4K(entry.Id) {
		capability["controls"] = map[string]any{
			"dynamicRange":            []string{"sdr", "hdr"},
			"dynamicRangeResolutions": []string{"4k"},
			"fourKRatios":             ratio_setting.HappyWan4KOnlyRatios(),
		}
	}
	setVideoModelCapabilities(entry, capability)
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
