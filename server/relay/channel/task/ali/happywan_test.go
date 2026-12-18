package ali

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHappyWanRequestNormalizationAndReserveBilling(t *testing.T) {
	t.Run("text to video omits undocumented prompt_extend and seed", func(t *testing.T) {
		raw, err := rc.NormalizeVideoRequest(map[string]any{
			"model": "happywan",
			"input": map[string]any{"prompt": "一只小猫在屋顶奔跑"},
			"parameters": map[string]any{
				"resolution":        "720P",
				"ratio":             "21:9",
				"duration":          5,
				"audio":             true,
				"return_last_frame": true,
				"output_format":     "mov",
			},
		})
		require.NoError(t, err)
		data, err := common.Marshal(raw)
		require.NoError(t, err)
		var req rc.TaskSubmitReq
		require.NoError(t, common.Unmarshal(data, &req))

		info := &rc.RelayInfo{OriginModelName: "happywan", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "happywan"}}
		body, err := (&TaskAdaptor{}).convertToAliRequest(info, req)
		require.NoError(t, err)
		require.Equal(t, "happywan", body.Model)
		require.Equal(t, "auto", body.Parameters.ReferenceTaskType)
		require.Equal(t, "720P", body.Parameters.Resolution)
		require.Equal(t, "21:9", body.Parameters.Ratio)
		require.Equal(t, 5, body.Parameters.Duration)
		require.Nil(t, body.Parameters.PromptExtend)
		require.Nil(t, body.Parameters.Seed)
		require.NotNil(t, body.Parameters.ReturnLastFrame)
		require.True(t, *body.Parameters.ReturnLastFrame)
		require.Equal(t, "mov", body.Parameters.OutputFormat)

		encoded, err := common.Marshal(body)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), "prompt_extend")
		require.NotContains(t, string(encoded), `"seed"`)

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Set("task_request", req)
		require.Equal(t, map[string]float64{"seconds": 5, "resolution-720P": 2}, (&TaskAdaptor{}).EstimateBilling(ctx, info))
	})

	t.Run("standalone last_frame is accepted on happywan", func(t *testing.T) {
		raw, err := rc.NormalizeVideoRequest(map[string]any{
			"model": "happywan-prime",
			"input": map[string]any{
				"prompt": "兔子从南瓜中出现",
				"media": []any{
					map[string]any{"type": "last_frame", "url": "https://example.com/end.webp"},
				},
			},
			"parameters": map[string]any{"resolution": "1080P", "duration": 45},
		})
		require.NoError(t, err)
		data, err := common.Marshal(raw)
		require.NoError(t, err)
		var req rc.TaskSubmitReq
		require.NoError(t, common.Unmarshal(data, &req))

		info := &rc.RelayInfo{OriginModelName: "happywan-prime", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "happywan-prime"}}
		body, err := (&TaskAdaptor{}).convertToAliRequest(info, req)
		require.NoError(t, err)
		require.Len(t, body.Input.Media, 1)
		require.Equal(t, "last_frame", body.Input.Media[0].Type)
		require.Equal(t, "auto", body.Parameters.ReferenceTaskType)
		require.Equal(t, 45, body.Parameters.Duration)
	})

	t.Run("managed image_to_video content with standalone last_frame preserves last_frame role", func(t *testing.T) {
		raw, err := rc.NormalizeVideoRequest(map[string]any{
			"model":        "happywan",
			"operation":    "image_to_video",
			"prompt":       "镜头拉远定格在终点画面",
			"resolution":   "480p",
			"aspect_ratio": "adaptive",
			"seconds":      5,
			"content": []any{
				map[string]any{
					"type":      "image_url",
					"role":      "last_frame",
					"image_url": map[string]any{"url": "https://example.com/end.png"},
				},
			},
		})
		require.NoError(t, err)
		data, err := common.Marshal(raw)
		require.NoError(t, err)
		var req rc.TaskSubmitReq
		require.NoError(t, common.Unmarshal(data, &req))

		info := &rc.RelayInfo{OriginModelName: "happywan", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "happywan"}}
		body, err := (&TaskAdaptor{}).convertToAliRequest(info, req)
		require.NoError(t, err)
		require.Len(t, body.Input.Media, 1)
		require.Equal(t, "last_frame", body.Input.Media[0].Type)
		require.Equal(t, "https://example.com/end.png", body.Input.Media[0].URL)
		require.Equal(t, "auto", body.Parameters.ReferenceTaskType)
		require.Equal(t, "adaptive", body.Parameters.Ratio)
		require.Equal(t, "480P", body.Parameters.Resolution)
		require.Equal(t, 5, body.Parameters.Duration)

		// Mixed explicit frame role + unassigned reference_image must be rejected, not silently rewritten.
		for _, mixed := range [][]any{
			{
				map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://example.com/a.png"}},
				map[string]any{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": "https://example.com/end.png"}},
			},
			{
				map[string]any{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": "https://example.com/end.png"}},
				map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://example.com/b.png"}},
			},
		} {
			mixedRaw, err := rc.NormalizeVideoRequest(map[string]any{
				"model":     "happywan",
				"operation": "image_to_video",
				"prompt":    "混入未分配参考图应报错",
				"content":   mixed,
			})
			require.NoError(t, err)
			mixedData, err := common.Marshal(mixedRaw)
			require.NoError(t, err)
			var mixedReq rc.TaskSubmitReq
			require.NoError(t, common.Unmarshal(mixedData, &mixedReq))
			_, err = (&TaskAdaptor{}).convertToAliRequest(info, mixedReq)
			require.Error(t, err)
			require.Contains(t, err.Error(), "cannot be mixed")
		}
	})

	t.Run("smart duration -1 and reference video reserve uses split ratio for prime", func(t *testing.T) {
		for _, tc := range []struct {
			model       string
			duration    int
			hasRefVideo bool
			wantSeconds float64
		}{
			{ratio_setting.HappyWanVideoModel, 5, false, 5},
			{ratio_setting.HappyWanVideoModel, -1, false, 45},
			{ratio_setting.HappyWanVideoModel, 5, true, 51},
			{ratio_setting.HappyWanVideoModel, -1, true, 91},
			{ratio_setting.HappyWanVideoPrimeModel, 5, false, 5},
			{ratio_setting.HappyWanVideoPrimeModel, -1, false, 45},
			{ratio_setting.HappyWanVideoPrimeModel, 5, true, 5 + 46*0.6},
			{ratio_setting.HappyWanVideoPrimeModel, -1, true, 45 + 46*0.6},
		} {
			media := []any{}
			if tc.hasRefVideo {
				media = append(media, map[string]any{"type": "reference_video", "url": "https://example.com/ref.mp4"})
			}
			raw, err := rc.NormalizeVideoRequest(map[string]any{
				"model": tc.model,
				"input": map[string]any{"prompt": "跟随@视频1运动", "media": media},
				"parameters": map[string]any{
					"resolution": "720P",
					"duration":   tc.duration,
				},
			})
			require.NoError(t, err)
			data, err := common.Marshal(raw)
			require.NoError(t, err)
			var req rc.TaskSubmitReq
			require.NoError(t, common.Unmarshal(data, &req))

			info := &rc.RelayInfo{OriginModelName: tc.model, ChannelMeta: &rc.ChannelMeta{UpstreamModelName: tc.model}}
			body, err := (&TaskAdaptor{}).convertToAliRequest(info, req)
			require.NoError(t, err)
			require.Equal(t, tc.duration, body.Parameters.Duration)
			if tc.hasRefVideo {
				require.Equal(t, "跟随视频1运动", body.Input.Prompt)
			}

			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Set("task_request", req)
			got := (&TaskAdaptor{}).EstimateBilling(ctx, info)
			require.InDelta(t, tc.wantSeconds, got["seconds"], 1e-9, "case=%+v", tc)
			require.Equal(t, 2.0, got["resolution-720P"])
		}
	})

	t.Run("edit and extend task constraints", func(t *testing.T) {
		info := &rc.RelayInfo{OriginModelName: "happywan-prime", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "happywan-prime"}}

		// Edit defaults duration to -1 and requires adaptive ratio + reference_video.
		editOp := "style_transfer"
		editContent, _ := common.Marshal([]map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": "https://example.com/src.mp4"}},
		})
		editBody, err := (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{
			Model:     "happywan-prime",
			Operation: &editOp,
			Prompt:    "转为黏土风格",
			Content:   editContent,
		})
		require.NoError(t, err)
		require.Equal(t, "edit", editBody.Parameters.ReferenceTaskType)
		require.Equal(t, "adaptive", editBody.Parameters.Ratio)
		require.Equal(t, -1, editBody.Parameters.Duration)

		// Edit rejects explicit positive duration.
		_, err = (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{
			Model:     "happywan-prime",
			Operation: &editOp,
			Prompt:    "转为黏土风格",
			Content:   editContent,
			Duration:  5,
		})
		require.Error(t, err)

		// Extend rejects non-adaptive ratio and non-video reference media.
		extendOp := "extend"
		ratio169 := "16:9"
		_, err = (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{
			Model:     "happywan-prime",
			Operation: &extendOp,
			Prompt:    "向后延长",
			Content:   editContent,
			Ratio:     &ratio169,
		})
		require.Error(t, err)

		extendWithImage, _ := common.Marshal([]map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": "https://example.com/src.mp4"}},
			{"type": "image_url", "role": "reference_image", "image_url": map[string]string{"url": "https://example.com/img.png"}},
		})
		_, err = (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{
			Model:     "happywan-prime",
			Operation: &extendOp,
			Prompt:    "向后延长",
			Content:   extendWithImage,
		})
		require.Error(t, err)

		// Rejects >45s duration and unsupported output_format and wrong upstream mapping.
		_, err = (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", Duration: 46})
		require.Error(t, err)

		badFmt := "avi"
		_, err = (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", OutputFormat: &badFmt})
		require.Error(t, err)

		blankFmt := "   "
		_, err = (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", OutputFormat: &blankFmt})
		require.Error(t, err)

		mappedInfo := &rc.RelayInfo{OriginModelName: "happywan-prime", ChannelMeta: &rc.ChannelMeta{IsModelMapped: true, UpstreamModelName: "happywan"}}
		_, err = (&TaskAdaptor{}).convertToAliRequest(mappedInfo, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok"})
		require.Error(t, err)

		crossFamilyMapped := &rc.RelayInfo{OriginModelName: "wan3.0-video-prime", ChannelMeta: &rc.ChannelMeta{IsModelMapped: true, UpstreamModelName: "happywan"}}
		_, err = (&TaskAdaptor{}).convertToAliRequest(crossFamilyMapped, rc.TaskSubmitReq{Model: "wan3.0-video-prime", Prompt: "ok"})
		require.Error(t, err)
	})

	t.Run("ValidateRequestAndSetAction allows duration -1 and media-only prompt for HappyWan", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		validate := func(modelName string, payload string) *rc.RelayInfo {
			t.Helper()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &rc.RelayInfo{
				OriginModelName: modelName,
				TaskRelayInfo:   &rc.TaskRelayInfo{},
				ChannelMeta: &rc.ChannelMeta{
					ChannelType:       constant.ChannelTypeAli,
					UpstreamModelName: modelName,
				},
			}
			taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info)
			require.Nil(t, taskErr)
			return info
		}

		// Smart duration -1 passes full validation on happywan-prime.
		validate("happywan-prime", `{"model":"happywan-prime","prompt":"雪原列车","duration":-1,"resolution":"720p"}`)

		// Media-only (omitted prompt) passes full validation on happywan.
		validate("happywan", `{"model":"happywan","media":[{"type":"first_frame","url":"https://example.com/start.png"}],"resolution":"720p"}`)

		// Both prompt and media empty still fails with 400.
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"happywan","resolution":"720p"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		emptyErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, &rc.RelayInfo{
			OriginModelName: "happywan",
			TaskRelayInfo:   &rc.TaskRelayInfo{},
			ChannelMeta:     &rc.ChannelMeta{ChannelType: constant.ChannelTypeAli, UpstreamModelName: "happywan"},
		})
		require.NotNil(t, emptyErr)

		// Wan 3.0 still rejects duration -1.
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"wan3.0-video","prompt":"test","duration":-1}`))
		c2.Request.Header.Set("Content-Type", "application/json")
		wanErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c2, &rc.RelayInfo{
			OriginModelName: "wan3.0-video",
			TaskRelayInfo:   &rc.TaskRelayInfo{},
			ChannelMeta:     &rc.ChannelMeta{ChannelType: constant.ChannelTypeAli, UpstreamModelName: "wan3.0-video"},
		})
		require.NotNil(t, wanErr)
	})

	t.Run("ConvertToOpenAIVideo exposes last_frame_url when returned", func(t *testing.T) {
		task := &model.Task{
			TaskID: "task_hw_1",
			Status: model.TaskStatusSuccess,
			Properties: model.Properties{
				OriginModelName: "happywan-prime",
			},
			Data: []byte(`{"output":{"task_id":"up_1","task_status":"SUCCEEDED","video_url":"https://oss.example.com/v.mp4","last_frame_url":"https://oss.example.com/last.jpg"}}`),
		}
		outBytes, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(outBytes, &out))
		meta, ok := out["metadata"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "https://oss.example.com/v.mp4", meta["url"])
		require.Equal(t, "https://oss.example.com/last.jpg", meta["last_frame_url"])
	})

	t.Run("measured reference video tightens edit and reference reserve for managed COS only", func(t *testing.T) {
		t.Setenv("COS_OBJECT_BUCKET", "owned-1234567890")
		t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
		t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "")
		managedEditURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"
		managedURLB := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/fedcba9876543210fedcba9876543210?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"
		externalURL := "https://attacker.example.com/edit8s.mp4"

		editOp := "style_transfer"
		editContent, _ := common.Marshal([]map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": managedEditURL}},
		})
		for _, tc := range []struct {
			name        string
			model       string
			measured    map[string]service.ReferenceVideoMetadata
			wantSeconds float64
		}{
			{
				name:  "happywan edit 8s managed ref reserves 18s (not 91s)",
				model: ratio_setting.HappyWanVideoModel,
				measured: map[string]service.ReferenceVideoMetadata{
					managedEditURL: {DurationSeconds: 8.0},
				},
				wantSeconds: 18.0,
			},
			{
				name:  "happywan-prime edit 8s managed ref reserves 9 + 9*0.6 = 14.4s",
				model: ratio_setting.HappyWanVideoPrimeModel,
				measured: map[string]service.ReferenceVideoMetadata{
					managedEditURL: {DurationSeconds: 8.0},
				},
				wantSeconds: 9.0 + 9.0*0.6,
			},
			{
				name:        "happywan edit unmeasured falls back to 91s",
				model:       ratio_setting.HappyWanVideoModel,
				measured:    nil,
				wantSeconds: 91.0,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := rc.TaskSubmitReq{
					Model:     tc.model,
					Operation: &editOp,
					Prompt:    "转为黏土风格",
					Content:   editContent,
				}
				info := &rc.RelayInfo{OriginModelName: tc.model, ChannelMeta: &rc.ChannelMeta{UpstreamModelName: tc.model}}
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Set("task_request", req)
				if tc.measured != nil {
					ctx.Set("measured_reference_video_metadata", tc.measured)
				}
				got := (&TaskAdaptor{}).EstimateBilling(ctx, info)
				require.InDelta(t, tc.wantSeconds, got["seconds"], 1e-9)
				require.Equal(t, []string{managedEditURL}, (&TaskAdaptor{}).ReferenceVideoURLsForReserve(ctx, info))
			})
		}

		// External client-controlled URL must NOT tighten reservations even if present in cache (TOCTOU guard).
		extContent, _ := common.Marshal([]map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": externalURL}},
		})
		extReq := rc.TaskSubmitReq{
			Model:     ratio_setting.HappyWanVideoModel,
			Operation: &editOp,
			Prompt:    "转为黏土风格",
			Content:   extContent,
		}
		extInfo := &rc.RelayInfo{OriginModelName: ratio_setting.HappyWanVideoModel, ChannelMeta: &rc.ChannelMeta{UpstreamModelName: ratio_setting.HappyWanVideoModel}}
		extCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		extCtx.Set("task_request", extReq)
		extCtx.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			externalURL: {DurationSeconds: 4.0},
		})
		require.InDelta(t, 91.0, (&TaskAdaptor{}).EstimateBilling(extCtx, extInfo)["seconds"], 1e-9)

		// Two managed reference videos: if only one is measured, must fall back to full 91s ceiling.
		twoContent, _ := common.Marshal([]map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": managedEditURL}},
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": managedURLB}},
		})
		twoReq := rc.TaskSubmitReq{
			Model:     ratio_setting.HappyWanVideoModel,
			Operation: &editOp,
			Prompt:    "融合编辑",
			Content:   twoContent,
		}
		info := &rc.RelayInfo{OriginModelName: ratio_setting.HappyWanVideoModel, ChannelMeta: &rc.ChannelMeta{UpstreamModelName: ratio_setting.HappyWanVideoModel}}
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Set("task_request", twoReq)
		ctx.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			managedEditURL: {DurationSeconds: 8.0},
		})
		require.InDelta(t, 91.0, (&TaskAdaptor{}).EstimateBilling(ctx, info)["seconds"], 1e-9)
		ctx.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			managedEditURL: {DurationSeconds: 8.0},
			managedURLB:    {DurationSeconds: 6.0},
		})
		require.InDelta(t, 30.0, (&TaskAdaptor{}).EstimateBilling(ctx, info)["seconds"], 1e-9)
	})

	t.Run("happywan-prime 4K SDR/HDR validation, UHD/DCI ratios, mp4 constraint, reserve and SR=2160 polling", func(t *testing.T) {
		primeInfo := &rc.RelayInfo{OriginModelName: "happywan-prime", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "happywan-prime"}}
		stdInfo := &rc.RelayInfo{OriginModelName: "happywan", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "happywan"}}

		// 1. 4K HDR + UHD + mp4 passes on happywan-prime and preserves exact "4K" (never "4KP").
		res4k := "4k"
		drHDR := "HDR"
		ratioUHD := "uhd"
		fmtMP4 := "mp4"
		req4kHDR := rc.TaskSubmitReq{
			Model:        "happywan-prime",
			Prompt:       "雪山日落 4K HDR 航拍",
			Resolution:   &res4k,
			DynamicRange: &drHDR,
			Ratio:        &ratioUHD,
			OutputFormat: &fmtMP4,
			Duration:     5,
		}
		body, err := (&TaskAdaptor{}).convertToAliRequest(primeInfo, req4kHDR)
		require.NoError(t, err)
		require.Equal(t, "4K", body.Parameters.Resolution)
		require.Equal(t, "hdr", body.Parameters.DynamicRange)
		require.Equal(t, "UHD", body.Parameters.Ratio)
		require.Equal(t, "mp4", body.Parameters.OutputFormat)

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Set("task_request", req4kHDR)
		ratios := (&TaskAdaptor{}).EstimateBilling(ctx, primeInfo)
		require.InDelta(t, 8.5, ratios["resolution-4K-HDR"], 1e-9)
		require.InDelta(t, 5.0, ratios["seconds"], 1e-9)

		// 2. 4K HDR with reference video reserves output at 3.40/s and reference input at 1.77/s.
		t.Setenv("COS_OBJECT_BUCKET", "owned-1234567890")
		t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
		t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "")
		refURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"
		refOp := "reference_to_video"
		refContent, _ := common.Marshal([]map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]string{"url": refURL}},
		})
		ratioDCI := "dci"
		req4kRef := rc.TaskSubmitReq{
			Model:        "happywan-prime",
			Operation:    &refOp,
			Prompt:       "参考视频1的运镜生成 4K HDR",
			Content:      refContent,
			Resolution:   &res4k,
			DynamicRange: &drHDR,
			Ratio:        &ratioDCI,
			Duration:     5,
		}
		refBody, err := (&TaskAdaptor{}).convertToAliRequest(primeInfo, req4kRef)
		require.NoError(t, err)
		require.Equal(t, "DCI", refBody.Parameters.Ratio)
		ctxRef, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctxRef.Set("task_request", req4kRef)
		ctxRef.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
			refURL: {DurationSeconds: 8.0},
		})
		refRatios := (&TaskAdaptor{}).EstimateBilling(ctxRef, primeInfo)
		require.InDelta(t, 8.5, refRatios["resolution-4K-HDR"], 1e-9)
		// 0.40 * 8.5 * seconds == 5*3.40 + 9*1.77 = 32.93
		require.InDelta(t, 5*3.40+9*1.77, 0.40*refRatios["resolution-4K-HDR"]*refRatios["seconds"], 1e-9)

		// 3. Size "3840x2160" maps to 4K + 16:9 so image_to_video still succeeds.
		i2vOp := "image_to_video"
		i2vContent, _ := common.Marshal([]map[string]any{
			{"type": "image_url", "role": "first_frame", "image_url": map[string]string{"url": "https://example.com/start.png"}},
		})
		i2vBody, err := (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{
			Model:     "happywan-prime",
			Operation: &i2vOp,
			Prompt:    "推镜头",
			Content:   i2vContent,
			Size:      "3840x2160",
			Duration:  5,
		})
		require.NoError(t, err)
		require.Equal(t, "4K", i2vBody.Parameters.Resolution)
		require.Equal(t, "16:9", i2vBody.Parameters.Ratio)

		// 4. Negative constraints from first-hand Aliyun docs.
		// Standard happywan rejects 4K and HDR.
		_, err = (&TaskAdaptor{}).convertToAliRequest(stdInfo, rc.TaskSubmitReq{Model: "happywan", Prompt: "ok", Resolution: &res4k, Duration: 5})
		require.Error(t, err)
		// 1080p rejects HDR even on happywan-prime.
		res1080 := "1080p"
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", Resolution: &res1080, DynamicRange: &drHDR, Duration: 5})
		require.Error(t, err)
		// Invalid dynamic_range rejected.
		badDR := "dolby"
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", Resolution: &res4k, DynamicRange: &badDR, Duration: 5})
		require.Error(t, err)
		// Non-string metadata dynamic_range rejected.
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", Resolution: &res4k, Metadata: map[string]any{"dynamic_range": 123}, Duration: 5})
		require.Error(t, err)
		// 4K rejects output_format mov.
		fmtMOV := "mov"
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", Resolution: &res4k, OutputFormat: &fmtMOV, Duration: 5})
		require.Error(t, err)
		// UHD / DCI rejected on non-4K.
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Prompt: "ok", Resolution: &res1080, Ratio: &ratioUHD, Duration: 5})
		require.Error(t, err)
		// UHD / DCI rejected on image_to_video even at 4K.
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Operation: &i2vOp, Prompt: "ok", Content: i2vContent, Resolution: &res4k, Ratio: &ratioUHD, Duration: 5})
		require.Error(t, err)
		_, err = (&TaskAdaptor{}).convertToAliRequest(primeInfo, rc.TaskSubmitReq{Model: "happywan-prime", Operation: &i2vOp, Prompt: "ok", Content: i2vContent, Resolution: &res4k, Ratio: &ratioDCI, Duration: 5})
		require.Error(t, err)
		// Wan 3.0 rejects dynamic_range.
		wanInfo := &rc.RelayInfo{OriginModelName: "wan3.0-video", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "wan3.0-video"}}
		_, err = (&TaskAdaptor{}).convertToAliRequest(wanInfo, rc.TaskSubmitReq{Model: "wan3.0-video", Prompt: "ok", DynamicRange: &drHDR, Duration: 5})
		require.Error(t, err)

		// 5. ParseTaskResult maps usage.SR=2160 -> "4K" and preserves usage.dynamic_range="hdr".
		parsed, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
			"request_id": "req-4k-1",
			"output": {"task_id": "up-4k-1", "task_status": "SUCCEEDED", "video_url": "https://oss.example.com/4k.mp4"},
			"usage": {"video_count": 1, "duration": 2.0, "output_video_duration": 2.0, "input_video_duration": 0.0, "SR": 2160, "dynamic_range": "HDR", "ratio": "UHD"}
		}`))
		require.NoError(t, err)
		require.Equal(t, "4K", parsed.BillingResolution)
		require.Equal(t, "hdr", parsed.BillingDynamicRange)
		require.Equal(t, 2.0, parsed.BillableSeconds)
	})
}
