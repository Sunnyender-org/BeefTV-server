package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// The same scenarios exercise the in-memory fallback and a disposable local
// Redis instance. Never point BEEFAPI_TEST_REDIS_ADDR at a shared/production DB.
func TestConsoleOperationRateLimitIsolation(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			oldEnabled, oldRDB := common.RedisEnabled, common.RDB
			t.Cleanup(func() { common.RedisEnabled, common.RDB = oldEnabled, oldRDB })
			common.RedisEnabled = backend == "redis"
			if common.RedisEnabled {
				addr := os.Getenv("BEEFAPI_TEST_REDIS_ADDR")
				if addr == "" {
					t.Skip("set BEEFAPI_TEST_REDIS_ADDR for real Redis verification")
				}
				client := redis.NewClient(&redis.Options{Addr: addr})
				require.NoError(t, client.Ping(context.Background()).Err())
				common.RDB = client
				t.Cleanup(func() { _ = client.Close() })
			}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				id, _ := strconv.Atoi(c.GetHeader("Test-User"))
				if id > 0 {
					c.Set("id", id)
				}
			})
			ok := func(c *gin.Context) { c.Status(http.StatusOK) }
			r.GET("/logs", UsageQueryRateLimit(), ok)
			r.GET("/usage", UsageQueryRateLimit(), ok)
			r.POST("/key", TokenKeyReadRateLimit(), ok)
			r.POST("/batch", TokenKeyReadRateLimit(), ok)
			r.POST("/test", TokenTestRateLimit(), ok)
			user := int(time.Now().UnixNano()%1000000000) + 10000
			call := func(method, path string, id int, ip string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, nil)
				req.Header.Set("Test-User", strconv.Itoa(id))
				req.RemoteAddr = ip + ":1234"
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				return w
			}
			ip := "198.51.100.220"
			for i := 0; i < 120; i++ {
				require.Equal(t, 200, call("GET", "/logs", user, ip).Code)
			}
			limited := call("GET", "/usage", user, "198.51.100.221")
			require.Equal(t, 429, limited.Code)
			require.Equal(t, "usage-query", limited.Header().Get("X-RateLimit-Policy"))
			delay, err := strconv.Atoi(limited.Header().Get("Retry-After"))
			require.NoError(t, err)
			require.Greater(t, delay, 0)
			require.LessOrEqual(t, delay, 60)
			require.Equal(t, 200, call("GET", "/logs", user+1, ip).Code)
			for i := 0; i < 60; i++ {
				require.Equal(t, 200, call("POST", "/key", user, ip).Code)
			}
			require.Equal(t, 429, call("POST", "/batch", user, "198.51.100.221").Code)
			require.Equal(t, 200, call("POST", "/batch", user+1, ip).Code)
			for i := 0; i < 10; i++ {
				require.Equal(t, 200, call("POST", "/test", user, ip).Code)
			}
			require.Equal(t, 429, call("POST", "/test", user, ip).Code)
			require.Equal(t, 401, call("POST", "/key", 0, ip).Code)
		})
	}
}
