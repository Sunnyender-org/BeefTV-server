package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultGrokVideoFallbackPricesKeepUpstreamRates(t *testing.T) {
	prices := GetDefaultModelPriceMap()
	require.Equal(t, 0.125, prices["grok-imagine-video"])
	require.Equal(t, 0.20, prices["grok-imagine-video-1.5"])
	require.InDelta(t, 0.05, prices["grok-imagine-video"]*0.4, 1e-9)
	require.InDelta(t, 0.08, prices["grok-imagine-video-1.5"]*0.4, 1e-9)
}
