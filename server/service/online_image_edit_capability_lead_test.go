package service_test

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestImageEditLimitExcludesGenerateOnlyChannels(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "edit-cap-lead", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "member"}).Error)
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 1, ChannelType: constant.ChannelTypeGptImage, Model: "gpt-image-2", Group: "member", Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"generate"}})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 2, ChannelType: constant.ChannelTypeChatGPTWeb, Model: "gpt-image-2", Group: "member", Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"edit"}})
	caps, err := service.ResolveOnlineMediaCapabilities(42, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Len(t, caps, 1)
	require.Equal(t, 4, *caps[0].MaxReferenceImages, "generation-only 16-reference protocol must not inflate the edit route's 4-image limit")
}
