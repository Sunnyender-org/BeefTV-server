package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestSeedancePortraitCatalogAdvertisesVideoEndpoint(t *testing.T) {
	for _, model := range []string{"seedance-2.0-portrait", "seedance-2.5-portrait"} {
		types := GetEndpointTypesByChannelType(constant.ChannelTypeDoubaoVideo, model)
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, types)
		info, ok := GetDefaultEndpointInfo(types[0])
		require.True(t, ok)
		require.Equal(t, "/v1/videos", info.Path)
		require.Equal(t, "POST", info.Method)
	}
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, "gpt-5.5"))
}
