package openaicompat

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsRequestToResponsesKeepsToolResultContinuationCallID(t *testing.T) {
	assistant := dto.Message{Role: "assistant", Content: nil}
	assistant.SetToolCalls([]dto.ToolCallResponse{
		{
			ID:   "call_continue",
			Type: "function",
			Function: dto.FunctionResponse{
				Name:      "Write",
				Arguments: `{"path":"proof.txt","content":"完成"}`,
			},
		},
	})
	request := &dto.GeneralOpenAIRequest{
		Model: "gpt-fixture",
		Messages: []dto.Message{
			{Role: "user", Content: "write proof"},
			assistant,
			{Role: "tool", ToolCallId: "call_continue", Content: "ok"},
		},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(request)
	require.NoError(t, err)

	var input []map[string]any
	require.NoError(t, common.Unmarshal(got.Input, &input))
	require.Equal(t, "function_call", gjson.GetBytes(got.Input, "2.type").String())
	require.Equal(t, "call_continue", gjson.GetBytes(got.Input, "2.call_id").String())
	require.Equal(t, "Write", gjson.GetBytes(got.Input, "2.name").String())
	require.Equal(t, "function_call_output", gjson.GetBytes(got.Input, "3.type").String())
	require.Equal(t, "call_continue", gjson.GetBytes(got.Input, "3.call_id").String())
}
