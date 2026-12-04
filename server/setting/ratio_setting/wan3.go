package ratio_setting

const (
	Wan3VideoModel      = "wan3.0-video"
	Wan3VideoPrimeModel = "wan3.0-video-prime"
)

func IsWan3VideoModel(modelName string) bool {
	return modelName == Wan3VideoModel || modelName == Wan3VideoPrimeModel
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

func Wan3Ratios() []string {
	return []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
}

func Wan3VODRatios() []string {
	return []string{"adaptive", "16:9", "4:3", "1:1", "3:4", "9:16"}
}

func Wan3MediaLimits() map[string]int {
	return map[string]int{"first_frame": 1, "last_frame": 1, "reference_image": 10, "reference_video": 5, "reference_audio": 5, "file": 1, "link": 1}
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
