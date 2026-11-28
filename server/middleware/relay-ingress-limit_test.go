package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestShouldLimitRelayIngressScopesOnlyModelAPIPaths(t *testing.T) {
	tests := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodPost, "/v1/chat/completions", true},
		{http.MethodGet, "/v1/models", true},
		{http.MethodPost, "/v1beta/models/gemini:generateContent", true},
		{http.MethodPost, "/responses", true},
		{http.MethodPost, "/backend-api/codex/responses/compact", true},
		{http.MethodPost, "/mj/submit/imagine", true},
		{http.MethodPost, "/fast/mj/submit/imagine", true},
		{http.MethodPost, "/suno/submit/music", true},
		{http.MethodGet, "/", false},
		{http.MethodGet, "/assets/app.js", false},
		{http.MethodGet, "/api/user/self", false},
		{http.MethodGet, "/v1/images/proxy", false},
		{http.MethodPost, "/pg/chat/completions", false},
		{http.MethodOptions, "/v1/chat/completions", false},
	}

	for _, test := range tests {
		t.Run(test.method+" "+test.path, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, nil)
			require.Equal(t, test.want, shouldLimitRelayIngress(request))
		})
	}
}

func TestMemoryRelayIngressRateUsesBurstAndRefills(t *testing.T) {
	now := time.Unix(1000, 0)
	store := newMemoryRelayIngressStore()
	store.now = func() time.Time { return now }

	allowed, err := store.AllowRate(context.Background(), "203.0.113.7", 2, 2)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = store.AllowRate(context.Background(), "203.0.113.7", 2, 2)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = store.AllowRate(context.Background(), "203.0.113.7", 2, 2)
	require.NoError(t, err)
	require.False(t, allowed)

	now = now.Add(500 * time.Millisecond)
	allowed, err = store.AllowRate(context.Background(), "203.0.113.7", 2, 2)
	require.NoError(t, err)
	require.True(t, allowed)
}

func TestMemoryRelayIngressCleanupRemovesExpiredLeases(t *testing.T) {
	now := time.Unix(1000, 0)
	store := newMemoryRelayIngressStore()
	store.now = func() time.Time { return now }
	store.leases["203.0.113.8"] = map[string]time.Time{
		"expired": now.Add(-time.Second),
	}

	store.cleanupIdleBuckets(now)
	require.NotContains(t, store.leases, "203.0.113.8")
}

func TestRelayIngressLimitRejectsRateWithoutTouchingWebPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayIngressTestState(t, common.RelayIngressLimitConfig{
		Enabled:            true,
		RatePerSecond:      1,
		Burst:              1,
		MaxConcurrentPerIP: 10,
	})

	router := gin.New()
	router.Use(RelayIngressLimit())
	router.Any("/*path", func(c *gin.Context) { c.Status(http.StatusOK) })

	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusOK, first.Code)

	second := httptest.NewRecorder()
	router.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusTooManyRequests, second.Code)
	require.Equal(t, "1", second.Header().Get("Retry-After"))
	require.Equal(t, "relay-ip", second.Header().Get("X-BeefAPI-Limit-Scope"))

	web := httptest.NewRecorder()
	router.ServeHTTP(web, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	require.Equal(t, http.StatusOK, web.Code)
}

func TestRelayIngressLimitRejectsSecondActiveRequestAndReleases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayIngressTestState(t, common.RelayIngressLimitConfig{
		Enabled:            true,
		RatePerSecond:      100,
		Burst:              100,
		MaxConcurrentPerIP: 1,
	})

	started := make(chan struct{}, 1)
	unblock := make(chan struct{})
	router := gin.New()
	router.Use(RelayIngressLimit())
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		if c.Query("block") == "1" {
			started <- struct{}{}
			<-unblock
		}
		c.Status(http.StatusOK)
	})

	firstRecorder := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		router.ServeHTTP(firstRecorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions?block=1", nil))
		close(firstDone)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not enter the handler")
	}

	secondRecorder := httptest.NewRecorder()
	router.ServeHTTP(secondRecorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusTooManyRequests, secondRecorder.Code)
	require.Equal(t, "1", secondRecorder.Header().Get("Retry-After"))

	close(unblock)
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not finish")
	}
	require.Equal(t, http.StatusOK, firstRecorder.Code)

	thirdRecorder := httptest.NewRecorder()
	router.ServeHTTP(thirdRecorder, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusOK, thirdRecorder.Code)
}

func restoreRelayIngressTestState(t *testing.T, cfg common.RelayIngressLimitConfig) {
	previousConfig := common.GetRelayIngressLimitConfig()
	previousRedisEnabled := common.RedisEnabled
	previousFallback := fallbackRelayIngressStore
	common.SetRelayIngressLimitConfig(cfg)
	common.RedisEnabled = false
	fallbackRelayIngressStore = newMemoryRelayIngressStore()
	t.Cleanup(func() {
		common.SetRelayIngressLimitConfig(previousConfig)
		common.RedisEnabled = previousRedisEnabled
		fallbackRelayIngressStore = previousFallback
	})
}
