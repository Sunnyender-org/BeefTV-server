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
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Exercise the actual handlers and capture the upstream wire, without billing
// or a real provider. A controlled upstream error also verifies error visibility
// does not depend on the request-body passthrough setting.
func TestClaudePassthroughPreservesRequiredConversion(t *testing.T) {
	service.InitHttpClient()
	global := model_setting.GetGlobalSettings()
	previous := global.PassThroughRequestEnabled
	t.Cleanup(func() { global.PassThroughRequestEnabled = previous })
	for _, wire := range []string{"responses", "chat"} {
		for _, toggle := range []string{"off", "channel", "global"} {
			t.Run(wire+"/"+toggle, func(t *testing.T) {
				global.PassThroughRequestEnabled = toggle == "global"
				var captured []byte
				var path string
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					captured, _ = io.ReadAll(r.Body)
					path = r.URL.Path
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"fixture upstream detail"}}`))
				}))
				defer server.Close()
				body := `{"model":"claude-opus-5-5","instructions":"fixture system","input":[{"role":"user","content":"fixture question"}],"stream":false,"max_output_tokens":64}`
				endpoint := "/v1/responses"
				info := &relaycommon.RelayInfo{OriginModelName: "claude-opus-5-5", StartTime: time.Now(), RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses}
				if wire == "chat" {
					endpoint = "/v1/chat/completions"
					body = `{"model":"claude-opus-5-5","messages":[{"role":"system","content":"fixture system"},{"role":"user","content":"fixture question"}],"stream":false,"max_tokens":64}`
					request := &dto.GeneralOpenAIRequest{}
					require.NoError(t, common.Unmarshal([]byte(body), request))
					info.Request = request
					info.RelayMode = relayconstant.RelayModeChatCompletions
					info.RelayFormat = types.RelayFormatOpenAI
				} else {
					request := &dto.OpenAIResponsesRequest{}
					require.NoError(t, common.Unmarshal([]byte(body), request))
					info.Request = request
				}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				defer common.CleanupBodyStorage(c)
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAnthropic)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
				common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-opus-5-5")
				common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: toggle == "channel"})
				info.RequestURLPath = endpoint
				info.InitRequestConversionChain()
				var apiErr *types.NewAPIError
				if wire == "responses" {
					apiErr = ResponsesHelper(c, info)
				} else {
					apiErr = TextHelper(c, info)
				}
				require.NotNil(t, apiErr)
				require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				require.Contains(t, apiErr.Error(), "fixture upstream detail")
				require.Equal(t, "/v1/messages", path)
				require.False(t, gjson.GetBytes(captured, "input").Exists())
				require.Equal(t, "fixture system", gjson.GetBytes(captured, "system.0.text").String())
				require.Equal(t, "fixture question", gjson.GetBytes(captured, "messages.0.content.0.text").String())
				require.Equal(t, "ephemeral", gjson.GetBytes(captured, "messages.0.content.0.cache_control.type").String())
				require.Equal(t, "ephemeral", gjson.GetBytes(captured, "system.0.cache_control.type").String())
			})
		}
	}
}
