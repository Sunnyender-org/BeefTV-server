package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestTokenHubAudioCatalogEndpoints(t *testing.T) {
	for _, tt := range []struct {
		model    string
		endpoint constant.EndpointType
		path     string
	}{
		{"hy-asr-3.0-preview", constant.EndpointTypeAudioTranscriptions, "/v1/audio/transcriptions"},
		{"minimax-speech-2.8-hd", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"minimax-speech-2.8-turbo", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"seed-audio-1.0", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"custom-model-sa-1.0", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"minimax-music-v3.0", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"minimax-music-v2.6", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"mureka-music-v8", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"mureka-music-v9", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"mureka-music-v9.5", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"vod/MiniMaxMusic/2.6", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"vod/Mureka/song_8", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"vod/Mureka/song_9", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{" HY-ASR-3.0-PREVIEW ", constant.EndpointTypeAudioTranscriptions, "/v1/audio/transcriptions"},
		{"MiniMax-Speech-2.8-HD", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"minimax-speech-2.9", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
		{"minimax-music-v4", constant.EndpointTypeAudioSpeech, "/v1/audio/speech"},
	} {
		t.Run(tt.model, func(t *testing.T) {
			require.Equal(t, []constant.EndpointType{tt.endpoint}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, tt.model))
			info, ok := GetDefaultEndpointInfo(tt.endpoint)
			require.True(t, ok)
			require.Equal(t, EndpointInfo{Path: tt.path, Method: "POST"}, info)
		})
	}
	// Channel-specific defaults must not reinterpret arbitrary provider models.
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, "hunyuan-turbos-latest"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "hy-asr-3.0-preview"))
}
