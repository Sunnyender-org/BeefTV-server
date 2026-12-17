package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
)

func TestReferenceMP4DurationRoundsUpLikeTokenBox(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	duration, seconds, resolution, err := referenceMP4Metadata(context.Background(), data)
	require.NoError(t, err)
	require.InDelta(t, 4.04, duration, 0.02)
	require.Equal(t, 5, seconds)
	require.Equal(t, "480p", resolution)
	n, err := referenceMP4Seconds(context.Background(), data)
	require.NoError(t, err)
	require.Equal(t, 5, n)
	_, err = referenceMP4Seconds(context.Background(), []byte("not an MP4"))
	require.Error(t, err)
}

func TestMeasureLoadedReferenceVideoPreservesBytesAndDuration(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	video, err := MeasureReferenceVideo(context.Background(), data)
	require.NoError(t, err)
	require.Equal(t, data, video.Data)
	require.InDelta(t, 4.04, video.DurationSeconds, 0.02)
	require.Equal(t, "480p", video.Resolution)
	_, err = MeasureReferenceVideo(context.Background(), []byte("invalid"))
	require.Error(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = MeasureReferenceVideo(ctx, data)
	require.ErrorIs(t, err, context.Canceled)
}

func TestReferenceDurationUsesTrackEditsAndRejectsShortMovieHeader(t *testing.T) {
	exact, err := os.ReadFile("testdata/reference-exact-4-seconds-audio.mp4")
	require.NoError(t, err)
	n, err := referenceMP4Seconds(context.Background(), exact)
	require.NoError(t, err)
	require.Equal(t, 4, n, "AAC encoder padding must not add a billed second")
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	i := bytes.Index(data, []byte("mvhd"))
	require.Positive(t, i)
	require.Zero(t, data[i+4])
	binary.BigEndian.PutUint32(data[i+20:i+24], 1000)
	n, err = referenceMP4Seconds(context.Background(), data)
	require.NoError(t, err)
	require.Equal(t, 5, n, "short movie duration must not hide longer track/edit duration")
	data, err = os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	i = bytes.Index(data, []byte("elst"))
	require.Positive(t, i)
	require.Zero(t, data[i+4])
	binary.BigEndian.PutUint32(data[i+12:i+16], 1000)
	n, err = referenceMP4Seconds(context.Background(), data)
	require.NoError(t, err)
	require.Equal(t, 1, n, "a presented one-second edit must match ffprobe's one-second format duration")
}

func TestReferenceVideoRejectsPrivateAndNonHTTPSURLs(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "http://example.test/video.mp4", "https://127.0.0.1/video.mp4", "https://169.254.169.254/latest/meta-data", "https://user:password@example.test/a.mp4"} {
		_, err := LoadReferenceVideo(context.Background(), u)
		require.Error(t, err)
	}
}

func TestMeasureReferenceVideoAcceptsFragmentedMP4(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-fragmented-6-seconds.mp4")
	require.NoError(t, err)
	video, err := MeasureReferenceVideo(context.Background(), data)
	require.NoError(t, err)
	require.InDelta(t, 6.0, video.DurationSeconds, 0.05)
	require.Equal(t, 6, video.Seconds)
	require.Equal(t, "480p", video.Resolution)
}
