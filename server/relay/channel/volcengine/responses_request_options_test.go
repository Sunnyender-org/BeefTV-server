package volcengine

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func convertArkFixture(t *testing.T, raw string, coding bool) ([]byte, error) {
	t.Helper()
	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(raw, &request))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
	info.ChannelBaseUrl = "https://ark.cn-beijing.volces.com"
	if coding {
		info.ChannelBaseUrl += "/api/coding/v3"
	}
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, request)
	if err != nil {
		return nil, err
	}
	body, err := common.Marshal(converted)
	require.NoError(t, err)
	return body, nil
}

func TestOrdinaryArkTrailingAssistantPartial(t *testing.T) {
	for _, model := range []string{"glm-5.2", "deepseek-v4-pro", "deepseek-v4-pro-260425", "other-model"} {
		for _, input := range []string{
			`[{"role":"user","content":"hi"},{"role":"assistant","content":"OK"}]`,
			`[{"role":"user","content":"hi"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"OK"}]}]`,
		} {
			t.Run(model+input, func(t *testing.T) {
				raw := fmt.Sprintf(`{"model":%q,"input":%s}`, model, input)
				body, err := convertArkFixture(t, raw, false)
				require.NoError(t, err)
				require.Equal(t, (model == "deepseek-v4-pro" || model == "deepseek-v4-pro-260425"), gjson.GetBytes(body, "input.1.partial").Bool())
				require.False(t, gjson.GetBytes(body, "input.0.partial").Exists())
				body, err = convertArkFixture(t, raw, true)
				require.NoError(t, err)
				require.False(t, gjson.GetBytes(body, "input.1.partial").Exists())
			})
		}
	}
	for _, explicit := range []string{"true", "false"} {
		body, err := convertArkFixture(t, `{"model":"deepseek-v4-pro","input":[{"role":"assistant","content":"OK","partial":`+explicit+`}]}`, false)
		require.NoError(t, err)
		require.Equal(t, explicit, gjson.GetBytes(body, "input.0.partial").Raw)
	}
	for _, tail := range []string{`{"role":"user","content":"again"}`, `{"type":"function_call_output","call_id":"c1","output":"ok"}`, `{"type":"reasoning","summary":[]}`} {
		body, err := convertArkFixture(t, `{"input":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]},`+tail+`]}`, false)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(body, "input.0.partial").Exists())
		require.False(t, gjson.GetBytes(body, "input.1.partial").Exists())
	}
}

func TestOrdinaryArkAdvisoryFieldsAndRequiredSemantics(t *testing.T) {
	raw := `{"model":"deepseek-v4-pro","generate":true,"top_logprobs":0,"metadata":{"session":"test"},"user":"test","prompt_cache_retention":"24h","prompt_cache_options":{"ttl":"30m"},"prompt_cache_key":"keep","safety_identifier":"keep","store":false,"stream":false,"temperature":0,"top_p":0,"max_output_tokens":0,"parallel_tool_calls":false,"previous_response_id":"resp_keep","context_management":{"edits":[]},"include":["reasoning.encrypted_content"],"text":{"verbosity":"low","format":{"type":"json_schema","name":"answer","strict":true,"schema":{"type":"object","properties":{}}}},"truncation":"disabled","input":[{"type":"message","role":"assistant","phase":"commentary","status":"completed","content":[{"type":"output_text","text":"keep"}]},{"role":"user","content":"continue"}],"tools":[{"type":"function","name":"lookup","async":false,"defer_loading":true,"strict":true,"parameters":{"type":"object","properties":{}}},{"type":"namespace","name":"ns","tools":[{"type":"function","name":"run","async":false,"defer_loading":false,"strict":false,"parameters":{"type":"object"}}]}]}`
	body, err := convertArkFixture(t, raw, false)
	require.NoError(t, err)
	for _, path := range []string{"generate", "top_logprobs", "metadata", "user", "prompt_cache_retention", "prompt_cache_options", "text.verbosity", "truncation", "input.0.phase", "tools.0.async", "tools.0.defer_loading", "tools.1.async", "tools.1.defer_loading"} {
		require.False(t, gjson.GetBytes(body, path).Exists(), path)
	}
	for _, path := range []string{"prompt_cache_key", "safety_identifier", "store", "stream", "temperature", "top_p", "max_output_tokens", "parallel_tool_calls", "previous_response_id", "context_management", "include", "text.format", "input.0.content", "tools.0.strict", "tools.0.parameters"} {
		require.JSONEq(t, gjson.Get(raw, path).Raw, gjson.GetBytes(body, path).Raw, path)
	}
	require.Equal(t, "ns__run", gjson.GetBytes(body, "tools.1.name").String())
	require.Equal(t, "false", gjson.GetBytes(body, "tools.1.strict").Raw)
	body, err = convertArkFixture(t, raw, true)
	require.NoError(t, err)
	for _, path := range []string{"metadata", "prompt_cache_options", "text.verbosity", "input.0.phase", "tools.0.defer_loading"} {
		require.True(t, gjson.GetBytes(body, path).Exists(), path)
	}
}

func TestOrdinaryArkUnsupportedSemanticsFailClosed(t *testing.T) {
	for name, field := range map[string]string{
		"prewarm": `"generate":false`, "conversation": `"conversation":"conv_1"`, "prompt": `"prompt":{"id":"pmpt_1"}`, "moderation": `"moderation":{}`, "preset": `"preset":"fast-search"`, "thinking": `"enable_thinking":false`, "thinking_budget": `"thinking_budget":1024`, "logprobs": `"top_logprobs":1`, "truncation": `"truncation":"auto"`, "compaction": `"context_management":[{"type":"compaction","compact_threshold":10000}]`, "include": `"include":["message.output_text.logprobs"]`, "async": `"tools":[{"type":"function","name":"run","async":true}]`, "filters": `"tools":[{"type":"web_search","filters":{"allowed_domains":["example.com"]}}]`, "custom": `"tools":[{"type":"custom","name":"run"}]`, "tool_search": `"tools":[{"type":"tool_search"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := convertArkFixture(t, `{"model":"deepseek-v4-pro","input":"hi",`+field+`}`, false)
			require.Error(t, err)
			var apiErr *types.NewAPIError
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, 400, apiErr.StatusCode)
			require.Contains(t, err.Error(), "does not support")
		})
	}
}

func TestOrdinaryArkWebSearchPreferences(t *testing.T) {
	body, err := convertArkFixture(t, `{"input":"hi","tools":[{"type":"web_search","search_context_size":"low","external_web_access":true,"limit":2,"sources":["web"]}]}`, false)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(body, "tools.0.search_context_size").Exists())
	require.False(t, gjson.GetBytes(body, "tools.0.external_web_access").Exists())
	require.Equal(t, int64(2), gjson.GetBytes(body, "tools.0.limit").Int())
	require.JSONEq(t, `["web"]`, gjson.GetBytes(body, "tools.0.sources").Raw)
}

func TestOrdinaryArkAllowedToolsDoesNotBroadenSelection(t *testing.T) {
	for _, mode := range []string{"auto", "required"} {
		body, err := convertArkFixture(t, `{"input":"hi","tools":[{"type":"function","name":"blocked"},{"type":"namespace","name":"ns","tools":[{"type":"function","name":"run"}]}],"tool_choice":{"type":"allowed_tools","mode":"`+mode+`","tools":[{"type":"function","name":"run","namespace":"ns"}]}}`, false)
		require.NoError(t, err)
		require.Equal(t, mode, gjson.GetBytes(body, "tool_choice").String())
		require.Equal(t, int64(1), gjson.GetBytes(body, "tools.#").Int())
		require.Equal(t, "ns__run", gjson.GetBytes(body, "tools.0.name").String())
	}
	_, err := convertArkFixture(t, `{"input":"hi","tools":[{"type":"function","name":"exists"}],"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"missing"},{"type":"function","name":"exists"}]}}`, false)
	require.ErrorContains(t, err, "undeclared tool")
	body, err := convertArkFixture(t, `{"input":"hi","tools":[{"type":"namespace","name":"ns","tools":[{"type":"function","name":"run"}]}],"tool_choice":{"type":"function","name":"run","namespace":"ns"}}`, false)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"function","name":"ns__run"}`, gjson.GetBytes(body, "tool_choice").Raw)
}

func TestOrdinaryArkPartialAfterAdditionalToolsRemoval(t *testing.T) {
	body, err := convertArkFixture(t, `{"model":"deepseek-v4-pro","input":[{"role":"assistant","content":"OK"},{"type":"additional_tools","tools":[]}]}`, false)
	require.NoError(t, err)
	require.Equal(t, int64(1), gjson.GetBytes(body, "input.#").Int())
	require.True(t, gjson.GetBytes(body, "input.0.partial").Bool())
}

func TestOrdinaryArkPartialNullIsAbsent(t *testing.T) {
	body, err := convertArkFixture(t, `{"model":"deepseek-v4-pro","input":[{"role":"assistant","content":"OK","partial":null}]}`, false)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(body, "input.0.partial").Bool())
}

// A shared DTO addition must earn an Ark policy decision. This caught neither
// stream_options nor partial historically; do not let future client extensions
// silently become upstream fields merely because another provider needs them.
func TestOrdinaryArkSharedRequestFieldCoverage(t *testing.T) {
	policies := map[string]string{
		"model": "native", "input": "replay normalization", "include": "native with rejected logprobs guard",
		"generate": "default true / reject prewarm", "conversation": "reject", "context_management": "native object / reject OpenAI policy array",
		"instructions": "native", "max_output_tokens": "native", "top_logprobs": "zero default / reject nonzero", "metadata": "omit advisory",
		"client_metadata": "omit client extension", "parallel_tool_calls": "native", "previous_response_id": "native", "reasoning": "effort only",
		"service_tier": "native and channel policy", "store": "native", "prompt_cache_key": "native", "prompt_cache_retention": "omit preference",
		"prompt_cache_options": "omit preference", "safety_identifier": "native and channel policy", "moderation": "reject",
		"stream": "native", "stream_options": "omit unsupported options", "temperature": "native", "text": "preserve format / omit verbosity",
		"tool_choice": "native or restricted tools conversion", "tools": "tool normalization", "top_p": "native", "truncation": "disabled default / reject auto",
		"user": "omit advisory", "max_tool_calls": "native", "prompt": "reject", "enable_thinking": "reject provider-specific field", "thinking_budget": "reject provider-specific field", "preset": "reject provider-specific field",
	}
	requestType := reflect.TypeOf(dto.OpenAIResponsesRequest{})
	for i := 0; i < requestType.NumField(); i++ {
		tag := strings.Split(requestType.Field(i).Tag.Get("json"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		require.Contains(t, policies, tag, "new shared Responses field needs an ordinary Ark compatibility decision and fixture")
		delete(policies, tag)
	}
	require.Empty(t, policies, "remove stale policy entries when shared fields disappear")
}

func TestOrdinaryArkPartialAfterActualModelMapping(t *testing.T) {
	for _, tc := range []struct {
		origin, upstream string
		partial          bool
	}{
		{"deepseek-v4-pro", "deepseek-v4-pro-260425", true},
		{"friendly-alias", "deepseek-v4-pro-260425", true},
		{"deepseek-v4-pro", "glm-5-2-260617", false},
	} {
		t.Run(tc.origin+tc.upstream, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
			info.OriginModelName = tc.origin
			info.UpstreamModelName = tc.origin
			mapping, err := common.Marshal(map[string]string{tc.origin: tc.upstream})
			require.NoError(t, err)
			c.Set("model_mapping", string(mapping))
			req := dto.OpenAIResponsesRequest{Model: tc.origin, Input: []byte(`[{"role":"assistant","content":"Hello"}]`)}
			require.NoError(t, helper.ModelMappedHelper(c, info, &req))
			require.Equal(t, tc.upstream, req.Model)
			converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, req)
			require.NoError(t, err)
			raw, err := common.Marshal(converted)
			require.NoError(t, err)
			require.Equal(t, tc.partial, gjson.GetBytes(raw, "input.0.partial").Exists())
		})
	}
}

func TestArkStreamToNonStreamPreservesPartial(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			item := fmt.Sprintf(`{"type":"message","id":"msg_1","role":"assistant","status":"completed","partial":%s,"content":[{"type":"output_text","text":"OK"}]}`, value)
			wire := fmt.Sprintf("data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":%s}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_partial\",\"status\":\"completed\",\"output\":[%s],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\ndata: [DONE]\n\n", item, item)
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}
			info := newVolcTestRelayInfo(relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses)
			info.IsStream = true
			info.ClientWantsStream = false
			_, err := (&Adaptor{}).DoResponse(c, resp, info)
			require.Nil(t, err)
			require.Equal(t, value, gjson.Get(recorder.Body.String(), "output.0.partial").Raw)
		})
	}
}
