package controller

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSeedancePublicPriceUsesBillingTiersAndVideoTokenUnit(t *testing.T) {
	item := model.Pricing{
		ModelName: "doubao-seedance-2-0-260128", QuotaType: 0,
		ModelRatio: 27.6, CompletionRatio: 1, EnableGroup: []string{"seedance"},
		VideoTokenPriceTiers: ratio_setting.SeedancePriceTiers("doubao-seedance-2-0-260128"),
	}
	rows := buildPublicPricingModels([]model.Pricing{item}, map[string]string{"seedance": "Seedance"}, map[string]float64{"seedance": 1}, PublicPricingCurrency{BaseToPrimaryRate: 1, PrimaryToUSD: 0.14})
	require.Len(t, rows, 1)
	require.Len(t, rows[0].VideoTokenPriceTiers, 4)
	estimate := rows[0].PriceEstimates[0]
	require.Equal(t, "per_1m_video_tokens", estimate.Unit)
	require.Contains(t, estimate.Formula, "not additive charges")
	require.InDelta(t, 55.2, *estimate.InputCNY, 1e-9)
	require.InDelta(t, 37.2, *estimate.InputCNY*rows[0].VideoTokenPriceTiers[2].VideoRatio, 1e-9)
}

func TestSeedanceGenericTextCostEstimatorRejectsMissingVideoParameters(t *testing.T) {
	previous := publicPricingSnapshotBuilder
	t.Cleanup(func() { publicPricingSnapshotBuilder = previous })
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot {
		return PublicPricingSnapshot{Models: []PublicPricingModel{{
			ModelName: "doubao-seedance-2-0-260128", EnableGroups: []string{"seedance"},
			PriceEstimates: []PublicModelPriceEstimate{{Group: "seedance", Unit: "per_1m_video_tokens"}},
		}}}
	}
	_, _, err := publicMCPEstimateRequestCost(context.Background(), nil, publicMCPEstimateInput{ModelName: "doubao-seedance-2-0-260128", Group: "seedance"})
	require.ErrorContains(t, err, "require resolution and video-input mode")
}

func TestConfiguredSeedancePublicPriceAndMCPUseExactCatalogRates(t *testing.T) {
	rates := []ratio_setting.VideoTokenRate{{Resolution: "720p", OutputCNY: 20, InputCNY: 12}, {Resolution: "2k", OutputCNY: 30, InputCNY: 18}}
	item := model.Pricing{ModelName: "seedance-2.0-self-developed", QuotaType: 0, ModelRatio: 37.5, CompletionRatio: 1,
		EnableGroup: []string{"seedance", "workbuddy"}, GroupVideoTokenPrices: map[string][]ratio_setting.VideoTokenRate{"seedance": rates, "workbuddy": {{Resolution: "720p", OutputCNY: 999, InputCNY: 999}}}}
	rows := buildPublicPricingModels([]model.Pricing{item}, map[string]string{"seedance": "Seedance"}, map[string]float64{"seedance": 0.8}, PublicPricingCurrency{BaseToPrimaryRate: 6.7814, PrimaryToUSD: 1 / 6.7814})
	require.Len(t, rows, 1)
	require.Len(t, rows[0].PriceEstimates, 1)
	require.Equal(t, rates, rows[0].GroupVideoTokenPrices["seedance"])
	require.NotContains(t, rows[0].GroupVideoTokenPrices, "workbuddy")
	require.Zero(t, rows[0].ModelRatio)
	require.Equal(t, "video_tokens", rows[0].QuotaTypeLabel)
	estimate := rows[0].PriceEstimates[0]
	require.Equal(t, "per_1m_video_tokens", estimate.Unit)
	require.Equal(t, 1.0, estimate.GroupRatio)
	require.Nil(t, estimate.InputCNY)
	require.Nil(t, estimate.OutputCNY)
	require.Contains(t, estimate.Formula, "configured CNY prices are final")
	previous := publicPricingSnapshotBuilder
	t.Cleanup(func() { publicPricingSnapshotBuilder = previous })
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot { return PublicPricingSnapshot{Models: rows} }
	_, _, err := publicMCPEstimateRequestCost(context.Background(), nil, publicMCPEstimateInput{ModelName: item.ModelName, Group: "seedance"})
	require.ErrorContains(t, err, "require resolution and video-input mode")
	require.ErrorContains(t, err, "group_video_token_prices")
}
