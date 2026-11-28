package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelPriceHelperUsesIndependentWorkBuddyCNYPricebook(t *testing.T) {
	previousPricebook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousModelRatios := ratio_setting.ModelRatio2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousPricebook))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModelRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"shared-model":{"input_cny":6,"output_cny":40,"cache_read_cny":1.2,"cache_write_cny":8}}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"shared-model":99}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"workbuddy":7}`))

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "shared-model",
	}, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.False(t, price.UsePrice)
	require.InDelta(t, 3, price.ModelRatio, 0.000001)
	require.InDelta(t, 40.0/6.0, price.CompletionRatio, 0.000001)
	require.InDelta(t, 0.2, price.CacheRatio, 0.000001)
	require.InDelta(t, 1, price.ImageRatio, 0.000001)
	require.InDelta(t, (8.0/6.0)*(6.0/3.75), price.CacheCreation1hRatio, 0.000001)
	require.InDelta(t, 1, price.GroupRatioInfo.GroupRatio, 0.000001)
	require.False(t, price.GroupRatioInfo.HasSpecialRatio)
	require.Equal(t, ratio_setting.WorkBuddyCNYPricebookID, ctx.GetString("pricebook_id"))
	require.Equal(t, "CNY", ctx.GetString("billing_currency"))
	require.EqualValues(t, 3_000_000, int64(1_000_000*price.ModelRatio), "1M input at CNY 6 must charge CNY 6 worth of quota")
}

func TestWorkBuddyEmptyPricebookPreservesLegacyPricing(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousRatios := ratio_setting.ModelRatio2JSONString()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"legacy":3}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"workbuddy":7}`))

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "legacy",
	}, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.InDelta(t, 3, price.ModelRatio, 0.000001)
	require.InDelta(t, 7, price.GroupRatioInfo.GroupRatio, 0.000001)
	require.Empty(t, ctx.GetString("pricebook_id"))
}

func TestModelPriceHelperFailsClosedForMissingWorkBuddyPrice(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"priced":{"input_cny":2,"output_cny":8,"cache_read_cny":0,"cache_write_cny":0}}`))

	ctx, _ := gin.CreateTestContext(nil)
	_, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "missing",
	}, 100, &types.TokenCountMeta{})
	require.ErrorContains(t, err, "not been priced in workbuddy_cny_v1")
}

func TestWorkBuddyPricebookOverridesDomesticPerRequestPrice(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"collision":{"input_cny":6,"output_cny":40,"cache_read_cny":0,"cache_write_cny":0}}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"collision":99}`))

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "collision",
	}, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.False(t, price.UsePrice)
	require.Equal(t, -1.0, price.ModelPrice, "domestic per-request price must not leak; token billing carries the -1 sentinel")
	require.InDelta(t, 3, price.ModelRatio, 0.000001)
}

func TestModelPriceHelperPerCallUsesWorkBuddyFixedCNYPrice(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(
		`{"grok-imagine-video-1.5":{"input_cny":0,"output_cny":0,"fixed_cny":0.48}}`,
	))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"grok-imagine-video-1.5":1.2}`))

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "grok-imagine-video-1.5",
	})
	require.NoError(t, err)
	require.True(t, price.UsePrice)
	require.InDelta(t, 0.48, price.ModelPrice, 0.000001)
	require.Equal(t, 240_000, price.Quota, "one billable unit must charge CNY 0.48, not the operator price")
	require.InDelta(t, 1, price.GroupRatioInfo.GroupRatio, 0.000001)
	require.Equal(t, ratio_setting.WorkBuddyCNYPricebookID, ctx.GetString("pricebook_id"))
	require.Equal(t, "CNY", ctx.GetString("billing_currency"))
}

func TestModelPriceHelperPerCallFailsClosedForUnpricedWorkBuddyTask(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(
		`{"priced":{"input_cny":0,"output_cny":0,"fixed_cny":0.48}}`,
	))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"missing-task-model":1.2}`))

	ctx, _ := gin.CreateTestContext(nil)
	_, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "missing-task-model",
	})
	require.ErrorContains(t, err, "not been priced in workbuddy_cny_v1")
}

func TestModelPriceHelperPerCallUsesVideoLadderWithoutCatalogPrice(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousVideo := ratio_setting.VideoPriceLadder2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateVideoPriceLadderByJSONString(previousVideo))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(
		`{"grok-imagine-video-1.5":{"input_cny":0,"output_cny":0,"fixed_cny":0.48}}`,
	))
	require.NoError(t, ratio_setting.UpdateVideoPriceLadderByJSONString(
		`{"grok-imagine-video":{"480p_cny":0.3,"720p_cny":0.42,"1080p_cny":0.42,"reference_image_cny":0.012,"reference_video_cny":0.06},"grok-imagine-video-1.5":{"480p_cny":0.48,"720p_cny":0.84,"1080p_cny":1.5,"reference_image_cny":0.06}}`,
	))

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "grok-imagine-video",
	})
	require.NoError(t, err)
	require.True(t, price.UsePrice)
	require.InDelta(t, 1, price.ModelPrice, 0.000001)
	require.Equal(t, common.QuotaFromFloat(common.QuotaPerUnit), price.Quota)
	require.InDelta(t, 1, price.GroupRatioInfo.GroupRatio, 0.000001)
	require.Equal(t, ratio_setting.VideoPriceLadderOptionKey, ctx.GetString("pricebook_id"))
	require.Equal(t, "CNY", ctx.GetString("billing_currency"))
}

func TestWorkBuddyPricebookUsesExactFixedCNYPerRequestPrice(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(
		`{"gpt-image-2":{"input_cny":0,"output_cny":0,"fixed_cny":0.36}}`,
	))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2":99}`))

	ctx, _ := gin.CreateTestContext(nil)
	price, err := ModelPriceHelper(ctx, &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "gpt-image-2",
	}, 0, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.True(t, price.UsePrice)
	require.InDelta(t, 0.36, price.ModelPrice, 0.000001)
	require.Equal(t, 180_000, price.QuotaToPreConsume)
	require.InDelta(t, 1, price.GroupRatioInfo.GroupRatio, 0.000001)
}

func TestCNYPricebookSeedanceMiniUsesFrozenTokenBase(t *testing.T) {
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	previousRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedance-2.0-mini":{"input_cny":23.7349,"output_cny":23.7349,"cache_read_cny":0,"cache_write_cny":0}}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"seedance-2.0-mini":99}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"seedance-2.0-mini":99}`))
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "seedance-2.0-mini",
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: 54},
	}
	price, err := ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	require.False(t, price.UsePrice)
	require.Equal(t, -1.0, price.ModelPrice)
	require.InDelta(t, 11.86745, price.ModelRatio, 1e-9)
	require.Equal(t, 1.0, price.GroupRatioInfo.GroupRatio)
	require.Equal(t, common.QuotaFromFloat(11.86745/2*common.QuotaPerUnit), price.Quota)
	require.Equal(t, ratio_setting.WorkBuddyCNYPricebookID, ctx.GetString("pricebook_id"))
	require.True(t, ratio_setting.WorkBuddyRouteAllowsChannel("workbuddy", info.OriginModelName, []string{"workbuddy", "seedance"}))
	require.False(t, ratio_setting.WorkBuddyRouteAllowsChannel("workbuddy", info.OriginModelName, []string{"workbuddy"}))
	info.ChannelType = 1
	_, err = ModelPriceHelperPerCall(ctx, info)
	require.Error(t, err, "token-video price must not silently enable another task adapter")
}
