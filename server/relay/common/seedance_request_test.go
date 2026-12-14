package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseSeedanceEffectiveContentReplacesLegacySources(t *testing.T) {
	overflow := []any{}
	for i := 0; i < 10; i++ {
		overflow = append(overflow, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/x.png"}})
	}
	eff, err := ParseSeedanceEffective(map[string]any{"content": nil, "metadata": map[string]any{"content": overflow}})
	require.NoError(t, err)
	require.Empty(t, eff.Items)
	eff, err = ParseSeedanceEffective(map[string]any{"content": []any{}, "image": "https://example.invalid/legacy.png", "metadata": map[string]any{"content": overflow}})
	require.NoError(t, err)
	require.Empty(t, eff.Items)
	eff, err = ParseSeedanceEffective(map[string]any{"images": []any{"https://example.invalid/a.png", "https://example.invalid/b.png"}})
	require.NoError(t, err)
	require.Equal(t, 2, len(eff.Items))
	eff, err = ParseSeedanceEffective(map[string]any{
		"content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/a.png"}}},
		"image":   "https://example.invalid/legacy.png",
	})
	require.NoError(t, err)
	images, _, _, _, _ := eff.MediaCounts()
	require.Equal(t, 1, images)
}

func TestParseSeedanceEffectiveKeepsTopZerosAndIgnoresShadowedGarbage(t *testing.T) {
	eff, err := ParseSeedanceEffective(map[string]any{
		"duration": 5, "generate_audio": false, "return_last_frame": true, "priority": 0,
		"metadata": map[string]any{"duration": "bad", "generate_audio": true, "model": "other"},
	})
	require.NoError(t, err)
	require.Equal(t, 5, *eff.Duration)
	require.Equal(t, false, *eff.GenerateAudio)
	require.Equal(t, true, *eff.ReturnLastFrame)
	require.Equal(t, 0, *eff.Priority)
	require.True(t, eff.MetadataModel)
}

func TestParseSeedanceBeefTVGroupedMultimodalAliasesPreserveEveryReference(t *testing.T) {
	raw := map[string]any{
		"image_urls": []any{"https://example.invalid/face.jpg"},
		"video_urls": []any{"data:video/mp4;base64,AAAA"},
		"audio_urls": []any{"data:audio/wav;base64,AAAA"},
	}
	eff, err := ParseSeedanceEffective(raw)
	require.NoError(t, err)
	images, videos, audios, _, _ := eff.MediaCounts()
	require.Equal(t, 1, images)
	require.Equal(t, 1, videos)
	require.Equal(t, 1, audios)
	require.Equal(t, "reference_video", eff.Items[1]["role"])
	require.Equal(t, "reference_audio", eff.Items[2]["role"])
	raw["reference_videos"] = []any{"https://example.invalid/other.mp4"}
	_, err = ParseSeedanceEffective(raw)
	require.ErrorContains(t, err, "cannot be combined")
	raw["content"] = []any{}
	eff, err = ParseSeedanceEffective(raw)
	require.NoError(t, err)
	require.Empty(t, eff.Items, "explicit content keeps its existing precedence")
}

func TestParseSeedanceReferenceAliasesHonorMetadataAndTopLevelPrecedence(t *testing.T) {
	for _, key := range []string{"video_urls", "reference_videos"} {
		raw := map[string]any{"metadata": map[string]any{key: []any{"https://example.invalid/meta.mp4"}, "audio_urls": []any{"https://example.invalid/meta.wav"}}}
		eff, err := ParseSeedanceEffective(raw)
		require.NoError(t, err)
		_, videos, audios, _, _ := eff.MediaCounts()
		require.Equal(t, 1, videos)
		require.Equal(t, 1, audios)
		raw["video_urls"] = []any{}
		eff, err = ParseSeedanceEffective(raw)
		require.NoError(t, err)
		_, videos, _, _, _ = eff.MediaCounts()
		require.Zero(t, videos, "an explicit top-level empty list overrides metadata, including its canonical spelling")
	}
	_, err := ParseSeedanceEffective(map[string]any{"metadata": map[string]any{"video_urls": []any{}, "reference_videos": []any{}}})
	require.ErrorContains(t, err, "cannot be combined")
}

func TestParseSeedanceEffectiveDerivesRatioFromSize(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  map[string]any
		want string
	}{
		{"size ratio literal", map[string]any{"size": "9:16"}, "9:16"},
		{"size pixel 720x1280", map[string]any{"size": "720x1280"}, "9:16"},
		{"size pixel 1080x1920", map[string]any{"size": "1080x1920"}, "9:16"},
		{"size pixel 480x854", map[string]any{"size": "480x854"}, "9:16"},
		{"explicit ratio beats size", map[string]any{"ratio": "16:9", "size": "720x1280"}, "16:9"},
		{"resolution tier size ignored", map[string]any{"size": "720p"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eff, err := ParseSeedanceEffective(tc.raw)
			require.NoError(t, err)
			if tc.want == "" {
				require.Nil(t, eff.Ratio)
			} else {
				require.NotNil(t, eff.Ratio)
				require.Equal(t, tc.want, *eff.Ratio)
			}
		})
	}
}
