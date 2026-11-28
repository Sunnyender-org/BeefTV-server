package vod

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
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
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"@图片1 牵手，镜头参考@视频1 ，配音参考@音频1","duration":5,"media":[{"type":"reference_image","url":"https://example.com/a.png"},{"type":"reference_video","url":"https://example.com/v.mp4"},{"type":"reference_audio","url":"https://example.com/a.mp3"}]}`)
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, "referenceGenerate", info.Action)
	require.Equal(t, 30.0, a.EstimateBilling(c, info)["seconds"])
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
	for _, body := range []string{`{"Response":{"Error":{"Code":"AuthFailure","Message":"query failed"}}}`, `{"Response":{"AigcVideoTask":{"TaskId":"original","Status":"UNKNOWN"}}}`, strings.Replace(wanFinished, `"TotalSeconds":8.5`, `"TotalSeconds":0`, 1), strings.Replace(wanFinished, `https://example.com/result.mp4`, "", 1), strings.Replace(wanFinished, `"480P"`, `"4K"`, 1)} {
		r, err := a.ParseTaskResult([]byte(body))
		require.Error(t, err)
		require.Nil(t, r)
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
