package dto

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

const (
	NanoBanana3MaxReferences         = 14
	NanoBanana3MaxOutputs            = 1
	NanoBanana3SVGLayeringMaxOutputs = 2
)

var nanoBanana3AspectRatios = []string{
	"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3",
	"4:5", "5:4", "21:9", "4:1", "1:4", "8:1", "1:8",
}

// Official Google Nano Banana 3 (gemini-nano-banana-3) / Tencent VOD GG 4.0
// 14-ratio × 4-tier pixel presets. Tiers use lowercase keys ("1k".."8k") to
// match the image catalog preset contract.
var nanoBanana3SizePresets = []ImageSizePreset{
	// 1K
	{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024},
	{Tier: "1k", Ratio: "16:9", Size: "1344x756", Width: 1344, Height: 756},
	{Tier: "1k", Ratio: "9:16", Size: "756x1344", Width: 756, Height: 1344},
	{Tier: "1k", Ratio: "4:3", Size: "1152x864", Width: 1152, Height: 864},
	{Tier: "1k", Ratio: "3:4", Size: "864x1152", Width: 864, Height: 1152},
	{Tier: "1k", Ratio: "3:2", Size: "1248x832", Width: 1248, Height: 832},
	{Tier: "1k", Ratio: "2:3", Size: "832x1248", Width: 832, Height: 1248},
	{Tier: "1k", Ratio: "4:5", Size: "895x1120", Width: 895, Height: 1120},
	{Tier: "1k", Ratio: "5:4", Size: "1120x895", Width: 1120, Height: 895},
	{Tier: "1k", Ratio: "21:9", Size: "1493x640", Width: 1493, Height: 640},
	{Tier: "1k", Ratio: "4:1", Size: "2048x512", Width: 2048, Height: 512},
	{Tier: "1k", Ratio: "1:4", Size: "512x2048", Width: 512, Height: 2048},
	{Tier: "1k", Ratio: "8:1", Size: "2816x352", Width: 2816, Height: 352},
	{Tier: "1k", Ratio: "1:8", Size: "352x2816", Width: 352, Height: 2816},
	// 2K
	{Tier: "2k", Ratio: "1:1", Size: "2048x2048", Width: 2048, Height: 2048},
	{Tier: "2k", Ratio: "16:9", Size: "2720x1530", Width: 2720, Height: 1530},
	{Tier: "2k", Ratio: "9:16", Size: "1530x2720", Width: 1530, Height: 2720},
	{Tier: "2k", Ratio: "4:3", Size: "2336x1752", Width: 2336, Height: 1752},
	{Tier: "2k", Ratio: "3:4", Size: "1752x2336", Width: 1752, Height: 2336},
	{Tier: "2k", Ratio: "3:2", Size: "2496x1664", Width: 2496, Height: 1664},
	{Tier: "2k", Ratio: "2:3", Size: "1664x2496", Width: 1664, Height: 2496},
	{Tier: "2k", Ratio: "4:5", Size: "1817x2272", Width: 1817, Height: 2272},
	{Tier: "2k", Ratio: "5:4", Size: "2272x1817", Width: 2272, Height: 1817},
	{Tier: "2k", Ratio: "21:9", Size: "3061x1312", Width: 3061, Height: 1312},
	{Tier: "2k", Ratio: "4:1", Size: "4096x1024", Width: 4096, Height: 1024},
	{Tier: "2k", Ratio: "1:4", Size: "1024x4096", Width: 1024, Height: 4096},
	{Tier: "2k", Ratio: "8:1", Size: "5632x704", Width: 5632, Height: 704},
	{Tier: "2k", Ratio: "1:8", Size: "704x5632", Width: 704, Height: 5632},
	// 4K
	{Tier: "4k", Ratio: "1:1", Size: "4096x4096", Width: 4096, Height: 4096},
	{Tier: "4k", Ratio: "16:9", Size: "5440x3060", Width: 5440, Height: 3060},
	{Tier: "4k", Ratio: "9:16", Size: "3060x5440", Width: 3060, Height: 5440},
	{Tier: "4k", Ratio: "4:3", Size: "4672x3504", Width: 4672, Height: 3504},
	{Tier: "4k", Ratio: "3:4", Size: "3504x4672", Width: 3504, Height: 4672},
	{Tier: "4k", Ratio: "3:2", Size: "4992x3328", Width: 4992, Height: 3328},
	{Tier: "4k", Ratio: "2:3", Size: "3328x4992", Width: 3328, Height: 4992},
	{Tier: "4k", Ratio: "4:5", Size: "3634x4544", Width: 3634, Height: 4544},
	{Tier: "4k", Ratio: "5:4", Size: "4544x3634", Width: 4544, Height: 3634},
	{Tier: "4k", Ratio: "21:9", Size: "6122x2624", Width: 6122, Height: 2624},
	{Tier: "4k", Ratio: "4:1", Size: "8192x2048", Width: 8192, Height: 2048},
	{Tier: "4k", Ratio: "1:4", Size: "2048x8192", Width: 2048, Height: 8192},
	{Tier: "4k", Ratio: "8:1", Size: "11264x1408", Width: 11264, Height: 1408},
	{Tier: "4k", Ratio: "1:8", Size: "1408x11264", Width: 1408, Height: 11264},
	// 8K
	{Tier: "8k", Ratio: "1:1", Size: "8192x8192", Width: 8192, Height: 8192},
	{Tier: "8k", Ratio: "16:9", Size: "10880x6120", Width: 10880, Height: 6120},
	{Tier: "8k", Ratio: "9:16", Size: "6120x10880", Width: 6120, Height: 10880},
	{Tier: "8k", Ratio: "4:3", Size: "9344x7008", Width: 9344, Height: 7008},
	{Tier: "8k", Ratio: "3:4", Size: "7008x9344", Width: 7008, Height: 9344},
	{Tier: "8k", Ratio: "3:2", Size: "9984x6656", Width: 9984, Height: 6656},
	{Tier: "8k", Ratio: "2:3", Size: "6656x9984", Width: 6656, Height: 9984},
	{Tier: "8k", Ratio: "4:5", Size: "7268x9088", Width: 7268, Height: 9088},
	{Tier: "8k", Ratio: "5:4", Size: "9088x7268", Width: 9088, Height: 7268},
	{Tier: "8k", Ratio: "21:9", Size: "12244x5248", Width: 12244, Height: 5248},
	{Tier: "8k", Ratio: "4:1", Size: "16384x4096", Width: 16384, Height: 4096},
	{Tier: "8k", Ratio: "1:4", Size: "4096x16384", Width: 4096, Height: 16384},
	{Tier: "8k", Ratio: "8:1", Size: "22528x2816", Width: 22528, Height: 2816},
	{Tier: "8k", Ratio: "1:8", Size: "2816x22528", Width: 2816, Height: 22528},
}

func NanoBanana3SizePresets() []ImageSizePreset {
	out := make([]ImageSizePreset, len(nanoBanana3SizePresets))
	copy(out, nanoBanana3SizePresets)
	return out
}

func NanoBanana3SupportedAspectRatios() []string {
	out := make([]string, len(nanoBanana3AspectRatios))
	copy(out, nanoBanana3AspectRatios)
	return out
}

type NanoBanana3Selection struct {
	Tier           string // "1K", "2K", "4K", "8K"
	AspectRatio    string // "" (omit / auto) or "1:1".."1:8"
	Background     string // "", "auto", "opaque", "transparent"
	OutputFormat   string // "", "png", "jpeg", "svg"
	SVGLayering    bool
	ThinkingLevel  string // "", "minimal", "medium", "high"
	ResponseFormat string // "", "url"
	ReferenceCount int
}

// MaxOutputs returns the maximum number of output items the provider emits for
// this request. Normal generation emits 1 image; svg_layering emits 2 files
// (the layered SVG plus a flattened PNG preview) and bills 2 output units.
func (s NanoBanana3Selection) MaxOutputs() int {
	if s.SVGLayering {
		return NanoBanana3SVGLayeringMaxOutputs
	}
	return NanoBanana3MaxOutputs
}

// NanoBanana3TierForRequest maps a requested (size, quality) pair using the exact
// same rules as NormalizeNanoBanana3Image. Invalid or conflicting pairs return "".
func NanoBanana3TierForRequest(sizeRaw, qualityRaw string) string {
	tier, _, err := normalizeNanoBanana3TierAndRatio(sizeRaw, qualityRaw, "", "")
	if err != nil {
		return ""
	}
	return tier
}

// NormalizeNanoBanana3Image validates and normalizes a nano-banana-3 image
// request before price reservation and again before Tencent VOD GG 4.0 submission.
func (r *ImageRequest) NormalizeNanoBanana3Image() (NanoBanana3Selection, error) {
	var s NanoBanana3Selection
	if r == nil || !constant.IsNanoBanana3Model(r.Model) {
		return s, errors.New("unsupported Nano Banana 3 image model")
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return s, types.NewInvalidParameterError("prompt", "prompt is required")
	}
	if r.N != nil && *r.N != NanoBanana3MaxOutputs {
		return s, types.NewInvalidParameterError("n", "nano-banana-3 generates 1 image per request; omit n or set n=1")
	}
	if r.Stream != nil && *r.Stream {
		return s, types.NewInvalidParameterError("stream", "nano-banana-3 does not support streaming")
	}
	if len(r.Mask) > 0 && string(r.Mask) != "null" || len(r.MaskImageURL) > 0 && string(r.MaskImageURL) != "null" {
		return s, types.NewInvalidParameterError("mask", "nano-banana-3 does not support mask editing")
	}
	if len(r.Style) > 0 && string(r.Style) != "null" ||
		len(r.OutputCompression) > 0 && string(r.OutputCompression) != "null" ||
		len(r.PartialImages) > 0 && string(r.PartialImages) != "null" ||
		len(r.Moderation) > 0 && string(r.Moderation) != "null" ||
		len(r.ExtraFields) > 0 ||
		len(r.InputFidelity) > 0 && string(r.InputFidelity) != "null" ||
		r.LogoAdd != nil || r.Watermark != nil ||
		len(r.Complexity) > 0 && string(r.Complexity) != "null" ||
		len(r.FrameCount) > 0 && string(r.FrameCount) != "null" ||
		len(r.FrameDurationMs) > 0 && string(r.FrameDurationMs) != "null" ||
		len(r.SVG) > 0 && string(r.SVG) != "null" ||
		(r.LayerDecomposition != nil && *r.LayerDecomposition) ||
		r.LayerDecompositionOptions != nil ||
		strings.TrimSpace(r.SequentialImageGeneration) != "" && !strings.EqualFold(strings.TrimSpace(r.SequentialImageGeneration), "disabled") ||
		r.SequentialImageGenerationOptions != nil ||
		r.OptimizePromptOptions != nil {
		return s, types.NewInvalidParameterError("parameters", "unsupported nano-banana-3 parameter")
	}

	var extraRes, extraRatio, extraThinking, extraTask string
	for key, raw := range r.Extra {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		switch key {
		case "resolution":
			var val string
			if common.Unmarshal(raw, &val) != nil {
				return s, types.NewInvalidParameterError("resolution", "resolution must be a string")
			}
			extraRes = strings.TrimSpace(val)
		case "aspect_ratio":
			var val string
			if common.Unmarshal(raw, &val) != nil {
				return s, types.NewInvalidParameterError("aspect_ratio", "aspect_ratio must be a string")
			}
			extraRatio = strings.TrimSpace(val)
		case "thinking_level":
			var val string
			if common.Unmarshal(raw, &val) != nil {
				return s, types.NewInvalidParameterError("thinking_level", "thinking_level must be a string")
			}
			extraThinking = strings.ToLower(strings.TrimSpace(val))
		case "task":
			var val string
			if common.Unmarshal(raw, &val) != nil {
				return s, types.NewInvalidParameterError("task", "task must be a string")
			}
			extraTask = strings.ToLower(strings.TrimSpace(val))
		default:
			return s, types.NewInvalidParameterError(key, fmt.Sprintf("unsupported nano-banana-3 parameter %s", key))
		}
	}

	tier, ratio, err := normalizeNanoBanana3TierAndRatio(r.Size, r.Quality, extraRes, extraRatio)
	if err != nil {
		return s, err
	}
	s.Tier = tier
	s.AspectRatio = ratio

	respFormat := strings.ToLower(strings.TrimSpace(r.ResponseFormat))
	if respFormat != "" && respFormat != "url" {
		return s, types.NewInvalidParameterError("response_format", "nano-banana-3 returns URLs; response_format must be url")
	}
	s.ResponseFormat = respFormat

	if len(r.OutputFormat) > 0 && string(r.OutputFormat) != "null" {
		var format string
		if common.Unmarshal(r.OutputFormat, &format) != nil {
			return s, types.NewInvalidParameterError("output_format", "output_format must be a string")
		}
		format = strings.ToLower(strings.TrimSpace(format))
		if format != "" && format != "png" && format != "jpeg" && format != "svg" {
			return s, types.NewInvalidParameterError("output_format", "nano-banana-3 output_format must be png, jpeg, or svg")
		}
		s.OutputFormat = format
	}

	switch extraTask {
	case "":
	case "svg_layering":
		if s.OutputFormat == "jpeg" {
			return s, types.NewInvalidParameterError("output_format", "svg_layering cannot be combined with output_format jpeg")
		}
		s.SVGLayering = true
		s.OutputFormat = "svg"
	default:
		return s, types.NewInvalidParameterError("task", "nano-banana-3 task only supports svg_layering")
	}
	if s.OutputFormat == "svg" {
		s.SVGLayering = true
	}

	if len(r.Background) > 0 && string(r.Background) != "null" {
		var bg string
		if common.Unmarshal(r.Background, &bg) != nil {
			return s, types.NewInvalidParameterError("background", "background must be a string")
		}
		bg = strings.ToLower(strings.TrimSpace(bg))
		switch bg {
		case "", "auto", "opaque", "transparent":
			s.Background = bg
		default:
			return s, types.NewInvalidParameterError("background", "background must be auto, opaque, or transparent")
		}
		if bg == "transparent" {
			if s.OutputFormat == "jpeg" || s.SVGLayering {
				return s, types.NewInvalidParameterError("output_format", "transparent background requires output_format png")
			}
			s.OutputFormat = "png"
		}
	}

	switch extraThinking {
	case "":
	case "minimal", "medium", "high":
		s.ThinkingLevel = extraThinking
	default:
		return s, types.NewInvalidParameterError("thinking_level", "thinking_level must be minimal, medium, or high")
	}

	refCount, err := countNanoBanana3References(r)
	if err != nil {
		return s, err
	}
	if refCount > NanoBanana3MaxReferences {
		return s, types.NewInvalidParameterError("image", fmt.Sprintf("nano-banana-3 supports at most %d reference images (got %d)", NanoBanana3MaxReferences, refCount))
	}
	s.ReferenceCount = refCount
	return s, nil
}

// Reuse ImageReferenceURLs so billing and Tencent VOD conversion parse the
// exact same reference inputs and reject malformed/empty entries identically.
func countNanoBanana3References(r *ImageRequest) (int, error) {
	total := 0
	for _, raw := range []json.RawMessage{r.Image, r.Images, r.ReferenceImages, r.RefAssets} {
		refs, err := ImageReferenceURLs(raw)
		if err != nil {
			return 0, types.NewInvalidParameterError("image", err.Error())
		}
		total += len(refs)
	}
	return total, nil
}

func normalizeNanoBanana3TierAndRatio(sizeRaw, qualityRaw, extraRes, extraRatio string) (tier, ratio string, err error) {
	size := strings.TrimSpace(strings.ReplaceAll(sizeRaw, "×", "x"))
	quality := strings.ToLower(strings.TrimSpace(qualityRaw))
	resOpt := strings.ToLower(strings.TrimSpace(extraRes))
	ratioOpt := strings.ToLower(strings.TrimSpace(extraRatio))

	if resOpt != "" && resOpt != "auto" {
		t, ok := parseNanoBanana3Tier(resOpt)
		if !ok {
			return "", "", types.NewInvalidParameterError("resolution", "nano-banana-3 resolution must be 1K, 2K, 4K, or 8K")
		}
		tier = t
	}
	if quality != "" && quality != "auto" && quality != "standard" {
		t, ok := parseNanoBanana3Tier(quality)
		if !ok {
			return "", "", types.NewInvalidParameterError("quality", "nano-banana-3 quality must be standard, auto, 1K, 2K, 4K, or 8K")
		}
		if tier != "" && tier != t {
			return "", "", types.NewInvalidParameterError("quality", "quality conflicts with resolution tier")
		}
		tier = t
	}

	if ratioOpt != "" && ratioOpt != "auto" {
		if !isValidNanoBanana3AspectRatio(ratioOpt) {
			return "", "", types.NewInvalidParameterError("aspect_ratio", "unsupported nano-banana-3 aspect_ratio")
		}
		ratio = ratioOpt
	}

	if size != "" && !strings.EqualFold(size, "auto") {
		if t, ok := parseNanoBanana3Tier(size); ok {
			if tier != "" && tier != t {
				return "", "", types.NewInvalidParameterError("size", "size tier conflicts with resolution/quality")
			}
			tier = t
		} else if isValidNanoBanana3AspectRatio(strings.ToLower(size)) {
			rVal := strings.ToLower(size)
			if ratio != "" && ratio != rVal {
				return "", "", types.NewInvalidParameterError("size", "size aspect ratio conflicts with aspect_ratio")
			}
			ratio = rVal
		} else if preset, ok := lookupNanoBanana3Preset(size); ok {
			t := strings.ToUpper(preset.Tier)
			if tier != "" && tier != t {
				return "", "", types.NewInvalidParameterError("size", "pixel size tier conflicts with resolution/quality")
			}
			if ratio != "" && ratio != preset.Ratio {
				return "", "", types.NewInvalidParameterError("size", "pixel size ratio conflicts with aspect_ratio")
			}
			tier = t
			ratio = preset.Ratio
		} else {
			return "", "", types.NewInvalidParameterError("size", "nano-banana-3 size must be 1K, 2K, 4K, 8K, a supported aspect ratio, or one of the 56 preset pixel dimensions")
		}
	}

	if tier == "" {
		tier = "1K"
	}
	return tier, ratio, nil
}

func parseNanoBanana3Tier(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "1K":
		return "1K", true
	case "2K":
		return "2K", true
	case "4K":
		return "4K", true
	case "8K":
		return "8K", true
	default:
		return "", false
	}
}

func isValidNanoBanana3AspectRatio(v string) bool {
	for _, allowed := range nanoBanana3AspectRatios {
		if v == allowed {
			return true
		}
	}
	return false
}

func lookupNanoBanana3Preset(size string) (ImageSizePreset, bool) {
	normalized := strings.ToLower(strings.TrimSpace(size))
	for _, preset := range nanoBanana3SizePresets {
		if preset.Size == normalized {
			return preset, true
		}
	}
	return ImageSizePreset{}, false
}
