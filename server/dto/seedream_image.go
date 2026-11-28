package dto

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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

type SeedreamSelection struct {
	Family     string
	Images     []string
	MaxOutputs int
	Layers     bool
	Tier       string
}

// NormalizeSeedream validates before reservation and again before dispatch.
// Ark uses one JSON generations endpoint for text, references and editing.
func (r *ImageRequest) NormalizeSeedream() (s SeedreamSelection, err error) {
	s.Family = SeedreamFamily(r.Model)
	if s.Family == "" {
		return s, errors.New("unsupported BytePlus Seedream model")
	}
	for _, raw := range [][]byte{r.Image, r.Images, r.ReferenceImages, r.RefAssets} {
		if len(raw) == 0 {
			continue
		}
		refs, e := ImageReferenceURLs(raw)
		if e != nil {
			return s, e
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
		return s, fmt.Errorf("this Seedream model supports at most %d reference images", maxRefs)
	}
	if len(r.Mask) > 0 || len(r.MaskImageURL) > 0 {
		return s, errors.New("Seedream uses prompt coordinates or marked reference images for editing; mask is not supported")
	}
	if s.Layers && (!modern || len(s.Images) != 1) {
		return s, errors.New("layer decomposition requires Seedream 5.5, Pro, or Flash and exactly one image")
	}
	if r.LayerDecompositionOptions != nil {
		if !s.Layers || s.Family != "5.5" {
			return s, errors.New("layer_decomposition_options requires Seedream 5.5 with layer_decomposition=true")
		}
		if r.LayerDecompositionOptions.MaxImages != nil {
			n := *r.LayerDecompositionOptions.MaxImages
			if n < 2 || n > 100 {
				return s, errors.New("layer_decomposition_options.max_images must be between 2 and 100")
			}
		}
	}
	if r.SafetyIdentifier != nil {
		if !modern {
			return s, errors.New("safety_identifier is not supported by this Seedream model")
		}
		id := *r.SafetyIdentifier
		if len(id) < 1 || len(id) > 64 {
			return s, errors.New("safety_identifier must be a 1-64 character ASCII string")
		}
		for i := 0; i < len(id); i++ {
			if id[i] < 0x20 || id[i] > 0x7e {
				return s, errors.New("safety_identifier must be a 1-64 character ASCII string")
			}
		}
	}
	if strings.TrimSpace(r.Prompt) == "" && !s.Layers {
		return s, errors.New("prompt is required")
	}
	if r.Quality != "" && r.Quality != "standard" {
		return s, errors.New("Seedream does not accept quality; use size and optimize_prompt_options")
	}
	if r.ResponseFormat != "" && r.ResponseFormat != "url" && r.ResponseFormat != "b64_json" {
		return s, errors.New("response_format must be url or b64_json")
	}
	if r.OptimizePromptOptions != nil {
		mode := r.OptimizePromptOptions.Mode
		if mode != "standard" && mode != "fast" {
			return s, errors.New("prompt optimization mode must be standard or fast")
		}
		if mode == "fast" && s.Family != "pro" && s.Family != "4.0" {
			return s, errors.New("fast prompt optimization is not supported by this model")
		}
	}
	output := ""
	if len(r.OutputFormat) > 0 && common.Unmarshal(r.OutputFormat, &output) != nil {
		return s, errors.New("output_format must be a string")
	}
	if output != "" && output != "png" && output != "jpeg" {
		return s, errors.New("output_format must be png or jpeg")
	}
	if output != "" && !modern && s.Family != "lite" {
		return s, errors.New("output_format is not supported by this Seedream model")
	}
	background := ""
	if len(r.Background) > 0 && common.Unmarshal(r.Background, &background) != nil {
		return s, errors.New("background must be a string")
	}
	if background != "" {
		if !modern || s.Layers {
			return s, errors.New("background is not supported for this Seedream operation")
		}
		if s.Family == "5.5" {
			if background != "auto" && background != "transparent" && background != "opaque" {
				return s, errors.New("background is not supported for this Seedream operation")
			}
			if background == "transparent" && output == "jpeg" {
				return s, errors.New("transparent background requires PNG output")
			}
		} else {
			if background != "transparent" && background != "opaque" {
				return s, errors.New("background is not supported for this Seedream operation")
			}
			if background == "transparent" && (len(s.Images) != 1 || output == "jpeg") {
				return s, errors.New("transparent background requires one alpha-channel source image and PNG output")
			}
		}
	}
	if modern && ((r.Stream != nil && *r.Stream) || r.SequentialImageGeneration != "" || r.SequentialImageGenerationOptions != nil) {
		return s, errors.New("Seedream 5.5, Pro, and Flash do not support streaming or sequential generation")
	}
	if r.SequentialImageGeneration != "" && r.SequentialImageGeneration != "auto" && r.SequentialImageGeneration != "disabled" {
		return s, errors.New("sequential_image_generation must be auto or disabled")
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
				return s, errors.New("max_images must be between 1 and 15")
			}
			if n < s.MaxOutputs {
				s.MaxOutputs = n
			}
		}
	} else if r.SequentialImageGenerationOptions != nil {
		return s, errors.New("sequential options require sequential_image_generation=auto")
	}
	if r.N != nil && *r.N != 1 {
		return s, errors.New("Seedream uses sequential_image_generation_options.max_images instead of n")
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
		if len(parts) != 2 || s.Layers {
			return s, errors.New("size is not supported by this Seedream model")
		}
		w, e1 := strconv.Atoi(parts[0])
		h, e2 := strconv.Atoi(parts[1])
		minArea, maxArea := int64(3686400), int64(16777216)
		if modern || s.Family == "4.0" {
			minArea = 921600
		}
		if modern {
			maxArea = 4624220
		}
		if e1 != nil || e2 != nil || w < 1 || h < 1 || w > 65536 || h > 65536 || int64(w)*int64(h) < minArea || int64(w)*int64(h) > maxArea || float64(w)/float64(h) < 1.0/16 || float64(w)/float64(h) > 16 {
			return s, errors.New("size exceeds Seedream pixel or aspect-ratio limits")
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
