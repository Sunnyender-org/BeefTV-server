package vod

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func wanContext(t *testing.T, body string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{OriginModelName: "wan3.0-video", TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: 23, ApiKey: "vod|123|test-id|test-secret", ChannelBaseUrl: BaseURL}}
	return c, info
}

func TestWanVODSharedAdmissionBillingAndWire(t *testing.T) {
	for _, size := range []string{"480p", "720p", "1080p", "854x480", "720x1280", ""} {
		t.Run(size, func(t *testing.T) {
			body, _ := common.Marshal(map[string]any{"model": "wan3.0-video", "prompt": "cat", "seconds": "5", "size": size, "generate_audio": false, "prompt_extend": false})
			c, info := wanContext(t, string(body))
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			req, err := relaycommon.GetTaskRequest(c)
			require.NoError(t, err)
			native, err := ali.BuildWan3Request(req)
			require.NoError(t, err)
			legacy := &ali.TaskAdaptor{}
			require.Equal(t, legacy.EstimateBilling(c, info), a.EstimateBilling(c, info))
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.DecodeJson(reader, &wire))
			require.Equal(t, "Wan", wire["ModelName"])
			require.Equal(t, "3.0", wire["ModelVersion"])
			require.Equal(t, "Disabled", wire["EnhancePrompt"])
			out := wire["OutputConfig"].(map[string]any)
			require.Equal(t, native.Parameters.Resolution, out["Resolution"])
			require.Equal(t, "Temporary", out["StorageMode"])
			require.Equal(t, "Disabled", out["AudioGeneration"])
			if native.Parameters.Ratio == "adaptive" {
				require.NotContains(t, out, "AspectRatio")
			} else {
				require.Equal(t, native.Parameters.Ratio, out["AspectRatio"])
			}
		})
	}
}

func TestWanVODReferenceTypesAndRejections(t *testing.T) {
	t.Setenv("COS_OBJECT_BUCKET", "owned-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "")
	managedRefURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"@图片1 牵手，镜头参考@视频1 ，配音参考@音频1","duration":5,"media":[{"type":"reference_image","url":"https://example.com/a.png"},{"type":"reference_video","url":"`+managedRefURL+`"},{"type":"reference_audio","url":"https://example.com/a.mp3"}]}`)
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, "referenceGenerate", info.Action)
	require.Equal(t, []string{managedRefURL}, a.ReferenceVideoURLsForReserve(c, info))
	require.Equal(t, 21.0, a.EstimateBilling(c, info)["seconds"])
	c.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		managedRefURL: {DurationSeconds: 8.0},
	})
	require.Equal(t, 14.0, a.EstimateBilling(c, info)["seconds"])
	for _, tc := range []struct {
		duration int
		want     float64
	}{
		{duration: 5, want: 21},
		{duration: 15, want: 31},
		{duration: 30, want: 46},
	} {
		rc, ri := wanContext(t, fmt.Sprintf(`{"model":"wan3.0-video","prompt":"ref","duration":%d,"media":[{"type":"reference_video","url":"https://example.com/v.mp4"}]}`, tc.duration))
		ra := &TaskAdaptor{}
		ra.Init(ri)
		require.Nil(t, ra.ValidateRequestAndSetAction(rc, ri))
		require.Equal(t, tc.want, ra.EstimateBilling(rc, ri)["seconds"], "duration=%d", tc.duration)
	}
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, common.DecodeJson(reader, &wire))
	require.Equal(t, "图1 牵手，镜头参考视频1 ，配音参考音频1", wire["Prompt"])
	require.Equal(t, "Enabled", wire["OutputConfig"].(map[string]any)["AudioGeneration"])
	files := wire["FileInfos"].([]any)
	for i, category := range []string{"Image", "Video", "Audio"} {
		require.Equal(t, category, files[i].(map[string]any)["Category"])
		require.Equal(t, "Reference", files[i].(map[string]any)["Usage"])
	}
	for _, params := range []string{`"seed":0`, `"duration":-1`, `"size":"4k"`, `"aspect_ratio":"21:9"`, `"media":[{"type":"file","url":"https://example.com/f.pdf"}]`, `"media":[{"type":"first_frame","url":"data:image/png;base64,AAAA"}]`, `"media":[{"type":"first_frame","url":"https://example.com/f.png"},{"type":"reference_video","url":"https://example.com/v.mp4"}]`} {
		c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"cat",`+params+`}`)
		a := &TaskAdaptor{}
		a.Init(info)
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), params)
	}

	fiveContent := make([]map[string]any, 5)
	for i := range fiveContent {
		fiveContent[i] = map[string]any{"type": "image_url", "role": "reference_image", "url": "https://example.com/img.png"}
	}
	fivePayload, err := common.Marshal(map[string]any{
		"model":        "wan3.0-video",
		"operation":    "reference_to_video",
		"prompt":       "@图片1 白底图，@图片2 面料，@图片3 刺绣，@图片4 模特，@图片5 拉链",
		"seconds":      "15",
		"resolution":   "1080p",
		"aspect_ratio": "9:16",
		"content":      fiveContent,
	})
	require.NoError(t, err)
	c, info = wanContext(t, string(fivePayload))
	a = &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err = a.BuildRequestBody(c, info)
	require.NoError(t, err)
	wire = map[string]any{}
	require.NoError(t, common.DecodeJson(reader, &wire))
	require.Equal(t, "图1 白底图，图2 面料，图3 刺绣，图4 模特，图5 拉链", wire["Prompt"])
	require.Equal(t, "Enabled", wire["OutputConfig"].(map[string]any)["AudioGeneration"])
	require.Len(t, wire["FileInfos"].([]any), 5)
}

const wanFinished = `{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Resolution":"480P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"InputSeconds":3.5,"OutputSeconds":5,"TotalSeconds":8.5}}}}}`

func TestWanVODUsesSupplierTotalSecondsAndRetainsUnknown(t *testing.T) {
	a := &TaskAdaptor{}
	r, err := a.ParseTaskResult([]byte(wanFinished))
	require.NoError(t, err)
	require.Equal(t, 8.5, r.BillableSeconds)
	require.NotNil(t, r.BillableOutputSeconds)
	require.NotNil(t, r.BillableInputSeconds)
	require.Equal(t, 5.0, *r.BillableOutputSeconds)
	require.Equal(t, 3.5, *r.BillableInputSeconds)
	require.Equal(t, "480P", r.BillingResolution)
	require.EqualValues(t, model.TaskStatusSuccess, r.Status)

	// Combined input + output seconds exceeding Wan3MaxDuration (30s) must succeed up to Wan3MaxBillableSeconds (46s),
	// including when Tencent VOD echoes OutputConfig.Duration as a float (e.g. 15.0) or omits FileInfos[].Category.
	wanRef31 := `{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Video"}],"OutputConfig":{"Duration":15.0,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"InputSeconds":16,"OutputSeconds":15,"TotalSeconds":31}}}}}`
	r31, err := a.ParseTaskResult([]byte(wanRef31))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusSuccess, r31.Status)
	require.Equal(t, 31.0, r31.BillableSeconds)
	require.NotNil(t, r31.BillableInputSeconds)
	require.NotNil(t, r31.BillableOutputSeconds)
	require.Equal(t, 16.0, *r31.BillableInputSeconds)
	require.Equal(t, 15.0, *r31.BillableOutputSeconds)
	require.Equal(t, "720P", r31.BillingResolution)

	wanRefUntyped := `{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{}],"OutputConfig":{"Duration":15.0,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"InputSeconds":16,"OutputSeconds":15,"TotalSeconds":31}}}}}`
	r31Untyped, err := a.ParseTaskResult([]byte(wanRefUntyped))
	require.NoError(t, err)
	require.Equal(t, 31.0, r31Untyped.BillableSeconds)

	// Text-to-video task (empty FileInfos, non-reference action) must reject TotalSeconds exceeding requested Duration
	// when OutputSeconds is absent, but must ignore non-zero InputSeconds and bill only the valid output duration.
	t2v := &TaskAdaptor{action: constant.TaskActionText2Video}
	rT2VOver, err := t2v.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":5.0,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"TotalSeconds":10}}}}}`))
	require.Nil(t, rT2VOver)
	require.ErrorContains(t, err, "TotalSeconds")
	rT2VUnexpectedIn, err := t2v.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":5.0,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"InputSeconds":4,"OutputSeconds":5,"TotalSeconds":9}}}}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusSuccess, rT2VUnexpectedIn.Status)
	require.Equal(t, 5.0, rT2VUnexpectedIn.BillableSeconds)
	require.NotNil(t, rT2VUnexpectedIn.BillableOutputSeconds)
	require.Equal(t, 5.0, *rT2VUnexpectedIn.BillableOutputSeconds)
	require.NotNil(t, rT2VUnexpectedIn.BillableInputSeconds)
	require.Equal(t, 0.0, *rT2VUnexpectedIn.BillableInputSeconds)

	// Over-cap total (47s > 46s) must fail with an explicit message naming observed value and cap.
	rOverTotal, err := a.ParseTaskResult([]byte(strings.Replace(wanFinished, `"TotalSeconds":8.5`, `"TotalSeconds":47`, 1)))
	require.Nil(t, rOverTotal)
	require.ErrorContains(t, err, "47.00")
	require.ErrorContains(t, err, "46")

	// Output-only over-cap (Duration=5, OutputSeconds=45, InputSeconds=0, TotalSeconds=45) must be rejected.
	rOverOut, err := a.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"InputSeconds":0,"OutputSeconds":45,"TotalSeconds":45}}}}}`))
	require.Nil(t, rOverOut)
	require.ErrorContains(t, err, "OutputSeconds")

	// Image-only task without OutputSeconds must still cap TotalSeconds at requested Duration.
	rOverImageOnly, err := a.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Image"}],"OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"TotalSeconds":10}}}}}`))
	require.Nil(t, rOverImageOnly)
	require.ErrorContains(t, err, "TotalSeconds")

	// Over-cap reference input (InputSeconds=17 > 16) must be rejected.
	rOverIn, err := a.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Video"}],"OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"InputSeconds":17,"OutputSeconds":5,"TotalSeconds":22}}}}}`))
	require.Nil(t, rOverIn)
	require.ErrorContains(t, err, "InputSeconds")

	// Missing/zeroed TotalSeconds with a usable output/input split or metadata
	// must derive billable duration instead of stranding a finished video.
	rZeroTotal, err := a.ParseTaskResult([]byte(strings.Replace(wanFinished, `"TotalSeconds":8.5`, `"TotalSeconds":0`, 1)))
	require.NoError(t, err)
	require.Equal(t, 8.5, rZeroTotal.BillableSeconds)
	require.NotNil(t, rZeroTotal.BillableOutputSeconds)
	require.NotNil(t, rZeroTotal.BillableInputSeconds)
	require.Equal(t, 5.0, *rZeroTotal.BillableOutputSeconds)
	require.Equal(t, 3.5, *rZeroTotal.BillableInputSeconds)

	wanRefZeroTotal := `{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Video"}],"OutputConfig":{"Duration":15,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4","MetaData":{"VideoDuration":15.042}}],"Usage":{"InputSeconds":0,"OutputSeconds":15,"TotalSeconds":0}}}}}`
	rRefZeroTotal, err := a.ParseTaskResult([]byte(wanRefZeroTotal))
	require.NoError(t, err)
	require.Equal(t, 15.0, rRefZeroTotal.BillableSeconds)
	require.NotNil(t, rRefZeroTotal.BillableOutputSeconds)
	require.Equal(t, 15.0, *rRefZeroTotal.BillableOutputSeconds)
	require.NotNil(t, rRefZeroTotal.BillableInputSeconds)
	require.Equal(t, 0.0, *rRefZeroTotal.BillableInputSeconds)

	wanRefAllUsageZero := `{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Video"}],"OutputConfig":{"Duration":15,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4","MetaData":{"VideoDuration":10.042}}],"Usage":{"InputSeconds":0,"OutputSeconds":0,"TotalSeconds":0}}}}}`
	rRefAllZero, err := a.ParseTaskResult([]byte(wanRefAllUsageZero))
	require.NoError(t, err)
	require.Equal(t, 10.0, rRefAllZero.BillableSeconds)
	require.NotNil(t, rRefAllZero.BillableOutputSeconds)
	require.Equal(t, 10.0, *rRefAllZero.BillableOutputSeconds)

	for _, body := range []string{
		`{"Response":{"Error":{"Code":"AuthFailure","Message":"query failed"}}}`,
		`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"UNKNOWN"}}}`,
		`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Resolution":"480P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"TotalSeconds":0}}}}}`,
		strings.Replace(wanFinished, `"TotalSeconds":8.5`, `"TotalSeconds":47`, 1),
		strings.Replace(wanFinished, `"TotalSeconds":8.5`, `"TotalSeconds":NaN`, 1),
		strings.Replace(wanFinished, `https://example.com/result.mp4`, "", 1),
		strings.Replace(wanFinished, `"480P"`, `"4K"`, 1),
	} {
		r, err := a.ParseTaskResult([]byte(body))
		require.Error(t, err)
		require.Nil(t, r)
	}
	for _, badTotal := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 47} {
		vt := &videoTask{TaskID: "original", Status: "FINISH"}
		vt.Input.ModelName = "Wan"
		vt.Input.ModelVersion = "3.0"
		vt.Input.OutputConfig.Resolution = "480P"
		vt.Output.Files = append(vt.Output.Files, struct {
			URL       string `json:"FileUrl"`
			UsageType string `json:"UsageType"`
			MetaData  *struct {
				Width         int     `json:"Width"`
				Height        int     `json:"Height"`
				VideoDuration float64 `json:"VideoDuration"`
				VideoStreams  []struct {
					Width  int     `json:"Width"`
					Height int     `json:"Height"`
					FPS    float64 `json:"Fps"`
				} `json:"VideoStreamSet"`
			} `json:"MetaData"`
		}{URL: "https://example.com/result.mp4"})
		vt.Output.Usage.TotalSeconds = badTotal
		got, err := parseWan3Result(vt, "")
		require.ErrorContains(t, err, "TotalSeconds")
		require.Nil(t, got)
	}
	r, err = a.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":1,"ErrCodeExt":"FailedOperation.ContentReviewFailed","Message":"rejected"}}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, r.Status)
	require.Equal(t, "生成结果未通过内容安全审核。请调整提示词或参考素材后重新生成。", r.Reason)

	wand := &TaskAdaptor{upstream: "vod/wand-vega-video/1.0-lite"}
	r, err = wand.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"ContentViolated","Message":"task failed with status: FAIL, message: audit block video_output: label=Porn"}}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, r.Status)
	require.Equal(t, "ContentViolated", r.ErrorCode)
	require.Equal(t, "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。", r.Reason)

	r, err = wand.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"FINISH","ErrCode":70000,"ErrCodeExt":"InternalError","Message":"task failed with status: FAIL, message:"}}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, r.Status)
	require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", r.Reason)
}

func TestWanVODTransportSignsActualBodyAndCancelsQuery(t *testing.T) {
	service.InitHttpClient()
	submits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Contains(t, r.Header.Get("Authorization"), "Credential=test-id/")
		require.Contains(t, r.Header.Get("Authorization"), "/vod/tc3_request")
		if r.Header.Get("X-TC-Action") == "CreateAigcVideoTask" {
			submits++
			io.WriteString(w, `{"Response":{"TaskId":"original"}}`)
		} else {
			io.WriteString(w, wanFinished)
		}
	}))
	defer srv.Close()
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"cat","duration":2,"size":"480p"}`)
	info.ChannelBaseUrl = srv.URL
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	body, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	resp, err := a.DoRequest(c, info, body)
	require.NoError(t, err)
	id, _, taskErr := a.DoResponse(c, resp, info)
	require.Nil(t, taskErr)
	require.Equal(t, "original", id)
	require.Equal(t, 1, submits)
	resp, err = a.FetchTaskWithContext(context.Background(), srv.URL, info.ApiKey, map[string]any{"task_id": id}, "")
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_, err = a.ParseTaskResult(data)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = a.FetchTaskWithContext(ctx, srv.URL, info.ApiKey, map[string]any{"task_id": id}, "")
	require.Error(t, err)
	require.Equal(t, 1, submits)
}

func TestVODRejectedCreateReportsActionableMessage(t *testing.T) {
	service.InitHttpClient()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Response":{"Error":{"Code":"InvalidParameterValue","Message":"invalid parameter"},"RequestId":"req-1"}}`)
	}))
	defer srv.Close()
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"cat","duration":2,"size":"480p"}`)
	info.ChannelBaseUrl = srv.URL
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	body, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	resp, err := a.DoRequest(c, info, body)
	require.NoError(t, err)
	_, _, taskErr := a.DoResponse(c, resp, info)
	require.NotNil(t, taskErr)
	require.True(t, taskErr.LocalError, "a rejected parameter is the caller's to fix")
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Contains(t, taskErr.Error.Error(), "InvalidParameterValue")
	// The supplier's own words never reach the caller; the copy is ours, in the
	// site language, and it says nothing was charged.
	require.NotContains(t, taskErr.Error.Error(), "VOD create error")
	require.Contains(t, i18n.Translate("zh-CN", i18n.MsgRelayVideoCreateRejected, map[string]any{"Code": "x"}), "未扣费")
	require.True(t, c.GetBool("video_submission_rejected"), "rejection must still refund")
}

// Only the documented request-parameter codes may be called a caller mistake.
// Every dedup code and every unknown subcode must keep the reservation and stay
// on the reconciliation path, because the gateway cannot prove no task exists.
// Codes: https://cloud.tencent.com/document/api/266/31774
func TestVODRejectionClassificationStaysOnDocumentedCodes(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		code       string
		actionable bool
	}{
		{"InvalidParameter", true},
		{"InvalidParameterValue", true},
		{"MissingParameter", true},
		{"InvalidParameterValue.FileId", true},
		{"InvalidParameterValue.SessionContextTooLong", true},
		{"InvalidParameterValue.SessionIdTooLong", true},
		{"InvalidParameterValue.SubAppId", true},
		// Dedup: the same identifier was used within three days, so a paid task
		// may already exist.
		{"InvalidParameterValue.SessionId", false},
		{"InvalidParameterValue.UniqueIdentifier", false},
		// Unknown subcodes this gateway cannot judge.
		{"InvalidParameterValue.Prompt", false},
		{"InvalidParameterValue.SomethingNew", false},
	} {
		reply := `{"Response":{"Error":{"Code":"` + tc.code + `","Message":"rejected"}}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, reply)
		}))
		c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"cat","duration":2,"size":"480p"}`)
		info.ChannelBaseUrl = srv.URL
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		body, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		resp, err := a.DoRequest(c, info, body)
		require.NoError(t, err)
		_, _, taskErr := a.DoResponse(c, resp, info)
		require.NotNil(t, taskErr, tc.code)
		require.Equal(t, tc.actionable, c.GetBool("video_submission_rejected"), "reservation release: "+tc.code)
		require.Equal(t, tc.actionable, taskErr.LocalError, "actionable copy: "+tc.code)
		if tc.actionable {
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode, tc.code)
			require.Contains(t, taskErr.Error.Error(), tc.code, tc.code)
		} else {
			require.NotContains(t, taskErr.Error.Error(), "未扣费", tc.code)
		}
		srv.Close()
	}
}

// An error next to a TaskId means the supplier already owns a task, so nothing
// about it may be reported as "not charged".
func TestVODTaskIdentityBesideErrorStaysUnknown(t *testing.T) {
	service.InitHttpClient()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Response":{"Error":{"Code":"InvalidParameterValue","Message":"x"},"TaskId":"original"}}`)
	}))
	defer srv.Close()
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"cat","duration":2,"size":"480p"}`)
	info.ChannelBaseUrl = srv.URL
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	body, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	resp, err := a.DoRequest(c, info, body)
	require.NoError(t, err)
	_, _, taskErr := a.DoResponse(c, resp, info)
	require.NotNil(t, taskErr)
	require.False(t, taskErr.LocalError)
	require.False(t, c.GetBool("video_submission_rejected"))
	require.NotContains(t, taskErr.Error.Error(), "未扣费")
}

func TestVODWan3PreservesMediaSlotForReadTimeAttribution(t *testing.T) {
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"@图片1 配合 @音频1","operation":"reference_to_video","duration":5,"size":"480p","content":[{"type":"image_url","role":"reference_image","url":"https://example.com/p.png"},{"type":"audio_url","role":"reference_audio","url":"https://example.com/a.mp3"}]}`)
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, []string{"image", "audio"}, info.ReferenceMediaKinds)

	// ParseTaskResult keeps the sanitized raw Wan 3.0 media[2] reason instead of pre-baking a slot-less zh copy.
	r, err := a.ParseTaskResult([]byte(`{"Response":{"AigcVideoTask":{"TaskId":"vod-wan3-1","Status":"FINISH","ErrCode":1,"ErrCodeExt":"InvalidParameter","Message":"Duration should be at most 15s, got 19.1s (media[2], url: https://secret.example.com/a.mp3)"}}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, r.Status)
	require.Contains(t, r.Reason, "media[2]")
	require.NotContains(t, r.Reason, "secret.example.com")

	task := &model.Task{
		TaskID:     "task_vod_wan3_1",
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: r.Reason,
		Properties: model.Properties{OriginModelName: "wan3.0-video"},
		PrivateData: model.TaskPrivateData{
			FailureErrorCode:    r.ErrorCode,
			ReferenceMediaKinds: info.ReferenceMediaKinds,
		},
	}
	require.Equal(t, "第 1 段参考音频（@音频1）时长超出上限（当前约 19.1 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试", task.PublicFailReasonForLang(true))
	require.Equal(t, "Reference audio #1 (@audio1) duration exceeds the limit (current 19.1s, max 15s); no charge was incurred, please trim to at most 15s and retry", task.PublicFailReasonForLang(false))

	payload, err := a.ConvertToOpenAIVideo(task)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(payload, &out))
	errObj, _ := out["error"].(map[string]any)
	require.Equal(t, "InvalidParameter", errObj["code"])
	require.Equal(t, "第 1 段参考音频（@音频1）时长超出上限（当前约 19.1 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试", errObj["message"])
}

func TestVODWan3AllowsLastFrameMetadataFallbackAndClassifiesMissingURL(t *testing.T) {
	a := &TaskAdaptor{action: constant.TaskActionText2Video}
	// Attached last_frame_url + zeroed Usage.TotalSeconds (with omitted or zero OutputSeconds)
	// falls back to MetaData.VideoDuration on no-ref tasks.
	for _, usageJSON := range []string{`{"TotalSeconds":0}`, `{"OutputSeconds":0,"TotalSeconds":0}`} {
		body := []byte(`{"Response":{"AigcVideoTask":{"TaskId":"vod-wan3-fallback","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/last.png","UsageType":"last_frame_url"},{"FileUrl":"https://example.com/result.mp4","MetaData":{"VideoDuration":5.042}}],"Usage":` + usageJSON + `}}}}`)
		r, err := a.ParseTaskResult(body)
		require.NoError(t, err, usageJSON)
		require.EqualValues(t, model.TaskStatusSuccess, r.Status)
		require.Equal(t, "https://example.com/result.mp4", r.Url)
		require.Equal(t, 5.0, r.BillableSeconds)
	}

	// Sub-frame jitter on a no-ref task clamps total and outSec together before checking inSec.
	jitterNoRef := []byte(`{"Response":{"AigcVideoTask":{"TaskId":"vod-wan3-jitter","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"OutputSeconds":5.03,"TotalSeconds":5.03}}}}}`)
	rJitter, err := a.ParseTaskResult(jitterNoRef)
	require.NoError(t, err)
	require.Equal(t, 5.0, rJitter.BillableSeconds)
	require.NotNil(t, rJitter.BillableOutputSeconds)
	require.Equal(t, 5.0, *rJitter.BillableOutputSeconds)
	require.NotNil(t, rJitter.BillableInputSeconds)
	require.Equal(t, 0.0, *rJitter.BillableInputSeconds)

	// Sub-frame jitter on a reference-video task clamps outSec and syncs BillableSeconds = outSec + inSec.
	aRef := &TaskAdaptor{action: constant.TaskActionReferenceGenerate}
	jitterRef := []byte(`{"Response":{"AigcVideoTask":{"TaskId":"vod-wan3-ref-jitter","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Video"}],"OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.mp4"}],"Usage":{"OutputSeconds":5.03,"InputSeconds":5.0,"TotalSeconds":10.03}}}}}`)
	rRef, err := aRef.ParseTaskResult(jitterRef)
	require.NoError(t, err)
	require.Equal(t, 10.0, rRef.BillableSeconds)
	require.NotNil(t, rRef.BillableOutputSeconds)
	require.Equal(t, 5.0, *rRef.BillableOutputSeconds)
	require.NotNil(t, rRef.BillableInputSeconds)
	require.Equal(t, 5.0, *rRef.BillableInputSeconds)

	// Missing output URL classifies as terminal-success missing output.
	empty := []byte(`{"Response":{"AigcVideoTask":{"TaskId":"vod-wan3-empty","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Wan","ModelVersion":"3.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[],"Usage":{"TotalSeconds":5}}}}}`)
	rEmpty, err := a.ParseTaskResult(empty)
	require.Nil(t, rEmpty)
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)
}
