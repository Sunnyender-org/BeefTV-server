package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSetUpLoggerRedactsCallbackQueryStringsEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	oldWriter := gin.DefaultWriter
	gin.DefaultWriter = &buf
	t.Cleanup(func() {
		gin.DefaultWriter = oldWriter
	})

	engine := gin.New()
	SetUpLogger(engine)
	engine.POST(constant.ProviderCallbackPath+":provider", RouteTag("api"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	engine.POST(constant.VideoCallbackPath+":task_id", RouteTag("api"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	engine.GET("/v1/media/tasks/:id", RouteTag("relay"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	rec1 := httptest.NewRecorder()
	engine.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, constant.ProviderCallbackPath+"vod?sig=E1sPGvdunZOdt8iWElno&extra_sign=leak999", nil))
	require.Equal(t, http.StatusOK, rec1.Code)

	rec2 := httptest.NewRecorder()
	engine.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, constant.VideoCallbackPath+"task_abc?sig=secretSig123&attempt=2", nil))
	require.Equal(t, http.StatusOK, rec2.Code)

	rec3 := httptest.NewRecorder()
	engine.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/v1/media/tasks/123?media_type=image&token=tokSecret456", nil))
	require.Equal(t, http.StatusOK, rec3.Code)

	logged := buf.String()
	require.Contains(t, logged, constant.ProviderCallbackPath+"vod?[REDACTED]")
	require.Contains(t, logged, constant.VideoCallbackPath+"task_abc?[REDACTED]")
	require.Contains(t, logged, "/v1/media/tasks/123?media_type=image&token=[REDACTED]")
	require.NotContains(t, logged, "E1sPGvdunZOdt8iWElno")
	require.NotContains(t, logged, "leak999")
	require.NotContains(t, logged, "secretSig123")
	require.NotContains(t, logged, "tokSecret456")
}
