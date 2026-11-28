package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEffectiveVideoDurationPrefersSecondsOverShadowedGarbage(t *testing.T) {
	n, present, err := EffectiveVideoDuration(map[string]any{
		"seconds":  "5",
		"duration": 99,
		"metadata": map[string]any{"duration": -7},
	})
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, 5, n)

	n, present, err = EffectiveVideoDuration(map[string]any{"duration": -1, "metadata": map[string]any{"duration": 99}})
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, -1, n)

	_, present, err = EffectiveVideoDuration(map[string]any{"prompt": "cube"})
	require.NoError(t, err)
	require.False(t, present)

	_, _, err = EffectiveVideoDuration(map[string]any{"seconds": "oops", "duration": 4})
	require.Error(t, err)

	n, present, err = EffectiveVideoDuration(map[string]any{"metadata": map[string]any{"seconds": "8"}})
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, 8, n)

	n, present, err = EffectiveVideoDuration(map[string]any{"metadata": map[string]any{"duration_seconds": 10}})
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, 10, n)

	n, present, err = EffectiveVideoDuration(map[string]any{"metadata": map[string]any{"seconds": 6, "duration": 6}})
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, 6, n)

	_, _, err = EffectiveVideoDuration(map[string]any{"metadata": map[string]any{"seconds": 12, "duration": 6}})
	require.Error(t, err)
}

func TestEffectiveVideoResolutionPrefersTopLevel(t *testing.T) {
	require.Equal(t, "1080p", EffectiveVideoResolution(map[string]any{"resolution": "1080p", "metadata": map[string]any{"resolution": "480p"}}))
	require.Equal(t, "720p", EffectiveVideoResolution(map[string]any{"metadata": map[string]any{"resolution": "720p"}}))
	require.Equal(t, "", EffectiveVideoResolution(map[string]any{"resolution": "", "metadata": map[string]any{"resolution": "480p"}}))
}
