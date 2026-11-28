package ali

import (
	"github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWanOpenAISizeMapsToNativeSize(t *testing.T) {
	var wire []byte
	for _, size := range []string{"1280x720", "1280*720"} {
		payload, err := (&TaskAdaptor{}).convertToAliRequest(&rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}}, rc.TaskSubmitReq{Model: "wan2.5-t2v-preview", Prompt: "cat", Size: size, Seconds: "5"})
		require.NoError(t, err)
		data, err := common.Marshal(payload)
		require.NoError(t, err)
		if wire == nil {
			wire = data
		} else {
			require.JSONEq(t, string(wire), string(data))
		}
		require.Equal(t, "1280*720", payload.Parameters.Size)
	}
}

func TestWanExplicitZeroValuesReachUpstream(t *testing.T) {
	var payload AliVideoRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"wan","parameters":{"seed":0,"prompt_extend":false,"watermark":false,"audio":false}}`), &payload))
	data, err := common.Marshal(payload)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, common.Unmarshal(data, &wire))
	params := wire["parameters"].(map[string]any)
	require.EqualValues(t, 0, params["seed"])
	require.Equal(t, false, params["prompt_extend"])
	require.Equal(t, false, params["watermark"])
	require.Equal(t, false, params["audio"])
	var absent AliVideoParameters
	data, err = common.Marshal(absent)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(data))
}

func TestWanEnvelopeResolutionAudioAndRatio(t *testing.T) {
	for _, model := range []string{"wan2.5-i2v-preview", "wan2.5-t2v-preview"} {
		raw, err := rc.NormalizeVideoRequest(map[string]any{"model": model, "input": map[string]any{"prompt": "cat"}, "parameters": map[string]any{"duration": 5, "resolution_name": "720P", "aspect_ratio": "9:16", "generate_audio": false}})
		require.NoError(t, err)
		data, err := common.Marshal(raw)
		require.NoError(t, err)
		var req rc.TaskSubmitReq
		require.NoError(t, common.Unmarshal(data, &req))
		payload, err := (&TaskAdaptor{}).convertToAliRequest(&rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}}, req)
		require.NoError(t, err)
		require.NotNil(t, payload.Parameters.Audio)
		require.False(t, *payload.Parameters.Audio)
		if model == "wan2.5-t2v-preview" {
			require.Equal(t, "720*1280", payload.Parameters.Size)
		} else {
			require.Equal(t, "720P", payload.Parameters.Resolution)
		}
	}
}
