package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestResponsesOutputUnmarshalArgumentsObject(t *testing.T) {
	var output ResponsesOutput

	err := common.Unmarshal([]byte(`{
		"type": "function_call",
		"id": "fc_1",
		"call_id": "call_1",
		"name": "search",
		"arguments": {"query": "beefapi", "limit": 0}
	}`), &output)

	require.NoError(t, err)
	require.Equal(t, "function_call", output.Type)
	require.Equal(t, `{"query":"beefapi","limit":0}`, output.Arguments)
}

func TestResponsesStreamResponseUnmarshalItemArgumentsObject(t *testing.T) {
	var event ResponsesStreamResponse

	err := common.Unmarshal([]byte(`{
		"type": "response.output_item.done",
		"item": {
			"type": "function_call",
			"id": "fc_1",
			"call_id": "call_1",
			"name": "search",
			"arguments": {"query": "beefapi"}
		}
	}`), &event)

	require.NoError(t, err)
	require.NotNil(t, event.Item)
	require.Equal(t, `{"query":"beefapi"}`, event.Item.Arguments)
}

func TestResponsesOutputUnmarshalArgumentsString(t *testing.T) {
	var output ResponsesOutput

	err := common.Unmarshal([]byte(`{
		"type": "function_call",
		"arguments": "{\"query\":\"beefapi\"}"
	}`), &output)

	require.NoError(t, err)
	require.Equal(t, `{"query":"beefapi"}`, output.Arguments)
}

func TestResponsesOutputPreservesInlineImageGenerationResult(t *testing.T) {
	var output ResponsesOutput
	err := common.Unmarshal([]byte(`{"type":"image_generation_call","result":"AA==","output_format":"png","status":"completed"}`), &output)
	require.NoError(t, err)
	output.Role = "assistant"
	output.Content = []ResponsesOutputContent{{Type: "output_text", Text: "must not leak"}}

	encoded, err := common.Marshal(output)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"image_generation_call","status":"completed","result":"AA==","output_format":"png"}`, string(encoded))
}

func TestResponsesOutputMarshalKeepsEmptyMessageContentArray(t *testing.T) {
	output := ResponsesOutput{
		Type:    "message",
		ID:      "msg_1",
		Status:  "in_progress",
		Role:    "assistant",
		Content: []ResponsesOutputContent{},
	}

	encoded, err := common.Marshal(output)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"content":[]`)
}

func TestResponsesResponseUnmarshalCompletedOutputArgumentsObject(t *testing.T) {
	var event ResponsesStreamResponse

	err := common.Unmarshal([]byte(`{
		"type": "response.completed",
		"response": {
			"id": "resp_1",
			"output": [
				{
					"type": "function_call",
					"id": "fc_1",
					"call_id": "call_1",
					"name": "search",
					"arguments": {"query": "beefapi"}
				}
			],
			"usage": {
				"input_tokens": 11,
				"output_tokens": 7,
				"total_tokens": 18
			}
		}
	}`), &event)

	require.NoError(t, err)
	require.NotNil(t, event.Response)
	require.Len(t, event.Response.Output, 1)
	require.Equal(t, `{"query":"beefapi"}`, event.Response.Output[0].Arguments)
	require.Equal(t, 18, event.Response.Usage.TotalTokens)
}

func TestResponsesOutputRoundTripPreservesNamespace(t *testing.T) {
	// Stream-to-nonstream re-marshal must keep restored Codex identity.
	raw := []byte(`{
		"type": "function_call",
		"id": "fc_1",
		"call_id": "call_1",
		"name": "spawn_agent",
		"namespace": "multi_agent_v1",
		"arguments": "{}",
		"status": "completed"
	}`)
	var output ResponsesOutput
	require.NoError(t, common.Unmarshal(raw, &output))
	require.Equal(t, "spawn_agent", output.Name)
	require.Equal(t, "multi_agent_v1", output.Namespace)

	encoded, err := common.Marshal(output)
	require.NoError(t, err)
	require.Equal(t, "spawn_agent", gjsonGet(encoded, "name"))
	require.Equal(t, "multi_agent_v1", gjsonGet(encoded, "namespace"))
	require.Equal(t, "function_call", gjsonGet(encoded, "type"))
}

// gjsonGet is a tiny local helper so dto tests do not pull in gjson solely for
// one field assertion when encoding/json path is enough via round-trip.
func gjsonGet(data []byte, key string) string {
	var obj map[string]any
	if err := common.Unmarshal(data, &obj); err != nil {
		return ""
	}
	v, _ := obj[key].(string)
	return v
}
