package dto

import "strings"

var midjourneyV82SizePresets = []ImageSizePreset{
	// 1K standard 11 ratios (aligned with Seedream / GPT Image, shown first in compact pickers).
	{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024},
	{Tier: "1k", Ratio: "16:9", Size: "1456x816", Width: 1456, Height: 816},
	{Tier: "1k", Ratio: "9:16", Size: "816x1456", Width: 816, Height: 1456},
	{Tier: "1k", Ratio: "4:3", Size: "1232x928", Width: 1232, Height: 928},
	{Tier: "1k", Ratio: "3:4", Size: "928x1232", Width: 928, Height: 1232},
	{Tier: "1k", Ratio: "3:2", Size: "1344x896", Width: 1344, Height: 896},
	{Tier: "1k", Ratio: "2:3", Size: "896x1344", Width: 896, Height: 1344},
	{Tier: "1k", Ratio: "4:5", Size: "960x1200", Width: 960, Height: 1200},
	{Tier: "1k", Ratio: "5:4", Size: "1200x960", Width: 1200, Height: 960},
	{Tier: "1k", Ratio: "21:9", Size: "1680x720", Width: 1680, Height: 720},
	{Tier: "1k", Ratio: "9:21", Size: "720x1680", Width: 720, Height: 1680},
	// 1K extended ultrawide/panorama ratios (verified exact on Tencent VOD MJ v8.2).
	{Tier: "1k", Ratio: "2:1", Size: "1536x768", Width: 1536, Height: 768},
	{Tier: "1k", Ratio: "1:2", Size: "768x1536", Width: 768, Height: 1536},
	{Tier: "1k", Ratio: "4:1", Size: "2176x544", Width: 2176, Height: 544},
	{Tier: "1k", Ratio: "1:4", Size: "544x2176", Width: 544, Height: 2176},
	{Tier: "1k", Ratio: "8:1", Size: "3072x384", Width: 3072, Height: 384},
	{Tier: "1k", Ratio: "1:8", Size: "384x3072", Width: 384, Height: 3072},
	// 2K (--hd) standard 11 ratios.
	{Tier: "2k", Ratio: "1:1", Size: "2048x2048", Width: 2048, Height: 2048},
	{Tier: "2k", Ratio: "16:9", Size: "2944x1648", Width: 2944, Height: 1648},
	{Tier: "2k", Ratio: "9:16", Size: "1648x2944", Width: 1648, Height: 2944},
	{Tier: "2k", Ratio: "4:3", Size: "2464x1856", Width: 2464, Height: 1856},
	{Tier: "2k", Ratio: "3:4", Size: "1856x2464", Width: 1856, Height: 2464},
	{Tier: "2k", Ratio: "3:2", Size: "2688x1792", Width: 2688, Height: 1792},
	{Tier: "2k", Ratio: "2:3", Size: "1792x2688", Width: 1792, Height: 2688},
	{Tier: "2k", Ratio: "4:5", Size: "1968x2464", Width: 1968, Height: 2464},
	{Tier: "2k", Ratio: "5:4", Size: "2464x1968", Width: 2464, Height: 1968},
	{Tier: "2k", Ratio: "21:9", Size: "3376x1440", Width: 3376, Height: 1440},
	{Tier: "2k", Ratio: "9:21", Size: "1440x3376", Width: 1440, Height: 3376},
	// 2K (--hd) extended ratios: 2:1 and 1:2 preserve exact ratio.
	// 4:1/1:4 clamp long edge at 4096 (~3.46:1) and 8:1/1:8 are rejected by VOD in --hd mode.
	{Tier: "2k", Ratio: "2:1", Size: "3104x1552", Width: 3104, Height: 1552},
	{Tier: "2k", Ratio: "1:2", Size: "1552x3104", Width: 1552, Height: 3104},
}

func MidjourneyV82SizePresets() []ImageSizePreset {
	return append([]ImageSizePreset(nil), midjourneyV82SizePresets...)
}

// MidjourneyV82CanonicalSize normalizes earlier clients' or routes' 3360x1440
// label for 2K 21:9 to the actual Tencent VOD output size (3376x1440).
func MidjourneyV82CanonicalSize(size string) string {
	normalized := strings.ToLower(strings.TrimSpace(size))
	if normalized == "3360x1440" {
		return "3376x1440"
	}
	return normalized
}

func MidjourneyV82PresetForSize(size string) (ImageSizePreset, bool) {
	normalized := MidjourneyV82CanonicalSize(size)
	for _, preset := range midjourneyV82SizePresets {
		if preset.Size == normalized || preset.Ratio == normalized {
			return preset, true
		}
	}
	return ImageSizePreset{}, false
}

// ImageCapabilityConfig is shared with BeefTV's existing image controls. A zero
// maxImageBytes adds no client file limit; maxImages zero disables references.
type ImageCapabilityConfig struct {
	References            ImageReferenceConfig        `json:"references"`
	Size                  ImageSizeConfig             `json:"size"`
	Quality               ImageQualityConfig          `json:"quality"`
	TransparentBackground ImageBooleanConfig          `json:"transparentBackground"`
	Background            *ImageBackgroundConfig      `json:"background,omitempty"`
	SequentialGeneration  ImageBooleanConfig          `json:"sequentialGeneration"`
	ResponseFormat        ImageResponseFormat         `json:"responseFormat"`
	OutputFormat          ImageOutputFormatConfig     `json:"outputFormat"`
	DirectDelivery        *ImageParameterSupport      `json:"directDelivery,omitempty"`
	Controls              map[string]MediaTaskControl `json:"controls,omitempty"`
	MaxOutputs            int                         `json:"maxOutputs"`
	GenerationOutputs     []int                       `json:"generationOutputs,omitempty"`
	FixedOutputs          int                         `json:"fixedOutputs,omitempty"`
}
type ImageReferenceConfig struct {
	PromptMaxChars int   `json:"promptMaxChars"`
	MaxImages      int   `json:"maxImages"`
	MaxImageBytes  int64 `json:"maxImageBytes"`
	MaskSupported  bool  `json:"maskSupported"`
}
type ImageSizeConfig struct {
	Parameter   string            `json:"parameter"`
	Values      []string          `json:"values"`
	Default     string            `json:"default"`
	AllowCustom bool              `json:"allowCustom"`
	Tiers       []string          `json:"tiers,omitempty"`
	MinPixels   int64             `json:"minPixels,omitempty"`
	MaxPixels   int64             `json:"maxPixels,omitempty"`
	Presets     []ImageSizePreset `json:"presets,omitempty"`
}
type ImageSizePreset struct {
	Tier   string `json:"tier"`
	Ratio  string `json:"ratio"`
	Size   string `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}
type ImageQualityConfig struct {
	Supported bool     `json:"supported"`
	Values    []string `json:"values"`
	Default   string   `json:"default"`
}
type ImageBooleanConfig struct {
	Supported bool `json:"supported"`
	Default   bool `json:"default"`
}
type ImageResponseFormat struct {
	Supported bool   `json:"supported"`
	Value     string `json:"value,omitempty"`
}
type ImageParameterSupport struct {
	Supported bool `json:"supported"`
}
type ImageOutputFormatConfig struct {
	Supported bool     `json:"supported"`
	Values    []string `json:"values,omitempty"`
	Default   string   `json:"default,omitempty"`
}
type ImageBackgroundConfig struct {
	Supported               bool     `json:"supported"`
	Values                  []string `json:"values,omitempty"`
	Default                 string   `json:"default,omitempty"`
	RequiresAlphaInputImage bool     `json:"requiresAlphaInputImage,omitempty"`
}
