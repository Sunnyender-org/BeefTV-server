package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The provider cannot hold a session or a token, so the callback route must
// stay outside every authenticated group; the signed task URL inside the
// handler is the credential. A regression that wraps this route in auth would
// silently disable the only recovery path for a lost create response.
func TestVideoCallbackRouteStaysPublicAndRejectsUnsignedCallers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })

	var logBuf bytes.Buffer
	oldWriter := gin.DefaultWriter
	gin.DefaultWriter = &logBuf
	t.Cleanup(func() { gin.DefaultWriter = oldWriter })

	engine := gin.New()
	middleware.SetUpLogger(engine)
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("router-callback-test-secret"))))
	SetApiRouter(engine)

	registeredPaths := make(map[string]bool)
	for _, r := range engine.Routes() {
		if r.Method == http.MethodPost {
			registeredPaths[r.Path] = true
		}
	}
	require.True(t, registeredPaths[constant.VideoCallbackPath+":task_id"])
	require.True(t, registeredPaths[constant.ProviderCallbackPath+":provider"])

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, constant.VideoCallbackPath+"task_unsigned?sig=rawTaskSigLeak", strings.NewReader(`{"id":"cgt-unsigned"}`))
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(recorder, request)

	// Not 401/403: authentication is not what stops an unsigned caller. The
	// handler answers 404 and reveals nothing about the task.
	require.Equal(t, http.StatusNotFound, recorder.Code, recorder.Body.String())

	providerRecorder := httptest.NewRecorder()
	providerRequest := httptest.NewRequest(http.MethodPost, constant.ProviderCallbackPath+"vod?sig=rawVodSigLeak", strings.NewReader(`{"EventType":"AigcVideoTaskComplete"}`))
	providerRequest.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(providerRecorder, providerRequest)
	require.Equal(t, http.StatusNotFound, providerRecorder.Code, providerRecorder.Body.String())

	logged := logBuf.String()
	require.Contains(t, logged, constant.VideoCallbackPath+"task_unsigned?[REDACTED]")
	require.Contains(t, logged, constant.ProviderCallbackPath+"vod?[REDACTED]")
	require.NotContains(t, logged, "rawTaskSigLeak")
	require.NotContains(t, logged, "rawVodSigLeak")

	provisionRecorder := httptest.NewRecorder()
	provisionRequest := httptest.NewRequest(http.MethodGet, "/api/task/provider_callbacks", nil)
	engine.ServeHTTP(provisionRecorder, provisionRequest)
	require.Equal(t, http.StatusUnauthorized, provisionRecorder.Code, provisionRecorder.Body.String())
}
