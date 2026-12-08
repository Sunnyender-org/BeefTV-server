package helper

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestMiniCapabilityLookupDoesNotSwitchMiniOntoCatalogSale(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	previousRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedance-2.0-mini":{"input_cny":23.7349,"output_cny":23.7349,"cache_read_cny":0,"cache_write_cny":0}}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"seedance-2.0-mini":99}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"seedance-2.0-mini":99}`))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		UserGroup: "default", UsingGroup: "workbuddy", OriginModelName: "seedance-2.0-mini",
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo},
	}
	_, priced := relaycommon.RequestVideoModel(c, info)
	require.False(t, priced)
	cap, ok := relaycommon.RequestVideoCapability(c, info)
	require.True(t, ok)
	require.Equal(t, 3, cap.Audios.Max)
	price, err := ModelPriceHelperPerCall(c, info)
	require.NoError(t, err)
	require.Equal(t, ratio_setting.WorkBuddyCNYPricebookID, c.GetString("pricebook_id"))
	require.NotEqual(t, ratio_setting.VideoCatalogOptionKey, c.GetString("pricebook_id"))
	require.InDelta(t, 11.86745, price.ModelRatio, 1e-9)
}

func TestVideoCatalogPriceHelperUsesMappedUpstreamTokenPrice(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "seedance-2.0-self-developed"
	s.Label = "Seedance 2.0"
	s.Resolutions = []string{"720p", "1080p", "2k", "4k"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}, "2k": {Output: 46.995102, Input: 28.685322}, "4k": {Output: 24.41304, Input: 14.647824},
	}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		OriginModelName: "seedance-2.0",
		UsingGroup:      "seedance",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo, UpstreamModelName: s.ID, IsModelMapped: true},
	}
	p, err := ModelPriceHelperPerCall(c, info)
	require.NoError(t, err)
	require.False(t, p.UsePrice)
	require.InDelta(t, s.Pricing.BaseTokenPrice()/2, p.ModelRatio, 1e-9)
	require.Equal(t, ratio_setting.VideoCatalogOptionKey, c.GetString("pricebook_id"))
}

func TestVideoCatalogPriceHelperUsesConfiguredTokenPrice(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "new-mini"
	s.Label = "Mini"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 20, Input: 12}}}
	raw, _ := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo}}
	p, err := ModelPriceHelperPerCall(c, info)
	require.NoError(t, err)
	require.False(t, p.UsePrice)
	require.Equal(t, 10.0, p.ModelRatio)
	require.Equal(t, 1.0, p.GroupRatioInfo.GroupRatio)
	require.Equal(t, ratio_setting.VideoCatalogOptionKey, c.GetString("pricebook_id"))
	info.ChannelType = constant.ChannelTypeOpenAI
	_, err = ModelPriceHelperPerCall(c, info)
	require.Error(t, err)
}
