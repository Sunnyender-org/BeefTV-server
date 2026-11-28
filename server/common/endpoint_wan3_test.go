package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWan3CatalogAdvertisesVideoEndpoint(t *testing.T) {
	types := GetEndpointTypesByChannelType(constant.ChannelTypeAli, "wan3.0-video")
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, types)
	info, ok := GetDefaultEndpointInfo(types[0])
	require.True(t, ok)
	require.Equal(t, "/v1/videos", info.Path)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, GetEndpointTypesByChannelType(constant.ChannelTypeAli, "qwen-plus"))
}
