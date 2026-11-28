package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPublicPricingProjectsConfiguredVideoTokenPrices(t *testing.T) {
	setupOptionTestDB(t)
	require.NoError(t, DB.AutoMigrate(&Channel{}, &Ability{}, &Model{}, &Vendor{}))
	old := ratio_setting.VideoCatalogJSON()
	oldPrices, oldVendors, oldTime := pricingMap, vendorsList, lastGetPricingTime
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		pricingMap, vendorsList, lastGetPricingTime = oldPrices, oldVendors, oldTime
	})
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label = "seedance-2.0-self-developed", "Seedance 2.0 Self-developed"
	spec.Resolutions = []string{"720p", "2k"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 20, Input: 12}, "2k": {Output: 30, Input: 18}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	ch := Channel{Type: constant.ChannelTypeDoubaoVideo, Name: "fixture", Key: "fixture", Status: common.ChannelStatusEnabled, Models: spec.ID, Group: "seedance,workbuddy,global"}
	require.NoError(t, DB.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(nil))
	updatePricing()
	var found *Pricing
	for i := range pricingMap {
		if pricingMap[i].ModelName == spec.ID {
			found = &pricingMap[i]
		}
	}
	require.NotNil(t, found)
	want := []ratio_setting.VideoTokenRate{{Resolution: "720p", OutputCNY: 20, InputCNY: 12}, {Resolution: "2k", OutputCNY: 30, InputCNY: 18}}
	require.Equal(t, want, found.GroupVideoTokenPrices["seedance"])
	require.Equal(t, want, found.GroupVideoTokenPrices["workbuddy"])
	require.NotContains(t, found.GroupVideoTokenPrices, "global")
	require.Empty(t, found.GroupVideoSecondPrices)
	data, err := common.Marshal(found)
	require.NoError(t, err)
	require.Contains(t, string(data), `"group_video_token_prices"`)
}
