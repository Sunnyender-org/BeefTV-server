package tencent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTokenHubResponsesNamespaceRoundTripNonStream(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	info := tokenHubTestRelayInfo(false)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`[
            {"role":"user","content":"call the tool"},
            {"type":"function_call","name":"get_current","namespace":"weather","call_id":"call_old","arguments":"{}"},
            {"type":"function_call_output","call_id":"call_old","output":"sunny"}
        ]`),
		Tools:      []byte(`[{"type":"namespace","name":"weather","tools":[{"type":"function","name":"get_current","parameters":{"type":"object"}}]}]`),
		ToolChoice: []byte(`{"type":"function","name":"get_current","namespace":"weather"}`),
	}

	convertedAny, err := (&TokenHubAdaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	converted := convertedAny.(*dto.GeneralOpenAIRequest)
	require.Len(t, converted.Tools, 1)
	require.Equal(t, "function", converted.Tools[0].Type)
	require.Equal(t, "weather__get_current", converted.Tools[0].Function.Name)
	convertedJSON, err := common.Marshal(converted)
	require.NoError(t, err)
	require.Equal(t, "weather__get_current", gjson.GetBytes(convertedJSON, "tools.0.function.name").String())
	choice := converted.ToolChoice.(map[string]any)
	require.Equal(t, "weather__get_current", gjson.Get(common.GetJsonString(choice), "function.name").String())
	require.Len(t, converted.Messages, 3)
	require.Equal(t, "weather__get_current", converted.Messages[1].ParseToolCalls()[0].Function.Name)
	require.Equal(t, "call_old", converted.Messages[2].ToolCallId)

	response := `{"id":"resp_1","object":"response","status":"completed","output":[{"type":"function_call","name":"weather__get_current","call_id":"call_1","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
	httpResponse := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(response)),
	}
	rewritten, err := rewriteTokenHubResponsesBody(httpResponse, tokenHubNamespaceMapFromContext(c))
	require.NoError(t, err)
	body, err := io.ReadAll(rewritten.Body)
	require.NoError(t, err)
	require.Equal(t, "get_current", gjson.GetBytes(body, "output.0.name").String())
	require.Equal(t, "weather", gjson.GetBytes(body, "output.0.namespace").String())
}

func TestTokenHubResponsesNamespaceRoundTripStream(t *testing.T) {
	mapping := tokenHubNamespaceMap{
		"cert__marker": {Name: "marker", Namespace: "cert"},
	}
	body := strings.Join([]string{
		"event: response.output_item.added",
		`data: {"type":"response.output_item.added","item":{"type":"function_call","name":"cert__marker","call_id":"call_1","arguments":""}}`,
		"",
		"event: response.completed",
		`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"cert__marker","call_id":"call_1","arguments":"{}"}]}}`,
		"",
	}, "\n")
	rewriter := newTokenHubSSERewriter(io.NopCloser(strings.NewReader(body)), mapping)
	rewritten, err := io.ReadAll(rewriter)
	require.NoError(t, err)
	require.Contains(t, string(rewritten), `"name":"marker","namespace":"cert"`)
	require.Contains(t, string(rewritten), "event: response.completed")
}

func TestTokenHubDoResponseConvertsChatAndRestoresNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(tokenHubNamespaceMapContextKey, tokenHubNamespaceMap{
		"weather__current": {Name: "current", Namespace: "weather"},
	})
	info := tokenHubTestRelayInfo(false)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"chatcmpl_1","object":"chat.completion","created":1,"model":"glm-5.2",
			"choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather__current","arguments":"{}"}}]},"finish_reason":"tool_calls"}],
			"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}
		}`)),
	}

	usage, apiErr := (&TokenHubAdaptor{}).DoResponse(c, resp, info)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, "function_call", gjson.Get(recorder.Body.String(), "output.0.type").String())
	require.Equal(t, "current", gjson.Get(recorder.Body.String(), "output.0.name").String())
	require.Equal(t, "weather", gjson.Get(recorder.Body.String(), "output.0.namespace").String())
}

func TestTokenHubDoResponseConvertsChatStreamAndRestoresNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(tokenHubNamespaceMapContextKey, tokenHubNamespaceMap{
		"weather__current": {Name: "current", Namespace: "weather"},
	})
	info := tokenHubTestRelayInfo(true)
	body := strings.Join([]string{
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1,"model":"glm-5.2","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather__current","arguments":"{}"}}]},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1,"model":"glm-5.2","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		"",
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1,"model":"glm-5.2","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, apiErr := (&TokenHubAdaptor{}).DoResponse(c, resp, info)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	output := recorder.Body.String()
	require.Contains(t, output, `"name":"current"`)
	require.Contains(t, output, `"namespace":"weather"`)
	require.Contains(t, output, "event: response.completed")
}

func TestTokenHubResponsesMergesAdditionalNamespaceTools(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	info := tokenHubTestRelayInfo(false)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Tools: []byte(`[
            {"type":"namespace","name":"shell","tools":[{"type":"function","name":"run","parameters":{"type":"object"}}]}
        ]`),
		Input: []byte(`[
            {"type":"additional_tools","tools":[{"type":"namespace","name":"shell","tools":[{"type":"function","name":"run","parameters":{"type":"object"}}]}]},
            {"role":"user","content":"run pwd"}
        ]`),
	}

	convertedAny, err := (&TokenHubAdaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	converted := convertedAny.(*dto.GeneralOpenAIRequest)
	require.Len(t, converted.Messages, 1)
	require.Len(t, converted.Tools, 1)
	require.Equal(t, "shell__run", converted.Tools[0].Function.Name)
}

func TestTokenHubResponsesUsesChatEndpoint(t *testing.T) {
	url, err := (&TokenHubAdaptor{}).GetRequestURL(tokenHubTestRelayInfo(false))
	require.NoError(t, err)
	require.Equal(t, TokenHubBaseURL+"/v1/chat/completions", url)
}

func TestTokenHubDeepSeekForcedToolDisablesDefaultThinking(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{Model: "deepseek-v4-pro", ToolChoice: "required"}
	applyTokenHubResponsesChatPolicy(request)
	require.Equal(t, "disabled", gjson.GetBytes(request.THINKING, "type").String())

	request = &dto.GeneralOpenAIRequest{Model: "deepseek-v4-pro", ToolChoice: "required", ReasoningEffort: "high"}
	applyTokenHubResponsesChatPolicy(request)
	require.Equal(t, "high", request.ReasoningEffort)
	require.Empty(t, request.THINKING)

	kimi := &dto.GeneralOpenAIRequest{Model: "kimi-k2.7-code", ToolChoice: "required"}
	applyTokenHubResponsesChatPolicy(kimi)
	require.Equal(t, "auto", kimi.ToolChoice)
}

func TestTokenHubClaudeThinkingPolicy(t *testing.T) {
	glm := &dto.GeneralOpenAIRequest{Model: "glm-5.2"}
	applyTokenHubClaudeThinkingPolicy(glm, &dto.ClaudeRequest{Model: "glm-5.2"})
	require.Equal(t, "none", glm.ReasoningEffort)

	glmWithEffort := &dto.GeneralOpenAIRequest{Model: "glm-5.2"}
	applyTokenHubClaudeThinkingPolicy(glmWithEffort, &dto.ClaudeRequest{
		Model:        "glm-5.2",
		OutputConfig: json.RawMessage(`{"effort":"high"}`),
	})
	require.Equal(t, "high", glmWithEffort.ReasoningEffort)

	minimax := &dto.GeneralOpenAIRequest{Model: "minimax-m3"}
	applyTokenHubClaudeThinkingPolicy(minimax, &dto.ClaudeRequest{
		Model:    "minimax-m3",
		Thinking: &dto.Thinking{Type: "enabled"},
	})
	require.Equal(t, "adaptive", gjson.GetBytes(minimax.THINKING, "type").String())
}

func TestTokenHubMiniMaxAlwaysOnThinkingNormalization(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	makeInfo := func(mode int, model string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			RelayMode:       mode,
			OriginModelName: model,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeTencent,
				ApiType:           constant.APITypeTencent,
				ChannelBaseUrl:    TokenHubBaseURL,
				ApiKey:            "sk-test",
				UpstreamModelName: model,
			},
		}
	}

	budget := 4096
	maxTokens := uint(4096)
	for _, modelName := range []string{"minimax-m4", "minimax-m3.1-flash"} {
		t.Run(modelName, func(t *testing.T) {
			chatInfo := makeInfo(relayconstant.RelayModeChatCompletions, modelName)

			// Chat: thinking=disabled + reasoning_effort=none maps to lowest supported effort ("low").
			converted, err := (&TokenHubAdaptor{}).ConvertOpenAIRequest(c, chatInfo, &dto.GeneralOpenAIRequest{
				Model:           modelName,
				THINKING:        []byte(`{"type":"disabled"}`),
				ReasoningEffort: "none",
			})
			require.NoError(t, err)
			chat := converted.(*dto.GeneralOpenAIRequest)
			require.Empty(t, chat.THINKING)
			require.Equal(t, "low", chat.ReasoningEffort)

			// Chat: thinking=disabled alone also maps to "low" instead of falling through to upstream max.
			converted, err = (&TokenHubAdaptor{}).ConvertOpenAIRequest(c, chatInfo, &dto.GeneralOpenAIRequest{
				Model:    modelName,
				THINKING: []byte(`{"type":"disabled"}`),
			})
			require.NoError(t, err)
			chat = converted.(*dto.GeneralOpenAIRequest)
			require.Empty(t, chat.THINKING)
			require.Equal(t, "low", chat.ReasoningEffort)

			// Chat: omitted thinking/effort stays untouched (upstream default).
			converted, err = (&TokenHubAdaptor{}).ConvertOpenAIRequest(c, chatInfo, &dto.GeneralOpenAIRequest{
				Model: modelName,
			})
			require.NoError(t, err)
			chat = converted.(*dto.GeneralOpenAIRequest)
			require.Empty(t, chat.THINKING)
			require.Empty(t, chat.ReasoningEffort)

			// Chat: explicit supported effort ("max") and adaptive thinking are preserved.
			converted, err = (&TokenHubAdaptor{}).ConvertOpenAIRequest(c, chatInfo, &dto.GeneralOpenAIRequest{
				Model:           modelName,
				THINKING:        []byte(`{"type":"adaptive"}`),
				ReasoningEffort: "max",
			})
			require.NoError(t, err)
			chat = converted.(*dto.GeneralOpenAIRequest)
			require.Equal(t, "adaptive", gjson.GetBytes(chat.THINKING, "type").String())
			require.Equal(t, "max", chat.ReasoningEffort)

			// Claude /v1/messages: Thinking=nil + output_config.effort="low" propagates effort.
			claudeInfo := makeInfo(relayconstant.RelayModeChatCompletions, modelName)
			claudeInfo.RelayFormat = types.RelayFormatClaude
			claudeConverted, err := (&TokenHubAdaptor{}).ConvertClaudeRequest(c, claudeInfo, &dto.ClaudeRequest{
				Model:        modelName,
				MaxTokens:    &maxTokens,
				OutputConfig: json.RawMessage(`{"effort":"low"}`),
				Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
			})
			require.NoError(t, err)
			chat = claudeConverted.(*dto.GeneralOpenAIRequest)
			require.Empty(t, chat.THINKING)
			require.Equal(t, "low", chat.ReasoningEffort)

			// Claude /v1/messages: Thinking=disabled without effort falls back to "low".
			claudeConverted, err = (&TokenHubAdaptor{}).ConvertClaudeRequest(c, claudeInfo, &dto.ClaudeRequest{
				Model:     modelName,
				MaxTokens: &maxTokens,
				Thinking:  &dto.Thinking{Type: "disabled"},
				Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
			})
			require.NoError(t, err)
			chat = claudeConverted.(*dto.GeneralOpenAIRequest)
			require.Empty(t, chat.THINKING)
			require.Equal(t, "low", chat.ReasoningEffort)

			// Claude /v1/messages: Thinking=disabled + output_config.effort="medium" strips disabled and keeps "medium".
			claudeConverted, err = (&TokenHubAdaptor{}).ConvertClaudeRequest(c, claudeInfo, &dto.ClaudeRequest{
				Model:        modelName,
				MaxTokens:    &maxTokens,
				Thinking:     &dto.Thinking{Type: "disabled"},
				OutputConfig: json.RawMessage(`{"effort":"medium"}`),
				Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
			})
			require.NoError(t, err)
			chat = claudeConverted.(*dto.GeneralOpenAIRequest)
			require.Empty(t, chat.THINKING)
			require.Equal(t, "medium", chat.ReasoningEffort)

			// Claude /v1/messages: Thinking=enabled + budget_tokens + effort="max" converts to adaptive + max without budget_tokens.
			claudeConverted, err = (&TokenHubAdaptor{}).ConvertClaudeRequest(c, claudeInfo, &dto.ClaudeRequest{
				Model:        modelName,
				MaxTokens:    &maxTokens,
				Thinking:     &dto.Thinking{Type: "enabled", BudgetTokens: &budget},
				OutputConfig: json.RawMessage(`{"effort":"max"}`),
				Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
			})
			require.NoError(t, err)
			chat = claudeConverted.(*dto.GeneralOpenAIRequest)
			require.Equal(t, "adaptive", gjson.GetBytes(chat.THINKING, "type").String())
			require.False(t, gjson.GetBytes(chat.THINKING, "budget_tokens").Exists())
			require.Equal(t, "max", chat.ReasoningEffort)

			// Responses /v1/responses: reasoning.effort="none" maps to "low".
			respInfo := tokenHubTestRelayInfo(false)
			respInfo.OriginModelName = modelName
			respInfo.ChannelMeta.UpstreamModelName = modelName
			respConverted, err := (&TokenHubAdaptor{}).ConvertOpenAIResponsesRequest(c, respInfo, dto.OpenAIResponsesRequest{
				Model:     modelName,
				Input:     []byte(`"1+1"`),
				Reasoning: &dto.Reasoning{Effort: "none"},
			})
			require.NoError(t, err)
			require.Equal(t, "low", respConverted.(*dto.GeneralOpenAIRequest).ReasoningEffort)
		})
	}

	// minimax-m3 supports thinking.type="disabled" on TokenHub and must keep it untouched.
	infoM3 := makeInfo(relayconstant.RelayModeChatCompletions, "minimax-m3")
	converted, err := (&TokenHubAdaptor{}).ConvertOpenAIRequest(c, infoM3, &dto.GeneralOpenAIRequest{
		Model:    "minimax-m3",
		THINKING: []byte(`{"type":"disabled"}`),
	})
	require.NoError(t, err)
	chatM3 := converted.(*dto.GeneralOpenAIRequest)
	require.Equal(t, "disabled", gjson.GetBytes(chatM3.THINKING, "type").String())
	require.Empty(t, chatM3.ReasoningEffort)
}

func TestFilterTokenHubChatToolsKeepsFunctionsOnly(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Tools: []dto.ToolCallRequest{
			{Type: "function", Function: dto.FunctionRequest{Name: "shell"}},
			{Type: "web_search"},
			{Type: "image_generation"},
		},
		ToolChoice: "auto",
	}

	filterTokenHubChatTools(request)

	require.Len(t, request.Tools, 1)
	require.Equal(t, "shell", request.Tools[0].Function.Name)
	require.Equal(t, "auto", request.ToolChoice)
}

func TestFilterTokenHubChatToolsClearsChoiceWithoutFunctions(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Tools:      []dto.ToolCallRequest{{Type: "web_search"}},
		ToolChoice: "required",
	}

	filterTokenHubChatTools(request)

	require.Empty(t, request.Tools)
	require.Nil(t, request.ToolChoice)
}

func TestNormalizeTokenHubChatMessageRoles(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{Messages: []dto.Message{
		{Role: "developer", Content: "policy"},
		{Role: "user", Content: "hello"},
	}}

	normalizeTokenHubChatMessageRoles(request)

	require.Equal(t, "system", request.Messages[0].Role)
	require.Equal(t, "user", request.Messages[1].Role)
}

func TestQualifyTokenHubNamespaceToolName(t *testing.T) {
	tests := []struct {
		name      string
		namespace string
		child     string
		want      string
	}{
		{name: "ordinary", namespace: "weather", child: "current", want: "weather__current"},
		{name: "already qualified", namespace: "multi_agent_v1", child: "multi_agent_v1__spawn_agent", want: "multi_agent_v1__spawn_agent"},
		{name: "namespace includes separator", namespace: "mcp__test_mcp__", child: "add_numbers", want: "mcp__test_mcp__add_numbers"},
		{name: "mcp child stays global", namespace: "cert", child: "mcp__server__tool", want: "mcp__server__tool"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, qualifyTokenHubNamespaceToolName(tt.namespace, tt.child))
		})
	}
}

func TestTokenHubResponsesRejectsFlattenedNameCollision(t *testing.T) {
	c, _ := gin.CreateTestContext(nil)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Tools: []byte(`[
            {"type":"function","name":"weather__get_current","parameters":{"type":"object"}},
            {"type":"namespace","name":"weather","tools":[{"type":"function","name":"get_current","parameters":{"type":"object"}}]}
        ]`),
	}

	_, err := (&TokenHubAdaptor{}).ConvertOpenAIResponsesRequest(c, tokenHubTestRelayInfo(false), request)
	require.ErrorContains(t, err, "function name collision")
}

func tokenHubTestRelayInfo(stream bool) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeResponses,
		RelayFormat:     types.RelayFormatOpenAIResponses,
		OriginModelName: "glm-5.2",
		IsStream:        stream,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiType:           constant.APITypeTencent,
			ChannelBaseUrl:    TokenHubBaseURL,
			ApiKey:            "sk-test",
			UpstreamModelName: "glm-5.2",
		},
	}
}
