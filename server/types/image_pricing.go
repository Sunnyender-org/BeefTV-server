package types

// ImagePricing freezes the requested contract and the per-request reference
// charge. ModelPrice remains the per-output price used by existing settlement.
type ImagePricing struct {
	OutputTierPrices map[string]float64 `json:"output_tier_prices,omitempty"`
	PricebookID      string             `json:"pricebook_id,omitempty"`
	PricingVersion   string             `json:"pricing_version"`
	Currency         string             `json:"currency"`
	TierMode         string             `json:"tier_mode,omitempty"`
	OutputPrice      float64            `json:"output_price"`
	Model            string             `json:"model"`
	Quality          string             `json:"quality"`
	Size             string             `json:"size"`
	Resolution       string             `json:"resolution"`
	ReferenceCount   int                `json:"reference_count"`
	ReferencePrice   float64            `json:"reference_price"`
	OutputCount      int                `json:"output_count"`
}

// Values use the containing pricebook's currency; only configured tiers appear.
type ImagePriceTable struct {
	PricebookID         string                        `json:"pricebook_id,omitempty"`
	Currency            string                        `json:"currency"`
	Output              map[string]map[string]float64 `json:"output"`
	Reference           *float64                      `json:"reference,omitempty"`
	FreeReferenceImages *int                          `json:"free_reference_images,omitempty"`
	LowTierMaxPixels    int64                         `json:"low_tier_max_pixels,omitempty"`
	TierMode            string                        `json:"tier_mode,omitempty"`
	DefaultQuality      string                        `json:"default_quality"`
	DefaultSize         string                        `json:"default_size"`
	AutoQuality         string                        `json:"auto_quality,omitempty"`
}
