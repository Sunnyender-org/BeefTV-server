package fal

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type falCloseErrorBody struct {
	io.Reader
	err error
}

func (b falCloseErrorBody) Close() error { return b.err }

type falResponseTransport func(*http.Request) (*http.Response, error)

func (f falResponseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFalH3PollPreservesResponseCloseErrors(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	original := client.Transport
	t.Cleanup(func() { client.Transport = original })
	closeErr := errors.New("response close failed")
	for _, resultError := range []bool{false, true} {
		calls := 0
		client.Transport = falResponseTransport(func(*http.Request) (*http.Response, error) {
			calls++
			payload := `{"request_id":"original","status":"COMPLETED"}`
			if calls == 2 {
				payload = `{"video":{"url":"https://v3.fal.media/result.mp4"}}`
			}
			var err error
			if !resultError || calls == 2 {
				err = closeErr
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: falCloseErrorBody{Reader: strings.NewReader(payload), err: err}}, nil
		})
		_, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), "https://queue.fal.run", "synthetic", map[string]any{"task_id": "original"}, "")
		require.ErrorIs(t, err, closeErr)
		if resultError {
			require.Equal(t, 2, calls)
		} else {
			require.Equal(t, 1, calls)
		}
	}
}

func installCatalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"480p": {Output: 0.1525815}, "768p": {Output: 0.2441304}, "1080p": {Output: 0.4882608}}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}
func requestContext(body string) (*gin.Context, *relaycommon.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{UsingGroup: "企业", OriginModelName: Model, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeFal, ChannelBaseUrl: "https://queue.fal.run", ApiKey: "synthetic-fal-key", UpstreamModelName: Model}}
	return c, info
}
func TestFalH3SubmitMappingAndExactCNYPrice(t *testing.T) {
	installCatalog(t)
	for _, tc := range []struct {
		name, extra, path string
		want              map[string]any
		cost              float64
	}{
		{"default text", ``, "/text-to-video", map[string]any{"duration": float64(5), "resolution": "768P", "aspect_ratio": "16:9", "prompt_expansion_mode": "balanced"}, 1.220652},
		{"controls", `,"parameters":{"duration":3,"resolution":"480P","aspect_ratio":"9:16","seed":0,"enable_safety_checker":false}`, "/text-to-video", map[string]any{"seed": float64(0), "enable_safety_checker": false, "duration": float64(3), "resolution": "480P", "aspect_ratio": "9:16"}, 0.4577445},
		{"first frame", `,"image_url":"https://8.8.8.8/first.png"`, "/image-to-video", map[string]any{"image_url": "https://8.8.8.8/first.png"}, 1.220652},
		{"two frames", `,"image_urls":["https://8.8.8.8/first.png","https://8.8.8.8/last.png"]`, "/image-to-video", map[string]any{"image_url": "https://8.8.8.8/first.png", "end_image_url": "https://8.8.8.8/last.png"}, 1.220652},
		{"last frame only", `,"last_frame_url":"https://8.8.8.8/last.png"`, "/image-to-video", map[string]any{"end_image_url": "https://8.8.8.8/last.png"}, 1.220652},
		{"last role only", `,"content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://8.8.8.8/last.png"}}]`, "/image-to-video", map[string]any{"end_image_url": "https://8.8.8.8/last.png"}, 1.220652},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(`{"model":"` + Model + `","prompt":"test"` + tc.extra + `}`)
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			path, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://queue.fal.run/"+endpoint+tc.path, path)
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(reader)
			require.NoError(t, err)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(data, &payload))
			for field, want := range tc.want {
				require.Equal(t, want, payload[field], field)
			}
			if tc.path == "/image-to-video" {
				require.NotContains(t, payload, "aspect_ratio")
			}
			require.NotContains(t, payload, "model")
			require.NotContains(t, payload, "sync_mode")
			require.InDelta(t, tc.cost, a.EstimateBilling(c, info)["billable_units"], 1e-10)
			price, err := helper.ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			require.True(t, price.UsePrice)
			require.Equal(t, 1.0, price.GroupRatioInfo.GroupRatio)
			require.Equal(t, "CNY", c.GetString("billing_currency"))
			quota := common.QuotaFromFloat(float64(price.Quota) * a.EstimateBilling(c, info)["billable_units"])
			require.Equal(t, common.QuotaFromFloat(tc.cost*common.QuotaPerUnit), quota)
			req, _ := http.NewRequest(http.MethodPost, path, nil)
			require.NoError(t, a.BuildRequestHeader(c, req, info))
			require.Equal(t, "Key synthetic-fal-key", req.Header.Get("Authorization"))
		})
	}
}
func TestFalH3RejectsInvalidInputsBeforeBilling(t *testing.T) {
	installCatalog(t)
	for _, extra := range []string{
		`,"duration":0`, `,"duration":16`, `,"duration":0.91`, `,"resolution":"720p"`, `,"aspect_ratio":"7:2"`,
		`,"generate_audio":false`, `,"watermark":true`, `,"sync_mode":"invalid"`, `,"seed":"invalid"`,
		`,"video_urls":["https://8.8.8.8/v.mp4"]`, `,"image_urls":["https://8.8.8.8/a","https://8.8.8.8/b","https://8.8.8.8/c"]`,
		`,"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://8.8.8.8/a"}}]`,
		`,"image_url":"https://127.0.0.1/a"`, `,"image_url":"file:///tmp/a.png"`, `,"image_url":"data:audio/wav;base64,dGVzdA=="`,
	} {
		c, info := requestContext(`{"prompt":"test"` + extra + `}`)
		a := &TaskAdaptor{}
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), extra)
		require.Nil(t, a.EstimateBilling(c, info))
	}
	c, info := requestContext(`{"prompt":"test"}`)
	info.UsingGroup = "global"
	require.NotNil(t, (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info))
}
func TestFalH3AudioAndPriceSnapshot(t *testing.T) {
	installCatalog(t)
	for _, tc := range []struct {
		duration  float64
		bytes     int64
		wantError bool
	}{{2, 500, false}, {1.9, 500, true}, {2, 15000001, true}} {
		c, info := requestContext(`{"prompt":"test","audio_urls":["https://8.8.8.8/a.wav"]}`)
		c.Set("fal_h3_audio", map[string]service.ReferenceAudio{"https://8.8.8.8/a.wav": {DurationSeconds: tc.duration, SizeBytes: tc.bytes}})
		a := &TaskAdaptor{}
		err := a.ValidateRequestAndSetAction(c, info)
		if tc.wantError {
			require.NotNil(t, err)
			continue
		}
		require.Nil(t, err)
		require.Equal(t, "https://8.8.8.8/a.wav", a.plan.Request.TargetAudioURL)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(`{}`))
		require.InDelta(t, 1.220652, a.EstimateBilling(c, info)["billable_units"], 1e-10)
		installCatalog(t)
	}
}
func TestFalH3QueueRetrievesResultAndPreservesErrors(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		status, result string
		resultStatus   int
		wantStatus     string
		wantError      bool
	}{
		{`{"request_id":"original","status":"IN_QUEUE"}`, ``, 0, model.TaskStatusSubmitted, false},
		{`{"request_id":"original","status":"IN_PROGRESS"}`, ``, 0, model.TaskStatusInProgress, false},
		{`{"request_id":"original","status":"COMPLETED"}`, `{"video":{"url":"https://v3.fal.media/video.mp4","content_type":"video/mp4"}}`, 200, model.TaskStatusSuccess, false},
		{`{"request_id":"original","status":"COMPLETED","error":"safety rejected"}`, ``, 0, model.TaskStatusFailure, false},
		{`{"request_id":"original","status":"ERROR","error":"generation rejected"}`, ``, 0, model.TaskStatusFailure, false},
		{`{"request_id":"original","status":"COMPLETED"}`, `{"detail":"invalid generation"}`, 422, model.TaskStatusFailure, false},
		{`{"request_id":"original","status":"COMPLETED"}`, `{}`, 200, "", true},
		{`{"request_id":"wrong","status":"IN_PROGRESS"}`, ``, 0, "", true},
	} {
		t.Run(tc.status+tc.result, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "Key test", r.Header.Get("Authorization"))
				calls++
				if strings.HasSuffix(r.URL.Path, "/status") {
					require.Equal(t, "/"+endpoint+"/requests/original/status", r.URL.Path)
					io.WriteString(w, tc.status)
				} else {
					require.Equal(t, "/"+endpoint+"/requests/original", r.URL.Path)
					w.WriteHeader(tc.resultStatus)
					io.WriteString(w, tc.result)
				}
			}))
			defer server.Close()
			a := &TaskAdaptor{}
			resp, err := a.FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{"task_id": "original"}, "")
			if err != nil {
				require.True(t, tc.wantError)
				return
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			info, err := a.ParseTaskResult(data)
			if tc.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, info.Status)
			if tc.resultStatus != 0 {
				require.Equal(t, 2, calls)
			} else {
				require.Equal(t, 1, calls)
			}
		})
	}
}
func TestFalH3PollCancellationAndRetryableHTTP(t *testing.T) {
	service.InitHttpClient()
	for _, code := range []int{429, 503} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Retry-After", "5"); w.WriteHeader(code) }))
		resp, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{"task_id": "original"}, "")
		require.NoError(t, err)
		require.Equal(t, code, resp.StatusCode)
		require.Equal(t, "5", resp.Header.Get("Retry-After"))
		resp.Body.Close()
		server.Close()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := (&TaskAdaptor{}).FetchTaskWithContext(ctx, server.URL, "test", map[string]any{"task_id": "original"}, "")
	require.Error(t, err)
}

func TestFalBuildRequestURLDeferredActionRouting(t *testing.T) {
	a := &TaskAdaptor{}
	for _, tc := range []struct {
		name   string
		action string
		suffix string
	}{
		{"text", constant.TaskActionText2Video, "/text-to-video"},
		{"image", constant.TaskActionImage2Video, "/image-to-video"},
		{"reference", constant.TaskActionReferenceGenerate, "/reference-to-video"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				OriginModelName: ratio_setting.FalH3MaxModel,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelBaseUrl:    "https://queue.fal.run",
					UpstreamModelName: ratio_setting.FalH3MaxModel,
				},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: tc.action},
			}
			a.Init(info)
			u, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.True(t, strings.HasSuffix(u, tc.suffix), u)
		})
	}
}

func TestFalParseTaskResultNormalizesContentTypeAndClassifiesMissingURL(t *testing.T) {
	a := &TaskAdaptor{}
	// Uppercase / parameterized video/mp4 Content-Type must succeed.
	ok, err := a.ParseTaskResult([]byte(`{"request_id":"req-1","status":"COMPLETED","video":{"url":"https://cdn.example.com/out.mp4","content_type":"VIDEO/MP4; charset=binary"}}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusSuccess, ok.Status)
	require.Equal(t, "https://cdn.example.com/out.mp4", ok.Url)

	// Completed with missing video object or non-HTTPS URL must classify as terminal missing output.
	for _, raw := range []string{
		`{"request_id":"req-2","status":"COMPLETED"}`,
		`{"request_id":"req-3","status":"COMPLETED","video":{"url":"http://cdn.example.com/out.mp4","content_type":"video/mp4"}}`,
		`{"request_id":"req-4","status":"COMPLETED","video":{"url":"https://cdn.example.com/out.mp4","content_type":"text/html"}}`,
	} {
		res, err := a.ParseTaskResult([]byte(raw))
		require.Nil(t, res, raw)
		require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput, raw)
	}

	// UpscaleAdaptor FetchTaskWithContext and ParseTaskResult must also classify empty/mismatched terminal outputs.
	service.InitHttpClient()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			io.WriteString(w, `{"request_id":"req-empty","status":"COMPLETED"}`)
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	ua := &UpscaleAdaptor{}
	_, err = ua.FetchTaskWithContext(context.Background(), srv.URL, "k", map[string]any{
		"task_id": "req-empty",
		"model":   ratio_setting.TopazProteus,
	}, "")
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)

	res, err := ua.ParseTaskResult([]byte(`{"request_id":"req-fmt","status":"COMPLETED","video":{"url":"https://cdn.example.com/out.mp4","content_type":"text/html"}}`))
	require.Nil(t, res)
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)

	// CANCELLED and CANCELLATION_REQUESTED must map to terminal failure and in-progress respectively.
	cancelRes, err := a.ParseTaskResult([]byte(`{"request_id":"req-cancel","status":"CANCELLED","error":"Cancelled by caller while queued"}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, cancelRes.Status)
	require.Equal(t, "Cancelled by caller while queued", cancelRes.Reason)

	pendingCancelRes, err := a.ParseTaskResult([]byte(`{"request_id":"req-cancelling","status":"CANCELLATION_REQUESTED"}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusInProgress, pendingCancelRes.Status)

	upCancelRes, err := ua.ParseTaskResult([]byte(`{"request_id":"req-up-cancel","status":"CANCELLED"}`))
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusFailure, upCancelRes.Status)
}
