package tokenhub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newVideoRequest(t *testing.T, body string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		UsingGroup:      "企业",
		OriginModelName: DefaultModel,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    constant.ChannelBaseURLs[constant.ChannelTypeTencent],
			ApiKey:            "sk-tokenhub",
			UpstreamModelName: DefaultModel,
		},
	}
	return c, info
}

// validate runs the two passes relay_task performs: the first before channel
// model mapping, the second with the resolved upstream model.
func validate(t *testing.T, body, upstreamModel string) (*TaskAdaptor, *gin.Context, *relaycommon.RelayInfo, *dto.TaskError) {
	t.Helper()
	a := &TaskAdaptor{}
	c, info := newVideoRequest(t, body)
	if taskErr := a.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return a, c, info, taskErr
	}
	if upstreamModel != "" {
		info.UpstreamModelName = upstreamModel
		info.ChannelMeta.UpstreamModelName = upstreamModel
	}
	if taskErr := a.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return a, c, info, taskErr
	}
	return a, c, info, nil
}

func readBody(t *testing.T, reader io.Reader) string {
	t.Helper()
	require.NotNil(t, reader)
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	return string(data)
}

func TestIsSupportedModelKeepsTheKlingFamilyOnly(t *testing.T) {
	require.True(t, IsSupportedModel("kling-video-v3"))
	require.True(t, IsSupportedModel(" kling-video-v3 "))
	require.True(t, IsSupportedModel("kling-video-v3-turbo"))
	require.False(t, IsSupportedModel("sora-2"))
	require.False(t, IsSupportedModel(""))
}

func TestValidateBuildsTextPlanAndDefaultSettings(t *testing.T) {
	a, c, info, taskErr := validate(t, `{"model":"kling-video-v3","prompt":"a cat surfing"}`, DefaultModel)
	require.Nil(t, taskErr)
	require.NotNil(t, a.plan)
	require.Equal(t, submitModeText, a.plan.Mode)
	require.Equal(t, DefaultModel, a.plan.Model)
	require.Equal(t, DefaultModelResolution(), a.plan.Resolution)
	require.Equal(t, DefaultDuration, a.plan.Duration)
	require.Equal(t, DefaultAspectRatio, a.plan.AspectRatio)
	require.Equal(t, AudioNative, a.plan.Audio)
	require.Equal(t, constant.TaskActionText2Video, info.Action)

	body := readBody(t, mustBuildBody(t, a, c, info))
	require.JSONEq(t, `{"model":"kling-video-v3","prompt":"a cat surfing","settings":{"resolution":"720p","aspect_ratio":"16:9","duration":5,"multi_shot":false,"audio":"native"},"options":{}}`, body)
}

func TestValidateBuildsImagePlanFromFirstFrame(t *testing.T) {
	a, c, info, taskErr := validate(t, `{"model":"kling-video-v3","prompt":"a cat surfing","duration":8,"resolution":"720p","aspect_ratio":"9:16","generate_audio":false,"image":"https://cdn.example.com/first.png"}`, DefaultModel)
	require.Nil(t, taskErr)
	require.Equal(t, submitModeImage, a.plan.Mode)
	require.Equal(t, 1, a.plan.Frames)
	require.Equal(t, "https://cdn.example.com/first.png", a.plan.Image)
	// Image-to-video draws its frame from the input image, so the protocol carries
	// no aspect_ratio there and the explicit one must not leak upstream.
	require.Empty(t, a.plan.AspectRatio)
	require.Equal(t, AudioOff, a.plan.Audio)
	require.Equal(t, constant.TaskActionImage2Video, info.Action)

	body := readBody(t, mustBuildBody(t, a, c, info))
	require.JSONEq(t, `{"model":"kling-video-v3","contents":[{"type":"prompt","text":"a cat surfing"},{"type":"first_frame","url":"https://cdn.example.com/first.png"}],"settings":{"resolution":"720p","duration":8,"audio":"off"}}`, body)
}

func TestValidateKeepsSizeDerivedAspectRatioForTextVideo(t *testing.T) {
	for _, size := range []string{"720x1280", "1080x1920", "9:16", "1024x1792"} {
		a, _, _, taskErr := validate(t, `{"model":"kling-video-v3","prompt":"a cat","size":"`+size+`"}`, DefaultModel)
		require.Nil(t, taskErr, size)
		require.Equal(t, "9:16", a.plan.AspectRatio, size)
	}
}

func TestImageVideoPreservesExplicitAudioSelection(t *testing.T) {
	for _, frame := range []struct{ name, value string }{
		{"image", `"image":{"url":"https://example.invalid/first.png"}`},
		{"content", `"content":[{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"role":"first_frame"}]`},
	} {
		for _, tc := range []struct{ name, controls, audio string }{
			{"on", `,"generate_audio":true`, AudioNative},
			{"off", `,"generate_audio":false`, AudioOff},
			{"absent", ``, ""},
			{"parameters on", `,"parameters":{"generate_audio":true}`, AudioNative},
			{"explicit off wins", `,"generate_audio":false,"parameters":{"generate_audio":true}`, AudioOff},
		} {
			t.Run(tc.name+"/"+frame.name, func(t *testing.T) {
				body := `{"model":"kling-video-v3","prompt":"synthetic audio check","duration":6,"resolution":"720p",` + frame.value + tc.controls + `}`
				a, c, info, taskErr := validate(t, body, DefaultModel)
				require.Nil(t, taskErr)
				wire := readBody(t, mustBuildBody(t, a, c, info))
				var payload map[string]any
				require.NoError(t, common.UnmarshalJsonStr(wire, &payload))
				settings := payload["settings"].(map[string]any)
				if tc.audio == "" {
					require.NotContains(t, settings, "audio")
				} else {
					require.Equal(t, tc.audio, settings["audio"])
				}
				require.Equal(t, float64(6), settings["duration"])
				require.Equal(t, "720p", settings["resolution"])
				require.NotContains(t, settings, "aspect_ratio")
				require.NotContains(t, settings, "multi_shot")
				require.Equal(t, constant.TaskActionImage2Video, info.Action)
				contents := payload["contents"].([]any)
				require.Equal(t, "first_frame", contents[1].(map[string]any)["type"])
				require.Equal(t, "https://example.invalid/first.png", contents[1].(map[string]any)["url"])
			})
		}
	}
}

func TestImageAudioDoesNotExpandOtherModelContracts(t *testing.T) {
	a, c, info, taskErr := validate(t, `{"model":"kling-video-v3-turbo","prompt":"synthetic check","generate_audio":false,"image":"https://example.invalid/first.png"}`, "kling-video-v3-turbo")
	require.Nil(t, taskErr)
	wire := readBody(t, mustBuildBody(t, a, c, info))
	var payload map[string]any
	require.NoError(t, common.UnmarshalJsonStr(wire, &payload))
	require.NotContains(t, payload["settings"].(map[string]any), "audio")
}

func TestValidateRejectsUnsupportedUpstreamModelOnTheMappedPass(t *testing.T) {
	// The first pass runs before channel model mapping and must not reject an
	// alias the mapping is about to translate.
	a := &TaskAdaptor{}
	c, info := newVideoRequest(t, `{"model":"my-kling-alias","prompt":"a cat"}`)
	info.OriginModelName = "my-kling-alias"
	info.UpstreamModelName = "my-kling-alias"
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))

	info.UpstreamModelName = "sora-2"
	taskErr := a.ValidateRequestAndSetAction(c, info)
	require.NotNil(t, taskErr)
	require.True(t, taskErr.LocalError)
	require.Contains(t, taskErr.Message, `does not support model "sora-2"`)
}

func TestBuildRequestBodyRejectsUnsupportedModelWithoutAPlan(t *testing.T) {
	a := &TaskAdaptor{}
	c, info := newVideoRequest(t, `{"model":"kling-video-v3","prompt":"a cat"}`)
	_, err := a.BuildRequestBody(c, info)
	require.Error(t, err)
	require.Contains(t, err.Error(), "request not found in context")
}

func TestValidateRejectsParametersTheProtocolCannotServe(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"duration too short", `{"prompt":"a cat","duration":2}`, "duration must be between 3 and 15 seconds"},
		{"duration too long", `{"prompt":"a cat","duration":16}`, "duration must be between 3 and 15 seconds"},
		{"fractional duration", `{"prompt":"a cat","duration":4.5}`, "duration must be between 3 and 15 seconds"},
		{"unreleased resolution", `{"prompt":"a cat","resolution":"480p"}`, `does not support resolution "480p"`},
		{"two first frames", `{"prompt":"a cat","images":["https://cdn.example.com/a.png","https://cdn.example.com/b.png"]}`, "single first frame"},
		{"empty prompt", `{"prompt":"   "}`, "prompt is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, taskErr := validate(t, tc.body, DefaultModel)
			require.NotNil(t, taskErr)
			require.Contains(t, taskErr.Message, tc.want)
		})
	}
}

func mustBuildBody(t *testing.T, a *TaskAdaptor, c *gin.Context, info *relaycommon.RelayInfo) io.Reader {
	t.Helper()
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	return reader
}

func TestBuildRequestURLPrefersTheFrozenPlanAndFallsBackToAction(t *testing.T) {
	// A deferred batch dispatch replays a frozen body through a fresh adaptor and
	// only has the persisted action to pick the endpoint.
	text := &TaskAdaptor{baseURL: tencent.TokenHubBaseURL}
	url, err := text.BuildRequestURL(&relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionText2Video}})
	require.NoError(t, err)
	require.Equal(t, tencent.TokenHubBaseURL+TextToVideoPath, url)

	batch := &TaskAdaptor{baseURL: tencent.TokenHubBaseURL}
	url, err = batch.BuildRequestURL(&relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionImage2Video}})
	require.NoError(t, err)
	require.Equal(t, tencent.TokenHubBaseURL+ImageToVideoPath, url)

	planned := &TaskAdaptor{baseURL: tencent.TokenHubBaseURL, plan: &submitPlan{Mode: submitModeImage}}
	url, err = planned.BuildRequestURL(&relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionText2Video}})
	require.NoError(t, err)
	require.Equal(t, tencent.TokenHubBaseURL+ImageToVideoPath, url)

	_, err = (&TaskAdaptor{}).BuildRequestURL(nil)
	require.ErrorContains(t, err, "no upstream base url")
}

func TestResolveBaseURLMapsChannelTypeDefaultToTokenHub(t *testing.T) {
	require.Equal(t, tencent.TokenHubBaseURL, resolveBaseURL("sk-tokenhub", constant.ChannelBaseURLs[constant.ChannelTypeTencent]))
	require.Equal(t, tencent.TokenHubBaseURL, resolveBaseURL("sk-tokenhub", ""))
	require.Equal(t, "https://custom.example", resolveBaseURL("sk-tokenhub", "https://custom.example"))
	// A TC3 credential has no TokenHub host, so the released TokenHub host is the
	// only host this protocol can reach instead of a relative URL.
	require.Equal(t, tencent.TokenHubBaseURL, resolveBaseURL("app|secret", ""))
	require.Equal(t, "https://custom.example", resolveBaseURL("app|secret", "https://custom.example"))
}

func TestInitWritesTheResolvedHostBackToRelayInfo(t *testing.T) {
	a := &TaskAdaptor{}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "sk-tokenhub", ChannelBaseUrl: constant.ChannelBaseURLs[constant.ChannelTypeTencent], ChannelType: constant.ChannelTypeTencent}}
	a.Init(info)
	require.Equal(t, tencent.TokenHubBaseURL, a.baseURL)
	require.Equal(t, tencent.TokenHubBaseURL, info.ChannelBaseUrl)

	info.ChannelBaseUrl = "https://custom.example"
	a.Init(info)
	require.Equal(t, "https://custom.example", a.baseURL)
}

func TestFetchTaskWithContextQueriesTheTaskEndpoint(t *testing.T) {
	service.InitHttpClient()
	var gotPath, gotMethod, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod, gotAuth = r.URL.Path, r.Method, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":[{"id":"upstream-1","status":"processing"}],"request_id":"r1"}`)
	}))
	defer server.Close()

	resp, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), server.URL, "sk-tokenhub", map[string]any{"task_id": "upstream-1"}, "")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.MethodGet, gotMethod)
	require.Equal(t, TaskPathPrefix+"upstream-1", gotPath)
	require.Equal(t, "Bearer sk-tokenhub", gotAuth)
}

func TestFetchTaskWithContextRequiresATaskID(t *testing.T) {
	_, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), tencent.TokenHubBaseURL, "sk", map[string]any{}, "")
	require.ErrorContains(t, err, "requires a task_id")
	_, err = (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), tencent.TokenHubBaseURL, "sk", map[string]any{"task_id": "  "}, "")
	require.ErrorContains(t, err, "requires a task_id")
}

func TestParseTaskResultMapsDocumentedStatuses(t *testing.T) {
	for _, tc := range []struct {
		status   string
		want     model.TaskStatus
		progress string
	}{
		{statusSubmitted, model.TaskStatusSubmitted, "10%"},
		{statusProcessing, model.TaskStatusInProgress, "30%"},
		{statusSucceeded, model.TaskStatusSuccess, "100%"},
		{statusFailed, model.TaskStatusFailure, "100%"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			body := `{"code":0,"data":[{"id":"upstream-1","status":"` + tc.status + `","message":"detail","outputs":[{"type":"video","id":"v1","url":"https://cdn.example.com/out.mp4","duration":"5"}],"create_time":1712345678,"update_time":1712345700}],"request_id":"r1"}`
			result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(body))
			require.NoError(t, err)
			require.Equal(t, tc.want, model.TaskStatus(result.Status))
			require.Equal(t, "upstream-1", result.TaskID)
			require.Equal(t, tc.progress, result.Progress)
			require.Equal(t, "detail", result.Reason)
			if tc.status == statusSucceeded {
				require.Equal(t, "https://cdn.example.com/out.mp4", result.Url)
			} else {
				require.Empty(t, result.Url)
			}
		})
	}
}

func TestParseTaskResultAcceptsNumericDurationAndUnknownStatus(t *testing.T) {
	numeric := `{"code":0,"data":[{"id":"u1","status":"succeeded","outputs":[{"type":"video","url":"https://cdn.example.com/out.mp4","duration":5}]}]}`
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(numeric))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, string(result.Status))
	require.Equal(t, "https://cdn.example.com/out.mp4", result.Url)

	unknown := `{"code":0,"data":[{"id":"u1","status":"queued"}]}`
	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(unknown))
	require.ErrorContains(t, err, "unknown tokenhub kling task status: queued")

	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(`{"code":0,"data":[]}`))
	require.ErrorContains(t, err, "returned no task")
}

func TestParseTaskResultKeepsEnvelopeErrorsRetryableAndRequiresAVideoURL(t *testing.T) {
	// A non-zero envelope code is a query failure, not a verdict: reporting it as
	// a terminal failure would refund a generation that may still be running.
	_, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"code":40001,"message":"token expired","data":[]}`))
	require.ErrorContains(t, err, "query failed: token expired (code=40001)")

	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(`{"code":0,"message":"ok","data":[{"id":"u1","status":"succeeded","outputs":[{"type":"video","url":""}]}]}`))
	require.ErrorContains(t, err, "succeeded without a video output url")

	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(`{"code":0,"message":"ok","data":[{"id":"u1","status":"failed","message":""}]}`))
	require.NoError(t, err)
	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(`not json`))
	require.ErrorContains(t, err, "failed to unmarshal")
}

func TestDoResponseReturnsTheUpstreamTaskIDAndRejectsEnvelopeErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: DefaultModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"}}
	body := `{"code":0,"message":"SUCCEED","request_id":"r1","data":{"id":"upstream-9","status":"submitted","create_time":1712345678,"update_time":1712345678}}`
	taskID, taskData, taskErr := (&TaskAdaptor{}).DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body)), StatusCode: http.StatusOK}, info)
	require.Nil(t, taskErr)
	require.Equal(t, "upstream-9", taskID)
	require.Equal(t, body, string(taskData))
	require.Equal(t, http.StatusOK, c.Writer.Status())

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	_, _, taskErr = (&TaskAdaptor{}).DoResponse(c2, &http.Response{Body: io.NopCloser(strings.NewReader(`{"code":1002,"message":"invalid api key","request_id":"r1"}`)), StatusCode: http.StatusOK}, info)
	require.NotNil(t, taskErr)
	require.True(t, taskErr.LocalError)
	require.Contains(t, taskErr.Message, "invalid api key (code=1002)")

	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	_, _, taskErr = (&TaskAdaptor{}).DoResponse(c3, &http.Response{Body: io.NopCloser(strings.NewReader(`{"code":0,"message":"SUCCEED","data":{"status":"submitted"}}`)), StatusCode: http.StatusOK}, info)
	require.NotNil(t, taskErr)
	require.Contains(t, taskErr.Message, "missing a task id")
}

func withCatalog(t *testing.T, spec ratio_setting.VideoModelSpec) {
	t.Helper()
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func klingSpec() ratio_setting.VideoModelSpec {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	spec.ID = DefaultModel
	spec.Label = "TokenHub 可灵"
	spec.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1.2}}}
	return spec
}

func TestEstimateBillingPreChargesTheCatalogSecondPrice(t *testing.T) {
	withCatalog(t, klingSpec())
	a, c, info, taskErr := validate(t, `{"prompt":"a cat","resolution":"720p","duration":5}`, DefaultModel)
	require.Nil(t, taskErr)

	ratios := a.EstimateBilling(c, info)
	require.InDelta(t, 6.0, ratios["billable_units"], 1e-9)
	details, ok := c.Get("video_second_billing")
	require.True(t, ok)
	require.Equal(t, map[string]any{
		"billing_mode": "video_seconds", "resolution": "720p", "output_seconds": 5,
		"currency": "CNY", "per_second_cny": 1.2, "reference_count": 0,
	}, details)

	// A different duration must move the pre-charge with it.
	a, c, info, taskErr = validate(t, `{"prompt":"a cat","resolution":"720p","duration":9}`, DefaultModel)
	require.Nil(t, taskErr)
	require.InDelta(t, 10.8, a.EstimateBilling(c, info)["billable_units"], 1e-9)

	// Image-to-video pays for the generated seconds only, never for the frame.
	a, c, info, taskErr = validate(t, `{"prompt":"a cat","resolution":"720p","duration":5,"image":"https://cdn.example.com/first.png"}`, DefaultModel)
	require.Nil(t, taskErr)
	require.InDelta(t, 6.0, a.EstimateBilling(c, info)["billable_units"], 1e-9)
}

func TestEstimateBillingFallsBackToSecondsWithoutACatalogEntry(t *testing.T) {
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	a, c, info, taskErr := validate(t, `{"prompt":"a cat","duration":6}`, DefaultModel)
	require.Nil(t, taskErr)
	ratios := a.EstimateBilling(c, info)
	require.Equal(t, map[string]float64{"seconds": 6}, ratios)
}

func TestEstimateBillingIsSilentWithoutAPlan(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.Nil(t, (&TaskAdaptor{}).EstimateBilling(c, &relaycommon.RelayInfo{}))
}

func TestBillingSettlementKeepsTheSecondPrecharge(t *testing.T) {
	a := &TaskAdaptor{}
	require.Nil(t, a.AdjustBillingOnSubmit(&relaycommon.RelayInfo{}, []byte(`{"code":0}`)))
	// A catalog-priced video is submitted with UsePrice=true, which freezes
	// PerCallBilling and settles the reserved amount without asking the adaptor
	// (service/task_polling.go:644-646), so the pre-charge is already exact.
	require.Zero(t, a.AdjustBillingOnComplete(&model.Task{Quota: 1234}, &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}))
}

func TestConvertToOpenAIVideoHandlesBothStoredShapes(t *testing.T) {
	submit := &model.Task{
		TaskID:     "task_public",
		Status:     model.TaskStatusSubmitted,
		Progress:   "10%",
		Properties: model.Properties{OriginModelName: DefaultModel},
		Data:       []byte(`{"code":0,"message":"SUCCEED","data":{"id":"upstream-9","status":"submitted","create_time":1712345678,"update_time":1712345678}}`),
	}
	payload, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(submit)
	require.NoError(t, err)
	var video map[string]any
	require.NoError(t, common.Unmarshal(payload, &video))
	require.Equal(t, "task_public", video["id"])
	require.Equal(t, DefaultModel, video["model"])
	require.Equal(t, "queued", video["status"])
	require.EqualValues(t, 1712345678, video["created_at"])
	require.Nil(t, video["error"])

	success := &model.Task{
		TaskID:     "task_public",
		Status:     model.TaskStatusSuccess,
		Progress:   "100%",
		Properties: model.Properties{OriginModelName: DefaultModel},
		Data:       []byte(`{"code":0,"request_id":"r2","data":[{"id":"upstream-9","status":"succeeded","outputs":[{"type":"video","id":"v1","url":"https://cdn.example.com/out.mp4","duration":"5"}],"update_time":1712345700}]}`),
	}
	payload, err = (&TaskAdaptor{}).ConvertToOpenAIVideo(success)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(payload, &video))
	require.Equal(t, "completed", video["status"])
	require.Equal(t, "5", video["seconds"])
	require.EqualValues(t, 1712345700, video["completed_at"])
	require.Equal(t, "https://cdn.example.com/out.mp4", video["metadata"].(map[string]any)["url"])

	failed := &model.Task{
		TaskID:     "task_public",
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: "provider refused",
		Properties: model.Properties{OriginModelName: DefaultModel},
		Data:       []byte(`{"code":0,"data":[{"id":"upstream-9","status":"failed","message":"nsfw"}]}`),
	}
	payload, err = (&TaskAdaptor{}).ConvertToOpenAIVideo(failed)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(payload, &video))
	require.Equal(t, "failed", video["status"])
	require.Equal(t, "nsfw", video["error"].(map[string]any)["message"])

	broken := &model.Task{TaskID: "task_public", Data: []byte(`not json`)}
	_, err = (&TaskAdaptor{}).ConvertToOpenAIVideo(broken)
	require.ErrorContains(t, err, "unmarshal tokenhub task data failed")
}

func TestValidateBuildsImagePlanFromContentFirstFrame(t *testing.T) {
	// The provider-native content array is not part of the shared frame keys, so
	// the adaptor has to promote its first frame itself; otherwise the request
	// would be sent as a text-to-video generation and the frame dropped.
	frame := `{"type":"image_url","image_url":{"url":"https://cdn.example.com/first.png"},"role":"first_frame"}`
	body := `{"model":"kling-video-v3","prompt":"a cat surfing","duration":6,"resolution":"720p","aspect_ratio":"21:9","content":[{"type":"prompt","text":"a cat surfing"},` + frame + `]}`
	a, c, info, taskErr := validate(t, body, DefaultModel)
	require.Nil(t, taskErr)
	require.Equal(t, submitModeImage, a.plan.Mode)
	require.Equal(t, 1, a.plan.Frames)
	require.Equal(t, "https://cdn.example.com/first.png", a.plan.Image)
	require.Empty(t, a.plan.AspectRatio)
	require.Equal(t, constant.TaskActionImage2Video, info.Action)

	wire := readBody(t, mustBuildBody(t, a, c, info))
	require.JSONEq(t, `{"model":"kling-video-v3","contents":[{"type":"prompt","text":"a cat surfing"},{"type":"first_frame","url":"https://cdn.example.com/first.png"}],"settings":{"resolution":"720p","duration":6}}`, wire)
}

func TestValidateUsesSingleCanonicalImageForKlingImageMode(t *testing.T) {
	// This actual Kling protocol has one native image mode. A supplied image
	// must reach that mode instead of silently disappearing.
	body := `{"model":"kling-video-v3","prompt":"a cat surfing","content":[{"type":"prompt","text":"a cat surfing"},{"type":"image_url","image_url":{"url":"https://cdn.example.com/ref.png"},"role":"reference_image"}]}`
	a, _, _, taskErr := validate(t, body, DefaultModel)
	require.Nil(t, taskErr)
	require.Equal(t, submitModeImage, a.plan.Mode)
	require.Equal(t, 1, a.plan.Frames)
	require.Equal(t, "https://cdn.example.com/ref.png", a.plan.Image)
	require.Empty(t, a.plan.AspectRatio)
}

func TestTaskFrameCountReadsSharedAndNativeShapes(t *testing.T) {
	require.Equal(t, 0, TaskFrameCount(relaycommon.TaskSubmitReq{Prompt: "x"}))
	require.Equal(t, 1, TaskFrameCount(relaycommon.TaskSubmitReq{Image: "https://cdn.example.com/a.png"}))
	require.Equal(t, 2, TaskFrameCount(relaycommon.TaskSubmitReq{Images: []string{"a", "b"}}))
	require.Equal(t, 1, TaskFrameCount(relaycommon.TaskSubmitReq{
		Content: json.RawMessage(`[{"type":"first_frame","url":"https://cdn.example.com/c.png"}]`),
	}))
	require.Equal(t, 0, TaskFrameCount(relaycommon.TaskSubmitReq{
		Content: json.RawMessage(`[{"type":"reference_image","url":"https://cdn.example.com/c.png"}]`),
	}))
}

func TestContentFirstFrameURLPrefersTheFirstUsableFrame(t *testing.T) {
	require.Equal(t, "https://cdn.example.com/b.png", contentFirstFrameURL(json.RawMessage(
		`[{"type":"prompt","text":"x"},{"type":"last_frame","url":"https://cdn.example.com/a.png"},{"type":"first_frame","url":"https://cdn.example.com/b.png"}]`)))
	require.Equal(t, "", contentFirstFrameURL(json.RawMessage(`[{"type":"prompt","text":"x"}]`)))
	require.Equal(t, "", contentFirstFrameURL(json.RawMessage(`not json`)))
}

func TestValidateHonorsMetadataResolutionRatioAndDuration(t *testing.T) {
	body := `{"model":"kling-video-v3","prompt":"a cat surfing","metadata":{"resolution":"720p","ratio":"9:16","duration":6,"generate_audio":false}}`
	a, c, info, taskErr := validate(t, body, DefaultModel)
	require.Nil(t, taskErr)
	require.Equal(t, submitModeText, a.plan.Mode)
	require.Equal(t, "720p", a.plan.Resolution)
	require.Equal(t, "9:16", a.plan.AspectRatio)
	require.Equal(t, 6, a.plan.Duration)
	require.Equal(t, AudioOff, a.plan.Audio)

	wire := readBody(t, mustBuildBody(t, a, c, info))
	require.JSONEq(t, `{"model":"kling-video-v3","prompt":"a cat surfing","options":{},"settings":{"resolution":"720p","aspect_ratio":"9:16","duration":6,"audio":"off","multi_shot":false}}`, wire)

	// metadata.seconds and metadata.duration_seconds share EffectiveVideoDuration.
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"model":"kling-video-v3","prompt":"a cat surfing","metadata":{"seconds":"8"}}`, 8},
		{`{"model":"kling-video-v3","prompt":"a cat surfing","metadata":{"duration_seconds":10}}`, 10},
	} {
		a2, _, _, err2 := validate(t, tc.body, DefaultModel)
		require.Nil(t, err2)
		require.Equal(t, tc.want, a2.plan.Duration)
	}

	// Conflicting duration fields in metadata or non-string metadata resolution/ratio are rejected.
	for _, bad := range []string{
		`{"model":"kling-video-v3","prompt":"a cat surfing","metadata":{"seconds":12,"duration":6}}`,
		`{"model":"kling-video-v3","prompt":"a cat surfing","metadata":{"resolution":720}}`,
		`{"model":"kling-video-v3","prompt":"a cat surfing","metadata":{"ratio":16}}`,
	} {
		_, _, _, badErr := validate(t, bad, DefaultModel)
		require.NotNil(t, badErr, bad)
	}
}
