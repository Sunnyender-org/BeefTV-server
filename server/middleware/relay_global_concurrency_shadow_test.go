package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGlobalConcurrencyShadowObservesWithoutRejecting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resetGlobalConcurrencyShadowForTest()
	t.Cleanup(resetGlobalConcurrencyShadowForTest)

	previous := common.GetRelayIngressLimitConfig()
	cfg := previous
	cfg.Enabled = false
	cfg.GlobalConcurrencyShadowLimit = 1
	common.SetRelayIngressLimitConfig(cfg)
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(previous) })

	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, c.Request.Header.Get("X-Request-Id"))
		c.Next()
	})
	router.Use(RelayIngressLimit())
	router.POST("/v1/responses", func(c *gin.Context) {
		arrived <- struct{}{}
		<-release
		c.Status(http.StatusOK)
	})

	codes := make(chan int, 2)
	start := func(id string) {
		go func() {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			req.Header.Set("X-Request-Id", id)
			router.ServeHTTP(rec, req)
			codes <- rec.Code
		}()
	}
	start("shadow-one")
	start("shadow-two")
	<-arrived
	<-arrived

	stats := SnapshotGlobalConcurrencyShadow()
	require.True(t, stats.Enabled)
	require.Equal(t, 1, stats.Limit)
	require.Equal(t, int64(2), stats.Current)
	require.Equal(t, int64(2), stats.Peak)
	require.Equal(t, int64(1), stats.WouldExceed)
	require.Equal(t, "memory", stats.Backend)

	close(release)
	require.Equal(t, http.StatusOK, <-codes)
	require.Equal(t, http.StatusOK, <-codes)
}

func TestGlobalConcurrencyShadowDisabledDoesNotCount(t *testing.T) {
	resetGlobalConcurrencyShadowForTest()
	t.Cleanup(resetGlobalConcurrencyShadowForTest)
	previous := common.GetRelayIngressLimitConfig()
	cfg := previous
	cfg.Enabled = false
	cfg.GlobalConcurrencyShadowLimit = 0
	common.SetRelayIngressLimitConfig(cfg)
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(previous) })

	router := gin.New()
	router.Use(RelayIngressLimit())
	router.POST("/v1/responses", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	stats := SnapshotGlobalConcurrencyShadow()
	require.False(t, stats.Enabled)
	require.Equal(t, int64(0), stats.Current)
	require.Equal(t, "off", stats.Backend)
}
