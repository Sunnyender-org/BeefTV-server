package relay

import (
	"net/http"
	"net/http/httptest"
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

func TestCopyClaudeCountTokensResponseHeadersFiltersSensitiveHeaders(t *testing.T) {
	src := http.Header{}
	src.Set("Set-Cookie", "session=secret")
	src.Set("WWW-Authenticate", "Bearer secret")
	src.Set("Authorization", "Bearer secret")
	src.Set("X-Api-Key", "secret")
	src.Set("X-Request-Id", "req_123")
	dst := http.Header{}

	copyClaudeCountTokensResponseHeaders(dst, src)

	require.Empty(t, dst.Get("Set-Cookie"))
	require.Empty(t, dst.Get("WWW-Authenticate"))
	require.Empty(t, dst.Get("Authorization"))
	require.Empty(t, dst.Get("X-Api-Key"))
	require.Equal(t, "req_123", dst.Get("X-Request-Id"))
}

func TestClaudeCountTokensEstimatesLocallyForOrdinaryVolcengine(t *testing.T) {
	previousCountToken := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previousCountToken })

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
	common.SetContextKey(context, constant.ContextKeyOriginalModel, "glm-5.2")

	request := &dto.ClaudeRequest{
		Model: "glm-5.2",
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "count these tokens"},
		},
	}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeClaudeCountTokens,
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "glm-5.2",
		Request:         request,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:         233,
			ChannelType:       constant.ChannelTypeVolcEngine,
			ApiType:           constant.APITypeVolcEngine,
			ChannelBaseUrl:    "https://ark.cn-beijing.volces.com",
			UpstreamModelName: "glm-5-2-260617",
		},
	}

	apiErr := ClaudeCountTokensHelper(context, info)

	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Greater(t, gjson.Get(recorder.Body.String(), "input_tokens").Int(), int64(0))
	require.True(t, common.GetContextKeyBool(context, constant.ContextKeyLocalCountTokens))
}

func TestClaudeCountTokensEstimatesLocallyForTencentTokenHub(t *testing.T) {
	previousCountToken := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previousCountToken })

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
	common.SetContextKey(context, constant.ContextKeyOriginalModel, "glm-5.2")

	request := &dto.ClaudeRequest{
		Model: "glm-5.2",
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "count these tokens locally"},
		},
	}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeClaudeCountTokens,
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "glm-5.2",
		Request:         request,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:         300,
			ChannelType:       constant.ChannelTypeTencent,
			ApiType:           constant.APITypeTencent,
			ChannelBaseUrl:    "https://tokenhub.tencentmaas.com",
			UpstreamModelName: "glm-5.2",
			ApiKey:            "sk-tokenhub-test",
		},
	}

	apiErr := ClaudeCountTokensHelper(context, info)

	require.Nil(t, apiErr)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Greater(t, gjson.Get(recorder.Body.String(), "input_tokens").Int(), int64(0))
	require.True(t, common.GetContextKeyBool(context, constant.ContextKeyLocalCountTokens))
}
