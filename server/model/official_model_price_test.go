package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

func TestDefaultOfficialModelPricesUsesUSDExchangeRate(t *testing.T) {
	oldRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.8
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = oldRate
	})

	prices := DefaultOfficialModelPrices()
	fable, ok := prices["claude-fable-5"]
	if !ok {
		t.Fatal("expected claude-fable-5 default price")
	}
	if fable.Input != 68 {
		t.Fatalf("expected fable input price 68, got %v", fable.Input)
	}
	if fable.Output != 340 {
		t.Fatalf("expected fable output price 340, got %v", fable.Output)
	}

	expectedGPT56 := map[string]OfficialModelPrice{
		"gpt-6-astra":   {Input: 68, Output: 340},
		"gpt-5.6-sol":   {Input: 27.2, Output: 136},
		"gpt-5.6-terra": {Input: 13.6, Output: 81.6},
		"gpt-5.6-luna":  {Input: 1.36, Output: 8.16},
	}
	for modelName, expected := range expectedGPT56 {
		actual, ok := prices[modelName]
		if !ok {
			t.Fatalf("expected %s default price", modelName)
		}
		if actual.Input != expected.Input || actual.Output != expected.Output {
			t.Fatalf("unexpected %s price: got %+v, want input=%v output=%v", modelName, actual, expected.Input, expected.Output)
		}
		if actual.Source == "" {
			t.Fatalf("expected %s official source", modelName)
		}
	}

	grok45, ok := prices["grok-4.5"]
	if !ok {
		t.Fatal("expected grok-4.5 default price")
	}
	if grok45.Input != 13.6 || grok45.Output != 40.8 {
		t.Fatalf("unexpected grok-4.5 price: %+v", grok45)
	}
	if grok45.Source != "https://docs.x.ai/developers/models/grok-4.5" {
		t.Fatalf("unexpected grok-4.5 source: %q", grok45.Source)
	}
	if p, ok := prices["grok-4.6"]; !ok || p.Input != 13.6 || p.Output != 40.8 || p.Source != "https://docs.x.ai/developers/pricing" {
		t.Fatalf("grok-4.6 must use the reviewed official reference: %+v", p)
	}
	// grok-4.7 keeps the grok-4.6 reference on owner decision, and the fast SKU
	// is referenced at 2x that reference.
	if p, ok := prices["grok-4.7"]; !ok || p.Input != 13.6 || p.Output != 40.8 {
		t.Fatalf("grok-4.7 must mirror the grok-4.6 reference: %+v", p)
	}
	if p, ok := prices["grok-4.7-build-fast"]; !ok || p.Input != 27.2 || p.Output != 81.6 {
		t.Fatalf("grok-4.7-build-fast must be referenced at 2x grok-4.7: %+v", p)
	}
	gemini, ok := prices["gemini-3.1-pro"]
	if !ok {
		t.Fatal("expected gemini-3.1-pro default price")
	}
	if gemini.Input != 13.6 || gemini.Output != 81.6 {
		t.Fatalf("unexpected gemini-3.1-pro price: %+v", gemini)
	}
	if gemini.Source == "" || !strings.Contains(gemini.Source, "ai.google.dev/gemini-api/docs/pricing") {
		t.Fatalf("unexpected gemini-3.1-pro source: %q", gemini.Source)
	}
}

func TestGetOfficialModelPricesUsesSavedOptionAsCompleteOverride(t *testing.T) {
	oldMap := common.OptionMap
	common.OptionMap = map[string]string{
		OfficialModelPricesOptionKey: `{"claude-fable-5":{"input":68,"output":330}}`,
	}
	t.Cleanup(func() {
		common.OptionMap = oldMap
	})

	prices := GetOfficialModelPrices()
	if len(prices) != 1 {
		t.Fatalf("expected saved option to be complete override, got %d prices", len(prices))
	}
	fable := prices["claude-fable-5"]
	if fable.Input != 68 || fable.Output != 330 {
		t.Fatalf("unexpected fable price: %+v", fable)
	}
}

func TestValidateOfficialModelPricesJSONRejectsNegativePrice(t *testing.T) {
	if err := ValidateOfficialModelPricesJSON(`{"model":{"input":-1}}`); err == nil {
		t.Fatal("expected validation error for negative price")
	}
}

func TestValidateOfficialModelPricesJSONAllowsVideoOnlyRates(t *testing.T) {
	if err := ValidateOfficialModelPricesJSON(`{"seedance-2.0":{"video_token_rates":[{"resolution":"720p","output":46,"input":28}]}}`); err != nil {
		t.Fatalf("video-only official prices should be valid: %v", err)
	}
}

func TestOfficialPricesForDisplayAddsSeedanceWhenSavedOverride(t *testing.T) {
	oldMap := common.OptionMap
	common.OptionMap = map[string]string{
		OfficialModelPricesOptionKey: `{"claude-fable-5":{"input":68,"output":330}}`,
	}
	t.Cleanup(func() {
		common.OptionMap = oldMap
	})

	if _, ok := GetOfficialModelPrices()["seedance-2.0"]; ok {
		t.Fatal("saved option must stay a complete override for GetOfficialModelPrices")
	}

	prices := OfficialPricesForDisplay()
	seedance, ok := OfficialPriceForModel("seedance-2.0", prices)
	if !ok {
		t.Fatal("expected Seedance official video rates on the display map")
	}
	if len(seedance.VideoTokenRates) == 0 {
		t.Fatal("expected Seedance video token rates")
	}
	var found720 bool
	for _, rate := range seedance.VideoTokenRates {
		if rate.Resolution == "720p" {
			found720 = true
			if rate.Output != 46 || rate.Input != 28 {
				t.Fatalf("unexpected 720p official rate: %+v", rate)
			}
		}
	}
	if !found720 {
		t.Fatal("expected 720p official Seedance rate")
	}
	second := OfficialVideoSecondCNY(46, "720p")
	if second == nil || *second != 0.9936 {
		t.Fatalf("expected 720p official second price 0.9936, got %v", second)
	}
	fable := prices["claude-fable-5"]
	if fable.Input != 68 || fable.Output != 330 {
		t.Fatalf("display map must keep the saved text price: %+v", fable)
	}
}

func TestFilterOfficialModelPricesKeepsCatalogAlias(t *testing.T) {
	filtered := FilterOfficialModelPricesByPricing(
		map[string]OfficialModelPrice{
			"doubao-seedance-2-0-260128": {VideoTokenRates: []OfficialVideoTokenRate{{Resolution: "720p", Output: 46, Input: 28}}},
		},
		[]Pricing{{ModelName: "seedance-2.0"}},
	)
	price, ok := filtered["seedance-2.0"]
	if !ok || len(price.VideoTokenRates) != 1 {
		t.Fatalf("catalog alias should keep official video rates: %+v", filtered)
	}
}

func TestValidateAndMergePerSecondAndPerRequestOfficialPrices(t *testing.T) {
	if err := ValidateOfficialModelPricesJSON(`{"minimax-h3-beeftv":{"per_second":{"480p":0.33907,"768p":0.406884},"source":"https://fal.ai/models/minimax/h3/text-to-video"},"hy-image-v3":{"per_request":0.2}}`); err != nil {
		t.Fatalf("expected per_second and per_request official prices to be valid: %v", err)
	}
	if err := ValidateOfficialModelPricesJSON(`{"bad-sec":{"per_second":{"480p":0}}}`); err == nil {
		t.Fatal("expected zero per_second price to be rejected")
	}
	if err := ValidateOfficialModelPricesJSON(`{"bad-req":{"per_request":-0.5}}`); err == nil {
		t.Fatal("expected negative per_request price to be rejected")
	}

	oldMap := common.OptionMap
	oldRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.7814
	common.OptionMap = map[string]string{
		OfficialModelPricesOptionKey: `{"minimax-h3-beeftv":{"per_second":{"480p":0.297,"768p":0.375},"source":"https://custom.example/h3"}}`,
	}
	t.Cleanup(func() {
		common.OptionMap = oldMap
		operation_setting.USDExchangeRate = oldRate
	})

	prices := OfficialPricesForDisplay()
	// Admin override wins for minimax-h3-beeftv
	h3Beef := prices["minimax-h3-beeftv"]
	if h3Beef.PerSecond["480p"] != 0.297 || h3Beef.PerSecond["768p"] != 0.375 || h3Beef.Source != "https://custom.example/h3" {
		t.Fatalf("expected saved override to take precedence for minimax-h3-beeftv, got %+v", h3Beef)
	}
	// Built-in defaults still populate non-overridden models
	h3Base, ok := prices["minimax-h3"]
	if !ok || h3Base.PerSecond["480p"] <= 0 || h3Base.PerSecond["4k"] <= 0 {
		t.Fatalf("expected built-in per_second prices for minimax-h3, got %+v", h3Base)
	}
	if wan, ok := prices["wan3.0-video"]; !ok || wan.PerSecond["480p"] != 0.30 || wan.PerSecond["1080p"] != 1.20 {
		t.Fatalf("expected built-in per_second prices for wan3.0-video, got %+v", wan)
	}
	if kling, ok := prices["kling-video-v3"]; !ok || kling.PerSecond["720p"] != 0.90 {
		t.Fatalf("expected built-in per_second prices for kling-video-v3, got %+v", kling)
	}
	if qwen, ok := prices["qwen3-tts-beeftv"]; !ok || qwen.Input != 80 {
		t.Fatalf("expected built-in input price for qwen3-tts-beeftv, got %+v", qwen)
	}
	if vsr, ok := prices["flashvsr-plus-beeftv"]; !ok || vsr.PerSecond["1080p"] <= 0 || vsr.PerSecond["4k"] <= 0 {
		t.Fatalf("expected built-in per_second prices for flashvsr-plus-beeftv, got %+v", vsr)
	}
	if m4, ok := prices["minimax-m4"]; !ok || m4.Input != 5 || m4.Output != 20 {
		t.Fatalf("expected built-in official CNY prices (5/20) for minimax-m4, got %+v", m4)
	}
}
