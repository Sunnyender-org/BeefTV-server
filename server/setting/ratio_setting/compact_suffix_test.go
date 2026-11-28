package ratio_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func replaceCompactPricingMap(t *testing.T, update func(string) error, values map[string]float64) {
	t.Helper()

	data, err := common.Marshal(values)
	if err != nil {
		t.Fatalf("marshal pricing map: %v", err)
	}
	if err := update(string(data)); err != nil {
		t.Fatalf("replace pricing map: %v", err)
	}
}

func TestGetModelPriceCompactFallbackPrecedence(t *testing.T) {
	previousPrice := ModelPrice2JSONString()
	previousRatio := ModelRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateModelPriceByJSONString(previousPrice); err != nil {
			t.Errorf("restore model price map: %v", err)
		}
		if err := UpdateModelRatioByJSONString(previousRatio); err != nil {
			t.Errorf("restore model ratio map: %v", err)
		}
	})
	replaceCompactPricingMap(t, UpdateModelRatioByJSONString, map[string]float64{})

	const baseModel = "gpt-5.6-pricing-test"
	compactModel := WithCompactModelSuffix(baseModel)

	tests := []struct {
		name   string
		prices map[string]float64
		want   float64
		found  bool
	}{
		{
			name: "exact compact price wins",
			prices: map[string]float64{
				baseModel:               1,
				CompactWildcardModelKey: 2,
				compactModel:            3,
			},
			want:  3,
			found: true,
		},
		{
			name: "compact wildcard wins over base",
			prices: map[string]float64{
				baseModel:               1,
				CompactWildcardModelKey: 2,
			},
			want:  2,
			found: true,
		},
		{
			name: "base price is inherited",
			prices: map[string]float64{
				baseModel: 1,
			},
			want:  1,
			found: true,
		},
		{
			name:   "missing compact and base price stays missing",
			prices: map[string]float64{},
			want:   -1,
			found:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replaceCompactPricingMap(t, UpdateModelPriceByJSONString, tt.prices)
			got, found := GetModelPrice(compactModel, false)
			if found != tt.found || got != tt.want {
				t.Fatalf("GetModelPrice(%q) = (%v, %v), want (%v, %v)", compactModel, got, found, tt.want, tt.found)
			}
		})
	}
}

func TestCompactPricingSpecificityWinsAcrossPriceAndRatio(t *testing.T) {
	previousPrice := ModelPrice2JSONString()
	previousRatio := ModelRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateModelPriceByJSONString(previousPrice); err != nil {
			t.Errorf("restore model price map: %v", err)
		}
		if err := UpdateModelRatioByJSONString(previousRatio); err != nil {
			t.Errorf("restore model ratio map: %v", err)
		}
	})

	const baseModel = "gpt-5.6-mixed-pricing-test"
	compactModel := WithCompactModelSuffix(baseModel)

	tests := []struct {
		name     string
		prices   map[string]float64
		ratios   map[string]float64
		want     float64
		usePrice bool
	}{
		{
			name: "exact price wins at the same scope",
			prices: map[string]float64{
				compactModel: 30,
			},
			ratios: map[string]float64{
				compactModel: 3,
			},
			want:     30,
			usePrice: true,
		},
		{
			name: "exact ratio wins over wildcard and base price",
			prices: map[string]float64{
				baseModel:               10,
				CompactWildcardModelKey: 20,
			},
			ratios: map[string]float64{
				compactModel: 3,
			},
			want:     3,
			usePrice: false,
		},
		{
			name: "wildcard price wins at the same scope",
			prices: map[string]float64{
				baseModel:               10,
				CompactWildcardModelKey: 20,
			},
			ratios: map[string]float64{
				baseModel:               1,
				CompactWildcardModelKey: 2,
			},
			want:     20,
			usePrice: true,
		},
		{
			name: "wildcard ratio wins over base price",
			prices: map[string]float64{
				baseModel: 10,
			},
			ratios: map[string]float64{
				baseModel:               1,
				CompactWildcardModelKey: 2,
			},
			want:     2,
			usePrice: false,
		},
		{
			name: "base price keeps existing price precedence",
			prices: map[string]float64{
				baseModel: 10,
			},
			ratios: map[string]float64{
				baseModel: 1,
			},
			want:     10,
			usePrice: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replaceCompactPricingMap(t, UpdateModelPriceByJSONString, tt.prices)
			replaceCompactPricingMap(t, UpdateModelRatioByJSONString, tt.ratios)
			got, usePrice, exists := GetModelRatioOrPrice(compactModel)
			if !exists || usePrice != tt.usePrice || got != tt.want {
				t.Fatalf("GetModelRatioOrPrice(%q) = (%v, %v, %v), want (%v, %v, true)", compactModel, got, usePrice, exists, tt.want, tt.usePrice)
			}
		})
	}
}

func TestCompactPricingPreservesSuffixDuringModelNormalization(t *testing.T) {
	previousPrice := ModelPrice2JSONString()
	previousRatio := ModelRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateModelPriceByJSONString(previousPrice); err != nil {
			t.Errorf("restore model price map: %v", err)
		}
		if err := UpdateModelRatioByJSONString(previousRatio); err != nil {
			t.Errorf("restore model ratio map: %v", err)
		}
	})

	const normalizedBase = "gpt-4-gizmo-*"
	compactModel := WithCompactModelSuffix("gpt-4-gizmo-customer-model")
	normalizedCompact := WithCompactModelSuffix(normalizedBase)
	replaceCompactPricingMap(t, UpdateModelPriceByJSONString, map[string]float64{
		normalizedBase:    1,
		normalizedCompact: 3,
	})
	replaceCompactPricingMap(t, UpdateModelRatioByJSONString, map[string]float64{})

	got, found := GetModelPrice(compactModel, false)
	if !found || got != 3 {
		t.Fatalf("GetModelPrice(%q) = (%v, %v), want (3, true)", compactModel, got, found)
	}
}

func TestGetModelRatioCompactFallbackPrecedence(t *testing.T) {
	previous := ModelRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateModelRatioByJSONString(previous); err != nil {
			t.Errorf("restore model ratio map: %v", err)
		}
	})

	const baseModel = "gpt-5.6-ratio-test"
	compactModel := WithCompactModelSuffix(baseModel)

	tests := []struct {
		name   string
		ratios map[string]float64
		want   float64
	}{
		{
			name: "exact compact ratio wins",
			ratios: map[string]float64{
				baseModel:               1,
				CompactWildcardModelKey: 2,
				compactModel:            3,
			},
			want: 3,
		},
		{
			name: "compact wildcard wins over base",
			ratios: map[string]float64{
				baseModel:               1,
				CompactWildcardModelKey: 2,
			},
			want: 2,
		},
		{
			name: "base ratio is inherited",
			ratios: map[string]float64{
				baseModel: 1,
			},
			want: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replaceCompactPricingMap(t, UpdateModelRatioByJSONString, tt.ratios)
			got, found, _ := GetModelRatio(compactModel)
			if !found || got != tt.want {
				t.Fatalf("GetModelRatio(%q) = (%v, %v), want (%v, true)", compactModel, got, found, tt.want)
			}
		})
	}
}

func TestCompactAncillaryRatiosInheritBaseModel(t *testing.T) {
	previousCompletion := CompletionRatio2JSONString()
	previousCache := CacheRatio2JSONString()
	previousCreateCache := CreateCacheRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateCompletionRatioByJSONString(previousCompletion); err != nil {
			t.Errorf("restore completion ratio map: %v", err)
		}
		if err := UpdateCacheRatioByJSONString(previousCache); err != nil {
			t.Errorf("restore cache ratio map: %v", err)
		}
		if err := UpdateCreateCacheRatioByJSONString(previousCreateCache); err != nil {
			t.Errorf("restore create-cache ratio map: %v", err)
		}
	})

	const baseModel = "vendor-compact-pricing-test"
	compactModel := WithCompactModelSuffix(baseModel)
	replaceCompactPricingMap(t, UpdateCompletionRatioByJSONString, map[string]float64{
		baseModel: 4,
	})
	replaceCompactPricingMap(t, UpdateCacheRatioByJSONString, map[string]float64{
		baseModel: 0.25,
	})
	replaceCompactPricingMap(t, UpdateCreateCacheRatioByJSONString, map[string]float64{
		baseModel: 1.5,
	})

	if got := GetCompletionRatio(compactModel); got != 4 {
		t.Fatalf("GetCompletionRatio(%q) = %v, want 4", compactModel, got)
	}
	if got, found := GetCacheRatio(compactModel); !found || got != 0.25 {
		t.Fatalf("GetCacheRatio(%q) = (%v, %v), want (0.25, true)", compactModel, got, found)
	}
	if got, found := GetCreateCacheRatio(compactModel); !found || got != 1.5 {
		t.Fatalf("GetCreateCacheRatio(%q) = (%v, %v), want (1.5, true)", compactModel, got, found)
	}

	replaceCompactPricingMap(t, UpdateCompletionRatioByJSONString, map[string]float64{
		baseModel:               4,
		CompactWildcardModelKey: 4.5,
	})
	replaceCompactPricingMap(t, UpdateCacheRatioByJSONString, map[string]float64{
		baseModel:               0.25,
		CompactWildcardModelKey: 0.4,
	})
	replaceCompactPricingMap(t, UpdateCreateCacheRatioByJSONString, map[string]float64{
		baseModel:               1.5,
		CompactWildcardModelKey: 1.8,
	})

	if got := GetCompletionRatio(compactModel); got != 4.5 {
		t.Fatalf("wildcard compact completion ratio = %v, want 4.5", got)
	}
	if got, found := GetCacheRatio(compactModel); !found || got != 0.4 {
		t.Fatalf("wildcard compact cache ratio = (%v, %v), want (0.4, true)", got, found)
	}
	if got, found := GetCreateCacheRatio(compactModel); !found || got != 1.8 {
		t.Fatalf("wildcard compact create-cache ratio = (%v, %v), want (1.8, true)", got, found)
	}

	replaceCompactPricingMap(t, UpdateCompletionRatioByJSONString, map[string]float64{
		baseModel:               4,
		CompactWildcardModelKey: 4.5,
		compactModel:            5,
	})
	replaceCompactPricingMap(t, UpdateCacheRatioByJSONString, map[string]float64{
		baseModel:               0.25,
		CompactWildcardModelKey: 0.4,
		compactModel:            0.5,
	})
	replaceCompactPricingMap(t, UpdateCreateCacheRatioByJSONString, map[string]float64{
		baseModel:               1.5,
		CompactWildcardModelKey: 1.8,
		compactModel:            2,
	})

	if got := GetCompletionRatio(compactModel); got != 5 {
		t.Fatalf("exact compact completion ratio = %v, want 5", got)
	}
	if got, found := GetCacheRatio(compactModel); !found || got != 0.5 {
		t.Fatalf("exact compact cache ratio = (%v, %v), want (0.5, true)", got, found)
	}
	if got, found := GetCreateCacheRatio(compactModel); !found || got != 2 {
		t.Fatalf("exact compact create-cache ratio = (%v, %v), want (2, true)", got, found)
	}
}
