package helper

import (
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestEnterprisePriceIgnoresDomesticMembershipDiscount(t *testing.T) {
	groups, special := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(special))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"enterprise-source":0.7}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"vip":{"enterprise-source":0.2}}`))
	ctx, _ := gin.CreateTestContext(nil)
	for _, userGroup := range []string{"", "default", "vip"} {
		r := HandleGroupRatio(ctx, &relaycommon.RelayInfo{WalletMarket: model.WalletMarketEnterprise, UserGroup: userGroup, UsingGroup: "enterprise-source"})
		require.Equal(t, 0.7, r.GroupRatio)
		require.False(t, r.HasSpecialRatio)
	}
	r := HandleGroupRatio(ctx, &relaycommon.RelayInfo{WalletMarket: model.WalletMarketDomestic, UserGroup: "vip", UsingGroup: "enterprise-source"})
	require.Equal(t, 0.2, r.GroupRatio)
	require.True(t, r.HasSpecialRatio)
}

func TestEnterpriseExactPriceIgnoresSourceAndDomesticPriceChanges(t *testing.T) {
	book, groups, models := ratio_setting.EnterpriseCNYPricebookJSON(), ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(book))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(models))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"claude-sonnet-4-6":{"input_cny":30,"output_cny":150,"cache_read_cny":3,"cache_write_cny":37.5},"image-test":{"fixed_cny":2.5}}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"企业":999}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"claude-sonnet-4-6":888}`))
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{WalletMarket: model.WalletMarketEnterprise, UsingGroup: "企业", OriginModelName: "claude-sonnet-4-6"}
	price, err := ModelPriceHelper(ctx, info, 100, &types.TokenCountMeta{})
	require.NoError(t, err)
	require.Equal(t, 15.0, price.ModelRatio)
	require.Equal(t, 5.0, price.CompletionRatio)
	require.Equal(t, .1, price.CacheRatio)
	require.Equal(t, 1.25, price.CacheCreationRatio)
	require.Equal(t, 1.0, price.GroupRatioInfo.GroupRatio)
	require.Equal(t, ratio_setting.EnterpriseCNYPricebookID, ctx.GetString("pricebook_id"))
	info.OriginModelName = "image-test"
	fixed, err := ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	require.Equal(t, 2.5, fixed.ModelPrice)
	require.Equal(t, 1.0, fixed.GroupRatioInfo.GroupRatio)
	info.OriginModelName = "not-in-enterprise-pricebook"
	_, err = ModelPriceHelper(ctx, info, 100, &types.TokenCountMeta{})
	require.Error(t, err)
	info.WalletMarket = model.WalletMarketDomestic
	require.Equal(t, 999.0, HandleGroupRatio(ctx, info).GroupRatio)
}

func TestEnterpriseReservationFreezesItsOwnLongContextRule(t *testing.T) {
	old := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(old)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"gpt-6-astra":{"input_cny":2,"output_cny":10,"cache_read_cny":0.2,"cache_write_cny":2.5,"long_context_tier":{"threshold_tokens":1000,"input_ratio":3,"output_ratio":4,"cache_ratio":5}}}`))
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{WalletMarket: model.WalletMarketEnterprise, UsingGroup: "企业", OriginModelName: "gpt-6-astra"}
	p, err := ModelPriceHelper(ctx, info, 2000, &types.TokenCountMeta{MaxTokens: 100})
	require.NoError(t, err)
	require.True(t, p.LongContextTierFrozen)
	require.Equal(t, 3.0, p.LongContextTier.InputRatio)
	require.Equal(t, 6400, p.QuotaToPreConsume)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"gpt-6-astra":{"input_cny":2,"output_cny":10,"cache_read_cny":0.2,"cache_write_cny":2.5}}`))
	require.Equal(t, 3.0, p.LongContextTier.InputRatio, "existing request snapshot remains unchanged")
	next, err := ModelPriceHelper(ctx, info, 2000, &types.TokenCountMeta{MaxTokens: 100})
	require.NoError(t, err)
	require.True(t, next.LongContextTierFrozen)
	require.Nil(t, next.LongContextTier)
	require.Equal(t, 2100, next.QuotaToPreConsume)
}
