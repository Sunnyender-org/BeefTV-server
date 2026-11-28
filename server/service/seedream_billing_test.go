package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestSeedreamCommonSettlementAppliesActualCountAndReferencesExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		model               string
		price, n, reference float64
		refs, quota         int
	}{
		{"seedream-4-5-251128", .04, 3, 0, 0, 60000},
		{"dola-seedream-5-0-pro-260628", .03375, 2, .003, 2, 36750},
		{"dola-seedream-5-5-261028", .035, 1, .008, 1, 21500},
		{"dola-seedream-5-5-261028", .0275, 2, .008, 2, 35500},
	} {
		c, _ := gin.CreateTestContext(nil)
		info := &relaycommon.RelayInfo{OriginModelName: tc.model, StartTime: time.Now(), PriceData: types.PriceData{UsePrice: true, ModelPrice: tc.price, OtherRatios: map[string]float64{"n": tc.n}, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}, ImagePricing: &types.ImagePricing{Model: tc.model, ReferenceCount: tc.refs, ReferencePrice: tc.reference}}}
		summary := calculateTextQuotaSummary(c, info, &dto.Usage{PromptTokens: 1, CompletionTokens: 32768, TotalTokens: 32769})
		require.Equal(t, tc.quota, summary.Quota)
		require.Equal(t, 500000.0, common.QuotaPerUnit)
	}
}
