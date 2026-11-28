package openaicompat

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestResponsesResponseToChatCompletionsMergesFragmentedToolCallsByCallID(t *testing.T) {
	resp := &dto.OpenAIResponsesResponse{
		Model: "gpt-fixture",
		Output: []dto.ResponsesOutput{
			{Type: "function_call", ID: "fc_bash_0", CallId: "call_bash", Name: "Bash", Arguments: `{"command":"printf `},
			{Type: "function_call", ID: "fc_bash_1", CallId: "call_bash", Name: "", Arguments: `'你好 \"world\"'"}`},
			{Type: "function_call", ID: "fc_write", CallId: "call_write", Name: "Write", Arguments: `{"path":"proof.txt","content":"完成"}`},
		},
	}

	got, _, err := ResponsesResponseToChatCompletionsResponse(resp, "chatcmpl-fixture")
	require.NoError(t, err)
	require.Len(t, got.Choices, 1)

	var toolCalls []dto.ToolCallResponse
	require.NoError(t, common.Unmarshal(got.Choices[0].Message.ToolCalls, &toolCalls))
	require.Len(t, toolCalls, 2)
	require.Equal(t, "call_bash", toolCalls[0].ID)
	require.Equal(t, "Bash", toolCalls[0].Function.Name)
	require.Equal(t, `{"command":"printf '你好 \"world\"'"}`, toolCalls[0].Function.Arguments)
	var bashArguments map[string]any
	require.NoError(t, common.Unmarshal([]byte(toolCalls[0].Function.Arguments), &bashArguments))
	require.Equal(t, "call_write", toolCalls[1].ID)
	require.Equal(t, "Write", toolCalls[1].Function.Name)
	var writeArguments map[string]any
	require.NoError(t, common.Unmarshal([]byte(toolCalls[1].Function.Arguments), &writeArguments))
}

func TestResponsesResponseToChatCompletionsMergesLongBashArgumentsAcrossManyFragments(t *testing.T) {
	argumentsBytes, err := common.Marshal(map[string]any{
		"command":                   "printf '" + strings.Repeat("x", 512) + "'",
		"dangerouslyDisableSandbox": false,
		"description":               "长参数",
	})
	require.NoError(t, err)
	arguments := string(argumentsBytes)
	cuts := []int{0, 47, 139, 311, len(arguments)}
	outputs := make([]dto.ResponsesOutput, 0, len(cuts)-1)
	for i := 0; i < len(cuts)-1; i++ {
		name := ""
		if i == 0 {
			name = "Bash"
		}
		outputs = append(outputs, dto.ResponsesOutput{
			Type:      "function_call",
			ID:        "fc_bash_fragment",
			CallId:    "call_bash_fragment",
			Name:      name,
			Arguments: arguments[cuts[i]:cuts[i+1]],
		})
	}

	got, _, err := ResponsesResponseToChatCompletionsResponse(&dto.OpenAIResponsesResponse{
		Model:  "gpt-fixture",
		Output: outputs,
	}, "chatcmpl-fixture")
	require.NoError(t, err)

	var toolCalls []dto.ToolCallResponse
	require.NoError(t, common.Unmarshal(got.Choices[0].Message.ToolCalls, &toolCalls))
	require.Len(t, toolCalls, 1)
	require.Equal(t, "call_bash_fragment", toolCalls[0].ID)
	require.Equal(t, "Bash", toolCalls[0].Function.Name)
	require.Equal(t, arguments, toolCalls[0].Function.Arguments)
}

func TestResponsesResponseToChatCompletionsRejectsIncompleteToolCalls(t *testing.T) {
	tests := []struct {
		name   string
		output dto.ResponsesOutput
		want   string
	}{
		{
			name:   "empty name",
			output: dto.ResponsesOutput{Type: "function_call", CallId: "call_empty", Arguments: `{}`},
			want:   "empty name",
		},
		{
			name:   "invalid arguments",
			output: dto.ResponsesOutput{Type: "function_call", CallId: "call_bad", Name: "Bash", Arguments: `{"command":"unterminated`},
			want:   "invalid JSON arguments",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, usage, err := ResponsesResponseToChatCompletionsResponse(&dto.OpenAIResponsesResponse{
				Model:  "gpt-fixture",
				Output: []dto.ResponsesOutput{test.output},
			}, "chatcmpl-fixture")
			require.ErrorContains(t, err, test.want)
			require.Nil(t, got)
			require.Nil(t, usage)
		})
	}
}
