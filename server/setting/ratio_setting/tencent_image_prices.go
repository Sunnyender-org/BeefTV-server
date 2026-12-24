package ratio_setting

import (
	"crypto/sha256"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"math"
)

// One copy binds output, reference fees and receipt version to one pricebook.
func imageFixedPriceSnapshot(bookID string) (func(string) (float64, bool), string, string) {
	var snapshot any
	var fixed func(string) (float64, bool)
	currency := "USD"
	switch bookID {
	case GlobalUSDPricebookID:
		prices := GetGlobalUSDPricebookCopy()
		snapshot = prices
		fixed = func(key string) (float64, bool) {
			p, ok := prices[key]
			return p.PerRequestUSD, ok && p.Mode == GlobalUSDPriceModeRequest
		}
	case WorkBuddyCNYPricebookID:
		currency = "CNY"
		prices := GetWorkBuddyCNYPricebookCopy()
		snapshot = prices
		fixed = func(key string) (float64, bool) {
			p, ok := prices[key]
			if ok && p.FixedCNY != nil {
				return *p.FixedCNY, true
			}
			return 0, false
		}
	case EnterpriseCNYPricebookID:
		currency = "CNY"
		prices := EnterpriseCNYPricebookCopy()
		snapshot = prices
		fixed = func(key string) (float64, bool) {
			p, ok := prices[key]
			if ok && p.FixedCNY != nil && p.VideoPricing == nil {
				return *p.FixedCNY, true
			}
			return 0, false
		}
	default:
		prices := GetModelPriceCopy()
		snapshot = prices
		fixed = func(key string) (float64, bool) { p, ok := prices[key]; return p, ok }
	}
	raw, _ := common.Marshal(snapshot)
	return fixed, fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), currency
}

func ResolveImageTierPrice(model, quality, resolution, bookID string, inputs int) (output, reference float64, version, currency string, err error) {
	fixed, version, currency := imageFixedPriceSnapshot(bookID)
	key := model + "/" + quality + "/" + resolution
	output, ok := fixed(key)
	if !ok || output <= 0 || math.IsInf(output, 0) || math.IsNaN(output) {
		return 0, 0, version, currency, fmt.Errorf("image tier price is not configured: %s", key)
	}
	if inputs > 0 {
		reference, ok = fixed(model + "/reference")
		if !ok || reference < 0 || math.IsInf(reference, 0) || math.IsNaN(reference) {
			return 0, 0, version, currency, fmt.Errorf("image input price is not configured: %s", model)
		}
	}
	return output, reference, version, currency, nil
}

// Catalog projection only; this never configures prices or supplier discounts.
func ImagePrices(model, bookID string) *types.ImagePriceTable {
	family := model
	if seedreamFamily := constant.SeedreamFamily(model); seedreamFamily != "" {
		fixed, _, currency := imageFixedPriceSnapshot(bookID)
		table := &types.ImagePriceTable{
			PricebookID:      bookID,
			Currency:         currency,
			Output:           map[string]map[string]float64{},
			LowTierMaxPixels: constant.SeedreamLowTierMaxPixels(seedreamFamily),
			TierMode:         "seedream",
			DefaultQuality:   "standard",
			DefaultSize:      "2K",
		}
		for _, quality := range []string{"standard", "layers"} {
			for _, tier := range []string{"1K", "2K"} {
				if amount, ok := fixed(model + "/" + quality + "/" + tier); ok && amount > 0 {
					if table.Output[quality] == nil {
						table.Output[quality] = map[string]float64{}
					}
					table.Output[quality][tier] = amount
				}
			}
		}
		if amount, ok := fixed(model + "/reference"); ok && amount >= 0 {
			table.Reference = &amount
		}
		if constant.SeedreamChargesReferences(seedreamFamily) {
			freeRefs := 0
			if seedreamFamily == "pro" {
				freeRefs = 1
			}
			table.FreeReferenceImages = &freeRefs
		} else {
			free := 0.0
			table.Reference = &free
		}
		if len(table.Output) == 0 {
			return nil
		}
		return table
	}
	if constant.IsKlingLongImageModel(model) {
		fixed, _, currency := imageFixedPriceSnapshot(bookID)
		table := &types.ImagePriceTable{
			PricebookID:    bookID,
			Currency:       currency,
			Output:         map[string]map[string]float64{},
			DefaultQuality: "ecommerce_medium",
			DefaultSize:    "1K",
		}
		for _, quality := range []string{"webpage", "ecommerce_short", "ecommerce_medium", "ecommerce_long"} {
			for _, tier := range []string{"1K", "2K"} {
				if amount, ok := fixed(model + "/" + quality + "/" + tier); ok && amount > 0 {
					if table.Output[quality] == nil {
						table.Output[quality] = map[string]float64{}
					}
					table.Output[quality][tier] = amount
				}
			}
		}
		if amount, ok := fixed(model + "/reference"); ok && amount >= 0 {
			table.Reference = &amount
		}
		freeRefs := 0
		table.FreeReferenceImages = &freeRefs
		if len(table.Output) == 0 {
			return nil
		}
		return table
	}
	if constant.IsKlingV4ImageModel(model) {
		fixed, _, currency := imageFixedPriceSnapshot(bookID)
		table := &types.ImagePriceTable{
			PricebookID:    bookID,
			Currency:       currency,
			Output:         map[string]map[string]float64{},
			TierMode:       "resolution",
			DefaultQuality: "standard",
			DefaultSize:    "2K",
		}
		for _, tier := range []string{"2K", "4K", "8K"} {
			if amount, ok := fixed(model + "/standard/" + tier); ok && amount > 0 {
				if table.Output["standard"] == nil {
					table.Output["standard"] = map[string]float64{}
				}
				table.Output["standard"][tier] = amount
			}
		}
		if amount, ok := fixed(model + "/reference"); ok && amount >= 0 {
			table.Reference = &amount
		}
		freeRefs := 0
		table.FreeReferenceImages = &freeRefs
		if len(table.Output) == 0 {
			return nil
		}
		return table
	}
	if constant.IsNanoBanana3Model(model) {
		fixed, _, currency := imageFixedPriceSnapshot(bookID)
		table := &types.ImagePriceTable{
			PricebookID:    bookID,
			Currency:       currency,
			Output:         map[string]map[string]float64{},
			TierMode:       "resolution",
			DefaultQuality: "standard",
			DefaultSize:    "1K",
		}
		for _, tier := range []string{"1K", "2K", "4K", "8K"} {
			if amount, ok := fixed(model + "/standard/" + tier); ok && amount > 0 {
				if table.Output["standard"] == nil {
					table.Output["standard"] = map[string]float64{}
				}
				table.Output["standard"][tier] = amount
			}
		}
		if amount, ok := fixed(model + "/reference"); ok && amount >= 0 {
			table.Reference = &amount
		}
		freeRefs := 0
		table.FreeReferenceImages = &freeRefs
		if len(table.Output) == 0 {
			return nil
		}
		return table
	}
	if model == constant.MidjourneyV82Model {
		fixed, _, currency := imageFixedPriceSnapshot(bookID)
		free := 0.0
		table := &types.ImagePriceTable{
			PricebookID:      bookID,
			Currency:         currency,
			Output:           map[string]map[string]float64{},
			Reference:        &free,
			LowTierMaxPixels: 2610000,
			DefaultQuality:   "standard",
			DefaultSize:      "1K",
		}
		for _, tier := range []string{"1K", "2K"} {
			if amount, ok := fixed(model + "/standard/" + tier); ok && amount > 0 {
				if table.Output["standard"] == nil {
					table.Output["standard"] = map[string]float64{}
				}
				table.Output["standard"][tier] = amount
			}
		}
		if len(table.Output) == 0 {
			return nil
		}
		if _, has1K := table.Output["standard"]["1K"]; !has1K {
			if flat, ok := fixed(model); ok && flat > 0 {
				table.Output["standard"]["1K"] = flat
			}
		}
		return table
	}
	if alias := constant.TencentImageFallbackModel(model); alias != "" {
		family = alias
	}
	if constant.TencentImageFamily(family) == "" {
		// Generic 1K/2K area-tiered image pricebook fallback (e.g. DashScope async image models).
		fixed, _, currency := imageFixedPriceSnapshot(bookID)
		output := map[string]float64{}
		for _, tier := range []string{"1K", "2K"} {
			if amount, ok := fixed(model + "/standard/" + tier); ok && amount > 0 {
				output[tier] = amount
			}
		}
		if len(output) == 0 {
			return nil
		}
		defaultSize := "1K"
		if _, has1K := output["1K"]; !has1K {
			defaultSize = "2K"
		}
		table := &types.ImagePriceTable{
			PricebookID:      bookID,
			Currency:         currency,
			Output:           map[string]map[string]float64{"standard": output},
			LowTierMaxPixels: constant.AliAsyncImageLowTierMaxPixels,
			TierMode:         "area_1k_2k",
			DefaultQuality:   "standard",
			DefaultSize:      defaultSize,
		}
		if amount, ok := fixed(model + "/reference"); ok && amount >= 0 {
			table.Reference = &amount
		}
		freeRefs := 0
		table.FreeReferenceImages = &freeRefs
		return table
	}
	fixed, _, currency := imageFixedPriceSnapshot(bookID)
	table := &types.ImagePriceTable{PricebookID: bookID, Currency: currency, Output: map[string]map[string]float64{}, DefaultQuality: "medium", DefaultSize: "1K"}
	if model == "gpt-image-2" {
		table.DefaultQuality = "low"
	} else if constant.TencentImageFallbackModel(model) != "" {
		table.DefaultQuality, table.AutoQuality = "auto", "medium"
	}
	for _, quality := range constant.TencentImageQualities(family) {
		for _, resolution := range []string{"1K", "2K", "4K"} {
			if amount, ok := fixed(model + "/" + quality + "/" + resolution); ok && amount > 0 {
				if table.Output[quality] == nil {
					table.Output[quality] = map[string]float64{}
				}
				table.Output[quality][resolution] = amount
			}
		}
	}
	if amount, ok := fixed(model + "/reference"); ok && amount >= 0 {
		table.Reference = &amount
	}
	if len(table.Output) == 0 {
		return nil
	}
	return table
}
