package service

import (
	"testing"

	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestPublicConsumerGroupsOmitUnpublishedAccountGroup(t *testing.T) {
	previous := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previous))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","claude-vip":"claude vip"}`))

	usable := GetUserUsableGroups("bflabs")
	require.Contains(t, usable, "bflabs")
	require.Contains(t, usable, "claude-vip")

	public := setting.GetUserUsableGroupsCopy()
	require.NotContains(t, public, "bflabs")
	require.Contains(t, public, "claude-vip")
}

func TestConsumerEligibleGroupsHonorRestrictionsAndHideOwnPool(t *testing.T) {
	previous := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previous))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"aaa-public":"Public","gpt-pro":"Pro","claude-vip":"Claude"}`))

	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	previousSpecial := special.ReadAll()
	t.Cleanup(func() { special.Clear(); special.AddAll(previousSpecial) })
	special.Set("bflabs", map[string]string{"-:gpt-pro": ""})

	eligible := ConsumerEligibleGroups("bflabs", SiteMarketDomestic)
	require.NotContains(t, eligible, "bflabs")
	require.NotContains(t, eligible, "studio")
	require.NotContains(t, eligible, "gpt-pro")
	require.Contains(t, eligible, "aaa-public")
	require.Contains(t, eligible, "claude-vip")
	require.False(t, GroupIsConsumerEligible("bflabs", SiteMarketDomestic, "gpt-pro"))
	require.True(t, GroupIsConsumerEligible("bflabs", SiteMarketDomestic, "claude-vip"))
}

func TestConsumerEligibleGroupsPinGlobalMarket(t *testing.T) {
	previous := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previous))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"gpt-pro":"Pro","claude-vip":"Claude"}`))

	eligible := ConsumerEligibleGroups("gpt-pro", SiteMarketGlobal)
	require.Equal(t, map[string]string{GlobalUserGroup: setting.GetUsableGroupDescription(GlobalUserGroup)}, eligible)
	require.True(t, GroupIsConsumerEligible("gpt-pro", SiteMarketGlobal, GlobalUserGroup))
	require.False(t, GroupIsConsumerEligible("gpt-pro", SiteMarketGlobal, "gpt-pro"))

	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	previousSpecial := special.ReadAll()
	t.Cleanup(func() { special.Clear(); special.AddAll(previousSpecial) })
	special.Set("gpt-pro", map[string]string{"-:" + GlobalUserGroup: ""})
	require.Empty(t, ConsumerEligibleGroups("gpt-pro", SiteMarketGlobal))
}
