package controller

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestMidjourneyPublicEstimateCountsFourImagesPerRequest(t *testing.T) {
	const perImageUSD = .05972218126050668
	oldGlobal, oldDomestic := globalPublicPricebookBuilder, publicPricingSnapshotBuilder
	t.Cleanup(func() {
		globalPublicPricebookBuilder, publicPricingSnapshotBuilder = oldGlobal, oldDomestic
	})
	globalPublicPricebookBuilder = func() GlobalUSDPublicPricebook {
		return GlobalUSDPublicPricebook{Version: "mj-unit-test", Rows: []GlobalUSDPublicPriceRow{
			buildGlobalUSDPublicPriceRow("midjourney-v8.2", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: perImageUSD}),
			buildGlobalUSDPublicPriceRow("single-image", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: perImageUSD}),
		}}
	}
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot {
		snapshot := PublicPricingSnapshot{}
		for _, name := range []string{"midjourney-v8.2", "single-image"} {
			prices := buildPublicPriceEstimates(model.Pricing{ModelName: name, QuotaType: 1, ModelPrice: .405, EnableGroup: []string{"midjourney"}},
				map[string]string{"midjourney": "Midjourney"}, map[string]float64{"midjourney": 1},
				PublicPricingCurrency{BaseToPrimaryRate: 1, PrimaryToUSD: perImageUSD / .405})
			snapshot.Models = append(snapshot.Models, PublicPricingModel{ModelName: name, PriceEstimates: prices})
		}
		return snapshot
	}
	for _, tc := range []struct {
		name     string
		requests int64
		images   float64
	}{
		{"midjourney-v8.2", 0, 4},
		{"midjourney-v8.2", 1, 4},
		{"midjourney-v8.2", 2, 8},
		{" MIDJOURNEY-V8.2 ", 1, 4},
		{"single-image", 2, 2},
	} {
		input := publicMCPEstimateInput{ModelName: tc.name, Requests: tc.requests}
		_, global, err := globalPublicEstimate(context.Background(), nil, input)
		require.NoError(t, err)
		require.InDelta(t, publicPricingRound(perImageUSD*tc.images), global.TotalUSD, 1e-9)
		_, domestic, err := publicMCPEstimateRequestCost(context.Background(), nil, input)
		require.NoError(t, err)
		require.InDelta(t, .405*tc.images, domestic.TotalCNY, 1e-9)
		// The domestic snapshot rounds each published batch rate to six decimals.
		require.InDelta(t, publicPricingRound(perImageUSD*tc.images), domestic.TotalUSD, 1.1e-6)
		if tc.images >= 4 {
			require.Equal(t, "image", global.Unit)
			require.Contains(t, global.PricingNote, "four images")
			require.Contains(t, domestic.Formula, "4 images/request")
		}
	}
}

func TestMidjourneyBrowserPricingCarriesBatchCountWithoutChangingStoredPrice(t *testing.T) {
	input := []model.Pricing{{ModelName: "midjourney-v8.2", ModelPrice: .405, EnableGroup: []string{"midjourney"}}}
	rows := filterPricingByUsableGroups(input, map[string]string{"midjourney": "Midjourney"})
	require.Len(t, rows, 1)
	require.Equal(t, uint(4), rows[0].ImageCountPerRequest)
	require.Equal(t, .405, rows[0].ModelPrice)
	require.Zero(t, input[0].ImageCountPerRequest)
}
