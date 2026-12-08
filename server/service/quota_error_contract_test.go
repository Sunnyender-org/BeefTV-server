package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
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

func TestVideoReservation402StaysActionableWhile503AndUpstreamStayRedacted(t *testing.T) {
	for _, host := range []string{"beeftv.cn", "global.beefapi.com"} {
		c := newBillingTestContext(t, host)
		c.Set(common.RequestIdKey, "req-video-402")
		if host == "beeftv.cn" {
			c.Set("site_brand", "beeftv")
		}
		local402 := types.NewErrorWithStatusCode(
			errors.New("insufficient balance for this video request"),
			types.ErrorCodeVideoReservationFailed,
			http.StatusPaymentRequired,
			types.ErrOptionWithSkipRetry(),
		)
		PresentRelayErrorForUser(c, local402)
		require.Equal(t, http.StatusPaymentRequired, local402.StatusCode)
		require.Equal(t, types.ErrorCodeVideoReservationFailed, local402.GetErrorCode())
		require.Contains(t, local402.Error(), "insufficient balance for this video request")
		if host == "beeftv.cn" {
			require.Contains(t, local402.Error(), "(请求编号: req-video-402)")
		} else {
			require.Contains(t, local402.Error(), "(request id: req-video-402)")
		}
		require.NotContains(t, local402.Error(), "模型服务暂时繁忙")
		require.NotContains(t, local402.Error(), "channel is busy")
	}

	// Internal 503 video_reservation_failed must stay redacted.
	for _, raw := range []string{"video submission is temporarily unavailable", "video reservation missing"} {
		c := newBillingTestContext(t, "beeftv.cn")
		c.Set("site_brand", "beeftv")
		c.Set(common.RequestIdKey, "req-video-503")
		local503 := types.NewErrorWithStatusCode(
			errors.New(raw),
			types.ErrorCodeVideoReservationFailed,
			http.StatusServiceUnavailable,
			types.ErrOptionWithSkipRetry(),
		)
		PresentRelayErrorForUser(c, local503)
		require.Equal(t, http.StatusServiceUnavailable, local503.StatusCode)
		require.Equal(t, types.ErrorCodeUpstreamCrowded, local503.GetErrorCode())
		require.NotContains(t, local503.Error(), raw)
		require.Contains(t, local503.Error(), "(请求编号: req-video-503)")
	}

	// Upstream-shaped 402 with the same code/message must never spoof local 402.
	c := newBillingTestContext(t, "beeftv.cn")
	c.Set("site_brand", "beeftv")
	c.Set(common.RequestIdKey, "req-upstream-402")
	upstream402 := types.NewOpenAIError(
		errors.New("insufficient balance for this video request"),
		types.ErrorCodeVideoReservationFailed,
		http.StatusPaymentRequired,
		types.ErrOptionWithSkipRetry(),
	)
	PresentRelayErrorForUser(c, upstream402)
	require.Equal(t, http.StatusTooManyRequests, upstream402.StatusCode)
	require.Equal(t, types.ErrorCodeUpstreamCrowded, upstream402.GetErrorCode())
	require.Contains(t, upstream402.Error(), "模型服务暂时繁忙")
	require.Contains(t, upstream402.Error(), "(请求编号: req-upstream-402)")

	// Internal pre_consume_token_quota_failed (DB/IO failure, not quota shortfall)
	// must never leak raw database text like "database is locked" or masquerade
	// as upstream_crowded / authorization.
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusForbidden} {
		dbCtx := newBillingTestContext(t, "beeftv.cn")
		dbCtx.Set("site_brand", "beeftv")
		dbCtx.Set(common.RequestIdKey, "req-token-db")
		dbErr := types.NewErrorWithStatusCode(
			errors.New("database is locked"),
			types.ErrorCodePreConsumeTokenQuotaFailed,
			status,
			types.ErrOptionWithSkipRetry(),
		)
		PresentRelayErrorForUser(dbCtx, dbErr)
		require.Equal(t, http.StatusInternalServerError, dbErr.StatusCode)
		require.Equal(t, types.ErrorCodeUpstreamError, dbErr.GetErrorCode())
		require.NotContains(t, dbErr.Error(), "database is locked")
		require.Contains(t, dbErr.Error(), "(请求编号: req-token-db)")
	}

	// TaskErrorFromAPIError must preserve explicit user-facing provenance.
	userFacingAPI := types.NewErrorWithStatusCode(
		errors.New("caller-actionable message"),
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithUserFacingMessage(),
	)
	converted := TaskErrorFromAPIError(userFacingAPI)
	require.True(t, converted.LocalError)
	require.True(t, converted.UserFacing)
}
