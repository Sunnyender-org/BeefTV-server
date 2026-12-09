package constant

import "strings"

// SeedreamFamily returns the canonical Seedream family for public BeefTV model
// IDs (used for pricing, catalog visibility, and request normalization).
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

// SeedreamUpstreamFamily returns the Seedream family for upstream model IDs
// dispatched to BytePlus (dola-seedream-*/seedream-*) or domestic Volcengine
// Ark (doubao-seedream-*). Kept separate from SeedreamFamily so domestic
// upstream aliases do not alter public catalog or pricebook semantics.
func SeedreamUpstreamFamily(model string) string {
	if family := SeedreamFamily(model); family != "" {
		return family
	}
	switch model {
	case "doubao-seedream-5-5-261028":
		return "5.5"
	case "doubao-seedream-5-0-pro-260628":
		return "pro"
	case "doubao-seedream-5-0-flash-260915":
		return "flash"
	case "doubao-seedream-5-0-lite-260128", "doubao-seedream-5-0-260128":
		return "lite"
	case "doubao-seedream-4-5-251128":
		return "4.5"
	case "doubao-seedream-4-0-250828":
		return "4.0"
	}
	return ""
}

// ResolveSeedreamFamily resolves the Seedream model family for a relay route,
// preferring the public/origin model name and falling back to the upstream
// model name (for pre-mapping or direct upstream callers).
func ResolveSeedreamFamily(originModel, upstreamModel string) string {
	if family := SeedreamFamily(originModel); family != "" {
		return family
	}
	return SeedreamUpstreamFamily(upstreamModel)
}

// SeedreamRouteFamily validates whether mapping originModel to upstreamModel
// stays within the same Seedream family. It allows an empty upstream (unmapped),
// a matching BytePlus/domestic upstream ID, or an explicit Ark endpoint ID
// ("ep-*"), and rejects cross-family or unknown non-endpoint mappings.
func SeedreamRouteFamily(originModel, upstreamModel string) (string, bool) {
	originFamily := SeedreamFamily(originModel)
	if originFamily == "" {
		return "", false
	}
	upstream := strings.TrimSpace(upstreamModel)
	if upstream == "" || strings.HasPrefix(upstream, "ep-") {
		return originFamily, true
	}
	if SeedreamUpstreamFamily(upstream) == originFamily {
		return originFamily, true
	}
	return "", false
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
