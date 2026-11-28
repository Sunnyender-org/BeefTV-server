package service_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestOnlineCapabilitiesIncludeGPTVODFallbackButNotArbitraryAliases(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "gpt-vod-capability", Password: "fixture", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "member"}).Error)
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 455, ChannelType: constant.ChannelTypeTencent, Model: "gpt-image-2", Group: "member", Ability: true, Status: common.ChannelStatusEnabled, ModelMapping: `{"gpt-image-2":"vod/OG/image2"}`})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 456, ChannelType: constant.ChannelTypeTencent, Model: "arbitrary-public-alias", Group: "member", Ability: true, Status: common.ChannelStatusEnabled, ModelMapping: `{"arbitrary-public-alias":"vod/OG/image2"}`})
	caps, err := service.ResolveOnlineExperienceCapabilities(42)
	require.NoError(t, err)
	require.Len(t, caps, 1)
	require.Equal(t, "gpt-image-2", caps[0].Model)
	require.ElementsMatch(t, []string{"generate", "edit"}, caps[0].Operations)
}
