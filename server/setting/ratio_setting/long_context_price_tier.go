package ratio_setting

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const LongContextPriceTierOptionKey = "LongContextPriceTier"

// LongContextPriceTier raises a model's token prices for the whole request once
// the input context is longer than ThresholdTokens. The ratios multiply the
// model's own base input, output, and cache prices, so one rule composes with
// every pricebook, group ratio, and currency without restating absolute prices.
type LongContextPriceTier = types.LongContextPriceTier

// OpenAI GPT-5.6 / GPT-6 Standard: prompts with more than 272K input tokens
// are priced at 2x input and cache rates and 1.5x output for the full request.
// GPT-5.5 and earlier publish no long-context tier.
// https://developers.openai.com/api/docs/pricing (checked 2026-09-05)
var openAILongContextTier = LongContextPriceTier{ThresholdTokens: 272000, InputRatio: 2, OutputRatio: 1.5, CacheRatio: 2}

var defaultLongContextPriceTier = map[string]LongContextPriceTier{
	"gpt-5.6-sol":   openAILongContextTier,
	"gpt-5.6-terra": openAILongContextTier,
	"gpt-5.6-luna":  openAILongContextTier,
	"gpt-6-astra":   openAILongContextTier,
}

var longContextPriceTierMap = types.NewRWMap[string, LongContextPriceTier]()

func init() {
	longContextPriceTierMap.AddAll(defaultLongContextPriceTier)
}

func validateLongContextPriceTier(model string, tier LongContextPriceTier) error {
	if model == "" || model != strings.TrimSpace(model) {
		return fmt.Errorf("long context tier model names must be non-empty without surrounding whitespace: %q", model)
	}
	if tier.ThresholdTokens <= 0 {
		return fmt.Errorf("long context tier %s.threshold_tokens must be greater than 0", model)
	}
	ratios := map[string]float64{
		"input_ratio":  tier.InputRatio,
		"output_ratio": tier.OutputRatio,
		"cache_ratio":  tier.CacheRatio,
	}
	if tier.CacheCreationRatio != nil {
		ratios["cache_creation_ratio"] = *tier.CacheCreationRatio
	}
	for field, value := range ratios {
		if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > 100 {
			return fmt.Errorf("long context tier %s.%s must be finite and in (0, 100]", model, field)
		}
	}
	return nil
}

// ParseLongContextPriceTier validates an admin-supplied rule table. An empty
// object is a valid "no rules" table; an empty string is treated as unset.
func ParseLongContextPriceTier(jsonStr string) (map[string]LongContextPriceTier, error) {
	parsed := make(map[string]LongContextPriceTier)
	if strings.TrimSpace(jsonStr) == "" {
		return parsed, nil
	}
	if err := common.UnmarshalJsonStr(jsonStr, &parsed); err != nil {
		return nil, fmt.Errorf("long context price tier must be a JSON object: %w", err)
	}
	for model, tier := range parsed {
		if err := validateLongContextPriceTier(model, tier); err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

func UpdateLongContextPriceTierByJSONString(jsonStr string) error {
	if strings.TrimSpace(jsonStr) == "" {
		// A blank option row never comes from the editor; keep the built-in
		// rules instead of silently dropping the surcharge.
		return nil
	}
	parsed, err := ParseLongContextPriceTier(jsonStr)
	if err != nil {
		return err
	}
	canonical, err := common.Marshal(parsed)
	if err != nil {
		return err
	}
	if err := longContextPriceTierMap.UnmarshalJSON(canonical); err != nil {
		return err
	}
	InvalidateExposedDataCache()
	return nil
}

func LongContextPriceTier2JSONString() string {
	return longContextPriceTierMap.MarshalJSONString()
}

func GetLongContextPriceTierCopy() map[string]LongContextPriceTier {
	return longContextPriceTierMap.ReadAll()
}

// ResolveLongContextPriceTier finds the tier for a model, falling back to the
// base model name for compact-suffixed aliases like other pricing maps.
func ResolveLongContextPriceTier(model string) (LongContextPriceTier, bool) {
	if tier, ok := longContextPriceTierMap.Get(model); ok {
		return tier, true
	}
	if baseModel, compact := CompactBaseModelName(model); compact {
		if tier, ok := longContextPriceTierMap.Get(baseModel); ok {
			return tier, true
		}
	}
	return LongContextPriceTier{}, false
}
