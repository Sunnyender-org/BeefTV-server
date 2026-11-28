package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClassifyRelayFailureUsesBoundedStructuredKinds(t *testing.T) {
	tests := []struct {
		name      string
		err       *types.NewAPIError
		wantClass string
		wantStage string
		wantKind  string
	}{
		{
			name:      "upstream transport",
			err:       types.NewOpenAIError(errors.New("dial tcp: connection refused"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway),
			wantClass: "upstream_transport",
			wantStage: "upstream_connect",
			wantKind:  "connection_refused",
		},
		{
			name:      "response body read",
			err:       types.NewOpenAIError(errors.New("unexpected EOF"), types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway),
			wantClass: "upstream_response_read",
			wantStage: "upstream_body",
			wantKind:  "unexpected_eof",
		},
		{
			name:      "access denied",
			err:       types.NewOpenAIError(errors.New("denied"), types.ErrorCodeAccessDenied, http.StatusForbidden),
			wantClass: "access_denied",
			wantStage: "upstream_status",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ClassifyRelayFailure(nil, test.err)
			require.Equal(t, test.wantClass, got.Class)
			require.Equal(t, test.wantStage, got.Stage)
			require.Equal(t, test.wantKind, got.TransportKind)
		})
	}
}

func TestClientDisconnectRelayErrorUsesStreamEvidenceAndCanceledContext(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	evidence := NewResponsesStreamEvidence()
	evidence.TerminalStatus = ResponsesStreamTerminalClientDisconnected
	AttachResponsesStreamEvidence(c, evidence)
	err := types.NewOpenAIError(errors.New("stream ended"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	require.True(t, IsClientDisconnectRelayError(c, err))
	require.Equal(t, "client_disconnect", ClassifyRelayFailure(c, err).Class)

	requestContext, cancel := context.WithCancel(context.Background())
	canceledRequest := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestContext)
	canceledContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	canceledContext.Request = canceledRequest
	cancel()
	canceledErr := types.NewOpenAIError(errors.New("Post upstream: context canceled"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
	require.True(t, IsClientDisconnectRelayError(canceledContext, canceledErr))

	// DoApiRequest hides the raw transport text, so the cancellation must be
	// found on the error chain; otherwise the loop fails over to another
	// channel on a request nobody is waiting for.
	hiddenErr := types.NewError(fmt.Errorf("Post upstream: %w", context.Canceled), types.ErrorCodeDoRequestFailed,
		types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
	require.Equal(t, "upstream error: do request failed", hiddenErr.RawError())
	require.True(t, IsClientDisconnectRelayError(canceledContext, hiddenErr))

	liveContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	liveContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	require.False(t, IsClientDisconnectRelayError(liveContext, hiddenErr), "a live downstream keeps upstream cancellation as a channel fault")
}

func TestClientDisconnectRelayErrorExplicitCodeWithLiveContext(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	cause := errors.New("broken pipe")
	err := types.NewErrorWithStatusCode(fmt.Errorf("downstream write: %w", cause), RelayErrorCodeClientDisconnected, 499)
	require.NoError(t, c.Request.Context().Err())
	require.True(t, IsClientDisconnectRelayError(c, err))
	require.True(t, IsClientDisconnectRelayError(nil, err))
	require.Equal(t, "client_disconnect", ClassifyRelayFailure(c, err).Class)
	require.False(t, IsClientDisconnectRelayError(c, nil))
}
