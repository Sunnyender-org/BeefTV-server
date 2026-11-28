package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImagePollingTimeoutCanStartFallbackAfterThreeMinutes(t *testing.T) {
	for _, mode := range []int{relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits} {
		for _, elapsed := range []time.Duration{184 * time.Second, 368 * time.Second, 575 * time.Second} {
			require.True(t, relayRetryBudgetAllowsAttempt(mode, elapsed))
		}
		require.False(t, relayRetryBudgetAllowsAttempt(mode, 576*time.Second))
		require.False(t, relayRetryBudgetAllowsAttempt(mode, 10*time.Minute))
	}
	for _, mode := range []int{relayconstant.RelayModeResponses, relayconstant.RelayModeChatCompletions, relayconstant.RelayModeAudioSpeech} {
		require.False(t, relayRetryBudgetAllowsAttempt(mode, 184*time.Second))
		require.True(t, relayRetryBudgetAllowsAttempt(mode, 50*time.Second))
		require.False(t, relayRetryBudgetAllowsAttempt(mode, 51*time.Second))
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	err := types.NewErrorWithStatusCode(errors.New("provider request failed: ChatGPT 图片查询超时（最长 3 分钟）；最近查询错误：ChatGPT 图片状态查询被上游限流（HTTP 429）"), types.ErrorCodeBadResponseStatusCode, 502)
	service.ApplyImageRetryPolicy(c, err, 502)
	require.True(t, shouldRetry(c, err, 2))
	_, fields := buildRelayErrorLogFields(c, &relaycommon.RelayInfo{LastError: err}, nil, err)
	require.Equal(t, true, fields["image_polling_timeout"])
	c.Set("specific_channel_id", "188")
	require.False(t, shouldRetry(c, err, 2))
	delete(c.Keys, "specific_channel_id")
	require.False(t, shouldRetry(c, err, 0))
	c.Set("image_attempt_count", service.MaxImageAttempts-1)
	require.True(t, shouldRetry(c, err, 2))
	c.Set("image_attempt_count", service.MaxImageAttempts)
	require.False(t, shouldRetry(c, err, 2))
}

// TestRetryDeadlineBudget locks the constant value at 75s (CF Free/Pro safe ceiling).
// If you bump this, also update the comment at the const decl AND make sure the loop-top
// elapsed check stays the ONLY enforcement mechanism — see relay.go comments about why
// wrapping c.Request.Context() with a deadline is forbidden.
func TestRetryDeadlineBudget_Value(t *testing.T) {
	assert.Equal(t, 75*time.Second, retryDeadlineBudget,
		"retryDeadlineBudget must stay <= CF Free/Pro 100s proxy_read_timeout minus perAttemptHeadroom")
	assert.Equal(t, 25*time.Second, perAttemptHeadroom)
	assert.Equal(t, 100*time.Second, retryDeadlineBudget+perAttemptHeadroom,
		"budget + headroom must equal CF's 100s ceiling, otherwise dead-channel chain can 524")
}

// TestRetryBudgetExhaustedFormula locks the loop-top exhaustion check semantics.
// Mirrors the check in Relay() at the for-loop entry: an attempt is refused if either
// (a) we've already passed the budget, OR (b) starting another attempt would overrun.
// The formula is the ONLY budget enforcement now that c.Request.Context() is not wrapped
// — bug it changes streaming requests if it gets accidentally tied to the request context.
func TestRetryBudgetExhaustedFormula(t *testing.T) {
	cases := []struct {
		elapsed       time.Duration
		shouldExhaust bool
		note          string
	}{
		{0, false, "fresh request"},
		{30 * time.Second, false, "well under budget"},
		{49 * time.Second, false, "49+25=74 < 75 OK"},
		{50 * time.Second, false, "50+25=75 NOT > 75 (strict gt), still OK"},
		{51 * time.Second, true, "51+25=76 > 75 exhausted, refuse new attempt"},
		{74 * time.Second, true, "74+25=99 > 75 exhausted"},
		{75 * time.Second, true, "elapsed >= budget"},
		{120 * time.Second, true, "past budget (would never happen with check in place, but defensive)"},
	}
	for _, tc := range cases {
		got := tc.elapsed >= retryDeadlineBudget || tc.elapsed+perAttemptHeadroom > retryDeadlineBudget
		assert.Equal(t, tc.shouldExhaust, got,
			"elapsed=%v: %s", tc.elapsed, tc.note)
	}
}

func TestBuildRelayErrorLogFieldsMarksRetrySelectionFailureWithoutBlamingLastChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("channel_id", 167)
	c.Set("channel_name", "previous-codex-channel")
	c.Set("channel_type", 42)
	c.Set("use_channel", []string{"167"})
	lastErr := types.WithOpenAIError(types.OpenAIError{
		Message: "raw upstream message with hidden customer prompt and Bearer sk-secret-value",
		Type:    "server_error",
		Code:    "server_error",
	}, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	info := &relaycommon.RelayInfo{
		RetryIndex: 2,
		LastError:  lastErr,
	}
	err := types.NewError(errors.New("分组 gpt-pro 下模型 gpt-5.5 的可用渠道不存在（retry）"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())

	channelId, other := buildRelayErrorLogFields(c, info, nil, err)

	require.Equal(t, 0, channelId)
	require.Equal(t, 0, other["channel_id"])
	require.Equal(t, "", other["channel_name"])
	require.Equal(t, 0, other["channel_type"])
	require.Equal(t, true, other["channel_selection_failed"])

	retryDiagnostics, ok := other["retry_diagnostics"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "last_relay_error", retryDiagnostics["primary_cause"])
	require.Equal(t, http.StatusInternalServerError, retryDiagnostics["primary_status_code"])
	require.Equal(t, "server_error", retryDiagnostics["primary_error_code"])
	require.Equal(t, string(types.ErrorTypeOpenAIError), retryDiagnostics["primary_error_type"])
	require.Equal(t, true, retryDiagnostics["primary_skip_retry"])
	require.Equal(t, 2, retryDiagnostics["retry_index"])

	encoded, marshalErr := common.Marshal(other)
	require.NoError(t, marshalErr)
	output := string(encoded)
	require.NotContains(t, output, "hidden customer prompt")
	require.NotContains(t, output, "sk-secret-value")
	require.NotContains(t, output, "Bearer")
}

func TestBuildRelayErrorLogFieldsIncludesSanitizedAdminMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Set("channel_id", 5)
	c.Set("channel_name", "kiro-local-smoke-61")
	c.Set("channel_type", 61)
	c.Set("use_channel", []string{"5"})
	common.SetContextKey(c, constant.ContextKeyAdminMetadata, map[string]any{
		"kiro": map[string]any{
			"cache_point_count": 1,
			"account_fp":        "abc123",
			"access_token":      "secret-access",
			"profile_arn":       "arn:aws:private",
		},
	})
	err := types.NewError(errors.New("kiro channel: all account candidates unavailable"), types.ErrorCodeDoRequestFailed)

	_, other := buildRelayErrorLogFields(c, &relaycommon.RelayInfo{}, nil, err)

	adminInfo, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok)
	kiro, ok := adminInfo["kiro"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, 1, kiro["cache_point_count"])
	require.Equal(t, "abc123", kiro["account_fp"])
	encoded, marshalErr := common.Marshal(other)
	require.NoError(t, marshalErr)
	output := string(encoded)
	require.NotContains(t, output, "secret-access")
	require.NotContains(t, output, "arn:aws:private")
}

func TestShouldReturnCrowdedForRetrySelectionFailureAfterUpstreamLimit(t *testing.T) {
	lastErr := types.NewOpenAIError(
		errors.New("预扣费额度失败, 用户剩余额度: $0.01, 需要预扣费额度: $0.30"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
	)
	info := &relaycommon.RelayInfo{LastError: lastErr}
	err := types.NewError(
		errors.New("分组 claude max 下模型 claude-opus-4-8 的可用渠道不存在（retry）"),
		types.ErrorCodeGetChannelFailed,
		types.ErrOptionWithSkipRetry(),
	)

	require.True(t, shouldReturnCrowdedForRetrySelectionFailure(info, err))

	err.SetMessage(crowdedChannelUserMessage)
	require.Equal(t, crowdedChannelUserMessage, err.ToOpenAIError().Message)
	require.NotContains(t, err.ToOpenAIError().Message, "正在为你切换")
	require.Equal(t, "分组 claude max 下模型 claude-opus-4-8 的可用渠道不存在（retry）", err.RawError())
}

func TestShouldReturnCrowdedForRetrySelectionFailureKeepsClientFixableErrors(t *testing.T) {
	lastErr := types.NewOpenAIError(
		errors.New("content.0.tool_use.id: String should match pattern '^[a-zA-Z0-9_-]+$'"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	)
	info := &relaycommon.RelayInfo{LastError: lastErr}
	err := types.NewError(
		errors.New("分组 claude max 下模型 claude-opus-4-8 的可用渠道不存在（retry）"),
		types.ErrorCodeGetChannelFailed,
		types.ErrOptionWithSkipRetry(),
	)

	require.False(t, shouldReturnCrowdedForRetrySelectionFailure(info, err))
	require.False(t, shouldReturnCrowdedForRetrySelectionFailure(nil, err))
	require.False(t, shouldReturnCrowdedForRetrySelectionFailure(info, nil))
}
