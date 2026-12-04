package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestSeedAudio15CatalogEndpoints(t *testing.T) {
	volcChannels := []int{constant.ChannelTypeVolcEngine, constant.ChannelTypeDoubaoVideo}
	audioModels := []string{
		"seed-audio-1.5",
		" SEED-AUDIO-1.5 ",
		"seed-audio-1.5-stem-separation",
		"seed-audio-1.5-video-dubbing",
		"dola-seed-audio-1-5-261128",
		"DOLA-SEED-AUDIO-1-5-261128",
		"doubao-seed-audio-1-5-261128",
	}
	for _, chType := range volcChannels {
		for _, m := range audioModels {
			require.Equal(t,
				[]constant.EndpointType{constant.EndpointTypeAudioSpeech},
				GetEndpointTypesByChannelType(chType, m),
				"channel=%d model=%s", chType, m,
			)
		}
		for _, m := range []string{"seed-audio-1.5-video-translation", " SEED-AUDIO-1.5-VIDEO-TRANSLATION "} {
			require.Equal(t,
				[]constant.EndpointType{constant.EndpointTypeOpenAIVideo},
				GetEndpointTypesByChannelType(chType, m),
				"channel=%d model=%s", chType, m,
			)
		}
	}

	// Trimmed and case-insensitive Seedream models on VolcEngine stay image-only.
	for _, m := range []string{
		"dola-seedream-5-0-flash-260915",
		" DOLA-SEEDREAM-5-0-FLASH-260915 ",
		" dola-seedream-5-5-261028 ",
		"dola-seedream-5-0-pro-260628",
	} {
		require.Equal(t,
			[]constant.EndpointType{constant.EndpointTypeImageGeneration},
			GetEndpointTypesByChannelType(constant.ChannelTypeVolcEngine, m),
			"model=%s", m,
		)
	}

	// Unrelated channels must not reinterpret non-matching models.
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "seed-audio-1.5"))
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeVolcEngine, "doubao-chat"))
}
