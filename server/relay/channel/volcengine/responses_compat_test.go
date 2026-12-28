package volcengine

import (
	"encoding/json"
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
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesStreamOptionsProviderBoundary(t *testing.T) {
	for _, model := range []string{"glm-5.2", "deepseek-v4-pro"} {
		for _, stream := range []bool{true, false} {
			for _, coding := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/stream=%t/coding=%t", model, stream, coding), func(t *testing.T) {
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
					info.ChannelBaseUrl = "https://ark.cn-beijing.volces.com"
					if coding {
						info.ChannelBaseUrl += "/api/coding/v3"
					}
					var request dto.OpenAIResponsesRequest
					require.NoError(t, common.UnmarshalJsonStr(fmt.Sprintf(`{"model":%q,"input":"hello","stream":%t,"stream_options":{"reasoning_summary_delivery":"sequential_cutoff","include_usage":true,"include_obfuscation":true}}`, model, stream), &request))
					converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
					require.NoError(t, err)
					body, err := common.Marshal(converted)
					require.NoError(t, err)
					require.Equal(t, coding, gjson.GetBytes(body, "stream_options").Exists())
					require.True(t, gjson.GetBytes(body, "stream").Exists())
					require.Equal(t, stream, gjson.GetBytes(body, "stream").Bool())
					require.Equal(t, model, gjson.GetBytes(body, "model").String())
					require.Equal(t, "hello", gjson.GetBytes(body, "input").String())
					require.NotNil(t, request.StreamOptions)
				})
			}
		}
	}
}

func TestConvertOrdinaryArkFlattensNamespaceToolsPreservingStrictParameters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`"hello"`),
		Tools: []byte(`[
			{
				"type":"namespace",
				"name":"multi_agent_v1",
				"description":"Codex collaboration tools",
				"tools":[
					{
						"type":"function",
						"name":"spawn_agent",
						"description":"Spawn a collaborator",
						"strict":false,
						"parameters":{
							"type":"object",
							"properties":{"prompt":{"type":"string"}},
							"required":["prompt"],
							"additionalProperties":false
						}
					}
				]
			},
			{"type":"function","name":"exec","strict":true,"parameters":{"type":"object"}}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	require.JSONEq(t, `[
		{
			"type":"function",
			"name":"multi_agent_v1__spawn_agent",
			"description":"Spawn a collaborator",
			"strict":false,
			"parameters":{
				"type":"object",
				"properties":{"prompt":{"type":"string"}},
				"required":["prompt"],
				"additionalProperties":false
			}
		},
		{"type":"function","name":"exec","strict":true,"parameters":{"type":"object"}}
	]`, string(convertedRequest.Tools))

	mapping := loadResponsesFunctionNamespaceMap(c)
	require.Equal(t, responsesFunctionNamespace{Name: "spawn_agent", Namespace: "multi_agent_v1"}, mapping["multi_agent_v1__spawn_agent"])
	_, hasBare := mapping["exec"]
	require.False(t, hasBare, "bare top-level functions must not enter the reverse map")
}

func TestConvertOrdinaryArkQualifiesReplayFunctionCallAndRemovesNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`[
			{"type":"function_call","id":"fc_1","call_id":"call_1","name":"spawn_agent","namespace":"multi_agent_v1","arguments":"{\"prompt\":\"hi\"}","status":"completed"},
			{"type":"function_call_output","call_id":"call_1","output":"ok"}
		]`),
		Tools: []byte(`[
			{"type":"namespace","name":"multi_agent_v1","tools":[{"type":"function","name":"spawn_agent","parameters":{"type":"object"}}]}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	require.JSONEq(t, `[
		{"type":"function_call","id":"fc_1","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"{\"prompt\":\"hi\"}","status":"completed"},
		{"type":"function_call_output","call_id":"call_1","output":"ok"}
	]`, string(convertedRequest.Input))
	require.False(t, gjson.GetBytes(convertedRequest.Input, "0.namespace").Exists())
}

func TestConvertOrdinaryArkFillsOnlyAssistantMissingStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
			{"type":"message","role":"developer","content":[{"type":"input_text","text":"sys"}]},
			{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}]},
			{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"ok"},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]},
			{"type":"message","role":"assistant","status":"in_progress","content":[{"type":"output_text","text":"partial"}]},
			{"type":"message","id":"msg_keep","role":"assistant","status":"completed","content":[{"type":"output_text","text":"keep"}]}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)

	// Missing status only filled for assistant.
	require.False(t, gjson.GetBytes(convertedRequest.Input, "0.status").Exists())
	require.False(t, gjson.GetBytes(convertedRequest.Input, "1.status").Exists())
	require.False(t, gjson.GetBytes(convertedRequest.Input, "2.status").Exists())
	require.False(t, gjson.GetBytes(convertedRequest.Input, "3.status").Exists())
	require.False(t, gjson.GetBytes(convertedRequest.Input, "4.status").Exists())
	require.Equal(t, "completed", gjson.GetBytes(convertedRequest.Input, "5.status").String())
	// Existing statuses preserved.
	require.Equal(t, "in_progress", gjson.GetBytes(convertedRequest.Input, "6.status").String())
	require.Equal(t, "completed", gjson.GetBytes(convertedRequest.Input, "7.status").String())
}

func TestConvertOrdinaryArkMergesAndRemovesAdditionalTools(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
			{"type":"additional_tools","role":"developer","tools":[
				{"type":"namespace","name":"collaboration","tools":[
					{"type":"function","name":"send_message","strict":false,"parameters":{"type":"object","properties":{"text":{"type":"string"}}}}
				]},
				{"type":"function","name":"shell","parameters":{"type":"object"}}
			]},
			{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}
		]`),
		Tools: []byte(`[
			{"type":"function","name":"exec","parameters":{"type":"object"}}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)

	// additional_tools item removed; remaining history is standard shape.
	require.JSONEq(t, `[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
		{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}
	]`, string(convertedRequest.Input))

	require.JSONEq(t, `[
		{"type":"function","name":"exec","parameters":{"type":"object"}},
		{"type":"function","name":"collaboration__send_message","strict":false,"parameters":{"type":"object","properties":{"text":{"type":"string"}}}},
		{"type":"function","name":"shell","parameters":{"type":"object"}}
	]`, string(convertedRequest.Tools))

	mapping := loadResponsesFunctionNamespaceMap(c)
	require.Equal(t, "send_message", mapping["collaboration__send_message"].Name)
	require.Equal(t, "collaboration", mapping["collaboration__send_message"].Namespace)
}

func TestConvertOrdinaryArkPreservesOfficialRequestFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	storeFalse := []byte(`false`)
	request := dto.OpenAIResponsesRequest{
		Model:              "glm-5.2",
		PreviousResponseID: "resp_prev_233",
		PromptCacheKey:     []byte(`"stable-cache-key"`),
		Include:            []byte(`["reasoning.encrypted_content"]`),
		Store:              storeFalse,
		Input:              []byte(`[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]`),
		Tools:              []byte(`[{"type":"web_search","external_web_access":true}]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	require.Equal(t, "resp_prev_233", convertedRequest.PreviousResponseID)
	require.JSONEq(t, `"stable-cache-key"`, string(convertedRequest.PromptCacheKey))
	require.JSONEq(t, `["reasoning.encrypted_content"]`, string(convertedRequest.Include))
	require.JSONEq(t, `false`, string(convertedRequest.Store))
	require.JSONEq(t, `[{"type":"web_search"}]`, string(convertedRequest.Tools))
}

func TestConvertOrdinaryArkRejectsNamespaceNameCollision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`"hi"`),
		Tools: []byte(`[
			{"type":"function","name":"multi_agent_v1__spawn_agent","parameters":{"type":"object"}},
			{"type":"namespace","name":"multi_agent_v1","tools":[{"type":"function","name":"spawn_agent","parameters":{"type":"object"}}]}
		]`),
	}

	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.Error(t, err)
	require.Contains(t, err.Error(), "function name collision")
}

func TestConvertOrdinaryArkRejectsUnsupportedNamespaceChildType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`"hi"`),
		Tools: []byte(`[
			{"type":"namespace","name":"terminal","tools":[{"type":"custom","name":"exec","description":"freeform"}]}
		]`),
	}

	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.Error(t, err)
	require.Contains(t, err.Error(), `unsupported namespace child type "custom"`)
}

func TestConvertOrdinaryArkDropsOptionalImageGenerationTool(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model:      "glm-5.2",
		Input:      []byte(`"hello"`),
		ToolChoice: []byte(`"auto"`),
		Tools: []byte(`[
			{"type":"image_generation","quality":"low"},
			{"type":"function","name":"exec","parameters":{"type":"object"}}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest := converted.(dto.OpenAIResponsesRequest)
	require.JSONEq(t, `[{"type":"function","name":"exec","parameters":{"type":"object"}}]`, string(convertedRequest.Tools))
}

func TestConvertOrdinaryArkRejectsExplicitImageGenerationChoice(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model:      "glm-5.2",
		Input:      []byte(`"draw"`),
		ToolChoice: []byte(`{"type":"image_generation"}`),
		Tools:      []byte(`[{"type":"image_generation"}]`),
	}

	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.ErrorContains(t, err, "does not support explicit image_generation")
	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	wrapped := types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	require.Equal(t, http.StatusBadRequest, wrapped.StatusCode)
}

func TestConvertOrdinaryArkRejectsRequiredWhenOnlyImageGenerationRemains(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model:      "glm-5.2",
		Input:      []byte(`"draw"`),
		ToolChoice: []byte(`"required"`),
		Tools:      []byte(`[{"type":"image_generation"}]`),
	}

	_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.ErrorContains(t, err, "required tool_choice has no supported tools")
	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
}

func TestConvertOrdinaryArkFiltersImageGenerationFromAllowedTools(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`"hello"`),
		ToolChoice: []byte(`{
			"type":"allowed_tools",
			"mode":"auto",
			"tools":[{"type":"image_generation"},{"type":"function","name":"exec"}]
		}`),
		Tools: []byte(`[
			{"type":"image_generation"},
			{"type":"function","name":"exec","parameters":{"type":"object"}}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest := converted.(dto.OpenAIResponsesRequest)
	require.JSONEq(t, `"auto"`, string(convertedRequest.ToolChoice))
}

func TestConvertOrdinaryArkRejectsAllowedToolsWhenOnlyImageGenerationRemains(t *testing.T) {
	for _, mode := range []string{"auto", "required"} {
		t.Run(mode, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
			request := dto.OpenAIResponsesRequest{
				Model: "glm-5.2",
				Input: []byte(`"draw"`),
				ToolChoice: []byte(fmt.Sprintf(`{
					"type":"allowed_tools",
					"mode":%q,
					"tools":[{"type":"image_generation"}]
				}`, mode)),
				Tools: []byte(`[
					{"type":"image_generation"},
					{"type":"function","name":"exec","parameters":{"type":"object"}}
				]`),
			}

			_, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
			require.ErrorContains(t, err, "allowed_tools contains no supported tools")
			var apiErr *types.NewAPIError
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		})
	}
}

func TestRewriteNonStreamResponseRestoresNameAndNamespace(t *testing.T) {
	mapping := responsesFunctionNamespaceMap{
		"multi_agent_v1__spawn_agent": {Name: "spawn_agent", Namespace: "multi_agent_v1"},
	}
	raw := []byte(`{
		"id":"resp_1",
		"object":"response",
		"status":"completed",
		"output":[
			{"type":"function_call","id":"fc_1","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"{}","status":"completed"},
			{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}
		]
	}`)
	rewritten, err := rewriteResponsesJSONBody(raw, mapping)
	require.NoError(t, err)
	require.Equal(t, "spawn_agent", gjson.GetBytes(rewritten, "output.0.name").String())
	require.Equal(t, "multi_agent_v1", gjson.GetBytes(rewritten, "output.0.namespace").String())
	require.Equal(t, "function_call", gjson.GetBytes(rewritten, "output.0.type").String())
	require.Equal(t, "message", gjson.GetBytes(rewritten, "output.1.type").String())
}

func TestRewriteSSERestoresAcrossOutputItemAndCompleted(t *testing.T) {
	mapping := responsesFunctionNamespaceMap{
		"multi_agent_v1__spawn_agent": {Name: "spawn_agent", Namespace: "multi_agent_v1"},
		"collaboration__send_message": {Name: "send_message", Namespace: "collaboration"},
	}

	upstreamBody := strings.Join([]string{
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"","status":"in_progress"}}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"{}","status":"completed"}}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"function_call","name":"multi_agent_v1__spawn_agent","call_id":"call_1","arguments":"{}"},{"type":"function_call","name":"collaboration__send_message","call_id":"call_2","arguments":"{}"}]}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":   []string{"text/event-stream"},
			"Content-Length": []string{fmt.Sprintf("%d", len(upstreamBody))},
		},
		Body:          io.NopCloser(strings.NewReader(upstreamBody)),
		ContentLength: int64(len(upstreamBody)),
	}

	rewritten, err := maybeRewriteOrdinaryArkResponsesBody(resp, mapping)
	require.NoError(t, err)
	require.Empty(t, rewritten.Header.Get("Content-Length"))
	body, err := io.ReadAll(rewritten.Body)
	require.NoError(t, err)
	text := string(body)

	// Framing preserved: event lines and blank separators remain.
	require.Contains(t, text, "event: response.output_item.added\n")
	require.Contains(t, text, "event: response.output_item.done\n")
	require.Contains(t, text, "event: response.completed\n")
	require.Contains(t, text, "data: [DONE]\n")

	// Extract data payloads and assert reverse mapping.
	require.Contains(t, text, `"name":"spawn_agent"`)
	require.Contains(t, text, `"namespace":"multi_agent_v1"`)
	require.Contains(t, text, `"name":"send_message"`)
	require.Contains(t, text, `"namespace":"collaboration"`)
	require.NotContains(t, text, `multi_agent_v1__spawn_agent`)
	require.NotContains(t, text, `collaboration__send_message`)
}

func TestRewriteSSEAddsEmptyContentToAddedMessageWithoutNamespaceMapping(t *testing.T) {
	upstreamBody := strings.Join([]string{
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","role":"assistant","status":"in_progress","id":"msg_1"}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg_1","delta":"ok"}`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:          io.NopCloser(strings.NewReader(upstreamBody)),
		ContentLength: int64(len(upstreamBody)),
	}

	rewritten, err := maybeRewriteOrdinaryArkResponsesBody(resp, nil)
	require.NoError(t, err)
	body, err := io.ReadAll(rewritten.Body)
	require.NoError(t, err)
	text := string(body)

	require.Contains(t, text, `"item":{"content":[],"id":"msg_1","role":"assistant","status":"in_progress","type":"message"}`)
	require.Contains(t, text, `"type":"response.output_text.delta"`)
}

func TestRewriteSSEPreservesExistingAddedMessageContent(t *testing.T) {
	raw := []byte(`{"type":"response.output_item.added","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"seed"}]}}`)
	rewritten, err := rewriteResponsesSSEEventJSON(raw, nil)
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(rewritten))
}

func TestRewriteSSEReplacesNullAddedMessageContent(t *testing.T) {
	raw := []byte(`{"type":"response.output_item.added","item":{"type":"message","role":"assistant","content":null}}`)
	rewritten, err := rewriteResponsesSSEEventJSON(raw, nil)
	require.NoError(t, err)
	require.Equal(t, "[]", gjson.GetBytes(rewritten, "item.content").Raw)
}

func TestRewriteSSEAddsEmptySummaryToAddedReasoning(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{"type":"response.output_item.added","item":{"type":"reasoning","id":"rs_1","status":"in_progress"}}`),
		[]byte(`{"type":"response.output_item.added","item":{"type":"reasoning","id":"rs_1","summary":null,"status":"in_progress"}}`),
	} {
		rewritten, err := rewriteResponsesSSEEventJSON(raw, nil)
		require.NoError(t, err)
		require.Equal(t, "[]", gjson.GetBytes(rewritten, "item.summary").Raw)
	}
}

func TestRewriteSSENormalizesTopLevelArkError(t *testing.T) {
	raw := []byte(`{"type":"error","code":"ToolNotOpen","message":"web search is not activated","param":"","sequence_number":53}`)
	rewritten, err := rewriteResponsesSSEEventJSON(raw, nil)
	require.NoError(t, err)
	require.Equal(t, "error", gjson.GetBytes(rewritten, "type").String())
	require.Equal(t, "invalid_prompt", gjson.GetBytes(rewritten, "error.code").String())
	require.Equal(t, "ToolNotOpen: web search is not activated", gjson.GetBytes(rewritten, "error.message").String())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rewritten, "error.type").String())
	require.False(t, gjson.GetBytes(rewritten, "code").Exists())
	require.False(t, gjson.GetBytes(rewritten, "message").Exists())
}

func TestRewriteSSERestoresTerminalResponseObjects(t *testing.T) {
	mapping := responsesFunctionNamespaceMap{
		"multi_agent_v1__spawn_agent": {Name: "spawn_agent", Namespace: "multi_agent_v1"},
	}

	for _, eventType := range []string{
		"response.incomplete",
		"response.failed",
		"response.done",
		"response.cancelled",
		"response.canceled",
	} {
		t.Run(eventType, func(t *testing.T) {
			payload := fmt.Sprintf(
				`{"type":%q,"response":{"id":"resp_term","status":"failed","output":[{"type":"function_call","name":"multi_agent_v1__spawn_agent","call_id":"call_1","arguments":"{}"}]}}`,
				eventType,
			)
			rewritten, err := rewriteResponsesSSEEventJSON([]byte(payload), mapping)
			require.NoError(t, err)
			require.Equal(t, "spawn_agent", gjson.GetBytes(rewritten, "response.output.0.name").String())
			require.Equal(t, "multi_agent_v1", gjson.GetBytes(rewritten, "response.output.0.namespace").String())
			require.Equal(t, eventType, gjson.GetBytes(rewritten, "type").String())
			require.NotContains(t, string(rewritten), "multi_agent_v1__spawn_agent")
		})
	}
}

func TestDoResponseRestoresNamespaceWhenMappingPresent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	storeResponsesFunctionNamespaceMap(c, responsesFunctionNamespaceMap{
		"multi_agent_v1__spawn_agent": {Name: "spawn_agent", Namespace: "multi_agent_v1"},
	})

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{
			"id":"resp_1","object":"response","status":"completed",
			"output":[{"type":"function_call","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"{}"}],
			"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}
		}`)),
	}
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)

	usage, relayErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Equal(t, "spawn_agent", gjson.Get(body, "output.0.name").String())
	require.Equal(t, "multi_agent_v1", gjson.Get(body, "output.0.namespace").String())
}

func TestDoResponseNormalizesAddedMessageWithoutNamespaceMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	upstreamBody := strings.Join([]string{
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","status":"in_progress","id":"rs_1"}}`,
		``,
		`event: response.reasoning_summary_part.added`,
		`data: {"type":"response.reasoning_summary_part.added","output_index":0,"summary_index":0,"item_id":"rs_1","part":{"type":"summary_text"}}`,
		``,
		`event: response.reasoning_summary_text.delta`,
		`data: {"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":0,"item_id":"rs_1","delta":"think"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","summary":[{"type":"summary_text","text":"think"}],"status":"completed","id":"rs_1"}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","role":"assistant","status":"in_progress","id":"msg_1"}}`,
		``,
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","output_index":0,"content_index":0,"item_id":"msg_1","part":{"type":"output_text","text":""}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg_1","delta":"ok"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}],"status":"completed","id":"msg_1"}}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","model":"glm-5-2-260617","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}],"status":"completed","id":"msg_1"}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.IsStream = true
	info.ClientWantsStream = true

	usage, relayErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)
	body := recorder.Body.String()
	require.Contains(t, body, `"item":{"id":"rs_1","status":"in_progress","summary":[],"type":"reasoning"}`)
	require.Contains(t, body, `"item":{"content":[],"id":"msg_1","role":"assistant","status":"in_progress","type":"message"}`)
	require.Contains(t, body, `"type":"response.reasoning_summary_text.delta"`)
	require.Contains(t, body, `"type":"response.output_text.delta"`)
}

func TestDoResponseTurnsArkStreamErrorIntoResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	upstreamBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_1","object":"response"}}`,
		``,
		`event: error`,
		`data: {"type":"error","code":"ToolNotOpen","message":"web search is not activated","param":"","sequence_number":2}`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.IsStream = true
	info.ClientWantsStream = true

	usage, relayErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.NotNil(t, usage)
	require.NotNil(t, relayErr)
	body := recorder.Body.String()
	require.Contains(t, body, `"type":"response.created"`)
	require.Contains(t, body, `"type":"response.failed"`)
	require.Contains(t, body, `"code":"invalid_prompt"`)
	require.Contains(t, body, `"message":"ToolNotOpen: web search is not activated"`)
	require.NotContains(t, body, `"type":"error"`)
	require.NotContains(t, body, `"id":""`)
	require.NotContains(t, body, `"temperature"`)
	require.NotContains(t, body, `"output":null`)
}

func TestDoResponseStreamToNonStreamPreservesRestoredNamespace(t *testing.T) {
	// End-to-end: SSE rewrite restores name+namespace, then
	// OaiResponsesStreamToNonStreamHandler unmarshals/re-marshals through
	// dto.ResponsesOutput. Namespace must survive that path.
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	storeResponsesFunctionNamespaceMap(c, responsesFunctionNamespaceMap{
		"multi_agent_v1__spawn_agent": {Name: "spawn_agent", Namespace: "multi_agent_v1"},
	})

	upstreamBody := strings.Join([]string{
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"{}","status":"completed"}}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_stream_ns","object":"response","status":"completed","model":"glm-5-2-260617","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"multi_agent_v1__spawn_agent","arguments":"{}","status":"completed"}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.IsStream = true
	info.ClientWantsStream = false

	usage, relayErr := (&Adaptor{}).DoResponse(c, resp, info)
	require.Nil(t, relayErr)
	require.NotNil(t, usage)
	require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	body := recorder.Body.String()
	require.NotContains(t, body, "event:")
	require.Equal(t, "spawn_agent", gjson.Get(body, "output.0.name").String())
	require.Equal(t, "multi_agent_v1", gjson.Get(body, "output.0.namespace").String())
	require.Equal(t, "function_call", gjson.Get(body, "output.0.type").String())
	require.NotContains(t, body, "multi_agent_v1__spawn_agent")
	require.Equal(t, int64(5), gjson.Get(body, "usage.total_tokens").Int())
}

func TestSyntheticMultiTurnHistories(t *testing.T) {
	for _, turns := range []int{1, 2, 10, 50} {
		t.Run(fmt.Sprintf("%d_turns", turns), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)

			items := make([]string, 0, turns*4)
			for i := 0; i < turns; i++ {
				items = append(items,
					fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":"u%d"}]}`, i),
					fmt.Sprintf(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a%d"}]}`, i),
					fmt.Sprintf(`{"type":"function_call","call_id":"call_%d","name":"spawn_agent","namespace":"multi_agent_v1","arguments":"{}"}`, i),
					fmt.Sprintf(`{"type":"function_call_output","call_id":"call_%d","output":"ok%d"}`, i, i),
				)
			}
			request := dto.OpenAIResponsesRequest{
				Model:              "glm-5.2",
				PreviousResponseID: fmt.Sprintf("resp_turn_%d", turns),
				PromptCacheKey:     []byte(`"cache"`),
				Store:              []byte(`false`),
				Include:            []byte(`["reasoning.encrypted_content"]`),
				Input:              []byte("[" + strings.Join(items, ",") + "]"),
				Tools: []byte(`[
					{"type":"namespace","name":"multi_agent_v1","tools":[
						{"type":"function","name":"spawn_agent","strict":false,"parameters":{"type":"object"}}
					]}
				]`),
			}

			converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
			require.NoError(t, err)
			convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
			require.True(t, ok)
			require.Equal(t, fmt.Sprintf("resp_turn_%d", turns), convertedRequest.PreviousResponseID)
			require.JSONEq(t, `"cache"`, string(convertedRequest.PromptCacheKey))
			require.JSONEq(t, `false`, string(convertedRequest.Store))

			// Every assistant message gained status; every function_call was qualified.
			for i := 0; i < turns; i++ {
				assistantIdx := i*4 + 1
				fcIdx := i*4 + 2
				require.Equal(t, "completed", gjson.GetBytes(convertedRequest.Input, fmt.Sprintf("%d.status", assistantIdx)).String())
				require.Equal(t, "multi_agent_v1__spawn_agent", gjson.GetBytes(convertedRequest.Input, fmt.Sprintf("%d.name", fcIdx)).String())
				require.False(t, gjson.GetBytes(convertedRequest.Input, fmt.Sprintf("%d.namespace", fcIdx)).Exists())
				// user / function_call_output stay without status.
				require.False(t, gjson.GetBytes(convertedRequest.Input, fmt.Sprintf("%d.status", i*4)).Exists())
				require.False(t, gjson.GetBytes(convertedRequest.Input, fmt.Sprintf("%d.status", i*4+3)).Exists())
			}
			require.Equal(t, "spawn_agent", loadResponsesFunctionNamespaceMap(c)["multi_agent_v1__spawn_agent"].Name)
		})
	}
}

func TestGetRequestURLOrdinaryResponsesRemainsNativeV3(t *testing.T) {
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.ChannelBaseUrl = "https://ark.cn-beijing.volces.com"
	info.ChannelSetting = dto.ChannelSettings{
		OpenAICompatExecutionEngine: dto.OpenAICompatExecutionEngineCPASidecar,
	}
	got, err := (&Adaptor{}).GetRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/responses", got)

	info.ChannelBaseUrl = "https://ark.cn-beijing.volces.com/api/v3"
	got, err = (&Adaptor{}).GetRequestURL(info)
	require.NoError(t, err)
	require.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/responses", got)
}

func TestConvertCodingPlanStillDropsNamespaceWithoutFlatten(t *testing.T) {
	// Coding Plan path must remain on the light sanitizer (drop namespace, no
	// reverse mapping) so ordinary-only behavior does not leak.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.ChannelBaseUrl = "https://ark.cn-beijing.volces.com/api/coding/v3"
	request := dto.OpenAIResponsesRequest{
		Model: "glm-5.2",
		Input: []byte(`"hello"`),
		Tools: []byte(`[
			{"type":"function","name":"exec","parameters":{"type":"object"}},
			{"type":"namespace","name":"multi_agent_v1","tools":[{"type":"function","name":"spawn_agent","parameters":{"type":"object"}}]}
		]`),
	}

	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err)
	convertedRequest, ok := converted.(dto.OpenAIResponsesRequest)
	require.True(t, ok)
	require.JSONEq(t, `[{"type":"function","name":"exec","parameters":{"type":"object"}}]`, string(convertedRequest.Tools))
	require.Nil(t, loadResponsesFunctionNamespaceMap(c))
}

func TestQualifyResponsesNamespaceToolName(t *testing.T) {
	// Broad string-prefix of the bare namespace must NOT skip qualification:
	// namespace "a" + child "abc" must become "a__abc", not remain "abc".
	require.Equal(t, "a__abc", qualifyResponsesNamespaceToolName("a", "abc"))
	// Already qualified under the real prefix stays unchanged.
	require.Equal(t, "a__bc", qualifyResponsesNamespaceToolName("a", "a__bc"))
	// Observed multi_agent / mcp cases remain stable.
	require.Equal(t, "multi_agent_v1__spawn_agent", qualifyResponsesNamespaceToolName("multi_agent_v1", "spawn_agent"))
	require.Equal(t, "multi_agent_v1__spawn_agent", qualifyResponsesNamespaceToolName("multi_agent_v1", "multi_agent_v1__spawn_agent"))
	require.Equal(t, "mcp__test_mcp__add_numbers", qualifyResponsesNamespaceToolName("mcp__test_mcp__", "add_numbers"))
	require.Equal(t, "mcp__already", qualifyResponsesNamespaceToolName("ns", "mcp__already"))
	// Namespace that already ends with __ uses that prefix for "already qualified".
	require.Equal(t, "mcp__test_mcp__add_numbers", qualifyResponsesNamespaceToolName("mcp__test_mcp__", "mcp__test_mcp__add_numbers"))
}

func TestRewriteSkipsWhenNoMapping(t *testing.T) {
	raw := []byte(`{"output":[{"type":"function_call","name":"multi_agent_v1__spawn_agent"}]}`)
	rewritten, err := rewriteResponsesJSONBody(raw, nil)
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(rewritten))

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
	out, err := maybeRewriteOrdinaryArkResponsesBody(resp, nil)
	require.NoError(t, err)
	require.Same(t, resp, out)
}

// Ensure ChannelMeta embedding still allows ChannelSetting assignment used above.
func TestConvertOrdinaryArkResponsesPreservesCozeMultimodalMedia(t *testing.T) {
	maxOutputTokens := uint(2560)
	req := dto.OpenAIResponsesRequest{
		Model:           "coze-2-2-turbo-261215",
		Instructions:    json.RawMessage(`"你是短片审片导演"`),
		MaxOutputTokens: &maxOutputTokens,
		Reasoning:       &dto.Reasoning{Effort: "low", Summary: "detailed"},
		Input: json.RawMessage(`[
			{
				"role": "user",
				"content": [
					{"type": "input_video", "video_url": "https://cdn.beeftv.cn/demo.mp4", "fps": 1},
					{"type": "input_audio", "audio_url": "https://cdn.beeftv.cn/demo.mp3"},
					{"type": "input_image", "image_url": "https://cdn.beeftv.cn/ref.png"},
					{"type": "input_text", "text": "检查音画同步与穿帮"}
				]
			}
		]`),
	}
	converted, mapping, err := convertOrdinaryArkResponsesRequest(req)
	require.NoError(t, err)
	require.Nil(t, mapping)
	require.Equal(t, "coze-2-2-turbo-261215", converted.Model)
	require.JSONEq(t, `"你是短片审片导演"`, string(converted.Instructions))
	require.NotNil(t, converted.MaxOutputTokens)
	require.Equal(t, uint(2560), *converted.MaxOutputTokens)
	require.NotNil(t, converted.Reasoning)
	require.Equal(t, "low", converted.Reasoning.Effort)
	require.Empty(t, converted.Reasoning.Summary)

	var items []map[string]any
	require.NoError(t, json.Unmarshal(converted.Input, &items))
	require.Len(t, items, 1)
	content, ok := items[0]["content"].([]any)
	require.True(t, ok)
	require.Len(t, content, 4)
	vid := content[0].(map[string]any)
	require.Equal(t, "input_video", vid["type"])
	require.Equal(t, "https://cdn.beeftv.cn/demo.mp4", vid["video_url"])
	require.Equal(t, float64(1), vid["fps"])
	aud := content[1].(map[string]any)
	require.Equal(t, "input_audio", aud["type"])
	require.Equal(t, "https://cdn.beeftv.cn/demo.mp3", aud["audio_url"])
	img := content[2].(map[string]any)
	require.Equal(t, "input_image", img["type"])
	require.Equal(t, "https://cdn.beeftv.cn/ref.png", img["image_url"])
}

var _ = relaycommon.RelayInfo{}
