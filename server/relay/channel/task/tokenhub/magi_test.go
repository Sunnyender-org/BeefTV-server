package tokenhub

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func installTokenHubMagi2Catalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.5, Input: 0},
	}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{ratio_setting.SandAIMagi2Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}

func tokenHubMagiRequestContext(body, baseURL, upstreamModel string) (*gin.Context, *relaycommon.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		UsingGroup:      "企业",
		OriginModelName: ratio_setting.SandAIMagi2Model,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_tokenhub_magi2_01"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    baseURL,
			ApiKey:            "synthetic-tokenhub-key",
			UpstreamModelName: upstreamModel,
		},
	}
	return c, info
}

func TestTokenHubMagi2TextAndReferenceWirePayloadAndBilling(t *testing.T) {
	installTokenHubMagi2Catalog(t)

	allowedTopKeys := map[string]bool{
		"model": true, "parts": true, "duration": true, "aspectRatio": true,
		"resolution": true, "enhancePrompt": true, "generateAudio": true, "seed": true,
	}

	for _, tc := range []struct {
		name       string
		upstream   string
		body       string
		wantAction string
		wantFields map[string]any
		absent     []string
		wantParts  []map[string]any
		wantCost   float64
		seedVideos map[string]service.ReferenceVideoMetadata
		seedAudios map[string]service.ReferenceAudio
	}{
		{
			name:       "default text to video maps magi-2 to custom-model-magi-v2",
			upstream:   "magi-2",
			body:       `{"model":"magi-2","prompt":"清晨，海浪轻拍礁石"}`,
			wantAction: constant.TaskActionText2Video,
			wantFields: map[string]any{
				"model":         "custom-model-magi-v2",
				"duration":      float64(5),
				"aspectRatio":   "16:9",
				"resolution":    "1080p",
				"generateAudio": true,
			},
			absent: []string{"enhancePrompt", "seed", "watermark"},
			wantParts: []map[string]any{
				{"type": "text", "text": "清晨，海浪轻拍礁石"},
			},
			wantCost: 2.5,
		},
		{
			name:       "explicit false and zero scalar fields survive marshal",
			upstream:   "custom-model-magi-v2",
			body:       `{"model":"magi-2","prompt":"电影感推进镜头","duration":8,"aspect_ratio":"9:16","resolution":"1080p","enhance_prompt":false,"generate_audio":false,"seed":0,"watermark":false}`,
			wantAction: constant.TaskActionText2Video,
			wantFields: map[string]any{
				"model":         "custom-model-magi-v2",
				"duration":      float64(8),
				"aspectRatio":   "9:16",
				"resolution":    "1080p",
				"enhancePrompt": false,
				"generateAudio": false,
				"seed":          float64(0),
			},
			absent: []string{"watermark"},
			wantParts: []map[string]any{
				{"type": "text", "text": "电影感推进镜头"},
			},
			wantCost: 4.0,
		},
		{
			name:       "seed -1 is omitted as random",
			upstream:   "custom-model-magi-v2",
			body:       `{"model":"magi-2","prompt":"日落海岸","duration":6,"seed":-1,"prompt_expansion_mode":"balanced"}`,
			wantAction: constant.TaskActionText2Video,
			wantFields: map[string]any{
				"model":         "custom-model-magi-v2",
				"duration":      float64(6),
				"aspectRatio":   "16:9",
				"resolution":    "1080p",
				"enhancePrompt": true,
				"generateAudio": true,
			},
			absent: []string{"seed", "watermark"},
			wantParts: []map[string]any{
				{"type": "text", "text": "日落海岸"},
			},
			wantCost: 3.0,
		},
		{
			name:       "multimodal reference preserves order across image video audio",
			upstream:   "custom-model-magi-v2",
			body:       `{"model":"magi-2","duration":10,"ratio":"9:16","generate_audio":false,"content":[{"type":"text","text":"按参考视频运镜"},{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/ref.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"https://93.184.216.34/motion.mp4"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://93.184.216.34/bgm.mp3"}}]}`,
			wantAction: constant.TaskActionReferenceGenerate,
			wantFields: map[string]any{
				"model":         "custom-model-magi-v2",
				"duration":      float64(10),
				"aspectRatio":   "9:16",
				"resolution":    "1080p",
				"generateAudio": false,
			},
			absent: []string{"enhancePrompt", "seed", "watermark"},
			wantParts: []map[string]any{
				{"type": "text", "text": "按参考视频运镜"},
				{"type": "reference_image", "image": map[string]any{"url": "https://93.184.216.34/ref.png"}},
				{"type": "reference_video", "video": map[string]any{"url": "https://93.184.216.34/motion.mp4"}},
				{"type": "reference_audio", "audio": map[string]any{"url": "https://93.184.216.34/bgm.mp3"}},
			},
			wantCost: 5.0,
			seedVideos: map[string]service.ReferenceVideoMetadata{
				"https://93.184.216.34/motion.mp4": {DurationSeconds: 5, SizeBytes: 1_000_000},
			},
			seedAudios: map[string]service.ReferenceAudio{
				"https://93.184.216.34/bgm.mp3": {DurationSeconds: 4, SizeBytes: 500_000},
			},
		},
		{
			name:       "audio_to_video with non-empty text prompt succeeds",
			upstream:   "custom-model-magi-v2",
			body:       `{"model":"magi-2","operation":"audio_to_video","prompt":"跟着鼓点节奏切换镜头","duration":5,"content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://93.184.216.34/beat.mp3"}}]}`,
			wantAction: constant.TaskActionReferenceGenerate,
			wantFields: map[string]any{
				"model":         "custom-model-magi-v2",
				"duration":      float64(5),
				"aspectRatio":   "16:9",
				"resolution":    "1080p",
				"generateAudio": true,
			},
			absent: []string{"enhancePrompt", "seed", "watermark"},
			wantParts: []map[string]any{
				{"type": "text", "text": "跟着鼓点节奏切换镜头"},
				{"type": "reference_audio", "audio": map[string]any{"url": "https://93.184.216.34/beat.mp3"}},
			},
			wantCost: 2.5,
			seedAudios: map[string]service.ReferenceAudio{
				"https://93.184.216.34/beat.mp3": {DurationSeconds: 5, SizeBytes: 400_000},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := tokenHubMagiRequestContext(tc.body, "", tc.upstream)
			if tc.seedVideos != nil {
				c.Set("sandai_magi2_videos", tc.seedVideos)
			}
			if tc.seedAudios != nil {
				c.Set("sandai_magi2_audios", tc.seedAudios)
			}

			a := &MagiTaskAdaptor{}
			a.Init(info)

			reqURL, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://tokenhub.tencentmaas.com/v1/wand/magi-video/generation", reqURL)

			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.Nil(t, taskErr)
			require.Equal(t, tc.wantAction, info.Action)

			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			rawBody, err := io.ReadAll(reader)
			require.NoError(t, err)

			var wire map[string]any
			require.NoError(t, common.Unmarshal(rawBody, &wire))
			for k := range wire {
				require.True(t, allowedTopKeys[k], "unexpected wire key %q", k)
			}
			for k, want := range tc.wantFields {
				require.Equal(t, want, wire[k], "field %s", k)
			}
			for _, k := range tc.absent {
				_, exists := wire[k]
				require.False(t, exists, "field %s should be absent", k)
			}
			require.Equal(t, tc.wantParts, convertSliceAnyToMaps(t, wire["parts"]))

			ratios := a.EstimateBilling(c, info)
			require.InDelta(t, tc.wantCost, ratios["billable_units"], 1e-9)
			secBill, ok := c.Get("video_second_billing")
			require.True(t, ok)
			require.Equal(t, "CNY", secBill.(map[string]any)["currency"])

			req := httptest.NewRequest(http.MethodPost, reqURL, nil)
			require.NoError(t, a.BuildRequestHeader(c, req, info))
			require.Equal(t, "Bearer synthetic-tokenhub-key", req.Header.Get("Authorization"))
			require.Equal(t, "application/json", req.Header.Get("Content-Type"))
		})
	}
}

func convertSliceAnyToMaps(t *testing.T, v any) []map[string]any {
	t.Helper()
	items, ok := v.([]any)
	require.True(t, ok)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		require.True(t, ok)
		out = append(out, m)
	}
	return out
}

func TestTokenHubMagi2RejectsUnsupportedCapabilities(t *testing.T) {
	installTokenHubMagi2Catalog(t)
	tinyPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})

	for _, tc := range []struct {
		name         string
		upstream     string
		body         string
		wantCode     string
		wantContains string
	}{
		{
			name:         "rejects first_frame keyframe",
			upstream:     "custom-model-magi-v2",
			body:         `{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
			wantCode:     "invalid_video_parameters",
			wantContains: "reference_image",
		},
		{
			name:         "rejects explicit image_to_video operation",
			upstream:     "custom-model-magi-v2",
			body:         `{"model":"magi-2","operation":"image_to_video","prompt":"海风","image_url":"https://93.184.216.34/a.png"}`,
			wantCode:     "invalid_video_parameters",
			wantContains: "first_frame",
		},
		{
			name:         "rejects empty prompt even with reference image",
			upstream:     "custom-model-magi-v2",
			body:         `{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
			wantCode:     "invalid_video_parameters",
			wantContains: "prompt is required",
		},
		{
			name:         "rejects watermark true",
			upstream:     "custom-model-magi-v2",
			body:         `{"model":"magi-2","prompt":"海风","watermark":true}`,
			wantCode:     "invalid_video_parameters",
			wantContains: "watermark",
		},
		{
			name:         "rejects inline data URI with 1-based reference slot attribution",
			upstream:     "custom-model-magi-v2",
			body:         `{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + tinyPNG + `"}}]}`,
			wantCode:     "invalid_reference_media",
			wantContains: "第 1 张参考图",
		},
		{
			name:         "rejects plain http reference URL",
			upstream:     "custom-model-magi-v2",
			body:         `{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"http://93.184.216.34/a.png"}}]}`,
			wantCode:     "invalid_reference_media",
			wantContains: "第 1 张参考图",
		},
		{
			name:         "rejects invalid mapped upstream model",
			upstream:     "kling-video-v3",
			body:         `{"model":"magi-2","prompt":"海风"}`,
			wantCode:     "invalid_video_parameters",
			wantContains: "unsupported MAGI-2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := tokenHubMagiRequestContext(tc.body, "", tc.upstream)
			a := &MagiTaskAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			require.Equal(t, tc.wantCode, taskErr.Code)
			require.Contains(t, taskErr.Message, tc.wantContains)
			require.NotContains(t, taskErr.Message, "TokenHub", "public 400 must not leak upstream supplier name")
		})
	}
}

func TestTokenHubMagi2DoResponseAndPollingLifecycle(t *testing.T) {
	service.InitHttpClient()

	t.Run("DoResponse accepts string/numeric/zero-error IDs and marks 2xx rejections rejected", func(t *testing.T) {
		a := &MagiTaskAdaptor{}
		for _, tc := range []struct {
			name         string
			body         string
			wantID       string
			wantErr      bool
			wantStatus   int
			wantCode     string
			wantRejected bool
		}{
			{name: "string id", body: `{"id":"987654321","request_id":"req_abc"}`, wantID: "987654321"},
			{name: "numeric id", body: `{"id":987654322,"request_id":"req_def"}`, wantID: "987654322"},
			{name: "valid id with zero-code error object still succeeds", body: `{"id":"987654323","error":{"code":0,"message":""}}`, wantID: "987654323"},
			{name: "valid id takes precedence over non-empty code", body: `{"id":"987654324","code":1,"message":"ignored warning"}`, wantID: "987654324"},
			{name: "missing id stays unknown (not rejected)", body: `{"request_id":"req_empty"}`, wantErr: true, wantStatus: http.StatusBadGateway, wantCode: "invalid_response", wantRejected: false},
			{name: "200 envelope code 1200 marks rejected and returns sanitized 400", body: `{"code":1200,"message":"Invalid request parameters (request_id: req_1200)","request_id":"req_1200"}`, wantErr: true, wantStatus: http.StatusBadRequest, wantCode: "invalid_video_parameters", wantRejected: true},
			{name: "200 envelope error 1300 marks rejected and returns moderation 400", body: `{"error":{"code":1300,"message":"blocked"},"request_id":"req_1300"}`, wantErr: true, wantStatus: http.StatusBadRequest, wantCode: "content_moderation_rejected", wantRejected: true},
			{name: "200 envelope arrears 1101 marks rejected and returns 502", body: `{"code":1101,"message":"Account in arrears","request_id":"req_1101"}`, wantErr: true, wantStatus: http.StatusBadGateway, wantCode: "video_provider_error", wantRejected: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				info := &relaycommon.RelayInfo{
					OriginModelName: "magi-2",
					TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_pub_1"},
				}
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				}
				id, _, taskErr := a.DoResponse(c, resp, info)
				if tc.wantErr {
					require.NotNil(t, taskErr)
					require.Empty(t, id)
					require.Equal(t, tc.wantStatus, taskErr.StatusCode)
					require.Equal(t, tc.wantCode, taskErr.Code)
					require.Equal(t, tc.wantRejected, c.GetBool("video_submission_rejected"))
					require.NotContains(t, taskErr.Message, "req_")
					if tc.wantRejected {
						require.NotEmpty(t, c.GetString(service.VideoProviderDiagnosticKey))
					}
					return
				}
				require.Nil(t, taskErr)
				require.Equal(t, tc.wantID, id)
				require.Equal(t, http.StatusOK, rec.Code)
			})
		}
	})

	t.Run("FetchTaskWithContext and ParseTaskResult cover all statuses and safety checks", func(t *testing.T) {
		var reply string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, http.MethodGet, r.Method)
			require.Equal(t, "/v1/wand/magi-video/tasks/987654321", r.URL.Path)
			require.Equal(t, "Bearer synthetic-key", r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, reply)
		}))
		defer srv.Close()

		a := &MagiTaskAdaptor{}

		reply = `{"id":"987654321","status":"queued","output":null,"error":null,"request_id":"req_q"}`
		resp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "synthetic-key", map[string]any{"task_id": "987654321"}, "")
		require.NoError(t, err)
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		ti, err := a.ParseTaskResult(data)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSubmitted, ti.Status)

		reply = `{"id":"987654321","status":"processing","output":null,"error":null}`
		resp, err = a.FetchTaskWithContext(context.Background(), srv.URL, "synthetic-key", map[string]any{"task_id": "987654321"}, "")
		require.NoError(t, err)
		data, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		ti, err = a.ParseTaskResult(data)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusInProgress, ti.Status)

		reply = `{"id":"987654321","status":"succeeded","output":{"videoUrl":"https://files.tokenhub.tencentmaas.com/video.mp4?sig=1","urlExpiresAt":"2026-11-02T03:00:00Z"},"error":null,"tokenhub_usage":{"total_tokens":250000}}`
		// Verify trailing-slash custom BaseURL is normalized identically on poll and submit.
		submitInfo := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "synthetic-key", ChannelBaseUrl: srv.URL + "/"}}
		a.Init(submitInfo)
		submitURL, err := a.BuildRequestURL(submitInfo)
		require.NoError(t, err)
		require.Equal(t, srv.URL+"/v1/wand/magi-video/generation", submitURL)

		resp, err = a.FetchTaskWithContext(context.Background(), srv.URL+"/", "synthetic-key", map[string]any{"task_id": "987654321"}, "")
		require.NoError(t, err)
		data, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		ti, err = a.ParseTaskResult(data)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, ti.Status)
		require.Equal(t, "https://files.tokenhub.tencentmaas.com/video.mp4?sig=1", ti.Url)
		require.Equal(t, 250000, ti.TotalTokens)

		// Succeeded with zero-value error object {"code":0,"message":""} must NOT be marked failed!
		ti, err = a.ParseTaskResult([]byte(`{"id":"987654321","status":"succeeded","output":{"videoUrl":"https://files.tokenhub.tencentmaas.com/video.mp4"},"error":{"code":0,"message":""}}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, ti.Status)
		require.Equal(t, "https://files.tokenhub.tencentmaas.com/video.mp4", ti.Url)

		// Failed: internal/auth/IP codes sanitize to neutral unavailable
		for _, rawCode := range []string{`1002`, `1103`, `1304`, `5000`, `5001`} {
			ti, err = a.ParseTaskResult([]byte(`{"id":"987654321","status":"failed","error":{"code":` + rawCode + `,"message":"internal tokenhub.tencentmaas.com secret sk-123456"}}`))
			require.NoError(t, err)
			require.Equal(t, model.TaskStatusFailure, ti.Status)
			require.Equal(t, "video_provider_error", ti.ErrorCode)
			require.Equal(t, "Video generation service is temporarily unavailable", ti.Reason)
		}

		// Failed: content moderation
		reply = `{"id":"987654321","status":"failed","output":null,"error":{"code":"content_policy_violation","message":"Input or output did not pass moderation."}}`
		resp, err = a.FetchTaskWithContext(context.Background(), srv.URL, "synthetic-key", map[string]any{"task_id": "987654321"}, "")
		require.NoError(t, err)
		data, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		ti, err = a.ParseTaskResult(data)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, ti.Status)
		require.Equal(t, "content_moderation_rejected", ti.ErrorCode)

		// Failed: account arrears (1101) never leaks raw account balance copy
		ti, err = a.ParseTaskResult([]byte(`{"id":"987654321","status":"failed","error":{"code":1101,"message":"Account in arrears (postpaid) for org 999"}}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, ti.Status)
		require.Equal(t, "upstream_insufficient_balance", ti.ErrorCode)
		require.NotContains(t, ti.Reason, "org 999")

		// Canceled
		ti, err = a.ParseTaskResult([]byte(`{"id":"987654321","status":"canceled"}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, ti.Status)
		require.Equal(t, "video_canceled", ti.ErrorCode)

		// Task ID mismatch rejected before parse
		reply = `{"id":"111111111","status":"succeeded","output":{"videoUrl":"https://files.tokenhub.tencentmaas.com/wrong.mp4"}}`
		_, err = a.FetchTaskWithContext(context.Background(), srv.URL, "synthetic-key", map[string]any{"task_id": "987654321"}, "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "identity mismatch")

		// Non-zero query code with empty status returns error (retried, never false refund)
		reply = `{"code":5001,"message":"Server is temporarily unavailable"}`
		_, err = a.FetchTaskWithContext(context.Background(), srv.URL, "synthetic-key", map[string]any{"task_id": "987654321"}, "")
		require.Error(t, err)
	})

	t.Run("ConvertToOpenAIVideo projects success proxy URL and normalized failure", func(t *testing.T) {
		a := &MagiTaskAdaptor{}
		okBytes, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID:     "task_magi_ok",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Properties: model.Properties{OriginModelName: "magi-2"},
		})
		require.NoError(t, err)
		require.Contains(t, string(okBytes), "/v1/videos/task_magi_ok/content")

		failBytes, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID:      "task_magi_fail",
			Status:      model.TaskStatusFailure,
			Progress:    "100%",
			FailReason:  "Request or generated output did not pass content moderation",
			Properties:  model.Properties{OriginModelName: "magi-2"},
			PrivateData: model.TaskPrivateData{FailureErrorCode: "content_moderation_rejected"},
		})
		require.NoError(t, err)
		require.Contains(t, string(failBytes), `"content_moderation_rejected"`)
	})
}

func TestTokenHubMagi2SanitizeSubmitError(t *testing.T) {
	msg, code, status := SanitizeMagiSubmitError(http.StatusBadRequest, []byte(`{"code":1300,"message":"Trigger the platform strategy","request_id":"req_secret_1"}`))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "content_moderation_rejected", code)
	require.NotContains(t, msg, "req_secret_1")

	// 1304 IP strategy block must map to 502 (server issue), never 400.
	msg, code, status = SanitizeMagiSubmitError(http.StatusBadRequest, []byte(`{"code":1304,"message":"Trigger IP strategy for 198.51.100.42","request_id":"req_ip"}`))
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "video_provider_error", code)
	require.NotContains(t, msg, "198.51.100.42")

	// 429 arrears (1101) and 404 route error (1203) map to 502 video_provider_error, NOT 429/404.
	msg, code, status = SanitizeMagiSubmitError(http.StatusTooManyRequests, []byte(`{"code":1101,"message":"Account in arrears (postpaid)","request_id":"req_arrears"}`))
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "video_provider_error", code)
	require.NotContains(t, msg, "arrears")

	msg, code, status = SanitizeMagiSubmitError(http.StatusNotFound, []byte(`{"code":1203,"message":"The requested resource does not exist"}`))
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "video_provider_error", code)

	// 429 genuine rate limit (1302/1303) stays 429 upstream_crowded
	msg, code, status = SanitizeMagiSubmitError(http.StatusTooManyRequests, []byte(`{"code":1303,"message":"Concurrency exceeds limit","request_id":"req_rl"}`))
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Equal(t, "upstream_crowded", code)
	require.NotContains(t, msg, "req_rl")

	// 403 unsubscribed model maps to 502 video_provider_error
	msg, code, status = SanitizeMagiSubmitError(http.StatusForbidden, []byte(`{"code":1103,"message":"Access denied for custom-model-magi-v2 on tokenhub.tencentmaas.com"}`))
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "video_provider_error", code)
	require.NotContains(t, msg, "tokenhub.tencentmaas.com")

	// 400 parameter error passes sanitized text without request_id
	msg, code, status = SanitizeMagiSubmitError(http.StatusBadRequest, []byte(`{"error":{"code":1201,"message":"duration must be positive integer (request_id: req_xyz)"},"request_id":"req_xyz"}`))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "invalid_video_parameters", code)
	require.Contains(t, msg, "duration must be positive integer")
	require.NotContains(t, msg, "req_xyz")
}
