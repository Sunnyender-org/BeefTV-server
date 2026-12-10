package ali

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestWhatsTokenWan3ResolutionBilling(t *testing.T) {
	for _, tc := range []struct {
		size, resolution string
		multiplier       float64
	}{
		{"480p", "480P", 1}, {"720p", "720P", 2}, {"1080p", "1080P", 4},
		{"1920x1080", "1080P", 4}, {"720x1280", "720P", 2}, {"854x480", "480P", 1}, {"", "720P", 2},
	} {
		t.Run(tc.size, func(t *testing.T) {
			input := rc.TaskSubmitReq{Model: "wan3.0-video", Prompt: "cat", Size: tc.size, Seconds: "5"}
			info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}}
			req, err := (&TaskAdaptor{}).convertToAliRequest(info, input)
			require.NoError(t, err)
			require.Empty(t, req.Parameters.Size)
			require.Equal(t, tc.resolution, req.Parameters.Resolution)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Set("task_request", input)
			require.Equal(t, map[string]float64{"seconds": 5, "resolution-" + tc.resolution: tc.multiplier}, (&TaskAdaptor{}).EstimateBilling(ctx, info))
		})
	}
}

func TestWhatsTokenWan3RejectsUnpricedResolution(t *testing.T) {
	for _, size := range []string{"2k", "4k", "720x720"} {
		_, err := (&TaskAdaptor{}).convertToAliRequest(&rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}}, rc.TaskSubmitReq{Model: "wan3.0-video", Size: size, Seconds: "5"})
		require.Error(t, err)
	}
}

func TestWhatsTokenWan3CompletedResponseDecimalDuration(t *testing.T) {
	for _, duration := range []string{"5.0", "5", `"5"`} {
		result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"output":{"task_id":"fixture","task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},"usage":{"video_count":1,"duration":` + duration + `,"SR":480}}`))
		require.NoError(t, err)
		require.EqualValues(t, "SUCCESS", result.Status)
		require.Equal(t, "https://example.com/video.mp4", result.Url)
	}
}

func TestWhatsTokenWan3MappingAndMetadata(t *testing.T) {
	info := &rc.RelayInfo{OriginModelName: "wan3.0-video", ChannelMeta: &rc.ChannelMeta{IsModelMapped: true, UpstreamModelName: "unpriced-alias"}}
	_, err := (&TaskAdaptor{}).convertToAliRequest(info, rc.TaskSubmitReq{Model: "wan3.0-video", Seconds: "5"})
	require.Error(t, err)
	info.ChannelMeta.UpstreamModelName = "wan3.0-video"
	input := rc.TaskSubmitReq{Model: "public-alias", Seconds: "5", Metadata: map[string]any{"parameters": map[string]any{"resolution": "1080P", "ratio": "9:16"}}}
	req, err := (&TaskAdaptor{}).convertToAliRequest(info, input)
	require.NoError(t, err)
	require.Equal(t, "9:16", req.Parameters.Ratio)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("task_request", input)
	require.Equal(t, map[string]float64{"seconds": 5, "resolution-1080P": 4}, (&TaskAdaptor{}).EstimateBilling(ctx, info))
	for _, duration := range []int{-1, 0, 1, 31, 4000} {
		input.Metadata = map[string]any{"parameters": map[string]any{"duration": duration}}
		_, err := (&TaskAdaptor{}).convertToAliRequest(info, input)
		require.Error(t, err)
	}
}

func TestWhatsTokenWan3UsageDecode(t *testing.T) {
	var response AliVideoResponse
	require.NoError(t, common.Unmarshal([]byte(`{"usage":{"duration":5.0,"SR":480,"video_count":1}}`), &response))
	duration, err := response.Usage.Duration.Float64()
	require.NoError(t, err)
	require.Equal(t, 5.0, duration)
	require.EqualValues(t, 480, response.Usage.SR)
}

func TestWan3NativeMediaAndZeroFlags(t *testing.T) {
	t.Setenv("COS_OBJECT_BUCKET", "owned-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "")
	managedRefURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"
	raw, err := rc.NormalizeVideoRequest(map[string]any{"model": "wan3.0-video", "input": map[string]any{"prompt": "animate", "media": []any{map[string]any{"type": "reference_video", "url": managedRefURL}}}, "parameters": map[string]any{"duration": 5, "resolution": "480P", "ratio": "9:16", "seed": 0, "audio": false, "watermark": false, "prompt_extend": false}})
	require.NoError(t, err)
	data, err := common.Marshal(raw)
	require.NoError(t, err)
	var req rc.TaskSubmitReq
	require.NoError(t, common.Unmarshal(data, &req))
	info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}}
	body, err := (&TaskAdaptor{}).convertToAliRequest(info, req)
	require.NoError(t, err)
	require.Len(t, body.Input.Media, 1)
	require.Equal(t, "reference_video", body.Input.Media[0].Type)
	require.Equal(t, "9:16", body.Parameters.Ratio)
	require.Equal(t, 0, *body.Parameters.Seed)
	require.False(t, *body.Parameters.Audio)
	require.False(t, *body.Parameters.PromptExtend)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("task_request", req)
	require.Equal(t, 21.0, (&TaskAdaptor{}).EstimateBilling(ctx, info)["seconds"])
	// Server-measured managed COS reference video duration tightens reserve cleanly.
	ctx.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		managedRefURL: {DurationSeconds: 8.0},
	})
	require.Equal(t, 14.0, (&TaskAdaptor{}).EstimateBilling(ctx, info)["seconds"])
	for _, tc := range []struct {
		duration int
		want     float64
	}{
		{duration: 5, want: 21},
		{duration: 15, want: 31},
		{duration: 30, want: 46},
	} {
		refRaw, err := rc.NormalizeVideoRequest(map[string]any{
			"model": "wan3.0-video",
			"input": map[string]any{
				"prompt": "animate",
				"media":  []any{map[string]any{"type": "reference_video", "url": "https://example.com/ref.mp4"}},
			},
			"parameters": map[string]any{"duration": tc.duration, "resolution": "720P"},
		})
		require.NoError(t, err)
		refBytes, err := common.Marshal(refRaw)
		require.NoError(t, err)
		var refReq rc.TaskSubmitReq
		require.NoError(t, common.Unmarshal(refBytes, &refReq))
		refCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		refCtx.Set("task_request", refReq)
		require.Equal(t, tc.want, (&TaskAdaptor{}).EstimateBilling(refCtx, info)["seconds"], "duration=%d", tc.duration)
	}
	req.Media = []byte(`[{"type":"first_frame","url":"https://example.com/a.png"},{"type":"reference_video","url":"https://example.com/b.mp4"}]`)
	_, err = (&TaskAdaptor{}).convertToAliRequest(info, req)
	require.Error(t, err)
}

func TestWan3RejectsNegativeTopLevelDuration(t *testing.T) {
	_, err := (&TaskAdaptor{}).convertToAliRequest(&rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}}, rc.TaskSubmitReq{Model: "wan3.0-video", Duration: -1})
	require.Error(t, err)
}

func TestWan3PollRejectionsAndOpenAIVideoProjection(t *testing.T) {
	a := &TaskAdaptor{baseURL: "https://www.whatstoken.ai"}

	result, err := a.ParseTaskResult([]byte(`素材处理超时(180s): https://images.beefapi.com/o/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA/video.mp4`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "100%", result.Progress)
	require.Equal(t, "media_process_timeout", result.ErrorCode)
	require.Equal(t, "素材处理超时(180s)", result.Reason)

	result, err = a.ParseTaskResult([]byte(`{"error":{"code":"InputImageSensitiveContentDetected.PolicyViolation","message":"The request failed because the input image may contain sensitive information."}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, result.Status)
	require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", result.ErrorCode)

	_, err = a.ParseTaskResult([]byte(`{"error":{"code":"InsufficientBalance","message":"余额不足"}}`))
	require.Error(t, err)

	_, err = a.ParseTaskResult([]byte(`{"output":{"task_status":"SUCCEEDED"}}`))
	require.ErrorContains(t, err, "missing video_url")

	reconcileFailed := &model.Task{
		TaskID:     "task_wan3_reconcile",
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: "upstream video submission reconciliation timed out",
		Properties: model.Properties{OriginModelName: "wan3.0-video"},
	}
	payload, err := a.ConvertToOpenAIVideo(reconcileFailed)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(payload, &out))
	require.Equal(t, "failed", out["status"])
	errObj, _ := out["error"].(map[string]any)
	require.Equal(t, "upstream video submission reconciliation timed out", errObj["message"])
	require.Equal(t, "failed", errObj["code"])

	syntheticFailed := &model.Task{
		TaskID:     "task_wan3_poll_fail",
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: "素材处理超时(180s)",
		Data:       []byte(`{"status":"failed","error":{"code":"media_process_timeout","message":"素材处理超时(180s)"}}`),
	}
	payload, err = a.ConvertToOpenAIVideo(syntheticFailed)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(payload, &out))
	require.Equal(t, "failed", out["status"])
	errObj, _ = out["error"].(map[string]any)
	require.Equal(t, "素材处理超时(180s)", errObj["message"])
	require.Equal(t, "media_process_timeout", errObj["code"])
}

func TestWan3ReferenceMentionRewrite(t *testing.T) {
	operation := "reference_to_video"
	tenImages := make([]map[string]any, 10)
	for i := range tenImages {
		tenImages[i] = map[string]any{"type": "image_url", "role": "reference_image", "url": "https://example.com/ref.png"}
	}
	tenContent, err := common.Marshal(append(tenImages,
		map[string]any{"type": "video_url", "role": "reference_video", "url": "https://example.com/ref.mp4"},
		map[string]any{"type": "audio_url", "role": "reference_audio", "url": "https://example.com/ref.mp3"},
	))
	require.NoError(t, err)

	req, err := BuildWan3Request(rc.TaskSubmitReq{
		Prompt:    "@图片1 作为首帧，人物参照图@图片2 、参考图@图片10 ，构图@图片3 ，运镜跟@视频1 ，旁白用@音频1 ，保留@图4 与越界@图片11 、@图片01 、@视频2",
		Operation: &operation,
		Content:   tenContent,
	})
	require.NoError(t, err)
	require.Equal(t,
		"图1 作为首帧，人物参照图2 、参考图10 ，构图图3 ，运镜跟视频1 ，旁白用音频1 ，保留图4 与越界@图片11 、@图片01 、@视频2",
		req.Input.Prompt,
	)

	// With only 2 reference images, @图片10 must stay untouched rather than corrupting into 图1 + 0.
	twoContent, err := common.Marshal(tenImages[:2])
	require.NoError(t, err)
	req, err = BuildWan3Request(rc.TaskSubmitReq{
		Prompt:    "@图片1 与 @图片10 对话",
		Operation: &operation,
		Content:   twoContent,
	})
	require.NoError(t, err)
	require.Equal(t, "图1 与 @图片10 对话", req.Input.Prompt)

	// Frame mode (first_frame / last_frame) has no reference_* items, so prompt stays unchanged.
	frameOp := "image_to_video"
	frameContent, err := common.Marshal([]map[string]any{
		{"type": "image_url", "role": "first_frame", "url": "https://example.com/first.png"},
	})
	require.NoError(t, err)
	req, err = BuildWan3Request(rc.TaskSubmitReq{
		Prompt:    "@图片1 缓慢推进镜头",
		Operation: &frameOp,
		Content:   frameContent,
	})
	require.NoError(t, err)
	require.Equal(t, "@图片1 缓慢推进镜头", req.Input.Prompt)
}

func TestWan3PrimeRequestCanonicalMappingAndUsageParse(t *testing.T) {
	info := &rc.RelayInfo{OriginModelName: "wan3.0-video-prime", ChannelMeta: &rc.ChannelMeta{}}
	ratio := "21:9"
	input := rc.TaskSubmitReq{
		Model:   "wan3.0-video-prime",
		Prompt:  "a cat walking on grass",
		Size:    "1080p",
		Ratio:   &ratio,
		Seconds: "5",
	}
	req, err := (&TaskAdaptor{}).convertToAliRequest(info, input)
	require.NoError(t, err)
	require.Equal(t, "wan3.0-video-prime", req.Model)
	require.Equal(t, "1080P", req.Parameters.Resolution)
	require.Equal(t, "21:9", req.Parameters.Ratio)
	require.Equal(t, 5, req.Parameters.Duration)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("task_request", input)
	require.Equal(t, map[string]float64{"seconds": 5, "resolution-1080P": 4}, (&TaskAdaptor{}).EstimateBilling(ctx, info))

	// Cross-model mapping between standard and prime must be rejected.
	crossPrimeToStd := &rc.RelayInfo{
		OriginModelName: "wan3.0-video-prime",
		ChannelMeta:     &rc.ChannelMeta{IsModelMapped: true, UpstreamModelName: "wan3.0-video"},
	}
	_, err = (&TaskAdaptor{}).convertToAliRequest(crossPrimeToStd, input)
	require.ErrorContains(t, err, "wan3.0-video-prime must use its canonical upstream model")

	crossStdToPrime := &rc.RelayInfo{
		OriginModelName: "wan3.0-video",
		ChannelMeta:     &rc.ChannelMeta{IsModelMapped: true, UpstreamModelName: "wan3.0-video-prime"},
	}
	_, err = (&TaskAdaptor{}).convertToAliRequest(crossStdToPrime, rc.TaskSubmitReq{Model: "wan3.0-video", Prompt: "cat", Seconds: "5"})
	require.ErrorContains(t, err, "wan3.0-video must use its canonical upstream model")

	// ParseTaskResult captures output_video_duration, input_video_duration, and served_model.
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"request_id": "req-prime-1",
		"model": "wan3.0-video-prime",
		"output": {
			"task_id": "task-prime-1",
			"task_status": "SUCCEEDED",
			"video_url": "https://dashscope-a717.oss-accelerate.aliyuncs.com/result/video.mp4"
		},
		"usage": {
			"duration": 9.0,
			"output_video_duration": 5.0,
			"input_video_duration": 4.0,
			"SR": 1080,
			"fps": 30,
			"ratio": "21:9",
			"video_count": 1,
			"served_model": "wan3.0-video"
		}
	}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusSuccess, result.Status)
	require.Equal(t, 9.0, result.BillableSeconds)
	require.NotNil(t, result.BillableOutputSeconds)
	require.Equal(t, 5.0, *result.BillableOutputSeconds)
	require.NotNil(t, result.BillableInputSeconds)
	require.Equal(t, 4.0, *result.BillableInputSeconds)
	require.Equal(t, "1080P", result.BillingResolution)
	require.Equal(t, "wan3.0-video", result.ServedModel)

	// Missing SR must leave BillingResolution empty instead of "0P".
	noSR, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"output": {"task_id": "t2", "task_status": "SUCCEEDED", "video_url": "https://example.com/v.mp4"},
		"usage": {"duration": 5.0}
	}`))
	require.NoError(t, err)
	require.Empty(t, noSR.BillingResolution)
}

func TestWan3MediaKindsAndPollErrorSlotAttribution(t *testing.T) {
	operation := "reference_to_video"
	content, err := common.Marshal([]map[string]any{
		{"type": "image_url", "role": "reference_image", "url": "https://example.com/portrait.png"},
		{"type": "audio_url", "role": "reference_audio", "url": "https://example.com/voice.mp3"},
	})
	require.NoError(t, err)

	req, err := BuildWan3Request(rc.TaskSubmitReq{
		Prompt:    "@图片1 配合 @音频1 说话",
		Operation: &operation,
		Content:   content,
	})
	require.NoError(t, err)
	kinds := Wan3MediaKinds(req)
	require.Equal(t, []string{"image", "audio"}, kinds)

	// OpenAI /v1/videos/{id} projection resolves media[2] -> @音频1 using saved ReferenceMediaKinds.
	failedTask := &model.Task{
		TaskID:     "task_wan3_audio_too_long",
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: "task failed, code: InvalidParameter , message: Duration should be at most 15s, got 16.747s (media[2], url: )",
		Properties: model.Properties{OriginModelName: "wan3.0-video-prime"},
		PrivateData: model.TaskPrivateData{
			FailureErrorCode:    "InvalidParameter",
			ReferenceMediaKinds: kinds,
		},
	}
	payload, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(failedTask)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(payload, &out))
	errObj, _ := out["error"].(map[string]any)
	require.Equal(t, "InvalidParameter", errObj["code"])
	require.Equal(t, "第 1 段参考音频（@音频1）时长超出上限（当前约 16.7 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试", errObj["message"])
}
