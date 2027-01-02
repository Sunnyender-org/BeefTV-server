package fal

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func installH3EditCatalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	beeftvSpec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	beeftvSpec.ID = ratio_setting.FalH3BeefTVModel
	beeftvSpec.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	beeftvSpec.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 * 1024 * 1024, MaxTotalSeconds: 15}
	beeftvSpec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	beeftvSpec.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 15, Default: 5}
	beeftvSpec.Resolutions = []string{"768p", "480p", "1080p"}
	beeftvSpec.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"}
	beeftvSpec.Pricing.Rates = map[string]ratio_setting.VideoRate{"480p": {Output: 0.05}, "768p": {Output: 0.08}, "1080p": {Output: 0.30}}
	baseSpec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	baseSpec.ID = ratio_setting.FalH3BaseModel
	baseSpec.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	baseSpec.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 * 1024 * 1024, MaxTotalSeconds: 15}
	baseSpec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	baseSpec.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 15, Default: 5}
	baseSpec.Resolutions = []string{"768p", "480p", "2k", "4k"}
	baseSpec.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"}
	baseSpec.Pricing.FreeReferenceImages = 5
	baseSpec.Pricing.Rates = map[string]ratio_setting.VideoRate{"480p": {Output: 0.15}, "768p": {Output: 0.24}, "2k": {Output: 1.32}, "4k": {Output: 1.62}}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		ratio_setting.FalH3BeefTVModel: beeftvSpec,
		ratio_setting.FalH3BaseModel:   baseSpec,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}

func testH3VideoEditInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UsingGroup:      "企业",
		OriginModelName: ratio_setting.FalH3BeefTVModel,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: ratio_setting.FalH3BeefTVModel,
			ChannelType:       constant.ChannelTypeFal,
			ChannelBaseUrl:    "https://h3-gw.internal.test",
		},
	}
}

func TestH3BeefTVVideoEditPlanAndURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	installH3EditCatalog(t)
	oldProbe := videoEditProbeFunc
	defer func() { videoEditProbeFunc = oldProbe }()
	probeDuration := 5.17
	videoEditProbeFunc = func(_ context.Context, _ string, _ int64) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{Width: 1344, Height: 768, DurationSeconds: probeDuration, SizeBytes: 2 * 1024 * 1024}, nil
	}

	// 1. /v1/media/tasks shape: top-level operation + content[].video_url (bypassing normalizeH3Content)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	body := `{"model":"minimax-h3-beeftv","prompt":"把桌上的蓝色茶壶去掉","resolution":"768","operation":"inpaint","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://8.8.8.8/table.mp4"}}]}`
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	info := testH3VideoEditInfo()
	a := &TaskAdaptor{baseURL: "https://h3-gw.internal.test", apiKey: "secret"}
	taskErr := a.ValidateRequestAndSetAction(c, info)
	require.Nil(t, taskErr)
	require.NotNil(t, a.plan)
	require.NotNil(t, a.plan.VideoEdit)
	require.Equal(t, "inpaint", a.plan.VideoEdit.Operation)
	require.Equal(t, "https://8.8.8.8/table.mp4", a.plan.VideoEdit.VideoURL)
	require.Equal(t, "768P", a.plan.VideoEdit.Resolution)
	require.InDelta(t, 5.17, a.plan.Duration, 1e-6)

	require.Equal(t, "video_edit", info.Action)
	reqURL, err := a.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://h3-gw.internal.test/minimax/h3/video-edit", reqURL)

	// 1b. Deferred/batch dispatch replays frozen payload against a fresh TaskAdaptor (a.plan == nil)
	// carrying only persisted info.Action == "video_edit". Must STILL route to /minimax/h3/video-edit!
	freshAdaptor := &TaskAdaptor{}
	freshInfo := testH3VideoEditInfo()
	freshInfo.Action = info.Action
	freshAdaptor.Init(freshInfo)
	freshURL, err := freshAdaptor.BuildRequestURL(freshInfo)
	require.NoError(t, err)
	require.Equal(t, "https://h3-gw.internal.test/minimax/h3/video-edit", freshURL)

	// 1c. Negative & nil-safety guards on BuildRequestURL
	_, err = freshAdaptor.BuildRequestURL(nil)
	require.Error(t, err)
	// Missing TaskRelayInfo or ChannelMeta must not panic
	partialInfo := &relaycommon.RelayInfo{OriginModelName: ratio_setting.FalH3BeefTVModel}
	partialURL, err := freshAdaptor.BuildRequestURL(partialInfo)
	require.NoError(t, err)
	require.Equal(t, "https://h3-gw.internal.test/minimax/h3/text-to-video", partialURL)
	// Non-minimax-h3-beeftv models with stale action="video_edit" must fail closed
	for _, badModel := range []string{ratio_setting.FalH3BaseModel, ratio_setting.FalH3MaxModel, ""} {
		badInfo := &relaycommon.RelayInfo{
			OriginModelName: badModel,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: taskActionVideoEdit},
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: badModel, ChannelBaseUrl: "https://queue.fal.run"},
		}
		badAdaptor := &TaskAdaptor{baseURL: "https://queue.fal.run"}
		_, err := badAdaptor.BuildRequestURL(badInfo)
		require.Error(t, err, "model %q must reject action=video_edit", badModel)
	}
	// Official fal.ai host must still be rejected for minimax-h3-beeftv with action="video_edit"
	officialHostAdaptor := &TaskAdaptor{baseURL: "https://queue.fal.run"}
	officialHostInfo := testH3VideoEditInfo()
	officialHostInfo.Action = taskActionVideoEdit
	_, err = officialHostAdaptor.BuildRequestURL(officialHostInfo)
	require.Error(t, err)
	// In-memory non-edit plan stays authoritative even if info.Action was stale
	inMemNonEdit := &TaskAdaptor{
		baseURL: "https://h3-gw.internal.test",
		plan:    &submitPlan{ModelName: ratio_setting.FalH3BeefTVModel, Endpoint: "minimax/h3"},
	}
	staleInfo := testH3VideoEditInfo()
	staleInfo.Action = taskActionVideoEdit
	inMemURL, err := inMemNonEdit.BuildRequestURL(staleInfo)
	require.NoError(t, err)
	require.Equal(t, "https://h3-gw.internal.test/minimax/h3/text-to-video", inMemURL)

	reqBodyReader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	rawBytes, err := io.ReadAll(reqBodyReader)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(rawBytes, &wire))
	require.Equal(t, "https://8.8.8.8/table.mp4", wire["video_url"])
	require.Equal(t, "把桌上的蓝色茶壶去掉", wire["prompt"])
	require.Equal(t, "inpaint", wire["operation"])

	// 2. Desktop Canvas shape: metadata.operation + content + default seconds="5"
	// Even if caller passes duration=1 on a 12.5s video, billing MUST use the probed 12.5s (no 15x undercharge)
	probeDuration = 12.5
	wCanvas := httptest.NewRecorder()
	cCanvas, _ := gin.CreateTestContext(wCanvas)
	bodyCanvas := `{"model":"minimax-h3-beeftv","prompt":"把蓝茶壶换成金色花瓶","seconds":"1","resolution":"1080p","metadata":{"operation":"replace_element"},"content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://8.8.8.8/long.mp4"}}]}`
	cCanvas.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(bodyCanvas))
	cCanvas.Request.Header.Set("Content-Type", "application/json")

	aCanvas := &TaskAdaptor{baseURL: "https://h3-gw.internal.test", apiKey: "secret"}
	infoCanvas := testH3VideoEditInfo()
	taskErrCanvas := aCanvas.ValidateRequestAndSetAction(cCanvas, infoCanvas)
	require.Nil(t, taskErrCanvas)
	require.Equal(t, taskActionVideoEdit, infoCanvas.Action)
	require.NotNil(t, aCanvas.plan.VideoEdit)
	require.InDelta(t, 12.5, aCanvas.plan.Duration, 1e-6)
	require.InDelta(t, 12.5*0.30, aCanvas.plan.Cost, 1e-6)

	// 3. Adaptive duration (-1) with explicit edit params + edit_box validation
	probeDuration = 5.17
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	body2 := `{"model":"minimax-h3-beeftv","prompt":"把蓝茶壶换成金色花瓶","duration":-1,"resolution":"480p","operation":"replace_element","video_url":"https://8.8.8.8/table.mp4","edit_mode":"look","target_query":"dark blue teapot","edit_box":[0.1,0.2,0.5,0.6],"target_rgb":[0.88,0.72,0.22],"preserve_audio":true}`
	c2.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body2))
	c2.Request.Header.Set("Content-Type", "application/json")

	a2 := &TaskAdaptor{baseURL: "https://h3-gw.internal.test", apiKey: "secret"}
	taskErr2 := a2.ValidateRequestAndSetAction(c2, testH3VideoEditInfo())
	require.Nil(t, taskErr2)
	require.NotNil(t, a2.plan.VideoEdit)
	require.InDelta(t, 5.17, a2.plan.Duration, 1e-6)
	require.Equal(t, "look", a2.plan.VideoEdit.EditMode)
	require.Equal(t, "dark blue teapot", a2.plan.VideoEdit.TargetQuery)
	require.Equal(t, []float64{0.88, 0.72, 0.22}, a2.plan.VideoEdit.TargetRGB)

	// 4. Reject invalid inputs: non-video data URI, reversed edit_box, generate_audio=false, duration=0, conflicting ops, source >15.75s
	badPayloads := []string{
		`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","video_url":"data:image/png;base64,iVBORw0KGgo="}`,
		`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","video_url":"data:audio/mp3;base64,AAAA"}`,
		`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","video_url":"https://8.8.8.8/table.mp4","edit_box":[0.7,0.2,0.5,0.6]}`,
		`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","video_url":"https://8.8.8.8/table.mp4","generate_audio":false}`,
		`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","video_url":"https://8.8.8.8/table.mp4","duration":0}`,
		`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","metadata":{"videoEditOperation":"replace_element"},"video_url":"https://8.8.8.8/table.mp4"}`,
	}
	for _, bp := range badPayloads {
		wb := httptest.NewRecorder()
		cb, _ := gin.CreateTestContext(wb)
		cb.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(bp))
		cb.Request.Header.Set("Content-Type", "application/json")
		ab := &TaskAdaptor{baseURL: "https://h3-gw.internal.test", apiKey: "secret"}
		require.NotNil(t, ab.ValidateRequestAndSetAction(cb, testH3VideoEditInfo()), "expected rejection for %s", bp)
	}

	// Source video > 15.75s must be rejected even if explicit duration=5 is sent
	probeDuration = 20.0
	wLong := httptest.NewRecorder()
	cLong, _ := gin.CreateTestContext(wLong)
	cLong.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"minimax-h3-beeftv","prompt":"edit","duration":5,"operation":"inpaint","video_url":"https://8.8.8.8/too_long.mp4"}`))
	cLong.Request.Header.Set("Content-Type", "application/json")
	aLong := &TaskAdaptor{baseURL: "https://h3-gw.internal.test", apiKey: "secret"}
	require.NotNil(t, aLong.ValidateRequestAndSetAction(cLong, testH3VideoEditInfo()))

	// 5. Upstream source unavailable maps to HTTP 503
	videoEditProbeFunc = func(_ context.Context, _ string, _ int64) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{}, fmt.Errorf("upstream timeout: %w", service.ErrUpscaleSourceUnavailable)
	}
	w503 := httptest.NewRecorder()
	c503, _ := gin.CreateTestContext(w503)
	c503.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"minimax-h3-beeftv","prompt":"edit","operation":"inpaint","video_url":"https://8.8.8.8/table.mp4"}`))
	c503.Request.Header.Set("Content-Type", "application/json")
	a503 := &TaskAdaptor{baseURL: "https://h3-gw.internal.test", apiKey: "secret"}
	err503 := a503.ValidateRequestAndSetAction(c503, testH3VideoEditInfo())
	require.NotNil(t, err503)
	require.Equal(t, http.StatusServiceUnavailable, err503.StatusCode)

	// 6. Commercial minimax-h3 must still reject inpaint/replace_element (including with content)
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	body3 := `{"model":"minimax-h3","prompt":"remove cup","duration":5,"operation":"inpaint","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://8.8.8.8/table.mp4"}}]}`
	c3.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body3))
	c3.Request.Header.Set("Content-Type", "application/json")
	info3 := &relaycommon.RelayInfo{
		UsingGroup:      "企业",
		OriginModelName: ratio_setting.FalH3BaseModel,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: ratio_setting.FalH3BaseModel,
			ChannelType:       constant.ChannelTypeFal,
			ChannelBaseUrl:    "https://queue.fal.run",
		},
	}
	a3 := &TaskAdaptor{baseURL: "https://queue.fal.run", apiKey: "secret"}
	taskErr3 := a3.ValidateRequestAndSetAction(c3, info3)
	require.NotNil(t, taskErr3)

	// 7. Verify FetchTaskWithContext & cancelFalQueueRequest route to /minimax/h3/requests/{id}/(status|cancel)
	var seenPaths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/status") {
			_, _ = w.Write([]byte(`{"request_id":"ed_abc123","status":"IN_PROGRESS"}`))
			return
		}
		_, _ = w.Write([]byte(`{"request_id":"ed_abc123","status":"CANCELLED"}`))
	}))
	defer ts.Close()
	service.InitHttpClient()
	fetchAdaptor := &TaskAdaptor{baseURL: ts.URL, apiKey: "secret"}
	resp, err := fetchAdaptor.FetchTaskWithContext(context.Background(), ts.URL, "secret", map[string]any{
		"task_id": "ed_abc123",
		"model":   ratio_setting.FalH3BeefTVModel,
	}, "")
	require.NoError(t, err)
	_ = resp.Body.Close()
	cancelled, _, _, err := cancelFalQueueRequest(context.Background(), ts.Client(), ts.URL+"/minimax/h3/requests/ed_abc123", "secret", "ed_abc123")
	require.NoError(t, err)
	require.True(t, cancelled)
	require.Equal(t, []string{
		"GET /minimax/h3/requests/ed_abc123/status",
		"PUT /minimax/h3/requests/ed_abc123/cancel",
	}, seenPaths)
}
