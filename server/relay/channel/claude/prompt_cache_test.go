package claude

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestOpenAIClaudePromptCacheAdaptorBoundaries(t *testing.T) {
	for _, wire := range []string{"chat", "responses"} {
		t.Run(wire, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeResponses}
			var converted any
			var err error
			adaptor := &Adaptor{}
			if wire == "chat" {
				var request dto.GeneralOpenAIRequest
				require.NoError(t, common.UnmarshalJsonStr(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"Stable instructions"},{"role":"user","content":"First task"},{"role":"assistant","content":"First answer"},{"role":"user","content":"Continue"}]}`, &request))
				converted, err = adaptor.ConvertOpenAIRequest(c, info, &request)
			} else {
				var request dto.OpenAIResponsesRequest
				require.NoError(t, common.UnmarshalJsonStr(`{"model":"claude-opus-5-5","instructions":"Stable instructions","input":[{"role":"user","content":"First task"},{"role":"assistant","content":"First answer"},{"role":"user","content":"Continue"}]}`, &request))
				converted, err = adaptor.ConvertOpenAIResponsesRequest(c, info, request)
			}
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			require.Equal(t, "ephemeral", gjson.GetBytes(body, "system.0.cache_control.type").String())
			require.Equal(t, "ephemeral", gjson.GetBytes(body, "messages.0.content.0.cache_control.type").String())
			require.Equal(t, "ephemeral", gjson.GetBytes(body, "messages.2.content.0.cache_control.type").String())
			require.Equal(t, "First answer", gjson.GetBytes(body, "messages.1.content.0.text").String())
			require.Equal(t, 3, strings.Count(string(body), `"cache_control"`))
		})
	}
}

func TestOpenAIClaudePromptCacheToolHistory(t *testing.T) {
	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"model":"claude-opus-5-5","input":[{"role":"user","content":"Read file"},{"type":"function_call","call_id":"call_read","name":"read_file","arguments":"{\"path\":\"a.txt\"}"},{"type":"function_call_output","call_id":"call_read","output":"file contents"}]}`, &request))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, &relaycommon.RelayInfo{}, request)
	require.NoError(t, err)
	body, err := common.Marshal(converted)
	require.NoError(t, err)
	require.Equal(t, "tool_use", gjson.GetBytes(body, "messages.1.content.0.type").String())
	require.Equal(t, "a.txt", gjson.GetBytes(body, "messages.1.content.0.input.path").String())
	require.Equal(t, "tool_result", gjson.GetBytes(body, "messages.2.content.0.type").String())
	require.Equal(t, "call_read", gjson.GetBytes(body, "messages.2.content.0.tool_use_id").String())
	require.Equal(t, "file contents", gjson.GetBytes(body, "messages.2.content.0.content").String())
	require.Equal(t, "ephemeral", gjson.GetBytes(body, "messages.2.content.0.cache_control.type").String())
}

func TestOpenAIClaudePromptCacheScope(t *testing.T) {
	t.Run("shared converter stays policy free", func(t *testing.T) {
		converted, err := RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5", Messages: []dto.Message{{Role: "user", Content: "hello"}}})
		require.NoError(t, err)
		body, err := common.Marshal(converted)
		require.NoError(t, err)
		require.NotContains(t, string(body), "cache_control")
	})
	t.Run("non Claude model", func(t *testing.T) {
		request := &dto.ClaudeRequest{Model: "kimi-k2.5", Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}}}
		applyOpenAIClaudePromptCache(request)
		require.Equal(t, "hello", request.Messages[0].Content)
	})
	t.Run("existing policy", func(t *testing.T) {
		request := &dto.ClaudeRequest{Model: "claude-opus-5-5", System: []dto.ClaudeMediaMessage{{Type: "text", Text: common.GetPointer("instructions"), CacheControl: []byte(`{"type":"ephemeral","ttl":"1h"}`)}}, Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}}}
		before, _ := common.Marshal(request)
		applyOpenAIClaudePromptCache(request)
		after, _ := common.Marshal(request)
		require.JSONEq(t, string(before), string(after))
	})
	t.Run("compaction", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		var request dto.OpenAIResponsesRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"model":"claude-opus-5-5","input":[{"role":"user","content":"history"},{"type":"compaction_trigger"}]}`, &request))
		converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeResponses}, request)
		require.NoError(t, err)
		body, _ := common.Marshal(converted)
		require.NotContains(t, string(body), "cache_control")
	})
}

func TestClaudeResponsesCachedUsageSurvivesStream(t *testing.T) {
	for _, terminalUsage := range []string{
		`{"output_tokens":7}`,
		`{"input_tokens":100,"output_tokens":7,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500}`,
	} {
		t.Run(terminalUsage, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			stream := "data: " + `{"type":"message_start","message":{"id":"msg_cached","model":"claude-opus-5-5","usage":{"input_tokens":100,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500}}}` + "\n\n" +
				"data: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":` + terminalUsage + "}\n\n" +
				"data: " + `{"type":"message_stop"}` + "\n\n"
			usage, apiErr := ClaudeResponsesStreamHandler(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(stream))}, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-5-5"}})
			require.Nil(t, apiErr)
			require.Equal(t, 4600, usage.PromptTokens)
			require.Equal(t, 7, usage.CompletionTokens)
			require.Equal(t, 4000, usage.PromptTokensDetails.CachedTokens)
			require.Equal(t, 500, usage.PromptTokensDetails.CachedCreationTokens)
			require.Contains(t, w.Body.String(), `"cached_tokens":4000`)
		})
	}
}

func TestOpenAIClaudePromptCachePreservesPrefixAcrossTurns(t *testing.T) {
	build := func(messages []dto.Message) []byte {
		converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, nil, &dto.GeneralOpenAIRequest{Model: "claude-opus-5-5", Messages: messages})
		require.NoError(t, err)
		body, err := common.Marshal(converted)
		require.NoError(t, err)
		return body
	}
	history := []dto.Message{{Role: "system", Content: "Stable policy"}, {Role: "user", Content: "Stable first task"}}
	first := build(history)
	// A large tool fan-out must not move the old cache boundary or alter its content.
	calls := make([]dto.ToolCallRequest, 24)
	for i := range calls {
		calls[i] = dto.ToolCallRequest{ID: fmt.Sprintf("call_%d", i), Type: "function", Function: dto.FunctionRequest{Name: "read_file", Arguments: `{}`}}
	}
	rawCalls, err := common.Marshal(calls)
	require.NoError(t, err)
	history = append(history, dto.Message{Role: "assistant", Content: "", ToolCalls: rawCalls})
	for i := range calls {
		history = append(history, dto.Message{Role: "tool", ToolCallId: calls[i].ID, Content: "file contents"})
	}
	second := build(history)
	require.JSONEq(t, gjson.GetBytes(first, "system").Raw, gjson.GetBytes(second, "system").Raw)
	require.JSONEq(t, gjson.GetBytes(first, "messages.0").Raw, gjson.GetBytes(second, "messages.0").Raw)
	require.Equal(t, 24, int(gjson.GetBytes(second, "messages.2.content.#").Int()))
	require.Equal(t, "ephemeral", gjson.GetBytes(second, "messages.2.content.23.cache_control.type").String())
	require.Equal(t, 3, strings.Count(string(second), `"cache_control"`))
	history = append(history, dto.Message{Role: "assistant", Content: "Tool results processed"}, dto.Message{Role: "user", Content: "Continue after the tools"})
	third := build(history)
	firstUserWithoutMarker, err := sjson.Delete(gjson.GetBytes(second, "messages.0").Raw, "content.0.cache_control")
	require.NoError(t, err)
	require.JSONEq(t, firstUserWithoutMarker, gjson.GetBytes(third, "messages.0").Raw)
	require.JSONEq(t, gjson.GetBytes(second, "messages.1").Raw, gjson.GetBytes(third, "messages.1").Raw)
	require.JSONEq(t, gjson.GetBytes(second, "messages.2").Raw, gjson.GetBytes(third, "messages.2").Raw)

}

func TestOpenAIClaudePromptCacheNativeMessagesUntouched(t *testing.T) {
	var request dto.ClaudeRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":[{"type":"text","text":"hello","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`, &request))
	before, _ := common.Marshal(request)
	converted, err := (&Adaptor{}).ConvertClaudeRequest(nil, nil, &request)
	require.NoError(t, err)
	after, _ := common.Marshal(converted)
	require.JSONEq(t, string(before), string(after))
}

func TestOpenAIClaudePromptCacheThreeTurnPrefixStability(t *testing.T) {
	for _, wire := range []string{"chat", "responses"} {
		t.Run(wire, func(t *testing.T) {
			history := []dto.Message{{Role: "user", Content: "Long stable user prefix"}}
			var firstContent string
			for turn := 0; turn < 4; turn++ {
				var converted any
				var err error
				if wire == "chat" {
					converted, err = (&Adaptor{}).ConvertOpenAIRequest(nil, nil, &dto.GeneralOpenAIRequest{Model: "claude-opus-5-5", Messages: history})
				} else {
					input, marshalErr := common.Marshal(history)
					require.NoError(t, marshalErr)
					converted, err = (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, &relaycommon.RelayInfo{}, dto.OpenAIResponsesRequest{Model: "claude-opus-5-5", Input: input})
				}
				require.NoError(t, err)
				body, err := common.Marshal(converted)
				require.NoError(t, err)
				content := gjson.GetBytes(body, "messages.0.content")
				require.True(t, content.IsArray(), "turn %d changed the oldest content shape", turn+1)
				// cache_control is transport policy, not part of the reusable content.
				canonical, err := sjson.Delete(content.Raw, "0.cache_control")
				require.NoError(t, err)
				if turn == 0 {
					firstContent = canonical
				} else {
					require.JSONEq(t, firstContent, canonical)
				}
				if turn >= 2 {
					require.False(t, content.Get("0.cache_control").Exists())
				}
				require.LessOrEqual(t, strings.Count(string(body), `"cache_control"`), 2)
				history = append(history, dto.Message{Role: "assistant", Content: "answer"}, dto.Message{Role: "user", Content: "next task"})
			}
		})
	}
}
