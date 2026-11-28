package hailuo

import (
	"github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestClientEnvelopeKeepsProviderOptions(t *testing.T) {
	raw, err := rc.NormalizeVideoRequest(map[string]any{"model": "MiniMax-Hailuo-02", "input": map[string]any{"prompt": "cat"}, "parameters": map[string]any{"duration": 5, "aspect_ratio": "16:9", "resolution": "720P"}})
	require.NoError(t, err)
	data, err := common.Marshal(raw)
	require.NoError(t, err)
	var req rc.TaskSubmitReq
	require.NoError(t, common.Unmarshal(data, &req))
	payload, err := (&TaskAdaptor{}).convertToRequestPayload(&req, &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "MiniMax-Hailuo-02"}})
	require.NoError(t, err)
	require.Equal(t, "720P", payload.Resolution)
}
