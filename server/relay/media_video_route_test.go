package relay

import (
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestManagedVideoRouteRejectsBinaryOnlyEnginesBeforePaidCreate(t *testing.T) {
	for _, kind := range []int{constant.ChannelTypeVertexAi, constant.ChannelTypeGemini, constant.ChannelTypeSora, constant.ChannelTypeOpenAI} {
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: kind, ChannelBaseUrl: "https://unverified.example"}, OriginModelName: "opaque-model"}
		require.Error(t, validateManagedVideoRoute(info))
	}
	for _, kind := range []int{constant.ChannelTypeDoubaoVideo, constant.ChannelTypeTencent, constant.ChannelTypeGrokBuild, constant.ChannelTypeFal} {
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: kind}, OriginModelName: "opaque-model"}
		require.NoError(t, validateManagedVideoRoute(info))
	}
}
