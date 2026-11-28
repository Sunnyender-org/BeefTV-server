package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestKeyUsageRateLimitDoesNotBlockLogin(t *testing.T) {
	redis, enabled := common.RedisEnabled, common.CriticalRateLimitEnable
	n, duration := common.CriticalRateLimitNum, common.CriticalRateLimitDuration
	common.RedisEnabled = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 1
	common.CriticalRateLimitDuration = 60
	t.Cleanup(func() {
		common.RedisEnabled = redis
		common.CriticalRateLimitEnable = enabled
		common.CriticalRateLimitNum = n
		common.CriticalRateLimitDuration = duration
	})
	r := gin.New()
	r.GET("/usage", func(c *gin.Context) { c.Set("id", 90217) }, UsageQueryRateLimit(), func(c *gin.Context) { c.Status(200) })
	r.GET("/login", CriticalRateLimit(), func(c *gin.Context) { c.Status(200) })
	call := func(path string) int {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "192.0.2.217:43210"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	for i := 0; i < 120; i++ {
		require.Equal(t, 200, call("/usage"))
	}
	require.Equal(t, 429, call("/usage"))
	require.Equal(t, 200, call("/login"))
}
