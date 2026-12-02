package doubao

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
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newSeedAudioTestContext(t *testing.T, modelName, body string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("platform", string(constant.TaskPlatformArkSeedAudio))
	info := &relaycommon.RelayInfo{
		OriginModelName: modelName,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeVolcEngine,
			ChannelBaseUrl: "https://ark.ap-southeast.bytepluses.com",
			ApiKey:         "ark-test-key",
		},
		WalletMarket:  model.WalletMarketEnterprise,
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_seed_audio_1"},
	}
	return c, info
}

func TestArkSeedAudioTextToAudioAndSpeechRateMapping(t *testing.T) {
	prevFX := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.7814
	defer func() { operation_setting.USDExchangeRate = prevFX }()

	c, info := newSeedAudioTestContext(t, ratio_setting.SeedAudio15, `{
		"model": "seed-audio-1.5",
		"operation": "synthesize",
		"input": "测试播音台词",
		"instructions": "温柔女声",
		"speed": 1.5,
		"volume": 0.5,
		"pitch": -3,
		"output_format": "wav",
		"sample_rate": 48000,
		"metadata": {"references": [{"audio_url": "https://cdn.example.com/voice1.wav"}]}
	}`)
	a := &SeedAudioAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, "synthesize", info.Action)
	require.Equal(t, ratio_setting.BytePlusSeedAudio15ModelID, info.UpstreamModelName)

	u, err := a.BuildRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://ark.ap-southeast.bytepluses.com/api/v3/contents/generations", u)

	ratios := a.EstimateBilling(c, info)
	require.InDelta(t, 6.0*0.15*6.7814, ratios["billable_units"], 1e-6)

	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(raw, &payload))
	require.Equal(t, ratio_setting.BytePlusSeedAudio15ModelID, payload["model"])
	require.Equal(t, "wav", payload["output_format"])
	require.Equal(t, false, payload["watermark"])

	audioCfg := payload["audio_config"].(map[string]any)
	require.Equal(t, float64(48000), audioCfg["sample_rate"])
	require.Equal(t, float64(50), audioCfg["speech_rate"])
	require.Equal(t, float64(-50), audioCfg["loudness_rate"])
	require.Equal(t, float64(-3), audioCfg["pitch_rate"])

	content := payload["content"].([]any)
	require.Len(t, content, 2)
	require.Equal(t, "温柔女声\n测试播音台词", content[0].(map[string]any)["text"])
	require.Equal(t, "reference_audio", content[1].(map[string]any)["role"])
}

func TestArkSeedAudioRejectsInvalidParams(t *testing.T) {
	prevFX := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.7814
	defer func() { operation_setting.USDExchangeRate = prevFX }()

	cases := []struct {
		name  string
		model string
		body  string
	}{
		{"empty_prompt", ratio_setting.SeedAudio15, `{"model":"seed-audio-1.5","operation":"synthesize","input":""}`},
		{"mix_image_audio", ratio_setting.SeedAudio15, `{"model":"seed-audio-1.5","operation":"synthesize","input":"hi","image_url":"https://a.example/i.png","audio_url":"https://a.example/a.mp3"}`},
		{"bad_ogg_sr", ratio_setting.SeedAudio15, `{"model":"seed-audio-1.5","operation":"synthesize","input":"hi","output_format":"ogg_opus","sample_rate":44100}`},
		{"bad_speed", ratio_setting.SeedAudio15, `{"model":"seed-audio-1.5","operation":"synthesize","input":"hi","speed":3.0}`},
		{"bad_lang", ratio_setting.SeedAudio15VideoTranslation, `{"model":"seed-audio-1.5-video-translation","operation":"video_translation","video_url":"https://a.example/v.mp4","target_language":"xx"}`},
		{"subtitle_and_glossary", ratio_setting.SeedAudio15VideoTranslation, `{"model":"seed-audio-1.5-video-translation","operation":"video_translation","video_url":"https://a.example/v.mp4","target_language":"en","subtitle_url":"https://a.example/s.srt","glossaries":[{"source":"A","target":"B"}]}`},
		{"too_many_glossaries", ratio_setting.SeedAudio15VideoTranslation, `{"model":"seed-audio-1.5-video-translation","operation":"video_translation","video_url":"https://a.example/v.mp4","target_language":"en","glossaries":[` + strings.Repeat(`{"source":"a","target":"b"},`, 20) + `{"source":"c","target":"d"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, info := newSeedAudioTestContext(t, tc.model, tc.body)
			a := &SeedAudioAdaptor{}
			a.Init(info)
			require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
		})
	}
}

func TestArkSeedAudioDoResponseFetchAndParseRoundTrip(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	prevDB := model.DB
	model.DB = db
	defer func() { model.DB = prevDB }()

	t.Run("video_translation_full_outputs", func(t *testing.T) {
		c, info := newSeedAudioTestContext(t, ratio_setting.SeedAudio15VideoTranslation, `{}`)
		info.PublicTaskID = "task_trans_01"
		a := &SeedAudioAdaptor{}
		a.Init(info)

		upstreamJSON := `{
			"id": "cgt-20261202-abc",
			"model": "dola-seed-audio-1-5-261128",
			"output_format": "wav",
			"audio_config": {"sample_rate": 44100},
			"dubbing_config": {"target_language": "en"},
			"content": {
				"video_url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/out.mp4?X-Tos-Signature=sig1",
				"audios": [{"url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/out.wav?X-Tos-Signature=sig2"}],
				"subtitles": [{"format": "srt", "url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/en.srt?X-Tos-Signature=sig3"}],
				"subtitles_source": [{"format": "srt", "url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/zh.srt?X-Tos-Signature=sig4"}]
			},
			"usage": {"duration_ms": 12500, "final_duration_ms": 12400}
		}`
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(upstreamJSON))}
		upstreamID, stored, taskErr := a.DoResponse(c, resp, info)
		require.Nil(t, taskErr)
		require.Equal(t, "local:task_trans_01", upstreamID)

		// Verify RedactVideoResponseBody preserves signed BytePlus TOS query strings
		// because the envelope uses "output_video" instead of top-level "video".
		redacted := service.RedactVideoResponseBody(stored)
		require.Contains(t, string(redacted), "X-Tos-Signature=sig1")

		require.NoError(t, db.Create(&model.Task{
			TaskID:   "task_trans_01",
			Platform: constant.TaskPlatformArkSeedAudio,
			Status:   model.TaskStatusSubmitted,
			Data:     stored,
		}).Error)

		fetchedResp, err := a.FetchTaskWithContext(context.Background(), "", "", map[string]any{"task_id": upstreamID}, "")
		require.NoError(t, err)
		defer fetchedResp.Body.Close()
		fetchedBody, err := io.ReadAll(fetchedResp.Body)
		require.NoError(t, err)

		parsed, err := a.ParseTaskResult(fetchedBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, parsed.Status)
		require.Equal(t, "local:task_trans_01", parsed.TaskID)
		require.InDelta(t, 12.5, parsed.BillableSeconds, 1e-6)
		require.Contains(t, parsed.Url, "out.mp4?X-Tos-Signature=sig1")
	})

	t.Run("stem_separation_multi_stems", func(t *testing.T) {
		c, info := newSeedAudioTestContext(t, ratio_setting.SeedAudio15StemSeparation, `{}`)
		info.PublicTaskID = "task_stem_01"
		a := &SeedAudioAdaptor{}
		a.Init(info)

		upstreamJSON := `{
			"id": "cgt-stem-1",
			"output_format": "mp3",
			"content": {
				"audios": [
					{"url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/s1.mp3?X-Tos-Signature=a", "type": "speaker", "description": "Vocals"},
					{"url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/s2.mp3?X-Tos-Signature=b", "type": "bgm", "description": "BGM"},
					{"url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/s3.mp3?X-Tos-Signature=c", "type": "sfx", "description": "SFX"}
				]
			},
			"usage": {"duration_ms": 18000, "final_duration_ms": 18000}
		}`
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(upstreamJSON))}
		upstreamID, stored, taskErr := a.DoResponse(c, resp, info)
		require.Nil(t, taskErr)
		require.Equal(t, "local:task_stem_01", upstreamID)

		var env service.SeedAudioOutputEnvelope
		require.NoError(t, common.Unmarshal(stored, &env))
		require.Len(t, env.Stems, 3)
		require.Equal(t, "speaker", env.Stems[0].Type)

		parsed, err := a.ParseTaskResult(stored)
		require.NoError(t, err)
		require.InDelta(t, 18.0, parsed.BillableSeconds, 1e-6)
	})
}

func TestArkSeedAudioOverseasR2BridgeFallbackOnDownloadTimeout(t *testing.T) {
	service.InitHttpClient()
	cosURL := "https://test-bucket-1250000000.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Signature=deadbeef"
	r2URL := "https://media.beeftv.app/o/bridged/0123456789abcdef?sig=ok"

	var seenURLs []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		items := body["content"].([]any)
		vidURL := items[0].(map[string]any)["video_url"].(map[string]any)["url"].(string)
		seenURLs = append(seenURLs, vidURL)
		if vidURL == cosURL {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter","message":"Failed to download video_url: context deadline exceeded"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"cgt-ok","content":{"video_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/ok.mp4"},"usage":{"duration_ms":5000}}`))
	}))
	defer ts.Close()

	prevIsOverseas := doubaoIsOverseasEndpoint
	prevBridge := arkAssetOverseasBridgeURL
	prevLookup := arkAssetLookupCachedOverseasURL
	doubaoIsOverseasEndpoint = func(string) bool { return true }
	arkAssetLookupCachedOverseasURL = nil
	arkAssetOverseasBridgeURL = func(_ context.Context, src string) (string, error) {
		if src == cosURL {
			return r2URL, nil
		}
		return src, nil
	}
	defer func() {
		doubaoIsOverseasEndpoint = prevIsOverseas
		arkAssetOverseasBridgeURL = prevBridge
		arkAssetLookupCachedOverseasURL = prevLookup
	}()

	c, info := newSeedAudioTestContext(t, ratio_setting.SeedAudio15VideoTranslation, `{}`)
	info.ChannelBaseUrl = ts.URL
	a := &SeedAudioAdaptor{}
	a.Init(info)

	payload := []byte(`{"model":"dola-seed-audio-1-5-261128","content":[{"type":"video_url","video_url":{"url":"` + cosURL + `"},"role":"dubbing_video"}]}`)
	resp, err := a.DoRequest(c, info, bytes.NewReader(payload))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []string{cosURL, r2URL}, seenURLs)
}

func TestArkSeedAudioPricingOriginalRateAndOverride(t *testing.T) {
	rate, err := ratio_setting.ResolveSeedAudioRateCNYPerMin(ratio_setting.SeedAudio15, true, 6.7814)
	require.NoError(t, err)
	require.InDelta(t, 0.15*6.7814, rate, 1e-6)

	rateTrans, err := ratio_setting.ResolveSeedAudioRateCNYPerMin(ratio_setting.SeedAudio15VideoTranslation, true, 6.7814)
	require.NoError(t, err)
	require.InDelta(t, 0.60*6.7814, rateTrans, 1e-6)

	rateVolc, err := ratio_setting.ResolveSeedAudioRateCNYPerMin(ratio_setting.SeedAudio15VideoDubbing, false, 6.7814)
	require.NoError(t, err)
	require.InDelta(t, 6.00, rateVolc, 1e-6)

	cny, err := ratio_setting.SeedAudioSellCNY(rate, 12.5)
	require.NoError(t, err)
	require.InDelta(t, (12.5/60.0)*0.15*6.7814, cny, 1e-6)
}

func TestArkSeedAudioModelMappingUpdatesCachedPayloadAndSubtitleBridge(t *testing.T) {
	prevFX := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.7814
	defer func() { operation_setting.USDExchangeRate = prevFX }()

	c, info := newSeedAudioTestContext(t, ratio_setting.SeedAudio15, `{"model":"seed-audio-1.5","operation":"synthesize","input":"hello world"}`)
	a := &SeedAudioAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, ratio_setting.BytePlusSeedAudio15ModelID, a.plan.payload["model"])

	// Simulate second ValidateRequestAndSetAction call after ModelMappedHelper.
	info.IsModelMapped = true
	info.UpstreamModelName = "ep-custom-seed-audio-15"
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, "ep-custom-seed-audio-15", a.plan.payload["model"])

	// Verify custom_subtitle.url is collected for overseas R2 bridge fallback.
	refs := collectDoubaoContentRefs(map[string]any{
		"content": []any{
			map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://bucket-123.cos.ap-guangzhou.myqcloud.com/v.mp4?q-sign-algorithm=sha1"}},
		},
		"dubbing_config": map[string]any{
			"custom_subtitle": map[string]any{"format": "srt", "url": "https://bucket-123.cos.ap-guangzhou.myqcloud.com/s.srt?q-sign-algorithm=sha1"},
		},
	})
	require.Len(t, refs, 2)
	require.Equal(t, "subtitle", refs[1].kind)

	// Verify WAV 64 MiB ceiling guard.
	require.Error(t, validateSeedAudioWAVOutputCeiling("wav", map[string]any{"sample_rate": 48000}, 320))
	require.NoError(t, validateSeedAudioWAVOutputCeiling("mp3", map[string]any{"sample_rate": 48000}, 360))
	require.NoError(t, validateSeedAudioWAVOutputCeiling("wav", map[string]any{"sample_rate": 48000}, 180))
}
