package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newAnalyticsMCPAuthTestEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(SiteContext())
	r.Use(EnterpriseLocalBoundary())
	g := r.Group("/api/admin/analytics")
	g.Use(AdminAnalyticsMCPAuth())
	g.POST("/mcp", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"ok":     true,
			"caller": AdminAnalyticsMCPCallerFromContext(c.Request.Context()),
			"ip":     AdminAnalyticsMCPClientIPFromContext(c.Request.Context()),
		})
	})
	return r
}

func TestAdminAnalyticsMCPAuthFailClosedAndValidation(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	engine := newAnalyticsMCPAuthTestEngine()

	t.Run("unconfigured returns 503", func(t *testing.T) {
		t.Setenv(AdminAnalyticsMCPTokensEnv, "")
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "beeftv.cn"
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		require.Equal(t, "noindex, nofollow", rec.Header().Get("X-Robots-Tag"))
	})

	for _, tc := range []struct {
		name string
		env  string
	}{
		{name: "secret shorter than 32 bytes", env: "analyst:short_secret"},
		{name: "empty label before colon", env: ":btva_0123456789abcdef0123456789abcdef"},
		{name: "whitespace inside secret", env: "analyst:btva_0123456789 abcdef0123456789abcdef"},
		{name: "duplicate secrets", env: "a:btva_0123456789abcdef0123456789abcdef,b:btva_0123456789abcdef0123456789abcdef"},
		{name: "one weak secret poisons config", env: "good:btva_0123456789abcdef0123456789abcdef,bad:too_short"},
	} {
		t.Run("misconfigured fails closed: "+tc.name, func(t *testing.T) {
			t.Setenv(AdminAnalyticsMCPTokensEnv, tc.env)
			req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
			req.Host = "beeftv.cn"
			req.Header.Set("Authorization", "Bearer btva_0123456789abcdef0123456789abcdef")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		})
	}
}

func TestAdminAnalyticsMCPAuthBearerAndBoundary(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	analystToken := "btva_analyst_0123456789abcdef0123456789abcd"
	bareToken := "btva_bare__fedcba9876543210fedcba9876543210"
	t.Setenv(AdminAnalyticsMCPTokensEnv, "analyst:"+analystToken+","+bareToken)

	engine := newAnalyticsMCPAuthTestEngine()

	t.Run("missing auth returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "beeftv.cn"
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.Contains(t, rec.Header().Get("WWW-Authenticate"), "Bearer")
	})

	t.Run("wrong bearer token returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "beeftv.cn"
		req.Header.Set("Authorization", "Bearer btva_wrong_0123456789abcdef0123456789abcdef")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("non-bearer scheme returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "beeftv.cn"
		req.Header.Set("Authorization", "Basic "+analystToken)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("valid labeled token succeeds on beeftv.cn", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "beeftv.cn"
		req.Header.Set("Authorization", "Bearer "+analystToken)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		require.Contains(t, rec.Body.String(), `"caller":"analyst"`)
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
	})

	t.Run("valid bare token succeeds with synthetic label", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "beeftv.cn"
		req.Header.Set("Authorization", "bearer "+bareToken)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
		require.Contains(t, rec.Body.String(), `"caller":"token-2"`)
	})

	t.Run("non-beeftv enterprise host blocks admin analytics mcp", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", strings.NewReader(`{}`))
		req.Host = "enterprise.beefapi.com"
		req.Header.Set("Authorization", "Bearer "+analystToken)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})
}

func TestAdminAnalyticsMCPAuthConcurrencyCap(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	tok := "btva_conc_0123456789abcdef0123456789abcdef01"
	t.Setenv(AdminAnalyticsMCPTokensEnv, "analyst:"+tok)

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan int, 1)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/mcp", newAdminAnalyticsMCPAuth(1), func(c *gin.Context) {
		close(entered)
		<-release
		c.Status(http.StatusOK)
	})

	go func() {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		done <- rec.Code
	}()

	<-entered
	req2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req2.Header.Set("Authorization", "Bearer "+tok)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code)
	require.Equal(t, "2", rec2.Header().Get("Retry-After"))

	close(release)
	require.Equal(t, http.StatusOK, <-done)
}
