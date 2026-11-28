package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestResetStatusCode(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		statusCode       int
		statusCodeConfig string
		expectedCode     int
	}{
		{
			name:             "map string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"503"}`,
			expectedCode:     503,
		},
		{
			name:             "map int value",
			statusCode:       429,
			statusCodeConfig: `{"429":503}`,
			expectedCode:     503,
		},
		{
			name:             "skip invalid string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"bad-code"}`,
			expectedCode:     429,
		},
		{
			name:             "skip status code 200",
			statusCode:       200,
			statusCodeConfig: `{"200":503}`,
			expectedCode:     200,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			newAPIError := &types.NewAPIError{
				StatusCode: tc.statusCode,
			}
			ResetStatusCode(newAPIError, tc.statusCodeConfig)
			require.Equal(t, tc.expectedCode, newAPIError.StatusCode)
		})
	}
}

func TestSanitizeRelayErrorMessage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		raw         string
		wantChanged bool
		wantContain string
	}{
		{
			name:        "leak: 预扣费额度失败 with dollar amounts",
			raw:         "预扣费额度失败, 用户剩余额度: $0.000218, 需要预扣费额度: $0.091714",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "leak: 用户分组剩余额度",
			raw:         "用户分组剩余额度不足: 0.5, 需要 1.2",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			// 上游 new-api 账户余额耗尽走的是 billing_session.go:270 这条分支：
			// "用户额度不足, 剩余额度: ¥-0.004146"。和上面的"用户剩余额度"
			// 是两条独立 case，必须单独覆盖——曾经只加了"用户剩余额度"导致
			// 欠费上游的报错原文透传给终端用户、且对应渠道一直没被自动禁用
			// （prod 24h 内 5693 条同样错误）。
			name:        "leak: 用户额度不足 (upstream account exhausted)",
			raw:         "用户额度不足, 剩余额度: ¥-0.004146",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			// 用户实际反馈的报错，带 plan_type / resets_at / usage_limit_reached
			// 三个泄漏 marker
			name:        "leak: ChatGPT usage_limit_reached body",
			raw:         `bad response status code 429, message: The usage limit has been reached, body: {"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","plan_type":"plus","resets_at":"2026-05-05T08:00:00Z"}}`,
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			// 大小写不敏感
			name:        "leak: case-insensitive Usage Limit Has Been Reached",
			raw:         "Upstream returned: The Usage Limit Has Been Reached",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "leak: rate_limit_exceeded with underscore",
			raw:         `{"error":{"type":"rate_limit_exceeded","message":"too many requests"}}`,
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "leak: insufficient_quota",
			raw:         `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`,
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "upstream: 502 bad response",
			raw:         "bad response status code 502",
			wantChanged: true,
			wantContain: "请稍后重试",
		},
		{
			name:        "upstream: 524 status code",
			raw:         "status_code=524, bad response status code 524",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "upstream: do request failed",
			raw:         "upstream error: do request failed",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "leak: external insufficient account balance",
			raw:         "Insufficient account balance",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "upstream: rate limit exceeded with spaces",
			raw:         "rate limit exceeded, please retry in 30s",
			wantChanged: true,
			wantContain: "渠道拥挤",
		},
		{
			name:        "passthrough: client tool_use id pattern",
			raw:         "content.0.tool_use.id: String should match pattern '^[a-zA-Z0-9_-]+$'",
			wantChanged: false,
			wantContain: "tool_use.id",
		},
		{
			name:        "passthrough: client tool name too long",
			raw:         "工具名称过长，请检查: mcp__plugin_chrome-devtools-mcp_chrome-devtools__get_console_message",
			wantChanged: false,
			wantContain: "工具名称过长",
		},
		{
			name:        "passthrough: empty",
			raw:         "",
			wantChanged: false,
			wantContain: "",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := types.NewOpenAIError(
				errFromString(tc.raw),
				types.ErrorCodeBadResponseStatusCode,
				403,
			)
			sanitizeRelayErrorMessage(context.Background(), err)
			got := ""
			if err.Err != nil {
				got = err.Err.Error()
			}
			if tc.wantChanged {
				require.NotEqual(t, tc.raw, got, "message should have been replaced")
				require.Contains(t, got, tc.wantContain)
			} else {
				require.Equal(t, tc.raw, got, "message should be unchanged")
			}
			// 状态码必须保留——上层重试 / channel auto-disable 仍要看 4xx
			require.Equal(t, 403, err.StatusCode)
		})
	}
}

// errFromString 是测试用的小工具，构造一个 error（包括空 message）
func errFromString(s string) error {
	return &simpleErr{msg: s}
}

type simpleErr struct{ msg string }

func (e *simpleErr) Error() string { return e.msg }

// 关键回归：sanitize 必须既改 Err，又改 RelayError——后者才是 ToOpenAIError()
// 实际给前端 JSON 用的字段。Codex review pass B 抓到的 high blocker。
func TestSanitizeRelayErrorMessage_PatchesOpenAIRelayError(t *testing.T) {
	t.Parallel()

	leak := "预扣费额度失败, 用户剩余额度: $0.000218, 需要预扣费额度: $0.091714"
	oai := types.OpenAIError{
		Message: leak,
		Type:    "insufficient_user_quota",
		Code:    "pre_consume_token_quota_failed",
	}
	err := types.WithOpenAIError(oai, 403)
	// WithOpenAIError 应该把 RelayError 设成 OpenAIError 副本
	require.NotNil(t, err.RelayError)

	sanitizeRelayErrorMessage(context.Background(), err)

	// 1. 给前端的 JSON message（来自 RelayError）必须变成中性文案
	finalForUser := err.ToOpenAIError().Message
	require.NotContains(t, finalForUser, "$0.000218",
		"OpenAI-format response message must NOT leak upstream balance number")
	require.NotContains(t, finalForUser, "预扣费额度失败")
	require.Contains(t, finalForUser, "渠道拥挤")

	// 2. 内部判定（ShouldDisableChannel）通过 RawError 仍能拿到上游原文做关键词匹配
	require.Equal(t, leak, err.RawError(),
		"RawError must preserve original upstream message for keyword auto-disable")

	// 3. 状态码 + errorCode 不变，channel auto-disable 路径不受影响
	require.Equal(t, 403, err.StatusCode)
}

func TestIsUpstreamCrowdedRelayError(t *testing.T) {
	t.Parallel()

	crowded := types.NewOpenAIError(
		errFromString("预扣费额度失败, 用户剩余额度: $0.01, 需要预扣费额度: $0.30"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
	)
	require.True(t, IsUpstreamCrowdedRelayError(crowded))

	rateLimit := types.NewOpenAIError(
		errFromString("Upstream rate limit exceeded, please retry later"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusTooManyRequests,
	)
	require.True(t, IsUpstreamCrowdedRelayError(rateLimit))

	clientFixable := types.NewOpenAIError(
		errFromString("content.0.tool_use.id: String should match pattern '^[a-zA-Z0-9_-]+$'"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusBadRequest,
	)
	require.False(t, IsUpstreamCrowdedRelayError(clientFixable))
}

func TestServerOverloadedRelayErrorIsRetryableWithoutCooldown(t *testing.T) {
	t.Parallel()

	overloaded := types.WithOpenAIError(types.OpenAIError{
		Message: "Our servers are currently overloaded. Please try again later.",
		Type:    "server_error",
		Code:    "server_is_overloaded",
	}, http.StatusServiceUnavailable)
	require.True(t, IsServerOverloadedRelayError(overloaded))
	cooldown, _ := ShouldCooldownChannelForChannel(57, overloaded)
	require.False(t, cooldown)

	ordinaryServerError := types.WithOpenAIError(types.OpenAIError{
		Message: "internal server error",
		Type:    "server_error",
		Code:    "server_error",
	}, http.StatusInternalServerError)
	require.False(t, IsServerOverloadedRelayError(ordinaryServerError))
}

func TestNormalizeResponsesEncryptedContextMismatch(t *testing.T) {
	t.Parallel()

	raw := "The encrypted content abc could not be verified. Reason: Encrypted content could not be decrypted or parsed."
	err := types.WithOpenAIError(types.OpenAIError{
		Message: raw,
		Type:    "invalid_request_error",
		Code:    "invalid_request_error",
	}, http.StatusBadRequest)

	normalized := NormalizeResponsesEncryptedContextMismatch(context.Background(), err)

	require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, normalized.GetErrorCode())
	require.Equal(t, http.StatusBadRequest, normalized.StatusCode)
	require.Equal(t, raw, normalized.RawError())
	require.Contains(t, normalized.Error(), "保留原会话")
	require.NotContains(t, normalized.Error(), "正在为你恢复")

	openAIError := normalized.ToOpenAIError()
	require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, openAIError.Code)
	require.NotEmpty(t, openAIError.Metadata)

	var metadata map[string]any
	require.NoError(t, common.Unmarshal(openAIError.Metadata, &metadata))
	require.Equal(t, true, metadata["recoverable"])
	require.Equal(t, true, metadata["fresh_session_required"])
	require.Equal(t, "fork_fresh_session", metadata["recovery_action"])
}

func TestNormalizeResponsesSessionGroupMessages(t *testing.T) {
	t.Parallel()
	for _, message := range []string{
		"Cannot resolve the encrypted conversation group; start a new conversation",
		"Session group is ambiguous; start a new conversation",
	} {
		apiErr := types.WithOpenAIError(types.OpenAIError{Message: message, Type: "upstream_error"}, http.StatusBadRequest)
		normalized := NormalizeResponsesEncryptedContextMismatch(context.Background(), apiErr)
		require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, normalized.GetErrorCode())
		require.Equal(t, message, normalized.RawError())
	}
	apiErr := types.WithOpenAIError(types.OpenAIError{Message: "Invalid URL (POST /v1/alpha/search)", Code: "SESSION_GROUP_UNRELATED"}, http.StatusNotFound)
	require.Same(t, apiErr, NormalizeResponsesEncryptedContextMismatch(context.Background(), apiErr))
}

func TestRelayErrorHandlerDoesNotNormalizeResponsesEncryptedContextMismatch(t *testing.T) {
	t.Parallel()

	body := `{"error":{"message":"The encrypted content abc could not be verified. Reason: Encrypted content could not be decrypted or parsed.","type":"invalid_request_error","code":"invalid_encrypted_content"}}`
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	err := RelayErrorHandler(context.Background(), resp, false)

	require.NotEqual(t, types.ErrorCodeResponsesEncryptedContextMismatch, err.GetErrorCode())
	require.Contains(t, err.RawError(), "encrypted content")
	require.NotContains(t, err.Error(), "加密上下文")
}
