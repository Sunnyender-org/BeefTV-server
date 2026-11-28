package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGlobalAPIRateLimitSeparatesSignedInUsersBehindOneIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousRedisEnabled := common.RedisEnabled
	previousEnabled := common.GlobalApiRateLimitEnable
	previousLimit := common.GlobalApiRateLimitNum
	previousDuration := common.GlobalApiRateLimitDuration
	common.RedisEnabled = false
	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 1
	common.GlobalApiRateLimitDuration = 60
	t.Cleanup(func() {
		common.RedisEnabled = previousRedisEnabled
		common.GlobalApiRateLimitEnable = previousEnabled
		common.GlobalApiRateLimitNum = previousLimit
		common.GlobalApiRateLimitDuration = previousDuration
	})

	engine := gin.New()
	store := cookie.NewStore([]byte("global-api-rate-limit-test-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/__test/session/:id", func(c *gin.Context) {
		var userID int
		_, err := fmt.Sscanf(c.Param("id"), "%d", &userID)
		require.NoError(t, err)
		session := sessions.Default(c)
		session.Set("id", userID)
		require.NoError(t, session.Save())
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)

	sharedIP := fmt.Sprintf("198.51.100.%d:43123", time.Now().UnixNano()%200+1)
	userOneCookie := issueRateLimitTestSession(t, engine, 71001)
	userTwoCookie := issueRateLimitTestSession(t, engine, 71002)

	require.Equal(t, http.StatusOK, serveRateLimitTestRequest(engine, sharedIP, userOneCookie).Code)
	rotatedIP := fmt.Sprintf("192.0.2.%d:43123", time.Now().UnixNano()%200+1)
	limitedUserOne := serveRateLimitTestRequest(engine, rotatedIP, userOneCookie)
	require.Equal(t, http.StatusTooManyRequests, limitedUserOne.Code)
	require.NotEmpty(t, limitedUserOne.Header().Get("Retry-After"))

	// A second signed-in user on the same carrier/proxy egress gets an
	// independent coarse bucket instead of inheriting user one's 429.
	require.Equal(t, http.StatusOK, serveRateLimitTestRequest(engine, sharedIP, userTwoCookie).Code)
}

func TestGlobalAPIRateLimitKeepsUnauthenticatedTrafficOnIPBucket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousRedisEnabled := common.RedisEnabled
	previousEnabled := common.GlobalApiRateLimitEnable
	previousLimit := common.GlobalApiRateLimitNum
	previousDuration := common.GlobalApiRateLimitDuration
	common.RedisEnabled = false
	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 1
	common.GlobalApiRateLimitDuration = 60
	t.Cleanup(func() {
		common.RedisEnabled = previousRedisEnabled
		common.GlobalApiRateLimitEnable = previousEnabled
		common.GlobalApiRateLimitNum = previousLimit
		common.GlobalApiRateLimitDuration = previousDuration
	})

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("global-api-rate-limit-ip-test-secret"))))
	SetApiRouter(engine)
	remoteAddr := fmt.Sprintf("203.0.113.%d:43123", time.Now().UnixNano()%200+1)

	require.Equal(t, http.StatusOK, serveRateLimitTestRequest(engine, remoteAddr, nil).Code)
	limited := serveRateLimitTestRequest(engine, remoteAddr, nil)
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	require.NotEmpty(t, limited.Header().Get("Retry-After"))
}

func issueRateLimitTestSession(t *testing.T, engine http.Handler, userID int) *http.Cookie {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/__test/session/%d", userID), nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusNoContent, response.Code)
	require.NotEmpty(t, response.Result().Cookies())
	return response.Result().Cookies()[0]
}

func serveRateLimitTestRequest(engine http.Handler, remoteAddr string, sessionCookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/api/about", nil)
	request.RemoteAddr = remoteAddr
	if sessionCookie != nil {
		request.AddCookie(sessionCookie)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestGlobalAPIRateLimitSeparatesMonitoringAndCredentialRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldRedis, oldEnabled := common.RedisEnabled, common.GlobalApiRateLimitEnable
	oldLimit, oldDuration := common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	common.RedisEnabled, common.GlobalApiRateLimitEnable = false, true
	common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = 1, 60
	t.Cleanup(func() {
		common.RedisEnabled, common.GlobalApiRateLimitEnable = oldRedis, oldEnabled
		common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = oldLimit, oldDuration
	})
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("coarse-isolation-test"))))
	engine.GET("/__test/session/:id", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("id", 71901)
		require.NoError(t, s.Save())
		c.Status(204)
	})
	// Matched route patterns are the identity, not arbitrary URL ids or headers.
	api := engine.Group("/api", middleware.GlobalAPIRateLimit())
	ok := func(c *gin.Context) { c.Status(200) }
	api.GET("/log/token", ok)
	api.GET("/usage/token/", ok)
	api.POST("/token/:id/key", ok)
	api.POST("/token/batch/keys", ok)
	api.POST("/token/:id/test", ok)
	api.GET("/about", ok)
	sessionCookie := issueRateLimitTestSession(t, engine, 71901)
	for _, signedIn := range []bool{false, true} {
		call := func(method, path string) int {
			req := httptest.NewRequest(method, path, nil)
			req.RemoteAddr = "198.51.100.231:1234"
			if signedIn {
				req.AddCookie(sessionCookie)
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			return w.Code
		}
		require.Equal(t, 200, call("GET", "/api/log/token"))
		require.Equal(t, 429, call("GET", "/api/usage/token/"))
		require.Equal(t, 200, call("POST", "/api/token/1/key"))
		require.Equal(t, 429, call("POST", "/api/token/2/key"))
		require.Equal(t, 429, call("POST", "/api/token/batch/keys"))
		require.Equal(t, 200, call("POST", "/api/token/1/test"))
		require.Equal(t, 200, call("GET", "/api/about"))
	}
}
