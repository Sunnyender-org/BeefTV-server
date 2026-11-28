package controller

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestPublicTokenBoxPricingKeepsTwoBillingUnitsSeparate(t *testing.T) {
	usePublicPricingCNYDisplay(t)
	p, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	models := buildPublicPricingModels([]model.Pricing{{ModelName: ratio_setting.TokenBoxVideoModel, QuotaType: 0, ModelRatio: 27.6, CompletionRatio: 1, EnableGroup: []string{"seedance-tokenspace", ratio_setting.TokenBoxVideoGroup}, GroupVideoSecondPrices: map[string]ratio_setting.TokenBoxVideoPrice{ratio_setting.TokenBoxVideoGroup: p}}}, map[string]string{"seedance-tokenspace": "Seedance tokens", ratio_setting.TokenBoxVideoGroup: "Seedance seconds"}, map[string]float64{"seedance-tokenspace": 1, ratio_setting.TokenBoxVideoGroup: 0.1}, buildPublicPricingCurrency())
	require.Len(t, models, 1)
	// Inspect the public JSON contract to exercise the same serialized fields
	// consumed by client discovery, without coupling this test to field names.
	for _, e := range models[0].PriceEstimates {
		if e.Group == ratio_setting.TokenBoxVideoGroup {
			require.Equal(t, "per_second", e.Unit)
			require.Equal(t, 1.0, e.GroupRatio)
			require.NotNil(t, e.VideoSecondPrices)
			require.Nil(t, e.InputCNY)
		} else {
			require.Equal(t, "per_1m_video_tokens", e.Unit)
			require.Nil(t, e.VideoSecondPrices)
			require.InDelta(t, 55.2, *e.InputCNY, 1e-9)
		}
	}
}

func TestPublicMCPDoesNotQuoteVideoSecondsAsZeroTokens(t *testing.T) {
	original := publicPricingSnapshotBuilder
	t.Cleanup(func() { publicPricingSnapshotBuilder = original })
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot {
		return PublicPricingSnapshot{Models: []PublicPricingModel{{ModelName: ratio_setting.TokenBoxVideoModel, PriceEstimates: []PublicModelPriceEstimate{{Group: ratio_setting.TokenBoxVideoGroup, Unit: "per_second", BillingMode: "video_seconds"}}}}}
	}
	_, _, err := publicMCPEstimateRequestCost(context.Background(), nil, publicMCPEstimateInput{ModelName: ratio_setting.TokenBoxVideoModel, Group: ratio_setting.TokenBoxVideoGroup, InputTokens: 1000})
	require.ErrorContains(t, err, "video_second_prices")
}
