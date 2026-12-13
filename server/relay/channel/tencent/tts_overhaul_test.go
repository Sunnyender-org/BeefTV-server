package tencent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenHubMetadataCannotOverrideModelOrBypassCharLimit(t *testing.T) {
	info := tokenHubAudioTestInfo("minimax-speech-2.8-turbo", relayconstant.RelayModeAudioSpeech)

	t.Run("speech restores billed model even if metadata sets hd", func(t *testing.T) {
		got, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{
			Model:    "minimax-speech-2.8-turbo",
			Input:    "你好",
			Voice:    "male-qn-qingse",
			Metadata: json.RawMessage(`{"model":"minimax-speech-2.8-hd","emotion":"happy"}`),
		})
		require.NoError(t, err)
		require.Equal(t, "minimax-speech-2.8-turbo", got.Model)
		require.Equal(t, "happy", got.VoiceSetting.Emotion)
	})

	t.Run("speech enforces max length after metadata text override", func(t *testing.T) {
		longText := strings.Repeat("字", tokenHubMaxTTSChars+10)
		meta, err := json.Marshal(map[string]string{"text": longText})
		require.NoError(t, err)
		_, err = buildTokenHubSpeechRequest(info, dto.AudioRequest{
			Model:    "minimax-speech-2.8-turbo",
			Input:    "短文本",
			Voice:    "male-qn-qingse",
			Metadata: meta,
		})
		require.ErrorContains(t, err, "shorter than")
	})

	t.Run("music restores billed model even if metadata overrides model", func(t *testing.T) {
		musicInfo := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
		got, err := buildTokenHubMusicRequest(musicInfo, dto.AudioRequest{
			Model:    "minimax-music-v3.0",
			Input:    "轻快钢琴",
			Metadata: json.RawMessage(`{"model":"minimax-music-pro-override"}`),
		})
		require.NoError(t, err)
		require.Equal(t, "minimax-music-v3.0", got.Model)
	})
}

func TestSeedAudioMapsCrossModelQwenVoices(t *testing.T) {
	require.Equal(t, "zh_female_vv_uranus_bigtts", normaliseTokenHubSeedAudioSpeaker("vivian"))
	require.Equal(t, "zh_female_cancan_uranus_bigtts", normaliseTokenHubSeedAudioSpeaker("serena"))
	require.Equal(t, "zh_male_m191_uranus_bigtts", normaliseTokenHubSeedAudioSpeaker("ryan"))
	require.Equal(t, "zh_male_m191_uranus_bigtts", normaliseTokenHubSeedAudioSpeaker("uncle_fu"))
}

func TestManagedAudioRetries429005AndSanitizesSubmitErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	prevWait := managedAudioRetryWait
	managedAudioRetryWait = func(ctx context.Context, _ int) error { return ctx.Err() }
	t.Cleanup(func() { managedAudioRetryWait = prevWait })

	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"429005","message":"concurrency limit reached and queueing disabled"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"data":{"status":2,"audio":"https://media.example/ok.mp3"},"extra_info":{"usage_characters":6}}`)
	}))
	defer upstream.Close()

	info := &relaycommon.RelayInfo{
		OriginModelName: "minimax-speech-2.8-turbo",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_retry_429"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ChannelBaseUrl:    upstream.URL,
			ApiKey:            "sk-tokenhub-test",
			UpstreamModelName: "minimax-speech-2.8-turbo",
		},
	}
	payload := []byte(`{"model":"minimax-speech-2.8-turbo","text":"你好","voice_setting":{"voice_id":"male-qn-qingse"},"output_format":"url"}`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", bytes.NewReader(payload))

	adaptor := &ManagedAudioTaskAdaptor{}
	adaptor.Init(info)
	adaptor.body = payload
	resp, err := adaptor.DoRequest(c, info, bytes.NewReader(payload))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.EqualValues(t, 3, hits.Load())

	msg, code, status := SanitizeManagedAudioSubmitError(http.StatusTooManyRequests, []byte(`{"error":{"code":"429005","message":"concurrency limit reached and queueing disabled"}}`))
	require.Equal(t, "当前语音服务并发已满，本次未扣费，请稍后重试", msg)
	require.Equal(t, "audio_rate_limited", code)
	require.Equal(t, http.StatusTooManyRequests, status)

	msg450, _, _ := SanitizeManagedAudioSubmitError(http.StatusBadGateway, []byte(`{"error":{"code":"502001","message":"seedaudio api status 403, body: {\"code\":45000030,\"message\":\"extract request resource id: fail to convert model to resource_id\"}"}}`))
	require.Contains(t, msg450, "无法匹配当前模型资源")

	msg504, _, _ := SanitizeManagedAudioSubmitError(http.StatusGatewayTimeout, []byte(`{"error":{"code":"504001","message":"The upstream response timed out. Please retry.","type":"CodeGatewayTimeout"}}`))
	require.Contains(t, msg504, "上游响应超时")

	for _, authStatus := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		msgAuth, codeAuth, statusAuth := SanitizeManagedAudioSubmitError(authStatus, []byte(`{"error":{"message":"invalid upstream credential"}}`))
		require.Equal(t, "audio_provider_error", codeAuth)
		require.Equal(t, http.StatusBadGateway, statusAuth)
		require.Equal(t, relaycommon.ManagedAudioInternalTaskPublicMessage, msgAuth)
	}
}

func TestSelfHostedQwen3TTSForwardsRefTextAndLanguage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := `{"model":"qwen3-tts-beeftv","input":"欢迎使用","voice":"auto","instructions":"温柔自然","ref_text":"这是参考音频文字","language":"Chinese","metadata":{"references":[{"audio_url":"https://media.example.com/ref.wav"}]}}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("managed_media_operation", "synthesize")
	info := &relaycommon.RelayInfo{
		OriginModelName: service.SelfHostedQwen3TTSModel,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_q3_ref_text"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeOpenAI,
			ChannelBaseUrl:    "https://h3-gateway.example.com",
			ApiKey:            "gw-token",
			UpstreamModelName: service.SelfHostedQwen3TTSModel,
		},
	}
	a := &ManagedAudioTaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))

	var wire map[string]any
	require.NoError(t, common.Unmarshal(a.body, &wire))
	require.Equal(t, "auto", wire["voice"])
	require.Equal(t, "这是参考音频文字", wire["ref_text"])
	require.Equal(t, "Chinese", wire["language"])
	// Base zero-shot voice-cloning route does not accept instructions; omit when ref_audio is present.
	_, hasInstrWithRef := wire["instructions"]
	require.False(t, hasInstrWithRef)

	// Without reference audio, instructions must still be forwarded to CustomVoice.
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader(`{"model":"qwen3-tts-beeftv","input":"欢迎使用","voice":"vivian","instructions":"温柔自然"}`))
	c2.Request.Header.Set("Content-Type", "application/json")
	c2.Set("managed_media_operation", "synthesize")
	a2 := &ManagedAudioTaskAdaptor{}
	a2.Init(info)
	require.Nil(t, a2.ValidateRequestAndSetAction(c2, info))
	var wire2 map[string]any
	require.NoError(t, common.Unmarshal(a2.body, &wire2))
	require.Equal(t, "温柔自然", wire2["instructions"])
}
