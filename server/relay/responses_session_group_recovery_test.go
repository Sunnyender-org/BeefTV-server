package relay

import (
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
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Replay the observed upstream error through DTO conversion, HTTP error
// normalization, retry eligibility and the real outbound request builder.
// Both attempts stop before billing; successful provider replay is a separate
// live incident receipt, not simulated by this fixture.
func TestResponsesSessionGroupRecoveryPreservesHistoryOnWire(t *testing.T) {
	service.InitHttpClient()
	for _, passthrough := range []bool{false, true} {
		for _, transport := range []string{"http400", "sse_error", "sse_failed"} {
			name := "converted"
			if passthrough {
				name = "passthrough"
			}
			t.Run(name+"/"+transport, func(t *testing.T) {
				var captured [][]byte
				var info *relaycommon.RelayInfo
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					captured = append(captured, body)
					if len(captured) == 1 {
						require.True(t, info.OpenAIPreOutputProbe, "exercise the production GPT pre-output gate before it is consumed")
					}
					if len(captured) == 1 && transport != "http400" {
						w.Header().Set("Content-Type", "text/event-stream")
						if transport == "sse_error" {
							_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"error\":{\"code\":\"SESSION_GROUP_UNKNOWN\",\"message\":\"Cannot resolve the encrypted conversation group; start a new conversation\"}}\n\n")
						} else {
							_, _ = io.WriteString(w, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"SESSION_GROUP_AMBIGUOUS\",\"message\":\"Session group is ambiguous; start a new conversation\"}}}\n\n")
						}
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					if len(captured) == 1 {
						_, _ = io.WriteString(w, `{"error":{"code":"SESSION_GROUP_UNKNOWN","message":"Cannot resolve the encrypted conversation group; start a new conversation"}}`)
					} else {
						_, _ = io.WriteString(w, `{"error":{"code":"fixture_stop","message":"stop before billing"}}`)
					}
				}))
				defer upstream.Close()
				body := `{"model":"gpt-5.6-sol","prompt_cache_key":"fixture-session","input":[{"role":"user","content":"Remember CEDAR-719"},{"type":"reasoning","encrypted_content":"foreign-ciphertext"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ACK"}]},{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"50 CNY"},{"role":"user","content":"Continue"}],"stream":true}`
				request := &dto.OpenAIResponsesRequest{}
				require.NoError(t, common.Unmarshal([]byte(body), request))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
				defer common.CleanupBodyStorage(c)
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
				common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, request.Model)
				common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: passthrough})
				info = &relaycommon.RelayInfo{Request: request, IsStream: true, OriginModelName: request.Model, StartTime: time.Now(), RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses, RequestURLPath: "/v1/responses"}
				info.InitRequestConversionChain()
				apiErr := ResponsesHelper(c, info)
				require.NotNil(t, apiErr)
				require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, apiErr.GetErrorCode())
				require.False(t, c.Writer.Written())
				require.True(t, service.TryStartResponsesEncryptedContextFreshRetry(c, apiErr, request))
				apiErr = ResponsesHelper(c, info)
				require.NotNil(t, apiErr)
				require.False(t, service.TryStartResponsesEncryptedContextFreshRetry(c, apiErr, request))
				require.Len(t, captured, 2)
				require.True(t, gjson.GetBytes(captured[0], `input.#(type=="reasoning")`).Exists())
				require.False(t, gjson.GetBytes(captured[1], `input.#(type=="reasoning")`).Exists())
				require.Equal(t, "fixture-session", gjson.GetBytes(captured[1], "prompt_cache_key").String())
				var original, replay []map[string]any
				require.NoError(t, common.Unmarshal(request.Input, &original))
				require.NoError(t, common.Unmarshal([]byte(gjson.GetBytes(captured[1], "input").Raw), &replay))
				require.Equal(t, append(original[:1:1], original[2:]...), replay)
			})
		}
	}
}
