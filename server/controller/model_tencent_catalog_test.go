package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestTencentModelCatalogUsesCNYDefaultTier(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{
		"tencent-og-image2.5-flare/medium/1K":{"fixed_cny":0.2},
		"tencent-og-image2.5-sunburst/low/1K":{"fixed_cny":0.1}
	}`))

	require.True(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-flare", ratio_setting.WorkBuddyCNYPricebookGroup, false))
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-sunburst", ratio_setting.WorkBuddyCNYPricebookGroup, false), "a non-default tier alone must not publish the model")
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2", ratio_setting.WorkBuddyCNYPricebookGroup, false), "acceptance-only image2 must remain hidden without an approved CNY price")
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-flare", "unbound-domestic", false), "CNY prices must not authorize other groups")
	require.False(t, modelHasConfiguredPriceForGroup("tencent-og-image2.5-flare", ratio_setting.GlobalUSDPricebookGroup, false), "CNY prices must not authorize the USD catalog")
}
