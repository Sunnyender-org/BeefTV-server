package openai

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/stretchr/testify/require"
)

func TestCodexEmptyCompletionBecomesFailure(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := newResponsesRelayInfo(true)
	info.RequestHeaders = map[string]string{"User-Agent": "Codex Desktop/0.154.0"}
	body := "data: " + `{"type":"response.created","response":{"id":"resp_empty","output":[]}}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"id":"resp_empty","status":"completed","output":[],"usage":{"input_tokens":11506,"output_tokens":0,"total_tokens":11506}}}` + "\n\n"
	usage, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	require.Equal(t, 502, apiErr.StatusCode)
	require.Equal(t, 11506, usage.PromptTokens, "retain upstream usage evidence")
	require.Contains(t, recorder.Body.String(), `"type":"response.failed"`)
	require.NotContains(t, recorder.Body.String(), `"type":"response.completed"`)
	require.Equal(t, 1, strings.Count(recorder.Body.String(), `"type":"response.failed"`))
}

func TestCodexEmptyCompletionPreservesValidOutputAndPrewarm(t *testing.T) {
	for _, name := range []string{"text_delta", "tool_item", "terminal_tool", "compaction", "prewarm", "non_codex", "no_usage", "nonzero_usage", "incomplete"} {
		t.Run(name, func(t *testing.T) {
			info := newResponsesRelayInfo(true)
			info.RequestHeaders = map[string]string{"User-Agent": "codex_cli_rs/0.154"}
			event := dto.ResponsesStreamResponse{Type: "response.completed", Response: &dto.OpenAIResponsesResponse{Usage: &dto.Usage{}}}
			seen := false
			switch name {
			case "text_delta", "tool_item":
				seen = true
			case "terminal_tool":
				event.Response.Output = []dto.ResponsesOutput{{Type: "function_call", Name: "write_stdin", CallId: "c1"}}
			case "compaction":
				info.RelayMode = relayconstant.RelayModeResponsesCompact
			case "prewarm":
				disabled := false
				info.Request = &dto.OpenAIResponsesRequest{Generate: &disabled}
			case "non_codex":
				info.RequestHeaders = nil
			case "no_usage":
				event.Response.Usage = nil
			case "nonzero_usage":
				event.Response.Usage.OutputTokens = 3
			case "incomplete":
				event.Type = "response.incomplete"
			}
			require.False(t, isEmptyCodexCompletion(info, event, seen))
		})
	}
}
