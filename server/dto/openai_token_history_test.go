package dto

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestResponsesTokenMetaIncludesNativeClientHistory(t *testing.T) {
	for name, item := range map[string]string{
		"assistant":         `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"HISTORY_MARKER"}]}`,
		"function":          `{"type":"function_call","name":"read_file","arguments":"{\"path\":\"HISTORY_MARKER\"}"}`,
		"function-result":   `{"type":"function_call_output","call_id":"call_1","output":"HISTORY_MARKER"}`,
		"custom":            `{"type":"custom_tool_call","name":"apply_patch","input":"HISTORY_MARKER"}`,
		"custom-result":     `{"type":"custom_tool_call_output","call_id":"call_2","output":"HISTORY_MARKER"}`,
		"reasoning-summary": `{"type":"reasoning","summary":[{"type":"summary_text","text":"HISTORY_MARKER"}],"encrypted_content":"OPAQUE_NOT_TEXT"}`,
	} {
		t.Run(name, func(t *testing.T) {
			request := OpenAIResponsesRequest{Input: []byte(`[{"role":"user","content":"current question"},` + item + `]`)}
			meta := request.GetTokenCountMeta()
			require.Contains(t, meta.CombineText, "current question")
			require.Contains(t, meta.CombineText, "HISTORY_MARKER")
			require.NotContains(t, meta.CombineText, "OPAQUE_NOT_TEXT")
		})
	}
}

func TestResponsesToolResultTokenMetaSeparatesMedia(t *testing.T) {
	image := "data:image/png;base64," + strings.Repeat("A", 4096)
	payload, err := common.Marshal([]any{map[string]any{"type": "function_call_output", "call_id": "call_1", "output": []any{
		map[string]string{"type": "input_text", "text": "TOOL_RESULT_TEXT"},
		map[string]any{"type": "input_image", "image_url": map[string]string{"url": image}, "detail": "high"},
		map[string]string{"type": "input_file", "file_data": "data:application/pdf;base64,BBBB", "filename": "fixture.pdf"},
	}}})
	require.NoError(t, err)
	meta := (&OpenAIResponsesRequest{Input: payload}).GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "TOOL_RESULT_TEXT")
	require.NotContains(t, meta.CombineText, strings.Repeat("A", 128))
	require.Len(t, meta.Files, 2)
	require.Equal(t, image, meta.Files[0].Source.GetRawData())
	require.Equal(t, "high", meta.Files[0].Detail)
}

func TestChatTokenMetaIncludesAssistantToolCallsWithoutContent(t *testing.T) {
	request := GeneralOpenAIRequest{Messages: []Message{{Role: "assistant", ToolCalls: []byte(`[{"type":"function","function":{"name":"read_file","arguments":"{\"path\":\"HISTORY_MARKER\"}"}}]`)}}}
	meta := request.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "read_file")
	require.Contains(t, meta.CombineText, "HISTORY_MARKER")
}
