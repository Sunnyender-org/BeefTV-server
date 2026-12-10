package dto

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

// ImageRoute is an operator-verified allowlist, not a provider capability claim.
// An empty list for a model disables that model on this channel. Missing models
// retain ordinary routing. Sizes are exact pixels so a 2K result cannot pass 4K.
type ImageRoute struct {
	UpstreamModel string   `json:"upstream_model"`
	Qualities     []string `json:"qualities"`
	Sizes         []string `json:"sizes"`
	Operations    []string `json:"operations"`
	MaxReferences int      `json:"max_references"`
	MaxOutputs    int      `json:"max_outputs"`
	Mask          bool     `json:"mask,omitempty"`
	Transparent   bool     `json:"transparent,omitempty"`
}

type ImageRouteInput struct {
	Quality, Size, Operation, Prompt string
	References, Outputs              int
	Mask, Transparent                bool
}

func (s ChannelSettings) ResolveImageRoute(model string, input ImageRouteInput) (string, bool, error) {
	routes, managed := s.ImageRoutes[model]
	if !managed {
		return "", false, nil
	}
	quality := strings.ToLower(strings.TrimSpace(input.Quality))
	if quality == "" {
		quality = "default"
	}
	size := ImageRouteSizeForModel(model, input.Size)
	for _, route := range routes {
		if route.UpstreamModel == "" || input.References < 0 || input.Outputs < 1 ||
			input.References > route.MaxReferences || input.Outputs > route.MaxOutputs ||
			(input.Mask && !route.Mask) || (input.Transparent && !route.Transparent) ||
			!slices.Contains(route.Qualities, quality) || !imageRouteAllowsRequest(route, size, input.Quality, input.Prompt) ||
			!slices.Contains(route.Operations, input.Operation) {
			continue
		}
		return route.UpstreamModel, true, nil
	}
	return "", true, errors.New("image parameters are not verified on this channel")
}

func imageRouteAllowsRequest(route ImageRoute, size, rawQuality, prompt string) bool {
	if strings.HasPrefix(route.UpstreamModel, "vod/MJ/") {
		effectivePrompt := strings.TrimSpace(prompt)
		if effectivePrompt == "" {
			effectivePrompt = "route"
		}
		selection, err := NormalizeMidjourneyV82(effectivePrompt, size, rawQuality)
		if err != nil {
			return false
		}
		ratio := selection.Ratio
		if ratio == "" {
			ratio = "1:1"
		}
		targetTier := strings.ToLower(selection.Tier)
		routeHas := func(target string) bool {
			for _, candidate := range route.Sizes {
				if MidjourneyV82CanonicalSize(candidate) == target {
					return true
				}
			}
			return false
		}
		for _, preset := range MidjourneyV82SizePresets() {
			if preset.Tier == targetTier && preset.Ratio == ratio {
				return routeHas(preset.Size) || (targetTier == "1k" && routeHas(preset.Ratio))
			}
		}
		return targetTier == "1k" && routeHas(ratio)
	}
	if strings.HasPrefix(route.UpstreamModel, "vod/GG/") {
		tier, ratio, err := normalizeNanoBanana3TierAndRatio(size, rawQuality, "", "")
		if err != nil {
			return false
		}
		targetTier := strings.ToLower(tier)
		routeHas := func(target string) bool {
			for _, candidate := range route.Sizes {
				if strings.EqualFold(strings.TrimSpace(candidate), target) {
					return true
				}
			}
			return false
		}
		if routeHas(tier) {
			return true
		}
		if ratio != "" {
			for _, preset := range NanoBanana3SizePresets() {
				if preset.Tier == targetTier && preset.Ratio == ratio {
					return routeHas(preset.Size) || (targetTier == "1k" && routeHas(preset.Ratio))
				}
			}
		}
		return false
	}
	if size == "auto" && TencentUpstreamRejectsAdaptiveSize(route.UpstreamModel) {
		return false
	}
	return slices.Contains(route.Sizes, size)
}

// ImageRouteSizeForModel avoids applying OG's 2880x2880 alias to models such as
// nano-banana-3 that use their own exact 1K/2K/4K/8K resolution presets.
func ImageRouteSizeForModel(model, size string) string {
	if constant.IsNanoBanana3Model(model) {
		trimmed := strings.TrimSpace(strings.ReplaceAll(size, "×", "x"))
		if tier, ok := parseNanoBanana3Tier(trimmed); ok {
			return tier
		}
		return strings.ToLower(trimmed)
	}
	return ImageRouteSize(size)
}

// Only explicit resolution aliases have a verified pixel meaning. Dynamic or
// omitted dimensions remain distinct from an explicitly tested 1K request.
func ImageRouteSize(size string) string {
	size = strings.ToLower(strings.TrimSpace(size))
	switch size {
	case "1k":
		return "1024x1024"
	case "2k":
		return "2048x2048"
	case "4k":
		return "2880x2880"
	}
	return size
}
