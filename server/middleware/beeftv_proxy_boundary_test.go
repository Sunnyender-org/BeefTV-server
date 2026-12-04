package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVProxyRequiresStrongSecretAndExactOrigin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	secret := strings.Repeat("s", 32)
	for _, tc := range []struct {
		name, expected, supplied, host string
		status                         int
		brand, market                  string
	}{
		{"trusted worker", secret, secret, "enterprise.beefapi.com", 204, "beeftv", service.SiteMarketEnterprise},
		{"trusted worker via beeftv.cn", secret, secret, "beeftv.cn", 204, "beeftv", service.SiteMarketEnterprise},
		{"wrong secret", secret, strings.Repeat("x", 32), "enterprise.beefapi.com", 403, "", ""},
		{"unset secret", "", secret, "enterprise.beefapi.com", 403, "", ""},
		{"short matching secret", "short", "short", "enterprise.beefapi.com", 403, "", ""},
		{"31 byte matching secret", secret[:31], secret[:31], "enterprise.beefapi.com", 403, "", ""},
		{"wrong upstream", secret, secret, "beefapi.com", 403, "", ""},
		{"direct branded host with proxy token", secret, secret, "beeftv.app", 403, "", ""},
		{"lookalike upstream", secret, secret, "enterprise.beefapi.com.evil.test", 403, "", ""},
		{"untrusted upstream port", secret, secret, "enterprise.beefapi.com:8443", 403, "", ""},
		{"legacy without token", secret, "", "enterprise.beefapi.com", 204, "", service.SiteMarketEnterprise},
		{"forwarded spoof cannot change domestic", secret, "", "beefapi.com", 204, "", service.SiteMarketDomestic},
		{"direct BeefTV", secret, "", "beeftv.app", 204, "beeftv", service.SiteMarketEnterprise},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BEEFTV_PROXY_SECRET", tc.expected)
			called := false
			r := gin.New()
			r.Use(SiteContext())
			r.GET("/probe", func(c *gin.Context) {
				called = true
				site := GetSiteContext(c)
				require.Equal(t, tc.brand, site.Brand)
				require.Equal(t, tc.market, site.Market)
				require.Empty(t, c.GetHeader("X-BeefTV-Proxy-Token"), "proxy credential must not reach downstream handlers")
				if tc.brand == "beeftv" {
					require.Equal(t, "beeftv.app", c.Request.Host)
					require.Equal(t, "beeftv.app", c.GetString("entry_host"))
				}
				c.Status(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/probe", nil)
			req.Header.Set("X-BeefTV-Proxy-Token", tc.supplied)
			req.Header.Set("X-Forwarded-Host", "beeftv.app")
			req.Header.Set("Forwarded", "host=beeftv.app;proto=https")
			req.Header.Set("X-Original-Host", "beeftv.app")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.status == 204, called)
			require.NotContains(t, w.Body.String(), secret)
		})
	}
}

func TestBeefTVRoutesRetainEnterpriseGuardAndHideAPITools(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.NoRoute(func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/user/self", 204}, {"POST", "/api/user/login", 204},
		{"GET", "/api/user/topup/info", 204}, {"POST", "/api/user/pay", 204},
		{"POST", "/api/user/topup/resume", 204}, {"GET", "/console/topup", 204},
		{"POST", "/api/payments/enterprise/checkout", 204}, {"POST", "/api/payments/enterprise/reconcile", 204},
		{"POST", "/api/payments/enterprise/wechat/native", 204}, {"POST", "/api/payments/enterprise/wechat/reconcile", 204},
		{"POST", "/api/payments/wechat/notify", 204}, {"GET", "/api/payments/wechat/notify", 503},
		{"GET", "/api/payments/enterprise/wechat/native", 503},
		{"POST", "/api/payments/enterprise/alipay/checkout", 204}, {"POST", "/api/payments/enterprise/alipay/reconcile", 204},
		{"POST", "/api/payments/alipay/notify", 204}, {"GET", "/api/payments/alipay/notify", 503},
		{"GET", "/api/payments/alipay/return", 204}, {"POST", "/api/payments/alipay/return", 503},
		{"GET", "/api/payments/enterprise/alipay/checkout", 503},
		{"POST", "/api/payments/checkout", 503}, {"POST", "/api/payments/stripe/webhook", 503},
		{"POST", "/api/oauth/device/code", 204}, {"GET", "/desktop-auth", 204},
		{"GET", "/v1/models", 204}, {"POST", "/v1/video-references/uploads", 204}, {"GET", "/v1/video/batches/batch_123", 204},
		{"GET", "/api/token", 204}, {"POST", "/api/token", 204}, {"PUT", "/api/token", 204}, {"GET", "/api/token/1", 204}, {"DELETE", "/api/token/1", 204}, {"POST", "/api/token/1/key", 204},
		{"POST", "/api/token/1/test", 503}, {"POST", "/api/token/batch", 503}, {"GET", "/api/token/search", 503},
		{"GET", "/console/token", 204}, {"GET", "/console/token/new", 204}, {"GET", "/token", 204}, {"GET", "/token/new", 204},
		{"GET", "/api/user/aff", 204}, {"GET", "/api/user/aff/summary", 204}, {"GET", "/api/user/aff/invitees", 204},
		{"POST", "/api/user/aff_transfer", 204}, {"GET", "/console/invitation", 204}, {"GET", "/api/status-center", 404},
		{"GET", "/api/user/passkey", 404}, {"DELETE", "/api/user/passkey", 404},
		{"POST", "/api/user/passkey/register/begin", 404}, {"POST", "/api/user/passkey/login/begin", 404},
		{"POST", "/api/user/passkey/verify/begin", 404}, {"POST", "/api/user/passkey/verify/finish", 404},
		{"DELETE", "/api/user/12/reset_passkey", 404},
		{"POST", "/api/verify", 204},
		{"POST", "/api/user/login/2fa", 204}, {"POST", "/api/user/2fa/setup", 204},
		{"GET", "/api/user", 204}, {"GET", "/api/channel", 204},
		{"GET", "/api/subscription/admin/plans", 204}, {"POST", "/api/subscription", 503},
		{"POST", "/api/subscription/stripe/pay", 503}, {"GET", "/api/subscription/plans", 503},
		{"POST", "/api/user/checkin", 503}, {"POST", "/api/user/stripe/pay", 503},
		{"POST", "/api/user/creem/pay", 503}, {"POST", "/api/user/paypal/pay", 503},
		{"POST", "/api/user/waffo/pay", 503}, {"POST", "/api/user/infini/pay", 503},
		{"POST", "/api/user/feedback_survey/claim", 503}, {"GET", "/api/user/promotion", 503},
		{"DELETE", "/api/user/self", 503}, {"POST", "/api/user/topup", 503},
		{"GET", "/api/user/topup", 204}, {"POST", "/api/user/manage", 204},
		{"POST", "/api/payments/anyway/webhook", 204},
		{"GET", "/api/user/epay/notify", 204}, {"POST", "/api/user/epay/notify", 204},
		{"GET", "/api/user/epay/return", 204},
		{"POST", "/api/user/email/bind/start", 204}, {"POST", "/api/user/email/bind/resend", 204},
		{"GET", "/api/user/self/groups", 204}, {"DELETE", "/api/user/oauth/bindings/1", 204},
		{"GET", "/api/user/token", 204}, {"GET", "/api/user/token/self", 204},
		{"GET", "/api/artifacts/art_123/download", 204},
		{"HEAD", "/api/artifacts/art_123/download", 204},
		{"DELETE", "/api/artifacts/art_123/download", 503},
		{"GET", "/api/artifacts/a/b/download", 503},
		{"GET", "/api/artifacts/download", 503},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://beeftv.app"+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.method+" "+tc.path)
	}
	for _, path := range []string{"/api/token", "/api/user/aff", "/api/status-center"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://enterprise.beefapi.com"+path, nil))
		require.Equal(t, 204, w.Code, "legacy API boundary changed: "+path)
	}
	t.Setenv("ENTERPRISE_ENABLED", "false")
	for _, host := range []string{"beeftv.app", "enterprise.beefapi.com"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://"+host+"/api/user/self", nil))
		require.Equal(t, 503, w.Code, host)
	}
}

func TestDedicatedBeefTVServerRejectsUnknownHostsFailClosedByDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Leave BEEFTV_DEDICATED_SERVER unset to prove unknown hosts STILL fail closed.
	t.Setenv("BEEFTV_DEDICATED_SERVER", "")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("BEEFTV_ALLOWED_HOSTS", "custom.beeftv.example")

	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.Any("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	for _, tc := range []struct {
		host   string
		path   string
		status int
	}{
		{"evil.example", "/api/user/topup", http.StatusMisdirectedRequest},
		{"203.0.113.10", "/api/status", http.StatusMisdirectedRequest},
		{"beeftv.app", "/api/status", http.StatusNoContent},
		{"beeftv.app", "/api/user/token", http.StatusNoContent},
		{"beeftv.app", "/api/artifacts/art_1/download", http.StatusNoContent},
		{"custom.beeftv.example", "/api/status", http.StatusNoContent},
		{"127.0.0.1:18300", "/api/status", http.StatusNoContent},
		{"[::1]:18300", "/api/status", http.StatusNoContent},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+tc.host+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.host+" "+tc.path)
	}

	// Dedicated mode additionally rejects beefapi.com / enterprise.beefapi.com.
	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	for _, host := range []string{"beefapi.com", "global.beefapi.com", "enterprise.beefapi.com"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+"/api/status", nil))
		require.Equal(t, http.StatusMisdirectedRequest, w.Code, host)
	}

	// Dedicated BeefTV server has an isolated credential store and admits Passkey + /api/verify.
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/user/passkey", http.StatusNoContent},
		{"DELETE", "/api/user/passkey", http.StatusNoContent},
		{"POST", "/api/user/passkey/login/begin", http.StatusNoContent},
		{"POST", "/api/user/passkey/login/finish", http.StatusNoContent},
		{"POST", "/api/user/passkey/register/begin", http.StatusNoContent},
		{"POST", "/api/user/passkey/register/finish", http.StatusNoContent},
		{"POST", "/api/user/passkey/verify/begin", http.StatusNoContent},
		{"POST", "/api/user/passkey/verify/finish", http.StatusNoContent},
		{"DELETE", "/api/user/12/reset_passkey", http.StatusNoContent},
		{"POST", "/api/verify", http.StatusNoContent},
		{"GET", "/api/status-center", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, nil))
		require.Equal(t, tc.status, w.Code, tc.method+" "+tc.path)
	}
}
