package vod

import (
	"bytes"
	"context"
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

func setupVODKlingCatalog(t *testing.T) {
	t.Helper()
	prev := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prev)) })

	v4 := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
	v4.ID = constant.KlingV4VideoModel
	v4.Resolutions = []string{"1080p", "720p", "2k", "4k"}
	v4.Seconds = &ratio_setting.VideoSeconds{Min: 3, Max: 30, Default: 5, Auto: true}
	v4.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 1.0, Input: 0.6},
			"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
			"2k":    {Output: 1.8},
			"4k":    {Output: 3.0, Input: 2.1, HDR: 0.5},
		},
	}

	flash := ratio_setting.KlingV4FlashTemplate()
	flash.ID = constant.KlingV4FlashVideoModel
	flash.Resolutions = []string{"720p", "1080p", "2k", "4k"}
	flash.Seconds = &ratio_setting.VideoSeconds{Min: 3, Max: 30, Default: 5, Auto: true}
	flash.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"720p":  {Output: 0.6, Input: 0.4},
			"1080p": {Output: 0.9},
			"2k":    {Output: 1.08},
			"4k":    {Output: 1.296},
		},
	}

	v45 := ratio_setting.KlingV45PreviewTemplate()
	v45.Pricing = ratio_setting.VideoPricing{
		Mode: "kling_v4_seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.30},
			"1080p": {Output: 1.20},
		},
	}

	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		v4.ID:    v4,
		flash.ID: flash,
		v45.ID:   v45,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func vodKlingContext(t *testing.T, originModel, body, mappedUpstream string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if mappedUpstream != "" {
		c.Set("model_mapping", `{"`+originModel+`":"`+mappedUpstream+`"}`)
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: originModel,
		UsingGroup:      "企业",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_kling_001"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiKey:            "vod|1500044236|test-id|test-secret",
			ChannelBaseUrl:    BaseURL,
			UpstreamModelName: mappedUpstream,
		},
	}
	return c, info
}

func TestVODKling40T2VAndOptionsWireBillingAndSessionRefresh(t *testing.T) {
	setupVODKlingCatalog(t)
	service.InitHttpClient()

	t.Run("kling-4.0 T2V pre-mapping validation, wire JSON, 2K, always-Enabled AudioGeneration, and SubAppId/Session refresh", func(t *testing.T) {
		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{
			"model": "kling-4.0",
			"prompt": "雨夜木廊灯笼摇曳，镜头平稳向前推近",
			"duration": 3,
			"resolution": "2k",
			"aspect_ratio": "9:16",
			"generate_audio": true
		}`, "")
		// Pre-mapping phase: UpstreamModelName empty, resolved from model_mapping.
		c.Set("model_mapping", `{"kling-4.0":"vod/Kling/4.0"}`)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionText2Video, info.Action)

		ratios := a.EstimateBilling(c, info)
		require.InDelta(t, 5.4, ratios["billable_units"], 1e-9) // 3s * 1.8 CNY/s
		sb, ok := c.Get("video_second_billing")
		require.True(t, ok)
		sbMap := sb.(map[string]any)
		require.Equal(t, "kling_v4_seconds", sbMap["billing_mode"])
		require.Equal(t, "2k", sbMap["resolution"])
		require.Equal(t, "sdr", sbMap["dynamic_range"])
		require.Equal(t, 3.0, sbMap["output_seconds"])
		require.InDelta(t, 1.8, sbMap["output_price_cny"], 1e-9)
		require.NotContains(t, sbMap, "smart_duration")

		info.UpstreamModelName = Kling40UpstreamModel
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.Equal(t, float64(1500044236), wire["SubAppId"])
		require.Equal(t, "Kling", wire["ModelName"])
		require.Equal(t, "4.0", wire["ModelVersion"])
		require.Equal(t, "雨夜木廊灯笼摇曳，镜头平稳向前推近", wire["Prompt"])
		require.Equal(t, "task_vod_kling_001", wire["SessionId"])
		require.NotContains(t, wire, "FileInfos")

		out := wire["OutputConfig"].(map[string]any)
		require.Equal(t, "Temporary", out["StorageMode"])
		require.Equal(t, float64(3), out["Duration"])
		require.Equal(t, "2K", out["Resolution"])
		require.Equal(t, "9:16", out["AspectRatio"])
		require.Equal(t, "Enabled", out["AudioGeneration"])
		require.NotContains(t, out, "LogoAdd")

		// prepareMaterials refreshes SessionId + SubAppId on sibling credential failover and strips callback_url.
		wire["callback_url"] = "https://internal.example/cb"
		frozen, err := common.Marshal(wire)
		require.NoError(t, err)
		siblingInfo := *info
		siblingInfo.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_kling_sibling_2"}
		siblingInfo.ChannelMeta = &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiKey:            "vod|1500099999|sibling-id|sibling-secret",
			ChannelBaseUrl:    BaseURL,
			UpstreamModelName: Kling40UpstreamModel,
		}
		a.Init(&siblingInfo)
		refreshedReader, err := a.prepareMaterials(c, &siblingInfo, bytes.NewReader(frozen))
		require.NoError(t, err)
		var refreshed map[string]any
		require.NoError(t, common.DecodeJson(refreshedReader, &refreshed))
		require.Equal(t, float64(1500099999), refreshed["SubAppId"])
		require.Equal(t, "task_vod_kling_sibling_2", refreshed["SessionId"])
		require.NotContains(t, refreshed, "callback_url")
	})

	t.Run("smart duration -1 reserves 30s conservatively and sends Duration=-1 with default 16:9 and AudioGeneration Enabled", func(t *testing.T) {
		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{
			"model": "kling-4.0",
			"duration": -1,
			"resolution": "4k",
			"content": [{"type": "text", "text": "日出时分云海翻涌"}]
		}`, Kling40UpstreamModel)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		ratios := a.EstimateBilling(c, info)
		require.InDelta(t, 90.0, ratios["billable_units"], 1e-9) // 30s * 3.0 CNY/s
		sb := c.MustGet("video_second_billing").(map[string]any)
		require.Equal(t, true, sb["smart_duration"])

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.Equal(t, "日出时分云海翻涌", wire["Prompt"])
		out := wire["OutputConfig"].(map[string]any)
		require.Equal(t, float64(-1), out["Duration"])
		require.Equal(t, "4K", out["Resolution"])
		require.Equal(t, "16:9", out["AspectRatio"])
		require.Equal(t, "Enabled", out["AudioGeneration"])
	})

	t.Run("kling-4.0-flash supports 720P/1080P/2K/4K, adaptive/16:9, AudioGeneration and optional LogoAdd", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			res         string
			wantRes     string
			watermark   string
			wantLogoAdd string
			hasLogoAdd  bool
			rate        float64
		}{
			{"720p default no watermark", "720p", "720P", "", "", false, 0.6},
			{"1080p watermark true", "1080p", "1080P", `,"watermark":true`, "Enabled", true, 0.9},
			{"2k watermark false", "2k", "2K", `,"watermark":false`, "Disabled", true, 1.08},
			{"4k no watermark", "4k", "4K", "", "", false, 1.296},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := `{"model":"kling-4.0-flash","prompt":"海浪拍岸","duration":5,"resolution":"` + tc.res + `","aspect_ratio":"16:9"` + tc.watermark + `}`
				c, info := vodKlingContext(t, constant.KlingV4FlashVideoModel, body, Kling40FlashUpstreamModel)
				a := &TaskAdaptor{}
				a.Init(info)
				require.Nil(t, a.ValidateRequestAndSetAction(c, info))
				ratios := a.EstimateBilling(c, info)
				require.InDelta(t, 5.0*tc.rate, ratios["billable_units"], 1e-9)

				reader, err := a.BuildRequestBody(c, info)
				require.NoError(t, err)
				var wire map[string]any
				require.NoError(t, common.DecodeJson(reader, &wire))
				require.Equal(t, "Kling", wire["ModelName"])
				require.Equal(t, "4.0-flash", wire["ModelVersion"])
				out := wire["OutputConfig"].(map[string]any)
				require.Equal(t, "Temporary", out["StorageMode"])
				require.Equal(t, tc.wantRes, out["Resolution"])
				require.Equal(t, "Enabled", out["AudioGeneration"])
				if tc.hasLogoAdd {
					require.Equal(t, tc.wantLogoAdd, out["LogoAdd"])
				} else {
					require.NotContains(t, out, "LogoAdd")
				}
			})
		}
	})
}

func TestVODKling40KeyframesOrderingAndActions(t *testing.T) {
	setupVODKlingCatalog(t)
	service.InitHttpClient()

	t.Run("FirstFrame I2V via direct field", func(t *testing.T) {
		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{
			"model": "kling-4.0",
			"prompt": "人物微笑转头",
			"image": "https://cdn.example.com/first.png",
			"duration": 5,
			"resolution": "1080p",
			"aspect_ratio": "adaptive"
		}`, Kling40UpstreamModel)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionImage2Video, info.Action)
		require.Equal(t, []string{"image"}, info.ReferenceMediaKinds)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		files := wire["FileInfos"].([]any)
		require.Len(t, files, 1)
		f0 := files[0].(map[string]any)
		require.Equal(t, "Url", f0["Type"])
		require.Equal(t, "Image", f0["Category"])
		require.Equal(t, "https://cdn.example.com/first.png", f0["Url"])
		require.Equal(t, "FirstFrame", f0["Usage"])
		require.NotContains(t, f0, "ReferenceType")

		out := wire["OutputConfig"].(map[string]any)
		require.Equal(t, "adaptive", out["AspectRatio"])
		require.Equal(t, "1080P", out["Resolution"])
	})

	t.Run("FirstFrame + MiddleFrames + LastFrame normalized to strict VOD order and allows empty prompt", func(t *testing.T) {
		// Intentionally scramble input order (last_frame, middle_frame, first_frame, middle_image)
		// to verify strict VOD ordering: FirstFrame -> middle_image(s) -> LastFrame.
		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{
			"model": "kling-4.0",
			"operation": "image_to_video",
			"duration": 8,
			"resolution": "720p",
			"content": [
				{"type": "image_url", "role": "last_frame", "image_url": {"url": "https://cdn.example.com/last.png"}},
				{"type": "image_url", "role": "middle_frame", "image_url": {"url": "https://cdn.example.com/mid1.png"}},
				{"type": "image_url", "role": "first_frame", "image_url": {"url": "https://cdn.example.com/first.png"}},
				{"type": "image_url", "role": "middle_image", "image_url": {"url": "https://cdn.example.com/mid2.png"}}
			]
		}`, Kling40UpstreamModel)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionFirstTailGenerate, info.Action)
		require.Equal(t, []string{"image", "image", "image", "image"}, info.ReferenceMediaKinds)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.NotContains(t, wire, "Prompt")
		files := wire["FileInfos"].([]any)
		require.Len(t, files, 4)

		want := []struct {
			url     string
			usage   string
			refType string
		}{
			{"https://cdn.example.com/first.png", "FirstFrame", ""},
			{"https://cdn.example.com/mid1.png", "Reference", "middle_image"},
			{"https://cdn.example.com/mid2.png", "Reference", "middle_image"},
			{"https://cdn.example.com/last.png", "LastFrame", ""},
		}
		for i, w := range want {
			f := files[i].(map[string]any)
			require.Equal(t, "Url", f["Type"])
			require.Equal(t, "Image", f["Category"])
			require.Equal(t, w.url, f["Url"])
			require.Equal(t, w.usage, f["Usage"])
			if w.refType != "" {
				require.Equal(t, w.refType, f["ReferenceType"])
			} else {
				require.NotContains(t, f, "ReferenceType")
			}
		}
		out := wire["OutputConfig"].(map[string]any)
		// When AspectRatio is omitted on I2V, VOD does not force 16:9.
		require.NotContains(t, out, "AspectRatio")
	})

	t.Run("kling-4.0-flash supports FirstFrame + LastFrame", func(t *testing.T) {
		c, info := vodKlingContext(t, constant.KlingV4FlashVideoModel, `{
			"model": "kling-4.0-flash",
			"operation": "image_to_video",
			"prompt": "丝滑转场",
			"duration": 6,
			"resolution": "1080p",
			"content": [
				{"type": "image_url", "role": "first_frame", "image_url": {"url": "https://cdn.example.com/a.png"}},
				{"type": "image_url", "role": "last_frame", "image_url": {"url": "https://cdn.example.com/b.png"}}
			]
		}`, Kling40FlashUpstreamModel)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionFirstTailGenerate, info.Action)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.Equal(t, "4.0-flash", wire["ModelVersion"])
		files := wire["FileInfos"].([]any)
		require.Len(t, files, 2)
		require.Equal(t, "FirstFrame", files[0].(map[string]any)["Usage"])
		require.Equal(t, "LastFrame", files[1].(map[string]any)["Usage"])
	})
}

func TestVODKling40AndFlashRejections(t *testing.T) {
	setupVODKlingCatalog(t)

	for _, tc := range []struct {
		name     string
		model    string
		upstream string
		body     string
		wantErr  string
	}{
		{
			name:     "unmapped kling-4.0 rejected on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: "",
			body:     `{"model":"kling-4.0","prompt":"cat"}`,
			wantErr:  "explicit vod/Kling/4.0",
		},
		{
			name:     "cross-tier mapping kling-4.0 to 4.0-flash rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat"}`,
			wantErr:  "does not match public model",
		},
		{
			name:     "cross-tier mapping kling-4.0-flash to 4.0 rejected",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0-flash","prompt":"cat"}`,
			wantErr:  "does not match public model",
		},
		{
			name:     "kling-4.0 rejects HDR on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","resolution":"4k","dynamic_range":"hdr"}`,
			wantErr:  "HDR output is only supported on direct Kling 4.0",
		},
		{
			name:     "kling-4.0 rejects watermark true on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","watermark":true}`,
			wantErr:  "watermark=true",
		},
		{
			name:     "kling-4.0 rejects reference_to_video on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","operation":"reference_to_video","prompt":"cat","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cdn.example.com/ref.png"}}]}`,
			wantErr:  "only supports text_to_video and image_to_video",
		},
		{
			name:     "kling-4.0 rejects refer_image on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://cdn.example.com/ref.png"}}]}`,
			wantErr:  "only supports keyframe images",
		},
		{
			name:     "kling-4.0 rejects video references on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://cdn.example.com/ref.mp4"}}]}`,
			wantErr:  "does not support video references",
		},
		{
			name:     "kling-4.0 rejects elements on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","elements":[{"element_id":"1001"}]}`,
			wantErr:  "does not support element references",
		},
		{
			name:     "kling-4.0 rejects voices on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","voices":[{"voice_id":"v1"}]}`,
			wantErr:  "does not support voice references",
		},
		{
			name:     "kling-4.0 rejects audio original on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","audio":"original"}`,
			wantErr:  "does not support audio=original",
		},
		{
			name:     "kling-4.0 rejects generate_audio=false on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","generate_audio":false}`,
			wantErr:  "generate_audio=false is not supported",
		},
		{
			name:     "kling-4.0 rejects audio=false on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","audio":false}`,
			wantErr:  "audio=false is not supported",
		},
		{
			name:     "kling-4.0 rejects audio=off on VOD",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","audio":"off"}`,
			wantErr:  "audio must be native or original",
		},
		{
			name:     "kling-4.0-flash rejects generate_audio=false on VOD",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0-flash","prompt":"cat","generate_audio":false}`,
			wantErr:  "generate_audio=false is not supported",
		},
		{
			name:     "kling-4.0 rejects duration 2 (live VOD min is 3)",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","duration":2}`,
			wantErr:  "between 3 and 30",
		},
		{
			name:     "kling-4.0 rejects duration 31",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","duration":31}`,
			wantErr:  "between 3 and 30",
		},
		{
			name:     "kling-4.0 rejects empty prompt without images",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","duration":5}`,
			wantErr:  "prompt is required",
		},
		{
			name:     "kling-4.0-flash rejects middle_frame",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0-flash","prompt":"cat","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a.png"}},{"type":"image_url","role":"middle_frame","image_url":{"url":"https://cdn.example.com/m.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://cdn.example.com/b.png"}}]}`,
			wantErr:  "does not support middle_frame",
		},
		{
			name:     "kling-4.0-flash rejects middle_image role alias",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0-flash","prompt":"cat","content":[{"type":"image_url","role":"middle_image","image_url":{"url":"https://cdn.example.com/m.png"}}]}`,
			wantErr:  "does not support middle_frame",
		},
		{
			name:     "kling-4.0-flash rejects video edit operation",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0-flash","operation":"inpaint","prompt":"cat","base_video_url":"https://cdn.example.com/v.mp4"}`,
			wantErr:  "only supports text_to_video and image_to_video",
		},
		{
			name:     "kling-4.0-flash rejects HDR",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0-flash","prompt":"cat","resolution":"1080p","dynamic_range":"hdr"}`,
			wantErr:  "HDR output is only supported on direct Kling 4.0",
		},
		{
			name:     "kling-4.0-flash rejects last_frame without first_frame",
			model:    constant.KlingV4FlashVideoModel,
			upstream: Kling40FlashUpstreamModel,
			body:     `{"model":"kling-4.0-flash","prompt":"cat","content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://cdn.example.com/end.png"}}]}`,
			wantErr:  "requires first_frame when last_frame is provided",
		},
		{
			name:     "uppercase DATA: prefix rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"DATA:IMAGE/PNG;BASE64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}`,
			wantErr:  "lowercase",
		},
		{
			name:     "invalid inline data:image/png base64 payload fails fast",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"data:image/png;base64,bm90LWEtcmVhbC1wbmc="}`,
			wantErr:  "image",
		},
		{
			name:     "HTTPS URL with userinfo rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"https://user:pass@cdn.example.com/a.png"}`,
			wantErr:  "valid HTTPS URL",
		},
		{
			name:     "HTTPS URL with fragment rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"https://cdn.example.com/a.png#frag"}`,
			wantErr:  "valid HTTPS URL",
		},
		{
			name:     "loopback 127.0.0.1 URL rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"https://127.0.0.1/a.png"}`,
			wantErr:  "public HTTPS URL",
		},
		{
			name:     "link-local metadata 169.254.169.254 URL rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"https://169.254.169.254/latest/meta-data"}`,
			wantErr:  "public HTTPS URL",
		},
		{
			name:     "localhost URL rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"https://localhost/a.png"}`,
			wantErr:  "public HTTPS URL",
		},
		{
			name:     "CGNAT 100.64.0.1 URL rejected",
			model:    constant.KlingV4VideoModel,
			upstream: Kling40UpstreamModel,
			body:     `{"model":"kling-4.0","prompt":"cat","image":"https://100.64.0.1/a.png"}`,
			wantErr:  "public HTTPS URL",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := vodKlingContext(t, tc.model, tc.body, tc.upstream)
			a := &TaskAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			require.Contains(t, taskErr.Message, tc.wantErr)
		})
	}

	t.Run("valid inline data image fails fast with 503 when transient reference storage is unconfigured", func(t *testing.T) {
		validPNG := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{"model":"kling-4.0","prompt":"cat","image":"`+validPNG+`"}`, Kling40UpstreamModel)
		a := &TaskAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		if !service.VideoReferenceStorageReady() {
			require.NotNil(t, taskErr)
			require.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
			require.Equal(t, "reference_storage_unavailable", taskErr.Code)
		}
	})
}

func TestVODKling40DoResponseFetchAndParseTaskResult(t *testing.T) {
	setupVODKlingCatalog(t)
	service.InitHttpClient()

	t.Run("DoResponse maps RequestLimitExceeded to 429 upstream_crowded and marks video_submission_rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "CreateAigcVideoTask", r.Header.Get("X-TC-Action"))
			_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"GenerateVideo task reached maximum concurrency"},"RequestId":"req-kling-1"}}`)
		}))
		defer srv.Close()

		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{"model":"kling-4.0","prompt":"cat","duration":3,"resolution":"720p"}`, Kling40UpstreamModel)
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
		require.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
		require.Equal(t, "upstream_crowded", taskErr.Code)
		require.True(t, c.GetBool("video_submission_rejected"))
	})

	t.Run("DoResponse keeps acceptance unknown when TaskId accompanies Error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"Response":{"TaskId":"1500044236-AigcVideoTask-ambig","Error":{"Code":"InternalError","Message":"partial"},"RequestId":"req-kling-2"}}`)
		}))
		defer srv.Close()

		c, info := vodKlingContext(t, constant.KlingV4VideoModel, `{"model":"kling-4.0","prompt":"cat","duration":3,"resolution":"720p"}`, Kling40UpstreamModel)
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
		require.Equal(t, http.StatusBadGateway, taskErr.StatusCode)
		require.False(t, c.GetBool("video_submission_rejected"))
	})

	t.Run("FetchTaskWithContext sends TC3 DescribeTaskDetail with SubAppId and TaskId", func(t *testing.T) {
		var gotAction string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAction = r.Header.Get("X-TC-Action")
			require.NoError(t, common.DecodeJson(r.Body, &gotBody))
			_, _ = io.WriteString(w, `{"Response":{"AigcVideoTask":{"TaskId":"1500044236-AigcVideoTask-poll1","Status":"PROCESSING"}}}`)
		}))
		defer srv.Close()

		a := &TaskAdaptor{}
		resp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "vod|1500044236|poll-id|poll-secret", map[string]any{
			"task_id": "1500044236-AigcVideoTask-poll1",
			"model":   Kling40UpstreamModel,
		}, "")
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, "DescribeTaskDetail", gotAction)
		require.Equal(t, float64(1500044236), gotBody["SubAppId"])
		require.Equal(t, "1500044236-AigcVideoTask-poll1", gotBody["TaskId"])

		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		parsed, err := a.ParseTaskResult(raw)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusInProgress, parsed.Status)
		require.Equal(t, "1500044236-AigcVideoTask-poll1", parsed.TaskID)
	})

	t.Run("ParseTaskResult handles FINISH with OutputSeconds, smart duration fallback, fresh poller, async failure, and guards", func(t *testing.T) {
		// 1. Normal FINISH with last_frame_url skipped and 2K resolution + OutputSeconds=6
		a := &TaskAdaptor{upstream: Kling40UpstreamModel}
		okBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1500044236-AigcVideoTask-ok",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {
						"ModelName": "Kling",
						"ModelVersion": "4.0",
						"OutputConfig": {"Duration": 6, "Resolution": "2K"}
					},
					"Output": {
						"FileInfos": [
							{"FileUrl": "https://store.vod-qcloud.com/last.png", "UsageType": "last_frame_url"},
							{"FileUrl": "https://store.vod-qcloud.com/video.mp4", "MetaData": {"VideoDuration": 6.02}}
						],
						"Usage": {"OutputSeconds": 6, "TotalSeconds": 0}
					}
				}
			}
		}`)
		res, err := a.ParseTaskResult(okBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, res.Status)
		require.Equal(t, "100%", res.Progress)
		require.Equal(t, "https://store.vod-qcloud.com/video.mp4", res.Url)
		require.Equal(t, "2K", res.BillingResolution)
		require.NotNil(t, res.BillableOutputSeconds)
		require.InDelta(t, 6.0, *res.BillableOutputSeconds, 1e-9)
		require.InDelta(t, 6.0, res.BillableSeconds, 1e-9)

		// 2. Smart duration (-1) without Usage.OutputSeconds falls back to rounded MetaData.VideoDuration
		//    and works on a fresh TaskAdaptor{} without a.upstream set.
		fresh := &TaskAdaptor{}
		smartBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1500044236-AigcVideoTask-smart",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {
						"ModelName": "Kling",
						"ModelVersion": "4.0-flash",
						"OutputConfig": {"Duration": -1, "Resolution": "1080P"}
					},
					"Output": {
						"FileInfos": [
							{"FileUrl": "https://store.vod-qcloud.com/smart.mp4", "MetaData": {"VideoDuration": 7.6}}
						],
						"Usage": {}
					}
				}
			}
		}`)
		smartRes, err := fresh.ParseTaskResult(smartBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, smartRes.Status)
		require.Equal(t, "1080P", smartRes.BillingResolution)
		require.NotNil(t, smartRes.BillableOutputSeconds)
		require.InDelta(t, 8.0, *smartRes.BillableOutputSeconds, 1e-9)

		// 2b. Omitted Duration (0) without Usage falls back to MetaData.VideoDuration
		omittedDurBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1500044236-AigcVideoTask-omitdur",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {"ModelName": "Kling", "ModelVersion": "4.0", "OutputConfig": {"Resolution": "1080P"}},
					"Output": {
						"FileInfos": [{"FileUrl": "https://store.vod-qcloud.com/omit.mp4", "MetaData": {"VideoDuration": 4.8}}],
						"Usage": {}
					}
				}
			}
		}`)
		omitRes, err := fresh.ParseTaskResult(omittedDurBody)
		require.NoError(t, err)
		require.NotNil(t, omitRes.BillableOutputSeconds)
		require.InDelta(t, 5.0, *omitRes.BillableOutputSeconds, 1e-9)

		// 3. Async failure
		failBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1500044236-AigcVideoTask-fail",
					"Status": "FINISH",
					"ErrCode": 10001,
					"ErrCodeExt": "FailedOperation.ContentAudit",
					"Message": "content violated safety policy",
					"Input": {"ModelName": "Kling", "ModelVersion": "4.0"}
				}
			}
		}`)
		failRes, err := a.ParseTaskResult(failBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, failRes.Status)
		require.NotEmpty(t, failRes.Reason)

		// 4. Guards: version mismatch, non-HTTPS URL, unpriced resolution, OutputSeconds > cap
		badCases := []struct {
			name string
			raw  string
			want string
		}{
			{
				name: "version mismatch",
				raw:  `{"Response":{"AigcVideoTask":{"TaskId":"t1","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0-flash","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/v.mp4"}],"Usage":{"OutputSeconds":5}}}}}`,
				want: "does not match expected",
			},
			{
				name: "non-HTTPS URL",
				raw:  `{"Response":{"AigcVideoTask":{"TaskId":"t2","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"http://store.vod-qcloud.com/v.mp4"}],"Usage":{"OutputSeconds":5}}}}}`,
				want: "HTTPS",
			},
			{
				name: "unpriced resolution 8K",
				raw:  `{"Response":{"AigcVideoTask":{"TaskId":"t3","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0","OutputConfig":{"Duration":5,"Resolution":"8K"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/v.mp4"}],"Usage":{"OutputSeconds":5}}}}}`,
				want: "unpriced resolution",
			},
			{
				name: "OutputSeconds exceeds requested Duration",
				raw:  `{"Response":{"AigcVideoTask":{"TaskId":"t4","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/v.mp4"}],"Usage":{"OutputSeconds":12}}}}}`,
				want: "exceeds cap",
			},
			{
				name: "TotalSeconds exceeding cap rejected even when OutputSeconds is valid",
				raw:  `{"Response":{"AigcVideoTask":{"TaskId":"t6","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/v.mp4"}],"Usage":{"OutputSeconds":5,"TotalSeconds":12}}}}}`,
				want: "TotalSeconds",
			},
			{
				name: "smart duration -1 missing both Usage and VideoDuration fails closed",
				raw:  `{"Response":{"AigcVideoTask":{"TaskId":"t7","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0","OutputConfig":{"Duration":-1,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/v.mp4"}],"Usage":{}}}}}`,
				want: "missing billable duration",
			},
		}
		for _, bc := range badCases {
			t.Run(bc.name, func(t *testing.T) {
				_, parseErr := a.ParseTaskResult([]byte(bc.raw))
				require.Error(t, parseErr)
				require.Contains(t, parseErr.Error(), bc.want)
			})
		}

		// InputSeconds is an unused procurement field on keyframe-only VOD Kling;
		// non-zero upstream usage must not strand a finished video.
		ignoredInputBody := []byte(`{"Response":{"AigcVideoTask":{"TaskId":"t5-ignored","Status":"FINISH","ErrCode":0,"Input":{"ModelName":"Kling","ModelVersion":"4.0","OutputConfig":{"Duration":5,"Resolution":"720P"}},"Output":{"FileInfos":[{"FileUrl":"https://store.vod-qcloud.com/v.mp4"}],"Usage":{"InputSeconds":3,"OutputSeconds":5,"TotalSeconds":5}}}}}`)
		ignoredRes, err := a.ParseTaskResult(ignoredInputBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, ignoredRes.Status)
		require.Nil(t, ignoredRes.BillableInputSeconds)
		require.NotNil(t, ignoredRes.BillableOutputSeconds)
		require.Equal(t, 5.0, *ignoredRes.BillableOutputSeconds)
		require.Equal(t, 5.0, ignoredRes.BillableSeconds)

		// 5. ConvertToOpenAIVideo projects finished VOD Kling task
		projected, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID:     "task_vod_kling_proj",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Data:       okBody,
			Properties: model.Properties{OriginModelName: constant.KlingV4VideoModel, UpstreamModelName: Kling40UpstreamModel},
		})
		require.NoError(t, err)
		require.Contains(t, string(projected), `"model":"kling-4.0"`)
		require.Contains(t, string(projected), `"url":"https://store.vod-qcloud.com/video.mp4"`)
	})
}

func TestVODKling45Preview(t *testing.T) {
	setupVODKlingCatalog(t)

	t.Run("T2V 480p draft & 1080p up to 45s and parameter guards", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			body      string
			wantRes   string
			wantRatio string
			wantDur   int
			wantErr   string
		}{
			{
				name:      "480p draft 45s adaptive normalizes to 16:9",
				body:      `{"model":"kling-4.5-preview","prompt":"雨夜霓虹街","resolution":"480p","duration":45,"aspect_ratio":"adaptive"}`,
				wantRes:   "480P",
				wantRatio: "16:9",
				wantDur:   45,
			},
			{
				name:      "1080p 10s 9:16 with prompt_mode=director",
				body:      `{"model":"kling-4.5-preview","prompt":"古镇","resolution":"1080p","duration":10,"aspect_ratio":"9:16","prompt_mode":"director"}`,
				wantRes:   "1080P",
				wantRatio: "9:16",
				wantDur:   10,
			},
			{
				name:    "reject smart duration -1 on VOD",
				body:    `{"model":"kling-4.5-preview","prompt":"海浪","resolution":"1080p","duration":-1}`,
				wantErr: "between 3 and 45 seconds",
			},
			{
				name:    "reject watermark=true on VOD",
				body:    `{"model":"kling-4.5-preview","prompt":"海浪","resolution":"1080p","duration":5,"watermark":true}`,
				wantErr: "watermark=true",
			},
			{
				name:    "reject prompt_mode=precision on VOD",
				body:    `{"model":"kling-4.5-preview","prompt":"海浪","resolution":"1080p","duration":5,"prompt_mode":"precision"}`,
				wantErr: "prompt_mode=precision",
			},
			{
				name:    "reject 720p/2k/4k on VOD 4.5-preview",
				body:    `{"model":"kling-4.5-preview","prompt":"海浪","resolution":"720p","duration":5}`,
				wantErr: "unsupported resolution",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a := &TaskAdaptor{key: "vod|1500044236|sid|skey"}
				c, info := vodKlingContext(t, constant.KlingV45PreviewVideoModel, tc.body, Kling45PreviewUpstreamModel)
				taskErr := a.ValidateRequestAndSetAction(c, info)
				if tc.wantErr != "" {
					require.NotNil(t, taskErr)
					require.Contains(t, taskErr.Message, tc.wantErr)
					require.NotContains(t, taskErr.Message, "vod/Kling/")
					return
				}
				require.Nil(t, taskErr)
				reader, err := a.BuildRequestBody(c, info)
				require.NoError(t, err)
				rawBody, err := io.ReadAll(reader)
				require.NoError(t, err)
				var sent map[string]any
				require.NoError(t, common.Unmarshal(rawBody, &sent))
				require.Equal(t, "Kling", sent["ModelName"])
				require.Equal(t, "4.5-preview", sent["ModelVersion"])
				out := sent["OutputConfig"].(map[string]any)
				require.Equal(t, tc.wantRes, out["Resolution"])
				require.Equal(t, tc.wantRatio, out["AspectRatio"])
				require.Equal(t, float64(tc.wantDur), out["Duration"])
				require.Equal(t, "Enabled", out["AudioGeneration"])
				require.Nil(t, out["LogoAdd"])
				require.Nil(t, sent["ExtInfo"])
			})
		}
	})

	t.Run("I2V first_frame + last_frame omits AspectRatio and enforces keyframe limits", func(t *testing.T) {
		a := &TaskAdaptor{key: "vod|1500044236|sid|skey"}
		body := `{"model":"kling-4.5-preview","prompt":"镜头推进","aspect_ratio":"16:9","duration":15,"content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://cdn.example.com/b.png"}}]}`
		c, info := vodKlingContext(t, constant.KlingV45PreviewVideoModel, body, Kling45PreviewUpstreamModel)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionFirstTailGenerate, info.Action)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		rawBody, err := io.ReadAll(reader)
		require.NoError(t, err)
		var sent map[string]any
		require.NoError(t, common.Unmarshal(rawBody, &sent))
		out := sent["OutputConfig"].(map[string]any)
		_, hasAspectRatio := out["AspectRatio"]
		require.False(t, hasAspectRatio, "I2V must omit AspectRatio on VOD Kling 4.5")
		files := sent["FileInfos"].([]any)
		require.Len(t, files, 2)
		require.Equal(t, "FirstFrame", files[0].(map[string]any)["Usage"])
		require.Equal(t, "LastFrame", files[1].(map[string]any)["Usage"])

		for _, bad := range []struct {
			name string
			body string
			want string
		}{
			{
				name: "reject last_frame alone",
				body: `{"model":"kling-4.5-preview","prompt":"t","last_frame":"https://cdn.example.com/b.png"}`,
				want: "requires first_frame",
			},
			{
				name: "reject middle_frame",
				body: `{"model":"kling-4.5-preview","prompt":"t","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a.png"}},{"type":"image_url","role":"middle_frame","image_url":{"url":"https://cdn.example.com/c.png"}}]}`,
				want: "only supports first_frame and optional last_frame",
			},
			{
				name: "reject 3 images",
				body: `{"model":"kling-4.5-preview","prompt":"t","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a.png"}},{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a2.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://cdn.example.com/b.png"}}]}`,
				want: "at most 2 keyframe images",
			},
		} {
			t.Run(bad.name, func(t *testing.T) {
				badA := &TaskAdaptor{key: "vod|1500044236|sid|skey"}
				cBad, infoBad := vodKlingContext(t, constant.KlingV45PreviewVideoModel, bad.body, Kling45PreviewUpstreamModel)
				taskErr := badA.ValidateRequestAndSetAction(cBad, infoBad)
				require.NotNil(t, taskErr)
				require.Contains(t, taskErr.Message, bad.want)
				require.NotContains(t, taskErr.Message, "vod/Kling/")
			})
		}
	})

	t.Run("draft_to_final builds double-escaped ExtInfo and rejects invalid draft params", func(t *testing.T) {
		a := &TaskAdaptor{key: "vod|1500044236|sid|skey"}
		c, info := vodKlingContext(t, constant.KlingV45PreviewVideoModel, `{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_draft_1","resolution":"1080p"}`, Kling45PreviewUpstreamModel)
		c.Set("resolved_draft_task_id", "1500013788-AigcVideoTask-2e4ae72f86db173at")
		c.Set("draft_origin_duration_seconds", 30)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionGenerate, info.Action)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		rawBody, err := io.ReadAll(reader)
		require.NoError(t, err)
		var sent map[string]any
		require.NoError(t, common.Unmarshal(rawBody, &sent))
		require.Equal(t, "Kling", sent["ModelName"])
		require.Equal(t, "4.5-preview", sent["ModelVersion"])
		_, hasPrompt := sent["Prompt"]
		_, hasFiles := sent["FileInfos"]
		require.False(t, hasPrompt)
		require.False(t, hasFiles)

		out := sent["OutputConfig"].(map[string]any)
		require.Equal(t, "Temporary", out["StorageMode"])
		require.Equal(t, "1080P", out["Resolution"])
		_, hasDur := out["Duration"]
		_, hasRatio := out["AspectRatio"]
		_, hasAudio := out["AudioGeneration"]
		require.False(t, hasDur)
		require.False(t, hasRatio)
		require.False(t, hasAudio)

		extStr, ok := sent["ExtInfo"].(string)
		require.True(t, ok)
		var extOuter map[string]string
		require.NoError(t, common.UnmarshalJsonStr(extStr, &extOuter))
		var extInner map[string]any
		require.NoError(t, common.UnmarshalJsonStr(extOuter["AdditionalParameters"], &extInner))
		require.Equal(t, "1500013788-AigcVideoTask-2e4ae72f86db173at", extInner["draft_id"])

		// Reject watermark=true and resolution=480p on draft_to_final
		for _, tc := range []struct {
			body string
			want string
		}{
			{`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_draft_1","resolution":"1080p","watermark":true}`, "watermark=true"},
			{`{"model":"kling-4.5-preview","operation":"draft_to_final","draft_task_id":"task_draft_1","resolution":"480p"}`, "1080p resolution"},
		} {
			badA := &TaskAdaptor{key: "vod|1500044236|sid|skey"}
			cBad, infoBad := vodKlingContext(t, constant.KlingV45PreviewVideoModel, tc.body, Kling45PreviewUpstreamModel)
			cBad.Set("resolved_draft_task_id", "1500013788-AigcVideoTask-2e4ae72f86db173at")
			taskErr := badA.ValidateRequestAndSetAction(cBad, infoBad)
			require.NotNil(t, taskErr)
			require.Contains(t, taskErr.Message, tc.want)
			require.NotContains(t, taskErr.Message, "vod/Kling/")
		}
	})

	t.Run("ParseTaskResult, ConvertToOpenAIVideo, and 429 rate-limit failover", func(t *testing.T) {
		a := &TaskAdaptor{upstream: Kling45PreviewUpstreamModel}

		// 480P draft 40s
		draftBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1500013788-AigcVideoTask-draft45",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {"ModelName": "Kling", "ModelVersion": "4.5-preview", "OutputConfig": {"Duration": 40, "Resolution": "480P"}},
					"Output": {
						"FileInfos": [{"FileUrl": "https://store.vod-qcloud.com/draft45.mp4", "MetaData": {"VideoDuration": 40.0}}],
						"Usage": {"TotalSeconds": 40, "OutputSeconds": 40}
					}
				}
			}
		}`)
		draftRes, err := a.ParseTaskResult(draftBody)
		require.NoError(t, err)
		require.NotNil(t, draftRes.BillableOutputSeconds)
		require.InDelta(t, 40.0, *draftRes.BillableOutputSeconds, 1e-9)
		require.Equal(t, "480P", draftRes.BillingResolution)

		projected, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID:     "task_vod_45_draft",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Data:       draftBody,
			Properties: model.Properties{OriginModelName: constant.KlingV45PreviewVideoModel, UpstreamModelName: Kling45PreviewUpstreamModel},
		})
		require.NoError(t, err)
		var openAIVideo map[string]any
		require.NoError(t, common.Unmarshal(projected, &openAIVideo))
		meta := openAIVideo["metadata"].(map[string]any)
		require.Equal(t, "480p", meta["resolution"])
		require.Equal(t, true, meta["draft"])

		// 1080P draft_to_final (Duration omitted in Input.OutputConfig -> Duration==0, OutputSeconds=38)
		finalBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1500013788-AigcVideoTask-final45",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {"ModelName": "Kling", "ModelVersion": "4.5-preview", "OutputConfig": {"Resolution": "1080P"}},
					"Output": {
						"FileInfos": [{"FileUrl": "https://store.vod-qcloud.com/final45.mp4", "MetaData": {"VideoDuration": 38.0}}],
						"Usage": {"TotalSeconds": 38, "OutputSeconds": 38}
					}
				}
			}
		}`)
		finalRes, err := a.ParseTaskResult(finalBody)
		require.NoError(t, err)
		require.NotNil(t, finalRes.BillableOutputSeconds)
		require.InDelta(t, 38.0, *finalRes.BillableOutputSeconds, 1e-9)
		require.Equal(t, "1080P", finalRes.BillingResolution)

		// 429 rate-limit failover on VOD Kling 4.5
		cRate, infoRate := vodKlingContext(t, constant.KlingV45PreviewVideoModel, `{"model":"kling-4.5-preview","prompt":"海风","resolution":"1080p","duration":5}`, Kling45PreviewUpstreamModel)
		rateAdaptor := &TaskAdaptor{key: "vod|1500044236|sid|skey"}
		require.Nil(t, rateAdaptor.ValidateRequestAndSetAction(cRate, infoRate))
		rateResp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"rate limited"}}}`)),
		}
		_, _, rateErr := rateAdaptor.DoResponse(cRate, rateResp, infoRate)
		require.NotNil(t, rateErr)
		require.Equal(t, http.StatusTooManyRequests, rateErr.StatusCode)
		require.True(t, cRate.GetBool("video_submission_rejected"))
	})
}
