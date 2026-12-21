package common

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	WandVideoPrefix      = "vod/wand-vega-video/"
	VODVSSeedancePrefix  = "vod/VS/"
	VODVS25FlashUpstream = VODVSSeedancePrefix + "2.5-flash"
)

// These are explicit supplier routes, not customer-facing model IDs. Keep the
// mapping separate from public capabilities and retail prices.
func WandVideoMapping(publicModel string) string {
	versions := map[string]string{
		"seedance-2.0":             "1.0-pro",
		"seedance-2.5":             "1.5-pro",
		"seedance-2.5-flash":       "1.5-flash",
		"wand-vega-video-1.5-lite": "1.5-lite",
		"minimax-h3":               "1.0-lite",
	}
	if v := versions[publicModel]; v != "" {
		return WandVideoPrefix + v
	}
	return ""
}

// ParseVODVegaUpstream parses a Tencent VOD Seedance / WAND Vega upstream route
// into its wire ModelName and ModelVersion.
func ParseVODVegaUpstream(upstream string) (modelName, version string, ok bool) {
	if strings.HasPrefix(upstream, WandVideoPrefix) {
		if v := strings.TrimPrefix(upstream, WandVideoPrefix); v != "" {
			return "wand-vega-video", v, true
		}
		return "", "", false
	}
	if upstream == VODVS25FlashUpstream {
		return "VS", "2.5-flash", true
	}
	return "", "", false
}

func IsVODVegaUpstream(upstream string) bool {
	_, _, ok := ParseVODVegaUpstream(upstream)
	return ok
}

func WandVideoVersion(publicModel, upstream string) string {
	if upstream == "" {
		return ""
	}
	if upstream == WandVideoMapping(publicModel) {
		return strings.TrimPrefix(upstream, WandVideoPrefix)
	}
	if publicModel == "seedance-2.5-flash" && upstream == VODVS25FlashUpstream {
		return "2.5-flash"
	}
	return ""
}

func IsValidWandVideoVersionForModel(publicModel, version string) bool {
	if version == "" {
		return false
	}
	return WandVideoVersion(publicModel, WandVideoPrefix+version) == version ||
		WandVideoVersion(publicModel, VODVSSeedancePrefix+version) == version
}

func IsWandSeedanceVersion(version string) bool {
	return version == "1.0-pro" || version == "1.5-pro" || version == "1.5-flash" || version == "2.5-flash"
}

func IsWandSeedance25Version(version string) bool {
	return version == "1.5-pro" || version == "1.5-flash" || version == "2.5-flash"
}

func IsWandSeedance25FlashVersion(version string) bool {
	return version == "1.5-flash" || version == "2.5-flash"
}

func IsWandVega15LiteVersion(version string) bool {
	return version == "1.5-lite"
}

// IsVODVegaWireModel reports whether a Tencent VOD task payload belongs to a
// supported WAND Vega / VOD Seedance wire identity.
func IsVODVegaWireModel(modelName, modelVersion string) bool {
	switch modelName {
	case "wand-vega-video":
		return modelVersion == "1.0-lite" || modelVersion == "1.5-lite" || IsWandSeedanceVersion(modelVersion)
	case "VS":
		return modelVersion == "2.5-flash"
	default:
		return false
	}
}

// IsVODSeedanceWireModel reports whether a Tencent VOD task payload belongs to
// a retail pixel-token-billed Seedance wire identity (excludes 1.0-lite H3).
func IsVODSeedanceWireModel(modelName, modelVersion string) bool {
	switch modelName {
	case "wand-vega-video":
		return modelVersion == "1.0-pro" || modelVersion == "1.5-pro" || modelVersion == "1.5-flash"
	case "VS":
		return modelVersion == "2.5-flash"
	default:
		return false
	}
}

// WandVideoChannelEligible reports whether a Tencent channel is eligible to
// serve publicModel via an explicit VOD WAND/Seedance mapping in group.
func WandVideoChannelEligible(group, publicModel string, channelType int, channelKey, rawMapping string) bool {
	if group != ratio_setting.EnterpriseBillingGroup || channelType != constant.ChannelTypeTencent {
		return false
	}
	if !strings.HasPrefix(strings.TrimSpace(channelKey), "vod|") {
		return false
	}
	mapped, ok := ResolveModelMappingChain(publicModel, rawMapping)
	return ok && WandVideoVersion(publicModel, mapped) != ""
}

// WandSeedanceLimits is the single source of truth for per-version Tencent VOD
// Seedance / WAND-Vega reference and duration limits shared by option validation,
// reference-media billing/validation, and capability projection.
type WandSeedanceLimits struct {
	MinSeconds           int
	MaxSeconds           int
	MaxInputVideoSeconds int
	DefaultDuration      int
	MaxImages            int
	MaxVideos            int
	MaxAudios            int
	MaxFiles             int
	MaxVideoBytes        int64
	MinDimension         int
	MaxDimension         int
	MinVideoPixels       int64
	MaxVideoPixels       int64
	AllowAudioOnly       bool
}

func WandSeedanceLimitsForVersion(version string) (WandSeedanceLimits, bool) {
	switch {
	case version == "1.0-pro":
		return WandSeedanceLimits{
			MaxSeconds:     15,
			MaxImages:      9,
			MaxVideos:      3,
			MaxAudios:      3,
			MaxFiles:       12,
			MaxVideoBytes:  50 << 20,
			MinVideoPixels: 409600,
			MaxVideoPixels: 2086876,
			AllowAudioOnly: false,
		}, true
	case version == "1.5-pro":
		return WandSeedanceLimits{
			MaxSeconds:     30,
			MaxImages:      30,
			MaxVideos:      10,
			MaxAudios:      10,
			MaxFiles:       50,
			MaxVideoBytes:  200 << 20,
			MinVideoPixels: 409600,
			MaxVideoPixels: 8295044,
			AllowAudioOnly: false,
		}, true
	case IsWandSeedance25FlashVersion(version):
		return WandSeedanceLimits{
			MaxSeconds:     30,
			MaxImages:      10,
			MaxVideos:      5,
			MaxAudios:      5,
			MaxFiles:       20,
			MaxVideoBytes:  200 << 20,
			MinVideoPixels: 407696,
			MaxVideoPixels: 8847360,
			AllowAudioOnly: true,
		}, true
	case IsWandVega15LiteVersion(version):
		return WandSeedanceLimits{
			MinSeconds:           2,
			MaxSeconds:           30,
			MaxInputVideoSeconds: 15,
			DefaultDuration:      5,
			MaxImages:            10,
			MaxVideos:            5,
			MaxAudios:            5,
			MaxFiles:             20,
			MaxVideoBytes:        100 << 20,
			MinDimension:         240,
			MaxDimension:         4096,
			MinVideoPixels:       57600,
			MaxVideoPixels:       16777216,
			AllowAudioOnly:       false,
		}, true
	default:
		return WandSeedanceLimits{}, false
	}
}

// SeedanceReferenceVideoPixelBounds returns the single-source min/max total
// pixel bounds shared by admission, relay preflight, and capability projection.
func SeedanceReferenceVideoPixelBounds(modelName, upstream string, materialConversion bool) (minPixels, maxPixels int64) {
	if _, version, ok := ParseVODVegaUpstream(upstream); ok {
		if limits, found := WandSeedanceLimitsForVersion(version); found {
			return limits.MinVideoPixels, limits.MaxVideoPixels
		}
	}
	lowerModel := strings.ToLower(strings.TrimSpace(modelName))
	lowerUpstream := strings.ToLower(strings.TrimSpace(upstream))
	if lowerModel == "seedance-2.5-flash" || lowerModel == "doubao-seedance-2-5-flash-261115" ||
		lowerUpstream == "seedance-2.5-flash" || lowerUpstream == "doubao-seedance-2-5-flash-261115" {
		limits, _ := WandSeedanceLimitsForVersion("1.5-flash")
		return limits.MinVideoPixels, limits.MaxVideoPixels
	}
	minPixels, maxPixels = 409600, 8295044
	if materialConversion {
		minPixels = 407696
	}
	return minPixels, maxPixels
}

// SelectVODSeedanceRoute selects the cost-optimal Tencent VOD upstream for a
// mapped Seedance route while honoring explicit operator pins (such as direct
// vod/VS/2.5-flash mappings). For seedance-2.5-flash mapped to
// vod/wand-vega-video/1.5-flash, >=1080p requests carrying reference video
// switch to vod/VS/2.5-flash because wand-vega-video bills input video at the
// output resolution tier whereas VS caps reference-video input at the 720p tier.
func SelectVODSeedanceRoute(publicModel, mappedUpstream, resolution string, hasRefVideo bool) (modelName, version, upstream string, ok bool) {
	modelName, version, ok = ParseVODVegaUpstream(mappedUpstream)
	if !ok || WandVideoVersion(publicModel, mappedUpstream) == "" {
		return "", "", "", false
	}
	if publicModel == "seedance-2.5-flash" && modelName == "wand-vega-video" && version == "1.5-flash" && hasRefVideo {
		switch strings.ToLower(strings.TrimSpace(resolution)) {
		case "1080p", "2k", "4k":
			return "VS", "2.5-flash", VODVS25FlashUpstream, true
		}
	}
	return modelName, version, mappedUpstream, true
}

func ResolveModelMappingChain(name, rawMapping string) (string, bool) {
	if name == "" || rawMapping == "" || rawMapping == "{}" {
		return "", false
	}
	var mapping map[string]string
	if common.UnmarshalJsonStr(rawMapping, &mapping) != nil {
		return "", false
	}
	current := name
	visited := map[string]bool{current: true}
	for {
		next := mapping[current]
		if next == "" {
			break
		}
		if visited[next] {
			if next != current {
				return "", false
			}
			break
		}
		visited[next] = true
		current = next
	}
	if current == name {
		return "", false
	}
	return current, true
}

func ResolveWandVideoUpstream(c *gin.Context, info *RelayInfo) string {
	if info == nil {
		return ""
	}
	upstream := info.UpstreamModelName
	if (upstream == "" || upstream == info.OriginModelName) && c != nil {
		if mapped, ok := ResolveModelMappingChain(info.OriginModelName, c.GetString("model_mapping")); ok {
			upstream = mapped
		}
	}
	return upstream
}

func ResolveWandVideoVersion(c *gin.Context, info *RelayInfo) string {
	if info == nil {
		return ""
	}
	return WandVideoVersion(info.OriginModelName, ResolveWandVideoUpstream(c, info))
}

func wandProAutoDuration(c *gin.Context, info *RelayInfo) bool {
	if info.ChannelType != constant.ChannelTypeTencent || info.WalletMarket != "enterprise" {
		return false
	}
	version := ResolveWandVideoVersion(c, info)
	return IsWandSeedanceVersion(version) || IsWandVega15LiteVersion(version)
}

// Keep unsupported requests on the existing supplier. Never silently discard
// Ark-only controls, callbacks or unsupported reference formats on a fallback.
func ValidateWandProOptions(version string, eff SeedanceEffective) error {
	limits, ok := WandSeedanceLimitsForVersion(version)
	if !ok {
		return fmt.Errorf("unsupported video route")
	}
	minSeconds := limits.MinSeconds
	if minSeconds <= 0 {
		minSeconds = 4
	}
	if eff.Duration != nil && *eff.Duration != -1 && (*eff.Duration < minSeconds || *eff.Duration > limits.MaxSeconds) {
		return fmt.Errorf("video duration requires another compatible route")
	}
	images, videos, audios, _, _ := eff.MediaCounts()
	if images > limits.MaxImages || videos > limits.MaxVideos || audios > limits.MaxAudios || images+videos+audios > limits.MaxFiles || (!limits.AllowAudioOnly && audios > 0 && images+videos == 0) {
		return fmt.Errorf("video references require another compatible route")
	}
	if eff.MetadataModel || eff.CallbackURL != nil || eff.CameraFixed != nil || eff.Frames != nil ||
		eff.Priority != nil || eff.ExecutionExpiresAfter != nil || eff.SafetyIdentifier != nil ||
		len(eff.Tools) > 0 ||
		(eff.ServiceTier != nil && *eff.ServiceTier != "" && *eff.ServiceTier != "default") {
		return fmt.Errorf("video options require another compatible route")
	}
	if eff.Draft != nil && *eff.Draft {
		if version != "1.5-pro" || videos > 0 || eff.HasDraftTask() || (eff.Resolution != nil && *eff.Resolution != "" && !strings.EqualFold(*eff.Resolution, "480p")) {
			return fmt.Errorf("video options require another compatible route")
		}
	}
	if eff.HasDraftTask() {
		if version != "1.5-pro" || images+videos+audios > 0 || (eff.Draft != nil && *eff.Draft) ||
			(eff.Resolution != nil && *eff.Resolution != "" && !strings.EqualFold(*eff.Resolution, "720p") && !strings.EqualFold(*eff.Resolution, "1080p")) {
			return fmt.Errorf("video options require another compatible route")
		}
	}
	taskType := ""
	if eff.OmniReferenceTaskType != nil {
		taskType = *eff.OmniReferenceTaskType
	}
	if !IsWandSeedance25Version(version) && !IsWandVega15LiteVersion(version) && ((taskType != "" && taskType != "reference" && taskType != "auto") ||
		(eff.OutputFormat != nil && *eff.OutputFormat != "" && *eff.OutputFormat != "mp4")) {
		return fmt.Errorf("video operation requires another compatible route")
	}
	return nil
}

func ValidateSeedanceFrameReferenceMix(eff SeedanceEffective) error {
	_, videos, audios, firstFrame, lastFrame := eff.MediaCounts()
	if !firstFrame && !lastFrame {
		return nil
	}
	if videos > 0 || audios > 0 {
		return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
	}
	for _, item := range eff.Items {
		if item["type"] == "image_url" && item["role"] != "first_frame" && item["role"] != "last_frame" {
			return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
		}
	}
	return nil
}

func ValidateWandProTaskInvariants(version string, eff SeedanceEffective) error {
	_, videos, _, firstFrame, lastFrame := eff.MediaCounts()
	if (IsWandSeedance25Version(version) || IsWandVega15LiteVersion(version)) && (firstFrame || lastFrame) && eff.Ratio != nil && *eff.Ratio != "" && *eff.Ratio != "adaptive" {
		return fmt.Errorf("this frame task requires ratio adaptive")
	}
	taskType := ""
	if eff.OmniReferenceTaskType != nil {
		taskType = *eff.OmniReferenceTaskType
	}
	switch taskType {
	case "edit":
		if videos == 0 || eff.Ratio == nil || *eff.Ratio != "adaptive" || eff.Duration == nil || *eff.Duration != -1 {
			return fmt.Errorf("edit requires a reference video, ratio adaptive, and duration -1")
		}
	case "extend":
		if videos == 0 || eff.Ratio == nil || *eff.Ratio != "adaptive" {
			return fmt.Errorf("extend requires a reference video and ratio adaptive")
		}
	}
	return nil
}

// WandVideoBilling freezes measured input duration separately from VOD's
// procurement minimums. Customer token prices still come from the pricebook.
type WandVideoBilling struct {
	Version           string  `json:"version"`
	InputVideoCount   int     `json:"input_video_count"`
	InputVideoSeconds float64 `json:"input_video_seconds"`
}
