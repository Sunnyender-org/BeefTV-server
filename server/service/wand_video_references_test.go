package service

import (
	"encoding/base64"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWandReferencesMeasureActualInputAndKeepVersionLimits(t *testing.T) {
	data, err := os.ReadFile("testdata/wand-reference-2s.mp4")
	require.NoError(t, err)
	source := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(data)
	for _, version := range []string{"1.0-pro", "1.5-pro", "1.0-lite"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
		b, err := WandVideoReferenceBilling(c, version, []map[string]string{{"Category": "Video", "Url": source}})
		require.NoError(t, err, version)
		require.Equal(t, 1, b.InputVideoCount)
		require.InDelta(t, 2, b.InputVideoSeconds, .001)
		require.Equal(t, version, b.Version)
		_, err = WandVideoReferenceBilling(c, version, []map[string]string{{"Category": "Video", "Url": "data:video/mp4;base64,YmFk"}})
		require.Error(t, err)
		refs := make([]map[string]string, 4)
		for i := range refs {
			refs[i] = map[string]string{"Category": "Video", "Url": source}
		}
		_, err = WandVideoReferenceBilling(c, version, refs)
		require.Equal(t, version == "1.5-pro", err == nil)
		if version != "1.0-lite" {
			c.Set("measured_reference_video_metadata", map[string]ReferenceVideoMetadata{
				"https://example.com/ntsc.mp4": {Width: 1280, Height: 720, DurationSeconds: 4, FrameRate: 24000.0 / 1001.0, VideoCodec: "avc1", SizeBytes: 1024},
				"https://example.com/low.mp4":  {Width: 1280, Height: 720, DurationSeconds: 4, FrameRate: 23.0, VideoCodec: "avc1", SizeBytes: 1024},
			})
			_, err = WandVideoReferenceBilling(c, version, []map[string]string{{"Category": "Video", "Url": "https://example.com/ntsc.mp4"}})
			require.NoError(t, err, version+" 23.976fps")
			_, err = WandVideoReferenceBilling(c, version, []map[string]string{{"Category": "Video", "Url": "https://example.com/low.mp4"}})
			require.Error(t, err, version+" 23fps")
		}
	}
}

func TestWandMeasuredReferencesExerciseOrdinarySeedanceSelection(t *testing.T) {
	data, err := os.ReadFile("testdata/wand-reference-2s.mp4")
	require.NoError(t, err)
	for _, cached := range []bool{false, true} {
		for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
			setupCompactChannelSelectTest(t, cached)
			seedWandPreferenceRoutes(t, name)
			if cached {
				// Refresh after both exact-model abilities have been written.
				model.InitChannelCache()
			}
			c := newTestGinContext()
			c.Set("token_site_scope", "enterprise")
			c.Set(VideoSubmissionContextKey, &model.VideoSubmission{ID: "ordinary-mixed-reference"})
			c.Request = httptest.NewRequest("POST", "/v1/video/generations", strings.NewReader(`{"model":"`+name+`","prompt":"Video 1 motion","seconds":"4","resolution":"720p","video_urls":["data:video/mp4;base64,`+base64.StdEncoding.EncodeToString(data)+`"]}`))
			c.Request.Header.Set("Content-Type", "application/json")
			ch, err := getRandomSatisfiedChannelWithCompactFallback(c, "企业", name, 0, nil, "")
			require.NoError(t, err)
			require.Equal(t, 486, ch.Id)
			_, pinned := c.Get("specific_channel_id")
			require.False(t, pinned)
		}
	}
}
