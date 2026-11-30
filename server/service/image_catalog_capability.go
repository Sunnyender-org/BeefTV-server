package service

import (
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm/clause"
)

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
			if validImageCatalogCapability(explicit) {
				c := explicit
				c.References.MaxImageBytes = 0
				mergeImageCatalogCapability(out, row.Model, &c)
			}
			continue
		}
		if routes, managed := settings.ImageRoutes[row.Model]; managed {
			for _, route := range routes {
				c := nativeImageCatalogCapability(row.ChannelType, route.UpstreamModel)
				if c == nil {
					continue
				}
				c.References.MaxImages = route.MaxReferences
				if !common.StringsContains(route.Operations, constant.GptImageActionEdit) {
					c.References.MaxImages = 0
				}
				c.References.MaskSupported = route.Mask
				c.MaxOutputs = route.MaxOutputs
				c.Size.Values = append([]string(nil), route.Sizes...)
				c.Size.Presets = filterImageCatalogPresets(c.Size.Presets, c.Size.Parameter, c.Size.Values)
				if c.Size.Parameter == "size" && len(c.Size.Presets) > 0 {
					c.Size.Values = expandImageCatalogPresetValues(c.Size.Values, c.Size.Presets)
					c.Size.Default = c.Size.Presets[0].Size
				} else if len(c.Size.Values) > 0 {
					c.Size.Default = c.Size.Values[0]
				}
				c.Size.AllowCustom = false
				c.Quality.Values = append([]string(nil), route.Qualities...)
				c.Quality.Supported = len(route.Qualities) > 1
				if len(route.Qualities) > 0 {
					c.Quality.Default = route.Qualities[0]
				}
				c.TransparentBackground.Supported = route.Transparent
				mergeImageCatalogCapability(out, row.Model, c)
			}
			continue
		}
		upstream, e := resolveOnlineExperienceMappedModel(row.Model, row.ChannelModelMapping)
		if e != nil {
			continue
		}
		mergeImageCatalogCapability(out, row.Model, nativeImageCatalogCapability(row.ChannelType, upstream))
	}
	return out, nil
}
func validImageCatalogCapability(c dto.ImageCapabilityConfig) bool {
	return c.MaxOutputs > 0 && c.MaxOutputs <= dto.MaxImageN && c.References.MaxImages >= 0 && c.References.PromptMaxChars >= 0 && c.Size.Parameter != "" && (c.Size.Parameter == "none" || (len(c.Size.Values) > 0 && c.Size.Default != ""))
}
func nativeImageCatalogCapability(channelType int, upstream string) *dto.ImageCapabilityConfig {
	c := &dto.ImageCapabilityConfig{References: dto.ImageReferenceConfig{PromptMaxChars: 0}, Size: dto.ImageSizeConfig{Parameter: "size", Values: []string{"1024x1024"}, Default: "1024x1024"}, Quality: dto.ImageQualityConfig{Values: []string{}, Default: "auto"}, MaxOutputs: 1}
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
		c.TransparentBackground.Supported = modern
		c.SequentialGeneration.Supported = !modern
		c.OutputFormat.Supported = modern || family == "lite"
		c.DirectDelivery = &dto.ImageParameterSupport{Supported: true}
		return c
	}
	if channelType != constant.ChannelTypeTencent {
		return nil
	}
	if strings.EqualFold(upstream, "hy-image-v3") {
		c.References.MaxImages = 3
		c.Size.AllowCustom = true
		c.Size.Values = []string{"1024x1024", "1152x768", "768x1152", "1024x768", "768x1024", "1280x720", "720x1280", "1344x576"}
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
		c.Size.Values = make([]string, 0, len(presets)*2)
		for _, preset := range presets {
			c.Size.Values = append(c.Size.Values, preset.Size)
		}
		for _, preset := range presets {
			c.Size.Values = append(c.Size.Values, preset.Ratio)
		}
		return c
	}
	if strings.HasPrefix(upstream, "vod/OG/") || strings.HasPrefix(upstream, "custom-model-og-") {
		c.References.MaxImages = 16
		c.References.MaskSupported = true
		c.TransparentBackground.Supported = true
		c.OutputFormat.Supported = true
		c.MaxOutputs = 8
		c.Size.AllowCustom = true
		c.Size.Values = []string{"1024x1024", "1536x1024", "1024x1536", "2048x2048", "2880x2880"}
		c.Quality = dto.ImageQualityConfig{Supported: true, Values: []string{"low", "medium", "high"}, Default: "low"}
		if strings.Contains(upstream, "2.5") || strings.Contains(upstream, "v2.5") || strings.Contains(upstream, "2.6") || strings.Contains(upstream, "v2.6") {
			c.Quality.Values = append(c.Quality.Values, "xhigh", "max")
			c.Quality.Default = "medium"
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
			switch parts[3] {
			case "1K":
				c.Size.Values = []string{"1024x1024", "1536x1024", "1024x1536"}
			case "2K":
				c.Size.Values = []string{"2048x2048"}
			case "4K":
				c.Size.Values = []string{"2880x2880"}
			}
			c.Size.Default = c.Size.Values[0]
		}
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
	current.Size.Values = mergeImageCatalogStrings(current.Size.Values, c.Size.Values)
	if current.Size.Parameter == c.Size.Parameter {
		current.Size.Presets = mergeImageCatalogPresets(current.Size.Presets, c.Size.Presets)
	} else {
		current.Size.Presets = nil
	}
	current.Size.AllowCustom = current.Size.AllowCustom || c.Size.AllowCustom
	current.Quality.Values = mergeImageCatalogStrings(current.Quality.Values, c.Quality.Values)
	current.Quality.Supported = current.Quality.Supported || c.Quality.Supported
	current.TransparentBackground.Supported = current.TransparentBackground.Supported || c.TransparentBackground.Supported
	current.SequentialGeneration.Supported = current.SequentialGeneration.Supported || c.SequentialGeneration.Supported
	current.OutputFormat.Supported = current.OutputFormat.Supported || c.OutputFormat.Supported
	if c.DirectDelivery != nil && c.DirectDelivery.Supported {
		current.DirectDelivery = &dto.ImageParameterSupport{Supported: true}
	}
	current.MaxOutputs = max(current.MaxOutputs, c.MaxOutputs)
	if current.FixedOutputs != c.FixedOutputs {
		current.FixedOutputs = 0
		current.GenerationOutputs = nil
	}
}
func filterImageCatalogPresets(presets []dto.ImageSizePreset, parameter string, values []string) []dto.ImageSizePreset {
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
		if allowed[strings.ToLower(preset.Size)] || allowed[strings.ToLower(preset.Ratio)] {
			out = append(out, preset)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
func expandImageCatalogPresetValues(values []string, presets []dto.ImageSizePreset) []string {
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
	for _, preset := range presets {
		add(preset.Ratio)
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
