package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newLongContextTestContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	return ctx
}

func gptTierPriceData() types.PriceData {
	return types.PriceData{
		ModelRatio:         1,
		CompletionRatio:    5,
		CacheRatio:         0.1,
		CacheCreationRatio: 1.25,
		GroupRatioInfo:     types.GroupRatioInfo{GroupRatio: 1},
	}
}

func TestCalculateTextQuotaSummaryAppliesLongContextTierToWholeRequest(t *testing.T) {
	ctx := newLongContextTestContext(t)
	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "gpt-6-astra",
		PriceData:       gptTierPriceData(),
		StartTime:       time.Now(),
	}
	usage := &dto.Usage{
		PromptTokens:     300000,
		CompletionTokens: 1000,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 100000,
		},
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.NotNil(t, summary.LongContextTier)
	require.Equal(t, 300000, summary.ContextTokens)
	// base 200000*2 + cache 100000*0.1*2 + completion 1000*5*1.5 = 427500
	require.Equal(t, 427500, summary.Quota)
}

func TestCalculateTextQuotaSummaryKeepsBaseTierAtOrBelowThreshold(t *testing.T) {
	ctx := newLongContextTestContext(t)
	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "gpt-6-astra",
		PriceData:       gptTierPriceData(),
		StartTime:       time.Now(),
	}
	usage := &dto.Usage{PromptTokens: 272000, CompletionTokens: 1000}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.Nil(t, summary.LongContextTier)
	require.Equal(t, 272000, summary.ContextTokens)
	require.Equal(t, 272000+1000*5, summary.Quota)
}

func TestCalculateTextQuotaSummaryLongContextTierIgnoresUnconfiguredModels(t *testing.T) {
	ctx := newLongContextTestContext(t)
	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "gpt-4o",
		PriceData:       gptTierPriceData(),
		StartTime:       time.Now(),
	}
	usage := &dto.Usage{PromptTokens: 500000, CompletionTokens: 0}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.Nil(t, summary.LongContextTier)
	require.Equal(t, 500000, summary.Quota)
}

func TestCalculateTextQuotaSummaryLongContextTierCountsClaudeCacheAsContext(t *testing.T) {
	previous := ratio_setting.LongContextPriceTier2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateLongContextPriceTierByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateLongContextPriceTierByJSONString(
		`{"claude-opus-4-6":{"threshold_tokens":200000,"input_ratio":2,"output_ratio":1.5,"cache_ratio":2}}`,
	))

	ctx := newLongContextTestContext(t)
	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:             types.RelayFormatClaude,
		FinalRequestRelayFormat: types.RelayFormatClaude,
		OriginModelName:         "claude-opus-4-6",
		PriceData:               gptTierPriceData(),
		StartTime:               time.Now(),
	}
	// Anthropic input_tokens excludes cache: 50K fresh + 180K cache read is a
	// 230K context, so the request must still land on the long context tier.
	usage := &dto.Usage{
		PromptTokens:     50000,
		CompletionTokens: 1000,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 180000,
		},
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.NotNil(t, summary.LongContextTier)
	require.Equal(t, 230000, summary.ContextTokens)
	// fresh 50000*2 + cache 180000*0.1*2 + completion 1000*5*1.5 = 143500
	require.Equal(t, 143500, summary.Quota)
}

func TestEnterpriseLongContextSettlementUsesFrozenPolicy(t *testing.T) {
	old := ratio_setting.LongContextPriceTier2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateLongContextPriceTierByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateLongContextPriceTierByJSONString(`{"gpt-6-astra":{"threshold_tokens":1,"input_ratio":99,"output_ratio":99,"cache_ratio":99}}`))
	p := gptTierPriceData()
	p.LongContextTierFrozen = true
	p.LongContextTier = &types.LongContextPriceTier{ThresholdTokens: 272000, InputRatio: 2, OutputRatio: 1.5, CacheRatio: 2}
	info := &relaycommon.RelayInfo{WalletMarket: "enterprise", RelayFormat: types.RelayFormatOpenAI, OriginModelName: "gpt-6-astra", PriceData: p, StartTime: time.Now()}
	usage := &dto.Usage{PromptTokens: 300000, CompletionTokens: 1000, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 100000}}
	summary := calculateTextQuotaSummary(newLongContextTestContext(t), info, usage)
	require.Equal(t, 427500, summary.Quota)
	info.PriceData.LongContextTier = nil
	summary = calculateTextQuotaSummary(newLongContextTestContext(t), info, usage)
	require.Nil(t, summary.LongContextTier)
	require.Equal(t, 215000, summary.Quota)
}

func TestLongContextIndependentCacheWrites(t *testing.T) {
	old := ratio_setting.LongContextPriceTier2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateLongContextPriceTierByJSONString(old)) })
	for _, tc := range []struct {
		model         string
		cache, output float64
		longQuota     int
	}{
		{"gpt-5.5", 2, 1.5, 432500},
		{"gpt-6-sol", 2.5, 2, 440000},
		{"gpt-6.1-sol", 3, 2, 445000},
	} {
		t.Run(tc.model, func(t *testing.T) {
			writeRatio := 2.0
			tier := types.LongContextPriceTier{ThresholdTokens: 272000, InputRatio: 2, OutputRatio: tc.output, CacheRatio: tc.cache, CacheCreationRatio: &writeRatio}
			raw, err := common.Marshal(map[string]types.LongContextPriceTier{tc.model: tier})
			require.NoError(t, err)
			require.NoError(t, ratio_setting.UpdateLongContextPriceTierByJSONString(string(raw)))
			for _, market := range []string{"domestic", "global"} {
				for _, threshold := range []int{272000, 300000} {
					info := &relaycommon.RelayInfo{WalletMarket: market, RelayFormat: types.RelayFormatOpenAI, OriginModelName: tc.model, PriceData: gptTierPriceData(), StartTime: time.Now()}
					usage := &dto.Usage{PromptTokens: threshold, CompletionTokens: 1000, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 100000, CachedCreationTokens: 10000}}
					summary := calculateTextQuotaSummary(newLongContextTestContext(t), info, usage)
					want := tc.longQuota
					if threshold == 272000 {
						want = 189500
						require.Nil(t, summary.LongContextTier)
					}
					require.Equal(t, want, summary.Quota, market)
				}
			}
			// Omitted write multiplier must retain the old shared-cache behavior.
			tier.CacheCreationRatio = nil
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, OriginModelName: tc.model, PriceData: gptTierPriceData(), StartTime: time.Now()}
			info.PriceData.LongContextTierFrozen = true
			info.PriceData.LongContextTier = &tier
			usage := &dto.Usage{PromptTokens: 300000, CompletionTokens: 1000, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 100000, CachedCreationTokens: 10000}}
			summary := calculateTextQuotaSummary(newLongContextTestContext(t), info, usage)
			require.Equal(t, tc.longQuota+int(12500*(tc.cache-2)), summary.Quota)
		})
	}
}
