package dto

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

// Generic DashScope multimodal asynchronous image presets (11 standard ratios × 1K/2K).
// All dimensions stay within [512^2, 2048^2] pixels and [1:8, 8:1] aspect ratio.
// 1K tier: area <= 2,250,000 pixels; 2K tier: area > 2,250,000 pixels.
var aliAsyncImageSizePresets = []ImageSizePreset{
	// 1K
	{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024},
	{Tier: "1k", Ratio: "16:9", Size: "1344x756", Width: 1344, Height: 756},
	{Tier: "1k", Ratio: "9:16", Size: "756x1344", Width: 756, Height: 1344},
	{Tier: "1k", Ratio: "4:3", Size: "1152x864", Width: 1152, Height: 864},
	{Tier: "1k", Ratio: "3:4", Size: "864x1152", Width: 864, Height: 1152},
	{Tier: "1k", Ratio: "3:2", Size: "1248x832", Width: 1248, Height: 832},
	{Tier: "1k", Ratio: "2:3", Size: "832x1248", Width: 832, Height: 1248},
	{Tier: "1k", Ratio: "4:5", Size: "960x1200", Width: 960, Height: 1200},
	{Tier: "1k", Ratio: "5:4", Size: "1200x960", Width: 1200, Height: 960},
	{Tier: "1k", Ratio: "21:9", Size: "1680x720", Width: 1680, Height: 720},
	{Tier: "1k", Ratio: "9:21", Size: "720x1680", Width: 720, Height: 1680},
	// 2K
	{Tier: "2k", Ratio: "1:1", Size: "2048x2048", Width: 2048, Height: 2048},
	{Tier: "2k", Ratio: "16:9", Size: "2048x1152", Width: 2048, Height: 1152},
	{Tier: "2k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	{Tier: "2k", Ratio: "4:3", Size: "2048x1536", Width: 2048, Height: 1536},
	{Tier: "2k", Ratio: "3:4", Size: "1536x2048", Width: 1536, Height: 2048},
	{Tier: "2k", Ratio: "3:2", Size: "2048x1360", Width: 2048, Height: 1360},
	{Tier: "2k", Ratio: "2:3", Size: "1360x2048", Width: 1360, Height: 2048},
	{Tier: "2k", Ratio: "4:5", Size: "1632x2048", Width: 1632, Height: 2048},
	{Tier: "2k", Ratio: "5:4", Size: "2048x1632", Width: 2048, Height: 1632},
	{Tier: "2k", Ratio: "21:9", Size: "2496x1072", Width: 2496, Height: 1072},
	{Tier: "2k", Ratio: "9:21", Size: "1072x2496", Width: 1072, Height: 2496},
}

func AliAsyncImageSizePresets() []ImageSizePreset {
	out := make([]ImageSizePreset, len(aliAsyncImageSizePresets))
	copy(out, aliAsyncImageSizePresets)
	return out
}

type AliAsyncImageSelection struct {
	DashScopeSize    string // "" when omitted/auto, otherwise "W*H"
	Width            int
	Height           int
	Tier             string // "1K" or "2K"
	N                int    // 1..6
	References       []string
	ConsistentEdit   bool
	ForceRGBA        bool
	PromptExtend     bool
	PromptExtendMode string // "", "direct", or "agent"
	EnableThinking   *bool  // non-nil only when PromptExtend is true
	NegativePrompt   string
	Seed             *int
	Watermark        *bool
	ResponseFormat   string // "" or "url"
}

// AliAsyncImageTierForRequest resolves the billing resolution tier ("1K" or "2K")
// using the exact same rules as NormalizeAliAsyncImage.
func AliAsyncImageTierForRequest(sizeRaw, qualityRaw string) string {
	tier, _, _, _, err := normalizeAliAsyncImageSize(sizeRaw, qualityRaw)
	if err != nil {
		return ""
	}
	return tier
}

// NormalizeAliAsyncImage validates and normalizes a generic DashScope multimodal
// asynchronous image generation or editing request.
func (r *ImageRequest) NormalizeAliAsyncImage() (AliAsyncImageSelection, error) {
	var s AliAsyncImageSelection
	if r == nil {
		return s, types.NewInvalidParameterError("request", "image request is required")
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return s, types.NewInvalidParameterError("prompt", "prompt is required")
	}
	if r.Stream != nil && *r.Stream {
		return s, types.NewInvalidParameterError("stream", "DashScope asynchronous image endpoint does not support streaming")
	}
	if len(r.Mask) > 0 && string(r.Mask) != "null" || len(r.MaskImageURL) > 0 && string(r.MaskImageURL) != "null" {
		return s, types.NewInvalidParameterError("mask", "DashScope asynchronous image endpoint does not support mask editing")
	}
	if len(r.OutputFormat) > 0 && string(r.OutputFormat) != "null" {
		var format string
		if common.Unmarshal(r.OutputFormat, &format) != nil {
			return s, types.NewInvalidParameterError("output_format", "output_format must be a string")
		}
		format = strings.ToLower(strings.TrimSpace(format))
		if format != "" && format != "png" {
			return s, types.NewInvalidParameterError("output_format", "only png output_format is supported on this endpoint")
		}
	}
	respFormat := strings.ToLower(strings.TrimSpace(r.ResponseFormat))
	if respFormat != "" && respFormat != "url" {
		return s, types.NewInvalidParameterError("response_format", "asynchronous DashScope image generation returns URLs; response_format must be url")
	}
	s.ResponseFormat = respFormat

	n := 1
	if r.N != nil {
		if *r.N < 1 || *r.N > constant.AliAsyncImageMaxOutputs {
			return s, types.NewInvalidParameterError("n", fmt.Sprintf("n must be an integer between 1 and %d", constant.AliAsyncImageMaxOutputs))
		}
		n = int(*r.N)
	}
	s.N = n

	tier, dashSize, width, height, err := normalizeAliAsyncImageSize(r.Size, r.Quality)
	if err != nil {
		return s, err
	}
	s.Tier = tier
	s.DashScopeSize = dashSize
	s.Width = width
	s.Height = height

	refs, err := collectAliAsyncImageReferences(r)
	if err != nil {
		return s, err
	}
	if len(refs) > constant.AliAsyncImageMaxReferences {
		return s, types.NewInvalidParameterError("image", fmt.Sprintf("supports at most %d reference images (got %d)", constant.AliAsyncImageMaxReferences, len(refs)))
	}
	s.References = refs

	if len(r.Background) > 0 && string(r.Background) != "null" {
		var bg string
		if common.Unmarshal(r.Background, &bg) != nil {
			return s, types.NewInvalidParameterError("background", "background must be a string")
		}
		bg = strings.ToLower(strings.TrimSpace(bg))
		switch bg {
		case "", "auto", "opaque":
		case "transparent":
			s.ForceRGBA = true
		default:
			return s, types.NewInvalidParameterError("background", "background must be auto, opaque, or transparent")
		}
	}

	if r.Watermark != nil {
		wm := *r.Watermark
		s.Watermark = &wm
	}

	var promptExtendMode string
	var enableThinking *bool
	for key, raw := range r.Extra {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		switch key {
		case "consistent_edit":
			val, ok := parseStrictJSONBool(raw)
			if !ok {
				return s, types.NewInvalidParameterError("consistent_edit", "consistent_edit must be a boolean")
			}
			s.ConsistentEdit = val
		case "force_rgba":
			val, ok := parseStrictJSONBool(raw)
			if !ok {
				return s, types.NewInvalidParameterError("force_rgba", "force_rgba must be a boolean")
			}
			if val {
				s.ForceRGBA = true
			}
		case "prompt_extend":
			val, ok := parseStrictJSONBool(raw)
			if !ok {
				return s, types.NewInvalidParameterError("prompt_extend", "prompt_extend must be a boolean")
			}
			s.PromptExtend = val
		case "prompt_extend_mode":
			var mode string
			if common.Unmarshal(raw, &mode) != nil {
				return s, types.NewInvalidParameterError("prompt_extend_mode", "prompt_extend_mode must be a string")
			}
			mode = strings.ToLower(strings.TrimSpace(mode))
			if mode != "" && mode != "direct" && mode != "agent" {
				return s, types.NewInvalidParameterError("prompt_extend_mode", "prompt_extend_mode must be direct or agent")
			}
			promptExtendMode = mode
		case "enable_thinking":
			val, ok := parseStrictJSONBool(raw)
			if !ok {
				return s, types.NewInvalidParameterError("enable_thinking", "enable_thinking must be a boolean or null")
			}
			enableThinking = &val
		case "negative_prompt":
			var neg string
			if common.Unmarshal(raw, &neg) != nil {
				return s, types.NewInvalidParameterError("negative_prompt", "negative_prompt must be a string")
			}
			if utf8.RuneCountInString(neg) > constant.AliAsyncImageNegativePromptMaxRunes {
				return s, types.NewInvalidParameterError("negative_prompt", fmt.Sprintf("negative_prompt must be at most %d characters", constant.AliAsyncImageNegativePromptMaxRunes))
			}
			s.NegativePrompt = strings.TrimSpace(neg)
		case "seed":
			var seedVal float64
			if common.Unmarshal(raw, &seedVal) != nil || math.IsNaN(seedVal) || math.IsInf(seedVal, 0) || math.Trunc(seedVal) != seedVal {
				return s, types.NewInvalidParameterError("seed", "seed must be an integer between 0 and 2147483647")
			}
			if seedVal < 0 || seedVal > 2147483647 {
				return s, types.NewInvalidParameterError("seed", "seed must be an integer between 0 and 2147483647")
			}
			seedInt := int(seedVal)
			s.Seed = &seedInt
		default:
			return s, types.NewInvalidParameterError(key, fmt.Sprintf("unsupported parameter %s", key))
		}
	}

	if s.ConsistentEdit && len(s.References) == 0 {
		return s, types.NewInvalidParameterError("consistent_edit", "consistent_edit requires at least one reference image")
	}
	if s.ConsistentEdit && s.ForceRGBA {
		return s, types.NewInvalidParameterError("consistent_edit", "consistent_edit and transparent/force_rgba cannot be enabled at the same time")
	}

	if s.PromptExtend {
		if promptExtendMode == "" {
			promptExtendMode = "direct"
		}
		s.PromptExtendMode = promptExtendMode
		if enableThinking == nil {
			defaultThinking := false
			enableThinking = &defaultThinking
		}
		s.EnableThinking = enableThinking
	}

	return s, nil
}

func parseStrictJSONBool(raw json.RawMessage) (bool, bool) {
	var b bool
	if err := common.Unmarshal(raw, &b); err != nil {
		return false, false
	}
	return b, true
}

func collectAliAsyncImageReferences(r *ImageRequest) ([]string, error) {
	var out []string
	for _, raw := range []json.RawMessage{r.Image, r.Images, r.ReferenceImages, r.RefAssets} {
		refs, err := ImageReferenceURLs(raw)
		if err != nil {
			return nil, types.NewInvalidParameterError("image", err.Error())
		}
		out = append(out, refs...)
	}
	return out, nil
}

func normalizeAliAsyncImageSize(sizeRaw, qualityRaw string) (tier, dashSize string, width, height int, err error) {
	raw := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(sizeRaw, "×", "x"), "*", "x"))
	lower := strings.ToLower(raw)
	qualityTier := strings.ToUpper(strings.TrimSpace(qualityRaw))
	if qualityTier != "" && qualityTier != "AUTO" && qualityTier != "STANDARD" && qualityTier != "1K" && qualityTier != "2K" {
		return "", "", 0, 0, types.NewInvalidParameterError("quality", "quality must be standard, auto, 1K, or 2K")
	}

	if raw == "" || lower == "auto" {
		if qualityTier == "2K" {
			return "2K", "2048*2048", 2048, 2048, nil
		}
		// Materialize concrete 1K size so catalog default, pricing estimate, and upstream wire stay aligned.
		return "1K", "1024*1024", 1024, 1024, nil
	}

	switch strings.ToUpper(raw) {
	case "1K":
		return "1K", "1024*1024", 1024, 1024, nil
	case "2K":
		return "2K", "2048*2048", 2048, 2048, nil
	}

	if strings.Contains(lower, ":") {
		preferredTier := "2k"
		if qualityTier == "1K" {
			preferredTier = "1k"
		}
		for _, preset := range aliAsyncImageSizePresets {
			if preset.Tier == preferredTier && preset.Ratio == lower {
				return strings.ToUpper(preset.Tier), fmt.Sprintf("%d*%d", preset.Width, preset.Height), preset.Width, preset.Height, nil
			}
		}
		return "", "", 0, 0, types.NewInvalidParameterError("size", "unsupported aspect ratio for DashScope async image generation")
	}

	parts := strings.Split(lower, "x")
	if len(parts) != 2 {
		return "", "", 0, 0, types.NewInvalidParameterError("size", "size must be WxH, W*H, 1K, 2K, auto, or a supported aspect ratio")
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return "", "", 0, 0, types.NewInvalidParameterError("size", "width and height must be positive integers")
	}
	area := int64(w) * int64(h)
	if area < constant.AliAsyncImageMinPixels || area > constant.AliAsyncImageMaxPixels {
		return "", "", 0, 0, types.NewInvalidParameterError("size", "image area must be between 512x512 (262144) and 2048x2048 (4194304) pixels")
	}
	longSide := float64(max(w, h))
	shortSide := float64(min(w, h))
	if longSide/shortSide > constant.AliAsyncImageMaxAspectRatio {
		return "", "", 0, 0, types.NewInvalidParameterError("size", "image aspect ratio must be between 1:8 and 8:1")
	}
	if area <= constant.AliAsyncImageLowTierMaxPixels {
		tier = "1K"
	} else {
		tier = "2K"
	}
	return tier, fmt.Sprintf("%d*%d", w, h), w, h, nil
}
