package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestImageRetryPolicyDistinguishesRejectionFromUnknown(t *testing.T) {
	for _, tt := range []struct {
		name                      string
		status                    int
		safe, skip, unknown, stop bool
	}{
		{name: "pre-send", safe: true}, {name: "rate limited", status: 429}, {name: "credentials", status: 401},
		{name: "payment required", status: 402}, {name: "forbidden", status: 403},
		{name: "lost response", unknown: true, stop: true}, {name: "gateway timeout", status: 504, unknown: true},
		{name: "internal failure", status: 500, unknown: true, stop: true}, {name: "pending", status: 202, unknown: true, stop: true},
		{name: "corrupt result", status: 200, unknown: true, stop: true}, {name: "moderation", status: 451, stop: true},
		{name: "bad input", status: 400, stop: true},
		{name: "provider says do not retry", status: 429, skip: true, stop: true},
		{name: "provider says do not retry 403", status: 403, skip: true, stop: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			cause := error(errors.New("fixture"))
			if tt.safe {
				cause = &OnlineExperienceSafeChannelRetryError{Cause: cause}
			}
			err := types.NewErrorWithStatusCode(cause, types.ErrorCodeDoRequestFailed, 500)
			if tt.skip {
				types.MarkSkipRetryError(err)
			}
			ApplyImageRetryPolicy(c, err, tt.status)
			require.Equal(t, tt.stop, c.GetBool(ImageNoRetryKey))
			require.Equal(t, tt.unknown, c.GetBool(ImageResultUnknownKey))
		})
	}
	require.True(t, ImageTransportWasNotSent(&net.OpError{Op: "dial", Err: errors.New("refused")}))
	require.False(t, ImageTransportWasNotSent(&net.OpError{Op: "read", Err: errors.New("reset")}))
}
func TestImageUnknownPresentationDoesNotInviteSDKRetry(t *testing.T) {
	for _, lang := range []string{"en", "zh-CN"} {
		c, w := gin.CreateTestContext(httptest.NewRecorder())
		_ = w
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		c.Request.Header.Set("Accept-Language", lang)
		c.Set(ImageResultUnknownKey, true)
		err := types.NewError(errors.New("secret upstream detail"), types.ErrorCodeDoRequestFailed)
		PresentRelayErrorForUser(c, err)
		require.Equal(t, 422, err.StatusCode)
		c.Request.Header.Set("Idempotency-Key", "persisted-job")
		PresentRelayErrorForUser(c, err)
		require.Equal(t, 409, err.StatusCode)
		require.Equal(t, types.ErrorCode("image_result_unknown"), err.GetErrorCode())
		require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
		require.NotContains(t, err.Error(), "secret")
		require.NotContains(t, err.Error(), "relay.image")
	}
}

func TestNormalizeImageTerminalRateLimit(t *testing.T) {
	const terminal = "provider request failed: 上游任务已明确失败: custom upstream temporary error: 429 "
	const rateLimit = `{"error":{"message":"Upstream rate limit exceeded, please retry later","type":"rate_limit_error"}}`
	for _, tt := range []struct {
		name, message string
		status        int
		skip, retry   bool
	}{
		{"terminal rate limit", terminal + rateLimit, 502, false, true},
		{"poll rate limit", "provider request failed: polling failed: 429 " + rateLimit, 502, false, false},
		{"no terminal evidence", "429 " + rateLimit, 502, false, false},
		{"pending", terminal + rateLimit, 202, false, false},
		{"malformed", terminal + `{"error":`, 502, false, false},
		{"trailing content", terminal + rateLimit + " still running", 502, false, false},
		{"wrong type", terminal + `{"error":{"type":"server_error"}}`, 502, false, false},
		{"explicit no retry", terminal + rateLimit, 502, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			err := types.NewErrorWithStatusCode(errors.New(tt.message), types.ErrorCodeBadResponseStatusCode, tt.status)
			// The real response parser sanitizes the user-facing message first.
			err.SetMessage("sanitized")
			if tt.skip {
				types.MarkSkipRetryError(err)
			}
			status := NormalizeImageRejectionStatus(err, tt.status)
			ApplyImageRetryPolicy(c, err, status)
			if tt.retry {
				require.Equal(t, 429, err.StatusCode)
				require.False(t, c.GetBool(ImageNoRetryKey))
				require.False(t, c.GetBool(ImageResultUnknownKey))
			} else {
				require.Equal(t, tt.status, status)
				require.True(t, c.GetBool(ImageNoRetryKey))
				require.True(t, c.GetBool(ImageResultUnknownKey))
			}
			require.Equal(t, tt.message, err.RawError())
		})
	}
}

func TestImagePollingTimeoutFailoverKeepsUnknownWhenUnrecoverable(t *testing.T) {
	const timeout = "provider request failed: ChatGPT 图片查询超时（最长 3 分钟）"
	for _, tt := range []struct {
		name, message  string
		status         int
		skip, failover bool
	}{
		{"deadline", timeout, 502, false, true},
		{"query limited", timeout + "；最近查询错误：ChatGPT 图片状态查询被上游限流（HTTP 429）", 502, false, true},
		{"query transport", timeout + "；最近查询错误：connection reset", 502, false, true},
		{"no deadline", "provider request failed: ChatGPT 图片状态查询被上游限流（HTTP 429）", 502, false, false},
		{"generic timeout", "provider request failed: timeout", 502, false, false},
		{"empty error suffix", timeout + "；最近查询错误： ", 502, false, false},
		{"unrecognized suffix", timeout + " task complete", 502, false, false},
		{"pending", timeout, 202, false, false},
		{"explicit no retry", timeout, 502, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			err := types.NewErrorWithStatusCode(errors.New(tt.message), types.ErrorCodeBadResponseStatusCode, tt.status)
			err.SetMessage("sanitized")
			if tt.skip {
				types.MarkSkipRetryError(err)
			}
			ApplyImageRetryPolicy(c, err, tt.status)
			require.Equal(t, tt.failover, c.GetBool(ImagePollingTimeoutKey))
			require.Equal(t, !tt.failover, c.GetBool(ImageNoRetryKey))
			require.Equal(t, !tt.failover, types.IsSkipRetryError(err))
			require.True(t, c.GetBool(ImageResultUnknownKey))
			PresentRelayErrorForUser(c, err)
			require.Equal(t, 422, err.StatusCode)
			require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
		})
	}
}

func TestImageStartModelNotFoundRetryPolicy(t *testing.T) {
	const prefix = "provider request failed: image_start: 404 "
	const body = `{"detail":"Model not found"}`
	for _, tt := range []struct {
		name, message string
		status        int
		skip, retry   bool
	}{
		{"start rejection", prefix + body, 502, false, true},
		{"json whitespace", prefix + ` { "detail" : "Model not found" } `, 502, false, true},
		{"poll rejection", "provider request failed: image_poll: 404 " + body, 502, false, false},
		{"no stage", "provider request failed: 404 " + body, 502, false, false},
		{"wrong status", prefix + body, 504, false, false},
		{"accepted", prefix + body, 202, false, false},
		{"other detail", prefix + `{"detail":"Task not found"}`, 502, false, false},
		{"additional task state", prefix + `{"detail":"Model not found","status":"pending"}`, 502, false, false},
		{"malformed", prefix + `{"detail":`, 502, false, false},
		{"trailing text", prefix + body + " still running", 502, false, false},
		{"explicit no retry", prefix + body, 502, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			err := types.NewErrorWithStatusCode(errors.New(tt.message), types.ErrorCodeBadResponseStatusCode, tt.status)
			err.SetMessage("sanitized")
			if tt.skip {
				types.MarkSkipRetryError(err)
			}
			ApplyImageRetryPolicy(c, err, tt.status)
			if tt.status == 504 {
				require.False(t, isImageStartModelNotFound(err, tt.status))
				require.False(t, c.GetBool(ImageNoRetryKey))
				require.True(t, c.GetBool(ImageResultUnknownKey))
				require.True(t, c.GetBool(ImageTimeoutFailoverKey))
				return
			}
			require.Equal(t, !tt.retry, c.GetBool(ImageNoRetryKey))
			require.Equal(t, !tt.retry, types.IsSkipRetryError(err))
			require.Equal(t, !tt.retry, c.GetBool(ImageResultUnknownKey))
			require.False(t, c.GetBool(ImagePollingTimeoutKey))
			require.Equal(t, tt.message, err.RawError())
		})
	}
}

func TestImageAdmissionRejectionClassification(t *testing.T) {
	const distributor = "分组 GPT-image（2K） 下模型 gpt-image-2 无可用渠道（distributor） (request id: 20261015fixture)"
	for _, tc := range []struct {
		name, raw string
		status    int
		safe      bool
	}{
		{"accounts", "No available compatible accounts", 503, true},
		{"distributor", distributor, 503, true},
		{"poll diagnostic", "poll failed: " + distributor, 503, false},
		{"pending suffix", distributor + " pending", 503, false},
		{"account suffix", "No available compatible accounts; task still running", 503, false},
		{"wrong status", "No available compatible accounts", 502, false},
		{"accepted", "No available compatible accounts", 202, false},
		{"generic 502", "Upstream service temporarily unavailable", 502, false},
		{"generic 503", "Upstream model service error. Try again later.", 503, false},
		{"transport", "upstream error: do request failed", 503, false},
		{"flattened overload lacks stage", "gpt_image upstream error (server_is_overloaded): Our servers are currently overloaded. Please try again later.", 500, false},
	} {
		for _, skip := range []bool{false, true} {
			t.Run(tc.name+fmt.Sprint(skip), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
				err := types.NewErrorWithStatusCode(errors.New(tc.raw), types.ErrorCodeBadResponseStatusCode, tc.status)
				err.SetMessage("sanitized")
				if skip {
					types.MarkSkipRetryError(err)
				}
				ApplyImageRetryPolicy(c, err, tc.status)
				safe := tc.safe && !skip
				require.Equal(t, !safe, c.GetBool(ImageNoRetryKey))
				require.Equal(t, !safe, c.GetBool(ImageResultUnknownKey))
				PresentRelayErrorForUser(c, err)
				if safe {
					require.Equal(t, types.ErrorCodeUpstreamCrowded, err.GetErrorCode())
				} else {
					require.Equal(t, types.ErrorCode("image_result_unknown"), err.GetErrorCode())
				}
				require.Equal(t, tc.raw, err.RawError())
			})
		}
	}
}

func TestImageRejectionPresentationUsesOnlyFinalErrorAndPreservesUnknown(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		c.Set(ImageResultUnknownKey, unknown)
		err := types.NewErrorWithStatusCode(errors.New(`provider request failed: image_start: 404 {"detail":"Model not found"}`), types.ErrorCodeBadResponseStatusCode, 502)
		ApplyImageRetryPolicy(c, err, 502)
		PresentRelayErrorForUser(c, err)
		expected := types.ErrorCode("image_model_unavailable")
		if unknown {
			expected = "image_result_unknown"
		}
		require.Equal(t, expected, err.GetErrorCode())
		if !unknown {
			later := types.NewErrorWithStatusCode(errors.New("bad input"), types.ErrorCodeInvalidRequest, 400)
			PresentRelayErrorForUser(c, later)
			require.Equal(t, types.ErrorCodeInvalidRequest, later.GetErrorCode())
		}
	}
}

func TestImageReviewRejectionNeverFailsOver(t *testing.T) {
	const prefix = "provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 477 "
	const body = `{"error":{"code":"image_task_failed_or_requires_review","message":"上游图片任务失败或需要审核，请更换提示词后重试","type":"server_error"}}`
	for _, tc := range []struct {
		name, raw string
		rejected  bool
	}{
		{"confirmed", prefix + body, true},
		{"broken JSON", prefix + body[:len(body)-1], false},
		{"poll diagnostic", "poll failed: " + prefix + body, false},
		{"unfinished state", prefix + body + " pending", false},
		{"extra state", prefix + strings.TrimSuffix(body, "}") + `,"status":{"state":"pending"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			c.Set("image_attempt_count", 1)
			err := types.NewErrorWithStatusCode(errors.New(tc.raw), types.ErrorCodeBadResponseStatusCode, 502)
			ApplyImageRetryPolicy(c, err, 502)
			require.True(t, c.GetBool(ImageNoRetryKey))
			require.True(t, types.IsSkipRetryError(err))
			require.Equal(t, !tc.rejected, c.GetBool(ImageResultUnknownKey))
			PresentRelayErrorForUser(c, err)
			code := types.ErrorCode("image_result_unknown")
			if tc.rejected {
				code = "image_review_required"
			}
			require.Equal(t, code, err.GetErrorCode())
			require.Equal(t, 422, err.StatusCode)
			require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
			require.Equal(t, tc.raw, err.RawError())
		})
	}
}

func TestImageRejectionPreviewMatchesAPI(t *testing.T) {
	for name, tc := range map[string]struct {
		raw    string
		status int
		reason string
	}{
		"model":           {`provider request failed: image_start: 404 {"detail":"Model not found"}`, 502, ""},
		"accounts":        {"No available compatible accounts", 503, ""},
		"native overload": {"native overload", 500, types.ImageRejectionCapacity},
		"review":          {`provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 477 {"error":{"code":"image_task_failed_or_requires_review","message":"上游图片任务失败或需要审核，请更换提示词后重试","type":"server_error"}}`, 502, ""},
	} {
		for _, unknown := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s prior_unknown=%t", name, unknown), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
				c.Set("image_attempt_count", 1)
				c.Set(ImageResultUnknownKey, unknown)
				cause := error(errors.New(tc.raw))
				if tc.reason != "" {
					cause = &types.ImageSubmissionRejection{Cause: cause, Reason: tc.reason}
				}
				err := types.NewErrorWithStatusCode(cause, types.ErrorCodeBadResponseStatusCode, tc.status)
				ApplyImageRetryPolicy(c, err, tc.status)
				originalMessage, originalCode := err.Error(), err.GetErrorCode()
				message, code, status := PreviewRelayErrorForUser(c, err)
				require.Equal(t, originalMessage, err.Error(), "preview must not mutate retry diagnostics")
				require.Equal(t, originalCode, err.GetErrorCode())
				require.Equal(t, tc.status, err.StatusCode)
				PresentRelayErrorForUser(c, err)
				require.Equal(t, err.Error(), message)
				require.Equal(t, err.GetErrorCode(), code)
				require.Equal(t, err.StatusCode, status)
				require.Equal(t, tc.raw, err.RawError())
			})
		}
	}
}

func TestImageTransportTimeoutFailoverDoesNotIncludeCancellationOrBodyFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		status int
		skip   bool
		retry  bool
	}{
		{"header deadline", context.DeadlineExceeded, 0, false, true},
		{"client cancellation", context.Canceled, 0, false, false},
		{"body deadline", context.DeadlineExceeded, 200, false, false},
		{"adapter partial result", context.DeadlineExceeded, 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			err := types.NewErrorWithStatusCode(tc.cause, types.ErrorCodeDoRequestFailed, 500)
			if tc.skip {
				types.MarkSkipRetryError(err)
			}
			ApplyImageRetryPolicy(c, err, tc.status)
			require.Equal(t, tc.retry, c.GetBool(ImageTimeoutFailoverKey))
			require.Equal(t, !tc.retry, c.GetBool(ImageNoRetryKey))
		})
	}
}

func TestImageTransportTimeoutStopsWhenOwnerDeadlineIsExhausted(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil).WithContext(ctx)
	err := types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed, 500)
	ApplyImageRetryPolicy(c, err, 0)
	require.False(t, c.GetBool(ImageTimeoutFailoverKey))
	require.True(t, c.GetBool(ImageNoRetryKey))
}

func TestImageAdmissionRejectionPreservesAutoDisableSignal(t *testing.T) {
	prevEnabled := common.AutomaticDisableChannelEnabled
	prevKeywords := append([]string(nil), operation_setting.AutomaticDisableKeywords...)
	common.AutomaticDisableChannelEnabled = true
	operation_setting.AutomaticDisableKeywordsFromString(operation_setting.AutomaticDisableKeywordsToString())
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled = prevEnabled
		operation_setting.AutomaticDisableKeywords = prevKeywords
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	err := types.NewOpenAIError(
		errors.New("The request failed because your account has an overdue balance."),
		types.ErrorCodeBadResponseStatusCode,
		403,
	)
	ApplyImageRetryPolicy(c, err, 403)
	require.False(t, c.GetBool(ImageNoRetryKey))
	require.False(t, c.GetBool(ImageResultUnknownKey))
	require.False(t, types.IsSkipRetryError(err))
	require.True(t, ShouldDisableChannel(constant.ChannelTypeVolcEngine, err))
}

type fakeTLSHandshakeTimeoutError struct{}

func (fakeTLSHandshakeTimeoutError) Error() string   { return "net/http: TLS handshake timeout" }
func (fakeTLSHandshakeTimeoutError) Timeout() bool   { return true }
func (fakeTLSHandshakeTimeoutError) Temporary() bool { return true }

func TestImageTLSHandshakeTimeoutAndTokenHubPolicyDoNotLockReconciling(t *testing.T) {
	t.Run("TLS handshake timeout counts as not sent even when hidden by NewAPIError", func(t *testing.T) {
		rawErr := &url.Error{Op: "Post", URL: "https://ark.example/v1", Err: fakeTLSHandshakeTimeoutError{}}
		safeErr := &OnlineExperienceSafeChannelRetryError{Cause: rawErr}
		wrapped := types.NewError(safeErr, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
		require.True(t, ImageTransportWasNotSent(wrapped))
		require.False(t, ImageTransportWasNotSent(types.NewError(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed)))

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		c.Set(ManagedMediaDispatchedContextKey, true)
		ApplyImageRetryPolicy(c, wrapped, 0)
		require.True(t, c.GetBool(ImageNoRetryKey))
		require.True(t, types.IsSkipRetryError(wrapped))
		require.False(t, c.GetBool(ImageResultUnknownKey))

		// Without OnlineExperienceSafeChannelRetryError (e.g., post-redirect failure), unknown protection stays intact.
		unwrapped := types.NewError(rawErr, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
		c2, _ := gin.CreateTestContext(httptest.NewRecorder())
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		c2.Set(ManagedMediaDispatchedContextKey, true)
		ApplyImageRetryPolicy(c2, unwrapped, 0)
		require.True(t, c2.GetBool(ImageNoRetryKey))
		require.True(t, types.IsSkipRetryError(unwrapped))
		require.True(t, c2.GetBool(ImageResultUnknownKey))
	})

	t.Run("TokenHub 502 business policy violation normalizes to 400 non-unknown", func(t *testing.T) {
		c := presentationCtx(t, "beeftv.cn")
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		c.Request.Host = "beeftv.cn"
		c.Set(ManagedMediaDispatchedContextKey, true)
		err := types.NewOpenAIError(errors.New("TokenHub error internal_server_error: type:business, code:1002, msg:Input Prompt violates policy"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)
		status := NormalizeImageRejectionStatus(err, http.StatusBadGateway)
		require.Equal(t, http.StatusBadRequest, status)
		require.True(t, types.IsSkipRetryError(err))
		ApplyImageRetryPolicy(c, err, status)
		require.False(t, c.GetBool(ImageResultUnknownKey))
		PresentRelayErrorForUser(c, err)
		require.Contains(t, err.Error(), "输入文本未通过内容安全审核")
		require.NotContains(t, err.Error(), "type:business")
	})

	t.Run("TokenHub 502 business sensitive content without Input Prompt subject never leaks raw text", func(t *testing.T) {
		c := presentationCtx(t, "beeftv.cn")
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		c.Request.Host = "beeftv.cn"
		c.Set(ManagedMediaDispatchedContextKey, true)
		err := types.NewOpenAIError(errors.New("TokenHub error internal_server_error: type:business, code:1002, msg:sensitive content blocked"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)
		status := NormalizeImageRejectionStatus(err, http.StatusBadGateway)
		require.Equal(t, http.StatusBadRequest, status)
		require.True(t, types.IsSkipRetryError(err))
		ApplyImageRetryPolicy(c, err, status)
		require.False(t, c.GetBool(ImageResultUnknownKey))
		PresentRelayErrorForUser(c, err)
		require.Contains(t, err.Error(), "输入文本未通过内容安全审核")
		require.NotContains(t, err.Error(), "TokenHub error")
		require.NotContains(t, err.Error(), "type:business")
	})
}
