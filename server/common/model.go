package common

import "strings"

var (
	// OpenAIResponseOnlyModels is a list of models that are only available for OpenAI responses.
	OpenAIResponseOnlyModels = []string{
		"o3-pro",
		"o3-deep-research",
		"o4-mini-deep-research",
	}
	ImageGenerationModels = []string{
		"dall-e-3",
		"dall-e-2",
		"gpt-image-",
		"prefix:imagen-",
		"flux-",
		"flux.1-",
		"moss-image-",
		"birefnet-beeftv",
		"scene-3d-beeftv",
	}
	OpenAITextModels = []string{
		"gpt-",
		"o1",
		"o3",
		"o4",
		"chatgpt",
	}
)

func IsOpenAIResponseOnlyModel(modelName string) bool {
	for _, m := range OpenAIResponseOnlyModels {
		if strings.Contains(modelName, m) {
			return true
		}
	}
	return false
}

func IsImageGenerationModel(modelName string) bool {
	modelName = strings.ToLower(modelName)
	for _, m := range ImageGenerationModels {
		if strings.Contains(modelName, m) {
			return true
		}
		if strings.HasPrefix(m, "prefix:") && strings.HasPrefix(modelName, strings.TrimPrefix(m, "prefix:")) {
			return true
		}
	}
	return false
}

func IsOpenAITextModel(modelName string) bool {
	modelName = strings.ToLower(modelName)
	for _, m := range OpenAITextModels {
		if strings.Contains(modelName, m) {
			return true
		}
	}
	return false
}

// TokenHubMagiUpstreamModelPrefix identifies TokenHub's native MAGI-2 video
// model family (e.g. custom-model-magi-v2).
const TokenHubMagiUpstreamModelPrefix = "custom-model-magi-"

// VODMagiUpstreamModelPrefix and VODMagi2UpstreamModel identify Tencent Cloud
// VOD's native CreateAigcVideoTask MAGI 2.0 upstream mapping.
const (
	VODMagiUpstreamModelPrefix = "vod/magi/"
	VODMagi2UpstreamModel      = "vod/MAGI/2.0"
)

// VODKlingUpstreamModelPrefix, VODKling40UpstreamModel,
// VODKling40FlashUpstreamModel and VODKling45PreviewUpstreamModel identify
// Tencent Cloud VOD's native CreateAigcVideoTask Kling 4.x upstream mappings.
const (
	VODKlingUpstreamModelPrefix    = "vod/kling/"
	VODKling40UpstreamModel        = "vod/Kling/4.0"
	VODKling40FlashUpstreamModel   = "vod/Kling/4.0-flash"
	VODKling45PreviewUpstreamModel = "vod/Kling/4.5-preview"
)

// ParseVODKlingUpstream parses an explicit Tencent Cloud VOD Kling 4.x
// upstream mapping (vod/Kling/4.0, vod/Kling/4.0-flash, or vod/Kling/4.5-preview)
// into its canonical CreateAigcVideoTask ModelName and ModelVersion pair.
func ParseVODKlingUpstream(upstream string) (modelName, modelVersion string, isFlash, ok bool) {
	switch strings.ToLower(strings.TrimSpace(upstream)) {
	case "vod/kling/4.0":
		return "Kling", "4.0", false, true
	case "vod/kling/4.0-flash":
		return "Kling", "4.0-flash", true, true
	case "vod/kling/4.5-preview":
		return "Kling", "4.5-preview", false, true
	default:
		return "", "", false, false
	}
}

// IsVODKlingUpstreamModel reports whether any supplied model name explicitly
// targets Tencent Cloud VOD's Kling 4.x video family.
func IsVODKlingUpstreamModel(names ...string) bool {
	for _, raw := range names {
		if _, _, _, ok := ParseVODKlingUpstream(raw); ok {
			return true
		}
	}
	return false
}

// IsVODKling45PreviewUpstream reports whether any supplied model name
// explicitly targets Tencent Cloud VOD's Kling 4.5 Preview upstream mapping.
func IsVODKling45PreviewUpstream(names ...string) bool {
	for _, raw := range names {
		if _, version, _, ok := ParseVODKlingUpstream(raw); ok && version == "4.5-preview" {
			return true
		}
	}
	return false
}

// VODPixVerseUpstreamModelPrefix and VODPixVerseV7UpstreamModel identify
// Tencent Cloud VOD's native CreateAigcVideoTask PixVerse upstream mapping.
const (
	VODPixVerseUpstreamModelPrefix = "vod/pixverse/"
	VODPixVerseV7UpstreamModel     = "vod/PixVerse/v7"
)

// ParseVODPixVerseUpstream parses an explicit Tencent Cloud VOD PixVerse
// upstream mapping into its canonical CreateAigcVideoTask ModelName and
// ModelVersion pair.
func ParseVODPixVerseUpstream(upstream string) (modelName, modelVersion string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(upstream)) {
	case "vod/pixverse/v7":
		return "PixVerse", "v7", true
	default:
		return "", "", false
	}
}

// IsVODPixVerseUpstreamModel reports whether any supplied model name explicitly
// targets Tencent Cloud VOD's PixVerse video family.
func IsVODPixVerseUpstreamModel(names ...string) bool {
	for _, raw := range names {
		if _, _, ok := ParseVODPixVerseUpstream(raw); ok {
			return true
		}
	}
	return false
}

// IsVODPixVerseV7Upstream reports whether any supplied model name explicitly
// targets Tencent Cloud VOD's PixVerse V7 upstream mapping.
func IsVODPixVerseV7Upstream(names ...string) bool {
	for _, raw := range names {
		if _, version, ok := ParseVODPixVerseUpstream(raw); ok && version == "v7" {
			return true
		}
	}
	return false
}

// IsVODMagiUpstreamModel reports whether any supplied model name explicitly
// targets Tencent Cloud VOD's MAGI video family (e.g. vod/MAGI/2.0).
func IsVODMagiUpstreamModel(names ...string) bool {
	for _, raw := range names {
		m := strings.ToLower(strings.TrimSpace(raw))
		if strings.HasPrefix(m, VODMagiUpstreamModelPrefix) {
			return true
		}
	}
	return false
}

// IsTokenHubMagiModel reports whether any supplied model name targets MAGI-2 on
// TokenHub (either the public magi-2 alias or the custom-model-magi-* family).
func IsTokenHubMagiModel(names ...string) bool {
	for _, raw := range names {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" {
			continue
		}
		if m == "magi-2" || strings.HasPrefix(m, TokenHubMagiUpstreamModelPrefix) {
			return true
		}
	}
	return false
}

// VideoOnlyTaskRoute returns the canonical async task submission path for
// models that only accept video or media enhancement task APIs (never chat).
func VideoOnlyTaskRoute(modelName string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(modelName))
	switch name {
	case "video-subtitle-erase", "video-subtitle-erase-mega":
		return "/v1/video-subtitle-erase/tasks", true
	case "video-watermark-erase", "video-privacy-protect":
		return "/v1/video-smart-erase/tasks", true
	case "tencent-video-enhance-real", "tencent-video-enhance-anime", "tencent-video-enhance-seedance2", "tencent-video-restore",
		"topaz-standard-v2", "topaz-wonder-3.5", "topaz-proteus", "topaz-starlight-fast-2",
		"flashvsr-plus-beeftv", "seedvr2-beeftv":
		return "/v1/media-upscale/tasks", true
	case "grok-imagine-video":
		return "/v1/videos/edits", true
	case "wan3.0-video", "wan3.0-video-prime", "happywan", "happywan-prime", "magi-2", "kling-4.0", "kling-4.0-flash", "kling-4.5-preview", "pixverse-v7", "happywan-lite", "sora-2", "video-depth-anything-small-beeftv",
		"wand-vega-previs-1.0-pro", "wand-vega-previs-1.0-flash", "wand-vega-previs-1.0-lite":
		return "/v1/videos", true
	case "hy-3d-3.6", "hy-3d-3.6-flash", "doubao-seed3d-3.0":
		return "/v1/3d/tasks", true
	}
	if strings.HasPrefix(name, "doubao-seed3d-3-0") {
		return "/v1/3d/tasks", true
	}
	if strings.HasPrefix(name, "vod/wan/") ||
		strings.HasPrefix(name, VODMagiUpstreamModelPrefix) ||
		strings.HasPrefix(name, VODKlingUpstreamModelPrefix) ||
		strings.HasPrefix(name, VODPixVerseUpstreamModelPrefix) ||
		strings.HasPrefix(name, "kling-video-") ||
		strings.Contains(name, "seedance") ||
		strings.HasPrefix(name, "minimax-h3") ||
		strings.HasPrefix(name, "minimax-hailuo-") ||
		strings.HasPrefix(name, "t2v-01") ||
		strings.HasPrefix(name, "i2v-01") ||
		strings.HasPrefix(name, "s2v-01") ||
		strings.HasPrefix(name, "veo-") ||
		isAliWanVideoModel(name) ||
		strings.HasPrefix(name, "vod/wand-vega-video/") ||
		strings.HasPrefix(name, "vod/vs/") ||
		strings.HasPrefix(name, "grok-imagine-video-") ||
		strings.HasPrefix(name, "sora-2-") {
		return "/v1/videos", true
	}
	return "", false
}

func isAliWanVideoModel(name string) bool {
	if strings.HasPrefix(name, "wan2.") {
		return strings.Contains(name, "-i2v") ||
			strings.Contains(name, "-t2v") ||
			strings.Contains(name, "-s2v") ||
			strings.Contains(name, "-kf2v") ||
			strings.Contains(name, "-v2v")
	}
	if strings.HasPrefix(name, "wanx2.") {
		return strings.Contains(name, "-i2v") ||
			strings.Contains(name, "-t2v") ||
			strings.Contains(name, "-kf2v")
	}
	return false
}

func IsVideoOnlyModel(modelName string) bool {
	_, ok := VideoOnlyTaskRoute(modelName)
	return ok
}
