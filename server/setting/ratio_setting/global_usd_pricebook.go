package ratio_setting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	GlobalUSDPriceModeVideo     = "video"
)

// GlobalUSDModelPrice is the authoritative USD price fact for one model in
// the global pricebook. Values are USD per 1M units unless mode=per_request or mode=video.
// It deliberately does not reference the domestic CNY price configuration.
type GlobalUSDModelPrice struct {
	PricingMode       string        `json:"pricing_mode,omitempty"`
	Mode              string        `json:"mode"`
	PricingMultiplier *float64      `json:"pricing_multiplier,omitempty"`
	ReferenceVersion  string        `json:"reference_version,omitempty"`
	ReferenceKey      string        `json:"reference_key,omitempty"`
	InputUSD          float64       `json:"input_usd,omitempty"`
	OutputUSD         float64       `json:"output_usd,omitempty"`
	CacheReadUSD      *float64      `json:"cache_read_usd,omitempty"`
	CacheWriteUSD     *float64      `json:"cache_write_usd,omitempty"`
	ImageInputUSD     *float64      `json:"image_input_usd,omitempty"`
	AudioInputUSD     *float64      `json:"audio_input_usd,omitempty"`
	AudioOutputUSD    *float64      `json:"audio_output_usd,omitempty"`
	RenderUSDPerMin   *float64      `json:"render_usd_per_min,omitempty"`
	PerRequestUSD     float64       `json:"per_request_usd,omitempty"`
	VideoPricing      *VideoPricing `json:"video_pricing,omitempty"`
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
		"audio_output_usd": price.AudioOutputUSD, "render_usd_per_min": price.RenderUSDPerMin,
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
		if price.VideoPricing != nil {
			return fmt.Errorf("global USD token price %s cannot set video_pricing", model)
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
		if price.VideoPricing != nil {
			return fmt.Errorf("global USD per-request price %s cannot set video_pricing", model)
		}
		if price.CacheReadUSD != nil || price.CacheWriteUSD != nil || price.ImageInputUSD != nil ||
			price.AudioInputUSD != nil || price.AudioOutputUSD != nil || price.RenderUSDPerMin != nil {
			return fmt.Errorf("global USD per-request price %s cannot set token component prices", model)
		}
	case GlobalUSDPriceModeVideo:
		if price.VideoPricing == nil {
			return fmt.Errorf("global USD video price %s requires video_pricing", model)
		}
		if price.InputUSD != 0 || price.OutputUSD != 0 || price.PerRequestUSD != 0 {
			return fmt.Errorf("global USD video price %s cannot set token or per_request prices", model)
		}
		if price.CacheReadUSD != nil || price.CacheWriteUSD != nil || price.ImageInputUSD != nil ||
			price.AudioInputUSD != nil || price.AudioOutputUSD != nil || price.RenderUSDPerMin != nil {
			return fmt.Errorf("global USD video price %s cannot set token component prices", model)
		}
		if price.VideoPricing.FalReference != nil {
			return fmt.Errorf("global USD video price %s cannot set CNY fal_reference invoice metadata", model)
		}
		if err := validateVideoPricing(model, price.VideoPricing); err != nil {
			return err
		}
	default:
		return fmt.Errorf("global USD price %s.mode must be %q, %q, or %q", model, GlobalUSDPriceModeToken, GlobalUSDPriceModeRequest, GlobalUSDPriceModeVideo)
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

// ParseGlobalUSDPricebookResilient validates each model entry independently
// so a single malformed entry in DB cannot wipe out the rest of the catalog on startup.
func ParseGlobalUSDPricebookResilient(jsonStr string) (map[string]GlobalUSDModelPrice, map[string]error, error) {
	var entries map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(jsonStr, &entries); err != nil {
		return nil, nil, fmt.Errorf("global USD pricebook must be a JSON object: %w", err)
	}
	if entries == nil {
		return nil, nil, fmt.Errorf("global USD pricebook must be a JSON object")
	}
	valid := make(map[string]GlobalUSDModelPrice, len(entries))
	skipped := make(map[string]error)
	for model, raw := range entries {
		var price GlobalUSDModelPrice
		if err := common.UnmarshalJsonStr(string(raw), &price); err != nil {
			skipped[model] = err
			continue
		}
		if err := validateGlobalUSDModelPrice(model, price); err != nil {
			skipped[model] = err
			continue
		}
		valid[model] = price
	}
	return valid, skipped, nil
}

func UpdateGlobalUSDPricebookResilient(jsonStr string) (map[string]error, error) {
	valid, skipped, err := ParseGlobalUSDPricebookResilient(jsonStr)
	if err != nil {
		return nil, err
	}
	if len(valid) == 0 && len(skipped) > 0 {
		return skipped, fmt.Errorf("global USD pricebook contains no valid entries (%d skipped)", len(skipped))
	}
	encoded, err := common.Marshal(valid)
	if err != nil {
		return skipped, err
	}
	return skipped, globalUSDPricebook.UnmarshalJSON(encoded)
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

func GlobalUSDPricebookEnabled() bool {
	return globalUSDPricebook.Len() > 0
}

func GetGlobalUSDModelPrice(model string) (GlobalUSDModelPrice, bool) {
	if model == constant.MidjourneyV82Model {
		if price, ok := globalUSDPricebook.Get(model + "/standard/1K"); ok {
			return price, true
		}
	}
	return globalUSDPricebook.Get(constant.ImageDefaultPriceKey(model))
}

func ResolveGlobalUSDVideoModel(name string) (VideoModelSpec, bool) {
	price, ok := globalUSDPricebook.Get(name)
	if !ok || price.Mode != GlobalUSDPriceModeVideo || price.VideoPricing == nil {
		return VideoModelSpec{}, false
	}
	return resolveVideoModelFromPricing(name, price.VideoPricing)
}

func ResolveGlobalUSDModelPrice(model string) (GlobalUSDResolvedPrice, bool) {
	price, ok := GetGlobalUSDModelPrice(model)
	if !ok || price.Mode == GlobalUSDPriceModeVideo {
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
