package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCORSExposesRetryAfterHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(CORS())
	engine.GET("/limited", func(c *gin.Context) {
		c.Header("Retry-After", "60")
		c.Status(http.StatusTooManyRequests)
	})

	request := httptest.NewRequest(http.MethodGet, "/limited", nil)
	request.Header.Set("Origin", "https://client.example")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusTooManyRequests, recorder.Code)
	require.Contains(
		t,
		strings.Split(recorder.Header().Get("Access-Control-Expose-Headers"), ","),
		"Retry-After",
	)
}
