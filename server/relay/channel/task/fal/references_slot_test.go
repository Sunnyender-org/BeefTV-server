package fal

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildH3ReferencesSlotNumberingMatchesAllImagesOrder(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID = ratio_setting.FalH3MaxModel
	spec.Images.MaxBytes = 32 // tiny limit so oversized reference data URL triggers validateImage

	okFrame := "data:image/png;base64,iVBORw0KGgo="
	okLast := "data:image/png;base64,iVBORw0KGg=="
	oversizedRef := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 64)))

	cases := []struct {
		name        string
		raw         map[string]any
		wantOrdinal int
	}{
		{
			name: "legacy first_frame + reference_image_urls",
			raw: map[string]any{
				"first_frame":          okFrame,
				"reference_image_urls": []any{oversizedRef},
			},
			wantOrdinal: 2,
		},
		{
			name: "canonical interleaved [first_frame, reference_image, last_frame]",
			raw: map[string]any{
				"content": []any{
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": okFrame}},
					map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": oversizedRef}},
					map[string]any{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": okLast}},
				},
			},
			wantOrdinal: 2,
		},
		{
			name: "canonical [reference_image, first_frame]",
			raw: map[string]any{
				"content": []any{
					map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": oversizedRef}},
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": okFrame}},
				},
			},
			wantOrdinal: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)

			orderedImages := relaycommon.OrderedVideoReferenceImages(tc.raw)
			require.NoError(t, normalizeH3Content(tc.raw, spec))

			plan := &submitPlan{Duration: 5, Resolution: "768p"}
			err := buildH3References(c, tc.raw, map[string]any{}, plan, spec, orderedImages)
			require.Error(t, err)

			var prepErr *relaycommon.ReferenceAssetPrepError
			require.ErrorAs(t, err, &prepErr)
			require.Equal(t, "image", prepErr.Kind)
			require.Equal(t, tc.wantOrdinal, prepErr.Ordinal)
			require.Equal(t, "reference_image", prepErr.Role)
		})
	}
}

func TestBuildH3ReferencesSupportsFragmentedMP4AndFormatsDurationAndSizeErrorsCleanly(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID = ratio_setting.FalH3BeefTVModel
	spec.Images.Max = 9
	spec.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 << 20, MaxTotalSeconds: 15}
	spec.Ratios = append(spec.Ratios, "adaptive")

	// 1. Fragmented MP4 (WeChat / phone export) must succeed via unified MP4 probe.
	fragBytes, err := os.ReadFile("../../../../service/testdata/reference-fragmented-6-seconds.mp4")
	require.NoError(t, err)
	fragURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(fragBytes)
	cFrag, _ := gin.CreateTestContext(httptest.NewRecorder())
	cFrag.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	rawFrag := map[string]any{
		"model": ratio_setting.FalH3BeefTVModel,
		"content": []any{
			map[string]any{"type": "video_url", "video_url": map[string]any{"url": fragURI}},
		},
	}
	require.NoError(t, normalizeH3Content(rawFrag, spec))
	planFrag := &submitPlan{Duration: 5, Resolution: "768p"}
	require.NoError(t, buildH3References(cFrag, rawFrag, map[string]any{}, planFrag, spec, nil))
	require.Len(t, planFrag.Request.ReferenceVideoURLs, 1)

	// 2. Duration > 15s must return duration error (and Chinese message must report duration, not unreadable).
	cDur, _ := gin.CreateTestContext(httptest.NewRecorder())
	cDur.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	cDur.Set("fal_h3_videos", map[string]service.ReferenceVideo{
		"https://8.8.8.8/long.mp4": {SourceURL: "https://8.8.8.8/long.mp4", DurationSeconds: 16.5, SizeBytes: 1024, Seconds: 17},
	})
	rawDur := map[string]any{
		"model":                ratio_setting.FalH3BeefTVModel,
		"reference_video_urls": []any{"https://8.8.8.8/long.mp4"},
	}
	durErr := buildH3References(cDur, rawDur, map[string]any{}, &submitPlan{Duration: 5, Resolution: "768p"}, spec, nil)
	require.Error(t, durErr)
	zhDur, matched := relaycommon.LocalizeMediaValidationError("invalid_video_parameters", durErr.Error(), true)
	require.True(t, matched)
	require.Contains(t, zhDur, "时长不符合要求")
	require.NotContains(t, zhDur, "无法读取")

	// 3. Size > MaxBytes must return size-limit error (and Chinese message must report size, not unreadable).
	cSize, _ := gin.CreateTestContext(httptest.NewRecorder())
	cSize.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	cSize.Set("fal_h3_videos", map[string]service.ReferenceVideo{
		"https://8.8.8.8/big.mp4": {SourceURL: "https://8.8.8.8/big.mp4", DurationSeconds: 5.0, SizeBytes: 60 << 20, Seconds: 5},
	})
	rawSize := map[string]any{
		"model":                ratio_setting.FalH3BeefTVModel,
		"reference_video_urls": []any{"https://8.8.8.8/big.mp4"},
	}
	sizeErr := buildH3References(cSize, rawSize, map[string]any{}, &submitPlan{Duration: 5, Resolution: "768p"}, spec, nil)
	require.Error(t, sizeErr)
	zhSize, matched := relaycommon.LocalizeMediaValidationError("invalid_video_parameters", sizeErr.Error(), true)
	require.True(t, matched)
	require.Contains(t, zhSize, "文件体积超出上限")
	require.NotContains(t, zhSize, "无法读取")
}
