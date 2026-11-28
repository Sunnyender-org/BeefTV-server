package helper

import (
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWan3MarketPriceIsolation(t *testing.T) {
	models, groups, global, enterprise := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString(), ratio_setting.GlobalUSDPricebook2JSONString(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(models))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(global))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(enterprise))
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"wan3.0-video":0.33907}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"wan":0.8,"global":1,"企业":1}`))
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"wan3.0-video":{"mode":"per_request","per_request_usd":0.0425}}`))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"wan3.0-video":{"fixed_cny":0.305163}}`))
	for _, tc := range []struct {
		market, group    string
		base, multiplier float64
	}{
		{model.WalletMarketDomestic, "wan", .33907, .8}, {model.WalletMarketGlobal, "global", .0425, 1}, {model.WalletMarketEnterprise, "企业", .305163, 1},
	} {
		c, _ := gin.CreateTestContext(nil)
		p, err := ModelPriceHelperPerCall(c, &rc.RelayInfo{WalletMarket: tc.market, UsingGroup: tc.group, OriginModelName: "wan3.0-video"})
		require.NoError(t, err)
		require.InDelta(t, tc.base, p.ModelPrice, 1e-9)
		require.Equal(t, tc.multiplier, p.GroupRatioInfo.GroupRatio)
	}
}
