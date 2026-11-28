package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVideoPriceLadderRoundTripAndResolutionLookup(t *testing.T) {
	previous := VideoPriceLadder2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateVideoPriceLadderByJSONString(previous)) })

	raw := `{"grok-imagine-video-1.5":{"480p_cny":0.6,"720p_cny":1.05,"1080p_cny":1.875,"reference_image_cny":0.08}}`
	require.NoError(t, UpdateVideoPriceLadderByJSONString(raw))
	price, ok := ResolveVideoPriceLadder("grok-imagine-video-1.5")
	require.True(t, ok)
	require.InDelta(t, 0.6, VideoResolutionPriceCNY(price, "480p"), 1e-9)
	require.InDelta(t, 1.05, VideoResolutionPriceCNY(price, "720p"), 1e-9)
	require.InDelta(t, 1.875, VideoResolutionPriceCNY(price, "1080p"), 1e-9)
	require.InDelta(t, 0.6, VideoResolutionPriceCNY(price, "unknown"), 1e-9)
}

func TestVideoPriceLadderRejectsInvalidOrNonMonotonicPrices(t *testing.T) {
	for _, raw := range []string{
		`{}`,
		`{"other-video":{"480p_cny":1,"720p_cny":2,"1080p_cny":3,"reference_image_cny":0}}`,
		`{"grok-imagine-video-1.5":{"480p_cny":0,"720p_cny":1,"1080p_cny":2,"reference_image_cny":0}}`,
		`{"grok-imagine-video-1.5":{"480p_cny":1,"720p_cny":0.8,"1080p_cny":2,"reference_image_cny":0}}`,
		`{"grok-imagine-video-1.5":{"480p_cny":1,"720p_cny":2,"1080p_cny":3,"reference_image_cny":-0.1}}`,
	} {
		_, err := ParseVideoPriceLadder(raw)
		require.Error(t, err)
	}
}

func TestUsesDomesticVideoPriceLadderOnlyForCNYGroups(t *testing.T) {
	require.True(t, UsesDomesticVideoPriceLadder("grok"))
	require.True(t, UsesDomesticVideoPriceLadder("workbuddy"))
	require.False(t, UsesDomesticVideoPriceLadder("global"))
}

func TestDefaultGrokEditPriceUsesExistingVideoLadder(t *testing.T) {
	price, ok := ResolveVideoPriceLadder(GrokVideoModel)
	require.True(t, ok)
	require.InDelta(t, 0.42, price.Price720pCNY, 1e-9)
	require.InDelta(t, 0.06, price.ReferenceVideoCNY, 1e-9)
}
