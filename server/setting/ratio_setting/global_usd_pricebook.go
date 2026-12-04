package ratio_setting

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

const (
	GlobalUSDPricebookOptionKey = "GlobalUSDPricebook"
	GlobalUSDPricebookID        = "global_usd_v1"
	GlobalUSDPricebookGroup     = "global"
	GlobalUSDPriceModeToken     = "token"
	GlobalUSDPriceModeRequest   = "per_request"
)

// GlobalUSDModelPrice is the authoritative USD price fact for one model in
// the global pricebook. Values are USD per 1M units unless mode=per_request.
// It deliberately does not reference the domestic CNY price configuration.
type GlobalUSDModelPrice struct {
	PricingMode       string   `json:"pricing_mode,omitempty"`
	Mode              string   `json:"mode"`
	PricingMultiplier *float64 `json:"pricing_multiplier,omitempty"`
	ReferenceVersion  string   `json:"reference_version,omitempty"`
	ReferenceKey      string   `json:"reference_key,omitempty"`
	InputUSD          float64  `json:"input_usd,omitempty"`
	OutputUSD         float64  `json:"output_usd,omitempty"`
	CacheReadUSD      *float64 `json:"cache_read_usd,omitempty"`
	CacheWriteUSD     *float64 `json:"cache_write_usd,omitempty"`
	ImageInputUSD     *float64 `json:"image_input_usd,omitempty"`
	AudioInputUSD     *float64 `json:"audio_input_usd,omitempty"`
	AudioOutputUSD    *float64 `json:"audio_output_usd,omitempty"`
	PerRequestUSD     float64  `json:"per_request_usd,omitempty"`
}

type GlobalUSDResolvedPrice struct {
	UsePrice             bool
	ModelPrice           float64
	ModelRatio           float64
	CompletionRatio      float64
	CacheRatio           float64
	CacheCreationRatio   float64
	ImageRatio           float64
	AudioRatio           float64
	AudioCompletionRatio float64
}

var globalUSDPricebook = types.NewRWMap[string, GlobalUSDModelPrice]()

func finiteNonNegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func validateOptionalGlobalUSDPrice(model, field string, value *float64) error {
	if value == nil {
		return nil
	}
	if !finiteNonNegative(*value) {
		return fmt.Errorf("global USD price %s.%s must be finite and non-negative", model, field)
	}
	return nil
}

func validateGlobalUSDModelPrice(model string, price GlobalUSDModelPrice) error {
	if model == "" || model != strings.TrimSpace(model) {
		return fmt.Errorf("global USD pricebook model names must be non-empty without surrounding whitespace: %q", model)
	}
	for field, value := range map[string]*float64{
		"cache_read_usd": price.CacheReadUSD, "cache_write_usd": price.CacheWriteUSD,
		"image_input_usd": price.ImageInputUSD, "audio_input_usd": price.AudioInputUSD,
		"audio_output_usd": price.AudioOutputUSD,
	} {
		if err := validateOptionalGlobalUSDPrice(model, field, value); err != nil {
			return err
		}
	}
	if price.PricingMultiplier != nil && (!finiteNonNegative(*price.PricingMultiplier) || *price.PricingMultiplier <= 0) {
		return fmt.Errorf("global USD price %s.pricing_multiplier must be finite and positive", model)
	}
	if price.PricingMode != "" && price.PricingMode != "manual" && price.PricingMode != "multiplier" {
		return fmt.Errorf("global USD price %s.pricing_mode is invalid", model)
	}
	switch price.Mode {
	case GlobalUSDPriceModeToken:
		if !finiteNonNegative(price.InputUSD) || price.InputUSD <= 0 {
			return fmt.Errorf("global USD token price %s.input_usd must be finite and greater than zero", model)
		}
		if !finiteNonNegative(price.OutputUSD) {
			return fmt.Errorf("global USD token price %s.output_usd must be finite and non-negative", model)
		}
		if price.PerRequestUSD != 0 {
			return fmt.Errorf("global USD token price %s cannot set per_request_usd", model)
		}
		if price.AudioOutputUSD != nil && (price.AudioInputUSD == nil || *price.AudioInputUSD <= 0) {
			return fmt.Errorf("global USD token price %s.audio_output_usd requires positive audio_input_usd", model)
		}
	case GlobalUSDPriceModeRequest:
		if !finiteNonNegative(price.PerRequestUSD) || price.PerRequestUSD <= 0 {
			return fmt.Errorf("global USD per-request price %s.per_request_usd must be finite and greater than zero", model)
		}
		if price.InputUSD != 0 || price.OutputUSD != 0 {
			return fmt.Errorf("global USD per-request price %s cannot set token prices", model)
		}
		if price.CacheReadUSD != nil || price.CacheWriteUSD != nil || price.ImageInputUSD != nil ||
			price.AudioInputUSD != nil || price.AudioOutputUSD != nil {
			return fmt.Errorf("global USD per-request price %s cannot set token component prices", model)
		}
	default:
		return fmt.Errorf("global USD price %s.mode must be %q or %q", model, GlobalUSDPriceModeToken, GlobalUSDPriceModeRequest)
	}
	return nil
}

func ParseGlobalUSDPricebook(jsonStr string) (map[string]GlobalUSDModelPrice, error) {
	parsed := make(map[string]GlobalUSDModelPrice)
	if err := common.UnmarshalJsonStr(jsonStr, &parsed); err != nil {
		return nil, fmt.Errorf("global USD pricebook must be a JSON object: %w", err)
	}
	for model, price := range parsed {
		if err := validateGlobalUSDModelPrice(model, price); err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

func UpdateGlobalUSDPricebookByJSONString(jsonStr string) error {
	if _, err := ParseGlobalUSDPricebook(jsonStr); err != nil {
		return err
	}
	return globalUSDPricebook.UnmarshalJSON([]byte(jsonStr))
}

func GlobalUSDPricebook2JSONString() string {
	return globalUSDPricebook.MarshalJSONString()
}

func GetGlobalUSDPricebookCopy() map[string]GlobalUSDModelPrice {
	return globalUSDPricebook.ReadAll()
}

func GetGlobalUSDModelPrice(model string) (GlobalUSDModelPrice, bool) {
	if model == constant.MidjourneyV82Model {
		if price, ok := globalUSDPricebook.Get(model + "/standard/1K"); ok {
			return price, true
		}
	}
	return globalUSDPricebook.Get(constant.ImageDefaultPriceKey(model))
}

func ResolveGlobalUSDModelPrice(model string) (GlobalUSDResolvedPrice, bool) {
	price, ok := GetGlobalUSDModelPrice(model)
	if !ok {
		return GlobalUSDResolvedPrice{}, false
	}
	if price.Mode == GlobalUSDPriceModeRequest {
		return GlobalUSDResolvedPrice{UsePrice: true, ModelPrice: price.PerRequestUSD}, true
	}
	resolved := GlobalUSDResolvedPrice{
		ModelRatio:      price.InputUSD / 2,
		CompletionRatio: price.OutputUSD / price.InputUSD,
		ImageRatio:      1,
	}
	if price.CacheReadUSD != nil {
		resolved.CacheRatio = *price.CacheReadUSD / price.InputUSD
	}
	if price.CacheWriteUSD != nil {
		resolved.CacheCreationRatio = *price.CacheWriteUSD / price.InputUSD
	}
	if price.ImageInputUSD != nil {
		resolved.ImageRatio = *price.ImageInputUSD / price.InputUSD
	}
	if price.AudioInputUSD != nil {
		resolved.AudioRatio = *price.AudioInputUSD / price.InputUSD
		if price.AudioOutputUSD != nil && *price.AudioInputUSD > 0 {
			resolved.AudioCompletionRatio = *price.AudioOutputUSD / *price.AudioInputUSD
		}
	}
	return resolved, true
}

func GlobalUSDPricebookVersion() string {
	raw := GlobalUSDPricebook2JSONString()
	hash := sha256.Sum256([]byte(raw))
	return "sha256:" + hex.EncodeToString(hash[:])
}
