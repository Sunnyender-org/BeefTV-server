package tencent

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func tokenHubAudioTestInfo(model string, mode int) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayMode:       mode,
		OriginModelName: model,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiType:           constant.APITypeTencent,
			ChannelBaseUrl:    TokenHubBaseURL,
			ApiKey:            "sk-tokenhub-test",
			UpstreamModelName: model,
		},
	}
}

func TestBuildTokenHubSpeechRequest(t *testing.T) {
	speed := 1.2
	info := tokenHubAudioTestInfo("minimax-speech-2.8-hd", relayconstant.RelayModeAudioSpeech)

	t.Run("maps the openai speech request", func(t *testing.T) {
		got, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{
			Model: "minimax-speech-2.8-hd", Input: "你好世界", Voice: "male-qn-qingse",
			Speed: &speed, ResponseFormat: "mp3",
		})
		require.NoError(t, err)
		require.Equal(t, "hex", got.OutputFormat, "audio must come back in the body, not as a temporary url")
		require.Equal(t, "mp3", got.AudioSetting.Format)
		require.Equal(t, "male-qn-qingse", got.VoiceSetting.VoiceID)
		require.Equal(t, speed, *got.VoiceSetting.Speed)
	})

	t.Run("metadata overrides upstream-only fields", func(t *testing.T) {
		got, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{
			Model: "minimax-speech-2.8-hd", Input: "hi", Voice: "v",
			Metadata: json.RawMessage(`{"voice_setting":{"voice_id":"v","emotion":"happy"},"language_boost":"Chinese"}`),
		})
		require.NoError(t, err)
		require.Equal(t, "happy", got.VoiceSetting.Emotion)
		require.Equal(t, "Chinese", got.LanguageBoost)
	})

	t.Run("voice is required", func(t *testing.T) {
		_, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{Model: "minimax-speech-2.8-hd", Input: "hi"})
		require.ErrorContains(t, err, "voice is required")
	})

	t.Run("empty text is rejected", func(t *testing.T) {
		_, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{Model: "minimax-speech-2.8-hd", Input: "  ", Voice: "v"})
		require.ErrorContains(t, err, "input text is required")
	})

	t.Run("too long text is rejected", func(t *testing.T) {
		_, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{
			Model: "minimax-speech-2.8-hd", Input: strings.Repeat("字", tokenHubMaxTTSChars+1), Voice: "v",
		})
		require.ErrorContains(t, err, "shorter than")
	})

	t.Run("a different model family is refused", func(t *testing.T) {
		_, err := buildTokenHubSpeechRequest(info, dto.AudioRequest{Model: "gpt-4o-audio", Input: "hi", Voice: "v"})
		require.ErrorContains(t, err, "not a TokenHub MiniMax speech model")
	})
}

func TestBuildTokenHubMusicRequest(t *testing.T) {
	info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)

	t.Run("prompt maps to the music prompt", func(t *testing.T) {
		got, err := buildTokenHubMusicRequest(info, dto.AudioRequest{Model: "minimax-music-v3.0", Input: "轻快的钢琴"})
		require.NoError(t, err)
		require.Equal(t, "轻快的钢琴", got.Prompt)
		require.Equal(t, "hex", got.OutputFormat)
	})

	t.Run("lyrics arrive through metadata", func(t *testing.T) {
		got, err := buildTokenHubMusicRequest(info, dto.AudioRequest{
			Model:    "minimax-music-v3.0",
			Metadata: json.RawMessage(`{"lyrics":"[Verse]\nhello"}`),
		})
		require.NoError(t, err)
		require.Equal(t, "[Verse]\nhello", got.Lyrics)
	})

	t.Run("instrumental still needs a prompt", func(t *testing.T) {
		_, err := buildTokenHubMusicRequest(info, dto.AudioRequest{
			Model: "minimax-music-v3.0", Metadata: json.RawMessage(`{"is_instrumental":true}`),
		})
		require.ErrorContains(t, err, "input (prompt) is required")
	})

	t.Run("nothing to generate is refused", func(t *testing.T) {
		_, err := buildTokenHubMusicRequest(info, dto.AudioRequest{Model: "minimax-music-v3.0"})
		require.ErrorContains(t, err, "is required for music generation")
	})
}

func TestTokenHubAudioGetRequestURL(t *testing.T) {
	adaptor := &TokenHubAdaptor{}
	cases := []struct {
		model string
		mode  int
		want  string
	}{
		{"minimax-speech-2.8-hd", relayconstant.RelayModeAudioSpeech, wandTTSPath},
		{"minimax-speech-2.8-turbo", relayconstant.RelayModeAudioSpeech, wandTTSPath},
		{"seed-audio-1.0", relayconstant.RelayModeAudioSpeech, wandSeedAudioTTSPath},
		{"custom-model-sa-1.0", relayconstant.RelayModeAudioSpeech, wandSeedAudioTTSPath},
		{"minimax-music-v3.0", relayconstant.RelayModeAudioSpeech, wandMusicPath},
		{"hy-asr-3.0-preview", relayconstant.RelayModeAudioTranscription, wandASRPath},
	}
	for _, tc := range cases {
		url, err := adaptor.GetRequestURL(tokenHubAudioTestInfo(tc.model, tc.mode))
		require.NoError(t, err)
		require.Equal(t, TokenHubBaseURL+tc.want, url, tc.model)
	}
}

func TestHandleTokenHubAudioResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	audioBytes := []byte("fake-mp3-bytes")
	body := `{"data":{"audio":"` + hex.EncodeToString(audioBytes) + `","status":2},` +
		`"extra_info":{"usage_characters":123,"audio_format":"mp3"},"base_resp":{"status_code":0,"status_msg":"success"}}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := tokenHubAudioTestInfo("minimax-speech-2.8-hd", relayconstant.RelayModeAudioSpeech)

	usageAny, apiErr := handleTokenHubAudioResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.Nil(t, apiErr)
	usage, ok := usageAny.(*dto.Usage)
	require.True(t, ok)
	// Speech is priced per character upstream, so the character count must be
	// what a token-based price multiplies.
	require.Equal(t, 123, usage.PromptTokens)
	require.Equal(t, audioBytes, recorder.Body.Bytes())
	require.Equal(t, "audio/mpeg", recorder.Header().Get("Content-Type"))
}

func TestHandleTokenHubAudioResponseUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := tokenHubAudioTestInfo("minimax-speech-2.8-hd", relayconstant.RelayModeAudioSpeech)

	usageAny, apiErr := handleTokenHubAudioResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"data":{"audio":""},"base_resp":{"status_code":1004,"status_msg":"invalid voice"}}`)),
	}, info)
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "invalid voice")
	require.Empty(t, recorder.Body.Bytes())
}

func tokenHubMultipartContext(t *testing.T, field, filename, content string) *gin.Context {
	t.Helper()
	payload := &bytes.Buffer{}
	writer := multipart.NewWriter(payload)
	part, err := writer.CreateFormFile(field, filename)
	require.NoError(t, err)
	_, err = part.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", bytes.NewReader(payload.Bytes()))
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	return c
}

func TestTokenHubASRRequestBody(t *testing.T) {
	info := tokenHubAudioTestInfo("hy-asr-3.0-preview", relayconstant.RelayModeAudioTranscription)

	t.Run("uploaded audio is base64 encoded", func(t *testing.T) {
		c := tokenHubMultipartContext(t, "file", "meeting.mp3", "audio-bytes")
		reader, err := tokenHubASRRequestBody(c, info, dto.AudioRequest{Model: "hy-asr-3.0-preview", ResponseFormat: "json"})
		require.NoError(t, err)
		raw, err := io.ReadAll(reader)
		require.NoError(t, err)
		var payload tokenHubASRRequest
		require.NoError(t, common.Unmarshal(raw, &payload))
		require.Equal(t, "hy-asr-3.0-preview", payload.Model)
		require.Equal(t, base64.StdEncoding.EncodeToString([]byte("audio-bytes")), payload.Data)
		require.Equal(t, "mp3", payload.VoiceEncodeFormat)
		require.Equal(t, "json", c.GetString("tokenhub_asr_response_format"))
	})

	t.Run("metadata can point at an input url instead", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", nil)
		reader, err := tokenHubASRRequestBody(c, info, dto.AudioRequest{
			Model:    "hy-asr-3.0-preview",
			Metadata: json.RawMessage(`{"input_url":"https://cos.example.com/a.mp4","source":"zh"}`),
		})
		require.NoError(t, err)
		raw, err := io.ReadAll(reader)
		require.NoError(t, err)
		var payload tokenHubASRRequest
		require.NoError(t, common.Unmarshal(raw, &payload))
		require.Equal(t, "https://cos.example.com/a.mp4", payload.InputURL)
		require.Equal(t, "zh", payload.Source)
	})

	t.Run("missing audio is refused", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader(""))
		_, err := tokenHubASRRequestBody(c, info, dto.AudioRequest{Model: "hy-asr-3.0-preview"})
		require.Error(t, err)
	})

	t.Run("unsupported response formats are refused", func(t *testing.T) {
		c := tokenHubMultipartContext(t, "file", "meeting.mp3", "audio-bytes")
		_, err := tokenHubASRRequestBody(c, info, dto.AudioRequest{Model: "hy-asr-3.0-preview", ResponseFormat: "yaml"})
		require.ErrorContains(t, err, "not supported")
	})
}

func TestHandleTokenHubASRResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := `{"id":"th_1","object":"asr.task","status":"completed",` +
		`"output":{"source":"zh","duration_ms":15230,"text":"大家好，欢迎来到今天的会议",` +
		`"sentences":[{"begin_ms":500,"end_ms":3200,"text":"大家好，欢迎来到今天的会议"}]},` +
		`"usage":{"total_token":360}}`

	render := func(t *testing.T, format string) (*httptest.ResponseRecorder, *dto.Usage) {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		info := tokenHubAudioTestInfo("hy-asr-3.0-preview", relayconstant.RelayModeAudioTranscription)
		info.SetEstimatePromptTokens(254)
		usageAny, apiErr := handleTokenHubASRResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(upstream)),
		}, info, format)
		require.Nil(t, apiErr)
		usage, ok := usageAny.(*dto.Usage)
		require.True(t, ok)
		return recorder, usage
	}

	t.Run("json keeps the openai shape and bills the measured duration", func(t *testing.T) {
		recorder, usage := render(t, "json")
		var out dto.AudioResponse
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &out))
		require.Equal(t, "大家好，欢迎来到今天的会议", out.Text)
		require.Equal(t, 254, usage.PromptTokens)
		require.Equal(t, 254, usage.TotalTokens)
	})

	t.Run("text returns plain text", func(t *testing.T) {
		recorder, _ := render(t, "text")
		require.Equal(t, "大家好，欢迎来到今天的会议", recorder.Body.String())
		require.Contains(t, recorder.Header().Get("Content-Type"), "text/plain")
	})

	t.Run("verbose_json keeps segments and duration", func(t *testing.T) {
		recorder, _ := render(t, "verbose_json")
		var out dto.WhisperVerboseJSONResponse
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &out))
		require.Equal(t, "transcribe", out.Task)
		require.Equal(t, "zh", out.Language)
		require.InDelta(t, 15.23, out.Duration, 0.001)
		require.Len(t, out.Segments, 1)
		require.InDelta(t, 0.5, out.Segments[0].Start, 0.001)
		require.InDelta(t, 3.2, out.Segments[0].End, 0.001)
	})

	t.Run("srt renders timestamps", func(t *testing.T) {
		recorder, _ := render(t, "srt")
		require.Contains(t, recorder.Body.String(), "00:00:00,500 --> 00:00:03,200")
	})

	t.Run("an unfinished task is an error", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		info := tokenHubAudioTestInfo("hy-asr-3.0-preview", relayconstant.RelayModeAudioTranscription)
		usageAny, apiErr := handleTokenHubASRResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{"id":"t","status":"in_progress","output":{}}`)),
		}, info, "json")
		require.Nil(t, usageAny)
		require.NotNil(t, apiErr)
		require.Contains(t, apiErr.Error(), "did not complete")
	})
}

func TestHandleTokenHubAudioResponseSurfacesGatewayError(t *testing.T) {
	// Some TokenHub routes answer HTTP 200 with a gateway error envelope; that
	// must be reported as the upstream error, never as "no audio data".
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
	body := `{"error":{"code":"401002","type":"gateway_error","message":"signature verification failed","message_zh":"API Key 不存在或签名校验失败"}}`

	usageAny, apiErr := handleTokenHubAudioResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "401002")
	require.Contains(t, apiErr.Error(), "API Key 不存在或签名校验失败")
	require.NotContains(t, apiErr.Error(), "no audio data")
}

func TestHandleTokenHubAudioResponseReportsStillGenerating(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)

	usageAny, apiErr := handleTokenHubAudioResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"data":{"audio":"","status":1},"base_resp":{"status_code":0}}`)),
	}, info)
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "still generating")
}

func TestHandleTokenHubASRResponseSurfacesGatewayError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := tokenHubAudioTestInfo("hy-asr-3.0-preview", relayconstant.RelayModeAudioTranscription)

	usageAny, apiErr := handleTokenHubASRResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"502001","message_zh":"上游 ASR 引擎返回业务错误"}}`)),
	}, info, "json")
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "502001")
}

func TestBuildTokenHubSeedAudioRequestAndResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	speed := 1.2
	info := tokenHubAudioTestInfo("custom-model-sa-1.0", relayconstant.RelayModeAudioSpeech)

	t.Run("maps openai speech request to seedaudio payload", func(t *testing.T) {
		got, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:          "seed-audio-1.0",
			Input:          "<|用开心的语气说|>你好世界",
			Voice:          "zh_female_cancan_uranus_bigtts",
			Speed:          &speed,
			ResponseFormat: "mp3",
		})
		require.NoError(t, err)
		require.Equal(t, "custom-model-sa-1.0", got.Model)
		require.Equal(t, "<|用开心的语气说|>你好世界", got.TextPrompt)
		require.Equal(t, "hex", got.OutputFormat)
		require.Len(t, got.References, 1)
		require.Equal(t, "zh_female_cancan_uranus_bigtts", got.References[0].Speaker)
		require.NotNil(t, got.AudioConfig)
		require.Equal(t, "mp3", got.AudioConfig.Format)
		require.NotNil(t, got.AudioConfig.SpeechRate)
		require.Equal(t, 20, *got.AudioConfig.SpeechRate)
	})

	t.Run("maps BeefTV OpenAI voice aliases and instructions to seedaudio", func(t *testing.T) {
		defaultSpeed := 1.0
		got, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:          "seed-audio-1.0",
			Input:          "大家好",
			Voice:          "alloy",
			Instructions:   "用开心的语气说",
			Speed:          &defaultSpeed,
			ResponseFormat: "aac",
		})
		require.NoError(t, err)
		require.Equal(t, "用开心的语气说：“大家好”", got.TextPrompt)
		require.Equal(t, "zh_female_cancan_uranus_bigtts", got.Voice)
		require.Len(t, got.References, 1)
		require.Equal(t, "zh_female_cancan_uranus_bigtts", got.References[0].Speaker)
		require.Equal(t, "mp3", got.AudioConfig.Format)
		require.NotNil(t, got.AudioConfig.SpeechRate)
		require.Equal(t, 0, *got.AudioConfig.SpeechRate)

		maleGot, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model: "seed-audio-1.0",
			Input: "你好",
			Voice: "echo",
		})
		require.NoError(t, err)
		require.Equal(t, "zh_male_m191_uranus_bigtts", maleGot.Voice)
		require.Equal(t, "zh_male_m191_uranus_bigtts", maleGot.References[0].Speaker)
	})

	t.Run("accepts reference audio or image in metadata without voice", func(t *testing.T) {
		got, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:    "custom-model-sa-1.0",
			Input:    "参考音色测试",
			Metadata: json.RawMessage(`{"references":[{"audio_url":"https://cos.example.com/ref.wav"}],"audio_config":{"speech_rate":-15,"pitch_rate":0,"enable_subtitle":false}}`),
		})
		require.NoError(t, err)
		require.Equal(t, "zh_female_cancan_uranus_bigtts", got.Voice)
		require.Len(t, got.References, 1)
		require.Empty(t, got.References[0].Speaker)
		require.Equal(t, "https://cos.example.com/ref.wav", got.References[0].AudioURL)
		require.Equal(t, -15, *got.AudioConfig.SpeechRate)
		require.Equal(t, 0, *got.AudioConfig.PitchRate)
		require.False(t, *got.AudioConfig.EnableSubtitle)
	})

	t.Run("converts float multipliers to TokenHub integer speech_rate percentages", func(t *testing.T) {
		for _, tc := range []struct {
			speed float64
			want  int
		}{
			{0.5, -50},
			{0.75, -25},
			{1.0, 0},
			{1.05, 5},
			{1.15, 15},
			{1.18, 18},
			{2.0, 100},
		} {
			sp := tc.speed
			got, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
				Model: "seed-audio-1.0",
				Input: "语速测试",
				Speed: &sp,
			})
			require.NoError(t, err)
			require.NotNil(t, got.AudioConfig.SpeechRate)
			require.Equal(t, tc.want, *got.AudioConfig.SpeechRate, "speed=%v", tc.speed)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(raw), `"speech_rate":`+fmt.Sprintf("%.2f", tc.speed))
		}
		metaGot, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:    "seed-audio-1.0",
			Input:    "元数据倍率测试",
			Metadata: json.RawMessage(`{"audio_config":{"speech_rate":1.15}}`),
		})
		require.NoError(t, err)
		require.NotNil(t, metaGot.AudioConfig.SpeechRate)
		require.Equal(t, 15, *metaGot.AudioConfig.SpeechRate)
	})

	t.Run("supports prompt-only synthesis, MiniMax voice compatibility, and rejects invalid empty reference items or oversize text", func(t *testing.T) {
		promptOnly, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model: "custom-model-sa-1.0",
			Input: "用甜美少女音说：你好呀",
		})
		require.NoError(t, err)
		require.Equal(t, "用甜美少女音说：你好呀", promptOnly.TextPrompt)
		require.Equal(t, "zh_female_vv_uranus_bigtts", promptOnly.Voice)
		require.Len(t, promptOnly.References, 1)
		require.Equal(t, "zh_female_vv_uranus_bigtts", promptOnly.References[0].Speaker)

		minimaxCompat, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model: "custom-model-sa-1.0",
			Input: "@图片1 你好",
			Voice: "male-qn-qingse",
		})
		require.NoError(t, err)
		require.Equal(t, "你好", minimaxCompat.TextPrompt)
		require.Equal(t, "zh_male_m191_uranus_bigtts", minimaxCompat.References[0].Speaker)

		// Preserves @音频1 (and normalizes @Audio2) in prompt and preserves custom/ICL speaker IDs.
		pitch := 3.0
		volume := 1.4
		audioMentionAndICL, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:  "custom-model-sa-1.0",
			Input:  "[@音频1] 他压低声音：别动。@Audio2 回答：好的",
			Voice:  "ICL_uranus_en_female_charlie_tob",
			Pitch:  &pitch,
			Volume: &volume,
		})
		require.NoError(t, err)
		require.Equal(t, "@音频1 他压低声音：别动。@音频2 回答：好的", audioMentionAndICL.TextPrompt)
		require.Equal(t, "ICL_uranus_en_female_charlie_tob", audioMentionAndICL.Voice)
		require.Equal(t, "ICL_uranus_en_female_charlie_tob", audioMentionAndICL.References[0].Speaker)
		require.NotNil(t, audioMentionAndICL.AudioConfig.PitchRate)
		require.Equal(t, 3, *audioMentionAndICL.AudioConfig.PitchRate)
		require.NotNil(t, audioMentionAndICL.AudioConfig.LoudnessRate)
		require.InDelta(t, 1.4, *audioMentionAndICL.AudioConfig.LoudnessRate, 1e-6)

		// Infers female before male for "a female voice" and "女青年".
		femaleInfer, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:        "custom-model-sa-1.0",
			Input:        "Hello there",
			Instructions: "Speak in a warm female voice.",
		})
		require.NoError(t, err)
		require.Equal(t, "zh_female_cancan_uranus_bigtts", femaleInfer.References[0].Speaker)
		require.Equal(t, "Speak in a warm female voice: \"Hello there\"", femaleInfer.TextPrompt)

		zhFemaleInfer, err := buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:        "custom-model-sa-1.0",
			Input:        "你好",
			Instructions: "温柔女青年音色",
		})
		require.NoError(t, err)
		require.Equal(t, "zh_female_cancan_uranus_bigtts", zhFemaleInfer.References[0].Speaker)

		// Style-only prompt with no spoken content is rejected.
		_, err = buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:        "custom-model-sa-1.0",
			Input:        "@图片1",
			Instructions: "用开心的语气说",
		})
		require.ErrorContains(t, err, "input text is required")

		_, err = buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model:    "custom-model-sa-1.0",
			Input:    "你好",
			Metadata: json.RawMessage(`{"references":[{}]}`),
		})
		require.ErrorContains(t, err, "references[0] must specify")
		// The supplier counts UTF-8 bytes: 666 汉字 fit, 667 do not, and the
		// instructions prefix counts toward the same budget.
		_, err = buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model: "custom-model-sa-1.0",
			Input: strings.Repeat("字", 666),
			Voice: "zh_female_cancan_uranus_bigtts",
		})
		require.NoError(t, err)
		_, err = buildTokenHubSeedAudioRequest(info, dto.AudioRequest{Model: "custom-model-sa-1.0", Input: strings.Repeat("字", 667), Voice: "zh_female_cancan_uranus_bigtts"})
		require.EqualError(t, err, seedAudioTextTooLongMessage)
		_, err = buildTokenHubSeedAudioRequest(info, dto.AudioRequest{Model: "custom-model-sa-1.0", Input: strings.Repeat("字", 660), Instructions: "温柔地"})
		require.EqualError(t, err, seedAudioTextWithInstructionsTooLongMessage)

		// On /v1/audio/speech the rejection must reach the caller as a 400 with
		// this copy, not as an internal conversion failure.
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
		_, err = tokenHubSpeechRequestBody(c, info, dto.AudioRequest{Model: "custom-model-sa-1.0", Input: strings.Repeat("字", 667)})
		var apiErr *types.NewAPIError
		require.ErrorAs(t, err, &apiErr)
		message, code, status := service.PreviewRelayErrorForUser(c, apiErr)
		require.Equal(t, http.StatusBadRequest, status)
		require.Equal(t, types.ErrorCodeInvalidRequest, code)
		require.Contains(t, message, seedAudioTextTooLongMessage)
		_, err = buildTokenHubSeedAudioRequest(info, dto.AudioRequest{
			Model: "custom-model-sa-1.0",
			Input: strings.Repeat("a", 2000),
			Voice: "zh_female_cancan_uranus_bigtts",
		})
		require.NoError(t, err)
	})

	t.Run("decodes tts.sa response and bills total_tokens", func(t *testing.T) {
		audioBytes := []byte("seed-audio-mp3-bytes")
		body := `{"request_id":"req_1","id":"th_1","object":"tts.sa","status":"completed",` +
			`"output":{"data":"` + hex.EncodeToString(audioBytes) + `","response_format":"mp3"},` +
			`"usage":{"chars":6,"total_tokens":3139}}`
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		usageAny, apiErr := handleTokenHubAudioResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, info)
		require.Nil(t, apiErr)
		usage, ok := usageAny.(*dto.Usage)
		require.True(t, ok)
		require.Equal(t, 3139, usage.PromptTokens)
		require.Equal(t, 3139, usage.TotalTokens)
		require.Equal(t, audioBytes, recorder.Body.Bytes())
		require.Equal(t, "audio/mpeg", recorder.Header().Get("Content-Type"))
	})
}
