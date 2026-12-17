package klingv4

import (
	"bytes"
	"context"
	"encoding/json"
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

func setupKlingV4VideoCatalog(t *testing.T) {
	t.Helper()
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })

	v4 := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
	v4.ID = ratio_setting.KlingV4Model
	v4.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"4k":    {Output: 3.5, Input: 2.1, HDR: 0.5},
		},
	}

	flash := ratio_setting.KlingV4FlashTemplate()
	flash.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p": {Output: 0.6, Input: 0.4},
		},
	}

	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		v4.ID:    v4,
		flash.ID: flash,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func makeKlingVideoContext(t *testing.T, modelName, bodyJSON string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(bodyJSON))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		OriginModelName: modelName,
		UsingGroup:      "workbuddy",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ApiKey:            "api-key-kling-test",
			ChannelBaseUrl:    "https://api-beijing.klingai.com",
			UpstreamModelName: modelName,
		},
	}
	return c, info
}

func TestKlingV4TextToVideo4KHDRAndBilling(t *testing.T) {
	setupKlingV4VideoCatalog(t)
	c, info := makeKlingVideoContext(t, "kling-4.0", `{
		"model": "kling-4.0",
		"prompt": "雨夜木廊灯笼摇曳，镜头平稳推近",
		"resolution": "4K",
		"aspect_ratio": "16:9",
		"duration": 5,
		"dynamic_range": "hdr",
		"watermark": true
	}`)

	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	taskErr := adaptor.ValidateRequestAndSetAction(c, info)
	require.Nil(t, taskErr)

	reqURL, err := adaptor.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/text-to-video/kling-4.0", reqURL)

	reader, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	rawBody, err := io.ReadAll(reader)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rawBody, &body))
	require.Equal(t, "雨夜木廊灯笼摇曳，镜头平稳推近", body["prompt"])
	settings := body["settings"].(map[string]any)
	require.Equal(t, "4k", settings["resolution"])
	require.Equal(t, "hdr", settings["dynamic_range"])
	require.Equal(t, "16:9", settings["aspect_ratio"])
	require.Equal(t, float64(5), settings["duration"])
	wm := body["options"].(map[string]any)["watermark_info"].(map[string]any)
	require.Equal(t, true, wm["enabled"])

	// 5s * (3.5 + 0.5) = ¥20.0
	ratios := adaptor.EstimateBilling(c, info)
	require.InDelta(t, 20.0, ratios["billable_units"], 1e-9)
	sb, exists := c.Get("video_second_billing")
	require.True(t, exists)
	sbMap := sb.(map[string]any)
	require.Equal(t, "kling_v4_seconds", sbMap["billing_mode"])
	require.Equal(t, "hdr", sbMap["dynamic_range"])
	require.InDelta(t, 0.5, sbMap["hdr_price_cny"], 1e-9)
}

func TestKlingV4OmniVideoOrderingAndVideoInputPricing(t *testing.T) {
	setupKlingV4VideoCatalog(t)
	origLoader := klingLoadVideoMetadata
	t.Cleanup(func() { klingLoadVideoMetadata = origLoader })
	klingLoadVideoMetadata = func(_ context.Context, rawURL string) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{DurationSeconds: 11.4, SizeBytes: 12_000_000}, nil
	}

	c, info := makeKlingVideoContext(t, "kling-4.0", `{
		"model": "kling-4.0",
		"prompt": "从 @first_frame_1 经 @middle_frame_1 到 @last_frame_1，结合 @image_1 和 @video_1",
		"resolution": "1080p",
		"duration": 5,
		"dynamic_range": "hdr",
		"audio": "original",
		"content": [
			{"type": "image_url", "role": "last_frame", "image_url": {"url": "https://assets.example.com/last.png"}},
			{"type": "image_url", "role": "reference_image", "image_url": {"url": "https://assets.example.com/ref.png"}},
			{"type": "image_url", "role": "middle_frame", "image_url": {"url": "https://assets.example.com/mid.png"}},
			{"type": "image_url", "role": "first_frame", "image_url": {"url": "https://assets.example.com/first.png"}},
			{"type": "video_url", "role": "reference_video", "video_url": {"url": "https://assets.example.com/ref.mp4"}}
		]
	}`)

	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

	reqURL, err := adaptor.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/omni-video/kling-4.0", reqURL)

	reader, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	rawBody, err := io.ReadAll(reader)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rawBody, &body))
	contents := body["contents"].([]any)
	require.Len(t, contents, 6)
	require.Equal(t, "prompt", contents[0].(map[string]any)["type"])
	require.Equal(t, "first_frame", contents[1].(map[string]any)["type"])
	require.Equal(t, "first_frame_1", contents[1].(map[string]any)["id"])
	require.Equal(t, "middle_frame", contents[2].(map[string]any)["type"])
	require.Equal(t, "middle_frame_1", contents[2].(map[string]any)["id"])
	require.Equal(t, "refer_image", contents[3].(map[string]any)["type"])
	require.Equal(t, "image_1", contents[3].(map[string]any)["id"])
	require.Equal(t, "last_frame", contents[4].(map[string]any)["type"])
	require.Equal(t, "last_frame_1", contents[4].(map[string]any)["id"])
	require.Equal(t, "feature_video", contents[5].(map[string]any)["type"])
	require.Equal(t, "video_1", contents[5].(map[string]any)["id"])

	// Probed 11.4s -> ceil 12s; max(5*2, 12+5) = 17s * 0.9 + 5s * 0.3 HDR = 15.3 + 1.5 = ¥16.8
	ratios := adaptor.EstimateBilling(c, info)
	require.InDelta(t, 16.8, ratios["billable_units"], 1e-9)
}

func TestKlingV4ValidationGuards(t *testing.T) {
	setupKlingV4VideoCatalog(t)
	cases := []struct {
		name  string
		model string
		body  string
		want  string
	}{
		{
			name:  "flash rejects 1080p",
			model: "kling-4.0-flash",
			body:  `{"model":"kling-4.0-flash","prompt":"test","resolution":"1080p","duration":5}`,
			want:  "720p",
		},
		{
			name:  "flash rejects last_frame",
			model: "kling-4.0-flash",
			body:  `{"model":"kling-4.0-flash","prompt":"test","duration":5,"content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://a.example/end.png"}}]}`,
			want:  "last_frame",
		},
		{
			name:  "flash rejects middle_frame",
			model: "kling-4.0-flash",
			body:  `{"model":"kling-4.0-flash","prompt":"test","duration":5,"content":[{"type":"image_url","role":"middle_frame","image_url":{"url":"https://a.example/mid.png"}}]}`,
			want:  "middle_frame",
		},
		{
			name:  "flash rejects duration 21",
			model: "kling-4.0-flash",
			body:  `{"model":"kling-4.0-flash","prompt":"test","duration":21}`,
			want:  "between 3 and 20",
		},
		{
			name:  "flash rejects hdr",
			model: "kling-4.0-flash",
			body:  `{"model":"kling-4.0-flash","prompt":"test","duration":5,"dynamic_range":"hdr"}`,
			want:  "HDR",
		},
		{
			name:  "kling-4.0 rejects hdr on 720p",
			model: "kling-4.0",
			body:  `{"model":"kling-4.0","prompt":"test","resolution":"720p","duration":5,"dynamic_range":"hdr"}`,
			want:  "1080p or 4k",
		},
		{
			name:  "audio original requires video",
			model: "kling-4.0",
			body:  `{"model":"kling-4.0","prompt":"test","duration":5,"audio":"original"}`,
			want:  "audio=original",
		},
		{
			name:  "rejects raw reference audio",
			model: "kling-4.0",
			body:  `{"model":"kling-4.0","prompt":"test","duration":5,"content":[{"type":"audio_url","audio_url":{"url":"https://a.example/a.mp3"}}]}`,
			want:  "reference audio",
		},
		{
			name:  "kling-4.0 rejects duration 31",
			model: "kling-4.0",
			body:  `{"model":"kling-4.0","prompt":"test","duration":31}`,
			want:  "between 3 and 30",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, info := makeKlingVideoContext(t, tc.model, tc.body)
			adaptor := &TaskAdaptor{}
			adaptor.Init(info)
			taskErr := adaptor.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			require.Contains(t, strings.ToLower(taskErr.Message), strings.ToLower(tc.want))
		})
	}
}

func TestKlingV4DoResponseConcurrency1303AndPollParsing(t *testing.T) {
	setupKlingV4VideoCatalog(t)
	c, info := makeKlingVideoContext(t, "kling-4.0", `{"model":"kling-4.0","prompt":"test","duration":5}`)
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)

	// Code 1303 -> HTTP 429 and marks submission rejected for safe failover.
	resp1303 := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"code":1303,"message":"parallel task over resource pack limit"}`)),
	}
	taskID, _, taskErr := adaptor.DoResponse(c, resp1303, info)
	require.Empty(t, taskID)
	require.NotNil(t, taskErr)
	require.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
	require.True(t, c.GetBool("video_submission_rejected"))

	// Poll parsing: succeeded with usage durations
	parsed, err := adaptor.ParseTaskResult([]byte(`{
		"code": 0,
		"message": "SUCCEED",
		"data": [{
			"id": "873276101234",
			"status": "succeeded",
			"outputs": [{"type": "video", "id": "v1", "url": "https://v4-fdl.kechuangai.com/out.mp4", "duration": "5.0"}],
			"usage": {"output_duration": "5", "input_duration": 10}
		}]
	}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, parsed.Status)
	require.Equal(t, "https://v4-fdl.kechuangai.com/out.mp4", parsed.Url)
	require.NotNil(t, parsed.BillableOutputSeconds)
	require.InDelta(t, 5.0, *parsed.BillableOutputSeconds, 1e-9)
	require.NotNil(t, parsed.BillableInputSeconds)
	require.InDelta(t, 10.0, *parsed.BillableInputSeconds, 1e-9)

	// Poll parsing: failed with nested error.message
	failed, err := adaptor.ParseTaskResult([]byte(`{
		"code": 0,
		"message": "SUCCEED",
		"data": [{
			"id": "873276101234",
			"status": "failed",
			"error": {"code": "SAFETY", "message": "blocked by content safety"}
		}]
	}`))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusFailure, failed.Status)
	require.Equal(t, "blocked by content safety", failed.Reason)

	// FetchTaskWithContext rejects mismatched task ID
	service.InitHttpClient()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/tasks", r.URL.Path)
		require.Equal(t, "Bearer api-key-kling-test", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":[{"id":"wrong-id","status":"processing"}]}`))
	}))
	defer srv.Close()

	_, err = adaptor.FetchTaskWithContext(context.Background(), srv.URL, "api-key-kling-test", map[string]any{"task_id": "expected-id"}, "")
	require.ErrorContains(t, err, "identity mismatch")
}

func TestKlingV4StatelessDeferredBuildRequestURLAndOutputDurationFallback(t *testing.T) {
	// Fresh adaptor (a.plan == nil) simulating deferred/batch video dispatch
	adaptor := &TaskAdaptor{}
	t2vInfo := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingV4VideoModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ChannelBaseUrl:    "https://api-beijing.klingai.com",
			UpstreamModelName: constant.KlingV4VideoModel,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionText2Video},
	}
	adaptor.Init(t2vInfo)
	gotURL, err := adaptor.BuildRequestURL(t2vInfo)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/text-to-video/kling-4.0", gotURL)

	omniInfo := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingV4FlashVideoModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ChannelBaseUrl:    "https://api-beijing.klingai.com",
			UpstreamModelName: constant.KlingV4FlashVideoModel,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionReferenceGenerate},
	}
	adaptor.Init(omniInfo)
	gotURL, err = adaptor.BuildRequestURL(omniInfo)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/omni-video/kling-4.0-flash", gotURL)

	// ParseTaskResult falls back to outputs[].duration when usage is omitted
	parsed, err := adaptor.ParseTaskResult([]byte(`{
		"code": 0,
		"message": "SUCCEED",
		"data": [{
			"id": "873276109999",
			"status": "succeeded",
			"outputs": [{"type": "video", "id": "v1", "url": "https://v4-fdl.kechuangai.com/out.mp4", "duration": "7.5"}]
		}]
	}`))
	require.NoError(t, err)
	require.NotNil(t, parsed.BillableOutputSeconds)
	require.InDelta(t, 7.5, *parsed.BillableOutputSeconds, 1e-9)

	// Stateless deferred BuildRequestURL maps pure I2V actions to /image-to-video/{model}
	i2vInfo := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingV4VideoModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ChannelBaseUrl:    "https://api-beijing.klingai.com",
			UpstreamModelName: constant.KlingV4VideoModel,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionFirstTailGenerate},
	}
	adaptor.Init(i2vInfo)
	gotURL, err = adaptor.BuildRequestURL(i2vInfo)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/image-to-video/kling-4.0", gotURL)
}

func TestKlingV4OfficialI2VRoutingElementsVoicesAndErrorCodes(t *testing.T) {
	setupKlingV4VideoCatalog(t)

	// 1. Pure keyframe I2V on kling-4.0 (with multiple middle_frames, adaptive ratio) -> /image-to-video/kling-4.0
	cI2V, infoI2V := makeKlingVideoContext(t, "kling-4.0", `{
		"model": "kling-4.0",
		"prompt": "从 @first_frame_1 经 @middle_frame_1 和 @middle_frame_2 到 @last_frame_1",
		"resolution": "1080p",
		"duration": 6,
		"content": [
			{"type": "image_url", "role": "first_frame", "image_url": {"url": "https://a.example/f1.png"}},
			{"type": "image_url", "role": "middle_frame", "image_url": {"url": "https://a.example/m1.png"}},
			{"type": "image_url", "role": "middle_frame", "image_url": {"url": "https://a.example/m2.png"}},
			{"type": "image_url", "role": "last_frame", "image_url": {"url": "https://a.example/l1.png"}}
		]
	}`)
	aI2V := &TaskAdaptor{}
	aI2V.Init(infoI2V)
	require.Nil(t, aI2V.ValidateRequestAndSetAction(cI2V, infoI2V))
	require.Equal(t, constant.TaskActionFirstTailGenerate, infoI2V.Action)
	uI2V, err := aI2V.BuildRequestURL(infoI2V)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/image-to-video/kling-4.0", uI2V)
	rI2V, err := aI2V.BuildRequestBody(cI2V, infoI2V)
	require.NoError(t, err)
	var bI2V map[string]any
	require.NoError(t, json.NewDecoder(rI2V).Decode(&bI2V))
	i2vSettings := bI2V["settings"].(map[string]any)
	_, hasRatio := i2vSettings["aspect_ratio"]
	_, hasAudio := i2vSettings["audio"]
	require.False(t, hasRatio)
	require.False(t, hasAudio)
	require.Len(t, bI2V["contents"].([]any), 5)

	// 2. Pure first_frame on kling-4.0-flash -> /image-to-video/kling-4.0-flash without id on first_frame
	cFlashI2V, infoFlashI2V := makeKlingVideoContext(t, "kling-4.0-flash", `{
		"model": "kling-4.0-flash",
		"prompt": "镜头推进",
		"duration": 5,
		"first_frame": "https://a.example/f1.png"
	}`)
	aFlash := &TaskAdaptor{}
	aFlash.Init(infoFlashI2V)
	require.Nil(t, aFlash.ValidateRequestAndSetAction(cFlashI2V, infoFlashI2V))
	require.Equal(t, constant.TaskActionImage2Video, infoFlashI2V.Action)
	uFlash, err := aFlash.BuildRequestURL(infoFlashI2V)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/image-to-video/kling-4.0-flash", uFlash)
	rFlash, err := aFlash.BuildRequestBody(cFlashI2V, infoFlashI2V)
	require.NoError(t, err)
	var bFlash map[string]any
	require.NoError(t, json.NewDecoder(rFlash).Decode(&bFlash))
	flashFirst := bFlash["contents"].([]any)[1].(map[string]any)
	_, hasFlashID := flashFirst["id"]
	require.False(t, hasFlashID)

	// 3. Keyframe with explicit non-adaptive aspect_ratio -> /omni-video/kling-4.0 & TaskActionReferenceGenerate
	cRatio, infoRatio := makeKlingVideoContext(t, "kling-4.0", `{
		"model": "kling-4.0",
		"prompt": "竖屏转场",
		"aspect_ratio": "9:16",
		"duration": 5,
		"first_frame": "https://a.example/f1.png"
	}`)
	aRatio := &TaskAdaptor{}
	aRatio.Init(infoRatio)
	require.Nil(t, aRatio.ValidateRequestAndSetAction(cRatio, infoRatio))
	require.Equal(t, constant.TaskActionReferenceGenerate, infoRatio.Action)
	uRatio, err := aRatio.BuildRequestURL(infoRatio)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/omni-video/kling-4.0", uRatio)

	// 4. Elements + Voices on kling-4.0 -> /omni-video/kling-4.0
	cEV, infoEV := makeKlingVideoContext(t, "kling-4.0", `{
		"model": "kling-4.0",
		"prompt": "让 @hero 用 @voice_1 说出开场白",
		"duration": 5,
		"elements": [{"element_id": "88001", "id": "hero"}],
		"voices": [{"voice_id": "v99001"}]
	}`)
	aEV := &TaskAdaptor{}
	aEV.Init(infoEV)
	require.Nil(t, aEV.ValidateRequestAndSetAction(cEV, infoEV))
	uEV, err := aEV.BuildRequestURL(infoEV)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/omni-video/kling-4.0", uEV)
	rEV, err := aEV.BuildRequestBody(cEV, infoEV)
	require.NoError(t, err)
	rawEV, _ := io.ReadAll(rEV)
	require.Contains(t, string(rawEV), `"type":"element","element_id":"88001","id":"hero"`)
	require.Contains(t, string(rawEV), `"type":"voice","voice_id":"v99001","id":"voice_1"`)
	// Element reservation covers worst-case 8s video-character input: max(5*2, 8+5) * 0.90 = ¥11.70,
	// while billing snapshot keeps input_video_seconds=0 so multi-image elements settle at ¥7.50.
	evRatios := aEV.EstimateBilling(cEV, infoEV)
	require.InDelta(t, 11.70, evRatios["billable_units"], 1e-9)
	evSB, _ := cEV.Get("video_second_billing")
	require.Equal(t, 0.0, evSB.(map[string]any)["input_video_seconds"])

	// 5. Validation guards for elements & voices
	cFlashVoice, infoFlashVoice := makeKlingVideoContext(t, "kling-4.0-flash", `{"model":"kling-4.0-flash","prompt":"hi","duration":5,"voices":[{"voice_id":"v1"}]}`)
	aFV := &TaskAdaptor{}
	aFV.Init(infoFlashVoice)
	require.NotNil(t, aFV.ValidateRequestAndSetAction(cFlashVoice, infoFlashVoice))

	origLoader := klingLoadVideoMetadata
	t.Cleanup(func() { klingLoadVideoMetadata = origLoader })
	klingLoadVideoMetadata = func(_ context.Context, rawURL string) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{DurationSeconds: 5, SizeBytes: 1_000_000}, nil
	}
	cOrigVoice, infoOrigVoice := makeKlingVideoContext(t, "kling-4.0", `{"model":"kling-4.0","prompt":"hi","duration":5,"audio":"original","video_url":"https://a.example/v.mp4","voices":[{"voice_id":"v1"}]}`)
	aOV := &TaskAdaptor{}
	aOV.Init(infoOrigVoice)
	errOV := aOV.ValidateRequestAndSetAction(cOrigVoice, infoOrigVoice)
	require.NotNil(t, errOV)
	require.Contains(t, errOV.Message, "voice")

	// 6. Official DoResponse error codes: 1302/1100/1101/1102/1304 -> 429 + rejected; 500/503/504/5000/5001/5002 -> 502 + NOT rejected
	for _, code := range []int{1100, 1101, 1102, 1302, 1303, 1304} {
		cErr, infoErr := makeKlingVideoContext(t, "kling-4.0", `{"model":"kling-4.0","prompt":"hi","duration":5}`)
		aErr := &TaskAdaptor{}
		aErr.Init(infoErr)
		resp := &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Body:       io.NopCloser(strings.NewReader(`{"code":` + string(mustMarshal(code)) + `,"message":"limit"}`)),
		}
		_, _, tErr := aErr.DoResponse(cErr, resp, infoErr)
		require.NotNil(t, tErr)
		require.Equal(t, http.StatusTooManyRequests, tErr.StatusCode)
		require.True(t, cErr.GetBool("video_submission_rejected"), "code=%d should mark rejected", code)
	}
	for _, tc := range []struct {
		httpStatus int
		body       string
	}{
		{http.StatusInternalServerError, `{"code":5000,"message":"internal"}`},
		{http.StatusServiceUnavailable, `{"code":5001,"message":"maintenance"}`},
		{http.StatusGatewayTimeout, `{"code":5002,"message":"timeout"}`},
		{http.StatusOK, `{"code":5002,"message":"timeout"}`},
		{http.StatusRequestTimeout, `{"code":0,"message":"timeout"}`},
	} {
		cErr, infoErr := makeKlingVideoContext(t, "kling-4.0", `{"model":"kling-4.0","prompt":"hi","duration":5}`)
		aErr := &TaskAdaptor{}
		aErr.Init(infoErr)
		resp := &http.Response{
			StatusCode: tc.httpStatus,
			Body:       io.NopCloser(strings.NewReader(tc.body)),
		}
		_, _, tErr := aErr.DoResponse(cErr, resp, infoErr)
		require.NotNil(t, tErr)
		require.Equal(t, http.StatusBadGateway, tErr.StatusCode)
		require.False(t, cErr.GetBool("video_submission_rejected"), "status=%d body=%s must NOT mark rejected", tc.httpStatus, tc.body)
	}
}

func TestKlingV4ElementReservationWorstCaseCeiling(t *testing.T) {
	setupKlingV4VideoCatalog(t)
	gin.SetMode(gin.TestMode)

	// 1. 3s output + 1 element (0 ref video, 1080p inRate=0.90) -> worst-case 8s video element: max(6, 11)*0.90 = 9.90
	c1, info1 := makeKlingVideoContext(t, "kling-4.0", `{
		"model": "kling-4.0",
		"prompt": "让 @hero 出场",
		"resolution": "1080p",
		"duration": 3,
		"elements": [{"element_id": "1001", "id": "hero"}]
	}`)
	a1 := &TaskAdaptor{}
	a1.Init(info1)
	require.Nil(t, a1.ValidateRequestAndSetAction(c1, info1))
	est1 := a1.EstimateBilling(c1, info1)
	require.InDelta(t, 9.90, est1["billable_units"], 1e-9)
	sb1 := c1.MustGet("video_second_billing").(map[string]any)
	require.InDelta(t, 0.0, sb1["input_video_seconds"], 1e-9)

	// 2. 3s output + 3s reference video + 1 element -> worst-case 3+8=11s input: max(6, 14)*0.90 = 12.60
	a2 := &TaskAdaptor{
		plan: &SubmitPlan{
			PublicModel:       Model,
			Resolution:        "1080p",
			DynamicRange:      "sdr",
			Duration:          3,
			Elements:          []ElementInput{{ElementID: "1001", ID: "hero"}},
			InputVideoSeconds: 3.0,
			OutputRateCNY:     1.5,
			VideoInputRateCNY: 0.9,
			Cost:              5.40,
		},
	}
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	est2 := a2.EstimateBilling(c2, nil)
	require.InDelta(t, 12.60, est2["billable_units"], 1e-9)
	sb2 := c2.MustGet("video_second_billing").(map[string]any)
	require.InDelta(t, 3.0, sb2["input_video_seconds"], 1e-9)

	// 3. 5s output + 7 elements on Flash (720p inRate=0.40) -> capped at 20s total input: max(10, 25)*0.40 = 10.00
	a3 := &TaskAdaptor{
		plan: &SubmitPlan{
			PublicModel:       FlashModel,
			IsFlash:           true,
			Resolution:        "720p",
			DynamicRange:      "sdr",
			Duration:          5,
			Elements:          make([]ElementInput, 7),
			InputVideoSeconds: 0,
			OutputRateCNY:     0.6,
			VideoInputRateCNY: 0.4,
			Cost:              3.0,
		},
	}
	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	est3 := a3.EstimateBilling(c3, nil)
	require.InDelta(t, 10.0, est3["billable_units"], 1e-9)
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestKlingV4DirectDefaultResolutionAndErrorExcludeVODOnlyResolutions(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })

	// Put VOD-only resolutions ("2k" for 4.0, "1080p" for 4.0-flash) FIRST in catalog.
	v4 := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
	v4.ID = Model
	v4.Resolutions = []string{"2k", "1080p", "720p", "4k"}
	v4.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"2k":    {Output: 1.8},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"720p":  {Output: 1.0, Input: 0.6},
			"4k":    {Output: 3.5, Input: 2.1, HDR: 0.5},
		},
	}
	flash := ratio_setting.KlingV4FlashTemplate()
	flash.ID = FlashModel
	flash.Resolutions = []string{"1080p", "720p"}
	flash.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"1080p": {Output: 0.9},
			"720p":  {Output: 0.6, Input: 0.4},
		},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{Model: v4, FlashModel: flash})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	// Direct 4.0 caller omitting resolution picks "1080p" (first Direct-valid resolution), NOT "2k".
	c1, info1 := makeKlingVideoContext(t, Model, `{"model":"kling-4.0","prompt":"ocean waves","duration":5}`)
	a1 := &TaskAdaptor{}
	a1.Init(info1)
	require.Nil(t, a1.ValidateRequestAndSetAction(c1, info1))
	require.Equal(t, "1080p", a1.plan.Resolution)

	// Direct 4.0 caller explicitly requesting "2k" gets an error listing only Direct resolutions (no "2k").
	c2, info2 := makeKlingVideoContext(t, Model, `{"model":"kling-4.0","prompt":"ocean waves","resolution":"2k","duration":5}`)
	a2 := &TaskAdaptor{}
	a2.Init(info2)
	taskErr := a2.ValidateRequestAndSetAction(c2, info2)
	require.NotNil(t, taskErr)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Contains(t, taskErr.Message, "supported: 1080p, 720p, 4k")

	// Direct 4.0-flash caller omitting resolution picks "720p", NOT "1080p".
	c3, info3 := makeKlingVideoContext(t, FlashModel, `{"model":"kling-4.0-flash","prompt":"ocean waves","duration":5}`)
	a3 := &TaskAdaptor{}
	a3.Init(info3)
	require.Nil(t, a3.ValidateRequestAndSetAction(c3, info3))
	require.Equal(t, "720p", a3.plan.Resolution)
}

func TestKlingV45PreviewT2VI2VDraftToVideoAndValidation(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })

	v45 := ratio_setting.KlingV45PreviewTemplate()
	v45.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.27},
			"1080p": {Output: 1.08},
		},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{Model45Preview: v45})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	// 1. T2V 480p draft with prompt_mode and 45s duration -> /text-to-video/kling-4.5-preview
	c1, info1 := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"prompt": "雨夜长镜头推进，霓虹灯映照水面",
		"draft": true,
		"aspect_ratio": "16:9",
		"duration": 45,
		"prompt_mode": "director"
	}`)
	a1 := &TaskAdaptor{}
	a1.Init(info1)
	require.Nil(t, a1.ValidateRequestAndSetAction(c1, info1))
	require.Equal(t, constant.TaskActionText2Video, info1.Action)
	u1, err := a1.BuildRequestURL(info1)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/text-to-video/kling-4.5-preview", u1)
	body1R, err := a1.BuildRequestBody(c1, info1)
	require.NoError(t, err)
	var body1 map[string]any
	require.NoError(t, json.NewDecoder(body1R).Decode(&body1))
	s1 := body1["settings"].(map[string]any)
	require.Equal(t, "480p", s1["resolution"])
	require.Equal(t, float64(45), s1["duration"])
	require.Equal(t, "director", s1["prompt_mode"])
	est1 := a1.EstimateBilling(c1, info1)
	require.InDelta(t, 45*0.27, est1["billable_units"], 1e-9)

	// 2. Smart duration (-1) omits settings.duration and reserves 45s
	cSmart, infoSmart := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"prompt": "生成一段15秒的古风长镜头",
		"resolution": "480p",
		"duration": -1
	}`)
	aSmart := &TaskAdaptor{}
	aSmart.Init(infoSmart)
	require.Nil(t, aSmart.ValidateRequestAndSetAction(cSmart, infoSmart))
	bodySmartR, err := aSmart.BuildRequestBody(cSmart, infoSmart)
	require.NoError(t, err)
	var bodySmart map[string]any
	require.NoError(t, json.NewDecoder(bodySmartR).Decode(&bodySmart))
	sSmart := bodySmart["settings"].(map[string]any)
	_, hasDur := sSmart["duration"]
	require.False(t, hasDur)
	require.Equal(t, "16:9", sSmart["aspect_ratio"])
	estSmart := aSmart.EstimateBilling(cSmart, infoSmart)
	require.InDelta(t, 45*0.27, estSmart["billable_units"], 1e-9)
	sbSmart := cSmart.MustGet("video_second_billing").(map[string]any)
	require.Equal(t, true, sbSmart["smart_duration"])

	// 2b. Explicit aspect_ratio="adaptive" on Direct 4.5-preview T2V is preserved
	cAdaptive, infoAdaptive := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"prompt": "广角云海",
		"resolution": "1080p",
		"aspect_ratio": "adaptive",
		"duration": 5
	}`)
	aAdaptive := &TaskAdaptor{}
	aAdaptive.Init(infoAdaptive)
	require.Nil(t, aAdaptive.ValidateRequestAndSetAction(cAdaptive, infoAdaptive))
	bodyAdaptiveR, err := aAdaptive.BuildRequestBody(cAdaptive, infoAdaptive)
	require.NoError(t, err)
	var bodyAdaptive map[string]any
	require.NoError(t, json.NewDecoder(bodyAdaptiveR).Decode(&bodyAdaptive))
	require.Equal(t, "adaptive", bodyAdaptive["settings"].(map[string]any)["aspect_ratio"])

	// 3. I2V first+last frame (even when aspect_ratio="16:9" is sent) -> /image-to-video/kling-4.5-preview
	c2, info2 := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"operation": "image_to_video",
		"prompt": "从 @first_frame_1 平滑过渡到 @last_frame_1",
		"aspect_ratio": "16:9",
		"resolution": "1080p",
		"duration": 10,
		"content": [
			{"type": "image_url", "role": "first_frame", "image_url": {"url": "https://a.example/f1.png"}},
			{"type": "image_url", "role": "last_frame", "image_url": {"url": "https://a.example/l1.png"}}
		]
	}`)
	a2 := &TaskAdaptor{}
	a2.Init(info2)
	require.Nil(t, a2.ValidateRequestAndSetAction(c2, info2))
	require.Equal(t, constant.TaskActionFirstTailGenerate, info2.Action)
	u2, err := a2.BuildRequestURL(info2)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/image-to-video/kling-4.5-preview", u2)
	body2R, err := a2.BuildRequestBody(c2, info2)
	require.NoError(t, err)
	var body2 map[string]any
	require.NoError(t, json.NewDecoder(body2R).Decode(&body2))
	require.Len(t, body2["contents"].([]any), 3)
	_, i2vHasRatio := body2["settings"].(map[string]any)["aspect_ratio"]
	require.False(t, i2vHasRatio)

	// 4. Draft-to-video (draft_to_final) -> /draft-to-video/kling-4.5-preview + stateless BuildRequestURL
	c3, info3 := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"operation": "draft_to_final",
		"draft_task_id": "task_public_draft_1",
		"prompt": "copied display prompt from desktop node",
		"audio": true,
		"resolution": "1080p"
	}`)
	c3.Set("resolved_draft_task_id", "959936926239691806")
	c3.Set("draft_origin_duration_seconds", 12)
	a3 := &TaskAdaptor{}
	a3.Init(info3)
	require.Nil(t, a3.ValidateRequestAndSetAction(c3, info3))
	require.Equal(t, constant.TaskActionGenerate, info3.Action)
	u3, err := a3.BuildRequestURL(info3)
	require.NoError(t, err)
	require.Equal(t, "https://api-beijing.klingai.com/draft-to-video/kling-4.5-preview", u3)
	// Stateless deferred BuildRequestURL with nil plan must produce the same path
	a3Stateless := &TaskAdaptor{}
	a3Stateless.Init(info3)
	u3Stateless, err := a3Stateless.BuildRequestURL(info3)
	require.NoError(t, err)
	require.Equal(t, u3, u3Stateless)
	body3R, err := a3.BuildRequestBody(c3, info3)
	require.NoError(t, err)
	var body3 map[string]any
	require.NoError(t, json.NewDecoder(body3R).Decode(&body3))
	require.Equal(t, "959936926239691806", body3["draft_id"])
	require.NotContains(t, body3, "prompt")
	require.Equal(t, "1080p", body3["settings"].(map[string]any)["resolution"])
	est3 := a3.EstimateBilling(c3, info3)
	require.InDelta(t, 12*1.08, est3["billable_units"], 1e-9)

	// 4b. Unverified raw draft_task_id (without ResolveOriginTask setting resolved_draft_task_id) MUST fail closed
	cUnverified, infoUnverified := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"operation": "draft_to_final",
		"draft_task_id": "959936926239691806",
		"resolution": "1080p"
	}`)
	aUnverified := &TaskAdaptor{}
	aUnverified.Init(infoUnverified)
	errUnverified := aUnverified.ValidateRequestAndSetAction(cUnverified, infoUnverified)
	require.NotNil(t, errUnverified)
	require.Contains(t, errUnverified.Message, "verified draft_task_id")

	// 4c. Remix action is rejected even if a body carries draft_task_id
	cRemix, infoRemix := makeKlingVideoContext(t, Model45Preview, `{
		"model": "kling-4.5-preview",
		"draft_task_id": "959936926239691806",
		"resolution": "1080p"
	}`)
	infoRemix.Action = constant.TaskActionRemix
	aRemix := &TaskAdaptor{}
	aRemix.Init(infoRemix)
	require.NotNil(t, aRemix.ValidateRequestAndSetAction(cRemix, infoRemix))

	// 4d. ConvertToOpenAIVideo serializes completed & failed tasks without 501
	successBytes, err := a3.ConvertToOpenAIVideo(&model.Task{
		TaskID:    "task_k45_ok",
		Status:    model.TaskStatusSuccess,
		Progress:  "100%",
		CreatedAt: 1700000000,
		UpdatedAt: 1700000060,
		Properties: model.Properties{
			OriginModelName: Model45Preview,
		},
	})
	require.NoError(t, err)
	var successResp map[string]any
	require.NoError(t, json.Unmarshal(successBytes, &successResp))
	require.Equal(t, "task_k45_ok", successResp["id"])
	require.Equal(t, Model45Preview, successResp["model"])
	require.Equal(t, "completed", successResp["status"])
	require.NotEmpty(t, successResp["metadata"].(map[string]any)["url"])

	// 5. Reject invalid 4.5 Preview inputs
	invalidBodies := []string{
		`{"model":"kling-4.5-preview","prompt":"hi","draft":true,"resolution":"1080p"}`,
		`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"959936926239691806","resolution":"480p"}`,
		`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"959936926239691806","duration":10}`,
		`{"model":"kling-4.5-preview","operation":"text_to_video","draft_task_id":"959936926239691806","prompt":"conflict"}`,
		`{"model":"kling-4.5-preview","prompt":"hi","duration":46}`,
		`{"model":"kling-4.5-preview","prompt":"hi","resolution":"720p"}`,
		`{"model":"kling-4.5-preview","prompt":"hi","dynamic_range":"hdr"}`,
		`{"model":"kling-4.5-preview","prompt":"hi","content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://a.example/l.png"}}]}`,
		`{"model":"kling-4.5-preview","prompt":"hi","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://a.example/f.png"}},{"type":"image_url","role":"middle_frame","image_url":{"url":"https://a.example/m.png"}}]}`,
		`{"model":"kling-4.5-preview","prompt":"hi","elements":[{"element_id":"1001"}]}`,
		`{"model":"kling-4.5-preview","prompt":"hi","voices":[{"voice_id":"v1"}]}`,
		`{"model":"kling-4.5-preview","operation":"image_to_video","prompt":"missing image"}`,
	}
	for _, b := range invalidBodies {
		cBad, infoBad := makeKlingVideoContext(t, Model45Preview, b)
		aBad := &TaskAdaptor{}
		aBad.Init(infoBad)
		require.NotNil(t, aBad.ValidateRequestAndSetAction(cBad, infoBad), "expected validation error for: %s", b)
	}
}
