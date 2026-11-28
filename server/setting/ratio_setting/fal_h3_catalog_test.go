package ratio_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
)

func TestFalH3CatalogCNYMarkupAndProtocolGate(t *testing.T) {
	data, err := os.ReadFile("../../docs/runbooks/fal-h3-max-turbo-catalog.json")
	require.NoError(t, err)
	rows, err := ParseVideoCatalog(string(data))
	require.NoError(t, err)
	spec := rows[FalH3Model]
	require.Equal(t, "768p", spec.DefaultResolution())
	for resolution, upstream := range map[string]float64{"480p": 0.015, "768p": 0.024, "1080p": 0.048} {
		rate := spec.Pricing.Rates[resolution].Output
		require.InDelta(t, upstream*6.7814*1.5, rate, 1e-12)
		cost, err := spec.Pricing.Cost(resolution, 5, 0, 2)
		require.NoError(t, err)
		require.InDelta(t, 5*rate, cost, 1e-12)
	}
	require.True(t, VideoSpecAllowsChannel(spec, constant.ChannelTypeFal))
	require.False(t, VideoSpecAllowsChannel(spec, constant.ChannelTypeMiniMax))
	require.False(t, VideoSpecAllowsChannel(spec, constant.ChannelTypeOpenAI))
	for _, mutate := range []func(*VideoModelSpec){func(s *VideoModelSpec) { s.Pricing.Mode = "tokens" }, func(s *VideoModelSpec) { s.Images.Max = 3 }, func(s *VideoModelSpec) { s.Videos.Max = 1 }, func(s *VideoModelSpec) { s.Audios.Max = 2 }, func(s *VideoModelSpec) { s.Resolutions = []string{"720p"} }, func(s *VideoModelSpec) { s.Pricing.ReferenceImage = 1 }} {
		s := VideoTemplate(PayloadFalH3)
		s.Pricing = spec.Pricing
		mutate(&s)
		raw, err := common.Marshal(map[string]VideoModelSpec{s.ID: s})
		require.NoError(t, err)
		_, err = ParseVideoCatalog(string(raw))
		require.Error(t, err)
	}
}
