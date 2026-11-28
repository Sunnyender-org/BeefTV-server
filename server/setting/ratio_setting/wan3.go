package ratio_setting

const Wan3VideoModel = "wan3.0-video"

// The public catalog and both Ali/VOD request paths share these input limits.
const (
	Wan3MinDuration       = 2
	Wan3MaxDuration       = 30
	Wan3DefaultDuration   = 5
	Wan3DefaultResolution = "720p"
	Wan3DefaultRatio      = "adaptive"
	Wan3DefaultAudio      = true
	Wan3MaxVideoBytes     = 100 * 1024 * 1024
)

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
