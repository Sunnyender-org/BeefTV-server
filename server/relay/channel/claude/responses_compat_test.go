package claude

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type failingCompactionFlushWriter struct {
	gin.ResponseWriter
}

func (f failingCompactionFlushWriter) FlushError() error {
	return errors.New("downstream compact flush failed")
}

func TestClaudeResponsesStreamHandlerKeepsTerminalUsageAfterClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	clientContext, cancelClient := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(clientContext)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:       constant.ChannelTypeCursorAgent,
		UpstreamModelName: "claude-sonnet-4-6",
	}}
	info.EnableUpstreamDrainAfterClientDisconnect()

	pr, pw := io.Pipe()
	resp := &http.Response{Body: pr}
	go func() {
		_, _ = fmt.Fprintln(pw, `data: {"type":"message_start","message":{"id":"msg_drain","model":"claude-sonnet-4-6","usage":{"input_tokens":100,"output_tokens":0,"cache_read_input_tokens":40,"cache_creation_input_tokens":10}}}`)
		deadline := time.Now().Add(time.Second)
		for !info.HasUpstreamSemanticOutput() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		cancelClient()
		_, _ = fmt.Fprintln(pw, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":100,"output_tokens":7,"cache_read_input_tokens":40,"cache_creation_input_tokens":10}}`)
		_, _ = fmt.Fprintln(pw, `data: {"type":"message_stop"}`)
		_, _ = fmt.Fprintln(pw, "data: [DONE]")
		_ = pw.Close()
	}()

	usage, apiErr := ClaudeResponsesStreamHandler(c, resp, info)
	require.Nil(t, apiErr)
	require.Equal(t, 150, usage.PromptTokens)
	require.Equal(t, 7, usage.CompletionTokens)
	require.Equal(t, 157, usage.TotalTokens)
	require.Equal(t, 40, usage.PromptTokensDetails.CachedTokens)
	require.Equal(t, 10, usage.PromptTokensDetails.CachedCreationTokens)
	require.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
}

func TestRequestResponses2ClaudeMessageConvertsCodexResponsesInput(t *testing.T) {
	stream := true
	req := dto.OpenAIResponsesRequest{
		Model:  "claude-sonnet-4-6",
		Stream: &stream,
		Input: []byte(`[
			{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"inspect the file"}]},
			{"role":"user","content":[{"type":"input_text","text":"read package.json"}]},
			{"type":"function_call","call_id":"call_1","name":"Read","arguments":"{\"file_path\":\"package.json\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"{\"name\":\"demo\"}"}
		]`),
		Tools:      []byte(`[{"type":"function","function":{"name":"Read","description":"read file","parameters":{"type":"object","properties":{"file_path":{"type":"string"}}}}}]`),
		ToolChoice: []byte(`{"type":"function","name":"Read"}`),
	}

	claudeReq, err := RequestResponses2ClaudeMessage(nil, req)
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet-4-6", claudeReq.Model)
	require.NotNil(t, claudeReq.Stream)
	require.True(t, *claudeReq.Stream)
	require.Len(t, claudeReq.Messages, 3)
	require.Equal(t, "read package.json", claudeReq.Messages[0].GetStringContent())
	tools, err := common.Any2Type[[]dto.Tool](claudeReq.Tools)
	require.NoError(t, err)
	require.Len(t, tools, 1)
	require.Equal(t, "Read", tools[0].Name)
	toolChoice, err := common.Any2Type[*dto.ClaudeToolChoice](claudeReq.ToolChoice)
	require.NoError(t, err)
	require.Equal(t, "tool", toolChoice.Type)
	require.Equal(t, "Read", toolChoice.Name)

	assistantContent, ok := claudeReq.Messages[1].Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, assistantContent, 1)
	require.Equal(t, "tool_use", assistantContent[0].Type)
	require.Equal(t, "call_1", assistantContent[0].Id)
	require.Equal(t, "Read", assistantContent[0].Name)

	toolResultContent, ok := claudeReq.Messages[2].Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, toolResultContent, 1)
	require.Equal(t, "tool_result", toolResultContent[0].Type)
	require.Equal(t, "call_1", toolResultContent[0].ToolUseId)
}

func TestRequestResponses2ClaudeMessageKeepsCompactionSummary(t *testing.T) {
	req := dto.OpenAIResponsesRequest{
		Model: "kimi-k3",
		Input: []byte(`[
			{"type":"compaction","encrypted_content":"kept the auth fix"},
			{"role":"user","content":[{"type":"input_text","text":"continue"}]}
		]`),
	}
	claudeReq, err := RequestResponses2ClaudeMessage(nil, req)
	require.NoError(t, err)
	require.NotEmpty(t, claudeReq.Messages)
	joined := claudeReq.Messages[0].GetStringContent()
	require.Contains(t, joined, "kept the auth fix")
	require.Contains(t, joined, "continue")
}

func TestRequestResponses2ClaudeMessageMovesDeveloperRoleToSystem(t *testing.T) {
	req := dto.OpenAIResponsesRequest{
		Model: "claude-sonnet-4-6",
		Input: []byte(`[
			{"role":"developer","content":[{"type":"input_text","text":"follow developer rule"}]},
			{"role":"user","content":[{"type":"input_text","text":"hi"}]}
		]`),
	}

	claudeReq, err := RequestResponses2ClaudeMessage(nil, req)
	require.NoError(t, err)

	system := claudeReq.ParseSystem()
	require.Len(t, system, 1)
	require.Equal(t, "follow developer rule", system[0].GetText())
	require.Len(t, claudeReq.Messages, 1)
	require.Equal(t, "user", claudeReq.Messages[0].Role)
	require.Equal(t, "hi", claudeReq.Messages[0].GetStringContent())
}

func TestRequestResponses2ClaudeMessagePreservesMixedFileContent(t *testing.T) {
	req := dto.OpenAIResponsesRequest{
		Model: "claude-sonnet-4-6",
		Input: []byte(`[
			{"role":"user","content":[
				{"type":"input_text","text":"summarize it"},
				{"type":"input_file","filename":"spec.pdf","file_url":"JVBERi0xLjQK"}
			]}
		]`),
	}

	claudeReq, err := RequestResponses2ClaudeMessage(nil, req)
	require.NoError(t, err)
	require.Len(t, claudeReq.Messages, 1)

	content, ok := claudeReq.Messages[0].Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, content, 2)
	require.Equal(t, "text", content[0].Type)
	require.Equal(t, "summarize it", content[0].GetText())
	require.Equal(t, "document", content[1].Type)
	require.NotNil(t, content[1].Source)
	require.Equal(t, "application/pdf", content[1].Source.MediaType)
	require.Equal(t, "JVBERi0xLjQK", content[1].Source.Data)
}

func TestClaudeResponsesStreamHandlerEmitsResponseCompleted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("risk_visible_warning", "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：暴力内容。")

	upstream := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":11,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":11,"output_tokens":3}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-6"}}

	usage, err := ClaudeResponsesStreamHandler(c, resp, info)
	require.Nil(t, err)
	require.Equal(t, 11, usage.PromptTokens)
	require.Equal(t, 3, usage.CompletionTokens)

	body := w.Body.String()
	require.Contains(t, body, "event: response.created")
	require.Contains(t, body, `"status":"in_progress"`)
	require.Contains(t, body, `"output":[]`)
	require.NotContains(t, body, `"output":null`)
	require.NotContains(t, body, `"input_tokens_details":null`)
	require.Contains(t, body, `"output_tokens_details":`)
	require.Contains(t, body, `"sequence_number":0`)
	require.Contains(t, body, "event: response.output_text.delta")
	require.Contains(t, body, "event: response.completed")
	require.Contains(t, body, `"status":"completed"`)
	require.Contains(t, body, "BeefAPI 风控提醒")
	require.Less(t, strings.Index(body, "BeefAPI 风控提醒"), strings.Index(body, "hello"))

	var completedSeen bool
	for _, block := range strings.Split(body, "\n\n") {
		if strings.Contains(block, "event: response.completed") {
			completedSeen = true
			data := strings.TrimSpace(strings.TrimPrefix(strings.Split(block, "data: ")[1], ""))
			var payload map[string]any
			require.NoError(t, common.Unmarshal([]byte(data), &payload))
			require.Equal(t, "response.completed", payload["type"])
		}
	}
	require.True(t, completedSeen)
}

func TestClaudeResponsesStreamHandlerMapsThinkingToReasoningSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	upstream := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_thinking","type":"message","role":"assistant","model":"grok-4.6","usage":{"input_tokens":9,"output_tokens":0}}}`,
		``,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"checking sources"}}`,
		``,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		``,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"answer"}}`,
		``,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":9,"output_tokens":5}}`,
		``,
		`data: {"type":"message_stop"}`,
		``,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-4.6"}}

	_, err := ClaudeResponsesStreamHandler(c, resp, info)
	require.Nil(t, err)
	body := w.Body.String()
	require.Contains(t, body, "event: response.reasoning_summary_part.added")
	require.Contains(t, body, "event: response.reasoning_summary_text.delta")
	require.Contains(t, body, `"delta":"checking sources"`)
	require.Contains(t, body, "event: response.reasoning_summary_text.done")
	require.Contains(t, body, "event: response.reasoning_summary_part.done")
	require.Contains(t, body, `"type":"reasoning"`)
	require.Contains(t, body, `"summary":[{"type":"summary_text","text":"checking sources"}]`)
	require.Contains(t, body, "event: response.output_text.delta")
	require.Less(t, strings.Index(body, "response.reasoning_summary_text.delta"), strings.Index(body, "response.output_text.delta"))
}

func TestClaudeResponsesStreamHandlerEmitsEmptyFunctionArgumentsOnAdded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	upstream := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"grok-4.6","usage":{"input_tokens":11,"output_tokens":0}}}`,
		``,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_1","name":"read_file","input":{}}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"probe.txt\"}"}}`,
		``,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`data: {"type":"message_stop"}`,
		``,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-4.6"}}

	_, err := ClaudeResponsesStreamHandler(c, resp, info)
	require.Nil(t, err)
	body := w.Body.String()
	require.Contains(t, body, "event: response.output_item.added")
	require.Contains(t, body, `"arguments":""`)
	require.Contains(t, body, `"arguments":"{\"path\":\"probe.txt\"}"`)
	require.Contains(t, body, `"parallel_tool_calls":true`)
	require.NotContains(t, body, `"parallel_tool_calls":false`)
	require.NotContains(t, body, `"role":""`)
	require.NotContains(t, body, `"content":null`)
	require.NotContains(t, body, `"quality":""`)
	require.NotContains(t, body, `"prompt_tokens"`)

	sequence := 0
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: {") {
			continue
		}
		var event map[string]any
		require.NoError(t, common.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		require.Equal(t, float64(sequence), event["sequence_number"])
		sequence++
	}
	require.Greater(t, sequence, 1)
}

func TestClaudeResponsesHandlerReturnsCompletedResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("risk_visible_warning", "【BeefAPI 风控提醒】你的请求触发了平台内容安全策略，类别：暴力内容。")

	text := "hello"
	body := `{
		"id":"msg_1",
		"type":"message",
		"role":"assistant",
		"model":"claude-sonnet-4-6",
		"content":[{"type":"text","text":"hello"}],
		"usage":{"input_tokens":7,"output_tokens":2}
	}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-6"}}

	usage, err := ClaudeResponsesHandler(c, resp, info)
	require.Nil(t, err)
	require.Equal(t, 7, usage.PromptTokens)
	require.Equal(t, 2, usage.CompletionTokens)

	var payload map[string]any
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, "response", payload["object"])
	require.Equal(t, "completed", payload["status"])
	require.Equal(t, "claude-sonnet-4-6", payload["model"])
	outputs, ok := payload["output"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, outputs)
	first, ok := outputs[0].(map[string]any)
	require.True(t, ok)
	content, ok := first["content"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, content)
	firstContent, ok := content[0].(map[string]any)
	require.True(t, ok)
	gotText, _ := firstContent["text"].(string)
	require.Contains(t, gotText, "BeefAPI 风控提醒")
	require.Contains(t, gotText, text)
	require.Less(t, strings.Index(gotText, "BeefAPI 风控提醒"), strings.Index(gotText, text))
}

func TestClaudeResponsesCompactionHandlerReturnsCompactionObject(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
	body := `{
		"id":"msg_compact",
		"type":"message",
		"role":"assistant",
		"model":"kimi-k3",
		"content":[{"type":"text","text":"kept the auth fix"}],
		"stop_reason":"end_turn",
		"usage":{"input_tokens":11,"output_tokens":4}
	}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	usage, err := ClaudeResponsesCompactionHandler(c, resp, &relaycommon.RelayInfo{})
	require.Nil(t, err)
	require.Equal(t, 11, usage.InputTokens)
	require.Equal(t, 4, usage.OutputTokens)

	var payload map[string]any
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, "response.compaction", payload["object"])
	require.Equal(t, "msg_compact", payload["id"])
	outputs, ok := payload["output"].([]any)
	require.True(t, ok)
	require.Len(t, outputs, 1)
	item, ok := outputs[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "compaction", item["type"])
	require.Equal(t, "kept the auth fix", item["encrypted_content"])
}

func TestClaudeResponsesCompactionHandlerRejectsEmptyOrIncompleteSummary(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "empty summary",
			body: `{"id":"msg_empty","type":"message","content":[],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":0}}`,
		},
		{
			name: "max tokens",
			body: `{"id":"msg_truncated","type":"message","content":[{"type":"text","text":"partial"}],"stop_reason":"max_tokens","usage":{"input_tokens":4,"output_tokens":4096}}`,
		},
		{
			name: "tool use",
			body: `{"id":"msg_tool","type":"message","content":[{"type":"text","text":"partial"}],"stop_reason":"tool_use","usage":{"input_tokens":4,"output_tokens":2}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(test.body)),
			}
			usage, apiErr := ClaudeResponsesCompactionHandler(c, resp, &relaycommon.RelayInfo{})
			require.Nil(t, usage)
			require.NotNil(t, apiErr)
			require.Empty(t, w.Body.String())
		})
	}
}

func TestClaudeResponsesCompactionHandlerRejectsTextualToolCallMarkup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_compact_tool_markup",
			"type":"message",
			"content":[{"type":"text","text":"<|open|>tools<|sep|><|open|>call tool=\"shell\" index=\"1\"<|sep|>"}],
			"stop_reason":"end_turn",
			"usage":{"input_tokens":12,"output_tokens":3}
		}`)),
	}

	usage, apiErr := ClaudeResponsesCompactionStreamHandler(c, resp, &relaycommon.RelayInfo{})
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "tool-call control sequence")
	require.Empty(t, w.Body.String())
}

func TestResponsesCompactionInstructionForbidsExternalTranscriptInspection(t *testing.T) {
	require.Contains(t, ResponsesCompactionInstruction, "included inline in this request")
	require.Contains(t, ResponsesCompactionInstruction, "Do not call tools")
	require.Contains(t, ResponsesCompactionInstruction, "transcript stores")
}

func TestValidateCompactionSummaryTextAllowsQuotedToolMarkers(t *testing.T) {
	require.NoError(t, ValidateCompactionSummaryText(
		"Fixed the <tool_call> parser; the original error contained <|open|>tools<|sep|> markup.",
	))
}

func TestWriteResponsesCompactionStreamRejectsTextualToolCallMarkup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainImmediately()

	usage, apiErr := WriteResponsesCompactionStream(
		c,
		info,
		"resp_kiro_markup",
		"claude-sonnet-4-6",
		"<tool_call>{\"name\":\"shell\"}</tool_call>",
		&dto.Usage{InputTokens: 12, OutputTokens: 3},
	)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "tool-call control sequence")
	require.False(t, info.HasUpstreamSemanticOutput())
	require.Empty(t, w.Body.String())
}

func TestClaudeResponsesCompactionStreamHandlerMarksUsageBeforeDownstreamFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Writer = failingCompactionFlushWriter{ResponseWriter: c.Writer}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{}
	info.EnableUpstreamDrainAfterClientDisconnect()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_compact_v2",
			"type":"message",
			"content":[{"type":"text","text":"kept the auth fix"}],
			"stop_reason":"end_turn",
			"usage":{"input_tokens":12,"output_tokens":3}
		}`)),
	}

	usage, apiErr := ClaudeResponsesCompactionStreamHandler(c, resp, info)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.True(t, info.HasUpstreamSemanticOutput())
}

func TestAnthropicAdaptorSupportsRemoteCompactionV2Trigger(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		RelayMode:         relayconstant.RelayModeResponses,
		IsStream:          true,
		ClientWantsStream: true,
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-6"},
	}
	stream := true
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:  "claude-sonnet-4-6",
		Stream: &stream,
		Input: []byte(`[
			{"role":"user","content":[{"type":"input_text","text":"keep the patch"}]},
			{"type":"compaction_trigger"}
		]`),
		Tools: []byte(`[{"type":"function","name":"shell_command"}]`),
	})
	require.NoError(t, err)
	claudeReq := converted.(*dto.ClaudeRequest)
	require.NotNil(t, claudeReq.Stream)
	require.False(t, *claudeReq.Stream)
	require.Nil(t, claudeReq.Tools)
	require.False(t, info.IsStream)
	require.True(t, IsResponsesRemoteCompactionV2(c))
	require.Len(t, claudeReq.Messages, 1)
	require.Contains(t, claudeReq.Messages[0].GetStringContent(), ResponsesCompactionInstruction)

	usage, apiErr := (&Adaptor{}).DoResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(`{
			"id":"msg_claude_compact_v2",
			"type":"message",
			"model":"claude-sonnet-4-6",
			"content":[{"type":"text","text":"kept the auth fix"}],
			"stop_reason":"end_turn",
			"usage":{"input_tokens":12,"output_tokens":3}
		}`)),
	}, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	body := w.Body.String()
	require.Equal(t, 1, strings.Count(body, `"type":"response.output_item.done"`))
	require.Contains(t, body, `"type":"compaction"`)
	require.NotContains(t, body, `"type":"message"`)
}

func TestUsageFromClaudeUsageFallsBackWhenUpstreamInputIsZero(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	info.SetEstimatePromptTokens(321)

	usage := usageFromClaudeUsage(&dto.ClaudeUsage{OutputTokens: 7}, info)

	require.Equal(t, 321, usage.PromptTokens)
	require.Equal(t, 321, usage.InputTokens)
	require.Equal(t, 7, usage.CompletionTokens)
	require.Equal(t, 328, usage.TotalTokens)
}

func TestUsageFromClaudeUsageDoesNotEstimateCacheOnlyInput(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	info.SetEstimatePromptTokens(999)

	usage := usageFromClaudeUsage(&dto.ClaudeUsage{
		OutputTokens:             7,
		CacheReadInputTokens:     101,
		CacheCreationInputTokens: 13,
	}, info)

	require.Equal(t, 114, usage.PromptTokens)
	require.Equal(t, 101, usage.PromptTokensDetails.CachedTokens)
	require.Equal(t, 13, usage.PromptTokensDetails.CachedCreationTokens)
	require.Equal(t, 121, usage.TotalTokens)
}

func TestCursorHarnessResponsesToolTurnDefersOutputOnlyUsage(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:       constant.ChannelTypeCursorAgent,
		UpstreamModelName: "claude-sonnet-4-6",
	}}
	info.SetEstimatePromptTokens(999)
	raw := &dto.ClaudeUsage{InputTokens: 100, CacheReadInputTokens: 80, OutputTokens: 7}

	usage := deferCursorHarnessResponsesUsage(info, true, usageFromClaudeUsage(raw, info))

	require.Zero(t, usage.PromptTokens)
	require.Zero(t, usage.CompletionTokens)
	require.Zero(t, usage.TotalTokens)
	require.Equal(t, dto.UsageSourceCursorHarnessDeferred, usage.UsageSource)
}

func TestCursorHarnessResponsesStreamToolTurnForcesDeferredUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:       constant.ChannelTypeCursorAgent,
		UpstreamModelName: "claude-sonnet-4-6",
	}}
	info.SetEstimatePromptTokens(456)
	state := newClaudeResponsesStreamState(c, info)
	state.hasToolUse = true
	state.mergeClaudeUsage(&dto.ClaudeUsage{OutputTokens: 9})

	require.NoError(t, state.complete(c))
	require.Zero(t, state.usage.PromptTokens)
	require.Zero(t, state.usage.CompletionTokens)
	require.Zero(t, state.usage.TotalTokens)
	require.Equal(t, dto.UsageSourceCursorHarnessDeferred, state.usage.UsageSource)
}

func TestClaudeResponsesStreamCompletionFallsBackWhenUpstreamInputIsZero(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-4.6"}}
	info.SetEstimatePromptTokens(456)
	state := newClaudeResponsesStreamState(c, info)
	state.mergeClaudeUsage(&dto.ClaudeUsage{OutputTokens: 9})

	require.NoError(t, state.complete(c))
	require.Equal(t, 456, state.usage.PromptTokens)
	require.Equal(t, 456, state.usage.InputTokens)
	require.Equal(t, 9, state.usage.CompletionTokens)
	require.Equal(t, 465, state.usage.TotalTokens)
}

func TestClaudeResponsesStreamMergePreservesCacheAcrossOutputOnlyDelta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-4.6"}}
	info.SetEstimatePromptTokens(999)
	state := newClaudeResponsesStreamState(c, info)

	state.mergeClaudeUsage(&dto.ClaudeUsage{
		CacheReadInputTokens:     101,
		CacheCreationInputTokens: 13,
	})
	state.mergeClaudeUsage(&dto.ClaudeUsage{OutputTokens: 7})

	require.Equal(t, 114, state.usage.PromptTokens)
	require.Equal(t, 101, state.usage.PromptTokensDetails.CachedTokens)
	require.Equal(t, 13, state.usage.PromptTokensDetails.CachedCreationTokens)
	require.NotNil(t, state.usage.InputTokensDetails)
	require.Equal(t, 101, state.usage.InputTokensDetails.CachedTokens)
	require.Equal(t, 13, state.usage.InputTokensDetails.CachedCreationTokens)
	require.Equal(t, 7, state.usage.CompletionTokens)
	require.Equal(t, 121, state.usage.TotalTokens)
}
