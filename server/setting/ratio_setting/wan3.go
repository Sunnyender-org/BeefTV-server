package ratio_setting

import (
	"math"
	"strconv"
	"strings"
)

const (
	Wan3VideoModel          = "wan3.0-video"
	Wan3VideoPrimeModel     = "wan3.0-video-prime"
	HappyWanVideoModel      = "happywan"
	HappyWanVideoPrimeModel = "happywan-prime"
)

func IsWan3VideoModel(modelName string) bool {
	return modelName == Wan3VideoModel || modelName == Wan3VideoPrimeModel
}

func IsHappyWanVideoModel(modelName string) bool {
	return modelName == HappyWanVideoModel || modelName == HappyWanVideoPrimeModel
}

// IsAliOmniVideoModel covers Alibaba Cloud Model Studio all-in-one video models
// sharing the DashScope video-synthesis media-array contract and 1:2:4 per-second
// resolution pricing (Wan 3.0 and HappyWan families).
func IsAliOmniVideoModel(modelName string) bool {
	return IsWan3VideoModel(modelName) || IsHappyWanVideoModel(modelName)
}

// The public catalog and both Ali/VOD request paths share these input limits.
const (
	Wan3MinDuration                  = 2
	Wan3MaxDuration                  = 30
	Wan3MaxReferenceVideoDuration    = 15 // documented max total reference video seconds
	Wan3ReferenceVideoRoundingMargin = 1  // 1s VOD ceiling rounding margin
	Wan3MaxBillableReferenceSeconds  = Wan3MaxReferenceVideoDuration + Wan3ReferenceVideoRoundingMargin
	Wan3MaxBillableSeconds           = Wan3MaxDuration + Wan3MaxBillableReferenceSeconds
	Wan3DefaultDuration              = 5
	Wan3DefaultResolution            = "720p"
	Wan3DefaultRatio                 = "adaptive"
	Wan3DefaultAudio                 = true
	Wan3MaxVideoBytes                = 100 * 1024 * 1024
)

// HappyWan official limits from Alibaba Cloud Model Studio documentation.
const (
	HappyWanMinDuration                  = 2
	HappyWanMaxDuration                  = 45
	HappyWanMaxReferenceVideoDuration    = 45
	HappyWanReferenceVideoRoundingMargin = 1
	HappyWanMaxBillableReferenceSeconds  = HappyWanMaxReferenceVideoDuration + HappyWanReferenceVideoRoundingMargin
	HappyWanMaxBillableSeconds           = HappyWanMaxDuration + HappyWanMaxBillableReferenceSeconds
	HappyWanDefaultDuration              = 5
	HappyWanDefaultResolution            = "720p"
	HappyWanDefaultRatio                 = "adaptive"
	HappyWanDefaultAudio                 = true
	HappyWanPromptMaxChars               = 25000
	HappyWanMaxImageBytes                = 30 * 1024 * 1024
	HappyWanMaxVideoBytes                = 200 * 1024 * 1024
	HappyWanMaxAudioBytes                = 15 * 1024 * 1024
	HappyWanMinMediaDurationSeconds      = 2
	// HappyWan-Prime official Beijing input-video per-second rate is exactly 60%
	// of its SDR output rate across all resolutions (0.27/0.45, 0.54/0.90,
	// 1.08/1.80, 1.98/3.30).
	HappyWanPrimeInputVideoRatio = 0.6
	// HappyWan-Prime 4K multipliers relative to the 480p base price (0.40 CNY/s):
	//   - 4K SDR output: 0.40 * 7.375 = ¥2.95/s (input 60% = ¥1.77/s)
	//   - 4K HDR surcharge (output only): 0.40 * 1.125 = +¥0.45/s -> ¥3.40/s
	// Both 7.375 (59/8) and 1.125 (9/8) are exact binary floats, keeping every
	// CNY tier cleanly aligned with official list ratios (~8.95 折).
	HappyWanPrime4KResolutionRatio     = 7.375
	HappyWanPrime4KHDRSurchargeRatio   = 1.125
)

// NormalizeAliOmniResolution canonicalizes DashScope video-synthesis resolution
// tokens to uppercase ("480P", "720P", "1080P", "4K"), or "" if unrecognized.
func NormalizeAliOmniResolution(resolution string) string {
	switch strings.ToUpper(strings.TrimSpace(resolution)) {
	case "480P", "480":
		return "480P"
	case "720P", "720":
		return "720P"
	case "1080P", "1080":
		return "1080P"
	case "4K", "2160P", "2160":
		return "4K"
	default:
		return ""
	}
}

// AliOmniSRToResolution converts DashScope usage.SR integers (480, 720, 1080,
// 2160) to canonical resolution tokens ("480P", "720P", "1080P", "4K").
func AliOmniSRToResolution(sr int) string {
	if sr == 2160 {
		return "4K"
	}
	if sr <= 0 {
		return ""
	}
	return strconv.Itoa(sr) + "P"
}

// AliOmniSupports4K reports whether the Ali all-in-one video model supports 4K.
func AliOmniSupports4K(modelName string) bool {
	return modelName == HappyWanVideoPrimeModel
}

// AliOmniSupportsHDR reports whether the model and resolution support HDR.
func AliOmniSupportsHDR(modelName, resolution string) bool {
	return AliOmniSupports4K(modelName) && NormalizeAliOmniResolution(resolution) == "4K"
}

// NormalizeAliDynamicRange validates and canonicalizes dynamic_range ("sdr"/"hdr").
// Empty input normalizes to "sdr".
func NormalizeAliDynamicRange(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "sdr":
		return "sdr", true
	case "hdr":
		return "hdr", true
	default:
		return "", false
	}
}

// AliOmniSupportedResolutions returns the lowercase public resolution list for
// an Ali all-in-one video model.
func AliOmniSupportedResolutions(modelName string) []string {
	if AliOmniSupports4K(modelName) {
		return []string{"480p", "720p", "1080p", "4k"}
	}
	return []string{"480p", "720p", "1080p"}
}

// AliOmniResolutionRatio returns the SDR output resolution multiplier relative
// to the 480p base price for a specific Ali all-in-one video model.
func AliOmniResolutionRatio(modelName, resolution string) (float64, bool) {
	switch NormalizeAliOmniResolution(resolution) {
	case "480P":
		return 1, true
	case "720P":
		return 2, true
	case "1080P":
		return 4, true
	case "4K":
		if AliOmniSupports4K(modelName) {
			return HappyWanPrime4KResolutionRatio, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// AliOmniPricingRatios returns (outputRatio, inputRatio, hdrSurchargeRatio, ok)
// relative to the 480p base price. On HappyWan-Prime 4K HDR, the HDR surcharge
// applies strictly to output seconds; input reference video remains at 60% of
// the 4K SDR rate.
func AliOmniPricingRatios(modelName, resolution, dynamicRange string) (outputRatio, inputRatio, hdrSurchargeRatio float64, ok bool) {
	resRatio, validRes := AliOmniResolutionRatio(modelName, resolution)
	if !validRes {
		return 0, 0, 0, false
	}
	dr, validDR := NormalizeAliDynamicRange(dynamicRange)
	if !validDR {
		return 0, 0, 0, false
	}
	if dr == "hdr" {
		if !AliOmniSupportsHDR(modelName, resolution) {
			return 0, 0, 0, false
		}
		hdrSurchargeRatio = HappyWanPrime4KHDRSurchargeRatio
	}
	outputRatio = resRatio + hdrSurchargeRatio
	inputRatio = resRatio * AliOmniInputVideoRatio(modelName)
	return outputRatio, inputRatio, hdrSurchargeRatio, true
}

// AliOmniInputVideoRatio returns the input-video-second multiplier relative to
// the output-video-second rate for an Ali all-in-one video model.
func AliOmniInputVideoRatio(modelName string) float64 {
	if modelName == HappyWanVideoPrimeModel {
		return HappyWanPrimeInputVideoRatio
	}
	return 1.0
}

// AliOmniMaxBillableSeconds returns the upper sanity bound on reported total
// billable seconds (output + reference video) for an Ali all-in-one video model.
func AliOmniMaxBillableSeconds(modelName string) int {
	if IsHappyWanVideoModel(modelName) {
		return HappyWanMaxBillableSeconds
	}
	return Wan3MaxBillableSeconds
}

// AliOmniDowngradeTarget returns the standard-tier fallback model when a prime
// Ali video task degrades upstream, or empty when no downgrade applies.
func AliOmniDowngradeTarget(modelName string) string {
	switch modelName {
	case Wan3VideoPrimeModel:
		return Wan3VideoModel
	case HappyWanVideoPrimeModel:
		return HappyWanVideoModel
	default:
		return ""
	}
}

// Wan3EstimatedReserveSeconds returns the conservative pre-charge seconds for a
// Wan 3.0 task when reference video durations are unknown.
func Wan3EstimatedReserveSeconds(duration int, hasReferenceVideo bool) int {
	return Wan3EstimatedReserveSecondsWithMeasured(duration, hasReferenceVideo, nil)
}

// Wan3EstimatedReserveSecondsWithMeasured returns the pre-charge seconds for a
// Wan 3.0 task. Without reference videos it reserves the requested output
// duration; with reference videos it adds either the measured input duration
// (+1s rounding margin, capped at Wan3MaxBillableReferenceSeconds) or the
// conservative Wan3MaxBillableReferenceSeconds fallback when unmeasured.
func Wan3EstimatedReserveSecondsWithMeasured(duration int, hasReferenceVideo bool, measuredRefSeconds *float64) int {
	if !hasReferenceVideo {
		return duration
	}
	inSec := Wan3MaxBillableReferenceSeconds
	if measuredRefSeconds != nil && !math.IsNaN(*measuredRefSeconds) && !math.IsInf(*measuredRefSeconds, 0) && *measuredRefSeconds > 0 {
		measured := int(math.Ceil(*measuredRefSeconds)) + Wan3ReferenceVideoRoundingMargin
		if measured < inSec {
			inSec = measured
		}
	}
	total := duration + inSec
	if total > Wan3MaxBillableSeconds {
		return Wan3MaxBillableSeconds
	}
	return total
}

// HappyWanEstimatedReserveSeconds returns the conservative pre-charge equivalent
// output-rate seconds for a HappyWan task when reference video durations are unknown.
func HappyWanEstimatedReserveSeconds(duration int, hasReferenceVideo bool, modelName string) float64 {
	return HappyWanEstimatedReserveSecondsWithMeasured(duration, hasReferenceVideo, false, modelName, nil)
}

// HappyWanEstimatedReserveSecondsWithMeasured returns the pre-charge equivalent
// output-rate seconds for a HappyWan task.
//   - Explicit positive duration reserves that output duration.
//   - Edit tasks (duration -1) output a clip matching the edited input video, so
//     when all reference video durations are measured, output is bounded by
//     ceil(measured)+1s (clamped to [HappyWanMinDuration, HappyWanMaxDuration]).
//   - Non-edit smart duration (-1) or unmeasured edit tasks reserve the 45s output ceiling.
//   - Reference videos add ceil(measured)+1s (capped at 46s, or 46s fallback when
//     unmeasured), scaled by AliOmniInputVideoRatio(modelName) (1.0 / 0.6).
func HappyWanEstimatedReserveSecondsWithMeasured(duration int, hasReferenceVideo, isEdit bool, modelName string, measuredRefSeconds *float64) float64 {
	return HappyWanEstimatedReserveSecondsForPricing(duration, hasReferenceVideo, isEdit, modelName, "", "", measuredRefSeconds)
}

// HappyWanEstimatedReserveSecondsForPricing returns the pre-charge equivalent
// output-rate seconds taking into account resolution/HDR pricing ratios so that
// 4K HDR reserves output at the HDR rate while keeping reference video input at
// the SDR input rate (no HDR surcharge on reference video).
func HappyWanEstimatedReserveSecondsForPricing(duration int, hasReferenceVideo, isEdit bool, modelName, resolution, dynamicRange string, measuredRefSeconds *float64) float64 {
	hasMeasured := measuredRefSeconds != nil && !math.IsNaN(*measuredRefSeconds) && !math.IsInf(*measuredRefSeconds, 0) && *measuredRefSeconds > 0
	outSec := float64(duration)
	if duration <= 0 {
		if isEdit && hasMeasured {
			outSec = math.Ceil(*measuredRefSeconds) + float64(HappyWanReferenceVideoRoundingMargin)
			if outSec < float64(HappyWanMinDuration) {
				outSec = float64(HappyWanMinDuration)
			}
			if outSec > float64(HappyWanMaxDuration) {
				outSec = float64(HappyWanMaxDuration)
			}
		} else {
			outSec = float64(HappyWanMaxDuration)
		}
	}
	if !hasReferenceVideo {
		return outSec
	}
	inSec := float64(HappyWanMaxBillableReferenceSeconds)
	if hasMeasured {
		measured := math.Ceil(*measuredRefSeconds) + float64(HappyWanReferenceVideoRoundingMargin)
		if measured < inSec {
			inSec = measured
		}
	}
	inputWeight := AliOmniInputVideoRatio(modelName)
	if strings.TrimSpace(resolution) != "" {
		if outRatio, inRatio, _, ok := AliOmniPricingRatios(modelName, resolution, dynamicRange); ok && outRatio > 0 {
			inputWeight = inRatio / outRatio
		}
	}
	return outSec + inSec*inputWeight
}

func Wan3Ratios() []string {
	return []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
}

func Wan3VODRatios() []string {
	return []string{"adaptive", "16:9", "4:3", "1:1", "3:4", "9:16"}
}

func Wan3MediaLimits() map[string]int {
	return map[string]int{"first_frame": 1, "last_frame": 1, "reference_image": 10, "reference_video": 5, "reference_audio": 5, "file": 1, "link": 1}
}

func HappyWanRatios() []string {
	return []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
}

func HappyWan4KOnlyRatios() []string {
	return []string{"UHD", "DCI"}
}

func HappyWanIs4KOnlyRatio(ratio string) bool {
	switch strings.ToUpper(strings.TrimSpace(ratio)) {
	case "UHD", "DCI":
		return true
	default:
		return false
	}
}

func HappyWanMediaLimits() map[string]int {
	return map[string]int{"first_frame": 1, "last_frame": 1, "reference_image": 50, "reference_video": 10, "reference_audio": 10}
}

// Wan3ResolutionRatio is shared by reservation, final metering and price display.
func Wan3ResolutionRatio(resolution string) (float64, bool) {
	switch resolution {
	case "480P", "480p":
		return 1, true
	case "720P", "720p":
		return 2, true
	case "1080P", "1080p":
		return 4, true
	}
	return 0, false
}
