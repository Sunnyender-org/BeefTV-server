package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func pinInMemoryRateLimitForTest(t *testing.T) {
	t.Helper()
	prev := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = prev
	})
}

func TestParsePositiveEnvInt(t *testing.T) {
	t.Setenv("TEST_SYNC_LIMIT", "")
	require.Equal(t, 600, parsePositiveEnvInt("TEST_SYNC_LIMIT", 600))

	t.Setenv("TEST_SYNC_LIMIT", "0")
	require.Equal(t, 600, parsePositiveEnvInt("TEST_SYNC_LIMIT", 600))

	t.Setenv("TEST_SYNC_LIMIT", "-5")
	require.Equal(t, 600, parsePositiveEnvInt("TEST_SYNC_LIMIT", 600))

	t.Setenv("TEST_SYNC_LIMIT", "abc")
	require.Equal(t, 600, parsePositiveEnvInt("TEST_SYNC_LIMIT", 600))

	t.Setenv("TEST_SYNC_LIMIT", "1200")
	require.Equal(t, 1200, parsePositiveEnvInt("TEST_SYNC_LIMIT", 600))
}

func TestCloudSyncTrustedIngressAllowlistAndBudgets(t *testing.T) {
	pinInMemoryRateLimitForTest(t)
	gin.SetMode(gin.TestMode)

	allowlist := parseTrustedSyncIPAllowlist("203.0.113.10, 198.51.100.0/24, ::ffff:198.51.101.0/120, 0.0.0.0/0, ::/0, ::ffff:10.0.0.0/90, ::ffff:1.2.3.4/96, ::ffff:0.0.0.0/96, invalid-entry, ")
	require.True(t, allowlist.contains("203.0.113.10"))
	require.True(t, allowlist.contains("198.51.100.42"))
	require.True(t, allowlist.contains("198.51.101.42"))
	require.True(t, allowlist.contains("::ffff:203.0.113.10"))
	require.False(t, allowlist.contains("192.0.2.5"))
	require.False(t, allowlist.contains("10.0.0.1"))
	require.False(t, allowlist.contains("1.2.3.4"))
	require.False(t, allowlist.contains("2001:db8::1"))
	require.False(t, allowlist.contains("not-an-ip"))

	r := gin.New()
	r.Use(newCloudSyncIngressLimiter(2, 5, 60, "203.0.113.10, 198.51.100.0/24"))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	doReq := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = ip + ":12345"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Untrusted IP gets 2 allowed, 3rd returns 429 with policy header.
	require.Equal(t, http.StatusOK, doReq("192.0.2.7").Code)
	require.Equal(t, http.StatusOK, doReq("192.0.2.7").Code)
	blocked := doReq("192.0.2.7")
	require.Equal(t, http.StatusTooManyRequests, blocked.Code)
	require.Equal(t, "beeftv-cloud-sync-ingress", blocked.Header().Get("X-RateLimit-Policy"))
	require.NotEmpty(t, blocked.Header().Get("Retry-After"))

	// Equivalent IPv4 and IPv4-mapped IPv6 representations share the same canonical bucket.
	for i := 0; i < 3; i++ {
		require.Equal(t, http.StatusOK, doReq("203.0.113.10").Code)
	}
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "[::ffff:203.0.113.10]:12345"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	trustedBlocked := doReq("203.0.113.10")
	require.Equal(t, http.StatusTooManyRequests, trustedBlocked.Code)
	require.Equal(t, "beeftv-cloud-sync-ingress", trustedBlocked.Header().Get("X-RateLimit-Policy"))

	// Trusted CIDR IP gets its own trusted budget independent of untrusted.
	for i := 0; i < 5; i++ {
		require.Equal(t, http.StatusOK, doReq("198.51.100.9").Code)
	}
	require.Equal(t, http.StatusTooManyRequests, doReq("198.51.100.9").Code)
}

func TestCloudSyncPerUserLimitsEnforcedIndependentlyOfTrustedIP(t *testing.T) {
	pinInMemoryRateLimitForTest(t)
	gin.SetMode(gin.TestMode)
	t.Setenv("BEEFTV_CLOUD_SYNC_READ_RATE_LIMIT", "2")
	t.Setenv("BEEFTV_CLOUD_SYNC_WRITE_RATE_LIMIT", "1")
	t.Setenv("BEEFTV_CLOUD_SYNC_TRUSTED_IPS", "203.0.113.99")

	r := gin.New()
	r.Use(BeefTVCloudSyncIngressRateLimit())
	r.Use(func(c *gin.Context) {
		c.Set("id", 990001)
		c.Next()
	})
	r.GET("/r", BeefTVCloudSyncReadRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.PUT("/w", BeefTVCloudSyncWriteRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })

	get := func() int {
		req := httptest.NewRequest(http.MethodGet, "/r", nil)
		req.RemoteAddr = "203.0.113.99:5555"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	put := func() int {
		req := httptest.NewRequest(http.MethodPut, "/w", nil)
		req.RemoteAddr = "203.0.113.99:5555"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, http.StatusOK, get())
	require.Equal(t, http.StatusOK, get())
	require.Equal(t, http.StatusTooManyRequests, get())

	require.Equal(t, http.StatusOK, put())
	require.Equal(t, http.StatusTooManyRequests, put())
}

func TestBeefTVCloudSyncIngressRateLimitEnvWiringAndDefaults(t *testing.T) {
	pinInMemoryRateLimitForTest(t)
	gin.SetMode(gin.TestMode)

	require.Equal(t, 600, defaultCloudSyncIngressRateLimit)
	require.Equal(t, 24000, defaultCloudSyncTrustedIngressRateLimit)
	require.Equal(t, 600, defaultCloudSyncReadRateLimit)
	require.Equal(t, 240, defaultCloudSyncWriteRateLimit)

	t.Setenv("BEEFTV_CLOUD_SYNC_INGRESS_RATE_LIMIT", "2")
	t.Setenv("BEEFTV_CLOUD_SYNC_TRUSTED_INGRESS_RATE_LIMIT", "5")
	t.Setenv("BEEFTV_CLOUD_SYNC_TRUSTED_IPS", "203.0.113.50")

	r := gin.New()
	r.Use(BeefTVCloudSyncIngressRateLimit())
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	doReq := func(ip string) int {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = ip + ":12345"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	// Untrusted IP is capped at BEEFTV_CLOUD_SYNC_INGRESS_RATE_LIMIT (2).
	require.Equal(t, http.StatusOK, doReq("198.51.100.77"))
	require.Equal(t, http.StatusOK, doReq("198.51.100.77"))
	require.Equal(t, http.StatusTooManyRequests, doReq("198.51.100.77"))

	// Trusted IP is capped at BEEFTV_CLOUD_SYNC_TRUSTED_INGRESS_RATE_LIMIT (5).
	for i := 0; i < 5; i++ {
		require.Equal(t, http.StatusOK, doReq("203.0.113.50"))
	}
	require.Equal(t, http.StatusTooManyRequests, doReq("203.0.113.50"))
}
