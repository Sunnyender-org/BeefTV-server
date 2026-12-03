package dto

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

// These public names opt into exact quality/resolution pricing. Existing GPT
// image aliases retain their existing pricing and provider contracts.
func TencentImageFamily(model string) string {
	return constant.TencentImageFamily(model)
}

func TencentImageQualities(model string) []string {
	return constant.TencentImageQualities(model)
}

// TencentImageSupportsAdaptiveSize reports whether a Tencent-backed image model
// has been empirically verified to support adaptive `size: "auto"` at 1K.
func TencentImageSupportsAdaptiveSize(model string) bool {
	family := TencentImageFamily(model)
	if family == "" {
		family = TencentImageFamily(constant.TencentImageFallbackModel(model))
	}
	return strings.HasPrefix(family, "image2.5_") || strings.HasPrefix(family, "image2.6_")
}

// TencentUpstreamSupportsAdaptiveSize reports whether an upstream Tencent route
// has been empirically verified to support adaptive `size: "auto"` at the priced tier.
func TencentUpstreamSupportsAdaptiveSize(upstream string) bool {
	upstream = strings.TrimSpace(upstream)
	if strings.EqualFold(upstream, "hy-image-v3") {
		return true
	}
	parts := strings.Split(upstream, "/")
	if (len(parts) != 3 && len(parts) != 4) || parts[0] != "vod" || parts[1] != "OG" {
		return false
	}
	version := parts[2]
	if !strings.HasPrefix(version, "image2.5_") && !strings.HasPrefix(version, "image2.6_") {
		return false
	}
	return len(parts) == 3 || strings.EqualFold(parts[3], "1K")
}

// TencentUpstreamRejectsAdaptiveSize reports whether a Tencent image upstream
// explicitly disallows `size: "auto"` (unprobed TokenHub OG / image2, fixed
// 2K/4K VOD OG, or Midjourney). Non-Tencent upstreams return false so operator
// ImageRoutes for other providers preserve their explicit allowlists.
func TencentUpstreamRejectsAdaptiveSize(upstream string) bool {
	upstream = strings.TrimSpace(upstream)
	if strings.HasPrefix(upstream, "vod/OG/") || strings.HasPrefix(upstream, "custom-model-og-") || strings.HasPrefix(upstream, "vod/MJ/") {
		return !TencentUpstreamSupportsAdaptiveSize(upstream)
	}
	return false
}

// NormalizeTencentImage fixes the selected tier before pricing and dispatch.
// It does not choose a provider or alter requests for other public models.
func (r *ImageRequest) NormalizeTencentImage() (tier string, references int, err error) {
	return r.NormalizeTencentImageAs(r.Model)
}

// NormalizeTencentImageAs validates a Tencent-backed image selection while
// keeping caller-facing error messages scoped to the public model name so
// internal fallback aliases never leak into 400 responses.
func (r *ImageRequest) NormalizeTencentImageAs(publicModel string) (tier string, references int, err error) {
	if TencentImageFamily(r.Model) == "" {
		return "", 0, nil
	}
	displayModel := strings.TrimSpace(publicModel)
	if displayModel == "" {
		displayModel = r.Model
	}
	r.Quality = strings.ToLower(strings.TrimSpace(r.Quality))
	if r.Quality == "" {
		r.Quality = "medium"
	}
	valid := false
	for _, quality := range TencentImageQualities(r.Model) {
		valid = valid || r.Quality == quality
	}
	if !valid {
		return "", 0, types.NewInvalidParameterError("quality", fmt.Sprintf("quality %q is not supported by %s; use one of: %s", r.Quality, displayModel, strings.Join(TencentImageQualities(r.Model), ", ")))
	}
	if r.N != nil && (*r.N < 1 || *r.N > 8) {
		return "", 0, types.NewInvalidParameterError("n", fmt.Sprintf("%s requires n between 1 and 8", displayModel))
	}
	r.Size = strings.ToLower(strings.TrimSpace(r.Size))
	switch r.Size {
	case "", "1k":
		r.Size = "1024x1024"
	case "2k":
		r.Size = "2048x2048"
	case "4k":
		r.Size = "2880x2880"
	case "auto":
		if !TencentImageSupportsAdaptiveSize(r.Model) {
			return "", 0, types.NewInvalidParameterError("size", "size must be 1K, 2K, 4K or explicit widthxheight; auto size is not priced for this model")
		}
		tier = "1K"
	}
	if tier == "" {
		tier, err = TencentImageResolution(r.Size)
		if err != nil {
			return "", 0, types.NewInvalidParameterError("size", err.Error())
		}
	}
	for _, raw := range []json.RawMessage{r.Image, r.Images, r.ReferenceImages, r.RefAssets} {
		refs, parseErr := ImageReferenceURLs(raw)
		if parseErr != nil {
			return "", 0, types.NewInvalidParameterError("image", parseErr.Error())
		}
		references += len(refs)
	}
	if references > 16 {
		return "", 0, types.NewInvalidParameterError("image", fmt.Sprintf("%s supports at most 16 reference images (got %d)", displayModel, references))
	}
	mask, maskErr := ImageReferenceURLs(r.Mask)
	if maskErr != nil {
		return "", 0, types.NewInvalidParameterError("mask", maskErr.Error())
	}
	aliasMask, maskErr := ImageReferenceURLs(r.MaskImageURL)
	if maskErr != nil {
		return "", 0, types.NewInvalidParameterError("mask", maskErr.Error())
	}
	if len(mask)+len(aliasMask) > 1 || (len(mask)+len(aliasMask) > 0 && references == 0) {
		return "", 0, types.NewInvalidParameterError("mask", "mask requires at least 1 reference image and accepts at most 1 mask image")
	}
	// A mask is another supplied input image, priced explicitly as an input.
	references += len(mask) + len(aliasMask)
	return tier, references, nil
}

var tencentOGImageSizePresets = []ImageSizePreset{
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
	// Tencent OG caps sides at 3840 and bills 4K strictly when min(w,h) > 2048,
	// so 21:9 and 9:21 cannot form a 4K preset within 3840.
	{Tier: "4k", Ratio: "1:1", Size: "2880x2880", Width: 2880, Height: 2880},
	{Tier: "4k", Ratio: "16:9", Size: "3840x2160", Width: 3840, Height: 2160},
	{Tier: "4k", Ratio: "9:16", Size: "2160x3840", Width: 2160, Height: 3840},
	{Tier: "4k", Ratio: "4:3", Size: "3200x2400", Width: 3200, Height: 2400},
	{Tier: "4k", Ratio: "3:4", Size: "2400x3200", Width: 2400, Height: 3200},
	{Tier: "4k", Ratio: "3:2", Size: "3456x2304", Width: 3456, Height: 2304},
	{Tier: "4k", Ratio: "2:3", Size: "2304x3456", Width: 2304, Height: 3456},
	{Tier: "4k", Ratio: "4:5", Size: "2560x3200", Width: 2560, Height: 3200},
	{Tier: "4k", Ratio: "5:4", Size: "3200x2560", Width: 3200, Height: 2560},
}

func TencentOGImageSizePresets(tier string) []ImageSizePreset {
	normalized := strings.ToLower(strings.TrimSpace(tier))
	if normalized == "" {
		return append([]ImageSizePreset(nil), tencentOGImageSizePresets...)
	}
	out := make([]ImageSizePreset, 0, 11)
	for _, preset := range tencentOGImageSizePresets {
		if preset.Tier == normalized {
			out = append(out, preset)
		}
	}
	return out
}

var hunyuanImageV3SizePresets = []ImageSizePreset{
	{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024},
	{Tier: "1k", Ratio: "16:9", Size: "1280x720", Width: 1280, Height: 720},
	{Tier: "1k", Ratio: "9:16", Size: "720x1280", Width: 720, Height: 1280},
	{Tier: "1k", Ratio: "4:3", Size: "1024x768", Width: 1024, Height: 768},
	{Tier: "1k", Ratio: "3:4", Size: "768x1024", Width: 768, Height: 1024},
	{Tier: "1k", Ratio: "3:2", Size: "1152x768", Width: 1152, Height: 768},
	{Tier: "1k", Ratio: "2:3", Size: "768x1152", Width: 768, Height: 1152},
	{Tier: "1k", Ratio: "21:9", Size: "1344x576", Width: 1344, Height: 576},
	{Tier: "1k", Ratio: "9:21", Size: "576x1344", Width: 576, Height: 1344},
}

const (
	// HunyuanImageV3MinPixels and HunyuanImageV3MaxPixels define the inclusive
	// total-pixel bounds accepted for custom WxH sizes on hy-image-v3 (sides
	// 512..2048, total area <= 1024x1024).
	HunyuanImageV3MinPixels int64 = 512 * 512
	HunyuanImageV3MaxPixels int64 = 1024 * 1024
)

func HunyuanImageV3SizePresets() []ImageSizePreset {
	return append([]ImageSizePreset(nil), hunyuanImageV3SizePresets...)
}

// Tencent VOD AIGC image billing classifies OG resolution tiers by short side
// with an OG-specific 1K ceiling of 1088px (<=1088 -> 1K, <=2048 -> 2K, >2048 -> 4K).
func TencentImagePixelTier(w, h int) string {
	shortSide := min(w, h)
	if shortSide <= 1088 {
		return "1K"
	}
	if shortSide <= 2048 {
		return "2K"
	}
	return "4K"
}

const (
	TencentOGImageMinPixels int64 = 655360
	TencentOGImageMaxPixels int64 = 8294400
)

func TencentImageResolution(size string) (string, error) {
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return "", errors.New("size must be 1K, 2K, 4K or explicit widthxheight; auto size is not priced")
	}
	w, e1 := strconv.Atoi(parts[0])
	h, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil || w <= 0 || h <= 0 || w > 3840 || h > 3840 || w%16 != 0 || h%16 != 0 || w > 3*h || h > 3*w || int64(w)*int64(h) < TencentOGImageMinPixels || int64(w)*int64(h) > TencentOGImageMaxPixels {
		return "", errors.New("size must use multiples of 16, sides <=3840, aspect ratio <=3:1 and 655360..8294400 pixels")
	}
	return TencentImagePixelTier(w, h), nil
}

// ImageReferenceURLs accepts the image endpoint's supported URL/data-URL forms.
// Pricing and Tencent conversion must count the same ordered input list.
func ImageReferenceURLs(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var values any
	if err := common.Unmarshal(raw, &values); err != nil {
		return nil, errors.New("invalid image reference")
	}
	list, ok := values.([]any)
	if !ok {
		list = []any{values}
	}
	refs := make([]string, 0, len(list))
	for _, item := range list {
		var source string
		switch v := item.(type) {
		case string:
			source = v
		case map[string]any:
			source, _ = v["image_url"].(string)
			if source == "" {
				source, _ = v["url"].(string)
			}
			if nested, ok := v["image_url"].(map[string]any); ok {
				source, _ = nested["url"].(string)
			}
		}
		if strings.TrimSpace(source) == "" {
			return nil, fmt.Errorf("image reference must contain a URL or base64 image")
		}
		refs = append(refs, source)
	}
	return refs, nil
}
