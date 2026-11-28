package relay

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestShouldLogCompatibleRequestBodySuppressesOnlyLoopbackPrivateInference(t *testing.T) {
	gin.SetMode(gin.TestMode)

	loopbackRequest := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	loopbackRequest.RemoteAddr = "127.0.0.1:54321"
	loopbackRequest.Header.Set("X-BeefAPI-Private-Inference", "beefman-todo-v1")
	loopbackContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	loopbackContext.Request = loopbackRequest
	require.False(t, shouldLogCompatibleRequestBody(loopbackContext))

	remoteRequest := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	remoteRequest.RemoteAddr = "203.0.113.10:54321"
	remoteRequest.Header.Set("X-BeefAPI-Private-Inference", "beefman-todo-v1")
	remoteContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	remoteContext.Request = remoteRequest
	require.True(t, shouldLogCompatibleRequestBody(remoteContext))

	ordinaryRequest := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	ordinaryRequest.RemoteAddr = "127.0.0.1:54321"
	ordinaryContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ordinaryContext.Request = ordinaryRequest
	require.True(t, shouldLogCompatibleRequestBody(ordinaryContext))
}

func TestShouldLogCompatibleRequestBodySuppressesAuthenticatedBeefmanTokenAtPublicIngress(t *testing.T) {
	gin.SetMode(gin.TestMode)

	request := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	request.RemoteAddr = "203.0.113.10:54321"
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = request
	context.Set("token_name", "beefman-feishu-todo-v1")
	require.False(t, shouldLogCompatibleRequestBody(context))

	context.Set("token_name", "ordinary-token")
	require.True(t, shouldLogCompatibleRequestBody(context))
}
