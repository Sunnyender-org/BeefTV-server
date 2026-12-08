package ratio_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestSandAIMagi2CatalogValidationPricingAndChannelGate(t *testing.T) {
	spec := VideoTemplate(PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]VideoRate{
		"1080p": {Output: 0.5, Input: 0},
	}
	raw, err := common.Marshal(map[string]VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)

	parsed, err := ParseVideoCatalog(string(raw))
	require.NoError(t, err)
	got := parsed[SandAIMagi2Model]
	require.Equal(t, "MAGI-2", got.Label)
	require.Equal(t, PayloadSandAIMagi2, got.Payload)
	require.Equal(t, "1080p", got.DefaultResolution())
	require.Equal(t, 4, got.Seconds.Min)
	require.Equal(t, 30, got.Seconds.Max)
	require.Equal(t, 5, got.Seconds.Default)
	require.Equal(t, 10, got.Images.Max)
	require.Equal(t, 30_000_000, got.Images.MaxBytes)
	require.Equal(t, 16, got.Images.MinWidth)
	require.Equal(t, 10000, got.Images.MaxWidth)
	require.Equal(t, 5, got.Videos.Max)
	require.Equal(t, 200_000_000, got.Videos.MaxBytes)
	require.Equal(t, 5, got.Audios.Max)
	require.Equal(t, 15_000_000, got.Audios.MaxBytes)
	require.True(t, got.Audio)
	require.True(t, got.AudioOnly)

	cost, err := got.Pricing.Cost("1080p", 5, 0, 10)
	require.NoError(t, err)
	require.InDelta(t, 2.5, cost, 1e-12)

	require.True(t, VideoSpecAllowsChannel(got, constant.ChannelTypeSandAI))
	require.True(t, VideoSpecAllowsChannel(got, constant.ChannelTypeTencent))
	require.False(t, VideoSpecAllowsChannel(got, constant.ChannelTypeHiggsfield))
	require.False(t, VideoSpecAllowsChannel(got, constant.ChannelTypeFal))
	require.False(t, VideoSpecAllowsChannel(got, constant.ChannelTypeOpenAI))

	minW, maxW, minH, maxH, minA, maxA, ok := got.EffectiveImageDimensionBounds()
	require.True(t, ok)
	require.Equal(t, 16, minW)
	require.Equal(t, 10000, maxW)
	require.Equal(t, 16, minH)
	require.Equal(t, 10000, maxH)
	require.InDelta(t, 0.01, minA, 1e-9)
	require.InDelta(t, 100.0, maxA, 1e-9)
}
