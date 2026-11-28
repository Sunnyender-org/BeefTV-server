package helper

import (
	"github.com/QuantumNous/new-api/common"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelPriceHelperPerCallUsesSavedGlobalPriceInBothModes(t *testing.T) {
	previous := ratio_setting.GlobalUSDPricebook2JSONString()
	groups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previous))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"global-task-call":{"mode":"per_request","per_request_usd":0.08},"global-task-token":{"mode":"token","input_usd":3,"output_usd":12}}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"global":9}`))
	for _, test := range []struct {
		model    string
		perCall  bool
		expected int
	}{
		{"global-task-call", true, common.QuotaFromFloat(0.08 * common.QuotaPerUnit)},
		{"global-task-token", false, common.QuotaFromFloat(1.5 / 2 * common.QuotaPerUnit)},
	} {
		t.Run(test.model, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(nil)
			price, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{UserGroup: "global", UsingGroup: "global", OriginModelName: test.model})
			require.NoError(t, err)
			require.Equal(t, test.perCall, price.UsePrice)
			require.Equal(t, test.expected, price.Quota)
			require.Equal(t, 1.0, price.GroupRatioInfo.GroupRatio)
			require.Equal(t, ratio_setting.GlobalUSDPricebookID, ctx.GetString("pricebook_id"))
			require.Equal(t, ratio_setting.GlobalUSDPricebookVersion(), ctx.GetString("pricing_version"))
			require.Equal(t, "USD", ctx.GetString("billing_currency"))
		})
	}
	ctx, _ := gin.CreateTestContext(nil)
	_, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{UserGroup: "global", UsingGroup: "global", OriginModelName: "unpriced-task"})
	require.ErrorContains(t, err, "not been priced in global_usd_v1")
}

func TestModelPriceHelperUsesIndependentGlobalUSDPricebook(t *testing.T) {
	previous := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"gpt-global":{"mode":"token","input_usd":3,"output_usd":12}}`))

	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{
		UserId:          1,
		UserGroup:       ratio_setting.GlobalUSDPricebookGroup,
		UsingGroup:      ratio_setting.GlobalUSDPricebookGroup,
		OriginModelName: "gpt-global",
	}
	price, err := ModelPriceHelper(ctx, info, 100, &types.TokenCountMeta{MaxTokens: 100})
	require.NoError(t, err)
	require.False(t, price.UsePrice)
	require.InDelta(t, 1.5, price.ModelRatio, 0.000001)
	require.InDelta(t, 4, price.CompletionRatio, 0.000001)
	require.Equal(t, 1.0, price.GroupRatioInfo.GroupRatio)
	require.False(t, price.GroupRatioInfo.HasSpecialRatio)
}

// Token-priced pricebook entries must carry the shared -1 "not per-request"
// sentinel into consume logs; a zero ModelPrice reads as a free per-request
// price in the billing breakdown.
func TestModelPriceHelperTokenPricebooksUseNotPerRequestSentinel(t *testing.T) {
	previousGlobal := ratio_setting.GlobalUSDPricebook2JSONString()
	previousWorkBuddy := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousGlobal))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousWorkBuddy))
	})
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"token-model":{"mode":"token","input_usd":3,"output_usd":12},"call-model":{"mode":"per_request","per_request_usd":0.5}}`))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"token-model":{"input_cny":6,"output_cny":40,"cache_read_cny":0,"cache_write_cny":0}}`))

	for _, group := range []string{ratio_setting.GlobalUSDPricebookGroup, ratio_setting.WorkBuddyCNYPricebookGroup} {
		t.Run(group, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(nil)
			price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
				UserGroup: group, UsingGroup: group, OriginModelName: "token-model",
			}, 100, &types.TokenCountMeta{})
			require.NoError(t, err)
			require.False(t, price.UsePrice)
			require.Equal(t, -1.0, price.ModelPrice)
			require.Greater(t, price.ModelRatio, 0.0)
		})
	}

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: ratio_setting.GlobalUSDPricebookGroup, UsingGroup: ratio_setting.GlobalUSDPricebookGroup, OriginModelName: "call-model",
	}, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.True(t, price.UsePrice)
	require.Equal(t, 0.5, price.ModelPrice)
}

func TestModelPriceHelperFailsClosedForUnpricedGlobalModel(t *testing.T) {
	previous := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{}`))

	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{
		UserId:          1,
		UserGroup:       ratio_setting.GlobalUSDPricebookGroup,
		UsingGroup:      ratio_setting.GlobalUSDPricebookGroup,
		OriginModelName: "domestic-only-model",
	}
	_, err := ModelPriceHelper(ctx, info, 100, &types.TokenCountMeta{})
	require.ErrorContains(t, err, "not been priced in global_usd_v1")
}

func TestDomesticAndGlobalModelPricesDoNotAffectEachOther(t *testing.T) {
	previousPricebook := ratio_setting.GlobalUSDPricebook2JSONString()
	previousModelRatios := ratio_setting.ModelRatio2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousPricebook))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModelRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"shared-model":{"mode":"token","input_usd":2,"output_usd":6}}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"shared-model":9}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"global":7}`))

	ctx, _ := gin.CreateTestContext(nil)
	globalPrice, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "global", UsingGroup: "global", OriginModelName: "shared-model",
	}, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.InDelta(t, 1, globalPrice.ModelRatio, 0.000001)
	require.InDelta(t, 3, globalPrice.CompletionRatio, 0.000001)
	require.InDelta(t, 1, globalPrice.GroupRatioInfo.GroupRatio, 0.000001)

	domesticPrice, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "default", OriginModelName: "shared-model",
	}, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.InDelta(t, 9, domesticPrice.ModelRatio, 0.000001)
	require.NotEqual(t, globalPrice.ModelRatio, domesticPrice.ModelRatio)
}
