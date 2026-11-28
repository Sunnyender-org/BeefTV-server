package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestInputTokenRangeRetryUsesParsedUpstreamError(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"structured code", `{"error":{"code":"input_tokens_out_of_range","message":"rejected"}}`, true},
		{"structured message", `{"error":{"message":"input_tokens_out_of_range"}}`, true},
		{"JSON string error", `{"error":"input_tokens_out_of_range"}`, true},
		{"unparsed plain body", `input_tokens_out_of_range`, false},
		{"incidental message", `{"error":{"message":"invalid field input_tokens_out_of_range"}}`, false},
		{"explicit context overflow", `{"error":{"code":"context_length_exceeded","message":"input_tokens_out_of_range"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			response := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(tc.body))}
			apiErr := service.RelayErrorHandler(context.Background(), response, false)
			require.Equal(t, tc.want, shouldRetry(c, apiErr, 1), apiErr.RawError())
		})
	}
}

func TestShouldRetryUpstreamInputTokenRangeRejection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    string
		message string
		status  int
		want    bool
	}{
		{"explicit code", "input_tokens_out_of_range", "input token range rejected", 400, true},
		{"missing code", "", "input_tokens_out_of_range", 400, true},
		{"empty code", "", "input_tokens_out_of_range", 400, true},
		{"unknown code", "unknown_error", "input_tokens_out_of_range", 400, true},
		{"string error envelope", "bad_response_status_code", "input_tokens_out_of_range", 400, true},
		{"ordinary bad request", "invalid_request_error", "invalid image", 400, false},
		{"actual context overflow", "context_length_exceeded", "input_tokens_out_of_range", 400, false},
		{"incidental mention", "", "invalid parameter input_tokens_out_of_range", 400, false},
		{"incomplete HTTP success", "input_tokens_out_of_range", "input_tokens_out_of_range", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			apiErr := types.WithOpenAIError(types.OpenAIError{Code: tc.code, Message: tc.message}, tc.status)
			// A missing JSON code arrives as nil, not an empty string.
			if tc.name == "missing code" {
				apiErr = types.WithOpenAIError(types.OpenAIError{Message: tc.message}, tc.status)
			}
			require.Equal(t, tc.want, shouldRetry(c, apiErr, 1))
		})
	}
}

func TestInputTokenRangeRetryHonorsExistingGuards(t *testing.T) {
	for _, guard := range []string{"exhausted", "pinned", "committed", "skip retry", "local error"} {
		t.Run(guard, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			apiErr := types.WithOpenAIError(types.OpenAIError{Code: "input_tokens_out_of_range", Message: "input_tokens_out_of_range"}, http.StatusBadRequest)
			retries := 1
			switch guard {
			case "exhausted":
				retries = 0
			case "pinned":
				c.Set("specific_channel_id", "408")
			case "committed":
				_, err := c.Writer.WriteString("data: already started\n\n")
				require.NoError(t, err)
			case "skip retry":
				apiErr = types.WithOpenAIError(types.OpenAIError{Code: "input_tokens_out_of_range"}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			case "local error":
				apiErr = types.NewErrorWithStatusCode(errors.New("input_tokens_out_of_range"), "input_tokens_out_of_range", http.StatusBadRequest)
			}
			require.False(t, shouldRetry(c, apiErr, retries))
		})
	}
}
