package helper

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedAudioUsesOriginalPricebookAndReservation(t *testing.T) {
	old := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"opaque-call":{"mode":"per_request","per_request_usd":0.08},"opaque-token":{"mode":"token","input_usd":3,"output_usd":12}}`))
	for _, name := range []string{"opaque-call", "opaque-token"} {
		t.Run(name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(`{"input":"你好world"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("platform", string(constant.TaskPlatformManagedAudio))
			info := &relaycommon.RelayInfo{UserId: 1, UserGroup: "global", UsingGroup: "global", OriginModelName: name}
			actual, err := ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			expected, err := modelPriceHelper(c, info, 7, (&dto.AudioRequest{Input: "你好world"}).GetTokenCountMeta())
			require.NoError(t, err)
			require.Equal(t, expected.ModelPrice, actual.ModelPrice)
			require.Equal(t, expected.ModelRatio, actual.ModelRatio)
			require.Equal(t, expected.UsePrice, actual.UsePrice)
			require.Equal(t, expected.QuotaToPreConsume, actual.Quota)
			require.Equal(t, 1.0, actual.GroupRatioInfo.GroupRatio)
			require.Equal(t, ratio_setting.GlobalUSDPricebookID, c.GetString("pricebook_id"))
			info.ChannelMeta = &relaycommon.ChannelMeta{ApiKey: "vod|123|fixture|secret"}
			if name == "opaque-token" {
				_, err = ModelPriceHelperPerCall(c, info)
				require.Error(t, err, "VOD must be per-request priced before reservation")
			}
		})
	}
}

func TestAudioSpeechPreConsumeReserveAccuracy(t *testing.T) {
	old := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(old)) })
	// Use input_usd = 2.0 -> ModelRatio = 1.0 so Quota == exact estimatedTokens (at GroupRatio 1.0).
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"minimax-speech-2.8-hd":   {"mode":"token","input_usd":2,"output_usd":2},
		"minimax-speech-2.8-turbo":{"mode":"token","input_usd":2,"output_usd":2},
		"qwen3-tts-beeftv":        {"mode":"token","input_usd":2,"output_usd":2},
		"seed-audio-1.0":          {"mode":"token","input_usd":2,"output_usd":2},
		"volcengine-tts":          {"mode":"token","input_usd":2,"output_usd":2},
		"minimax-music-v3.0":      {"mode":"token","input_usd":2,"output_usd":2},
		"mureka-music-v9.5":       {"mode":"token","input_usd":2,"output_usd":2},
		"gpt-4o-mini-tts":         {"mode":"token","input_usd":2,"output_usd":2}
	}`))

	t.Run("minimax speech weights CJK as 2 chars, ASCII as 1 char, and guards metadata.text override", func(t *testing.T) {
		body := `{"model":"minimax-speech-2.8-hd","input":"你好world"}` // 2 CJK * 2 + 5 ASCII = 9
		// Async managed audio path
		cAsync, _ := gin.CreateTestContext(httptest.NewRecorder())
		cAsync.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(body))
		cAsync.Request.Header.Set("Content-Type", "application/json")
		cAsync.Set("platform", string(constant.TaskPlatformManagedAudio))
		infoAsync := &relaycommon.RelayInfo{UserId: 1, UserGroup: "global", UsingGroup: "global", OriginModelName: "minimax-speech-2.8-hd"}
		pAsync, err := ModelPriceHelperPerCall(cAsync, infoAsync)
		require.NoError(t, err)
		require.Equal(t, 9, pAsync.Quota)

		// Sync /v1/audio/speech path
		cSync, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := &dto.AudioRequest{Model: "minimax-speech-2.8-turbo", Input: "你好world"}
		infoSync := &relaycommon.RelayInfo{
			UserId:          1,
			UserGroup:       "global",
			UsingGroup:      "global",
			OriginModelName: "minimax-speech-2.8-turbo",
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			Request:         req,
		}
		pSync, err := ModelPriceHelper(cSync, infoSync, len([]rune(req.Input)), req.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, 9, pSync.QuotaToPreConsume)

		// Sync metadata.text override must not allow a 1-char input bypass.
		overrideText := strings.Repeat("汉", 1000)
		reqBypass := &dto.AudioRequest{
			Model:    "minimax-speech-2.8-hd",
			Input:    "a",
			Metadata: []byte(`{"text":"` + overrideText + `"}`),
		}
		infoBypass := &relaycommon.RelayInfo{
			UserId:          1,
			UserGroup:       "global",
			UsingGroup:      "global",
			OriginModelName: "minimax-speech-2.8-hd",
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			Request:         reqBypass,
		}
		pBypass, err := ModelPriceHelper(cSync, infoBypass, 1, reqBypass.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, 2000, pBypass.QuotaToPreConsume)
	})

	t.Run("character-billed TTS reserves exact rune count and guards metadata.request.text override", func(t *testing.T) {
		body := `{"model":"qwen3-tts-beeftv","input":"你好world"}` // 7 runes
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("platform", string(constant.TaskPlatformManagedAudio))
		info := &relaycommon.RelayInfo{UserId: 1, UserGroup: "global", UsingGroup: "global", OriginModelName: "qwen3-tts-beeftv"}
		p, err := ModelPriceHelperPerCall(c, info)
		require.NoError(t, err)
		require.Equal(t, 7, p.Quota)

		// Volcengine sync metadata.request.text override cannot bypass with 1-char input.
		volcReq := &dto.AudioRequest{
			Model:    "volcengine-tts",
			Input:    "a",
			Metadata: []byte(`{"request":{"text":"` + strings.Repeat("字", 500) + `"}}`),
		}
		infoVolc := &relaycommon.RelayInfo{
			UserId:          1,
			UserGroup:       "global",
			UsingGroup:      "global",
			OriginModelName: "volcengine-tts",
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			Request:         volcReq,
		}
		pVolc, err := ModelPriceHelper(c, infoVolc, 1, volcReq.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, 500, pVolc.QuotaToPreConsume)
	})

	t.Run("seed-audio-1.0 scales by text, honors metadata speech_rate precedence, and clamps [15000, 300000]", func(t *testing.T) {
		runManaged := func(body string) int {
			t.Helper()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("platform", string(constant.TaskPlatformManagedAudio))
			info := &relaycommon.RelayInfo{UserId: 1, UserGroup: "global", UsingGroup: "global", OriginModelName: "seed-audio-1.0"}
			p, err := ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			return p.Quota
		}

		// Short text clamps to 15,000 audio tokens (not 1,524).
		require.Equal(t, 15000, runManaged(`{"model":"seed-audio-1.0","input":"你好"}`))
		// Medium text: 50 CJK -> 50*500 + 8000 = 33,000.
		medText := strings.Repeat("汉", 50)
		require.Equal(t, 33000, runManaged(`{"model":"seed-audio-1.0","input":"`+medText+`"}`))
		// Slow speed 0.5x doubles speech tokens: 50*500/0.5 + 8000 = 58,000.
		require.Equal(t, 58000, runManaged(`{"model":"seed-audio-1.0","input":"`+medText+`","speed":0.5}`))
		// metadata.audio_config.speech_rate overrides top-level speed (matching buildTokenHubSeedAudioRequest).
		require.Equal(t, 58000, runManaged(`{"model":"seed-audio-1.0","input":"`+medText+`","speed":2.0,"metadata":{"audio_config":{"speech_rate":0.5}}}`))
		// Metadata text_prompt when input is empty.
		require.Equal(t, 33000, runManaged(`{"model":"seed-audio-1.0","metadata":{"text_prompt":"`+medText+`"}}`))
		// Very long slow text caps at 300,000 (covering max 2000-byte prompt at 0.5x).
		longText := strings.Repeat("汉", 660)
		require.Equal(t, 300000, runManaged(`{"model":"seed-audio-1.0","input":"`+longText+`","speed":0.5}`))

		// Sync /v1/audio/speech path matches managed audio path.
		cSync, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := &dto.AudioRequest{Model: "seed-audio-1.0", Input: medText}
		infoSync := &relaycommon.RelayInfo{
			UserId:          1,
			UserGroup:       "global",
			UsingGroup:      "global",
			OriginModelName: "seed-audio-1.0",
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			Request:         req,
		}
		pSync, err := ModelPriceHelper(cSync, infoSync, len([]rune(req.Input)), req.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, 33000, pSync.QuotaToPreConsume)
	})

	t.Run("tokenizer-billed gpt-4o-mini-tts reserves audioRatio*audioCompletionRatio above actual settlement", func(t *testing.T) {
		ratio_setting.InitRatioSettings()
		prompt60s := strings.Repeat("你好世界", 60) // 240 CJK chars
		promptTokens := 150
		for _, group := range []string{"default", "global"} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			req := &dto.AudioRequest{Model: "gpt-4o-mini-tts", Input: prompt60s}
			info := &relaycommon.RelayInfo{
				UserId:          1,
				UserGroup:       group,
				UsingGroup:      group,
				OriginModelName: "gpt-4o-mini-tts",
				RelayMode:       relayconstant.RelayModeAudioSpeech,
				Request:         req,
			}
			p, err := ModelPriceHelper(c, info, promptTokens, req.GetTokenCountMeta())
			require.NoError(t, err, group)
			// PostAudioConsumeQuota -> calculateAudioQuota always applies global
			// GetAudioRatio(25) * GetAudioCompletionRatio(1) even when a token-mode
			// pricebook entry omits audio_input_usd/audio_output_usd.
			actualSettled60s := common.QuotaFromFloat(float64(promptTokens+1000*25*1) * p.ModelRatio * p.GroupRatioInfo.GroupRatio)
			require.GreaterOrEqual(t, p.QuotaToPreConsume, actualSettled60s, "group %s gpt-4o-mini-tts reservation must cover output audio token settlement", group)
		}
	})

	t.Run("token-priced music generation reserves 100k tokens instead of chat fallback", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := &dto.AudioRequest{Model: "minimax-music-v3.0", Input: "piano"}
		info := &relaycommon.RelayInfo{
			UserId:          1,
			UserGroup:       "global",
			UsingGroup:      "global",
			OriginModelName: "minimax-music-v3.0",
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			Request:         req,
		}
		p, err := ModelPriceHelper(c, info, 5, req.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, 100000, p.QuotaToPreConsume)
	})

	t.Run("mureka-music-v9.5 reserves 300k tokens from shared ratio_setting constant", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := &dto.AudioRequest{Model: ratio_setting.MurekaMusicV95Model, Input: "acoustic ballad"}
		info := &relaycommon.RelayInfo{
			UserId:          1,
			UserGroup:       "global",
			UsingGroup:      "global",
			OriginModelName: ratio_setting.MurekaMusicV95Model,
			RelayMode:       relayconstant.RelayModeAudioSpeech,
			Request:         req,
		}
		p, err := ModelPriceHelper(c, info, 5, req.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, int(ratio_setting.MurekaMusicV95ReserveTokens), p.QuotaToPreConsume)
	})
}
