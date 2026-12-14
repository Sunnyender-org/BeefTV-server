package ratio_setting

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestVideoCatalogConfiguredPricesAndDynamicRoutes(t *testing.T) {
	old := VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, UpdateVideoCatalog(old)) })
	s := VideoTemplate("seedance")
	s.ID = "new-mini"
	s.Label = "Mini"
	s.SourceGroup = "supplier-mini"
	s.Pricing = VideoPricing{Mode: "combined_seconds", MinReferenceSeconds: 4, ReferenceImage: 0.2, Rates: map[string]VideoRate{"720p": {Output: 2, Input: 0.5}, "1080p": {Output: 3, Input: 0.8}}}
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, UpdateVideoCatalog(string(raw)))
	p, ok := ResolveVideoModel(s.ID, WorkBuddyCNYPricebookGroup)
	require.True(t, ok)
	cost, err := p.Pricing.Cost("720p", 5, 2, 2)
	require.NoError(t, err)
	require.InDelta(t, 4.9, cost, 1e-9)
	cost, err = p.Pricing.Cost("720p", 5, 0, 2)
	require.NoError(t, err)
	require.InDelta(t, 10.4, cost, 1e-9)
	_, err = p.Pricing.Cost("480p", 5, 0, 0)
	require.Error(t, err)
	require.True(t, WorkBuddyRouteAllowsChannel("workbuddy", s.ID, []string{"workbuddy", "supplier-mini"}))
	require.False(t, WorkBuddyRouteAllowsChannel("workbuddy", s.ID, []string{"workbuddy"}))
	_, ok = ResolveVideoModel(s.ID, "global")
	require.False(t, ok)
	require.True(t, IsTokenBoxVideoRoute("workbuddy", s.ID))
	p.Pricing.Mode = "tokens"
	p.Pricing.ReferenceImage = 0
	raw, _ = common.Marshal(map[string]VideoModelSpec{s.ID: p})
	require.NoError(t, UpdateVideoCatalog(string(raw)))
	require.False(t, IsTokenBoxVideoRoute("workbuddy", s.ID))
}
func TestVideoCatalogRejectsUnpricedAndInvalidParameters(t *testing.T) {
	s := VideoTemplate("seedance")
	s.ID = "mini"
	s.Label = "Mini"
	for _, mode := range []string{"seconds", "tokens", "combined_seconds"} {
		s.Pricing.Mode = mode
		raw, _ := common.Marshal(map[string]VideoModelSpec{s.ID: s})
		_, err := ParseVideoCatalog(string(raw))
		require.Error(t, err)
	}
	s.Pricing = VideoPricing{Mode: "combined_seconds", Rates: map[string]VideoRate{"720p": {Output: 1, Input: 0.5}}}
	raw, _ := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	_, err := ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "1080p")
}
func TestVideoCatalogAdditiveBillingIncludesReferenceImages(t *testing.T) {
	p := VideoPricing{Mode: "seconds", ReferenceImage: 0.012, Rates: map[string]VideoRate{"720p": {Output: 0.42, Input: 0.5}}}
	cost, err := p.Cost("720p", 5, 3, 2)
	require.NoError(t, err)
	require.InDelta(t, 3.624, cost, 1e-9)
}

func TestSeedanceTokenCatalogPatchExampleParses(t *testing.T) {
	raw, err := os.ReadFile("testdata/seedance-catalog-patch-example.json")
	require.NoError(t, err)
	rows, err := ParseVideoCatalog(string(raw))
	require.NoError(t, err)
	require.Equal(t, "720p", rows["seedance-2.0"].DefaultResolution())
	require.Equal(t, "720p", rows["seedance-2.5"].DefaultResolution())
	require.Equal(t, "480p", rows["seedance-2.0-fast"].DefaultResolution())
	require.True(t, rows["seedance-2.5"].AudioOnly)
	require.Equal(t, []string{"auto", "reference", "edit", "extend"}, rows["seedance-2.5"].TaskTypes)
	require.Equal(t, 30, rows["seedance-2.5"].Seconds.Max)
	require.True(t, rows["seedance-2.5"].Seconds.Auto)
	require.Equal(t, -1, rows["seedance-2.5"].Seconds.Default)
	require.Equal(t, 10, rows["seedance-2.5"].Videos.Max)
	require.Equal(t, 30, rows["seedance-2.5"].Images.Max)
	require.Contains(t, rows["seedance-2.0"].Ratios, "adaptive")
	require.Contains(t, rows["seedance-2.0"].Ratios, "21:9")
	require.Empty(t, rows["seedance-2.0"].TaskTypes)
	require.False(t, rows["seedance-2.0"].AudioOnly)
	_, ok := rows["seedance-2.0-mini"]
	require.False(t, ok, "Mini stays on the legacy pricebook")
	require.True(t, rows["seedance-2.5"].WebSearch)
	require.NotContains(t, rows["seedance-2.5"].Unsupported, "draft")
}

func TestSeedanceTokenCatalogRejectsAutoWhenMinExceedsMax(t *testing.T) {
	s := VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.5-self-developed", "Seedance 2.5"
	s.Resolutions = []string{"720p"}
	s.Seconds = &VideoSeconds{Min: 10, Max: 4, Default: -1, Auto: true}
	s.Pricing = VideoPricing{Mode: "tokens", Rates: map[string]VideoRate{"720p": {Output: 1, Input: 1}}}
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "invalid video duration limits")
	s.WebSearch = true
	s.Unsupported = []string{"tools"}
	s.Seconds = &VideoSeconds{Min: 4, Max: 30, Default: -1, Auto: true}
	raw, err = common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "webSearch conflicts with unsupported tools")
}

func TestSeedanceTokenCatalogRejectsGrokSizedLimitsOnSecondsProtocol(t *testing.T) {
	s := VideoTemplate("grok")
	s.ID, s.Label = "grok-imagine-video-1.5", "Grok 视频"
	s.Images.Max = 30
	s.Pricing = VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{"480p": {Output: 1, Input: 0}, "720p": {Output: 1, Input: 0}, "1080p": {Output: 1, Input: 0}}}
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "invalid reference limits")
}

func TestVideoCatalogDefaultResolutionFollowsCatalogOrder(t *testing.T) {
	mini := VideoTemplate("seedance")
	mini.Resolutions = []string{"480p", "720p"}
	require.Equal(t, "480p", mini.DefaultResolution())
	self := VideoTemplate("seedance")
	self.Resolutions = []string{"720p", "1080p", "2k", "4k"}
	require.Equal(t, "720p", self.DefaultResolution())
	require.Equal(t, "720p", VideoTemplate("seedance").DefaultResolution())
}

func TestVideoCatalogAllowsZeroAudioLimitsAndRejectsInvalidAudioLimits(t *testing.T) {
	s := VideoTemplate("seedance")
	s.ID, s.Label = "mini", "Mini"
	s.Pricing = VideoPricing{Mode: "combined_seconds", Rates: map[string]VideoRate{"720p": {Output: 1, Input: 0.5}, "1080p": {Output: 2, Input: 1}}}
	require.Zero(t, s.Audios.Max)
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.NoError(t, err)
	s.Audios = VideoReferenceLimits{Max: 3}
	raw, err = common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "invalid reference limits")
	s.Audios = VideoReferenceLimits{Max: 3, MaxBytes: 30 * 1024 * 1024, MaxTotalSeconds: 15}
	raw, err = common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.NoError(t, err)
}

func TestVideoCatalogPreservesGrokSizeContract(t *testing.T) {
	spec := VideoTemplate("grok")
	require.Equal(t, []string{"720x1280", "1280x720", "1024x1792", "1792x1024"}, spec.Sizes)
}

func TestConfiguredTokenPriceProjectionSupports2KAndKeepsExactRates(t *testing.T) {
	old := VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, UpdateVideoCatalog(old)) })
	s := VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.0-self-developed", "Seedance 2.0 Self-developed"
	s.Resolutions = []string{"720p", "1080p", "2k", "4k"}
	s.Pricing = VideoPricing{Mode: "tokens", Rates: map[string]VideoRate{
		"720p": {Output: 20, Input: 12}, "1080p": {Output: 30, Input: 18}, "2k": {Output: 30, Input: 18}, "4k": {Output: 10, Input: 6},
	}}
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, UpdateVideoCatalog(string(raw)))
	want := []VideoTokenRate{{"720p", 20, 12}, {"1080p", 30, 18}, {"2k", 30, 18}, {"4k", 10, 6}}
	require.Equal(t, want, ConfiguredVideoTokenPrices(s.ID, "seedance"))
	require.Equal(t, want, ConfiguredVideoTokenPrices(s.ID, "workbuddy"))
	require.Empty(t, ConfiguredVideoTokenPrices(s.ID, "global"))
	require.Empty(t, ConfiguredVideoTokenPrices(s.ID, "unrelated"))
	require.Empty(t, ConfiguredVideoTokenPrices(WhatsTokenSeedanceMiniModel, "seedance"))
	got := ConfiguredVideoTokenPrices(s.ID, "seedance")
	got[0].OutputCNY = 999
	require.Equal(t, want, ConfiguredVideoTokenPrices(s.ID, "seedance"))
	s.Pricing.Mode = "combined_seconds"
	raw, err = common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.Error(t, err, "2k is not a TokenBox seconds capability")
}

func TestLegacyMiniCapabilityDoesNotBecomeStoredPrice(t *testing.T) {
	old := VideoCatalogJSON()
	book := WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateVideoCatalog(old))
		require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(book))
	})
	require.NoError(t, UpdateVideoCatalog("{}"))
	require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString("{}"))
	s, ok := ResolveVideoCapability(WhatsTokenSeedanceMiniModel, "seedance")
	require.True(t, ok)
	require.Equal(t, []string{"480p", "720p"}, s.Resolutions)
	require.Equal(t, 4, s.Seconds.Min)
	require.Equal(t, 15, s.Seconds.Max)
	require.Empty(t, s.Pricing.Rates)
	require.True(t, VideoSpecAllowsChannel(s, 54))
	require.False(t, VideoSpecAllowsChannel(s, 1))
	_, ok = ResolveVideoModel(WhatsTokenSeedanceMiniModel, "seedance")
	require.False(t, ok)
	_, ok = ResolveVideoCapability(WhatsTokenSeedanceMiniModel, "global")
	require.False(t, ok)
	_, ok = ResolveVideoCapability("unknown-mini", "seedance")
	require.False(t, ok)
	s.SourceGroup = "private"
	s.Pricing.Rates = map[string]VideoRate{"480p": {Output: 2, Input: 1}, "720p": {Output: 2, Input: 1}}
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, UpdateVideoCatalog(string(raw)))
	_, ok = ResolveVideoCapability(s.ID, "seedance")
	require.False(t, ok, "stored scope cannot be bypassed by legacy fallback")
}

func TestSeedance20FastAndMiniDefaultSpecsDeclareEditTaskTypes(t *testing.T) {
	raw, err := os.ReadFile("testdata/seedance-catalog-patch-example.json")
	require.NoError(t, err)
	rows, err := ParseVideoCatalog(string(raw))
	require.NoError(t, err)
	want := []string{"auto", "reference", "edit", "extend"}
	require.Equal(t, want, rows["seedance-2.0-fast"].TaskTypes)

	oldCatalog, oldBook := VideoCatalogJSON(), EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, UpdateVideoCatalog(oldCatalog))
		require.NoError(t, UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, UpdateVideoCatalog("{}"))
	mini, ok := ResolveVideoCapability(WhatsTokenSeedanceMiniModel, "seedance")
	require.True(t, ok)
	require.Equal(t, want, mini.TaskTypes)

	require.NoError(t, UpdateEnterpriseCNYPricebook(`{
		"seedance-2.0-fast":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":30,"reference_video":18},"720p":{"output":30,"reference_video":18}}}},
		"seedance-2.0-mini":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":20,"reference_video":12},"720p":{"output":20,"reference_video":12}}}}
	}`))
	fast, ok := ResolveEnterpriseVideoModel("seedance-2.0-fast")
	require.True(t, ok)
	require.Equal(t, want, fast.TaskTypes)
	miniEnt, ok := ResolveEnterpriseVideoModel("seedance-2.0-mini")
	require.True(t, ok)
	require.Equal(t, want, miniEnt.TaskTypes)
}
