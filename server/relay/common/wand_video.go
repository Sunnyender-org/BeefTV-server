package common

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

const WandVideoPrefix = "vod/wand-vega-video/"

// These are explicit supplier routes, not customer-facing model IDs. Keep the
// mapping separate from public capabilities and retail prices.
func WandVideoMapping(publicModel string) string {
	versions := map[string]string{
		"seedance-2.0": "1.0-pro", "seedance-2.5": "1.5-pro",
		"minimax-h3": "1.0-lite",
	}
	if v := versions[publicModel]; v != "" {
		return WandVideoPrefix + v
	}
	return ""
}

func WandVideoVersion(publicModel, upstream string) string {
	if upstream != "" && upstream == WandVideoMapping(publicModel) {
		return strings.TrimPrefix(upstream, WandVideoPrefix)
	}
	return ""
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
	return strings.Contains(ResolveWandVideoVersion(c, info), "pro")
}

// Keep unsupported requests on the existing supplier. Never silently discard
// Ark-only controls, callbacks or unsupported reference formats on a fallback.
func ValidateWandProOptions(version string, eff SeedanceEffective) error {
	if !strings.Contains(version, "pro") {
		return fmt.Errorf("unsupported video route")
	}
	maxSeconds, maxImages, maxVideos, maxAudios, maxFiles := 15, 9, 3, 3, 12
	if version == "1.5-pro" {
		maxSeconds, maxImages, maxVideos, maxAudios, maxFiles = 30, 30, 10, 10, 50
	}
	if eff.Duration != nil && *eff.Duration != -1 && (*eff.Duration < 4 || *eff.Duration > maxSeconds) {
		return fmt.Errorf("video duration requires another compatible route")
	}
	images, videos, audios, _, _ := eff.MediaCounts()
	if images > maxImages || videos > maxVideos || audios > maxAudios || images+videos+audios > maxFiles || audios > 0 && images+videos == 0 {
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
	if version != "1.5-pro" && ((taskType != "" && taskType != "reference" && taskType != "auto") ||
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
	if version == "1.5-pro" && (firstFrame || lastFrame) && eff.Ratio != nil && *eff.Ratio != "" && *eff.Ratio != "adaptive" {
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
