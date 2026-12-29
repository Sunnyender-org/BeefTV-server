package ratio_setting

import (
	"fmt"
	"math"
	"strings"
)

const (
	ArkSeedAudioBillingMode = "ark_audio_seconds"

	SeedAudio15                 = "seed-audio-1.5"
	SeedAudio15StemSeparation   = "seed-audio-1.5-stem-separation"
	SeedAudio15VideoDubbing     = "seed-audio-1.5-video-dubbing"
	SeedAudio15VideoTranslation = "seed-audio-1.5-video-translation"

	BytePlusSeedAudio15ModelID   = "dola-seed-audio-1-5-261128"
	VolcengineSeedAudio15ModelID = "doubao-seed-audio-1-5-261128"

	SeedAudioMaxPromptChars       = 10000
	SeedAudioMaxRefAudios         = 6
	SeedAudioMaxStemOutputs       = 6
	SeedAudioMaxStemAudioBytes    = 90 << 20  // 90 MiB for audio track separation
	SeedAudioMaxVideoBytes        = 200 << 20 // 200 MiB for HTTP(S) video input
	SeedAudioMinStemAudioSeconds  = 2.0
	SeedAudioMaxStemAudioSeconds  = 360.0
	SeedAudioMinVideoSeconds      = 4.0
	SeedAudioMaxVideoSeconds      = 360.0
	SeedAudioMaxOutputSeconds     = 360.0
	SeedAudioMaxStemTotalSeconds  = 2160.0 // 6 tracks * 360s
	SeedAudioMinVideoFPS          = 12.0
	SeedAudioMaxVideoFPS          = 60.0
	SeedAudioMaxGlossaryEntries   = 20
	SeedAudioMaxGlossaryTermChars = 50
	SeedAudioDefaultStemPromptZH  = "请将音频拆分为人声、背景音乐和音效音轨。"
)

type SeedAudioModel struct {
	ID                string  `json:"id"`
	Label             string  `json:"label"`
	MediaType         string  `json:"media_type"` // "audio" or "video"
	Operation         string  `json:"operation"`  // "synthesize", "stem_separation", "video_dubbing", "video_translation"
	BytePlusUSDPerMin float64 `json:"byteplus_usd_per_min"`
	VolcCNYPerMin     float64 `json:"volc_cny_per_min"`
	MaxOutputs        int     `json:"max_outputs"`
}

var SeedAudioOutputFormats = []string{"mp3", "wav", "ogg_opus"}

var SeedAudioSampleRates = []int{8000, 16000, 24000, 32000, 44100, 48000}

var SeedAudioDialogueEnhancements = []string{"off", "low", "medium", "high"}

// Exact 30 target languages from BytePlus ModelArk / Volcengine Ark Seed Audio 1.5 API reference.
var SeedAudioTranslationLanguages = []string{
	"zh", "en", "ja", "ko", "de", "fr", "pt-BR", "th", "id", "vi",
	"ms", "fil", "it", "ru", "nl", "pl", "tr", "sv", "es-ES", "es-MX",
	"ar", "pt-PT", "fi", "da", "no", "cs", "hu", "el", "ro", "hi",
}

func SeedAudioModels() []SeedAudioModel {
	return []SeedAudioModel{
		{
			ID:                SeedAudio15,
			Label:             "Seed Audio 1.5",
			MediaType:         "audio",
			Operation:         "synthesize",
			BytePlusUSDPerMin: 0.15,
			VolcCNYPerMin:     1.00,
			MaxOutputs:        1,
		},
		{
			ID:                SeedAudio15StemSeparation,
			Label:             "Seed Audio 1.5 音频分轨",
			MediaType:         "audio",
			Operation:         "stem_separation",
			BytePlusUSDPerMin: 0.05,
			VolcCNYPerMin:     0.35,
			MaxOutputs:        SeedAudioMaxStemOutputs,
		},
		{
			ID:                SeedAudio15VideoDubbing,
			Label:             "Seed Audio 1.5 视频配音",
			MediaType:         "audio",
			Operation:         "video_dubbing",
			BytePlusUSDPerMin: 0.90,
			VolcCNYPerMin:     6.00,
			MaxOutputs:        1,
		},
		{
			ID:                SeedAudio15VideoTranslation,
			Label:             "Seed Audio 1.5 视频翻译配音",
			MediaType:         "video",
			Operation:         "video_translation",
			BytePlusUSDPerMin: 0.60,
			VolcCNYPerMin:     4.00,
			MaxOutputs:        2,
		},
	}
}

func SeedAudioForModel(id string) (SeedAudioModel, bool) {
	trimmed := strings.TrimSpace(id)
	for _, spec := range SeedAudioModels() {
		if spec.ID == trimmed {
			return spec, true
		}
	}
	return SeedAudioModel{}, false
}

func IsSeedAudioUpstreamModel(upstream string) bool {
	trimmed := strings.TrimSpace(upstream)
	if _, ok := SeedAudioForModel(trimmed); ok {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "dola-seed-audio-1-5") || strings.HasPrefix(lower, "doubao-seed-audio-1-5") || strings.HasPrefix(lower, "ep-")
}

func ValidSeedAudioOutputFormat(format string) bool {
	for _, allowed := range SeedAudioOutputFormats {
		if format == allowed {
			return true
		}
	}
	return false
}

func ValidSeedAudioSampleRate(rate int) bool {
	for _, allowed := range SeedAudioSampleRates {
		if rate == allowed {
			return true
		}
	}
	return false
}

func ValidSeedAudioTranslationLanguage(lang string) bool {
	for _, allowed := range SeedAudioTranslationLanguages {
		if lang == allowed {
			return true
		}
	}
	return false
}

func ValidSeedAudioDialogueEnhancement(level string) bool {
	for _, allowed := range SeedAudioDialogueEnhancements {
		if level == allowed {
			return true
		}
	}
	return false
}

// ResolveSeedAudioRateForMarket returns the authoritative per-minute sell rate
// for a Seed Audio 1.5 capability in the requested wallet market ("global" reads
// USD from GlobalUSDPricebook; all other markets resolve CNY).
func ResolveSeedAudioRateForMarket(modelID, market string, isBytePlus bool, fx float64) (float64, error) {
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		spec, ok := SeedAudioForModel(modelID)
		if !ok {
			return 0, fmt.Errorf("unsupported Seed Audio 1.5 model")
		}
		if price, exists := GetGlobalUSDModelPrice(spec.ID); exists && price.Mode == GlobalUSDPriceModeRequest && price.PerRequestUSD > 0 && !math.IsNaN(price.PerRequestUSD) && !math.IsInf(price.PerRequestUSD, 0) {
			return price.PerRequestUSD, nil
		}
		return 0, fmt.Errorf("Seed Audio 1.5 USD price is not configured for %s", spec.ID)
	}
	return ResolveSeedAudioRateCNYPerMin(modelID, isBytePlus, fx)
}

// ResolveSeedAudioRateCNYPerMin returns the authoritative CNY/minute sell rate
// for a Seed Audio 1.5 capability. EnterpriseCNYPricebook FixedCNY (when set)
// takes precedence so price/discount updates require zero code changes;
// otherwise it falls back to 1.0x official BytePlus USD * fx (or Volcengine CNY).
func ResolveSeedAudioRateCNYPerMin(modelID string, isBytePlus bool, fx float64) (float64, error) {
	spec, ok := SeedAudioForModel(modelID)
	if !ok {
		return 0, fmt.Errorf("unsupported Seed Audio 1.5 model")
	}
	if price, exists := EnterpriseCNYModelPriceFor(spec.ID); exists && price.FixedCNY != nil && *price.FixedCNY > 0 && !math.IsNaN(*price.FixedCNY) && !math.IsInf(*price.FixedCNY, 0) {
		return *price.FixedCNY, nil
	}
	if isBytePlus {
		if math.IsNaN(fx) || math.IsInf(fx, 0) || fx < 5 || fx > 10 {
			return 0, fmt.Errorf("Seed Audio 1.5 requires a valid USD/CNY exchange rate")
		}
		return spec.BytePlusUSDPerMin * fx, nil
	}
	return spec.VolcCNYPerMin, nil
}

// SeedAudioReserveInput carries request facts used to tighten pre-consume
// reservations for Seed Audio 1.5 without affecting final duration-based settlement.
type SeedAudioReserveInput struct {
	MediaDurationSeconds float64
	Prompt               string
}

const (
	seedAudioStemDurationMargin = 1.05
	seedAudioDefaultStemCount   = 3
)

// EstimateSeedAudioReserveCNY computes a pre-consume CNY reservation before
// BytePlus/Ark returns exact usage.duration_ms on completion.
func EstimateSeedAudioReserveCNY(modelID string, rateCNYPerMin, mediaDurationSeconds float64) (float64, error) {
	return EstimateSeedAudioReserveCNYForInput(modelID, rateCNYPerMin, SeedAudioReserveInput{
		MediaDurationSeconds: mediaDurationSeconds,
	})
}

// EstimateSeedAudioReserveCNYForInput computes a pre-consume CNY reservation
// for Seed Audio 1.5 models using server-measured input durations where available
// and conservative worst-case ceilings for unparameterized generative output.
func EstimateSeedAudioReserveCNYForInput(modelID string, rateCNYPerMin float64, in SeedAudioReserveInput) (float64, error) {
	return EstimateSeedAudioReserveForMarket(modelID, "enterprise", rateCNYPerMin, in)
}

// EstimateSeedAudioReserveForMarket computes a pre-consume reservation for
// Seed Audio 1.5 models using market-appropriate minimum floors (0.0001 USD for
// global, 0.01 CNY otherwise).
func EstimateSeedAudioReserveForMarket(modelID, market string, ratePerMin float64, in SeedAudioReserveInput) (float64, error) {
	rateCNYPerMin := ratePerMin
	spec, ok := SeedAudioForModel(modelID)
	if !ok || math.IsNaN(rateCNYPerMin) || math.IsInf(rateCNYPerMin, 0) || rateCNYPerMin <= 0 {
		return 0, fmt.Errorf("Seed Audio 1.5 pricing is unavailable")
	}
	var maxMinutes float64
	switch spec.ID {
	case SeedAudio15:
		// General text-to-audio (speech/SFX/music) has no output duration parameter
		// and can generate up to 6 minutes regardless of prompt length.
		maxMinutes = SeedAudioMaxOutputSeconds / 60.0
	case SeedAudio15StemSeparation:
		seconds := 60.0
		if in.MediaDurationSeconds > 0 && !math.IsNaN(in.MediaDurationSeconds) && !math.IsInf(in.MediaDurationSeconds, 0) {
			seconds = in.MediaDurationSeconds
		}
		if seconds < SeedAudioMinStemAudioSeconds {
			seconds = SeedAudioMinStemAudioSeconds
		}
		stems := SeedAudioMaxStemOutputs
		trimmedPrompt := strings.TrimSpace(in.Prompt)
		if trimmedPrompt == "" || trimmedPrompt == SeedAudioDefaultStemPromptZH {
			stems = seedAudioDefaultStemCount
		}
		totalSeconds := seconds * float64(stems) * seedAudioStemDurationMargin
		if totalSeconds > SeedAudioMaxStemTotalSeconds {
			totalSeconds = SeedAudioMaxStemTotalSeconds
		}
		maxMinutes = totalSeconds / 60.0
	case SeedAudio15VideoDubbing:
		seconds := 60.0
		if in.MediaDurationSeconds > 0 && !math.IsNaN(in.MediaDurationSeconds) && !math.IsInf(in.MediaDurationSeconds, 0) {
			seconds = in.MediaDurationSeconds * 1.25
		}
		if seconds < SeedAudioMinVideoSeconds {
			seconds = SeedAudioMinVideoSeconds
		}
		if seconds > SeedAudioMaxOutputSeconds {
			seconds = SeedAudioMaxOutputSeconds
		}
		maxMinutes = seconds / 60.0
	case SeedAudio15VideoTranslation:
		seconds := 60.0
		if in.MediaDurationSeconds > 0 && !math.IsNaN(in.MediaDurationSeconds) && !math.IsInf(in.MediaDurationSeconds, 0) {
			seconds = in.MediaDurationSeconds * 1.15
		}
		if seconds < SeedAudioMinVideoSeconds {
			seconds = SeedAudioMinVideoSeconds
		}
		if seconds > SeedAudioMaxOutputSeconds {
			seconds = SeedAudioMaxOutputSeconds
		}
		maxMinutes = seconds / 60.0
	default:
		maxMinutes = 1.0
	}
	reserve := maxMinutes * rateCNYPerMin
	floor := 0.01
	if strings.EqualFold(strings.TrimSpace(market), "global") {
		floor = 0.0001
	}
	if reserve < floor {
		reserve = floor
	}
	return reserve, nil
}

// SeedAudioSellCNY computes exact CNY settlement from authoritative usage.duration_ms.
func SeedAudioSellCNY(rateCNYPerMin, durationSeconds float64) (float64, error) {
	if math.IsNaN(rateCNYPerMin) || math.IsInf(rateCNYPerMin, 0) || rateCNYPerMin <= 0 {
		return 0, fmt.Errorf("Seed Audio 1.5 rate is invalid")
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds <= 0 {
		return 0, fmt.Errorf("Seed Audio 1.5 billable duration is invalid")
	}
	cny := (durationSeconds / 60.0) * rateCNYPerMin
	if math.IsNaN(cny) || math.IsInf(cny, 0) || cny <= 0 {
		return 0, fmt.Errorf("Seed Audio 1.5 settlement amount is invalid")
	}
	return cny, nil
}
