package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func TestBuildPublicAiPluginManifestUsesPublicDiscoveryOrigin(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test/")

	manifest := BuildPublicAiPluginManifest()

	if manifest.SchemaVersion != "v1" || manifest.NameForModel != "beefapi" {
		t.Fatalf("unexpected manifest identity: %+v", manifest)
	}
	if manifest.Auth["type"] != "none" {
		t.Fatalf("unexpected auth: %+v", manifest.Auth)
	}
	if manifest.API.Type != "openapi" || manifest.API.URL != "https://example.test/openapi.json" || manifest.API.IsUserAuthenticated {
		t.Fatalf("unexpected api metadata: %+v", manifest.API)
	}
	if manifest.PricingJSON != "https://example.test/pricing.json" {
		t.Fatalf("unexpected pricing_json: %s", manifest.PricingJSON)
	}
	if manifest.LlmsTxt != "https://example.test/llms.txt" {
		t.Fatalf("unexpected llms_txt: %s", manifest.LlmsTxt)
	}
}

func TestBuildPublicPricingModelsIncludesVideoPriceLadder(t *testing.T) {
	previous := ratio_setting.VideoPriceLadder2JSONString()
	t.Cleanup(func() { _ = ratio_setting.UpdateVideoPriceLadderByJSONString(previous) })
	if err := ratio_setting.UpdateVideoPriceLadderByJSONString(
		`{"grok-imagine-video-1.5":{"480p_cny":0.6,"720p_cny":1.05,"1080p_cny":1.875,"reference_image_cny":0.08}}`,
	); err != nil {
		t.Fatal(err)
	}

	models := buildPublicPricingModels([]model.Pricing{{
		ModelName:   "grok-imagine-video-1.5",
		QuotaType:   1,
		ModelPrice:  1.2,
		EnableGroup: []string{"grok"},
	}}, map[string]string{"grok": "Grok"}, map[string]float64{"grok": 0.4}, buildPublicPricingCurrency())
	if len(models) != 1 || models[0].VideoPriceLadder == nil {
		t.Fatalf("video ladder missing: %+v", models)
	}
	ladder := models[0].VideoPriceLadder
	if ladder.Price480pCNY != 0.6 || ladder.Price720pCNY != 1.05 || ladder.Price1080pCNY != 1.875 {
		t.Fatalf("unexpected video ladder: %+v", ladder)
	}
	if ladder.Unit != "second" || ladder.MaxDurationSeconds != 15 || ladder.MaxReferenceDurationSeconds != 10 {
		t.Fatalf("unexpected video ladder contract: %+v", ladder)
	}
}

func TestBuildPublicPricingModelsPublishesGrokEditInputPriceAndLimit(t *testing.T) {
	models := buildPublicPricingModels([]model.Pricing{{
		ModelName: ratio_setting.GrokVideoModel, QuotaType: 1, ModelPrice: 1,
		EnableGroup: []string{"workbuddy"},
	}}, map[string]string{"workbuddy": "WorkBuddy"}, map[string]float64{"workbuddy": 1}, buildPublicPricingCurrency())
	if len(models) != 1 || models[0].VideoPriceLadder == nil {
		t.Fatalf("Grok edit ladder missing: %+v", models)
	}
	ladder := models[0].VideoPriceLadder
	if ladder.Price480pCNY != 0.30 || ladder.Price720pCNY != 0.42 || ladder.ReferenceVideoCNY != 0.06 {
		t.Fatalf("unexpected Grok edit ladder: %+v", ladder)
	}
	if ladder.MaxReferenceDurationSeconds != 8.7 {
		t.Fatalf("unexpected Grok edit duration: %+v", ladder)
	}
}

func TestBuildPublicPricingSnapshotFromSourceFiltersToPublicGroups(t *testing.T) {
	usePublicPricingCNYDisplay(t)

	now := time.Date(2026, 7, 8, 9, 30, 0, 0, time.UTC)
	snapshot := buildPublicPricingSnapshotFromSource(publicPricingSnapshotSource{
		Now: now,
		Pricing: []model.Pricing{
			{
				ModelName:              "private-model",
				EnableGroup:            []string{"private"},
				OwnerBy:                "private-owner",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI},
			},
			{
				ModelName:              "all-model",
				EnableGroup:            []string{"all"},
				VendorID:               1,
				ModelRatio:             1,
				CompletionRatio:        2,
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI},
			},
			{
				ModelName:              "public-model",
				EnableGroup:            []string{"default", "private"},
				VendorID:               2,
				ModelRatio:             3,
				CompletionRatio:        4,
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI},
			},
			{
				ModelName:              "vip-model",
				EnableGroup:            []string{"vip"},
				ModelPrice:             0.5,
				QuotaType:              1,
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIResponse},
			},
		},
		Vendors: []model.PricingVendor{
			{ID: 2, Name: "B"},
			{ID: 1, Name: "A"},
		},
		SupportedEndpoint: map[string]common.EndpointInfo{
			"internal": {Path: "/internal/private", Method: http.MethodPost},
			"openai":   {Path: "/v1/chat/completions", Method: http.MethodPost},
		},
		OfficialModelPrices: map[string]model.OfficialModelPrice{
			"all-model":     {Input: 1, Output: 2},
			"private-model": {Input: 9, Output: 9},
			"public-model":  {Input: 3, Output: 4},
		},
		PublicGroups: map[string]string{
			"default": "默认分组",
			"starter": "Starter",
			"vip":     "vip分组",
		},
		GroupRatio: map[string]float64{
			"default": 1,
			"private": 9,
			"vip":     2,
		},
	})

	if snapshot.SchemaVersion != PublicPricingSnapshotSchemaVersion {
		t.Fatalf("unexpected schema version: %s", snapshot.SchemaVersion)
	}
	if snapshot.GeneratedAt != "2026-07-08T09:30:00Z" {
		t.Fatalf("unexpected generated_at: %s", snapshot.GeneratedAt)
	}
	if !strings.HasPrefix(snapshot.PricingVersion, publicPricingVersionPrefix) || len(snapshot.PricingVersion) != len(publicPricingVersionPrefix)+64 {
		t.Fatalf("unexpected pricing version: %s", snapshot.PricingVersion)
	}
	if snapshot.Currency.PrimaryCurrency != "CNY" || snapshot.Currency.SecondaryCurrency != "USD" {
		t.Fatalf("unexpected currency metadata: %+v", snapshot.Currency)
	}
	if snapshot.Currency.USDToCNY <= 0 || snapshot.Currency.QuotaPerUSD <= 0 || snapshot.Currency.QuotaPerCNY <= 0 {
		t.Fatalf("currency conversion values must be positive: %+v", snapshot.Currency)
	}
	if snapshot.Currency.BaseToPrimaryRate != 1 {
		t.Fatalf("expected public CNY display rate to match page rate 1, got %+v", snapshot.Currency)
	}
	if snapshot.PricingFormula.RatioInputUSDFormula == "" || snapshot.PricingFormula.CNYConversionFormula == "" {
		t.Fatalf("pricing formula missing: %+v", snapshot.PricingFormula)
	}
	if _, ok := snapshot.PublicGroups["private"]; ok {
		t.Fatal("private group leaked into public_groups")
	}
	if _, ok := snapshot.GroupRatio["private"]; ok {
		t.Fatal("private group ratio leaked into group_ratio")
	}
	if ratio, ok := snapshot.GroupRatio["starter"]; !ok || ratio != 1 {
		t.Fatalf("public group without configured ratio should default to 1, got ratio=%v ok=%v", ratio, ok)
	}
	if len(snapshot.Models) != 3 {
		t.Fatalf("expected 3 public models, got %d", len(snapshot.Models))
	}

	expectedNames := []string{"all-model", "public-model", "vip-model"}
	for i, expected := range expectedNames {
		if snapshot.Models[i].ModelName != expected {
			t.Fatalf("model[%d] = %s, want %s", i, snapshot.Models[i].ModelName, expected)
		}
	}
	if _, ok := snapshot.OfficialModelPrices["private-model"]; ok {
		t.Fatal("private model official price leaked into public snapshot")
	}
	if _, ok := snapshot.OfficialModelPrices["all-model"]; !ok {
		t.Fatal("all-group model official price should stay visible")
	}
	if len(snapshot.Vendors) != 2 || snapshot.Vendors[0].ID != 1 || snapshot.Vendors[1].ID != 2 {
		t.Fatalf("vendors should be filtered and sorted by id, got %+v", snapshot.Vendors)
	}
	if _, ok := snapshot.SupportedEndpoint["internal"]; ok {
		t.Fatal("unsupported private endpoint leaked into public snapshot")
	}
	if _, ok := snapshot.SupportedEndpoint["openai"]; !ok {
		t.Fatal("public OpenAI endpoint should stay visible")
	}

	for _, item := range snapshot.Models {
		switch item.ModelName {
		case "all-model":
			if len(item.PriceEstimates) != 3 {
				t.Fatalf("all-group model should expand all public groups, got %+v", item.PriceEstimates)
			}
		case "public-model":
			if len(item.EnableGroups) != 1 || item.EnableGroups[0] != "default" {
				t.Fatalf("public model enable groups should hide private group, got %+v", item.EnableGroups)
			}
			if len(item.PriceEstimates) != 1 {
				t.Fatalf("public model should have one price estimate, got %+v", item.PriceEstimates)
			}
			estimate := item.PriceEstimates[0]
			if estimate.InputCNY == nil || estimate.InputUSD == nil || estimate.OutputCNY == nil || estimate.OutputUSD == nil {
				t.Fatalf("token-ratio estimate should include CNY/USD input/output prices: %+v", estimate)
			}
		case "vip-model":
			if len(item.PriceEstimates) != 1 {
				t.Fatalf("fixed-price model should have one price estimate, got %+v", item.PriceEstimates)
			}
			estimate := item.PriceEstimates[0]
			if estimate.FixedPriceCNY == nil || estimate.FixedPriceUSD == nil {
				t.Fatalf("fixed-price estimate should include CNY/USD fixed prices: %+v", estimate)
			}
		}
	}

	body, err := common.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if bytes.Contains(body, []byte("private-model")) {
		t.Fatal("serialized public snapshot contains private model")
	}
	if bytes.Contains(body, []byte("private-owner")) {
		t.Fatal("serialized public snapshot contains private owner")
	}
	if bytes.Contains(body, []byte(`"enable_groups":["default","private"]`)) {
		t.Fatal("serialized public snapshot contains private enable group")
	}
}

func TestBuildPublicPricingSnapshotMatchesDisplayedCNYAndUSDEquivalent(t *testing.T) {
	usePublicPricingCNYDisplay(t)

	snapshot := buildPublicPricingSnapshotFromSource(publicPricingSnapshotSource{
		Pricing: []model.Pricing{
			{
				ModelName:       "claude-fable-5",
				EnableGroup:     []string{"claude max", "claude aws官转"},
				ModelRatio:      7.5,
				CompletionRatio: 5,
			},
		},
		PublicGroups: map[string]string{
			"claude max":   "最新的claude的模型，确实有点贵",
			"claude aws官转": "claude code全系可用包括fable5",
		},
		GroupRatio: map[string]float64{
			"claude max":   1.5,
			"claude aws官转": 2.6,
		},
	})

	if len(snapshot.Models) != 1 {
		t.Fatalf("expected one model, got %+v", snapshot.Models)
	}
	var maxEstimate *PublicModelPriceEstimate
	for i := range snapshot.Models[0].PriceEstimates {
		if snapshot.Models[0].PriceEstimates[i].Group == "claude max" {
			maxEstimate = &snapshot.Models[0].PriceEstimates[i]
			break
		}
	}
	if maxEstimate == nil {
		t.Fatalf("claude max estimate missing: %+v", snapshot.Models[0].PriceEstimates)
	}
	if maxEstimate.InputCNY == nil || *maxEstimate.InputCNY != 22.5 {
		t.Fatalf("input CNY should match displayed page price 22.5, got %+v", maxEstimate.InputCNY)
	}
	if maxEstimate.OutputCNY == nil || *maxEstimate.OutputCNY != 112.5 {
		t.Fatalf("output CNY should match displayed page price 112.5, got %+v", maxEstimate.OutputCNY)
	}
	if maxEstimate.InputUSD == nil || !floatWithin(*maxEstimate.InputUSD, 3.3179, 0.0001) {
		t.Fatalf("input USD equivalent should be CNY/USD conversion, got %+v", maxEstimate.InputUSD)
	}
	if maxEstimate.OutputUSD == nil || !floatWithin(*maxEstimate.OutputUSD, 16.5895, 0.0001) {
		t.Fatalf("output USD equivalent should be CNY/USD conversion, got %+v", maxEstimate.OutputUSD)
	}
}

func TestBuildPublicPricingCurrencyConvertsUSDDisplayToCNY(t *testing.T) {
	generalSetting := operation_setting.GetGeneralSetting()
	oldDisplayType := generalSetting.QuotaDisplayType
	oldUSDExchangeRate := operation_setting.USDExchangeRate
	generalSetting.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	operation_setting.USDExchangeRate = 6.7814
	t.Cleanup(func() {
		generalSetting.QuotaDisplayType = oldDisplayType
		operation_setting.USDExchangeRate = oldUSDExchangeRate
	})

	currency := buildPublicPricingCurrency()
	if currency.PrimaryCurrency != "CNY" || currency.PrimarySymbol != "¥" {
		t.Fatalf("public GEO pricing should stay CNY-first, got %+v", currency)
	}
	if currency.BaseToPrimaryRate != 6.7814 {
		t.Fatalf("USD display should convert public primary price to CNY, got %+v", currency)
	}
	if !floatWithin(currency.PrimaryToUSD, 1/6.7814, 0.000001) {
		t.Fatalf("unexpected primary_to_usd: %+v", currency)
	}
}

func TestBuildPublicPricingSnapshotKeepsAllGroupWithoutPublicGroups(t *testing.T) {
	usePublicPricingCNYDisplay(t)

	snapshot := buildPublicPricingSnapshotFromSource(publicPricingSnapshotSource{
		Pricing: []model.Pricing{
			{ModelName: "all-model", EnableGroup: []string{"all"}},
			{ModelName: "private-model", EnableGroup: []string{"private"}},
		},
		PublicGroups: map[string]string{},
	})

	if len(snapshot.Models) != 1 {
		t.Fatalf("expected only all-group model, got %d", len(snapshot.Models))
	}
	if snapshot.Models[0].ModelName != "all-model" {
		t.Fatalf("model = %s, want all-model", snapshot.Models[0].ModelName)
	}
	if len(snapshot.Models[0].EnableGroups) != 1 || snapshot.Models[0].EnableGroups[0] != "all" {
		t.Fatalf("all-group model should keep all marker, got %+v", snapshot.Models[0].EnableGroups)
	}
}

func TestPublicPricingVersionIgnoresGeneratedAtAndChangesWithPriceInputs(t *testing.T) {
	usePublicPricingCNYDisplay(t)

	oldLastSync := operation_setting.USDExchangeRateLastSync
	defer func() {
		operation_setting.USDExchangeRateLastSync = oldLastSync
	}()

	source := publicPricingSnapshotSource{
		Now: time.Date(2026, 7, 8, 9, 30, 0, 0, time.UTC),
		Pricing: []model.Pricing{
			{
				ModelName:       "public-model",
				EnableGroup:     []string{"default"},
				ModelRatio:      1,
				CompletionRatio: 2,
			},
		},
		PublicGroups: map[string]string{
			"default": "默认分组",
		},
		GroupRatio: map[string]float64{
			"default": 1,
		},
	}

	first := buildPublicPricingSnapshotFromSource(source)
	source.Now = source.Now.Add(time.Hour)
	second := buildPublicPricingSnapshotFromSource(source)
	if first.PricingVersion != second.PricingVersion {
		t.Fatalf("pricing version should ignore generated_at: %s vs %s", first.PricingVersion, second.PricingVersion)
	}

	operation_setting.USDExchangeRateLastSync = oldLastSync + 3600
	samePriceLaterSync := buildPublicPricingSnapshotFromSource(source)
	if first.PricingVersion != samePriceLaterSync.PricingVersion {
		t.Fatalf("pricing version should ignore FX sync timestamp: %s vs %s", first.PricingVersion, samePriceLaterSync.PricingVersion)
	}

	source.GroupRatio["default"] = 2
	changed := buildPublicPricingSnapshotFromSource(source)
	if first.PricingVersion == changed.PricingVersion {
		t.Fatal("pricing version should change when public price inputs change")
	}
}

func TestGetPublicPricingSnapshotIsCacheableAndUnauthenticated(t *testing.T) {
	usePublicPricingCNYDisplay(t)

	gin.SetMode(gin.TestMode)
	oldBuilder := publicPricingSnapshotBuilder
	publicPricingSnapshotBuilder = func(now time.Time) PublicPricingSnapshot {
		return PublicPricingSnapshot{
			SchemaVersion:   PublicPricingSnapshotSchemaVersion,
			Kind:            PublicPricingSnapshotKind,
			GeneratedAt:     now.UTC().Format(time.RFC3339),
			PricingVersion:  publicPricingVersionPrefix + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			CacheTTLSeconds: PublicPricingCacheTTLSeconds,
			Currency:        buildPublicPricingCurrency(),
			PricingFormula:  buildPublicPricingFormula(),
			Models:          []PublicPricingModel{},
			PublicGroups:    map[string]string{},
			GroupRatio:      map[string]float64{},
		}
	}
	defer func() {
		publicPricingSnapshotBuilder = oldBuilder
	}()

	router := gin.New()
	router.GET("/api/public/pricing", GetPublicPricingSnapshot)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/public/pricing", nil)
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Fatalf("Cache-Control = %q", got)
	}
	var snapshot PublicPricingSnapshot
	if err := common.Unmarshal(recorder.Body.Bytes(), &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snapshot.Kind != PublicPricingSnapshotKind {
		t.Fatalf("kind = %s", snapshot.Kind)
	}
}

func usePublicPricingCNYDisplay(t *testing.T) {
	t.Helper()

	generalSetting := operation_setting.GetGeneralSetting()
	oldDisplayType := generalSetting.QuotaDisplayType
	oldSymbol := generalSetting.CustomCurrencySymbol
	oldCustomRate := generalSetting.CustomCurrencyExchangeRate
	oldUSDExchangeRate := operation_setting.USDExchangeRate

	generalSetting.QuotaDisplayType = operation_setting.QuotaDisplayTypeCustom
	generalSetting.CustomCurrencySymbol = "¥"
	generalSetting.CustomCurrencyExchangeRate = 1
	operation_setting.USDExchangeRate = 6.7814

	t.Cleanup(func() {
		generalSetting.QuotaDisplayType = oldDisplayType
		generalSetting.CustomCurrencySymbol = oldSymbol
		generalSetting.CustomCurrencyExchangeRate = oldCustomRate
		operation_setting.USDExchangeRate = oldUSDExchangeRate
	})
}

func floatWithin(got, want, tolerance float64) bool {
	if got > want {
		return got-want <= tolerance
	}
	return want-got <= tolerance
}
