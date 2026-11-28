package service_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestOnlineConsumerRoutingNeverUsesHiddenAdminOrOwnGroup(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	previousRatios := ratio_setting.GroupRatio2JSONString()
	previousAuto := setting.AutoGroups2JsonString()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateGroupRatioByJSONString(previousRatios)
		_ = setting.UpdateAutoGroupsByJsonString(previousAuto)
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"bflabs":1,"studio":0.01,"aaa-public":1,"gpt-pro":0.6,"global":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"aaa-public":"Public alternate","gpt-pro":"Pro"}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["bflabs","aaa-public","gpt-pro"]`))
	name := "gpt-image-2.5-sunburst"
	for i, group := range []string{"bflabs", "studio", "aaa-public", "gpt-pro", "global"} {
		seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: i + 1, ChannelType: constant.ChannelTypeOpenAI, Model: name, Group: group, Ability: true, Status: common.ChannelStatusEnabled})
	}
	for i, role := range []int{common.RoleCommonUser, common.RoleAdminUser} {
		uid := 81 + i
		require.NoError(t, db.Create(&model.User{Id: uid, Username: []string{"normal", "admin"}[i], AffCode: []string{"normalaff", "adminaff"}[i], Group: "bflabs", Role: role, Status: common.UserStatusEnabled}).Error)
		caps, err := service.ResolveOnlineMediaCapabilities(uid, model.WalletMarketDomestic)
		require.NoError(t, err)
		require.Len(t, caps, 2)
		require.Equal(t, "gpt-pro", caps[0].Group)
		for _, op := range []string{"generate", "edit"} {
			group, err := service.ResolveOnlineExperienceTaskGroupForMarket(uid, name, "", op, model.WalletMarketDomestic)
			require.NoError(t, err)
			require.Equal(t, caps[0].Group, group)
			for _, hidden := range []string{"bflabs", "studio", "global"} {
				_, err = service.ResolveOnlineExperienceTaskGroupForMarket(uid, name, hidden, op, model.WalletMarketDomestic)
				require.ErrorIs(t, err, service.ErrOnlineExperienceCapabilityUnavailable)
			}
		}
	}
	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	previousSpecial := special.ReadAll()
	t.Cleanup(func() { special.Clear(); special.AddAll(previousSpecial) })
	special.Set("bflabs", map[string]string{"-:gpt-pro": ""})
	groupWithoutPro, err := service.ResolveOnlineExperienceTaskGroupForMarket(81, name, "", "generate", model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Equal(t, "aaa-public", groupWithoutPro)
	_, err = service.ResolveOnlineExperienceTaskGroupForMarket(81, name, "gpt-pro", "generate", model.WalletMarketDomestic)
	require.ErrorIs(t, err, service.ErrOnlineExperienceCapabilityUnavailable)
	// The global market remains pinned to its own pool, not domestic Pro.
	caps, err := service.ResolveOnlineMediaCapabilities(82, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Len(t, caps, 1)
	require.Equal(t, "global", caps[0].Group)
	group, err := service.ResolveOnlineExperienceTaskGroupForMarket(82, name, "", "generate", model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, "global", group)
	_, err = service.ResolveOnlineExperienceTaskGroupForMarket(82, name, "gpt-pro", "generate", model.WalletMarketGlobal)
	require.ErrorIs(t, err, service.ErrOnlineExperienceCapabilityUnavailable)
	// Taking a pool out of public configuration invalidates a new submission
	// carrying that old quote's group instead of silently changing its price.
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"aaa-public":"Public alternate"}`))
	_, err = service.ResolveOnlineExperienceTaskGroupForMarket(82, name, "gpt-pro", "generate", model.WalletMarketDomestic)
	require.ErrorIs(t, err, service.ErrOnlineExperienceCapabilityUnavailable)
	// Existing jobs use their stored route and the underlying eligibility
	// check; changing consumer visibility must not redirect those jobs.
	group, err = service.ResolveOnlineExperienceTaskGroup(82, name, "bflabs", "generate")
	require.NoError(t, err)
	require.Equal(t, "bflabs", group)
}
