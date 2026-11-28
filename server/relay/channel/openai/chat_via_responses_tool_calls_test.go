package openai

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOaiResponsesToChatStreamHandlerEmitsToolIdentityOnlyOnAnnouncement(t *testing.T) {
	fixture, err := os.ReadFile("testdata/workbuddy_cpa_tool_call_fragments.sse")
	require.NoError(t, err)

	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:       types.RelayFormatOpenAI,
		IsStream:          true,
		ClientWantsStream: true,
		StartTime:         time.Now(),
		OriginModelName:   "gpt-fixture",
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(string(fixture)))}

	usage, relayErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)

	var toolDeltas []gjson.Result
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		tool := gjson.Get(data, "choices.0.delta.tool_calls.0")
		if tool.Exists() {
			toolDeltas = append(toolDeltas, tool)
		}
	}

	require.Len(t, toolDeltas, 3)
	require.Equal(t, int64(0), toolDeltas[0].Get("index").Int())
	require.Equal(t, "call_fixture", toolDeltas[0].Get("id").String())
	require.Equal(t, "Bash", toolDeltas[0].Get("function.name").String())
	for _, delta := range toolDeltas[1:] {
		require.Equal(t, int64(0), delta.Get("index").Int())
		require.False(t, delta.Get("id").Exists(), "argument deltas must not repeat tool call id: %s", delta.Raw)
		require.False(t, delta.Get("function.name").Exists(), "argument deltas must not repeat or clear tool name: %s", delta.Raw)
	}
}

func TestOaiResponsesStreamToChatNonStreamHandlerRejectsEmptyToolName(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		StartTime:       time.Now(),
		OriginModelName: "gpt-fixture",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_empty","type":"function_call","call_id":"call_empty","name":"","arguments":"{}"}}`,
		`data: {"type":"response.completed","response":{"id":"resp_fixture","model":"gpt-fixture","status":"completed"}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	usage, relayErr := OaiResponsesStreamToChatNonStreamHandler(c, info, resp)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.Contains(t, relayErr.Error(), "empty name")
	require.Empty(t, recorder.Body.String())
}

func TestOaiResponsesToChatStreamHandlerKeepsParallelToolCallsSeparatedByOutputIndex(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:       types.RelayFormatOpenAI,
		IsStream:          true,
		ClientWantsStream: true,
		StartTime:         time.Now(),
		OriginModelName:   "gpt-fixture",
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":1,"item":{"id":"fc_bash","type":"function_call","call_id":"call_bash","name":"Bash","arguments":""}}`,
		`data: {"type":"response.output_item.added","output_index":2,"item":{"id":"fc_write","type":"function_call","call_id":"call_write","name":"Write","arguments":""}}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"path\":\"proof.txt\","}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"command\":\"printf '并行'\"}"}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"\"content\":\"完成\"}"}`,
		`data: {"type":"response.completed","response":{"id":"resp_fixture","model":"gpt-fixture","status":"completed"}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	usage, relayErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)

	argumentsByIndex := map[int64]string{}
	identityCountByIndex := map[int64]int{}
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		tool := gjson.Get(data, "choices.0.delta.tool_calls.0")
		if !tool.Exists() {
			continue
		}
		idx := tool.Get("index").Int()
		argumentsByIndex[idx] += tool.Get("function.arguments").String()
		if tool.Get("id").Exists() {
			identityCountByIndex[idx]++
		}
	}

	require.Equal(t, map[int64]string{
		0: `{"command":"printf '并行'"}`,
		1: `{"path":"proof.txt","content":"完成"}`,
	}, argumentsByIndex)
	require.Equal(t, map[int64]int{0: 1, 1: 1}, identityCountByIndex)
}

func TestOaiResponsesToChatStreamHandlerRejectsIncompleteToolArgumentsAtTerminal(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:       types.RelayFormatOpenAI,
		IsStream:          true,
		ClientWantsStream: true,
		StartTime:         time.Now(),
		OriginModelName:   "gpt-fixture",
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_bad","type":"function_call","call_id":"call_bad","name":"Bash","arguments":""}}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"command\":\"unterminated"}`,
		`data: {"type":"response.completed","response":{"id":"resp_fixture","model":"gpt-fixture","status":"completed"}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	usage, relayErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.Contains(t, relayErr.Error(), "invalid JSON arguments")
	require.NotContains(t, recorder.Body.String(), `"finish_reason":"tool_calls"`)
	require.NotContains(t, recorder.Body.String(), "data: [DONE]")
}

func TestOaiResponsesToChatStreamHandlerRejectsEmptyToolNameAtTerminal(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:       types.RelayFormatOpenAI,
		IsStream:          true,
		ClientWantsStream: true,
		StartTime:         time.Now(),
		OriginModelName:   "gpt-fixture",
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	body := strings.Join([]string{
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_empty","type":"function_call","call_id":"call_empty","name":"","arguments":""}}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}`,
		`data: {"type":"response.completed","response":{"id":"resp_fixture","model":"gpt-fixture","status":"completed"}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	usage, relayErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, usage)
	require.NotNil(t, relayErr)
	require.Contains(t, relayErr.Error(), "empty name")
	require.NotContains(t, recorder.Body.String(), `"finish_reason":"tool_calls"`)
	require.NotContains(t, recorder.Body.String(), "data: [DONE]")
}

func TestOaiResponsesStreamToChatNonStreamHandlerBuildsOneCompleteToolCall(t *testing.T) {
	fixture, err := os.ReadFile("testdata/workbuddy_cpa_tool_call_fragments.sse")
	require.NoError(t, err)

	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		StartTime:       time.Now(),
		OriginModelName: "gpt-fixture",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(string(fixture)))}

	usage, relayErr := OaiResponsesStreamToChatNonStreamHandler(c, info, resp)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)
	require.Equal(t, "chat.completion", gjson.Get(recorder.Body.String(), "object").String())
	require.Equal(t, "tool_calls", gjson.Get(recorder.Body.String(), "choices.0.finish_reason").String())
	toolCalls := gjson.Get(recorder.Body.String(), "choices.0.message.tool_calls").Array()
	require.Len(t, toolCalls, 1)
	require.Equal(t, "call_fixture", toolCalls[0].Get("id").String())
	require.Equal(t, "Bash", toolCalls[0].Get("function.name").String())
	require.Equal(t, `{"command":"printf '你好 \"world\"'"}`, toolCalls[0].Get("function.arguments").String())
	require.False(t, toolCalls[0].Get("index").Exists(), "non-stream tool_calls elements must not expose delta indexes")
}

func TestOaiResponsesStreamToChatNonStreamHandlerUsesTerminalOutputFallback(t *testing.T) {
	c, recorder := newResponsesRiskTestContext()
	c.Set("risk_visible_warning", "")
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		StartTime:       time.Now(),
		OriginModelName: "gpt-fixture",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-fixture"},
	}
	body := strings.Join([]string{
		`data: {"type":"response.completed","response":{"id":"resp_fixture","model":"gpt-fixture","status":"completed","output":[{"id":"fc_write","type":"function_call","call_id":"call_write","name":"Write","arguments":"{\"path\":\"proof.txt\",\"content\":\"完成\"}"}]}}`,
		`data: [DONE]`,
	}, "\n\n")
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}

	usage, relayErr := OaiResponsesStreamToChatNonStreamHandler(c, info, resp)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)
	require.Equal(t, "tool_calls", gjson.Get(recorder.Body.String(), "choices.0.finish_reason").String())
	require.Equal(t, "call_write", gjson.Get(recorder.Body.String(), "choices.0.message.tool_calls.0.id").String())
	require.Equal(t, "Write", gjson.Get(recorder.Body.String(), "choices.0.message.tool_calls.0.function.name").String())
	require.Equal(t, `{"path":"proof.txt","content":"完成"}`, gjson.Get(recorder.Body.String(), "choices.0.message.tool_calls.0.function.arguments").String())
}
