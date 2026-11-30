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
	References            ImageReferenceConfig  `json:"references"`
	Size                  ImageSizeConfig       `json:"size"`
	Quality               ImageQualityConfig    `json:"quality"`
	TransparentBackground ImageBooleanConfig    `json:"transparentBackground"`
	SequentialGeneration  ImageBooleanConfig    `json:"sequentialGeneration"`
	ResponseFormat        ImageResponseFormat    `json:"responseFormat"`
	OutputFormat          ImageParameterSupport  `json:"outputFormat"`
	DirectDelivery        *ImageParameterSupport `json:"directDelivery,omitempty"`
	MaxOutputs            int                    `json:"maxOutputs"`
	GenerationOutputs     []int                 `json:"generationOutputs,omitempty"`
	FixedOutputs          int                   `json:"fixedOutputs,omitempty"`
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
