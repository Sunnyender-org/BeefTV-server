package ratio_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestHiggsfieldMagi2CatalogValidationPricingAndChannelGate(t *testing.T) {
	spec := VideoTemplate(PayloadHiggsfieldMagi2)
	spec.Pricing.Rates = map[string]VideoRate{
		"1080p": {Output: 0.6, Input: 0},
	}
	raw, err := common.Marshal(map[string]VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)

	parsed, err := ParseVideoCatalog(string(raw))
	require.NoError(t, err)
	got := parsed[HiggsfieldMagi2Model]
	require.Equal(t, "MAGI-2", got.Label)
	require.Equal(t, PayloadHiggsfieldMagi2, got.Payload)
	require.Equal(t, "1080p", got.DefaultResolution())
	require.Equal(t, 4, got.Seconds.Min)
	require.Equal(t, 30, got.Seconds.Max)
	require.Equal(t, 5, got.Seconds.Default)
	require.Equal(t, 10, got.Images.Max)
	require.Equal(t, 5, got.Videos.Max)
	require.Equal(t, 5, got.Audios.Max)
	require.True(t, got.Audio)
	require.True(t, got.AudioOnly)

	cost, err := got.Pricing.Cost("1080p", 5, 0, 10)
	require.NoError(t, err)
	require.InDelta(t, 3.0, cost, 1e-12)

	require.True(t, VideoSpecAllowsChannel(got, constant.ChannelTypeHiggsfield))
	require.False(t, VideoSpecAllowsChannel(got, constant.ChannelTypeFal))
	require.False(t, VideoSpecAllowsChannel(got, constant.ChannelTypeOpenAI))

	for _, tc := range []struct {
		name   string
		mutate func(*VideoModelSpec)
	}{
		{"wrong pricing mode", func(s *VideoModelSpec) { s.Pricing.Mode = "tokens" }},
		{"duration min below 4", func(s *VideoModelSpec) { s.Seconds.Min = 3 }},
		{"duration max above 30", func(s *VideoModelSpec) { s.Seconds.Max = 31 }},
		{"unsupported resolution", func(s *VideoModelSpec) {
			s.Resolutions = []string{"720p"}
			s.Pricing.Rates = map[string]VideoRate{"720p": {Output: 0.6}}
		}},
		{"unsupported ratio", func(s *VideoModelSpec) { s.Ratios = []string{"16:9", "adaptive"} }},
		{"images above 10", func(s *VideoModelSpec) { s.Images.Max = 11 }},
		{"videos above 5", func(s *VideoModelSpec) { s.Videos.Max = 6 }},
		{"audios above 5", func(s *VideoModelSpec) { s.Audios.Max = 6 }},
		{"nonzero reference image fee", func(s *VideoModelSpec) { s.Pricing.ReferenceImage = 0.1 }},
		{"nonzero reference video rate", func(s *VideoModelSpec) { s.Pricing.Rates["1080p"] = VideoRate{Output: 0.6, Input: 0.1} }},
		{"audio only without audio limit", func(s *VideoModelSpec) { s.AudioOnly = true; s.Audios.Max = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := VideoTemplate(PayloadHiggsfieldMagi2)
			s.Pricing.Rates = map[string]VideoRate{"1080p": {Output: 0.6}}
			tc.mutate(&s)
			badRaw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
			require.NoError(t, err)
			_, err = ParseVideoCatalog(string(badRaw))
			require.Error(t, err)
		})
	}
}
