package common

import (
	core "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestRequestVideoModelFallsBackToUpstreamName(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "seedance-2.0-self-developed"
	s.Label = "Seedance 2.0"
	s.Resolutions = []string{"720p", "1080p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}}}
	raw, err := core.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &RelayInfo{OriginModelName: "seedance-2.0", UsingGroup: "seedance"}
	_, ok := RequestVideoModel(c, info)
	require.False(t, ok)
	info.ChannelMeta = &ChannelMeta{UpstreamModelName: s.ID}
	spec, ok := RequestVideoModel(c, info)
	require.True(t, ok)
	require.Equal(t, s.ID, spec.ID)
	require.Equal(t, 42.72282, spec.Pricing.Rates["720p"].Output)
	require.Equal(t, "720p", spec.DefaultResolution())
}

func TestRequestVideoModelDoesNotBypassGroupWhenOriginIsConfigured(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.0", "Seedance 2.0"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}}}
	raw, err := core.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &RelayInfo{OriginModelName: s.ID, UsingGroup: "global", ChannelMeta: &ChannelMeta{UpstreamModelName: s.ID}}
	_, ok := RequestVideoModel(c, info)
	require.False(t, ok)
}

func TestRequestVideoCapabilityUsesMiniLimitsWithoutPricing(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedance-2.0-mini":{"input_cny":23.7349,"output_cny":23.7349,"cache_read_cny":0,"cache_write_cny":0}}`))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &RelayInfo{OriginModelName: ratio_setting.WhatsTokenSeedanceMiniModel, UsingGroup: "workbuddy"}
	_, priced := RequestVideoModel(c, info)
	require.False(t, priced)
	spec, ok := RequestVideoCapability(c, info)
	require.True(t, ok)
	require.Equal(t, "480p", spec.DefaultResolution())
	require.Equal(t, 3, spec.Audios.Max)
	require.True(t, spec.Seconds.Auto)
	require.Empty(t, spec.Pricing.Rates)
	require.Empty(t, spec.Pricing.Mode)
}

func TestVideoCatalogRequestKeepsPriceAcrossAdminSave(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "new-mini"
	s.Label = "Mini"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 20, Input: 12}}}
	save := func() {
		raw, _ := core.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	}
	save()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &RelayInfo{OriginModelName: s.ID, UsingGroup: "workbuddy"}
	first, ok := RequestVideoModel(c, info)
	require.True(t, ok)
	s.Pricing.Rates["720p"] = ratio_setting.VideoRate{Output: 40, Input: 24}
	save()
	frozen, ok := RequestVideoModel(c, info)
	require.True(t, ok)
	require.Equal(t, 20.0, frozen.Pricing.Rates["720p"].Output)
	require.Equal(t, VideoSpecVersion(first), VideoSpecVersion(frozen))
	next, _ := gin.CreateTestContext(httptest.NewRecorder())
	fresh, _ := RequestVideoModel(next, info)
	require.Equal(t, 40.0, fresh.Pricing.Rates["720p"].Output)
}

func TestEnterpriseVideoUsesOwnFrozenRates(t *testing.T) {
	old, book := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(book))
	})
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "enterprise-video-test"
	s.Label = "Video"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 999, Input: 500}}}
	raw, _ := core.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	save := func(rate float64) {
		p := ratio_setting.EnterpriseCNYModelPrice{VideoPricing: &ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: rate, Input: 12}}}}
		raw, _ := core.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{s.ID: p})
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(raw)))
	}
	save(20)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &RelayInfo{WalletMarket: "enterprise", OriginModelName: s.ID, UsingGroup: "企业"}
	first, ok := RequestVideoModel(c, info)
	require.True(t, ok)
	require.Equal(t, 20.0, first.Pricing.Rates["720p"].Output)
	save(30)
	second, ok := RequestVideoModel(c, info)
	require.True(t, ok)
	require.Equal(t, 20.0, second.Pricing.Rates["720p"].Output)
	next, _ := gin.CreateTestContext(httptest.NewRecorder())
	newPrice, ok := RequestVideoModel(next, info)
	require.True(t, ok)
	require.Equal(t, 30.0, newPrice.Pricing.Rates["720p"].Output)
	domestic, _ := gin.CreateTestContext(httptest.NewRecorder())
	info.WalletMarket = "domestic"
	info.UsingGroup = s.SourceGroup
	actual, ok := RequestVideoModel(domestic, info)
	require.True(t, ok)
	require.Equal(t, 999.0, actual.Pricing.Rates["720p"].Output)
}

func TestEnterpriseMiniDoesNotDependOnWorkBuddyPrices(t *testing.T) {
	book, wb, catalog := ratio_setting.EnterpriseCNYPricebookJSON(), ratio_setting.WorkBuddyCNYPricebook2JSONString(), ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(book))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(wb))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(catalog))
	})
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString("{}"))
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"seedance-2.0-mini":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":20,"reference_video":12},"720p":{"output":20,"reference_video":12}}}}}`))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	spec, ok := RequestVideoModel(c, &RelayInfo{WalletMarket: "enterprise", OriginModelName: "seedance-2.0-mini", UsingGroup: "企业"})
	require.True(t, ok)
	require.Equal(t, 3, spec.Audios.Max)
	require.Equal(t, 20.0, spec.Pricing.Rates["720p"].Output)
}
