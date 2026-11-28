package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSeedanceImageLabelsAreSharedAndDoNotMutateInput(t *testing.T) {
	character := map[string]any{"type": "image_url", "role": "悟空", "image_url": map[string]any{"url": "https://example.invalid/character.png"}}
	raw := map[string]any{"content": []any{
		map[string]any{"type": "image_url", "role": "first_frame"},
		character,
		map[string]any{"type": "video_url", "role": "reference_video"},
		map[string]any{"type": "image_url", "role": "reference"},
	}}
	for i := 0; i < 3; i++ {
		eff, err := ParseSeedanceEffective(raw)
		require.NoError(t, err)
		require.Equal(t, "reference_image", eff.Items[1]["role"])
		require.Equal(t, "reference_image", eff.Items[3]["role"])
		require.Equal(t, "悟空", character["role"])
		require.Equal(t, "original\n参考图2对应：\"悟空\"。", eff.AppendImageLabels("original"))
		images, videos, _, first, last := eff.MediaCounts()
		require.Equal(t, 3, images)
		require.Equal(t, 1, videos)
		require.True(t, first)
		require.False(t, last)
	}
	// Shadowed metadata must not leak labels into an explicitly empty request.
	eff, err := ParseSeedanceEffective(map[string]any{"content": []any{}, "metadata": raw})
	require.NoError(t, err)
	require.Empty(t, eff.Items)
	require.Equal(t, "original", eff.AppendImageLabels("original"))
}
