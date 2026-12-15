package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestShouldSuppressCommittedErrorBody(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	require.False(t, shouldSuppressCommittedErrorBody(c, types.RelayFormatOpenAIResponses))

	_, writeErr := c.Writer.WriteString("event: response.created\n\ndata: {}\n\n")
	require.NoError(t, writeErr)
	require.True(t, shouldSuppressCommittedErrorBody(c, types.RelayFormatOpenAIResponses))
	require.False(t, shouldSuppressCommittedErrorBody(c, types.RelayFormatOpenAIRealtime))

	require.True(t, shouldSuppressCommittedErrorBody(c, types.RelayFormatOpenAIResponses))
}

func TestShouldWriteRelayStreamErrorKeepsQuotaRejectionAsHTTPError(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	quotaErr := types.NewErrorWithStatusCode(
		errors.New("账户余额为 -¥1.00，请充值后重试"),
		types.ErrorCodeInsufficientUserQuota,
		http.StatusPaymentRequired,
	)

	require.False(t, shouldWriteRelayStreamError(c, quotaErr))

	_, err := c.Writer.WriteString("event: response.created\ndata: {}\n\n")
	require.NoError(t, err)
	require.True(t, shouldWriteRelayStreamError(c, quotaErr))
}

func TestShouldWriteRelayStreamErrorPreservesOtherPreflightSSEErrors(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	policyErr := types.NewErrorWithStatusCode(
		errors.New("请求内容触发安全策略"),
		types.ErrorCodeSensitiveWordsDetected,
		http.StatusBadRequest,
	)

	require.True(t, shouldWriteRelayStreamError(c, policyErr))
}

func TestShouldRetryStopsAfterResponseCommitted(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	apiErr := types.NewError(errors.New("no usable key"), types.ErrorCodeChannelNoAvailableKey)

	require.True(t, shouldRetry(c, apiErr, 1))
	_, err := c.Writer.WriteString("event: response.created\n\ndata: {}\n\n")
	require.NoError(t, err)
	require.False(t, shouldRetry(c, apiErr, 1))
}

func TestShouldRetryDoesNotReplayAfterResponseBodyReadFailure(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	apiErr := types.NewOpenAIError(errors.New("unexpected EOF"), types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)

	require.False(t, shouldRetry(c, apiErr, 1))
}

func TestRelayErrorAfterRetrySelectionFailurePreservesPrimaryCause(t *testing.T) {
	primary := types.NewOpenAIError(errors.New("upstream reset"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
	selection := types.NewError(errors.New("no channel left"), types.ErrorCodeGetChannelFailed)

	require.Same(t, primary, relayErrorAfterRetrySelectionFailure(primary, selection))
	require.Same(t, selection, relayErrorAfterRetrySelectionFailure(nil, selection))
}

func TestShouldLogRelayErrorAsErrorTreatsClientDisconnectAsExpected(t *testing.T) {
	disconnected := newClientDisconnectedRelayError(nil)
	upstream := types.NewOpenAIError(errors.New("upstream reset"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)

	require.False(t, shouldLogRelayErrorAsError(disconnected))
	require.True(t, shouldLogRelayErrorAsError(upstream))
	require.False(t, shouldLogRelayErrorAsError(nil))
}

func TestNormalizeClientDisconnectedRelayErrorPreservesExplicitWriteCause(t *testing.T) {
	writeErr := errors.New("write tcp: broken pipe")
	explicit := types.NewErrorWithStatusCode(
		fmt.Errorf("stable image response could not be delivered: %w", writeErr),
		service.RelayErrorCodeClientDisconnected,
		499,
		types.ErrOptionWithSkipRetry(),
	)

	got := normalizeClientDisconnectedRelayError(nil, explicit)
	require.Same(t, explicit, got)
	require.ErrorIs(t, got, writeErr)
	require.Contains(t, got.RawError(), "broken pipe")

	generic := types.NewOpenAIError(errors.New("context canceled"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
	normalized := normalizeClientDisconnectedRelayError(nil, generic)
	require.Equal(t, service.RelayErrorCodeClientDisconnected, normalized.GetErrorCode())
	require.NotSame(t, generic, normalized)
}

func TestNewEstimateRequestTokenErrorMapsUnsupportedAudioFormatTo400(t *testing.T) {
	audioErr := fmt.Errorf("error getting audio duration: %w: .pcm", common.ErrUnsupportedAudioFormat)
	got := newEstimateRequestTokenError(audioErr)
	require.Equal(t, http.StatusBadRequest, got.StatusCode)
	require.Equal(t, types.ErrorCodeInvalidRequest, got.GetErrorCode())
	require.True(t, types.IsSkipRetryError(got))
	require.True(t, types.IsRecordErrorLog(got) == false)

	otherErr := errors.New("tokenizer unavailable")
	other := newEstimateRequestTokenError(otherErr)
	require.Equal(t, http.StatusInternalServerError, other.StatusCode)
	require.Equal(t, types.ErrorCodeCountTokenFailed, other.GetErrorCode())
}

func TestRelayChatValidationMissingMessagesReturns400Not500(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4.1"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-test-400")
	Relay(c, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), "field messages is required")
}
