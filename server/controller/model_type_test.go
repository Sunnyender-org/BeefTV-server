package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestResolveDeclaredModelType(t *testing.T) {
	cases := []struct {
		name  string
		entry dto.OpenAIModels
		want  string
	}{
		{
			name: "3d endpoint overrides video_capabilities",
			entry: dto.OpenAIModels{
				Id:                     "hy-3d-3.6",
				SupportedEndpointTypes: []constant.EndpointType{"3d"},
				VideoCapabilities:      map[string]any{"endpoint": "/v1/3d/tasks"},
			},
			want: "3d",
		},
		{
			name: "wand previs is classified as 3d",
			entry: dto.OpenAIModels{
				Id:                     "wand-vega-previs-1.0-flash",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo},
				VideoCapabilities:      map[string]any{"previs": map[string]any{"outputsBlender": true}},
			},
			want: "3d",
		},
		{
			name: "upscale media capability is tool",
			entry: dto.OpenAIModels{
				Id:                     "flashvsr-plus-beeftv",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo},
				MediaCapabilities: map[string]dto.MediaTaskCapability{
					"upscale": {Operations: []string{"upscale"}},
				},
			},
			want: "tool",
		},
		{
			name: "dedicated video tool is tool",
			entry: dto.OpenAIModels{
				Id:                     "video-subtitle-erase",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo},
				MediaCapabilities: map[string]dto.MediaTaskCapability{
					"video": {Operations: []string{"subtitle_erase"}},
				},
			},
			want: "tool",
		},
		{
			name: "dedicated audio tool is tool",
			entry: dto.OpenAIModels{
				Id:                     "seed-audio-1.5-stem-separation",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeAudioSpeech},
				MediaCapabilities: map[string]dto.MediaTaskCapability{
					"audio": {Operations: []string{"stem_separation"}},
				},
			},
			want: "tool",
		},
		{
			name: "speech synthesis is audio",
			entry: dto.OpenAIModels{
				Id:                     "minimax-speech-2.8-hd",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeAudioSpeech},
				MediaCapabilities: map[string]dto.MediaTaskCapability{
					"audio": {Operations: []string{"synthesize"}},
				},
			},
			want: "audio",
		},
		{
			name: "transcription endpoint is audio",
			entry: dto.OpenAIModels{
				Id:                     "hy-asr-3.0-preview",
				SupportedEndpointTypes: []constant.EndpointType{"audio.transcriptions"},
			},
			want: "audio",
		},
		{
			name: "image generation is image",
			entry: dto.OpenAIModels{
				Id:                     "dola-seedream-5-5-261028",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeImageGeneration},
			},
			want: "image",
		},
		{
			name: "video generation is video",
			entry: dto.OpenAIModels{
				Id:                     "seedance-2.0-fast",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo},
			},
			want: "video",
		},
		{
			name: "chat model is text",
			entry: dto.OpenAIModels{
				Id:                     "deepseek-v4.1-flash",
				SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI},
			},
			want: "text",
		},
		{
			name: "unknown endpoint stays empty instead of defaulting to text",
			entry: dto.OpenAIModels{
				Id:                     "future-world-model",
				SupportedEndpointTypes: []constant.EndpointType{"world-sim"},
			},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := tc.entry
			applyDeclaredModelType(&entry)
			require.Equal(t, tc.want, entry.ModelType)
		})
	}
}
