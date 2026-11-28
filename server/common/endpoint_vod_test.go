package common

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestVODWanAndMidjourneyDiscoverTheirActualEndpoints(t *testing.T) {
	for _, name := range []string{"wan3.0-video", "vod/Wan/3.0"} {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, name))
	}
	for _, name := range []string{constant.MidjourneyV82Model, "vod/MJ/v8.2"} {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, GetEndpointTypesByChannelType(constant.ChannelTypeTencent, name))
	}
}
