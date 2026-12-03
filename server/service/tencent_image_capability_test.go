package service_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestTencentImageCapabilitiesPublishExistingSelectorsAndRejectOtherProviders(t *testing.T) {
	db := setupOnlineExperienceCapabilityDB(t)
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "tencent-capability", Password: "fixture", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "member"}).Error)
	const name = "tencent-og-image2.5-flare"
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 810, ChannelType: constant.ChannelTypeTencent, Model: name, ModelMapping: `{"tencent-og-image2.5-flare":"vod/OG/image2.5_flare"}`, Group: "member", Ability: true, Status: common.ChannelStatusEnabled})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 811, ChannelType: constant.ChannelTypeOpenAI, Model: name, Group: "member", Ability: true, Status: common.ChannelStatusEnabled, Declarations: []string{"generate", "edit"}})
	caps, err := service.ResolveOnlineMediaCapabilities(42, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Len(t, caps, 1)
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, caps[0].ImageQualities)
	require.Equal(t, []string{"1K", "2K", "4K", "auto"}, caps[0].ImageSizes)
	require.Equal(t, "1K", caps[0].DefaultImageSize)
	require.Equal(t, "medium", caps[0].DefaultImageQuality)
	require.Equal(t, "priced_tiers", caps[0].ImageParameterPolicy)
	require.Equal(t, 16, *caps[0].MaxReferenceImages)
	require.Equal(t, 1, *caps[0].MaxImages)
	raw, err := common.Marshal(caps[0])
	require.NoError(t, err)
	require.Contains(t, string(raw), `"qualities"`)
	require.Contains(t, string(raw), `"sizes"`)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 810).Update("status", common.ChannelStatusManuallyDisabled).Error)
	caps, err = service.ResolveOnlineMediaCapabilities(42, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Empty(t, caps, "an OpenAI fallback cannot advertise these paid tiers")

	// Unverified TokenHub OG and fixed-2K VOD channels must NOT advertise auto in online capabilities.
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 812, ChannelType: constant.ChannelTypeTencent, Model: "tencent-og-image2.6-flare", ModelMapping: `{"tencent-og-image2.6-flare":"custom-model-og-v2.6-f"}`, Group: "member", Ability: true, Status: common.ChannelStatusEnabled})
	seedOnlineExperienceChannel(t, db, onlineExperienceChannelSeed{ID: 813, ChannelType: constant.ChannelTypeTencent, Model: "tencent-og-image2.6-sunburst", ModelMapping: `{"tencent-og-image2.6-sunburst":"vod/OG/image2.6_sunburst_high/2K"}`, Group: "member", Ability: true, Status: common.ChannelStatusEnabled})
	caps, err = service.ResolveOnlineMediaCapabilities(42, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.Len(t, caps, 2)
	for _, capItem := range caps {
		require.NotContains(t, capItem.ImageSizes, "auto", "unverified/fixed-2K upstream for %s must not advertise auto", capItem.Model)
	}
}
