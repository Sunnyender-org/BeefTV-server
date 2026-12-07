package ratio_setting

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
	// of its output rate across all resolutions (0.27/0.45, 0.54/0.90, 1.08/1.80).
	HappyWanPrimeInputVideoRatio = 0.6
)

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

// Wan3EstimatedReserveSeconds returns the pre-charge seconds for a Wan 3.0 task.
// Without reference videos it reserves the requested output duration; with a
// reference video it reserves at least Wan3MaxDuration (30s) and covers
// duration + Wan3MaxBillableReferenceSeconds so reservation is always >= the
// maximum possible billable seconds (up to Wan3MaxBillableSeconds = 46s).
func Wan3EstimatedReserveSeconds(duration int, hasReferenceVideo bool) int {
	if !hasReferenceVideo {
		return duration
	}
	return max(Wan3MaxDuration, duration+Wan3MaxBillableReferenceSeconds)
}

// HappyWanEstimatedReserveSeconds returns the pre-charge equivalent output-rate
// seconds for a HappyWan task. Smart duration (-1) reserves the 45s output
// ceiling; reference videos add up to 46s scaled by the model's input video
// rate multiplier (1.0 for happywan, 0.6 for happywan-prime).
func HappyWanEstimatedReserveSeconds(duration int, hasReferenceVideo bool, modelName string) float64 {
	outSec := float64(duration)
	if duration <= 0 {
		outSec = float64(HappyWanMaxDuration)
	}
	if !hasReferenceVideo {
		return outSec
	}
	return outSec + float64(HappyWanMaxBillableReferenceSeconds)*AliOmniInputVideoRatio(modelName)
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
