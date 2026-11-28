package doubao

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSeedance25EditExtendAudioAndLimitsReachWire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	twoFive := seedance25Spec()
	two := seedance20Spec()
	saveSeedanceCatalog(t, twoFive, two)

	t.Run("edit", func(t *testing.T) {
		got, factor := seedanceRecordedSubmit(t, map[string]any{
			"model": twoFive.ID, "prompt": "Recolor the jacket.", "duration": -1, "ratio": "adaptive",
			"metadata": map[string]any{"omni_reference_task_type": "edit", "output_format": "mov", "priority": 0, "safety_identifier": "userhash0123", "return_last_frame": true, "callback_url": "https://example.invalid/hook"},
			"content":  []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/clip.mp4"}, "role": "reference_video"}},
		}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.Equal(t, "edit", got.OmniReferenceTaskType)
		require.Equal(t, "mov", got.OutputFormat)
		require.Equal(t, "adaptive", got.Ratio)
		require.NotNil(t, got.Duration)
		require.EqualValues(t, -1, *got.Duration)
		require.Equal(t, "720p", got.Resolution)
		require.NotNil(t, got.Priority)
		require.EqualValues(t, 0, *got.Priority)
		require.Equal(t, "userhash0123", got.SafetyIdentifier)
		require.Equal(t, "https://example.invalid/hook", got.CallbackURL)
		require.InDelta(t, twoFive.Pricing.Rates["720p"].Input, twoFive.Pricing.BaseTokenPrice()*factor, 1e-9)
	})
	t.Run("extend", func(t *testing.T) {
		got, _ := seedanceRecordedSubmit(t, map[string]any{
			"model": twoFive.ID, "prompt": "Continue walking.", "duration": 8, "ratio": "adaptive",
			"metadata": map[string]any{"omni_reference_task_type": "extend", "output_format": "mp4"},
			"content":  []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/clip.mp4"}, "role": "reference_video"}},
		}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.Equal(t, "extend", got.OmniReferenceTaskType)
		require.EqualValues(t, 8, *got.Duration)
	})
	t.Run("audio only", func(t *testing.T) {
		got, factor := seedanceRecordedSubmit(t, map[string]any{
			"model": twoFive.ID, "prompt": "A singer on a dark stage.", "duration": 12,
			"content": []any{map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://example.invalid/voice.wav"}, "role": "reference_audio"}},
		}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.Equal(t, "audio_url", got.Content[0].Type)
		require.InDelta(t, twoFive.Pricing.Rates["720p"].Output, twoFive.Pricing.BaseTokenPrice()*factor, 1e-9)
	})
	t.Run("30s and 30 images", func(t *testing.T) {
		images := make([]any, 0, 30)
		for i := 0; i < 30; i++ {
			images = append(images, map[string]any{"type": "image_url", "image_url": map[string]any{"url": fmt.Sprintf("https://example.invalid/%d.png", i)}, "role": "reference_image"})
		}
		got, _ := seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "Keep the wardrobe.", "duration": 30, "content": images}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.Equal(t, 31, len(got.Content)) // 30 images + prompt text
		require.EqualValues(t, 30, *got.Duration)
	})
	t.Run("10 reference videos", func(t *testing.T) {
		videos := make([]any, 0, 10)
		for i := 0; i < 10; i++ {
			videos = append(videos, map[string]any{"type": "video_url", "video_url": map[string]any{"url": fmt.Sprintf("https://example.invalid/%d.mp4", i)}, "role": "reference_video"})
		}
		got, _ := seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "Mix the clips.", "seconds": "-1", "content": videos}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.Equal(t, "video_url", got.Content[0].Type)
		require.EqualValues(t, -1, *got.Duration)
	})
}

func TestSeedance20AudioWithImageAndWinningDurationReachWire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	two := seedance20Spec()
	saveSeedanceCatalog(t, two)
	c, info, a := seedanceClient(t, map[string]any{"model": two.ID, "prompt": "cube", "duration": 0}, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"})
	require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
	got, _ := seedanceRecordedSubmit(t, map[string]any{
		"model": two.ID, "prompt": "Match this voice.", "seconds": "5", "duration": 99, "ratio": "21:9",
		"metadata": map[string]any{"duration": 99, "generate_audio": false, "watermark": false},
		"content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/face.png"}, "role": "reference_image"},
			map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://example.invalid/a.mp3"}, "role": "reference_audio"},
		},
	}, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"})
	require.Equal(t, "21:9", got.Ratio)
	require.EqualValues(t, 5, *got.Duration)
	require.Equal(t, "audio_url", got.Content[1].Type)
	require.NotNil(t, got.GenerateAudio)
	require.Equal(t, false, bool(*got.GenerateAudio))
}

func TestSeedanceResponseMetadataKeepsCustomerFields(t *testing.T) {
	raw := []byte(`{"status":"succeeded","resolution":"720p","duration":11,"ratio":"16:9","output_format":"mov","framespersecond":24,"generate_audio":true,"content":{"video_url":"https://example.invalid/out.mp4","last_frame_url":"https://example.invalid/last.png"},"usage":{"completion_tokens":411300,"total_tokens":411300,"tool_usage":{"web_search":2}}}`)
	data, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{TaskID: "task_local", Status: model.TaskStatusSuccess, Data: raw})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(data, &got))
	meta, _ := got["metadata"].(map[string]any)
	require.Equal(t, "https://example.invalid/out.mp4", meta["url"])
	require.Equal(t, "https://example.invalid/last.png", meta["last_frame_url"])
	require.Equal(t, float64(11), meta["duration"])
	require.Equal(t, "720p", meta["resolution"])
	require.Equal(t, "16:9", meta["ratio"])
	require.Equal(t, "mov", meta["output_format"])
	require.Equal(t, float64(24), meta["framespersecond"])
	require.Equal(t, true, meta["generate_audio"])
	usage, _ := meta["usage"].(map[string]any)
	require.Equal(t, float64(411300), usage["total_tokens"])
	toolUsage, _ := usage["tool_usage"].(map[string]any)
	require.Equal(t, float64(2), toolUsage["web_search"])
	_, hasModel := meta["model"]
	require.False(t, hasModel)
}

func seedance25Spec() ratio_setting.VideoModelSpec {
	s := seedanceTokenSpec("seedance-2.5-self-developed", []string{"720p", "1080p"}, map[string]ratio_setting.VideoRate{
		"720p": {Output: 65.304882, Input: 39.060864}, "1080p": {Output: 83.614662, Input: 50.046732},
	})
	s.Images = ratio_setting.VideoReferenceLimits{Max: 30, MaxBytes: 30 * 1024 * 1024}
	s.Videos = ratio_setting.VideoReferenceLimits{Max: 10, MaxBytes: 200 * 1024 * 1024, MaxTotalSeconds: 30}
	s.Audios = ratio_setting.VideoReferenceLimits{Max: 10, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 30}
	s.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: -1, Auto: true}
	s.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	s.AudioOnly = true
	s.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	s.OutputFormats = []string{"mp4", "mov"}
	s.FrameRatioAdaptive = true
	s.Unsupported = []string{"seed", "camera_fixed", "frames"}
	s.WebSearch = true
	return s
}

func seedance20Spec() ratio_setting.VideoModelSpec {
	s := seedanceTokenSpec("seedance-2.0-self-developed", []string{"720p", "1080p", "2k", "4k"}, map[string]ratio_setting.VideoRate{
		"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322},
		"2k": {Output: 46.995102, Input: 28.685322}, "4k": {Output: 24.41304, Input: 14.647824},
	})
	s.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	s.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 200 * 1024 * 1024, MaxTotalSeconds: 15}
	s.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	s.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 15, Default: 4, Auto: true}
	s.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	s.Unsupported = []string{"seed", "camera_fixed", "frames"}
	s.WebSearch = true
	return s
}
