package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesRequestPreservesCacheAndReasoningDelivery(t *testing.T) {
	raw := []byte(`{"model":"gpt-6-astra","prompt_cache_options":{"ttl":"30m","future_option":false},"stream_options":{"reasoning_summary_delivery":"sequential_cutoff"},"input":[{"type":"configuration_update","reasoning":{"effort":"high"}}],"tools":[{"type":"function","name":"lookup","async":false}]}`)
	var request OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal(raw, &request))
	out, err := common.Marshal(request)
	require.NoError(t, err)
	for _, path := range []string{"prompt_cache_options", "stream_options.reasoning_summary_delivery", "input", "tools"} {
		require.JSONEq(t, gjson.GetBytes(raw, path).Raw, gjson.GetBytes(out, path).Raw, path)
	}
	var absent OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"gpt-6-astra"}`), &absent))
	out, err = common.Marshal(absent)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out, "prompt_cache_options").Exists())
	require.False(t, gjson.GetBytes(out, "stream_options").Exists())
}

func TestResponsesOutputPreservesAsyncPresence(t *testing.T) {
	for _, value := range []string{"true", "false", "null"} {
		t.Run(value, func(t *testing.T) {
			var response OpenAIResponsesResponse
			raw := `{"id":"resp_async","output":[{"type":"function_call","call_id":"call_async","name":"lookup","arguments":"{}","async":` + value + `}]}`
			require.NoError(t, common.UnmarshalJsonStr(raw, &response))
			out, err := common.Marshal(response)
			require.NoError(t, err)
			got := gjson.GetBytes(out, "output.0.async")
			if value == "null" {
				require.False(t, got.Exists())
			} else {
				require.Equal(t, value, got.Raw)
			}
		})
	}
}
