package dto

import "strings"

var midjourneyV82SizePresets = []ImageSizePreset{
	{Tier: "1k", Ratio: "1:1", Size: "1024x1024", Width: 1024, Height: 1024},
	{Tier: "1k", Ratio: "16:9", Size: "1456x816", Width: 1456, Height: 816},
	{Tier: "1k", Ratio: "9:16", Size: "816x1456", Width: 816, Height: 1456},
	{Tier: "1k", Ratio: "4:3", Size: "1232x928", Width: 1232, Height: 928},
	{Tier: "1k", Ratio: "3:4", Size: "928x1232", Width: 928, Height: 1232},
	{Tier: "1k", Ratio: "3:2", Size: "1344x896", Width: 1344, Height: 896},
	{Tier: "1k", Ratio: "2:3", Size: "896x1344", Width: 896, Height: 1344},
	{Tier: "1k", Ratio: "21:9", Size: "1680x720", Width: 1680, Height: 720},
	{Tier: "2k", Ratio: "1:1", Size: "2048x2048", Width: 2048, Height: 2048},
	{Tier: "2k", Ratio: "16:9", Size: "2944x1648", Width: 2944, Height: 1648},
	{Tier: "2k", Ratio: "9:16", Size: "1648x2944", Width: 1648, Height: 2944},
	{Tier: "2k", Ratio: "4:3", Size: "2464x1856", Width: 2464, Height: 1856},
	{Tier: "2k", Ratio: "3:4", Size: "1856x2464", Width: 1856, Height: 2464},
	{Tier: "2k", Ratio: "3:2", Size: "2688x1792", Width: 2688, Height: 1792},
	{Tier: "2k", Ratio: "2:3", Size: "1792x2688", Width: 1792, Height: 2688},
	{Tier: "2k", Ratio: "21:9", Size: "3360x1440", Width: 3360, Height: 1440},
}

func MidjourneyV82SizePresets() []ImageSizePreset {
	return append([]ImageSizePreset(nil), midjourneyV82SizePresets...)
}

func MidjourneyV82PresetForSize(size string) (ImageSizePreset, bool) {
	normalized := strings.ToLower(strings.TrimSpace(size))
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
