package ratio_setting

import (
	"fmt"
	"math"
)

type MPSUpscaleModel struct {
	ID                  string            `json:"id"`
	Label               string            `json:"label"`
	MediaType           string            `json:"media_type"`
	Mode                string            `json:"mode"`
	BillingSummary      string            `json:"billing_summary,omitempty"`
	HiddenFromDiscovery bool              `json:"-"`
	Definitions         map[string]uint64 `json:"definitions"`
}

const (
	// DefaultMPSMarkup sells at 1.0x Tencent Cloud official list price.
	DefaultMPSMarkup             = 1.0
	MPSEnhanceReal               = "tencent-video-enhance-real"
	MPSEnhanceAnime              = "tencent-video-enhance-anime"
	MPSEnhanceSeedance           = "tencent-video-enhance-seedance2"
	MPSVideoRestore              = "tencent-video-restore"
	MPSSubtitleErase             = "video-subtitle-erase"
	MPSSubtitleEraseMega         = "video-subtitle-erase-mega"
	MPSWatermarkErase            = "video-watermark-erase"
	MPSPrivacyProtect            = "video-privacy-protect"
	DefaultMPSWatermarkModel     = "advanced"
	MPSSubtitleErasePresetID     = int64(101)
	MPSWatermarkErasePresetID    = int64(201)
	MPSPrivacyBlurFacePresetID   = int64(301)
	MPSSubtitleEraseMegaPresetID = int64(303)
	MPSOCRExtractRatePerMin      = 0.60
	MPSOCRTranslateRatePerMin    = 0.80
	MPSSubtitleEmbedRatePerMin   = 0.063
	MPSMaxUpscaleDurationSec     = 600.0
	MPSMaxEraseDurationSec       = 600.0
	MPSMaxInputLongEdge          = 4096
	MPSMaxOutputShortEdge        = 2160
	MPSMaxSupportedFrameRate     = 60.0
	mpsStandardFrameRateLimit    = 30.0
)

type MPSSmartErasePricingSpec struct {
	EraseType      string
	SubtitleModel  string
	WatermarkModel string
	OCRExtract     bool
	Translate      bool
	SubtitleEmbed  bool
}

func MPSUpscaleModels() []MPSUpscaleModel {
	return []MPSUpscaleModel{
		{
			ID:             MPSEnhanceReal,
			Label:          "长视频 · 实拍清晰",
			MediaType:      "video",
			Mode:           "precision",
			BillingSummary: "最长 10 分钟 · 真人/实拍画面，保留原声",
			Definitions: map[string]uint64{
				"720p":  327013,
				"1080p": 327014,
				"2k":    327015,
				"4k":    327016,
			},
		},
		{
			ID:                  MPSVideoRestore,
			Label:               "老片画质修复",
			MediaType:           "video",
			Mode:                "precision",
			HiddenFromDiscovery: true,
			Definitions: map[string]uint64{
				"720p":  327021,
				"1080p": 327022,
				"2k":    327023,
				"4k":    327024,
			},
		},
		{
			ID:             MPSEnhanceAnime,
			Label:          "长视频 · 动漫 / AI 清晰",
			MediaType:      "video",
			Mode:           "generative",
			BillingSummary: "最长 10 分钟 · 动漫、漫剧与 AI 生成画面，保留原声",
			Definitions: map[string]uint64{
				"720p":  327002,
				"1080p": 327004,
				"2k":    327006,
				"4k":    327008,
			},
		},
		{
			ID:                  MPSEnhanceSeedance,
			Label:               "AI 生成视频增强",
			MediaType:           "video",
			Mode:                "generative",
			HiddenFromDiscovery: true,
			Definitions: map[string]uint64{
				"720p":  327033,
				"1080p": 327034,
				"2k":    327035,
				"4k":    327036,
			},
		},
	}
}

func MPSUpscaleForModel(id string) (MPSUpscaleModel, bool) {
	for _, spec := range MPSUpscaleModels() {
		if spec.ID == id {
			return spec, true
		}
	}
	return MPSUpscaleModel{}, false
}

// IsMPSRestoreDefinition reports whether def belongs to the legacy video-restore
// preset family (327021-327024), whose Tencent MPS downloader rejects extensionless
// signed HTTPS URLs and therefore requires COS-staged suffixed input.
func IsMPSRestoreDefinition(def uint64) bool {
	if def == 0 {
		return false
	}
	spec, ok := MPSUpscaleForModel(MPSVideoRestore)
	if !ok {
		return false
	}
	for _, candidate := range spec.Definitions {
		if candidate == def {
			return true
		}
	}
	return false
}

func MPSSmartEraseModels() []string {
	return []string{
		MPSSubtitleErase,
		MPSSubtitleEraseMega,
		MPSWatermarkErase,
		MPSPrivacyProtect,
	}
}

func IsMPSSubtitleEraseModel(id string) bool {
	switch id {
	case MPSSubtitleErase, MPSSubtitleEraseMega, MPSWatermarkErase, MPSPrivacyProtect:
		return true
	default:
		return false
	}
}

func DefaultMPSSmartEraseDefaults(modelID string) (eraseType, subtitleModel string) {
	switch modelID {
	case MPSSubtitleEraseMega:
		return "subtitle", "mega"
	case MPSWatermarkErase:
		return "watermark", ""
	case MPSPrivacyProtect:
		return "privacy", ""
	default:
		return "subtitle", "standard"
	}
}

func MPSSupportedTranslateLangs() []string {
	return []string{
		"zh", "en", "ja", "ko", "fr", "es", "it", "de",
		"tr", "ru", "pt", "vi", "id", "ms", "th", "ar", "hi",
	}
}

func IsMPSSupportedTranslateLang(lang string) bool {
	for _, supported := range MPSSupportedTranslateLangs() {
		if supported == lang {
			return true
		}
	}
	return false
}

// MPSOutputTierForFactor maps source dimensions and upscale factor to the
// smallest MPS preset tier whose short-edge cap covers the requested output.
func MPSOutputTierForFactor(width, height int, factor float64) (tier string, outputShortEdge int, err error) {
	if width <= 0 || height <= 0 {
		return "", 0, fmt.Errorf("video dimensions must be positive")
	}
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < 1 || factor > 4 {
		return "", 0, fmt.Errorf("factor must be between 1 and 4")
	}
	shortEdge := width
	longEdge := height
	if height < width {
		shortEdge = height
		longEdge = width
	}
	if longEdge > MPSMaxInputLongEdge {
		return "", 0, fmt.Errorf("source video exceeds maximum supported resolution (%dpx)", MPSMaxInputLongEdge)
	}
	targetShort := int(math.Round(float64(shortEdge) * factor))
	switch {
	case targetShort <= 720:
		return "720p", 720, nil
	case targetShort <= 1080:
		return "1080p", 1080, nil
	case targetShort <= 1440:
		return "2k", 1440, nil
	case targetShort <= MPSMaxOutputShortEdge:
		return "4k", 2160, nil
	default:
		return "4k", 2160, nil
	}
}

// MPSUpscaleDefinition resolves the Tencent MPS TranscodeTask preset Definition.
func MPSUpscaleDefinition(modelID string, width, height int, factor float64) (definition uint64, tier string, outputShortEdge int, err error) {
	spec, ok := MPSUpscaleForModel(modelID)
	if !ok {
		return 0, "", 0, fmt.Errorf("unsupported MPS upscale model %q", modelID)
	}
	tier, outputShortEdge, err = MPSOutputTierForFactor(width, height, factor)
	if err != nil {
		return 0, "", 0, err
	}
	def, ok := spec.Definitions[tier]
	if !ok || def == 0 {
		return 0, "", 0, fmt.Errorf("unsupported MPS upscale tier %q for model %q", tier, modelID)
	}
	return def, tier, outputShortEdge, nil
}

// MPSUpscaleRate returns the Tencent MPS official list price in CNY/minute.
func MPSUpscaleRate(modelID string, outputShortEdge int, frameRate float64) (float64, error) {
	if _, ok := MPSUpscaleForModel(modelID); !ok {
		return 0, fmt.Errorf("unsupported MPS upscale model %q", modelID)
	}
	if outputShortEdge <= 0 || outputShortEdge > MPSMaxOutputShortEdge {
		return 0, fmt.Errorf("unsupported MPS output short edge %d", outputShortEdge)
	}
	if math.IsNaN(frameRate) || math.IsInf(frameRate, 0) || frameRate < 0 || frameRate > MPSMaxSupportedFrameRate+1e-2 {
		return 0, fmt.Errorf("unsupported MPS video frame rate %.2f", frameRate)
	}
	highFPS := frameRate > mpsStandardFrameRateLimit+1e-3
	if modelID == MPSVideoRestore {
		switch {
		case outputShortEdge <= 720:
			if highFPS {
				return 4.999, nil
			}
			return 2.599, nil
		case outputShortEdge <= 1080:
			if highFPS {
				return 11.395, nil
			}
			return 5.795, nil
		case outputShortEdge <= 1440:
			if highFPS {
				return 20.32, nil
			}
			return 10.42, nil
		default:
			if highFPS {
				return 45.64, nil
			}
			return 23.24, nil
		}
	}
	switch {
	case outputShortEdge <= 720:
		if highFPS {
			return 2.599, nil
		}
		return 1.399, nil
	case outputShortEdge <= 1080:
		if highFPS {
			return 5.995, nil
		}
		return 3.095, nil
	case outputShortEdge <= 1440:
		if highFPS {
			return 10.72, nil
		}
		return 5.62, nil
	default:
		if highFPS {
			return 24.04, nil
		}
		return 12.44, nil
	}
}

// MPSSubtitleEraseRate returns the Tencent MPS official list price in CNY/minute
// for SmartErase standard subtitle removal (Definition 101).
func MPSSubtitleEraseRate(width, height int) (ratePerMin float64, tier string, shortEdge int, err error) {
	return MPSSmartEraseRate(width, height, MPSSmartErasePricingSpec{
		EraseType:     "subtitle",
		SubtitleModel: "standard",
	})
}

// MPSSmartEraseRate returns the Tencent MPS official list price in CNY/minute
// across all SmartErase modes (subtitle standard/area/mega, OCR extract/translate/embed,
// watermark basic/advanced, and privacy face/plate protection).
func MPSSmartEraseRate(width, height int, spec MPSSmartErasePricingSpec) (ratePerMin float64, tier string, shortEdge int, err error) {
	if width <= 0 || height <= 0 {
		return 0, "", 0, fmt.Errorf("video dimensions must be positive")
	}
	shortEdge = width
	longEdge := height
	if height < width {
		shortEdge = height
		longEdge = width
	}
	if longEdge > MPSMaxInputLongEdge || shortEdge > MPSMaxOutputShortEdge {
		return 0, "", 0, fmt.Errorf("video exceeds maximum supported resolution (short edge <= %dpx, long edge <= %dpx)", MPSMaxOutputShortEdge, MPSMaxInputLongEdge)
	}
	eraseType := spec.EraseType
	if eraseType == "" {
		eraseType = "subtitle"
	}
	switch eraseType {
	case "subtitle":
		subModel := spec.SubtitleModel
		if subModel == "" {
			subModel = "standard"
		}
		switch subModel {
		case "mega":
			switch {
			case shortEdge <= 720:
				ratePerMin, tier = 30.00, "720p"
			case shortEdge <= 1080:
				ratePerMin, tier = 75.00, "1080p"
			case shortEdge <= 1440:
				ratePerMin, tier = 75.00, "2k"
			default:
				ratePerMin, tier = 75.00, "4k"
			}
		case "standard", "area":
			switch {
			case shortEdge <= 720:
				ratePerMin, tier = 1.50, "720p"
			case shortEdge <= 1080:
				ratePerMin, tier = 3.00, "1080p"
			case shortEdge <= 1440:
				ratePerMin, tier = 6.00, "2k"
			default:
				ratePerMin, tier = 6.00, "4k"
			}
			if spec.OCRExtract {
				if spec.Translate {
					ratePerMin += MPSOCRTranslateRatePerMin
					if spec.SubtitleEmbed {
						ratePerMin += MPSSubtitleEmbedRatePerMin
					}
				} else {
					ratePerMin += MPSOCRExtractRatePerMin
				}
			}
		default:
			return 0, "", 0, fmt.Errorf("unsupported MPS subtitle_model %q", subModel)
		}
	case "watermark":
		wmModel := spec.WatermarkModel
		if wmModel == "" {
			wmModel = DefaultMPSWatermarkModel
		}
		switch wmModel {
		case "basic":
			switch {
			case shortEdge <= 480:
				ratePerMin, tier = 0.13, "480p"
			case shortEdge <= 720:
				ratePerMin, tier = 0.17, "720p"
			case shortEdge <= 1080:
				ratePerMin, tier = 0.34, "1080p"
			case shortEdge <= 1440:
				ratePerMin, tier = 0.67, "2k"
			default:
				ratePerMin, tier = 1.34, "4k"
			}
		case "advanced":
			switch {
			case shortEdge <= 720:
				ratePerMin, tier = 1.50, "720p"
			case shortEdge <= 1080:
				ratePerMin, tier = 3.00, "1080p"
			case shortEdge <= 1440:
				ratePerMin, tier = 6.00, "2k"
			default:
				ratePerMin, tier = 6.00, "4k"
			}
		default:
			return 0, "", 0, fmt.Errorf("unsupported MPS watermark_model %q", wmModel)
		}
	case "privacy":
		switch {
		case shortEdge <= 720:
			ratePerMin, tier = 1.00, "720p"
		case shortEdge <= 1080:
			ratePerMin, tier = 2.00, "1080p"
		case shortEdge <= 1440:
			ratePerMin, tier = 4.00, "2k"
		default:
			ratePerMin, tier = 4.00, "4k"
		}
	default:
		return 0, "", 0, fmt.Errorf("unsupported MPS erase_type %q", eraseType)
	}
	return math.Round(ratePerMin*1e6) / 1e6, tier, shortEdge, nil
}

// MPSGlobalUSDScaleForModel returns the USD-per-CNY multiplier anchored on the
// model's 720p USD/minute price in GlobalUSDPricebook divided by its official
// 720p 30fps CNY/minute base rate.
func MPSGlobalUSDScaleForModel(modelID string) (float64, bool) {
	price, ok := GetGlobalUSDModelPrice(modelID)
	if !ok || price.Mode != GlobalUSDPriceModeRequest || price.PerRequestUSD <= 0 || math.IsNaN(price.PerRequestUSD) || math.IsInf(price.PerRequestUSD, 0) {
		return 0, false
	}
	var baseCNYPerMin float64
	if _, isUpscale := MPSUpscaleForModel(modelID); isUpscale {
		r, err := MPSUpscaleRate(modelID, 720, 30)
		if err != nil || r <= 0 {
			return 0, false
		}
		baseCNYPerMin = r
	} else if IsMPSSubtitleEraseModel(modelID) {
		eraseType, subModel := DefaultMPSSmartEraseDefaults(modelID)
		r, _, _, err := MPSSmartEraseRate(1280, 720, MPSSmartErasePricingSpec{EraseType: eraseType, SubtitleModel: subModel})
		if err != nil || r <= 0 {
			return 0, false
		}
		baseCNYPerMin = r
	} else {
		return 0, false
	}
	scale := price.PerRequestUSD / baseCNYPerMin
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		return 0, false
	}
	return scale, true
}

// MPSVideoSellUSD computes the USD charge for a video duration (seconds) using
// a USD-per-CNY scale factor derived from GlobalUSDPricebook.
func MPSVideoSellUSD(ratePerMinuteCNY, scale, durationSeconds float64) (float64, error) {
	if math.IsNaN(ratePerMinuteCNY) || math.IsInf(ratePerMinuteCNY, 0) || ratePerMinuteCNY <= 0 {
		return 0, fmt.Errorf("invalid MPS rate per minute")
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 || scale > 10.0 {
		return 0, fmt.Errorf("MPS USD scale must be between 0 and 10.0")
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds <= 0 {
		return 0, fmt.Errorf("video duration must be positive")
	}
	billableSeconds := math.Max(1.0, durationSeconds)
	usd := (billableSeconds / 60.0) * ratePerMinuteCNY * scale
	return math.Round(usd*1e6) / 1e6, nil
}

// MPSVideoSellCNY computes the CNY charge for a video duration (seconds) at
// ratePerMinute * markup, enforcing a minimum billable duration of 1 second.
func MPSVideoSellCNY(ratePerMinute, markup, durationSeconds float64) (float64, error) {
	if math.IsNaN(ratePerMinute) || math.IsInf(ratePerMinute, 0) || ratePerMinute <= 0 {
		return 0, fmt.Errorf("invalid MPS rate per minute")
	}
	if math.IsNaN(markup) || math.IsInf(markup, 0) || markup < 1.0 || markup > 10.0 {
		return 0, fmt.Errorf("MPS markup must be between 1.0 and 10.0")
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds <= 0 {
		return 0, fmt.Errorf("video duration must be positive")
	}
	billableSeconds := math.Max(1.0, durationSeconds)
	cny := (billableSeconds / 60.0) * ratePerMinute * markup
	return math.Round(cny*1e6) / 1e6, nil
}
