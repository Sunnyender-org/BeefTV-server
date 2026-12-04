package fal

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestVideoDepthSmallValidationRoutingBillingAndPolling(t *testing.T) {
	require.Contains(t, (&TaskAdaptor{}).GetModelList(), ratio_setting.VideoDepthSmallBeefTV)

	prevProbe := videoDepthProbeFunc
	t.Cleanup(func() { videoDepthProbeFunc = prevProbe })

	probeCalls := 0
	videoDepthProbeFunc = func(_ context.Context, source string) (service.ReferenceVideoMetadata, error) {
		probeCalls++
		return service.ReferenceVideoMetadata{
			Width:           1280,
			Height:          720,
			DurationSeconds: 10.0,
			FrameRate:       30.0,
		}, nil
	}

	// 1. Official fal.ai / fal.run base URLs must be rejected.
	for _, official := range []string{"https://queue.fal.run", "https://fal.ai"} {
		c, info := requestContext(`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","video_url":"https://media.example.com/in.mp4"}`)
		info.ChannelType = constant.ChannelTypeFal
		info.ChannelBaseUrl = official
		info.OriginModelName, info.UpstreamModelName = ratio_setting.VideoDepthSmallBeefTV, ratio_setting.VideoDepthSmallBeefTV
		a := &TaskAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr, official)
		require.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
	}

	// 2. Valid self-hosted submission caches probe across repeated ValidateRequestAndSetAction calls,
	//    routes to /depth-anything/video-depth-anything-small (no /text-to-video suffix),
	//    and builds customer-reconcilable selfhosted_fixed_cny billing receipt.
	c, info := requestContext(`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","video_url":"https://media.example.com/in.mp4"}`)
	info.ChannelType = constant.ChannelTypeFal
	info.ChannelBaseUrl = "https://h3.internal.example"
	info.OriginModelName, info.UpstreamModelName = ratio_setting.VideoDepthSmallBeefTV, ratio_setting.VideoDepthSmallBeefTV
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, 1, probeCalls)
	require.Equal(t, "depth_capture", info.Action)

	uri, err := a.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://h3.internal.example/depth-anything/video-depth-anything-small", uri)

	// Deferred dispatch builds URL on a fresh TaskAdaptor with a.plan == nil.
	fresh := &TaskAdaptor{}
	fresh.Init(info)
	deferredURI, err := fresh.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://h3.internal.example/depth-anything/video-depth-anything-small", deferredURI)

	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	rawBody, err := io.ReadAll(reader)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, common.Unmarshal(rawBody, &body))
	require.Equal(t, "https://media.example.com/in.mp4", body["video_url"])
	require.Equal(t, 10.0, body["duration_seconds"])
	require.Equal(t, ratio_setting.VideoDepthSmallBeefTV, body["model"])

	ratios := a.EstimateBilling(c, info)
	require.InDelta(t, 0.20, ratios["billable_units"], 1e-9)
	rawSB, exists := c.Get("video_second_billing")
	require.True(t, exists)
	sb, ok := rawSB.(map[string]any)
	require.True(t, ok)
	require.Equal(t, service.SelfHostedUpscaleBillingMode, sb["billing_mode"])
	require.Equal(t, "video", sb["media_type"])
	require.NotContains(t, sb, "resolution")

	settledTask := &model.Task{
		Status: model.TaskStatusSuccess,
		Quota:  common.QuotaFromFloat(0.20 * common.QuotaPerUnit),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				VideoSecondBilling: sb,
			},
		},
	}
	pub := model.PublicTaskVideoSecondBilling(settledTask)
	require.NotNil(t, pub)
	require.Equal(t, "video_seconds", pub["billing_mode"])
	require.NotContains(t, pub, "resolution")
	require.InDelta(t, 10.0, pub["output_seconds"], 1e-9)
	require.InDelta(t, 0.02, pub["output_price_cny"], 1e-9)
	require.InDelta(t, 0.20, pub["settled_amount_cny"], 1e-9)

	// 3. Minimum charge floor ¥0.01 for very short videos reconciles cleanly and records minimum_charge_cny.
	videoDepthProbeFunc = func(_ context.Context, _ string) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{Width: 640, Height: 360, DurationSeconds: 0.2}, nil
	}
	cShort, infoShort := requestContext(`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","content":[{"type":"video_url","role":"source","video_url":{"url":"https://media.example.com/short.mp4"}}]}`)
	infoShort.ChannelType = constant.ChannelTypeFal
	infoShort.ChannelBaseUrl = "https://h3.internal.example"
	infoShort.OriginModelName, infoShort.UpstreamModelName = ratio_setting.VideoDepthSmallBeefTV, ratio_setting.VideoDepthSmallBeefTV
	aShort := &TaskAdaptor{}
	aShort.Init(infoShort)
	require.Nil(t, aShort.ValidateRequestAndSetAction(cShort, infoShort))
	require.InDelta(t, 0.01, aShort.EstimateBilling(cShort, infoShort)["billable_units"], 1e-9)
	shortRawSB, _ := cShort.Get("video_second_billing")
	shortPub := model.PublicTaskVideoSecondBilling(&model.Task{
		Status: model.TaskStatusSuccess,
		Quota:  common.QuotaFromFloat(0.01 * common.QuotaPerUnit),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				VideoSecondBilling: shortRawSB.(map[string]any),
			},
		},
	})
	require.NotNil(t, shortPub)
	require.InDelta(t, 0.01, shortPub["minimum_charge_cny"], 1e-9)
	require.InDelta(t, 0.01, shortPub["settled_amount_cny"], 1e-9)

	// 4. Reject invalid requests: non-empty prompt, extra options, >60s duration, non-HTTPS URL.
	for _, badBody := range []string{
		`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","prompt":"hello","video_url":"https://media.example.com/a.mp4"}`,
		`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","resolution":"1080p","video_url":"https://media.example.com/a.mp4"}`,
		`{"model":"video-depth-anything-small-beeftv","operation":"text_to_video","video_url":"https://media.example.com/a.mp4"}`,
		`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","video_url":"http://127.0.0.1/a.mp4"}`,
		`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture"}`,
	} {
		cBad, infoBad := requestContext(badBody)
		infoBad.ChannelType = constant.ChannelTypeFal
		infoBad.ChannelBaseUrl = "https://h3.internal.example"
		infoBad.OriginModelName, infoBad.UpstreamModelName = ratio_setting.VideoDepthSmallBeefTV, ratio_setting.VideoDepthSmallBeefTV
		aBad := &TaskAdaptor{}
		aBad.Init(infoBad)
		require.NotNil(t, aBad.ValidateRequestAndSetAction(cBad, infoBad), badBody)
	}

	videoDepthProbeFunc = func(_ context.Context, _ string) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{Width: 1280, Height: 720, DurationSeconds: 65.0}, nil
	}
	cLong, infoLong := requestContext(`{"model":"video-depth-anything-small-beeftv","operation":"depth_capture","video_url":"https://media.example.com/long.mp4"}`)
	infoLong.ChannelType = constant.ChannelTypeFal
	infoLong.ChannelBaseUrl = "https://h3.internal.example"
	infoLong.OriginModelName, infoLong.UpstreamModelName = ratio_setting.VideoDepthSmallBeefTV, ratio_setting.VideoDepthSmallBeefTV
	aLong := &TaskAdaptor{}
	aLong.Init(infoLong)
	require.NotNil(t, aLong.ValidateRequestAndSetAction(cLong, infoLong))

	// 5. Polling & result parsing against /depth-anything/video-depth-anything-small/requests/<id>.
	service.InitHttpClient()
	var seenPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/depth-anything/video-depth-anything-small/requests/vd_test123/status":
			_, _ = w.Write([]byte(`{"request_id":"vd_test123","status":"COMPLETED"}`))
		case "/depth-anything/video-depth-anything-small/requests/vd_test123":
			_, _ = w.Write([]byte(`{"request_id":"vd_test123","status":"COMPLETED","video":{"url":"https://media.example.com/depth/vd_test123.mp4","content_type":"video/mp4"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	resp, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), server.URL, "secret", map[string]any{
		"task_id":      "vd_test123",
		"model":        ratio_setting.VideoDepthSmallBeefTV,
		"origin_model": ratio_setting.VideoDepthSmallBeefTV,
	}, "")
	require.NoError(t, err)
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	parsed, err := (&TaskAdaptor{}).ParseTaskResult(payload)
	require.NoError(t, err)
	require.Equal(t, string(model.TaskStatusSuccess), parsed.Status)
	require.Equal(t, "https://media.example.com/depth/vd_test123.mp4", parsed.Url)
	require.Equal(t, []string{
		"/depth-anything/video-depth-anything-small/requests/vd_test123/status",
		"/depth-anything/video-depth-anything-small/requests/vd_test123",
	}, seenPaths)

	// Guard against accidentally routing poll to official fal.run.
	_, err = (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), "https://queue.fal.run", "secret", map[string]any{
		"task_id":      "vd_test123",
		"model":        ratio_setting.VideoDepthSmallBeefTV,
		"origin_model": ratio_setting.VideoDepthSmallBeefTV,
	}, "")
	require.Error(t, err)
	_ = relaycommon.RelayInfo{}
}
