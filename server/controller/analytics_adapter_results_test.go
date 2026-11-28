package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/baidu"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/cloudflare"
	"github.com/QuantumNous/new-api/relay/channel/cohere"
	"github.com/QuantumNous/new-api/relay/channel/coze"
	"github.com/QuantumNous/new-api/relay/channel/dify"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/ollama"
	"github.com/QuantumNous/new-api/relay/channel/palm"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	"github.com/QuantumNous/new-api/relay/channel/xai"
	"github.com/QuantumNous/new-api/relay/channel/zhipu"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Use actual adaptor/handler decoding and conversion before invoking the same
// final success projection used by Relay. A synthetic context flag would miss
// the JSON paths that bypass the shared SSE scanner.
func TestJSONAdaptersProjectOnlyVerifiedModelSuccess(t *testing.T) {
	type responseHandler func(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError)
	geminiNative := func(c *gin.Context, r *http.Response, i *relaycommon.RelayInfo) (any, *types.NewAPIError) {
		return gemini.GeminiTextGenerationHandler(c, i, r)
	}
	claudeResponses := func(c *gin.Context, r *http.Response, i *relaycommon.RelayInfo) (any, *types.NewAPIError) {
		return claude.ClaudeResponsesHandler(c, r, i)
	}
	for _, tc := range []struct {
		name          string
		handler       responseHandler
		mode          int
		body          string
		cozeCompleted bool
		want          int64
	}{
		{"xai-completed", (&xai.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"total_tokens":3}}`, false, 1},
		{"xai-tool", (&xai.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"choices":[{"message":{"tool_calls":[{"id":"tool"}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"total_tokens":3}}`, false, 0},
		{"xai-error-200", (&xai.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"error":{"message":"failed"},"usage":{"prompt_tokens":2,"total_tokens":3}}`, false, 0},
		{"xai-empty", (&xai.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"choices":[{"message":{"content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"total_tokens":2}}`, false, 0},
		{"native-gemini-completed", geminiNative, relayconstant.RelayModeGemini, `{"candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":1}}`, false, 1},
		{"native-gemini-tool", geminiNative, relayconstant.RelayModeGemini, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"tool","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":1}}`, false, 0},
		{"native-gemini-incomplete", geminiNative, relayconstant.RelayModeGemini, `{"candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"candidatesTokenCount":1}}`, false, 0},
		{"native-gemini-error-200", geminiNative, relayconstant.RelayModeGemini, `{"error":{"code":500,"message":"failed"}}`, false, 0},
		{"native-gemini-empty", geminiNative, relayconstant.RelayModeGemini, `{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":0}}`, false, 0},
		{"claude-responses-completed", claudeResponses, relayconstant.RelayModeResponses, `{"id":"msg","model":"test","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`, false, 1},
		{"claude-responses-tool", claudeResponses, relayconstant.RelayModeResponses, `{"id":"msg","content":[{"type":"tool_use","id":"tool","name":"run","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":2,"output_tokens":1}}`, false, 0},
		{"claude-responses-incomplete", claudeResponses, relayconstant.RelayModeResponses, `{"id":"msg","content":[{"type":"text","text":"partial"}],"stop_reason":"max_tokens","usage":{"input_tokens":2,"output_tokens":1}}`, false, 0},
		{"claude-responses-error", claudeResponses, relayconstant.RelayModeResponses, `{"type":"error","error":{"type":"api_error","message":"failed"}}`, false, 0},
		{"baidu-completed", (&baidu.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"result":"answer","is_truncated":false}`, false, 1},
		{"baidu-truncated", (&baidu.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"result":"partial","is_truncated":true}`, false, 0},
		{"baidu-error", (&baidu.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"error_code":500,"result":"error body"}`, false, 0},
		{"zhipu-completed", (&zhipu.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"success":true,"code":200,"data":{"task_status":"SUCCESS","choices":[{"role":"assistant","content":"answer"}]}}`, false, 1},
		{"zhipu-pending", (&zhipu.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"success":true,"code":200,"data":{"task_status":"PROCESSING","choices":[{"role":"assistant","content":"partial"}]}}`, false, 0},
		{"tencent-completed", (&tencent.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"Response":{"Choices":[{"Message":{"Content":"answer"},"FinishReason":"stop"}]}}`, false, 1},
		{"cohere-completed", (&cohere.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"text":"answer","finish_reason":"COMPLETE"}`, false, 1},
		{"cohere-incomplete", (&cohere.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"text":"partial","finish_reason":"MAX_TOKENS"}`, false, 0},
		{"dify-completed", (&dify.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"conversation_id":"conversation","answer":"answer"}`, false, 1},
		{"dify-error", (&dify.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"code":"failed","message":"failed"}`, false, 0},
		{"cloudflare-completed", (&cloudflare.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}]}`, false, 1},
		{"cloudflare-incomplete", (&cloudflare.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"choices":[{"message":{"content":"partial"},"finish_reason":"length"}]}`, false, 0},
		{"palm-completed", (&palm.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"candidates":[{"author":"1","content":"answer"}]}`, false, 1},
		{"palm-filtered", (&palm.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"candidates":[{"author":"1","content":"partial"}],"filters":[{"reason":"SAFETY"}]}`, false, 0},
		{"ollama-completed", (&ollama.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"done":true,"done_reason":"stop","message":{"role":"assistant","content":"answer"}}`, false, 1},
		{"ollama-partial", (&ollama.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"done":false,"message":{"role":"assistant","content":"partial"}}`, false, 0},
		{"coze-completed", (&coze.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"code":0,"data":[{"type":"answer","content":"answer"}]}`, true, 1},
		{"coze-not-completed", (&coze.Adaptor{}).DoResponse, relayconstant.RelayModeChatCompletions, `{"code":0,"data":[{"type":"answer","content":"partial"}]}`, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAnalyticsIngestionTestDB(t, true)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "https://global.beefapi.com/v1/test", nil)
			c.Set("market", "global")
			c.Set(common.RequestIdKey, "adapter-request")
			c.Set("analytics_coze_completed", tc.cozeCompleted)
			info := &relaycommon.RelayInfo{UserId: 7, RelayMode: tc.mode, OriginModelName: "test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "test"}}
			response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}
			_, apiErr := tc.handler(c, response, info)
			if tc.want > 0 {
				require.Nil(t, apiErr)
			}
			if apiErr == nil {
				recordRelayAnalyticsSuccess(c, info)
			}
			var count int64
			require.NoError(t, model.DB.Model(&model.AnalyticsEvent{}).Where("event_type = ?", model.AnalyticsEventModelSuccess).Count(&count).Error)
			require.Equal(t, tc.want, count)
		})
	}
}
