package constant

// Routing compatibility only: these aliases keep their existing retail prices.
func TencentImageFallbackModel(model string) string {
	switch model {
	case "gpt-image-2":
		return "tencent-og-image2"
	case "gpt-image-2.5", "gpt-image-2.5-flare":
		return "tencent-og-image2.5-flare"
	case "gpt-image-2.5-sunburst":
		return "tencent-og-image2.5-sunburst"
	case "gpt-image-2.6", "gpt-image-2.6-flare":
		return "tencent-og-image2.6-flare"
	case "gpt-image-2.6-sunburst":
		return "tencent-og-image2.6-sunburst"
	}
	return ""
}

func TencentImageFamily(model string) string {
	switch model {
	case "tencent-og-image2":
		return "image2"
	case "tencent-og-image2.5-flare":
		return "image2.5_flare"
	case "tencent-og-image2.5-sunburst":
		return "image2.5_sunburst"
	case "tencent-og-image2.6-flare":
		return "image2.6_flare"
	case "tencent-og-image2.6-sunburst":
		return "image2.6_sunburst"
	}
	return ""
}

func TencentImageQualities(model string) []string {
	if TencentImageFamily(model) == "" {
		return nil
	}
	if model == "tencent-og-image2" {
		return []string{"low", "medium", "high"}
	}
	return []string{"low", "medium", "high", "xhigh", "max"}
}

// Catalogs display the exact default tier. Qualified price keys are unchanged.
func ImageDefaultPriceKey(model string) string {
	if SeedreamFamily(model) != "" {
		return model + "/standard/2K"
	}
	if IsKlingLongImageModel(model) {
		return model + "/ecommerce_medium/1K"
	}
	if IsKlingV4ImageModel(model) {
		return model + "/standard/2K"
	}
	if IsNanoBanana3Model(model) {
		return model + "/standard/1K"
	}
	if IsQwenImage35Model(model) {
		return model + "/standard/1K"
	}
	if TencentImageFamily(model) != "" {
		return model + "/medium/1K"
	}
	return model
}
