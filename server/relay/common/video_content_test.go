package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCanonicalVideoContentPreservesOrderAndRejectsAmbiguity(t *testing.T) {
	raw := map[string]any{"content": []any{
		map[string]any{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://example.invalid/a.wav"}},
		map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://example.invalid/i.png"}},
		map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example.invalid/v.mp4"}},
	}}
	items, present, err := ParseVideoContent(raw)
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, []VideoContentItem{{"audio_url", "reference_audio", "https://example.invalid/a.wav"}, {"image_url", "reference_image", "https://example.invalid/i.png"}, {"video_url", "reference_video", "https://example.invalid/v.mp4"}}, items)
	for _, content := range []any{"not-array", []any{false}, []any{map[string]any{"type": "image_url", "role": false, "url": "https://example.invalid/a"}}, []any{map[string]any{"type": "video_url", "role": "first_frame", "url": "https://example.invalid/a"}}, []any{map[string]any{"type": "image_url", "role": "first_frame", "url": "https://example.invalid/a"}, map[string]any{"type": "image_url", "role": "first_frame", "url": "https://example.invalid/b"}}} {
		_, _, err = ParseVideoContent(map[string]any{"content": content})
		require.Error(t, err)
	}
	_, err = VideoOperation(map[string]any{"operation": "image_to_video", "metadata": map[string]any{"operation": "reference_to_video"}})
	require.Error(t, err)
	// Admission tests and pre-channel parsing do not have ChannelMeta yet.
	require.NoError(t, validateUnadaptedVideoContent(nil, &RelayInfo{}, TaskSubmitReq{}))
	require.NoError(t, validateUnadaptedVideoContent(nil, &RelayInfo{PreConsumeChannelType: constant.ChannelTypeFal}, TaskSubmitReq{}))
}
