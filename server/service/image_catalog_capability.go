package service

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm/clause"
)

func floatPtr(v float64) *float64 {
	return &v
}

// ResolveImageCatalogCapabilities projects current group routes. This is the
// set of available controls, not a promise that every account/fallback supports
// every combination. The selected route is checked separately before create.
func ResolveImageCatalogCapabilities(groups []string) (map[string]*dto.ImageCapabilityConfig, error) {
	out := map[string]*dto.ImageCapabilityConfig{}
	if model.DB == nil {
		return out, nil
	}
	if len(groups) == 0 {
		return out, nil
	}
	values := make([]any, 0, len(groups))
	for _, group := range groups {
		values = append(values, group)
	}
	var rows []onlineExperienceAbilityChannel
	err := model.DB.Table("abilities").Select("abilities.*, channels.type AS channel_type, channels.setting AS channel_setting, channels.model_mapping AS channel_model_mapping").Joins("JOIN channels ON abilities.channel_id = channels.id").Where("abilities.enabled = ?", true).Where("channels.status = ?", common.ChannelStatusEnabled).Where("channels.cooldown_until <= ?", common.GetTimestamp()).Where(clause.IN{Column: clause.Column{Table: "abilities", Name: "group"}, Values: values}).Order("abilities.model, abilities.channel_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		settings, ok := parseOnlineExperienceChannelSetting(row.ChannelId, row.ChannelSetting)
		if !ok {
			continue
		}
		if explicit, ok := settings.ImageCapabilities[row.Model]; ok {
			mappedUpstream, mapErr := resolveOnlineExperienceMappedModel(row.Model, row.ChannelModelMapping)
			if mapErr != nil {
				continue
			}
			if IsSelfHostedUtilityImageModel(ResolveSelfHostedUtilityOpenAIModel(row.Model, mappedUpstream)) && !SelfHostedOpenAIChannelReady(row.ChannelId) {
				continue
			}
			if validImageCatalogCapability(explicit) {
				c := explicit
				c.References.MaxImageBytes = 0
				if len(c.Size.Tiers) == 0 {
					c.Size.Tiers = deriveImageSizeTiers(c.Size.Presets, c.Size.Values)
				} else {
					c.Size.Tiers = mergeImageSizeTiers(c.Size.Tiers, nil)
				}
				mergeImageCatalogCapability(out, row.Model, &c)
			}
			continue
		}
		if routes, managed := settings.ImageRoutes[row.Model]; managed {
			for _, route := range routes {
				if IsSelfHostedUtilityImageModel(ResolveSelfHostedUtilityOpenAIModel(row.Model, route.UpstreamModel)) && !SelfHostedOpenAIChannelReady(row.ChannelId) {
					continue
				}
				c := nativeImageCatalogCapabilityForRoute(row.ChannelType, row.Model, route.UpstreamModel)
				if c == nil {
					continue
				}
				isMJRoute := strings.HasPrefix(route.UpstreamModel, "vod/MJ/")
				c.References.MaxImages = route.MaxReferences
				if !common.StringsContains(route.Operations, constant.GptImageActionEdit) {
					c.References.MaxImages = 0
				}
				c.References.MaskSupported = route.Mask
				c.MaxOutputs = route.MaxOutputs
				c.Size.Values = make([]string, 0, len(route.Sizes))
				for _, value := range route.Sizes {
					if strings.EqualFold(strings.TrimSpace(value), "auto") && dto.TencentUpstreamRejectsAdaptiveSize(route.UpstreamModel) {
						continue
					}
					c.Size.Values = append(c.Size.Values, value)
				}
				if isMJRoute {
					for i, value := range c.Size.Values {
						c.Size.Values[i] = dto.MidjourneyV82CanonicalSize(value)
					}
				}
				c.Size.Presets = filterImageCatalogPresets(c.Size.Presets, c.Size.Parameter, c.Size.Values, isMJRoute)
				if c.Size.Parameter == "size" && len(c.Size.Presets) > 0 {
					c.Size.Values = expandImageCatalogPresetValues(c.Size.Values, c.Size.Presets, isMJRoute)
					c.Size.Default = c.Size.Presets[0].Size
				} else if len(c.Size.Values) > 0 {
					c.Size.Default = c.Size.Values[0]
				}
				c.Size.Tiers = deriveImageSizeTiers(c.Size.Presets, c.Size.Values)
				c.Size.AllowCustom = false
				c.Size.MinPixels = 0
				c.Size.MaxPixels = 0
				c.Quality.Values = append([]string(nil), route.Qualities...)
				c.Quality.Supported = len(route.Qualities) > 1
				if len(route.Qualities) > 0 {
					c.Quality.Default = route.Qualities[0]
				}
				c.TransparentBackground.Supported = route.Transparent
				if !route.Transparent {
					c.Background = nil
				} else if c.Background == nil && c.Size.Parameter != "none" {
					c.Background = &dto.ImageBackgroundConfig{Supported: true, Values: []string{"auto", "transparent", "opaque"}, Default: "auto"}
				}
				mergeImageCatalogCapability(out, row.Model, c)
			}
			continue
		}
		upstream, e := resolveOnlineExperienceMappedModel(row.Model, row.ChannelModelMapping)
		if e != nil {
			continue
		}
		if IsSelfHostedUtilityImageModel(ResolveSelfHostedUtilityOpenAIModel(row.Model, upstream)) && !SelfHostedOpenAIChannelReady(row.ChannelId) {
			continue
		}
		if constant.IsAliDashScopeAsyncImageProtocol(row.ChannelType, row.Model, upstream, settings.AliImageProtocol) {
			mergeImageCatalogCapability(out, row.Model, aliAsyncImageCatalogCapability())
			continue
		}
		mergeImageCatalogCapability(out, row.Model, nativeImageCatalogCapabilityForRoute(row.ChannelType, row.Model, upstream))
	}
	return out, nil
}

func validImageCatalogCapability(c dto.ImageCapabilityConfig) bool {
	return c.MaxOutputs > 0 && c.MaxOutputs <= dto.MaxImageN && c.References.MaxImages >= 0 && c.References.PromptMaxChars >= 0 && c.Size.Parameter != "" && (c.Size.Parameter == "none" || (len(c.Size.Values) > 0 && c.Size.Default != ""))
}

func aliAsyncImageCatalogCapability() *dto.ImageCapabilityConfig {
	presets := dto.AliAsyncImageSizePresets()
	values := expandImageCatalogPresetValues([]string{"auto", "1K", "2K"}, presets, false)
	return &dto.ImageCapabilityConfig{
		References: dto.ImageReferenceConfig{
			PromptMaxChars: 0,
			MaxImages:      constant.AliAsyncImageMaxReferences,
			MaskSupported:  false,
		},
		Size: dto.ImageSizeConfig{
			Parameter:   "size",
			Values:      values,
			Default:     "1024x1024",
			AllowCustom: true,
			Tiers:       []string{"1K", "2K"},
			MinPixels:   constant.AliAsyncImageMinPixels,
			MaxPixels:   constant.AliAsyncImageMaxPixels,
			Presets:     presets,
		},
		Quality: dto.ImageQualityConfig{
			Supported: false,
			Values:    []string{},
			Default:   "standard",
		},
		TransparentBackground: dto.ImageBooleanConfig{
			Supported: true,
			Default:   false,
		},
		Background: &dto.ImageBackgroundConfig{
			Supported: true,
			Values:    []string{"auto", "transparent", "opaque"},
			Default:   "auto",
		},
		OutputFormat: dto.ImageOutputFormatConfig{
			Supported: true,
			Values:    []string{"png"},
			Default:   "png",
		},
		ResponseFormat: dto.ImageResponseFormat{
			Supported: true,
			Value:     "url",
		},
		DirectDelivery: &dto.ImageParameterSupport{Supported: true},
		MaxOutputs:     constant.AliAsyncImageMaxOutputs,
		Controls: map[string]dto.MediaTaskControl{
			"consistent_edit": {Type: "boolean", Default: false},
			"prompt_extend":   {Type: "boolean", Default: false},
			"prompt_extend_mode": {
				Type:        "string",
				Enum:        []any{"direct", "agent"},
				Default:     "direct",
				VisibleWhen: map[string]any{"prompt_extend": true},
			},
			"enable_thinking": {
				Type:        "boolean",
				Default:     false,
				VisibleWhen: map[string]any{"prompt_extend": true},
			},
			"negative_prompt": {Type: "string", MaxChars: constant.AliAsyncImageNegativePromptMaxRunes},
			"seed":            {Type: "integer", Min: floatPtr(0), Max: floatPtr(2147483647), Step: floatPtr(1)},
			"watermark":       {Type: "boolean", Default: false},
		},
	}
}

func nativeImageCatalogCapabilityForRoute(channelType int, publicModel, upstream string) *dto.ImageCapabilityConfig {
	if channelType == constant.ChannelTypeOpenAI {
		if utilModel := ResolveSelfHostedUtilityOpenAIModel(publicModel, upstream); IsSelfHostedUtilityImageModel(utilModel) {
			return nativeImageCatalogCapability(channelType, utilModel)
		}
	}
	if channelType == constant.ChannelTypeVolcEngine && dto.SeedreamFamily(publicModel) != "" {
		if _, ok := dto.SeedreamRouteFamily(publicModel, upstream); !ok {
			return nil
		}
		return nativeImageCatalogCapability(channelType, publicModel)
	}
	return nativeImageCatalogCapability(channelType, upstream)
}

func nativeImageCatalogCapability(channelType int, upstream string) *dto.ImageCapabilityConfig {
	c := &dto.ImageCapabilityConfig{References: dto.ImageReferenceConfig{PromptMaxChars: 0}, Size: dto.ImageSizeConfig{Parameter: "size", Values: []string{"1024x1024"}, Default: "1024x1024"}, Quality: dto.ImageQualityConfig{Values: []string{}, Default: "auto"}, MaxOutputs: 1}
	if channelType == constant.ChannelTypeOpenAI && IsSelfHostedBiRefNetModel(upstream) {
		c.References.MaxImages = 1
		c.Size = dto.ImageSizeConfig{Parameter: "none"}
		c.TransparentBackground.Supported = true
		c.MaxOutputs = 1
		return c
	}
	if channelType == constant.ChannelTypeOpenAI && IsSelfHostedScene3DModel(upstream) {
		c.References.MaxImages = 1
		c.Size = dto.ImageSizeConfig{Parameter: "none"}
		c.MaxOutputs = 1
		return c
	}
	if channelType == constant.ChannelTypeVolcEngine {
		family := dto.SeedreamFamily(upstream)
		if family == "" {
			return nil
		}
		modern := family == "5.5" || family == "pro" || family == "flash"
		c.References.MaxImages = 14
		c.Size.Values = []string{"2K", "4K"}
		c.Size.Default = "2K"
		c.Size.AllowCustom = true
		c.Size.Presets = dto.SeedreamSizePresets(family)
		c.Quality.Default = "standard"
		c.MaxOutputs = 15
		if modern {
			c.MaxOutputs = 1
			c.References.MaxImages = 10
			c.Size.Values = []string{"1K", "1.5K", "2K"}
		} else if family == "lite" {
			c.Size.Values = []string{"2K", "3K", "4K"}
		} else if family == "4.0" {
			c.Size.Values = []string{"1K", "2K", "4K"}
		}
		c.Size.Tiers = deriveImageSizeTiers(c.Size.Presets, c.Size.Values)
		c.Size.MinPixels, c.Size.MaxPixels = dto.SeedreamCustomPixelLimits(family)
		c.TransparentBackground.Supported = modern
		if family == "5.5" {
			c.Background = &dto.ImageBackgroundConfig{
				Supported: true,
				Values:    []string{"auto", "transparent", "opaque"},
				Default:   "auto",
			}
		} else if family == "pro" || family == "flash" {
			c.Background = &dto.ImageBackgroundConfig{
				Supported:               true,
				Values:                  []string{"transparent", "opaque"},
				Default:                 "opaque",
				RequiresAlphaInputImage: true,
			}
		}
		c.SequentialGeneration.Supported = !modern
		if modern || family == "lite" {
			c.OutputFormat = dto.ImageOutputFormatConfig{Supported: true, Values: []string{"png", "jpeg"}, Default: "png"}
		}
		optModes := []any{"standard"}
		if family == "pro" || family == "4.0" {
			optModes = []any{"standard", "fast"}
		}
		c.Controls = map[string]dto.MediaTaskControl{
			"watermark":                    {Type: "boolean", Default: false},
			"optimize_prompt_options.mode": {Type: "string", Enum: optModes, Default: "standard"},
		}
		if modern {
			c.Controls["layer_decomposition"] = dto.MediaTaskControl{Type: "boolean", Default: false}
		}
		if family == "5.5" {
			c.Controls["layer_decomposition_options.max_images"] = dto.MediaTaskControl{
				Type:        "integer",
				Min:         floatPtr(2),
				Max:         floatPtr(100),
				Step:        floatPtr(1),
				Default:     30,
				VisibleWhen: map[string]any{"layer_decomposition": true},
			}
			c.Controls["layer_decomposition_options.text_recognition"] = dto.MediaTaskControl{
				Type:        "boolean",
				Default:     true,
				VisibleWhen: map[string]any{"layer_decomposition": true},
			}
		}
		c.DirectDelivery = &dto.ImageParameterSupport{Supported: true}
		return c
	}
	if channelType == constant.ChannelTypeKlingV4 {
		if constant.IsKlingLongImageModel(upstream) {
			c.References = dto.ImageReferenceConfig{
				PromptMaxChars: dto.KlingLongImageMaxPromptRune,
				MaxImages:      dto.KlingLongImageMaxEcommerceRefs,
				MaxImageBytes:  30 * 1024 * 1024,
			}
			c.Size = dto.ImageSizeConfig{
				Parameter: "size",
				Values:    []string{"1K", "2K"},
				Default:   "1K",
			}
			c.Size.Tiers = []string{"1K", "2K"}
			c.Quality = dto.ImageQualityConfig{Supported: false, Values: []string{}, Default: "ecommerce_medium"}
			c.SequentialGeneration.Supported = false
			c.MaxOutputs = 1
			c.Controls = map[string]dto.MediaTaskControl{
				"skill": {Type: "string", Enum: []any{"ecommerce", "webpage"}, Default: "ecommerce"},
				"length": {
					Type:        "string",
					Enum:        []any{"short", "medium", "long"},
					Default:     "medium",
					VisibleWhen: map[string]any{"skill": "ecommerce"},
				},
				"watermark": {Type: "boolean", Default: false},
			}
			return c
		}
		if !constant.IsKlingStandardImageModel(upstream) {
			return nil
		}
		c.References = dto.ImageReferenceConfig{
			PromptMaxChars: dto.KlingImageMaxPromptRune,
			MaxImages:      dto.KlingImageMaxReferences,
			MaxImageBytes:  30 * 1024 * 1024,
		}
		c.Size = dto.ImageSizeConfig{
			Parameter: "size",
			Values:    []string{"2K", "4K", "8K"},
			Default:   "2K",
			Presets:   dto.KlingImageSizePresets(),
		}
		c.Size.Tiers = deriveImageSizeTiers(c.Size.Presets, c.Size.Values)
		c.Quality = dto.ImageQualityConfig{Supported: false, Values: []string{}, Default: "standard"}
		c.SequentialGeneration.Supported = true
		c.MaxOutputs = dto.KlingImageMaxSingleN
		ratios := make([]any, 0, len(dto.KlingImageSupportedAspectRatios()))
		for _, r := range dto.KlingImageSupportedAspectRatios() {
			ratios = append(ratios, r)
		}
		c.Controls = map[string]dto.MediaTaskControl{
			"watermark":    {Type: "boolean", Default: false},
			"aspect_ratio": {Type: "string", Enum: ratios, Default: "auto"},
			"result_type":  {Type: "string", Enum: []any{"single", "series"}, Default: "single"},
			"series_amount": {
				Type:        "integer",
				Min:         floatPtr(dto.KlingImageMinSeriesN),
				Max:         floatPtr(dto.KlingImageMaxSeriesN),
				Step:        floatPtr(1),
				Default:     4,
				VisibleWhen: map[string]any{"result_type": "series"},
			},
		}
		return c
	}
	if channelType != constant.ChannelTypeTencent {
		return nil
	}
	if strings.EqualFold(upstream, "hy-image-v3") {
		presets := dto.HunyuanImageV3SizePresets()
		c.References.MaxImages = 3
		c.Size.AllowCustom = true
		c.Size.Presets = presets
		c.Size.Values = expandImageCatalogPresetValues([]string{"auto"}, presets, false)
		c.Size.Tiers = deriveImageSizeTiers(presets, c.Size.Values)
		c.Size.MinPixels = dto.HunyuanImageV3MinPixels
		c.Size.MaxPixels = dto.HunyuanImageV3MaxPixels
		c.Size.Default = presets[0].Size
		c.Controls = map[string]dto.MediaTaskControl{
			"revise":   {Type: "boolean", Default: true},
			"footnote": {Type: "string", MaxChars: 16},
			"seed":     {Type: "integer", Min: floatPtr(0), Max: floatPtr(2147483647), Step: floatPtr(1)},
		}
		return c
	}
	if strings.HasPrefix(upstream, "vod/MJ/") {
		presets := dto.MidjourneyV82SizePresets()
		c.References.MaxImages = 1
		c.MaxOutputs = 4
		c.FixedOutputs = 4
		c.GenerationOutputs = []int{4, 8, 12}
		c.Size.Default = "1024x1024"
		c.Size.AllowCustom = false
		c.Size.Presets = presets
		c.Size.Values = expandImageCatalogPresetValues(nil, presets, true)
		c.Size.Tiers = deriveImageSizeTiers(presets, c.Size.Values)
		return c
	}
	if strings.HasPrefix(upstream, "vod/GG/") {
		presets := dto.NanoBanana3SizePresets()
		c.References.MaxImages = dto.NanoBanana3MaxReferences
		c.References.MaskSupported = false
		c.MaxOutputs = dto.NanoBanana3MaxOutputs
		c.Size.Default = "1024x1024"
		c.Size.AllowCustom = false
		c.Size.Presets = presets
		c.Size.Values = expandImageCatalogPresetValues([]string{"1K", "2K", "4K", "8K"}, presets, true)
		c.Size.Tiers = deriveImageSizeTiers(presets, c.Size.Values)
		c.Quality = dto.ImageQualityConfig{Supported: false, Values: []string{}, Default: "standard"}
		c.TransparentBackground.Supported = true
		c.Background = &dto.ImageBackgroundConfig{
			Supported: true,
			Values:    []string{"auto", "transparent", "opaque"},
			Default:   "auto",
		}
		c.OutputFormat = dto.ImageOutputFormatConfig{Supported: true, Values: []string{"png", "jpeg", "svg"}, Default: "png"}
		c.ResponseFormat = dto.ImageResponseFormat{Supported: true, Value: "url"}
		ratios := make([]any, 0, len(dto.NanoBanana3SupportedAspectRatios())+1)
		ratios = append(ratios, "auto")
		for _, r := range dto.NanoBanana3SupportedAspectRatios() {
			ratios = append(ratios, r)
		}
		c.Controls = map[string]dto.MediaTaskControl{
			"aspect_ratio": {
				Type:    "string",
				Enum:    ratios,
				Default: "auto",
			},
			"thinking_level": {
				Type:    "string",
				Enum:    []any{"minimal", "medium", "high"},
				Default: "medium",
			},
		}
		return c
	}
	if strings.HasPrefix(upstream, "vod/OG/") || strings.HasPrefix(upstream, "custom-model-og-") {
		is26 := strings.Contains(upstream, "2.6") || strings.Contains(upstream, "v2.6")
		presets := dto.TencentOGImageSizePresets("")
		c.References.MaxImages = 16
		c.References.MaskSupported = true
		c.TransparentBackground.Supported = true
		c.Background = &dto.ImageBackgroundConfig{
			Supported: true,
			Values:    []string{"auto", "transparent", "opaque"},
			Default:   "auto",
		}
		c.OutputFormat = dto.ImageOutputFormatConfig{Supported: true, Values: []string{"png", "jpeg"}, Default: "png"}
		c.MaxOutputs = 8
		c.Size.AllowCustom = true
		c.Size.MinPixels = dto.TencentOGImageMinPixels
		c.Size.MaxPixels = dto.TencentOGImageMaxPixels
		var adaptiveValues []string
		if dto.TencentUpstreamSupportsAdaptiveSize(upstream) {
			adaptiveValues = []string{"auto"}
		}
		c.Size.Presets = presets
		c.Size.Values = expandImageCatalogPresetValues(adaptiveValues, presets, false)
		c.Size.Default = presets[0].Size
		c.Quality = dto.ImageQualityConfig{Supported: true, Values: []string{"low", "medium", "high"}, Default: "low"}
		if strings.Contains(upstream, "2.5") || strings.Contains(upstream, "v2.5") || is26 {
			c.Quality.Values = append(c.Quality.Values, "xhigh", "max")
			c.Quality.Default = "medium"
		}
		if is26 {
			c.OutputFormat.Values = []string{"png", "jpeg", "gif", "svg"}
			c.Controls = map[string]dto.MediaTaskControl{
				"complexity": {
					Type:    "string",
					Enum:    []any{"low", "medium", "high"},
					Default: "medium",
				},
				"frame_count": {
					Type:        "integer",
					Min:         floatPtr(2),
					Max:         floatPtr(16),
					Step:        floatPtr(1),
					VisibleWhen: map[string]any{"output_format": "gif"},
				},
				"frame_duration_ms": {
					Type:        "integer",
					Min:         floatPtr(10),
					Max:         floatPtr(10000),
					Step:        floatPtr(10),
					VisibleWhen: map[string]any{"output_format": "gif"},
				},
				"svg.reasoning.effort": {
					Type:        "string",
					Enum:        []any{"low", "medium", "high"},
					Default:     "medium",
					VisibleWhen: map[string]any{"output_format": "svg"},
				},
			}
		}
		if strings.HasPrefix(upstream, "custom-model-og-") {
			c.MaxOutputs = 10
		}
		// Fixed VOD procurement mappings cannot advertise other quality/resolution
		// tiers. Dynamic GPT aliases are handled by the existing native selector.
		if parts := strings.Split(upstream, "/"); len(parts) == 4 {
			for _, quality := range c.Quality.Values {
				if strings.HasSuffix(parts[2], "_"+quality) {
					c.Quality.Values = []string{quality}
					c.Quality.Default = quality
					break
				}
			}
			if tierPresets := dto.TencentOGImageSizePresets(parts[3]); len(tierPresets) > 0 {
				var extraValues []string
				if dto.TencentUpstreamSupportsAdaptiveSize(upstream) {
					extraValues = []string{"auto"}
				}
				c.Size.Presets = tierPresets
				c.Size.Values = expandImageCatalogPresetValues(extraValues, tierPresets, false)
				c.Size.Default = tierPresets[0].Size
				c.Size.MinPixels = 0
				c.Size.MaxPixels = 0
			}
			if is26 && !strings.EqualFold(parts[3], "1K") {
				filtered := make([]string, 0, len(c.OutputFormat.Values))
				for _, format := range c.OutputFormat.Values {
					if !strings.EqualFold(format, "gif") {
						filtered = append(filtered, format)
					}
				}
				c.OutputFormat.Values = filtered
				delete(c.Controls, "frame_count")
				delete(c.Controls, "frame_duration_ms")
			}
		}
		c.Size.Tiers = deriveImageSizeTiers(c.Size.Presets, c.Size.Values)
		return c
	}
	return nil
}

func mergeImageCatalogCapability(out map[string]*dto.ImageCapabilityConfig, name string, c *dto.ImageCapabilityConfig) {
	if c == nil || !validImageCatalogCapability(*c) {
		return
	}
	current := out[name]
	if current == nil {
		out[name] = c
		return
	}
	current.References.MaxImages = max(current.References.MaxImages, c.References.MaxImages)
	current.References.PromptMaxChars = max(current.References.PromptMaxChars, c.References.PromptMaxChars)
	current.References.MaskSupported = current.References.MaskSupported || c.References.MaskSupported
	current.Size.Values = mergeOrderedStrings(current.Size.Values, c.Size.Values)
	current.Size.Tiers = mergeImageSizeTiers(current.Size.Tiers, c.Size.Tiers)
	if current.Size.Parameter == c.Size.Parameter {
		current.Size.Presets = mergeImageCatalogPresets(current.Size.Presets, c.Size.Presets)
	} else {
		current.Size.Presets = nil
	}
	current.Size.AllowCustom = current.Size.AllowCustom || c.Size.AllowCustom
	if c.Size.MinPixels > 0 && (current.Size.MinPixels == 0 || c.Size.MinPixels < current.Size.MinPixels) {
		current.Size.MinPixels = c.Size.MinPixels
	}
	current.Size.MaxPixels = max(current.Size.MaxPixels, c.Size.MaxPixels)
	current.Quality.Values = mergeImageCatalogStrings(current.Quality.Values, c.Quality.Values)
	current.Quality.Supported = current.Quality.Supported || c.Quality.Supported
	current.TransparentBackground.Supported = current.TransparentBackground.Supported || c.TransparentBackground.Supported
	if c.Background != nil && c.Background.Supported {
		if current.Background == nil {
			bg := *c.Background
			bg.Values = append([]string(nil), c.Background.Values...)
			current.Background = &bg
		} else {
			current.Background.Supported = true
			current.Background.Values = mergeOrderedStrings(current.Background.Values, c.Background.Values)
			if current.Background.Default == "" && c.Background.Default != "" {
				current.Background.Default = c.Background.Default
			}
			current.Background.RequiresAlphaInputImage = current.Background.RequiresAlphaInputImage && c.Background.RequiresAlphaInputImage
		}
	}
	current.SequentialGeneration.Supported = current.SequentialGeneration.Supported || c.SequentialGeneration.Supported
	current.OutputFormat.Supported = current.OutputFormat.Supported || c.OutputFormat.Supported
	if len(c.OutputFormat.Values) > 0 {
		current.OutputFormat.Values = mergeOrderedStrings(current.OutputFormat.Values, c.OutputFormat.Values)
	}
	if current.OutputFormat.Default == "" && c.OutputFormat.Default != "" {
		current.OutputFormat.Default = c.OutputFormat.Default
	}
	if len(c.Controls) > 0 {
		if current.Controls == nil {
			current.Controls = make(map[string]dto.MediaTaskControl, len(c.Controls))
		}
		for key, ctrl := range c.Controls {
			if existing, ok := current.Controls[key]; ok {
				if len(ctrl.Enum) > 0 {
					existing.Enum = mergeControlEnum(existing.Enum, ctrl.Enum)
				}
				current.Controls[key] = existing
			} else {
				current.Controls[key] = ctrl
			}
		}
	}
	if c.DirectDelivery != nil && c.DirectDelivery.Supported {
		current.DirectDelivery = &dto.ImageParameterSupport{Supported: true}
	}
	current.MaxOutputs = max(current.MaxOutputs, c.MaxOutputs)
	if current.FixedOutputs != c.FixedOutputs {
		current.FixedOutputs = 0
		current.GenerationOutputs = nil
	}
}

func filterImageCatalogPresets(presets []dto.ImageSizePreset, parameter string, values []string, includeRatios bool) []dto.ImageSizePreset {
	if len(presets) == 0 {
		return nil
	}
	allowed := map[string]bool{}
	for _, value := range values {
		allowed[strings.ToLower(strings.TrimSpace(value))] = true
	}
	out := make([]dto.ImageSizePreset, 0, len(presets))
	for _, preset := range presets {
		if parameter == "aspect_ratio" {
			if allowed[strings.ToLower(preset.Ratio)] {
				out = append(out, preset)
			}
			continue
		}
		if allowed[strings.ToLower(preset.Size)] || (includeRatios && preset.Tier == "1k" && allowed[strings.ToLower(preset.Ratio)]) {
			out = append(out, preset)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func expandImageCatalogPresetValues(values []string, presets []dto.ImageSizePreset, includeRatios bool) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values)+len(presets)*2)
	add := func(v string) {
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, preset := range presets {
		add(preset.Size)
	}
	if includeRatios {
		for _, preset := range presets {
			if preset.Tier == "1k" {
				add(preset.Ratio)
			}
		}
	}
	for _, value := range values {
		add(value)
	}
	return out
}

func mergeImageCatalogPresets(a, b []dto.ImageSizePreset) []dto.ImageSizePreset {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]dto.ImageSizePreset, 0, len(a)+len(b))
	for _, list := range [][]dto.ImageSizePreset{a, b} {
		for _, preset := range list {
			key := preset.Tier + ":" + preset.Ratio + ":" + preset.Size
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, preset)
		}
	}
	return out
}

func mergeImageCatalogStrings(a, b []string) []string {
	set := map[string]bool{}
	for _, v := range a {
		set[v] = true
	}
	for _, v := range b {
		set[v] = true
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func mergeOrderedStrings(a, b []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, v := range list {
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func mergeControlEnum(a, b []any) []any {
	seen := map[string]bool{}
	out := make([]any, 0, len(a)+len(b))
	for _, list := range [][]any{a, b} {
		for _, v := range list {
			key := fmt.Sprintf("%T:%v", v, v)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, v)
		}
	}
	return out
}

func normalizeImageSizeTier(raw string) (string, float64, bool) {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if !strings.HasSuffix(trimmed, "K") || len(trimmed) < 2 {
		return "", 0, false
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(trimmed, "K"), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return "", 0, false
	}
	return trimmed, n, true
}

func deriveImageSizeTiers(presets []dto.ImageSizePreset, values []string) []string {
	var raw []string
	for _, preset := range presets {
		if preset.Tier != "" {
			raw = append(raw, preset.Tier)
		}
	}
	for _, value := range values {
		if tier, _, ok := normalizeImageSizeTier(value); ok {
			raw = append(raw, tier)
		}
	}
	return mergeImageSizeTiers(raw, nil)
}

func mergeImageSizeTiers(a, b []string) []string {
	type tierEntry struct {
		label string
		rank  float64
	}
	seen := map[string]bool{}
	entries := make([]tierEntry, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			label, rank, ok := normalizeImageSizeTier(item)
			if !ok || seen[label] {
				continue
			}
			seen[label] = true
			entries = append(entries, tierEntry{label: label, rank: rank})
		}
	}
	if len(entries) == 0 {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].rank != entries[j].rank {
			return entries[i].rank < entries[j].rank
		}
		return entries[i].label < entries[j].label
	})
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.label
	}
	return out
}
