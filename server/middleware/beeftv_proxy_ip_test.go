package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVProxyVisitorsHaveSeparateRateLimits(t *testing.T) {
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	secret := strings.Repeat("s", 32)
	t.Setenv("BEEFTV_PROXY_SECRET", secret)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = previousRedis }()
	engine := gin.New()
	engine.Use(SiteContext(), rateLimitFactory(1, 60, t.Name()))
	engine.GET("/", func(c *gin.Context) { c.Status(http.StatusOK) })
	request := func(ip, token string) int {
		r := httptest.NewRequest("GET", "https://enterprise.beefapi.com/", nil)
		r.RemoteAddr = "[2a06:98c0:3600::103]:443"
		r.Header.Set("X-BeefTV-Client-IP", ip)
		if token != "" {
			r.Header.Set("X-BeefTV-Proxy-Token", token)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w.Code
	}
	require.Equal(t, 200, request("203.0.113.10", secret))
	require.Equal(t, 200, request("203.0.113.11", secret))
	require.Equal(t, 429, request("203.0.113.10", secret))
	require.Equal(t, 403, request("203.0.113.12", "wrong"))
	require.Equal(t, 400, request("203.0.113.10,203.0.113.11", secret))
	// An unauthenticated caller cannot choose a different bucket by changing the header.
	require.Equal(t, 200, request("203.0.113.12", ""))
	require.Equal(t, 429, request("203.0.113.13", ""))
}

func proxyVisitorRequest(engine *gin.Engine, path, ip, secret string) int {
	r := httptest.NewRequest("GET", "https://enterprise.beefapi.com"+path, nil)
	r.RemoteAddr = "[2a06:98c0:3600::103]:443"
	r.Header.Set("X-BeefTV-Proxy-Token", secret)
	r.Header.Set("X-BeefTV-Client-IP", ip)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, r)
	return w.Code
}

func TestBeefTVEmailVerificationVisitorsHaveSeparateLimits(t *testing.T) {
	secret := strings.Repeat("v", 32)
	t.Setenv("BEEFTV_PROXY_SECRET", secret)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = previousRedis }()
	engine := gin.New()
	engine.Use(SiteContext(), EmailVerificationRateLimit())
	engine.GET("/", func(c *gin.Context) { c.Status(http.StatusOK) })
	for _, ip := range []string{"203.0.113.201", "203.0.113.202"} {
		require.Equal(t, 200, proxyVisitorRequest(engine, "/", ip, secret))
		require.Equal(t, 200, proxyVisitorRequest(engine, "/", ip, secret))
		require.Equal(t, 429, proxyVisitorRequest(engine, "/", ip, secret))
	}
}

func TestBeefTVRelayVisitorsHaveSeparateRateAndConcurrencyLimits(t *testing.T) {
	secret := strings.Repeat("r", 32)
	t.Setenv("BEEFTV_PROXY_SECRET", secret)
	for _, mode := range []string{"rate", "concurrency"} {
		t.Run(mode, func(t *testing.T) {
			cfg := common.RelayIngressLimitConfig{Enabled: true, MaxConcurrentPerIP: 1}
			if mode == "rate" {
				cfg.RatePerSecond, cfg.Burst = 1, 1
			}
			restoreRelayIngressTestState(t, cfg)
			engine := gin.New()
			engine.Use(SiteContext(), RelayIngressLimit())
			engine.GET("/v1/models", func(c *gin.Context) {
				if c.Query("nested") == "1" {
					require.Equal(t, 200, proxyVisitorRequest(engine, "/v1/models", "203.0.113.212", secret))
					require.Equal(t, 429, proxyVisitorRequest(engine, "/v1/models", "203.0.113.211", secret))
				}
				c.Status(200)
			})
			require.Equal(t, 200, proxyVisitorRequest(engine, "/v1/models?nested=1", "203.0.113.211", secret))
		})
	}
}

type proxyCaptchaTransport struct{ ip string }

func (p *proxyCaptchaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	_ = r.ParseForm()
	p.ip = r.Form.Get("remoteip")
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"success":true}`)), Request: r}, nil
}

func TestBeefTVTurnstileUsesVerifiedVisitorIP(t *testing.T) {
	secret := strings.Repeat("c", 32)
	t.Setenv("BEEFTV_PROXY_SECRET", secret)
	previousClient, previousEnabled := http.DefaultClient, common.TurnstileCheckEnabled
	previousSiteKey, previousSecretKey := common.TurnstileSiteKey, common.TurnstileSecretKey
	transport := &proxyCaptchaTransport{}
	http.DefaultClient = &http.Client{Transport: transport}
	common.TurnstileCheckEnabled = true
	common.TurnstileSiteKey = "fixture-site-key"
	common.TurnstileSecretKey = "fixture-secret-key"
	defer func() {
		http.DefaultClient = previousClient
		common.TurnstileCheckEnabled = previousEnabled
		common.TurnstileSiteKey = previousSiteKey
		common.TurnstileSecretKey = previousSecretKey
	}()
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("fixture-cookie-secret"))), SiteContext(), TurnstileCheck())
	engine.GET("/", func(c *gin.Context) { c.Status(200) })
	require.Equal(t, 200, proxyVisitorRequest(engine, "/?turnstile=fixture", "203.0.113.221", secret))
	require.Equal(t, "203.0.113.221", transport.ip)
}
