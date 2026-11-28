package types

// LongContextPriceTier is a billable price rule that can be frozen with a request.
type LongContextPriceTier struct {
	ThresholdTokens    int      `json:"threshold_tokens"`
	InputRatio         float64  `json:"input_ratio"`
	OutputRatio        float64  `json:"output_ratio"`
	CacheRatio         float64  `json:"cache_ratio"`
	CacheCreationRatio *float64 `json:"cache_creation_ratio,omitempty"`
}

func (t LongContextPriceTier) Applies(tokens int) bool {
	return t.ThresholdTokens > 0 && tokens > t.ThresholdTokens
}

// EffectiveCacheCreationRatio preserves legacy rules where reads and writes
// shared one multiplier, while allowing an explicit write multiplier.
func (t LongContextPriceTier) EffectiveCacheCreationRatio() float64 {
	if t.CacheCreationRatio != nil {
		return *t.CacheCreationRatio
	}
	return t.CacheRatio
}
