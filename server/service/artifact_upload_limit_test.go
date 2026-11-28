package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The workspace cap stays the smaller bound, but each media type needs its own
// per-file ceiling: a 20 MB document limit would refuse every usable video.
func TestArtifactUploadLimitFollowsTheMediaType(t *testing.T) {
	require.EqualValues(t, MaxArtifactUploadFileSize, ArtifactUploadLimitForType("image"))
	require.EqualValues(t, MaxArtifactUploadFileSize, ArtifactUploadLimitForType("document"))
	require.EqualValues(t, MaxArtifactUploadFileSize, ArtifactUploadLimitForType("pptx"))
	require.EqualValues(t, MaxUserVideoUploadBytes, ArtifactUploadLimitForType("video"))
	require.EqualValues(t, MaxUserAudioUploadBytes, ArtifactUploadLimitForType("audio"))
	require.Less(t, MaxUserAudioUploadBytes, MaxUserVideoUploadBytes)
	require.Less(t, int64(MaxUserVideoUploadBytes), int64(MaxManagedVideoBytes), "a user upload must stay below the managed delivery ceiling")
}

func TestInferArtifactTypeRecognizesVideoAndAudio(t *testing.T) {
	cases := []struct {
		name, mime, filename, want string
	}{
		{"mp4 by mime", "video/mp4", "clip.bin", "video"},
		{"mp4 by extension", "application/octet-stream", "clip.mp4", "video"},
		{"mov by extension", "", "clip.mov", "video"},
		{"mp3 by mime", "audio/mpeg", "voice.bin", "audio"},
		{"wav by extension", "", "voice.wav", "audio"},
		{"m4a by extension", "", "voice.m4a", "audio"},
		{"image stays image", "image/png", "shot.png", "image"},
		{"text stays text", "text/plain", "notes.txt", "text"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, InferArtifactType("", tt.mime, tt.filename))
		})
	}
}

// The object store ceiling must admit what the type rules accept, otherwise a
// valid upload fails at the storage layer instead of the admission layer.
func TestArtifactFileCeilingAdmitsUserVideo(t *testing.T) {
	key, err := BuildOpaqueObjectKey(ObjectKindArtifactFile, []byte("0123456789abcdef"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, objectPutMaxBytes(key), MaxUserVideoUploadBytes)
}
