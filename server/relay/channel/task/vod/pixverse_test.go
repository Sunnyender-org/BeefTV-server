package vod

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupVODPixVerseCatalog(t *testing.T) {
	t.Helper()
	prev := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prev)) })
	spec := ratio_setting.PixVerseV7Template()
	spec.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.188, Input: 0.188},
			"720p":  {Output: 0.3752, Input: 0.3752},
			"1080p": {Output: 0.7512, Input: 0.7512},
			"2k":    {Output: 1.408, Input: 1.408},
		},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func vodPixVerseContext(t *testing.T, body, mappedUpstream string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if mappedUpstream != "" {
		c.Set("model_mapping", `{"pixverse-v7":"`+mappedUpstream+`"}`)
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "pixverse-v7",
		UsingGroup:      "企业",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_pixverse_001"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiKey:            "vod|1500044236|test-id|test-secret",
			ChannelBaseUrl:    BaseURL,
			UpstreamModelName: mappedUpstream,
		},
	}
	return c, info
}

func TestVODPixVerseV7T2V60sWireBillingAndSessionRefresh(t *testing.T) {
	setupVODPixVerseCatalog(t)
	c, info := vodPixVerseContext(t, `{
		"model": "pixverse-v7",
		"prompt": "[0.0s] 海边灯塔薄雾散开 [30.0s] 镜头登顶 [60.0s] 晨光铺满海岸线",
		"duration": 60,
		"resolution": "1080p",
		"aspect_ratio": "16:9"
	}`, "")
	// Pre-mapping validation resolves upstream from model_mapping.
	c.Set("model_mapping", `{"pixverse-v7":"vod/PixVerse/v7"}`)

	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, constant.TaskActionText2Video, info.Action)
	require.Empty(t, info.ReferenceMediaKinds)

	ratios := a.EstimateBilling(c, info)
	require.InDelta(t, 60*0.7512, ratios["billable_units"], 1e-9)
	sb := c.MustGet("video_second_billing").(map[string]any)
	require.Equal(t, "video_seconds", sb["billing_mode"])
	require.Equal(t, "1080p", sb["resolution"])
	require.Equal(t, 60.0, sb["output_seconds"])
	require.Equal(t, 0.0, sb["input_video_seconds"])
	require.Equal(t, 60.0, sb["total_seconds"])
	require.InDelta(t, 0.7512, sb["output_price_cny"], 1e-9)
	require.InDelta(t, 0.7512, sb["video_input_price_cny"], 1e-9)

	info.UpstreamModelName = PixVerseV7UpstreamModel
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, common.DecodeJson(reader, &wire))
	require.Equal(t, float64(1500044236), wire["SubAppId"])
	require.Equal(t, "PixVerse", wire["ModelName"])
	require.Equal(t, "v7", wire["ModelVersion"])
	require.Equal(t, "[0.0s] 海边灯塔薄雾散开 [30.0s] 镜头登顶 [60.0s] 晨光铺满海岸线", wire["Prompt"])
	require.Equal(t, "task_vod_pixverse_001", wire["SessionId"])
	require.NotContains(t, wire, "FileInfos")
	out := wire["OutputConfig"].(map[string]any)
	require.Equal(t, "Temporary", out["StorageMode"])
	require.Equal(t, float64(60), out["Duration"])
	require.Equal(t, "1080P", out["Resolution"])
	require.Equal(t, "16:9", out["AspectRatio"])
	require.Equal(t, "Enabled", out["AudioGeneration"])

	// prepareMaterials refreshes SessionId + SubAppId on sibling credential failover and strips callback_url.
	wire["callback_url"] = "https://internal.example/cb"
	frozen, err := common.Marshal(wire)
	require.NoError(t, err)
	siblingInfo := *info
	siblingInfo.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_pixverse_sibling_2"}
	siblingInfo.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelType:       constant.ChannelTypeTencent,
		ApiKey:            "vod|1500099999|sibling-id|sibling-secret",
		ChannelBaseUrl:    BaseURL,
		UpstreamModelName: PixVerseV7UpstreamModel,
	}
	a.Init(&siblingInfo)
	refreshedReader, err := a.prepareMaterials(c, &siblingInfo, bytes.NewReader(frozen))
	require.NoError(t, err)
	var refreshed map[string]any
	require.NoError(t, common.DecodeJson(refreshedReader, &refreshed))
	require.Equal(t, float64(1500099999), refreshed["SubAppId"])
	require.Equal(t, "task_vod_pixverse_sibling_2", refreshed["SessionId"])
	require.NotContains(t, refreshed, "callback_url")
}

func TestVODPixVerseV7DurationsResolutionsRatiosAndAudio(t *testing.T) {
	setupVODPixVerseCatalog(t)
	for _, tc := range []struct {
		name      string
		body      string
		wantRes   string
		wantCost  float64
		wantAudio string
	}{
		{"3s 480p disabled audio", `{"model":"pixverse-v7","prompt":"海浪","duration":3,"resolution":"480p","aspect_ratio":"2:3","generate_audio":false}`, "480P", 3 * 0.188, "Disabled"},
		{"5s default ratio/audio", `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"720p"}`, "720P", 5 * 0.3752, "Enabled"},
		{"2K wire casing", `{"model":"pixverse-v7","prompt":"海浪","duration":4,"resolution":"2K","aspect_ratio":"21:9"}`, "2K", 4 * 1.408, "Enabled"},
		{"1080P uppercase input normalized", `{"model":"pixverse-v7","prompt":"海浪","duration":4,"resolution":"1080P"}`, "1080P", 4 * 0.7512, "Enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := vodPixVerseContext(t, tc.body, PixVerseV7UpstreamModel)
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			ratios := a.EstimateBilling(c, info)
			require.InDelta(t, tc.wantCost, ratios["billable_units"], 1e-9)
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.DecodeJson(reader, &wire))
			out := wire["OutputConfig"].(map[string]any)
			require.Equal(t, tc.wantRes, out["Resolution"])
			require.Equal(t, tc.wantAudio, out["AudioGeneration"])
			if tc.wantRes == "720P" {
				require.Equal(t, "16:9", out["AspectRatio"])
			}
		})
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{"duration 2 rejected", `{"model":"pixverse-v7","prompt":"海浪","duration":2,"resolution":"1080p"}`},
		{"duration 61 rejected", `{"model":"pixverse-v7","prompt":"海浪","duration":61,"resolution":"1080p"}`},
		{"empty prompt T2V rejected", `{"model":"pixverse-v7","prompt":"  ","duration":5,"resolution":"1080p"}`},
		{"unsupported resolution 4k rejected", `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"4k"}`},
		{"adaptive ratio rejected on T2V", `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"1080p","aspect_ratio":"adaptive"}`},
		{"unsupported edit op rejected", `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"1080p","operation":"extend"}`},
		{"watermark true rejected", `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"1080p","watermark":true}`},
		{"missing mapping rejected", `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"1080p"}`},
		{"prompt over 20000 chars rejected", `{"model":"pixverse-v7","prompt":"` + strings.Repeat("镜", 20001) + `","duration":5,"resolution":"1080p"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapped := PixVerseV7UpstreamModel
			if tc.name == "missing mapping rejected" {
				mapped = ""
			}
			c, info := vodPixVerseContext(t, tc.body, mapped)
			a := &TaskAdaptor{}
			a.Init(info)
			require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
		})
	}
}

func TestVODPixVerseV7ImageAndReferenceModes(t *testing.T) {
	setupVODPixVerseCatalog(t)

	t.Run("image_to_video first frame only and aspect ignored", func(t *testing.T) {
		c, info := vodPixVerseContext(t, `{
			"model": "pixverse-v7",
			"prompt": "人物微笑转头",
			"image": "https://cdn.example.com/first.png",
			"duration": 8,
			"resolution": "1080p",
			"aspect_ratio": "9:16"
		}`, PixVerseV7UpstreamModel)
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionImage2Video, info.Action)
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		out := wire["OutputConfig"].(map[string]any)
		require.NotContains(t, out, "AspectRatio")
		files := wire["FileInfos"].([]any)
		require.Len(t, files, 1)
		file := files[0].(map[string]any)
		require.Equal(t, "Image", file["Category"])
		require.Equal(t, "FirstFrame", file["Usage"])
		require.Equal(t, "https://cdn.example.com/first.png", file["Url"])
	})

	t.Run("last_frame and multiple images rejected for image_to_video", func(t *testing.T) {
		for _, body := range []string{
			`{"model":"pixverse-v7","prompt":"过渡","operation":"image_to_video","first_frame":{"url":"https://cdn.example.com/a.png"},"last_frame":{"url":"https://cdn.example.com/b.png"},"duration":5,"resolution":"1080p"}`,
			`{"model":"pixverse-v7","prompt":"过渡","content":[{"type":"image_url","image_url":{"url":"https://cdn.example.com/a.png"},"role":"first_frame"},{"type":"image_url","image_url":{"url":"https://cdn.example.com/b.png"},"role":"reference_image"}],"duration":5,"resolution":"1080p"}`,
		} {
			c, info := vodPixVerseContext(t, body, PixVerseV7UpstreamModel)
			a := &TaskAdaptor{}
			a.Init(info)
			require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
		}
	})

	t.Run("reference multimodal labels, prompt rewrite, billing reserve and wire JSON", func(t *testing.T) {
		c, info := vodPixVerseContext(t, `{
			"model": "pixverse-v7",
			"operation": "reference_to_video",
			"prompt": "@图片1 中身着古装的女性拿着 @图片2 的折扇，参考 @视频1 的运镜节奏，伴随 @音频1 的铃声音效",
			"duration": 8,
			"resolution": "1080p",
			"aspect_ratio": "3:4",
			"content": [
				{"type": "image_url", "role": "reference_image", "image_url": {"url": "https://cdn.example.com/pic1.png"}},
				{"type": "image_url", "role": "reference_image", "image_url": {"url": "https://cdn.example.com/pic2.png"}},
				{"type": "video_url", "role": "reference_video", "video_url": {"url": "https://cdn.example.com/motion.mp4"}},
				{"type": "audio_url", "role": "reference_audio", "audio_url": {"url": "https://cdn.example.com/ring.wav"}}
			]
		}`, PixVerseV7UpstreamModel)
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
		require.Equal(t, []string{"image", "image", "video", "audio"}, info.ReferenceMediaKinds)
		require.Equal(t, []string{"https://cdn.example.com/motion.mp4"}, a.pixverse.ReferenceVideoURL)

		ratios := a.EstimateBilling(c, info)
		// Unmeasured reference video reserves the 30s model ceiling.
		require.InDelta(t, 8*0.7512+30*0.7512, ratios["billable_units"], 1e-9)
		sb := c.MustGet("video_second_billing").(map[string]any)
		require.Equal(t, 8.0, sb["output_seconds"])
		require.Equal(t, 30.0, sb["input_video_seconds"])

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.Equal(t, "@pic1 中身着古装的女性拿着 @pic2 的折扇，参考 @video1 的运镜节奏，伴随 @audio1 的铃声音效", wire["Prompt"])
		out := wire["OutputConfig"].(map[string]any)
		require.Equal(t, "3:4", out["AspectRatio"])
		files := wire["FileInfos"].([]any)
		require.Len(t, files, 4)
		wantText := []string{"pic1", "pic2", "video1", "audio1"}
		wantCat := []string{"Image", "Image", "Video", "Audio"}
		for i, raw := range files {
			file := raw.(map[string]any)
			require.Equal(t, "Reference", file["Usage"])
			require.Equal(t, wantCat[i], file["Category"])
			require.Equal(t, wantText[i], file["Text"])
		}
	})

	t.Run("invalid reference combinations rejected", func(t *testing.T) {
		for _, tc := range []struct{ name, body string }{
			{"audio alone rejected", `{"model":"pixverse-v7","operation":"reference_to_video","prompt":"铃声响","content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://cdn.example.com/a.wav"}}],"duration":5,"resolution":"1080p"}`},
			{"first frame mixed with reference rejected", `{"model":"pixverse-v7","operation":"reference_to_video","prompt":"主角","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/a.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cdn.example.com/b.png"}}],"duration":5,"resolution":"1080p"}`},
			{"over 30 images rejected", `{"model":"pixverse-v7","operation":"reference_to_video","prompt":"主角","content":[` + strings.Repeat(`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cdn.example.com/a.png"}},`, 31) + `],"duration":5,"resolution":"1080p"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, info := vodPixVerseContext(t, tc.body, PixVerseV7UpstreamModel)
				a := &TaskAdaptor{}
				a.Init(info)
				require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
			})
		}
	})

	t.Run("reserve input seconds rounds measured total up", func(t *testing.T) {
		measured := 3.2
		require.Equal(t, 4.0, pixVerseV7ReserveInputSeconds(true, &measured))
		require.Equal(t, 0.0, pixVerseV7ReserveInputSeconds(false, &measured))
		require.Equal(t, 30.0, pixVerseV7ReserveInputSeconds(true, nil))
	})

	t.Run("enterprise pricebook without reference video rate allows T2V but rejects reference video", func(t *testing.T) {
		prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook)) })
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
			"pixverse-v7": {"video_pricing": {"mode": "seconds", "rates": {
				"480p": {"output": 0.188},
				"720p": {"output": 0.3752},
				"1080p": {"output": 0.7512},
				"2k": {"output": 1.408}
			}}}
		}`))

		c, info := vodPixVerseContext(t, `{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"1080p"}`, PixVerseV7UpstreamModel)
		info.WalletMarket = model.WalletMarketEnterprise
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.InDelta(t, 5*0.7512, a.EstimateBilling(c, info)["billable_units"], 1e-9)

		c2, info2 := vodPixVerseContext(t, `{"model":"pixverse-v7","operation":"reference_to_video","prompt":"参考 @视频1 的运镜","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://cdn.example.com/motion.mp4"}}],"duration":5,"resolution":"1080p"}`, PixVerseV7UpstreamModel)
		info2.WalletMarket = model.WalletMarketEnterprise
		a2 := &TaskAdaptor{}
		a2.Init(info2)
		require.NotNil(t, a2.ValidateRequestAndSetAction(c2, info2))
	})
}

func TestVODPixVerseV7ParseTaskResult(t *testing.T) {
	a := &TaskAdaptor{upstream: PixVerseV7UpstreamModel}
	t.Run("T2V 60s result", func(t *testing.T) {
		raw := `{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-001","Status":"FINISH","Input":{"ModelName":"PixVerse","ModelVersion":"v7","OutputConfig":{"Duration":60,"Resolution":"1080p"}},"Output":{"FileInfos":[{"FileUrl":"https://vod.example.com/out.mp4"}],"Usage":{"TotalSeconds":60,"OutputSeconds":60}}}}}`
		info, err := a.ParseTaskResult([]byte(raw))
		require.NoError(t, err)
		require.Equal(t, "https://vod.example.com/out.mp4", info.Url)
		require.Equal(t, "1080p", info.BillingResolution)
		require.Equal(t, 60.0, info.BillableSeconds)
		require.NotNil(t, info.BillableOutputSeconds)
		require.Equal(t, 60.0, *info.BillableOutputSeconds)
		require.Equal(t, model.TaskStatusSuccess, info.Status)
	})

	t.Run("reference video split result", func(t *testing.T) {
		raw := `{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-002","Status":"FINISH","Input":{"ModelName":"PixVerse","ModelVersion":"v7","OutputConfig":{"Duration":10,"Resolution":"720p"}},"Output":{"FileInfos":[{"FileUrl":"https://vod.example.com/out2.mp4"}],"Usage":{"TotalSeconds":17,"OutputSeconds":10,"InputSeconds":7}}}}}`
		info, err := a.ParseTaskResult([]byte(raw))
		require.NoError(t, err)
		require.Equal(t, "720p", info.BillingResolution)
		require.NotNil(t, info.BillableOutputSeconds)
		require.NotNil(t, info.BillableInputSeconds)
		require.Equal(t, 10.0, *info.BillableOutputSeconds)
		require.Equal(t, 7.0, *info.BillableInputSeconds)
		require.Equal(t, 17.0, info.BillableSeconds)
	})

	t.Run("caps and model mismatch rejected", func(t *testing.T) {
		for _, raw := range []string{
			`{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-003","Status":"FINISH","Input":{"ModelName":"Kling","ModelVersion":"v7"},"Output":{"FileInfos":[{"FileUrl":"https://vod.example.com/out.mp4"}],"Usage":{"TotalSeconds":5}}}}}`,
			`{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-004","Status":"FINISH","Input":{"ModelName":"PixVerse","ModelVersion":"v7","OutputConfig":{"Duration":5,"Resolution":"1080p"}},"Output":{"FileInfos":[],"Usage":{"TotalSeconds":5}}}}}`,
			`{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-005","Status":"FINISH","Input":{"ModelName":"PixVerse","ModelVersion":"v7","OutputConfig":{"Duration":5,"Resolution":"1080p"}},"Output":{"FileInfos":[{"FileUrl":"http://vod.example.com/out.mp4"}],"Usage":{"TotalSeconds":5}}}}}`,
			`{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-006","Status":"FINISH","Input":{"ModelName":"PixVerse","ModelVersion":"v7","OutputConfig":{"Duration":5,"Resolution":"1080p"}},"Output":{"FileInfos":[{"FileUrl":"https://vod.example.com/out.mp4"}],"Usage":{"TotalSeconds":5,"OutputSeconds":9}}}}}`,
			`{"Response":{"AigcVideoTask":{"TaskId":"v3-pix-007","Status":"FINISH","Input":{"ModelName":"PixVerse","ModelVersion":"v7","OutputConfig":{"Duration":5,"Resolution":"1080p"}},"Output":{"FileInfos":[{"FileUrl":"https://vod.example.com/out.mp4"}],"Usage":{"TotalSeconds":40,"OutputSeconds":5,"InputSeconds":35}}}}}`,
		} {
			_, err := a.ParseTaskResult([]byte(raw))
			require.Error(t, err, raw)
		}
	})
}
