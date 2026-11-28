package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenQuotaInsufficient(t *testing.T) {
	require.True(t, tokenQuotaInsufficient(&model.Token{RemainQuota: 0}))
	require.True(t, tokenQuotaInsufficient(&model.Token{RemainQuota: -1}))
	require.False(t, tokenQuotaInsufficient(&model.Token{RemainQuota: 1}))
	require.False(t, tokenQuotaInsufficient(&model.Token{RemainQuota: 0, UnlimitedQuota: true}))
	require.False(t, tokenQuotaInsufficient(nil))
}

func TestAbortWithInsufficientQuotaContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)

	cases := []struct {
		host           string
		acceptLanguage string
		wantMessage    string
	}{
		// The domestic site always answers in zh-CN, even if the SDK advertises English.
		{host: "beefapi.com", acceptLanguage: "en-US", wantMessage: "可用额度不足，请充值后重试。"},
		// The global site always answers in English, even for a zh-CN browser.
		{host: "global.beefapi.com", acceptLanguage: "zh-CN", wantMessage: "Insufficient credit. Please top up and try again"},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			ctx.Request.Host = tc.host
			ctx.Request.Header.Set("Accept-Language", tc.acceptLanguage)

			abortWithInsufficientQuota(ctx)

			require.Equal(t, http.StatusPaymentRequired, recorder.Code)
			require.True(t, ctx.IsAborted())
			require.True(t, strings.Contains(recorder.Body.String(), `"code":"insufficient_user_quota"`))
			require.True(t, strings.Contains(recorder.Body.String(), tc.wantMessage), recorder.Body.String())
		})
	}
}
