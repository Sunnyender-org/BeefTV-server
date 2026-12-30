package tencent

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Advertised audio controls must match what the native builders accept.
func TestManagedAudioCapabilityMatchesNativeValidation(t *testing.T) {
	run := func(upstream, operation, body string) ([]byte, error) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("model_mapping", `{"opaque":"`+upstream+`"}`)
		c.Set("managed_media_operation", operation)
		info := tokenHubAudioTestInfo("opaque", relayconstant.RelayModeVideoSubmit)
		if strings.HasPrefix(upstream, "vod/") {
			info.ApiKey = "vod|123|test-id|test-secret"
			info.PriceData = types.PriceData{UsePrice: true, ModelPrice: 1.9}
		}
		info.ChannelType = constant.ChannelTypeTencent
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
		a := &ManagedAudioTaskAdaptor{}
		a.Init(info)
		if err := a.ValidateRequestAndSetAction(c, info); err != nil {
			return nil, err.Error
		}
		reader, err := a.BuildRequestBody(c, info)
		if err != nil {
			return nil, err
		}
		return io.ReadAll(reader)
	}

	speech := service.ManagedAudioCapability(constant.ChannelTypeTencent, "minimax-speech-2.8-hd")
	require.Equal(t, []string{"mp3"}, speech.OutputFormats)
	require.Equal(t, []string{"voice", "speed", "pitch", "volume", "emotion"}, speech.Options)
	require.True(t, speech.Controls["voice"].Required)
	raw, err := run("minimax-speech-2.8-hd", "synthesize", `{"input":"hello","voice":" speaker ","speed":0.5,"pitch":-2,"volume":1.5,"response_format":"flac","metadata":{"emotion":"happy"}}`)
	require.NoError(t, err)
	require.Equal(t, "speaker", gjson.GetBytes(raw, "voice_setting.voice_id").String())
	require.Equal(t, 0.5, gjson.GetBytes(raw, "voice_setting.speed").Float())
	require.Equal(t, int64(-2), gjson.GetBytes(raw, "voice_setting.pitch").Int())
	require.Equal(t, 1.5, gjson.GetBytes(raw, "voice_setting.vol").Float())
	require.Equal(t, "happy", gjson.GetBytes(raw, "voice_setting.emotion").String())
	require.Equal(t, "flac", gjson.GetBytes(raw, "audio_setting.format").String())

	// Managed envelope must decode all advertised speech controls end-to-end.
	_, speechDecoded, _, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"ref-speech-1","media_type":"audio","model":"opaque","operation":"synthesize","input":{"prompt":"hello"},"options":{"voice":"speaker","speed":1.1,"pitch":3,"volume":1.2,"emotion":"calm"}}`))
	require.NoError(t, err)
	raw, err = run("minimax-speech-2.8-hd", "synthesize", string(speechDecoded))
	require.NoError(t, err)
	require.Equal(t, "calm", gjson.GetBytes(raw, "voice_setting.emotion").String())
	require.Equal(t, "mp3", gjson.GetBytes(raw, "audio_setting.format").String())

	_, err = run("minimax-speech-2.8-hd", "synthesize", `{"input":"hello"}`)
	require.Error(t, err, "voice is required")
	_, err = run("minimax-speech-2.8-hd", "synthesize", `{"input":"hello","voice":"speaker","instructions":"calm"}`)
	require.Error(t, err, "instructions are not supported")
	_, err = run("minimax-speech-2.8-hd", "synthesize", `{"input":"hello","voice":"speaker","metadata":{"references":[{"image_url":"https://media.example/ref.png"}]}}`)
	require.Error(t, err, "references are not supported on minimax-speech")

	seedAudio := service.ManagedAudioCapability(constant.ChannelTypeTencent, "custom-model-sa-1.0")
	require.Equal(t, seedAudio, service.ManagedAudioCapability(constant.ChannelTypeTencent, "seed-audio-1.0"))
	require.Equal(t, []string{"mp3"}, seedAudio.OutputFormats)
	require.Equal(t, []string{"image", "audio"}, seedAudio.ReferenceKinds)
	require.Equal(t, []string{"voice", "speed", "pitch", "volume", "instructions"}, seedAudio.Options)
	require.Equal(t, 2000, seedAudio.PromptMaxChars)
	require.False(t, seedAudio.Controls["voice"].Required)
	raw, err = run("custom-model-sa-1.0", "synthesize", `{"input":"hello","voice":" zh_female_cancan_uranus_bigtts ","speed":1.2,"pitch":2,"volume":1.3}`)
	require.NoError(t, err)
	require.Equal(t, "zh_female_cancan_uranus_bigtts", gjson.GetBytes(raw, "voice").String())
	require.Equal(t, "zh_female_cancan_uranus_bigtts", gjson.GetBytes(raw, "references.0.speaker").String())
	require.Equal(t, int64(20), gjson.GetBytes(raw, "audio_config.speech_rate").Int())
	require.Equal(t, int64(2), gjson.GetBytes(raw, "audio_config.pitch_rate").Int())
	require.Equal(t, 1.3, gjson.GetBytes(raw, "audio_config.loudness_rate").Float())
	require.Equal(t, "mp3", gjson.GetBytes(raw, "audio_config.format").String())
	raw, err = run("custom-model-sa-1.0", "synthesize", `{"input":"用沉稳男声说：你好世界"}`)
	require.NoError(t, err)
	require.Equal(t, "zh_male_m191_uranus_bigtts", gjson.GetBytes(raw, "voice").String())
	require.Equal(t, "zh_male_m191_uranus_bigtts", gjson.GetBytes(raw, "references.0.speaker").String())
	require.Equal(t, "用沉稳男声说：你好世界", gjson.GetBytes(raw, "text_prompt").String())
	raw, err = run("custom-model-sa-1.0", "synthesize", `{"input":"@图片1 你好","instructions":"温柔地说","metadata":{"references":[{"image_url":"https://media.example/ref.png"}]}}`)
	require.NoError(t, err)
	require.Equal(t, "zh_female_cancan_uranus_bigtts", gjson.GetBytes(raw, "voice").String())
	require.Equal(t, "", gjson.GetBytes(raw, "references.0.speaker").String())
	require.Equal(t, "https://media.example/ref.png", gjson.GetBytes(raw, "references.0.image_url").String())
	require.Equal(t, "温柔地说：“你好”", gjson.GetBytes(raw, "text_prompt").String())
	_, seedBadEmotion, _, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"ref-seed-bad","media_type":"audio","model":"opaque","operation":"synthesize","input":{"prompt":"hello"},"options":{"emotion":"happy"}}`))
	require.NoError(t, err)
	_, err = run("custom-model-sa-1.0", "synthesize", string(seedBadEmotion))
	require.ErrorContains(t, err, "emotion")

	music := service.ManagedAudioCapability(constant.ChannelTypeTencent, "minimax-music-v3.0")
	require.Equal(t, 3500, music.Controls["lyrics"].MaxChars)
	require.Equal(t, music.PromptMaxChars, 2000)
	raw, err = run("minimax-music-v3.0", "generate", `{"input":"piano","metadata":{"lyrics":"`+strings.Repeat("a", 3500)+`"}}`)
	require.NoError(t, err)
	require.Equal(t, "mp3", gjson.GetBytes(raw, "audio_setting.format").String())
	_, err = run("minimax-music-v3.0", "generate", `{"input":"piano","metadata":{"lyrics":"`+strings.Repeat("a", 3501)+`"}}`)
	require.Error(t, err)
	_, err = run("minimax-music-v3.0", "generate", `{"input":"`+strings.Repeat("a", 2001)+`"}`)
	require.Error(t, err)
	_, thBadSampleRate, _, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"ref-th-bad","media_type":"audio","model":"opaque","operation":"generate","input":{"prompt":"piano"},"options":{"sample_rate":44100}}`))
	require.NoError(t, err)
	_, err = run("minimax-music-v3.0", "generate", string(thBadSampleRate))
	require.ErrorContains(t, err, "sample_rate")

	require.True(t, service.ManagedAudioCapability(constant.ChannelTypeTencent, "vod/Mureka/song_9").Controls["lyrics"].Required)
	vodMiniMaxCap := service.ManagedAudioCapability(constant.ChannelTypeTencent, "vod/MiniMaxMusic/2.6")
	require.False(t, vodMiniMaxCap.Controls["lyrics"].Required)
	require.Equal(t, []string{"mp3"}, vodMiniMaxCap.OutputFormats)
	_, musicDecoded, _, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"ref-music-1","media_type":"audio","model":"opaque","operation":"generate","input":{"prompt":"piano"},"options":{"lyrics":"[Verse]\nHello","is_instrumental":false,"sample_rate":44100,"bitrate":256000}}`))
	require.NoError(t, err)
	raw, err = run("vod/MiniMaxMusic/2.6", "generate", string(musicDecoded))
	require.NoError(t, err)
	require.JSONEq(t, `{"lyrics":"[Verse]\nHello","is_instrumental":false,"sample_rate":44100,"bitrate":256000}`, gjson.GetBytes(raw, "AdditionalParameters").String())
	_, murekaBadSampleRate, _, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"ref-mureka-bad","media_type":"audio","model":"opaque","operation":"generate","input":{"prompt":"piano"},"options":{"lyrics":"hello","sample_rate":44100}}`))
	require.NoError(t, err)
	_, err = run("vod/Mureka/song_9", "generate", string(murekaBadSampleRate))
	require.ErrorContains(t, err, "sample_rate")
}
