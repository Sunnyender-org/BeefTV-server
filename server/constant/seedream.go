package constant

func SeedreamFamily(model string) string {
	switch model {
	case "dola-seedream-5-5-261028":
		return "5.5"
	case "dola-seedream-5-0-pro-260628":
		return "pro"
	case "dola-seedream-5-0-flash-260915":
		return "flash"
	case "seedream-5-0-lite-260128", "seedream-5-0-260128":
		return "lite"
	case "seedream-4-5-251128":
		return "4.5"
	case "seedream-4-0-250828":
		return "4.0"
	}
	return ""
}

// SeedreamLowTierMaxPixels returns the upper pixel count for the 1K/low billing
// bucket on pixel-tiered Seedream models, or 0 for flat-priced models.
func SeedreamLowTierMaxPixels(family string) int64 {
	switch family {
	case "5.5":
		return 2601123 // floor(1536^2 * 1.05^2) = 2,601,123
	case "pro":
		return 2610000
	default:
		return 0
	}
}

func SeedreamChargesReferences(family string) bool {
	return family == "5.5" || family == "pro"
}

func SeedreamBillableReferenceCount(family string, inputImages int) int {
	switch family {
	case "5.5":
		if inputImages > 0 {
			return inputImages
		}
	case "pro":
		if inputImages > 1 {
			return inputImages - 1
		}
	}
	return 0
}
