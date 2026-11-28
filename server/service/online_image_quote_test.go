package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"math"
	"testing"
)

func TestOnlineImageQuoteMatchesReservationAndUsagePricing(t *testing.T) {
	for _, tc := range []struct {
		name        string
		price       types.PriceData
		quota       int64
		approximate bool
		fails       bool
	}{
		{name: "fixed price reserve floor", price: types.PriceData{UsePrice: true, ModelPrice: 0.02, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 2}}, quota: int64(common.QuotaFromFloat(0.04 * common.QuotaPerUnit))},
		{name: "canonical token sentinel", price: types.PriceData{ModelPrice: -1, ModelRatio: 2, QuotaToPreConsume: 3000, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}, quota: 3000, approximate: true},
		{name: "free", price: types.PriceData{FreeModel: true}},
		{name: "unknown not free", price: types.PriceData{}, fails: true},
		{name: "negative fixed price", price: types.PriceData{UsePrice: true, ModelPrice: -1}, fails: true},
		{name: "nan", price: types.PriceData{ModelPrice: math.NaN()}, fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quota, approximate, err := OnlineExperienceImageReservationEstimate(tc.price)
			if tc.fails {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.quota, quota)
			require.Equal(t, tc.approximate, approximate)
		})
	}
	// The same token sentinel must remain valid at settlement with actual usage.
	actual, err := calculateOnlineExperienceImageActualQuota(OnlineExperienceTaskPricingSnapshot{ModelPrice: -1, ModelRatio: 2, GroupRatio: 1, CompletionRatio: 3}, dto.Usage{TotalTokens: 30, PromptTokens: 10, CompletionTokens: 20})
	require.NoError(t, err)
	require.Equal(t, int64(140), actual)
}

func TestOnlineMediaQuoteAmountHonorsPricebookCurrency(t *testing.T) {
	for _, currency := range []string{"USD", "CNY"} {
		got, amount, err := OnlineMediaQuoteAmount(int64(common.QuotaPerUnit), currency, "global.beefapi.com")
		require.NoError(t, err)
		require.Equal(t, currency, got)
		require.Equal(t, float64(1), amount)
	}
	_, _, err := OnlineMediaQuoteAmount(-1, "CNY", "beefapi.com")
	require.Error(t, err)
}
