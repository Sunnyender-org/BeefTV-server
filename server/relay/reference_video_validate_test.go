package relay

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSeedanceVideoPixelRegression(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
		bad  bool
	}{{"reported", 432, 768, true}, {"portrait", 480, 854, false}, {"square", 640, 640, false}, {"missing", 0, 0, true}, {"4k", 3840, 2160, false}, {"oversize", 4000, 3000, true}} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
			item := map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.com/clip.mp4"}, "width": 1920, "height": 1080}
			err := validateMeasuredSeedanceVideos(c, ratio_setting.VideoModelSpec{}, []map[string]any{item}, 15, func(context.Context, string) (service.ReferenceVideoMetadata, error) {
				return service.ReferenceVideoMetadata{Width: tc.w, Height: tc.h, DurationSeconds: 4.833, SizeBytes: 4000}, nil
			})
			if tc.bad {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if tc.name == "reported" {
				require.ErrorContains(t, err, "331776（432×768）")
				require.ErrorContains(t, err, "409600–8295044")
			}
		})
	}
}
func TestSeedanceVideoOpaqueAndTotal(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	calls := 0
	load := func(context.Context, string) (service.ReferenceVideoMetadata, error) {
		calls++
		return service.ReferenceVideoMetadata{Width: 640, Height: 640, DurationSeconds: 8}, nil
	}
	item := func(url string) map[string]any {
		return map[string]any{"type": "video_url", "video_url": map[string]any{"url": url}}
	}
	require.NoError(t, validateMeasuredSeedanceVideos(c, ratio_setting.VideoModelSpec{}, []map[string]any{item("asset://native")}, 15, load))
	require.Zero(t, calls)
	require.ErrorContains(t, validateMeasuredSeedanceVideos(c, ratio_setting.VideoModelSpec{}, []map[string]any{item("https://example.com/clip"), item("https://example.com/clip")}, 15, load), "总时长")
	require.Equal(t, 1, calls)
	require.Equal(t, float64(30), seedanceReferenceAudioMax("seedance-2.5-official"))
}

func TestSeedanceReferenceFPSIsConversionScoped(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		for _, fps := range []float64{0, 12, 23.976, 24, 30, 59.94, 60, 120} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
			c.Set("seedance_material_conversion", conversion)
			item := map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.com/clip"}}
			err := validateMeasuredSeedanceVideos(c, ratio_setting.VideoModelSpec{}, []map[string]any{item}, 15, func(context.Context, string) (service.ReferenceVideoMetadata, error) {
				return service.ReferenceVideoMetadata{Width: 640, Height: 640, DurationSeconds: 3, FrameRate: fps}, nil
			})
			if conversion && (fps < 24 || fps > 60) {
				require.ErrorContains(t, err, "帧率")
			} else {
				require.NoError(t, err)
			}
		}
	}
}

func TestSeedanceEditReferenceVideoDurationRange(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.5", "Seedance 2.5", "企业"
	spec.Resolutions = []string{"720p", "1080p"}
	spec.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: -1, Auto: true}
	spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	spec.Ratios = append(spec.Ratios, "adaptive")
	spec.Videos = ratio_setting.VideoReferenceLimits{Max: 10, MaxBytes: 200 << 20, MaxTotalSeconds: 30}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}}
	encoded, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(encoded)))

	check := func(body string, seconds float64) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			"https://example.com/clip.mp4": {Width: 1280, Height: 720, DurationSeconds: seconds, SizeBytes: 4000, FrameRate: 24},
		})
		info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.5", UsingGroup: "企业", ChannelMeta: &relaycommon.ChannelMeta{}}
		_, ok := relaycommon.RequestVideoModel(c, info)
		require.True(t, ok)
		return validateSeedanceReferenceVideos(c, info)
	}

	editBody := `{"model":"seedance-2.5","duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/clip.mp4"}}]}`
	inpaintBody := `{"model":"seedance-2.5","duration":-1,"metadata":{"operation":"inpaint"},"content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/clip.mp4"}}]}`
	refBody := `{"model":"seedance-2.5","duration":5,"ratio":"adaptive","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.com/clip.mp4"}}]}`

	require.ErrorContains(t, check(editBody, 2.5), "第 1 个参考视频时长为 2.500 秒，视频编辑需要 4–30 秒；请裁剪或更换素材后再提交")
	require.ErrorContains(t, check(inpaintBody, 2.5), "第 1 个参考视频时长为 2.500 秒，视频编辑需要 4–30 秒；请裁剪或更换素材后再提交")
	require.ErrorContains(t, check(editBody, 30.5), "视频编辑需要 4–30 秒")
	require.NoError(t, check(editBody, 4.0))
	require.NoError(t, check(inpaintBody, 5.0))
	require.NoError(t, check(refBody, 2.5))
}

func TestMeasureManagedReferenceVideosForReserve(t *testing.T) {
	t.Run("probes URLs once and caches successes across duplicate and retry calls", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		urls := []string{"https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig", "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"}

		calls := 0
		loader := func(_ context.Context, u string) (service.ReferenceVideoMetadata, error) {
			calls++
			require.Equal(t, urls[0], u)
			return service.ReferenceVideoMetadata{DurationSeconds: 8.2}, nil
		}
		measureManagedReferenceVideosWithLoader(c, urls, loader)
		measureManagedReferenceVideosWithLoader(c, urls, loader)
		require.Equal(t, 1, calls, "duplicate URLs and retry calls must reuse cached metadata")

		rawCache, ok := c.Get("measured_reference_video_metadata")
		require.True(t, ok)
		cache := rawCache.(map[string]service.ReferenceVideoMetadata)
		require.InDelta(t, 8.2, cache[urls[0]].DurationSeconds, 1e-9)
	})

	t.Run("failed probe is recorded and not retried, never blocks submission", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		urls := []string{"https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/fedcba9876543210fedcba9876543210?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"}

		calls := 0
		loader := func(context.Context, string) (service.ReferenceVideoMetadata, error) {
			calls++
			return service.ReferenceVideoMetadata{}, errors.New("validator unavailable")
		}
		measureManagedReferenceVideosWithLoader(c, urls, loader)
		measureManagedReferenceVideosWithLoader(c, urls, loader)
		require.Equal(t, 1, calls, "failed URL must not be re-probed on channel retry")
		rawCache, _ := c.Get("measured_reference_video_metadata")
		require.Empty(t, rawCache.(map[string]service.ReferenceVideoMetadata))
	})

	t.Run("external URLs are skipped by measureManagedReferenceVideosForReserve with zero probes", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		measureManagedReferenceVideosForReserve(c, []string{"https://attacker.example.com/clip.mp4"})
		_, exists := c.Get("measured_reference_video_metadata")
		require.False(t, exists)
	})
}
