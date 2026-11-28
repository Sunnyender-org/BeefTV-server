package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetAndValidateWebSearchRequestPreservesExplicitZero(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest(
		http.MethodPost,
		"/v1/alpha/search",
		strings.NewReader(`{
			"id":"session-1",
			"model":"gpt-5.6-sol",
			"commands":{"search_query":[{"q":"today"}]},
			"settings":{"search_context_size":"high"},
			"max_output_tokens":0
		}`),
	)
	context.Request.Header.Set("Content-Type", "application/json")

	request, err := GetAndValidateWebSearchRequest(context)

	require.NoError(t, err)
	require.Equal(t, "gpt-5.6-sol", request.Model)
	require.NotNil(t, request.MaxOutputTokens)
	require.Zero(t, *request.MaxOutputTokens)
	require.Equal(t, "high", request.GetSearchContextSize())
}

func TestGetAndValidateWebSearchRequestRequiresModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest(
		http.MethodPost,
		"/v1/alpha/search",
		strings.NewReader(`{"commands":{"search_query":[{"q":"today"}]}}`),
	)
	context.Request.Header.Set("Content-Type", "application/json")

	_, err := GetAndValidateWebSearchRequest(context)

	require.EqualError(t, err, "model is required")
}
