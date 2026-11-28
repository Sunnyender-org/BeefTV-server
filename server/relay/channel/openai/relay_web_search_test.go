package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOaiWebSearchHandlerForwardsOpaqueSearchResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	response := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"encrypted_output":"ciphertext","output":"Search result","future_field":{"keep":true}}`,
		)),
	}

	usage, apiErr := OaiWebSearchHandler(context, response)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Zero(t, usage.TotalTokens)
	require.JSONEq(
		t,
		`{"encrypted_output":"ciphertext","output":"Search result","future_field":{"keep":true}}`,
		recorder.Body.String(),
	)
	require.Equal(t, http.StatusOK, recorder.Code)
}
