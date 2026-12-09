package dto

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

type SequentialImageGenerationOptions struct {
	MaxImages *int `json:"max_images,omitempty"`
}
type LayerDecompositionOptions struct {
	MaxImages       *int  `json:"max_images,omitempty"`
	TextRecognition *bool `json:"text_recognition,omitempty"`
}
type ImageOptimizePromptOptions struct {
	Mode string `json:"mode,omitempty"`
}

// IDs published by BytePlus. The original 5.0 ID names the Lite model in
// the live model catalog; the documented Lite ID is accepted as well.
func SeedreamFamily(model string) string {
	return constant.SeedreamFamily(model)
}

func SeedreamUpstreamFamily(model string) string {
	return constant.SeedreamUpstreamFamily(model)
}

func ResolveSeedreamFamily(originModel, upstreamModel string) string {
	return constant.ResolveSeedreamFamily(originModel, upstreamModel)
}

func SeedreamRouteFamily(originModel, upstreamModel string) (string, bool) {
	return constant.SeedreamRouteFamily(originModel, upstreamModel)
}

type SeedreamSelection struct {
	Family     string
	Images     []string
	MaxOutputs int
	Layers     bool
	Tier       string
}

// SeedreamCustomPixelLimits returns the inclusive total-pixel bounds accepted
// for custom WxH sizes on a Seedream model family.
func SeedreamCustomPixelLimits(family string) (minArea, maxArea int64) {
	minArea, maxArea = 3686400, 16777216
	modern := family == "5.5" || family == "pro" || family == "flash"
	if modern || family == "4.0" {
		minArea = 921600
	}
	if modern {
		maxArea = 4624220
	}
	return minArea, maxArea
}

func seedreamAllowedSizeText(family string) string {
	switch family {
	case "5.5", "pro", "flash":
		return "1K, 1.5K, or 2K"
	case "lite":
		return "2K, 3K, or 4K"
	case "4.0":
		return "1K, 2K, or 4K"
	default:
		return "2K or 4K"
	}
}

// NormalizeSeedream validates before reservation and again before dispatch.
// Ark uses one JSON generations endpoint for text, references and editing.
func (r *ImageRequest) NormalizeSeedream() (s SeedreamSelection, err error) {
	return r.NormalizeSeedreamForModel("")
}

// NormalizeSeedreamForModel validates the request against canonicalModel's
// Seedream family while preserving r.Model (which may already be mapped to
// a domestic Volcengine ID or an Ark endpoint ID).
func (r *ImageRequest) NormalizeSeedreamForModel(canonicalModel string) (s SeedreamSelection, err error) {
	modelForFamily := strings.TrimSpace(canonicalModel)
	if modelForFamily == "" {
		modelForFamily = r.Model
	}
	s.Family = SeedreamFamily(modelForFamily)
	if s.Family == "" {
		return s, errors.New("unsupported Seedream model")
	}
	for _, raw := range [][]byte{r.Image, r.Images, r.ReferenceImages, r.RefAssets} {
		if len(raw) == 0 {
			continue
		}
		refs, e := ImageReferenceURLs(raw)
		if e != nil {
			return s, types.NewInvalidParameterError("image", e.Error())
		}
		s.Images = append(s.Images, refs...)
	}
	s.Layers = r.LayerDecomposition != nil && *r.LayerDecomposition
	modern := s.Family == "5.5" || s.Family == "pro" || s.Family == "flash"
	maxRefs := 14
	if modern {
		maxRefs = 10
	}
	if len(s.Images) > maxRefs {
		return s, types.NewInvalidParameterError("image", fmt.Sprintf("%s supports at most %d reference images (got %d)", modelForFamily, maxRefs, len(s.Images)))
	}
	if len(r.Mask) > 0 || len(r.MaskImageURL) > 0 {
		return s, types.NewInvalidParameterError("mask", fmt.Sprintf("%s does not support mask; use prompt instructions or marked reference images instead", modelForFamily))
	}
	if s.Layers {
		if !modern {
			return s, types.NewInvalidParameterError("layer_decomposition", fmt.Sprintf("%s does not support layer_decomposition; use dola-seedream-5-5-261028, dola-seedream-5-0-pro-260628, or dola-seedream-5-0-flash-260915 (see GET /v1/models image_capabilities.controls)", modelForFamily))
		}
		if len(s.Images) != 1 {
			return s, types.NewInvalidParameterError("image", fmt.Sprintf("layer_decomposition on %s requires exactly 1 input image (got %d); pass a single image URL in image", modelForFamily, len(s.Images)))
		}
	}
	if r.LayerDecompositionOptions != nil {
		if s.Family != "5.5" {
			if modern {
				return s, types.NewInvalidParameterError("layer_decomposition_options", fmt.Sprintf("%s supports layer_decomposition=true without layer_decomposition_options (default up to 17 layers); remove layer_decomposition_options or switch to dola-seedream-5-5-261028", modelForFamily))
			}
			return s, types.NewInvalidParameterError("layer_decomposition_options", fmt.Sprintf("%s does not support layer_decomposition_options; only dola-seedream-5-5-261028 supports layer_decomposition_options with layer_decomposition=true", modelForFamily))
		}
		if !s.Layers {
			return s, types.NewInvalidParameterError("layer_decomposition_options", "layer_decomposition_options requires layer_decomposition=true; set layer_decomposition=true or remove layer_decomposition_options")
		}
		if r.LayerDecompositionOptions.MaxImages != nil {
			n := *r.LayerDecompositionOptions.MaxImages
			if n < 2 || n > 100 {
				return s, types.NewInvalidParameterError("layer_decomposition_options.max_images", "layer_decomposition_options.max_images must be between 2 and 100 (default 30)")
			}
		}
	}
	if r.SafetyIdentifier != nil {
		if !modern {
			return s, types.NewInvalidParameterError("safety_identifier", fmt.Sprintf("safety_identifier is not supported by %s; omit safety_identifier", modelForFamily))
		}
		id := *r.SafetyIdentifier
		if len(id) < 1 || len(id) > 64 {
			return s, types.NewInvalidParameterError("safety_identifier", "safety_identifier must be a 1-64 character ASCII string")
		}
		for i := 0; i < len(id); i++ {
			if id[i] < 0x20 || id[i] > 0x7e {
				return s, types.NewInvalidParameterError("safety_identifier", "safety_identifier must be a 1-64 character ASCII string")
			}
		}
	}
	if strings.TrimSpace(r.Prompt) == "" && !s.Layers {
		return s, types.NewInvalidParameterError("prompt", "prompt is required unless layer_decomposition=true")
	}
	if r.Quality != "" && r.Quality != "standard" {
		return s, types.NewInvalidParameterError("quality", fmt.Sprintf("%s does not accept quality=%q; omit quality and use size or optimize_prompt_options", modelForFamily, r.Quality))
	}
	if r.ResponseFormat != "" && r.ResponseFormat != "url" && r.ResponseFormat != "b64_json" {
		return s, types.NewInvalidParameterError("response_format", "response_format must be url or b64_json")
	}
	if r.OptimizePromptOptions != nil {
		mode := r.OptimizePromptOptions.Mode
		if mode != "standard" && mode != "fast" {
			return s, types.NewInvalidParameterError("optimize_prompt_options.mode", "optimize_prompt_options.mode must be standard or fast")
		}
		if mode == "fast" && s.Family != "pro" && s.Family != "4.0" {
			return s, types.NewInvalidParameterError("optimize_prompt_options.mode", fmt.Sprintf("optimize_prompt_options.mode=\"fast\" is not supported by %s; use \"standard\" (see GET /v1/models image_capabilities.controls)", modelForFamily))
		}
	}
	output := ""
	if len(r.OutputFormat) > 0 && common.Unmarshal(r.OutputFormat, &output) != nil {
		return s, types.NewInvalidParameterError("output_format", "output_format must be a string (\"png\" or \"jpeg\")")
	}
	if output != "" && output != "png" && output != "jpeg" {
		return s, types.NewInvalidParameterError("output_format", "output_format must be png or jpeg")
	}
	if output != "" && !modern && s.Family != "lite" {
		return s, types.NewInvalidParameterError("output_format", fmt.Sprintf("output_format is not supported by %s; omit output_format", modelForFamily))
	}
	background := ""
	if len(r.Background) > 0 && common.Unmarshal(r.Background, &background) != nil {
		return s, types.NewInvalidParameterError("background", "background must be a string")
	}
	if background != "" {
		if s.Layers {
			return s, types.NewInvalidParameterError("background", "background is not supported when layer_decomposition=true; remove background")
		}
		if !modern {
			return s, types.NewInvalidParameterError("background", fmt.Sprintf("%s does not support background; remove background", modelForFamily))
		}
		if s.Family == "5.5" {
			if background != "auto" && background != "transparent" && background != "opaque" {
				return s, types.NewInvalidParameterError("background", "background for Seedream 5.5 must be auto, transparent, or opaque")
			}
			if background == "transparent" && output == "jpeg" {
				return s, types.NewInvalidParameterError("output_format", "transparent background requires PNG output; omit output_format or set output_format=\"png\"")
			}
		} else {
			if background != "transparent" && background != "opaque" {
				return s, types.NewInvalidParameterError("background", fmt.Sprintf("background for %s must be transparent or opaque", modelForFamily))
			}
			if background == "transparent" && (len(s.Images) != 1 || output == "jpeg") {
				return s, types.NewInvalidParameterError("background", fmt.Sprintf("transparent background on %s requires 1 alpha-channel input image and PNG output", modelForFamily))
			}
		}
	}
	if modern {
		if r.Stream != nil && *r.Stream {
			return s, types.NewInvalidParameterError("stream", fmt.Sprintf("%s does not support stream=true; omit stream", modelForFamily))
		}
		if r.SequentialImageGeneration != "" || r.SequentialImageGenerationOptions != nil {
			return s, types.NewInvalidParameterError("sequential_image_generation", fmt.Sprintf("%s does not support sequential_image_generation; remove sequential_image_generation and sequential_image_generation_options", modelForFamily))
		}
	}
	if r.SequentialImageGeneration != "" && r.SequentialImageGeneration != "auto" && r.SequentialImageGeneration != "disabled" {
		return s, types.NewInvalidParameterError("sequential_image_generation", "sequential_image_generation must be auto or disabled")
	}
	s.MaxOutputs = 1
	if s.Layers {
		s.MaxOutputs = 17
		if s.Family == "5.5" {
			s.MaxOutputs = 30
			if r.LayerDecompositionOptions != nil && r.LayerDecompositionOptions.MaxImages != nil {
				s.MaxOutputs = *r.LayerDecompositionOptions.MaxImages
			}
		}
	}
	if r.SequentialImageGeneration == "auto" {
		s.MaxOutputs = 15 - len(s.Images)
		if r.SequentialImageGenerationOptions != nil && r.SequentialImageGenerationOptions.MaxImages != nil {
			n := *r.SequentialImageGenerationOptions.MaxImages
			if n < 1 || n > 15 {
				return s, types.NewInvalidParameterError("sequential_image_generation_options.max_images", "sequential_image_generation_options.max_images must be between 1 and 15")
			}
			if n < s.MaxOutputs {
				s.MaxOutputs = n
			}
		}
	} else if r.SequentialImageGenerationOptions != nil {
		return s, types.NewInvalidParameterError("sequential_image_generation_options", "sequential_image_generation_options requires sequential_image_generation=\"auto\"")
	}
	if r.N != nil && *r.N != 1 {
		if modern {
			return s, types.NewInvalidParameterError("n", fmt.Sprintf("%s only accepts n=1; omit n or set n=1", modelForFamily))
		}
		return s, types.NewInvalidParameterError("n", fmt.Sprintf("%s uses sequential_image_generation=\"auto\" and sequential_image_generation_options.max_images instead of n (omit n or set n=1)", modelForFamily))
	}
	r.Size = strings.ToUpper(strings.TrimSpace(r.Size))
	if r.Size == "" {
		r.Size = "2K"
		if s.Layers {
			r.Size = "AUTO"
		}
	}
	s.Tier = "2K"
	allowed := map[string]bool{"2K": true, "4K": true}
	if modern {
		allowed = map[string]bool{"1K": true, "1.5K": true, "2K": true}
		if s.Layers {
			allowed["AUTO"] = true
		}
	}
	if s.Family == "lite" {
		allowed["3K"] = true
	}
	if s.Family == "4.0" {
		allowed["1K"] = true
	}
	if allowed[r.Size] {
		if r.Size == "1K" || r.Size == "1.5K" {
			s.Tier = "1K"
		}
	} else {
		parts := strings.Split(strings.ToLower(r.Size), "x")
		if s.Layers {
			return s, types.NewInvalidParameterError("size", fmt.Sprintf("size %q is not supported during layer_decomposition on %s; omit size (defaults to auto) or use auto, 1K, 1.5K, or 2K (custom WxH is not allowed)", r.Size, modelForFamily))
		}
		if len(parts) != 2 {
			return s, types.NewInvalidParameterError("size", fmt.Sprintf("size %q is not supported by %s; use %s or custom WxH (see GET /v1/models image_capabilities.size)", r.Size, modelForFamily, seedreamAllowedSizeText(s.Family)))
		}
		w, e1 := strconv.Atoi(parts[0])
		h, e2 := strconv.Atoi(parts[1])
		minArea, maxArea := SeedreamCustomPixelLimits(s.Family)
		if e1 != nil || e2 != nil || w < 1 || h < 1 || w > 65536 || h > 65536 || int64(w)*int64(h) < minArea || int64(w)*int64(h) > maxArea || float64(w)/float64(h) < 1.0/16 || float64(w)/float64(h) > 16 {
			return s, types.NewInvalidParameterError("size", fmt.Sprintf("size %q exceeds %s pixel or aspect-ratio limits (aspect ratio 1:16 to 16:1)", r.Size, modelForFamily))
		}
		lowTierMax := constant.SeedreamLowTierMaxPixels(s.Family)
		if lowTierMax == 0 {
			lowTierMax = 2610000
		}
		if int64(w)*int64(h) <= lowTierMax {
			s.Tier = "1K"
		}
		r.Size = fmt.Sprintf("%dx%d", w, h)
	}
	if r.Size == "AUTO" {
		r.Size = "auto"
	}
	return s, nil
}

var seedreamImageSizePresets = []ImageSizePreset{
	{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024},
	{Tier: "1k", Ratio: "16:9", Size: "1536x864", Width: 1536, Height: 864},
	{Tier: "1k", Ratio: "9:16", Size: "864x1536", Width: 864, Height: 1536},
	{Tier: "1k", Ratio: "4:3", Size: "1280x960", Width: 1280, Height: 960},
	{Tier: "1k", Ratio: "3:4", Size: "960x1280", Width: 960, Height: 1280},
	{Tier: "1k", Ratio: "3:2", Size: "1536x1024", Width: 1536, Height: 1024},
	{Tier: "1k", Ratio: "2:3", Size: "1024x1536", Width: 1024, Height: 1536},
	{Tier: "1k", Ratio: "4:5", Size: "1024x1280", Width: 1024, Height: 1280},
	{Tier: "1k", Ratio: "5:4", Size: "1280x1024", Width: 1280, Height: 1024},
	{Tier: "1k", Ratio: "21:9", Size: "1792x768", Width: 1792, Height: 768},
	{Tier: "1k", Ratio: "9:21", Size: "768x1792", Width: 768, Height: 1792},
	{Tier: "1.5k", Ratio: "1:1", Size: "1536x1536", Width: 1536, Height: 1536},
	{Tier: "1.5k", Ratio: "16:9", Size: "2048x1152", Width: 2048, Height: 1152},
	{Tier: "1.5k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	{Tier: "1.5k", Ratio: "4:3", Size: "1792x1344", Width: 1792, Height: 1344},
	{Tier: "1.5k", Ratio: "3:4", Size: "1344x1792", Width: 1344, Height: 1792},
	{Tier: "1.5k", Ratio: "3:2", Size: "1872x1248", Width: 1872, Height: 1248},
	{Tier: "1.5k", Ratio: "2:3", Size: "1248x1872", Width: 1248, Height: 1872},
	{Tier: "1.5k", Ratio: "4:5", Size: "1344x1680", Width: 1344, Height: 1680},
	{Tier: "1.5k", Ratio: "5:4", Size: "1680x1344", Width: 1680, Height: 1344},
	{Tier: "1.5k", Ratio: "21:9", Size: "2352x1008", Width: 2352, Height: 1008},
	{Tier: "1.5k", Ratio: "9:21", Size: "1008x2352", Width: 1008, Height: 2352},
	{Tier: "2k", Ratio: "1:1", Size: "2048x2048", Width: 2048, Height: 2048},
	{Tier: "2k", Ratio: "16:9", Size: "2560x1440", Width: 2560, Height: 1440},
	{Tier: "2k", Ratio: "9:16", Size: "1440x2560", Width: 1440, Height: 2560},
	{Tier: "2k", Ratio: "4:3", Size: "2304x1728", Width: 2304, Height: 1728},
	{Tier: "2k", Ratio: "3:4", Size: "1728x2304", Width: 1728, Height: 2304},
	{Tier: "2k", Ratio: "3:2", Size: "2496x1664", Width: 2496, Height: 1664},
	{Tier: "2k", Ratio: "2:3", Size: "1664x2496", Width: 1664, Height: 2496},
	{Tier: "2k", Ratio: "4:5", Size: "1792x2240", Width: 1792, Height: 2240},
	{Tier: "2k", Ratio: "5:4", Size: "2240x1792", Width: 2240, Height: 1792},
	{Tier: "2k", Ratio: "21:9", Size: "3136x1344", Width: 3136, Height: 1344},
	{Tier: "2k", Ratio: "9:21", Size: "1344x3136", Width: 1344, Height: 3136},
	{Tier: "3k", Ratio: "1:1", Size: "3072x3072", Width: 3072, Height: 3072},
	{Tier: "3k", Ratio: "16:9", Size: "3328x1872", Width: 3328, Height: 1872},
	{Tier: "3k", Ratio: "9:16", Size: "1872x3328", Width: 1872, Height: 3328},
	{Tier: "3k", Ratio: "4:3", Size: "2880x2160", Width: 2880, Height: 2160},
	{Tier: "3k", Ratio: "3:4", Size: "2160x2880", Width: 2160, Height: 2880},
	{Tier: "3k", Ratio: "3:2", Size: "3072x2048", Width: 3072, Height: 2048},
	{Tier: "3k", Ratio: "2:3", Size: "2048x3072", Width: 2048, Height: 3072},
	{Tier: "3k", Ratio: "4:5", Size: "2240x2800", Width: 2240, Height: 2800},
	{Tier: "3k", Ratio: "5:4", Size: "2800x2240", Width: 2800, Height: 2240},
	{Tier: "3k", Ratio: "21:9", Size: "4032x1728", Width: 4032, Height: 1728},
	{Tier: "3k", Ratio: "9:21", Size: "1728x4032", Width: 1728, Height: 4032},
	{Tier: "4k", Ratio: "1:1", Size: "4096x4096", Width: 4096, Height: 4096},
	{Tier: "4k", Ratio: "16:9", Size: "3840x2160", Width: 3840, Height: 2160},
	{Tier: "4k", Ratio: "9:16", Size: "2160x3840", Width: 2160, Height: 3840},
	{Tier: "4k", Ratio: "4:3", Size: "3200x2400", Width: 3200, Height: 2400},
	{Tier: "4k", Ratio: "3:4", Size: "2400x3200", Width: 2400, Height: 3200},
	{Tier: "4k", Ratio: "3:2", Size: "3456x2304", Width: 3456, Height: 2304},
	{Tier: "4k", Ratio: "2:3", Size: "2304x3456", Width: 2304, Height: 3456},
	{Tier: "4k", Ratio: "4:5", Size: "2560x3200", Width: 2560, Height: 3200},
	{Tier: "4k", Ratio: "5:4", Size: "3200x2560", Width: 3200, Height: 2560},
	{Tier: "4k", Ratio: "21:9", Size: "5040x2160", Width: 5040, Height: 2160},
	{Tier: "4k", Ratio: "9:21", Size: "2160x5040", Width: 2160, Height: 5040},
}

func SeedreamSizePresets(family string) []ImageSizePreset {
	var tiers map[string]bool
	switch family {
	case "5.5", "pro", "flash":
		tiers = map[string]bool{"1k": true, "1.5k": true, "2k": true}
	case "lite":
		tiers = map[string]bool{"2k": true, "3k": true, "4k": true}
	case "4.0":
		tiers = map[string]bool{"1k": true, "2k": true, "4k": true}
	default:
		tiers = map[string]bool{"2k": true, "4k": true}
	}
	out := make([]ImageSizePreset, 0, len(seedreamImageSizePresets))
	for _, preset := range seedreamImageSizePresets {
		if tiers[preset.Tier] {
			out = append(out, preset)
		}
	}
	return out
}
