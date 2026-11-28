package ratio_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func tokenHubKlingCatalogSpec() VideoModelSpec {
	s := VideoTemplate(PayloadTokenHubKling)
	s.ID, s.Label = "kling-video-v3", "TokenHub 可灵视频"
	s.Pricing = VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{"720p": {Output: 1.2}}}
	return s
}

func TestVideoTemplateTokenHubKlingDefaults(t *testing.T) {
	s := VideoTemplate(PayloadTokenHubKling)
	require.Equal(t, PayloadTokenHubKling, s.Payload)
	require.Equal(t, "kling", s.Family)
	require.Equal(t, TokenHubKlingSourceGroup, s.SourceGroup)
	require.False(t, s.InheritsSource)
	require.False(t, s.OutputUpload)
	require.True(t, s.Audio)
	require.Equal(t, []string{"720p"}, s.Resolutions)
	require.Equal(t, []string{"16:9", "9:16", "1:1"}, s.Ratios)
	require.Equal(t, 1, s.Images.Max)
	require.Equal(t, 0, s.Videos.Max)
	require.Equal(t, 0, s.Audios.Max)
	require.Equal(t, "seconds", s.Pricing.Mode)
	require.NotNil(t, s.Seconds)
	require.Equal(t, 3, s.Seconds.Min)
	require.Equal(t, 15, s.Seconds.Max)
	require.Equal(t, 5, s.Seconds.Default)
	// The Seedance-only capability flags must stay off: the catalog rejects them
	// for every other protocol.
	require.False(t, s.Seconds.Auto)
	require.False(t, s.AudioOnly)
	require.False(t, s.WebSearch)
	require.False(t, s.FrameRatioAdaptive)
	require.Empty(t, s.TaskTypes)
	require.Empty(t, s.OutputFormats)
	require.Empty(t, s.Unsupported)
}

func TestParseVideoCatalogAcceptsTokenHubKlingSecondsOnly(t *testing.T) {
	s := tokenHubKlingCatalogSpec()
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	parsed, err := ParseVideoCatalog(string(raw))
	require.NoError(t, err)
	require.Equal(t, PayloadTokenHubKling, parsed[s.ID].Payload)

	for _, mode := range []string{"tokens", "combined_seconds", ""} {
		bad := s
		bad.Pricing = VideoPricing{Mode: mode, Rates: map[string]VideoRate{"720p": {Output: 1.2}}}
		raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: bad})
		require.NoError(t, err)
		_, err = ParseVideoCatalog(string(raw))
		require.ErrorContains(t, err, "TokenHub Kling requires additive second pricing", mode)
	}
}

func TestParseVideoCatalogRejectsExtendedCapabilitiesOnTokenHubKling(t *testing.T) {
	s := tokenHubKlingCatalogSpec()
	for name, mutate := range map[string]func(*VideoModelSpec){
		"inherits source":  func(v *VideoModelSpec) { v.InheritsSource = true },
		"automatic length": func(v *VideoModelSpec) { v.Seconds.Auto = true },
		"audio only":       func(v *VideoModelSpec) { v.AudioOnly = true },
		"web search":       func(v *VideoModelSpec) { v.WebSearch = true },
		"frame adaptive":   func(v *VideoModelSpec) { v.FrameRatioAdaptive = true },
		"task types":       func(v *VideoModelSpec) { v.TaskTypes = []string{"auto"} },
		"output formats":   func(v *VideoModelSpec) { v.OutputFormats = []string{"mp4"} },
		"unsupported list": func(v *VideoModelSpec) { v.Unsupported = []string{"seed"} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := s
			seconds := *s.Seconds
			bad.Seconds = &seconds
			mutate(&bad)
			raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: bad})
			require.NoError(t, err)
			_, err = ParseVideoCatalog(string(raw))
			require.Error(t, err)
		})
	}
}

func TestParseVideoCatalogRejectsUnpricedTokenHubKling(t *testing.T) {
	s := tokenHubKlingCatalogSpec()
	s.Pricing = VideoPricing{Mode: "seconds", Rates: map[string]VideoRate{}}
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "video prices are required")

	s = tokenHubKlingCatalogSpec()
	s.Resolutions = []string{"720p", "1080p"}
	raw, err = common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	_, err = ParseVideoCatalog(string(raw))
	require.ErrorContains(t, err, "resolution 1080p has no price")
}

func TestVideoSpecAllowsChannelGatesTokenHubKlingToTencent(t *testing.T) {
	s := VideoTemplate(PayloadTokenHubKling)
	require.True(t, VideoSpecAllowsChannel(s, constant.ChannelTypeTencent))
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeDoubaoVideo, constant.ChannelTypeGrokBuild, constant.ChannelTypeKling} {
		require.False(t, VideoSpecAllowsChannel(s, channelType), channelType)
	}
}

func TestVideoCatalogAppliesToSourceGroupAndCNYPricebook(t *testing.T) {
	old := VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, UpdateVideoCatalog(old)) })
	s := tokenHubKlingCatalogSpec()
	raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, UpdateVideoCatalog(string(raw)))

	_, ok := ResolveVideoModel(s.ID, TokenHubKlingSourceGroup)
	require.True(t, ok)
	_, ok = ResolveVideoModel(s.ID, WorkBuddyCNYPricebookGroup)
	require.True(t, ok)
	_, ok = ResolveVideoModel(s.ID, GlobalUSDPricebookGroup)
	require.False(t, ok)
	_, ok = ResolveVideoModel(s.ID, "seedance")
	require.False(t, ok)
}
