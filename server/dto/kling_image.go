package dto

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

const (
	KlingImageMaxReferences        = 10
	KlingLongImageMaxEcommerceRefs = 3
	KlingImageMaxSingleN           = 9
	KlingImageMinSeriesN           = 2
	KlingImageDefaultSeriesN       = 4
	KlingImageMaxSeriesN           = 10
	KlingImageMaxPromptRune        = 21000
	KlingLongImageMaxPromptRune    = 71000
)

var (
	klingAssetIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	klingRefIDRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

type KlingElementRef struct {
	ElementID string
	ID        string
}

var klingImageAspectRatios = []string{"auto", "1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "21:9"}

var klingImageAspectRatioValues = []struct {
	name  string
	ratio float64
}{
	{"1:1", 1.0},
	{"16:9", 16.0 / 9.0},
	{"9:16", 9.0 / 16.0},
	{"4:3", 4.0 / 3.0},
	{"3:4", 3.0 / 4.0},
	{"3:2", 3.0 / 2.0},
	{"2:3", 2.0 / 3.0},
	{"21:9", 21.0 / 9.0},
}

type KlingImageSelection struct {
	IsLongImage       bool
	PriceQuality      string // "standard" or "webpage" / "ecommerce_short" / "ecommerce_medium" / "ecommerce_long"
	Skill             string // "ecommerce" or "webpage" (long-image only)
	Length            string // "short", "medium", "long" (long-image ecommerce only)
	Tier              string // "1K", "2K", "4K", "8K"
	Resolution        string // "1k", "2k", "4k", "8k"
	AspectRatio       string // "auto", "16:9", ...
	ResultType        string // "single" or "series"
	MaxOutputs        int    // 1..9 (single), 2..10 (series), or 1 (long-image)
	Images            []string
	StyleReferImage   string
	SubjectReferImage string
	Elements          []KlingElementRef
	Watermark         bool
	ResponseFormat    string // "", "url", "b64_json"
}

func (s KlingImageSelection) TotalReferenceCount() int {
	if s.IsLongImage {
		total := len(s.Images)
		if s.StyleReferImage != "" {
			total++
		}
		if s.SubjectReferImage != "" {
			total++
		}
		return total
	}
	return len(s.Images) + len(s.Elements)
}

func ValidateKlingWeightedPrompt(prompt string, asciiLimit, nonASCIILimit float64) bool {
	var asciiCount, nonASCIICount int
	for _, r := range prompt {
		if r <= unicode.MaxASCII {
			asciiCount++
		} else {
			nonASCIICount++
		}
	}
	return float64(asciiCount)/asciiLimit+float64(nonASCIICount)/nonASCIILimit <= 1.0
}

func KlingImageSupportedAspectRatios() []string {
	out := make([]string, len(klingImageAspectRatios))
	copy(out, klingImageAspectRatios)
	return out
}

func KlingImageSizePresets() []ImageSizePreset {
	type presetDim struct {
		tier  string
		ratio string
		w, h  int
	}
	dims := []presetDim{
		{"2K", "1:1", 2048, 2048},
		{"2K", "16:9", 2560, 1440},
		{"2K", "9:16", 1440, 2560},
		{"2K", "4:3", 2304, 1728},
		{"2K", "3:4", 1728, 2304},
		{"2K", "3:2", 2496, 1664},
		{"2K", "2:3", 1664, 2496},
		{"2K", "21:9", 3024, 1296},
		{"4K", "1:1", 4096, 4096},
		{"4K", "16:9", 5120, 2880},
		{"4K", "9:16", 2880, 5120},
		{"4K", "4:3", 4608, 3456},
		{"4K", "3:4", 3456, 4608},
		{"4K", "3:2", 4992, 3328},
		{"4K", "2:3", 3328, 4992},
		{"4K", "21:9", 6048, 2592},
		{"8K", "1:1", 8192, 8192},
		{"8K", "16:9", 7680, 4320},
		{"8K", "9:16", 4320, 7680},
		{"8K", "4:3", 7680, 5760},
		{"8K", "3:4", 5760, 7680},
		{"8K", "3:2", 7680, 5120},
		{"8K", "2:3", 5120, 7680},
		{"8K", "21:9", 8064, 3456},
	}
	presets := make([]ImageSizePreset, 0, len(dims))
	for _, d := range dims {
		presets = append(presets, ImageSizePreset{
			Tier:   d.tier,
			Ratio:  d.ratio,
			Size:   fmt.Sprintf("%dx%d", d.w, d.h),
			Width:  d.w,
			Height: d.h,
		})
	}
	return presets
}

// NormalizeKlingImage validates and normalizes a Kling Image 4.0 or
// Kling Long Image 4.0 request before price reservation and again before
// upstream submission.
func (r *ImageRequest) NormalizeKlingImage() (KlingImageSelection, error) {
	var s KlingImageSelection
	if r == nil || !constant.IsKlingV4ImageModel(r.Model) {
		return s, errors.New("unsupported Kling 4.0 image model")
	}
	prompt := strings.TrimSpace(r.Prompt)
	if prompt == "" {
		return s, types.NewInvalidParameterError("prompt", "prompt is required")
	}

	if len(r.Mask) > 0 || len(r.MaskImageURL) > 0 {
		return s, types.NewInvalidParameterError("mask", "Kling 4.0 image models do not support mask editing")
	}
	if r.LayerDecomposition != nil && *r.LayerDecomposition {
		return s, types.NewInvalidParameterError("layer_decomposition", "Kling 4.0 image models do not support layer_decomposition")
	}
	if r.LayerDecompositionOptions != nil {
		return s, types.NewInvalidParameterError("layer_decomposition_options", "Kling 4.0 image models do not support layer_decomposition_options")
	}
	if r.Stream != nil && *r.Stream {
		return s, types.NewInvalidParameterError("stream", "Kling 4.0 image models do not support streaming")
	}
	if len(r.Background) > 0 {
		var bg string
		if common.Unmarshal(r.Background, &bg) != nil || (bg != "" && bg != "auto" && bg != "opaque") {
			return s, types.NewInvalidParameterError("background", "Kling 4.0 image models do not support transparent background")
		}
	}
	if len(r.Style) > 0 || len(r.OutputCompression) > 0 || len(r.PartialImages) > 0 || len(r.Moderation) > 0 || len(r.InputFidelity) > 0 || r.LogoAdd != nil || len(r.ExtraFields) > 0 {
		return s, types.NewInvalidParameterError("options", "unsupported Kling 4.0 image parameter")
	}
	if r.ResponseFormat != "" && r.ResponseFormat != "url" && r.ResponseFormat != "b64_json" {
		return s, types.NewInvalidParameterError("response_format", "response_format must be url or b64_json")
	}
	s.ResponseFormat = r.ResponseFormat
	s.Watermark = r.Watermark != nil && *r.Watermark

	for _, raw := range [][]byte{r.Image, r.Images, r.ReferenceImages, r.RefAssets} {
		if len(raw) == 0 {
			continue
		}
		refs, err := ImageReferenceURLs(raw)
		if err != nil {
			return s, types.NewInvalidParameterError("image", err.Error())
		}
		s.Images = append(s.Images, refs...)
	}

	if constant.IsKlingLongImageModel(r.Model) {
		return r.normalizeKlingLongImage(s, prompt)
	}

	elements, err := parseKlingImageElements(r.Extra, len(s.Images))
	if err != nil {
		return s, err
	}
	s.Elements = elements
	totalRefs := len(s.Images) + len(s.Elements)
	if totalRefs > KlingImageMaxReferences {
		return s, types.NewInvalidParameterError("image", fmt.Sprintf("kling-image-4.0 supports at most %d combined reference images and elements (got %d)", KlingImageMaxReferences, totalRefs))
	}
	// Official Kling Image 4.0 weighted prompt limit:
	// 0-7 refs+elements: ascii/50000 + nonAscii/21000 <= 1
	// 8-10 refs+elements: ascii/10000 + nonAscii/4200 <= 1
	if totalRefs >= 8 {
		if !ValidateKlingWeightedPrompt(prompt, 10000, 4200) {
			return s, types.NewInvalidParameterError("prompt", "prompt exceeds kling-image-4.0 length limit for 8-10 references (10,000 ASCII or 4,200 non-ASCII characters)")
		}
	} else {
		if !ValidateKlingWeightedPrompt(prompt, 50000, 21000) {
			return s, types.NewInvalidParameterError("prompt", "prompt exceeds kling-image-4.0 length limit (50,000 ASCII or 21,000 non-ASCII characters)")
		}
	}

	extraRes, err := readKlingExtraString(r.Extra, "resolution")
	if err != nil {
		return s, types.NewInvalidParameterError("resolution", err.Error())
	}
	extraRatio, err := readKlingExtraString(r.Extra, "aspect_ratio")
	if err != nil {
		return s, types.NewInvalidParameterError("aspect_ratio", err.Error())
	}
	extraResultType, err := readKlingExtraString(r.Extra, "result_type")
	if err != nil {
		return s, types.NewInvalidParameterError("result_type", err.Error())
	}

	tier, ratio, err := normalizeKlingImageTierAndRatio(r.Size, r.Quality, extraRes, extraRatio)
	if err != nil {
		return s, err
	}
	s.PriceQuality = "standard"
	s.Tier = tier
	s.Resolution = strings.ToLower(tier)
	s.AspectRatio = ratio

	resultType := strings.ToLower(strings.TrimSpace(extraResultType))
	if resultType == "" {
		seq := strings.ToLower(strings.TrimSpace(r.SequentialImageGeneration))
		switch seq {
		case "", "disabled":
			resultType = "single"
		case "auto":
			resultType = "series"
		default:
			return s, types.NewInvalidParameterError("sequential_image_generation", "sequential_image_generation must be disabled or auto")
		}
	}
	if resultType != "single" && resultType != "series" {
		return s, types.NewInvalidParameterError("result_type", "result_type must be single or series")
	}
	s.ResultType = resultType

	if resultType == "series" {
		amount, err := resolveKlingSeriesAmount(r)
		if err != nil {
			return s, err
		}
		s.MaxOutputs = amount
	} else {
		n := 1
		if r.N != nil {
			n = int(*r.N)
		}
		if n < 1 || n > KlingImageMaxSingleN {
			return s, types.NewInvalidParameterError("n", fmt.Sprintf("kling-image-4.0 single mode n must be between 1 and %d", KlingImageMaxSingleN))
		}
		s.MaxOutputs = n
	}
	return s, nil
}

func (r *ImageRequest) normalizeKlingLongImage(s KlingImageSelection, prompt string) (KlingImageSelection, error) {
	s.IsLongImage = true
	if !ValidateKlingWeightedPrompt(prompt, 166000, 71000) {
		return s, types.NewInvalidParameterError("prompt", "prompt exceeds kling-long-image-4.0 length limit (166,000 ASCII or 71,000 non-ASCII characters)")
	}
	if r.Extra != nil {
		if raw, exists := r.Extra["elements"]; exists && len(raw) > 0 && string(raw) != "null" && string(raw) != "[]" {
			return s, types.NewInvalidParameterError("elements", "kling-long-image-4.0 does not support element library references")
		}
		if raw, exists := r.Extra["result_type"]; exists && len(raw) > 0 && string(raw) != "null" {
			return s, types.NewInvalidParameterError("result_type", "kling-long-image-4.0 always outputs a single complete long image")
		}
		if raw, exists := r.Extra["series_amount"]; exists && len(raw) > 0 && string(raw) != "null" {
			return s, types.NewInvalidParameterError("series_amount", "kling-long-image-4.0 does not support series_amount")
		}
		if raw, exists := r.Extra["aspect_ratio"]; exists && len(raw) > 0 && string(raw) != "null" {
			val, err := readKlingExtraString(r.Extra, "aspect_ratio")
			if err != nil || (val != "" && !strings.EqualFold(val, "auto")) {
				return s, types.NewInvalidParameterError("aspect_ratio", "kling-long-image-4.0 does not support aspect_ratio")
			}
		}
	}
	if seq := strings.ToLower(strings.TrimSpace(r.SequentialImageGeneration)); seq != "" && seq != "disabled" {
		return s, types.NewInvalidParameterError("sequential_image_generation", "kling-long-image-4.0 does not support sequential generation")
	}
	if r.N != nil && *r.N != 1 {
		return s, types.NewInvalidParameterError("n", "kling-long-image-4.0 always outputs exactly 1 complete long image")
	}

	extraSkill, err := readKlingExtraString(r.Extra, "skill")
	if err != nil {
		return s, types.NewInvalidParameterError("skill", err.Error())
	}
	extraLength, err := readKlingExtraString(r.Extra, "length")
	if err != nil {
		return s, types.NewInvalidParameterError("length", err.Error())
	}
	extraRes, err := readKlingExtraString(r.Extra, "resolution")
	if err != nil {
		return s, types.NewInvalidParameterError("resolution", err.Error())
	}

	skill := strings.ToLower(strings.TrimSpace(extraSkill))
	length := strings.ToLower(strings.TrimSpace(extraLength))
	quality := strings.ToLower(strings.TrimSpace(r.Quality))

	var qualitySkill, qualityLength string
	switch quality {
	case "", "auto", "standard":
	case "webpage":
		qualitySkill = "webpage"
	case "ecommerce_short":
		qualitySkill, qualityLength = "ecommerce", "short"
	case "ecommerce_medium":
		qualitySkill, qualityLength = "ecommerce", "medium"
	case "ecommerce_long":
		qualitySkill, qualityLength = "ecommerce", "long"
	default:
		return s, types.NewInvalidParameterError("quality", "kling-long-image-4.0 quality must be webpage, ecommerce_short, ecommerce_medium, or ecommerce_long")
	}
	if skill == "" {
		skill = qualitySkill
	} else if qualitySkill != "" && skill != qualitySkill {
		return s, types.NewInvalidParameterError("skill", "skill conflicts with quality")
	}
	if skill != "ecommerce" && skill != "webpage" {
		return s, types.NewInvalidParameterError("skill", "kling-long-image-4.0 requires skill=ecommerce or skill=webpage")
	}
	if length == "" {
		length = qualityLength
	} else if qualityLength != "" && length != qualityLength {
		return s, types.NewInvalidParameterError("length", "length conflicts with quality")
	}

	styleRef, err := readKlingSingleImageRef(r.Extra, "style_refer_image")
	if err != nil {
		return s, err
	}
	subjectRef, err := readKlingSingleImageRef(r.Extra, "subject_refer_image")
	if err != nil {
		return s, err
	}

	if skill == "webpage" {
		if length != "" {
			return s, types.NewInvalidParameterError("length", "kling-long-image-4.0 webpage skill does not support length")
		}
		if len(s.Images) > 0 {
			return s, types.NewInvalidParameterError("image", "kling-long-image-4.0 webpage skill does not support refer_image; use style_refer_image or subject_refer_image")
		}
		s.StyleReferImage = styleRef
		s.SubjectReferImage = subjectRef
		s.PriceQuality = "webpage"
	} else {
		if length == "" {
			length = "medium"
		}
		if length != "short" && length != "medium" && length != "long" {
			return s, types.NewInvalidParameterError("length", "kling-long-image-4.0 ecommerce length must be short, medium, or long")
		}
		if styleRef != "" || subjectRef != "" {
			return s, types.NewInvalidParameterError("style_refer_image", "kling-long-image-4.0 ecommerce skill does not support style_refer_image or subject_refer_image; use refer_image")
		}
		refCount := len(s.Images)
		if r.PriceReferenceCount != nil {
			refCount = *r.PriceReferenceCount
		}
		if refCount < 1 || refCount > KlingLongImageMaxEcommerceRefs {
			return s, types.NewInvalidParameterError("image", fmt.Sprintf("kling-long-image-4.0 ecommerce skill requires 1 to %d reference images (got %d)", KlingLongImageMaxEcommerceRefs, refCount))
		}
		s.PriceQuality = "ecommerce_" + length
	}

	tier, err := normalizeKlingLongImageTier(r.Size, extraRes)
	if err != nil {
		return s, err
	}
	s.Skill = skill
	s.Length = length
	s.Tier = tier
	s.Resolution = strings.ToLower(tier)
	s.ResultType = "single"
	s.MaxOutputs = 1
	return s, nil
}

func normalizeKlingLongImageTier(sizeRaw, extraRes string) (string, error) {
	tier := ""
	parseLongTier := func(raw string) (string, bool) {
		switch strings.ToUpper(strings.TrimSpace(raw)) {
		case "1K":
			return "1K", true
		case "2K":
			return "2K", true
		default:
			return "", false
		}
	}
	resOpt := strings.ToLower(strings.TrimSpace(extraRes))
	if resOpt != "" && resOpt != "auto" {
		t, ok := parseLongTier(resOpt)
		if !ok {
			return "", types.NewInvalidParameterError("resolution", "kling-long-image-4.0 resolution must be 1K or 2K")
		}
		tier = t
	}
	size := strings.TrimSpace(sizeRaw)
	if size != "" && !strings.EqualFold(size, "auto") {
		t, ok := parseLongTier(size)
		if !ok {
			return "", types.NewInvalidParameterError("size", "kling-long-image-4.0 size must be 1K or 2K")
		}
		if tier != "" && tier != t {
			return "", types.NewInvalidParameterError("size", "size conflicts with resolution")
		}
		tier = t
	}
	if tier == "" {
		tier = "1K"
	}
	return tier, nil
}

func readKlingSingleImageRef(extra map[string]json.RawMessage, key string) (string, error) {
	if extra == nil {
		return "", nil
	}
	raw, exists := extra[key]
	if !exists || len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	refs, err := ImageReferenceURLs(raw)
	if err != nil {
		return "", types.NewInvalidParameterError(key, err.Error())
	}
	if len(refs) > 1 {
		return "", types.NewInvalidParameterError(key, fmt.Sprintf("%s supports at most 1 image", key))
	}
	if len(refs) == 0 {
		return "", nil
	}
	return strings.TrimSpace(refs[0]), nil
}

func parseKlingImageElements(extra map[string]json.RawMessage, imageCount int) ([]KlingElementRef, error) {
	if extra == nil {
		return nil, nil
	}
	raw, exists := extra["elements"]
	if !exists || len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if err := common.Unmarshal(raw, &rawItems); err != nil {
		return nil, types.NewInvalidParameterError("elements", "elements must be an array")
	}
	if len(rawItems) == 0 {
		return nil, nil
	}
	usedIDs := make(map[string]bool, imageCount+len(rawItems))
	for i := 1; i <= imageCount; i++ {
		usedIDs[fmt.Sprintf("image_%d", i)] = true
	}
	out := make([]KlingElementRef, 0, len(rawItems))
	for i, itemRaw := range rawItems {
		var elemID, refID string
		var asStr string
		if common.Unmarshal(itemRaw, &asStr) == nil {
			elemID = strings.TrimSpace(asStr)
		} else {
			var obj map[string]json.RawMessage
			if err := common.Unmarshal(itemRaw, &obj); err != nil || obj == nil {
				return nil, types.NewInvalidParameterError("elements", fmt.Sprintf("elements[%d] must be an object with element_id", i))
			}
			elemID = parseKlingScalarID(obj["element_id"])
			if rawID, ok := obj["id"]; ok && len(rawID) > 0 && string(rawID) != "null" {
				if err := common.Unmarshal(rawID, &refID); err != nil {
					return nil, types.NewInvalidParameterError("elements", fmt.Sprintf("elements[%d].id must be a string", i))
				}
				refID = strings.TrimSpace(refID)
			}
		}
		if elemID == "" || !klingAssetIDRe.MatchString(elemID) {
			return nil, types.NewInvalidParameterError("elements", fmt.Sprintf("elements[%d].element_id is required and must be a valid element ID", i))
		}
		if refID == "" {
			refID = fmt.Sprintf("element_%d", i+1)
		}
		if !klingRefIDRe.MatchString(refID) {
			return nil, types.NewInvalidParameterError("elements", fmt.Sprintf("elements[%d].id is invalid", i))
		}
		if usedIDs[refID] {
			return nil, types.NewInvalidParameterError("elements", fmt.Sprintf("duplicate reference id %q", refID))
		}
		usedIDs[refID] = true
		out = append(out, KlingElementRef{ElementID: elemID, ID: refID})
	}
	return out, nil
}

func parseKlingScalarID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if common.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		trimmed := strings.TrimSpace(n.String())
		if trimmed != "" && !strings.ContainsAny(trimmed, ".eE-") {
			return trimmed
		}
	}
	return ""
}

func normalizeKlingImageTierAndRatio(sizeRaw, qualityRaw, extraRes, extraRatio string) (tier, ratio string, err error) {
	size := strings.TrimSpace(strings.ReplaceAll(sizeRaw, "×", "x"))
	quality := strings.ToLower(strings.TrimSpace(qualityRaw))
	resOpt := strings.ToLower(strings.TrimSpace(extraRes))
	ratioOpt := strings.ToLower(strings.TrimSpace(extraRatio))

	// Parse explicit resolution option first if supplied.
	if resOpt != "" && resOpt != "auto" {
		t, ok := parseKlingTier(resOpt)
		if !ok {
			return "", "", types.NewInvalidParameterError("resolution", "kling-image-4.0 resolution must be 2K, 4K, or 8K")
		}
		tier = t
	}
	// Parse explicit quality if not default/standard/auto.
	if quality != "" && quality != "auto" && quality != "standard" {
		t, ok := parseKlingTier(quality)
		if !ok {
			return "", "", types.NewInvalidParameterError("quality", "kling-image-4.0 quality must be standard, auto, 2K, 4K, or 8K")
		}
		if tier != "" && tier != t {
			return "", "", types.NewInvalidParameterError("quality", "quality conflicts with resolution tier")
		}
		tier = t
	}

	if ratioOpt != "" {
		if !isValidKlingImageAspectRatio(ratioOpt) {
			return "", "", types.NewInvalidParameterError("aspect_ratio", "unsupported kling-image-4.0 aspect_ratio")
		}
		ratio = ratioOpt
	}

	if size != "" && !strings.EqualFold(size, "auto") {
		if t, ok := parseKlingTier(size); ok {
			if tier != "" && tier != t {
				return "", "", types.NewInvalidParameterError("size", "size tier conflicts with resolution/quality")
			}
			tier = t
		} else if isValidKlingImageAspectRatio(strings.ToLower(size)) {
			rVal := strings.ToLower(size)
			if ratio != "" && ratio != "auto" && ratio != rVal {
				return "", "", types.NewInvalidParameterError("size", "size aspect ratio conflicts with aspect_ratio")
			}
			ratio = rVal
		} else if w, h, ok := parseKlingPixelSize(size); ok {
			t := klingTierFromPixels(w, h)
			if tier != "" && tier != t {
				return "", "", types.NewInvalidParameterError("size", "pixel size tier conflicts with resolution/quality")
			}
			tier = t
			if ratio == "" {
				ratio = nearestKlingImageAspectRatio(w, h)
			}
		} else {
			return "", "", types.NewInvalidParameterError("size", "kling-image-4.0 size must be 2K, 4K, 8K, a supported aspect ratio, or WxH pixel dimensions")
		}
	}

	if tier == "" {
		tier = "2K"
	}
	if ratio == "" {
		ratio = "auto"
	}
	return tier, ratio, nil
}

func parseKlingTier(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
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

func isValidKlingImageAspectRatio(v string) bool {
	for _, allowed := range klingImageAspectRatios {
		if v == allowed {
			return true
		}
	}
	return false
}

func parseKlingPixelSize(raw string) (int, int, bool) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(raw)), "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || w < 256 || h < 256 || w > 16384 || h > 16384 {
		return 0, 0, false
	}
	return w, h, true
}

func klingTierFromPixels(w, h int) string {
	longSide := max(w, h)
	pixels := int64(w) * int64(h)
	switch {
	case longSide <= 3072 && pixels <= 4_800_000:
		return "2K"
	case longSide <= 6144 && pixels <= 18_500_000:
		return "4K"
	default:
		return "8K"
	}
}

func nearestKlingImageAspectRatio(w, h int) string {
	target := float64(w) / float64(h)
	bestName := "auto"
	bestDiff := math.MaxFloat64
	for _, item := range klingImageAspectRatioValues {
		diff := math.Abs(item.ratio - target)
		if diff < bestDiff {
			bestDiff = diff
			bestName = item.name
		}
	}
	return bestName
}

func readKlingExtraString(extra map[string]json.RawMessage, key string) (string, error) {
	if extra == nil {
		return "", nil
	}
	raw, exists := extra[key]
	if !exists || len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var out string
	if err := common.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return strings.TrimSpace(out), nil
}

func resolveKlingSeriesAmount(r *ImageRequest) (int, error) {
	if r.Extra != nil {
		if raw, exists := r.Extra["series_amount"]; exists && len(raw) > 0 && string(raw) != "null" {
			var asInt int
			if common.Unmarshal(raw, &asInt) == nil {
				if asInt < KlingImageMinSeriesN || asInt > KlingImageMaxSeriesN {
					return 0, types.NewInvalidParameterError("series_amount", fmt.Sprintf("series_amount must be between %d and %d", KlingImageMinSeriesN, KlingImageMaxSeriesN))
				}
				return asInt, nil
			}
			var asStr string
			if common.Unmarshal(raw, &asStr) == nil {
				trimmed := strings.ToLower(strings.TrimSpace(asStr))
				if trimmed == "auto" {
					return KlingImageDefaultSeriesN, nil
				}
				if parsed, err := strconv.Atoi(trimmed); err == nil && parsed >= KlingImageMinSeriesN && parsed <= KlingImageMaxSeriesN {
					return parsed, nil
				}
			}
			return 0, types.NewInvalidParameterError("series_amount", "series_amount must be an integer between 2 and 10")
		}
	}
	if r.SequentialImageGenerationOptions != nil && r.SequentialImageGenerationOptions.MaxImages != nil {
		n := *r.SequentialImageGenerationOptions.MaxImages
		if n < KlingImageMinSeriesN || n > KlingImageMaxSeriesN {
			return 0, types.NewInvalidParameterError("sequential_image_generation_options.max_images", fmt.Sprintf("kling-image-4.0 series max_images must be between %d and %d", KlingImageMinSeriesN, KlingImageMaxSeriesN))
		}
		return n, nil
	}
	if r.N != nil {
		n := int(*r.N)
		if n <= 1 {
			return KlingImageDefaultSeriesN, nil
		}
		if n > KlingImageMaxSeriesN {
			return 0, types.NewInvalidParameterError("n", fmt.Sprintf("kling-image-4.0 series mode requires 2 to %d outputs", KlingImageMaxSeriesN))
		}
		return n, nil
	}
	return KlingImageDefaultSeriesN, nil
}
