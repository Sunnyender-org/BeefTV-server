package controller

import (
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSeedreamCatalogUsesDefaultTierFromCNYBook(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"dola-seedream-5-0-flash-260915/standard/2K":{"fixed_cny":0.03661956}}`))
	require.True(t, modelHasConfiguredPriceForGroup("dola-seedream-5-0-flash-260915", "workbuddy", false))
	require.False(t, modelHasConfiguredPriceForGroup("seedream-4-5-251128", "workbuddy", false))
}
