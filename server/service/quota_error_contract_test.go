package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newBillingTestContext(t *testing.T, host string) *gin.Context {
	t.Helper()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(SiteLocaleForHost)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Host = host
	return c
}

func TestInsufficientQuotaAPIErrorContract(t *testing.T) {
	c := newBillingTestContext(t, "beefapi.com")
	err := insufficientQuotaAPIError(c)
	oai := err.ToOpenAIError()

	require.Equal(t, http.StatusPaymentRequired, err.StatusCode)
	require.Equal(t, i18n.Translate(i18n.LangZhCN, i18n.MsgBillingTokenQuotaInsufficient), oai.Message)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, oai.Code)
}

// The public entry host decides the language of billing errors: the domestic
// site always speaks zh-CN and the global site always speaks en, regardless
// of the caller's Accept-Language.
func TestInsufficientQuotaAPIErrorFollowsSiteHost(t *testing.T) {
	domestic := newBillingTestContext(t, "beefapi.com")
	domestic.Request.Header.Set("Accept-Language", "en-US")
	require.Equal(t, "可用额度不足，请充值后重试。", insufficientQuotaAPIError(domestic).ToOpenAIError().Message)

	global := newBillingTestContext(t, "global.beefapi.com")
	global.Request.Header.Set("Accept-Language", "zh-CN")
	require.Equal(t, "Insufficient credit. Please top up and try again", insufficientQuotaAPIError(global).ToOpenAIError().Message)
}

// A task-relay quota failure must stay a local, caller-actionable 402. Before
// this contract it lost LocalError and surfaced as a redacted 502 upstream_unavailable
// after being logged and retried as a channel error on every candidate channel.
func TestTaskErrorFromInsufficientQuotaStaysLocal402(t *testing.T) {
	c := newBillingTestContext(t, "beefapi.com")
	taskErr := TaskErrorFromAPIError(insufficientQuotaAPIError(c))

	require.True(t, taskErr.LocalError)
	require.Equal(t, http.StatusPaymentRequired, taskErr.StatusCode)
	require.Equal(t, string(types.ErrorCodeInsufficientUserQuota), taskErr.Code)

	// Same presentation path respondTaskError uses for local errors.
	presented := types.NewErrorWithStatusCode(taskErr.Error, types.ErrorCode(taskErr.Code), taskErr.StatusCode, types.ErrOptionWithSkipRetry())
	PresentRelayErrorForUser(c, presented)
	require.Equal(t, http.StatusPaymentRequired, presented.StatusCode)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, presented.GetErrorCode())
	require.Contains(t, presented.Error(), "可用额度不足")

	// Upstream-shaped errors are still not local.
	upstream := TaskErrorFromAPIError(types.NewOpenAIError(errors.New("boom"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway))
	require.False(t, upstream.LocalError)
}
