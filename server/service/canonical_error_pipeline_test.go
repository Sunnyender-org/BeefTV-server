package service

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCanonicalErrorEndToEndBillingAndPresentation(t *testing.T) {
	t.Run("RelayErrorHandler attaches Canonical for non-OpenAI JSON (MiniMax/VOD/TokenHub)", func(t *testing.T) {
		resp := &http.Response{
			StatusCode: http.StatusBadRequest,
			Body:       io.NopCloser(strings.NewReader(`{"base_resp":{"status_code":1026,"status_msg":"sensitive content"}}`)),
		}
		apiErr := RelayErrorHandler(t.Context(), resp, false)
		c := apiErr.CanonicalError()
		require.NotNil(t, c)
		require.Equal(t, types.ErrKindContentPolicy, c.Kind)
		require.Equal(t, "1026", c.UpstreamCode)
		require.Equal(t, types.CertaintyDefiniteRejection, c.Certainty)

		ctx := presentationCtx(t, "beeftv.cn")
		apiErr = NormalizeRiskSignalUserError(apiErr)
		PresentRelayErrorForUser(ctx, apiErr)
		require.Contains(t, apiErr.Error(), "输入文本未通过内容安全审核")
		require.NotContains(t, apiErr.Error(), "sensitive content")
	})

	t.Run("TokenHub 502 copyright business policy normalizes to 400 non-unknown with safe Chinese copy", func(t *testing.T) {
		ctx := presentationCtx(t, "beeftv.cn")
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		ctx.Request.Host = "beeftv.cn"
		ctx.Set(ManagedMediaDispatchedContextKey, true)

		err := types.NewOpenAIError(
			errors.New("TokenHub error internal_server_error: type:business, code:1002, msg:input image may be related to copyright restrictions"),
			types.ErrorCodeBadResponseStatusCode,
			http.StatusBadGateway,
		)
		status := NormalizeImageRejectionStatus(err, http.StatusBadGateway)
		require.Equal(t, http.StatusBadRequest, status)
		require.True(t, types.IsSkipRetryError(err))
		ApplyImageRetryPolicy(ctx, err, status)
		require.False(t, ctx.GetBool(ImageResultUnknownKey))

		PresentRelayErrorForUser(ctx, err)
		require.Contains(t, err.Error(), "参考图片未通过上游版权审核")
		require.NotContains(t, err.Error(), "TokenHub error")
	})

	t.Run("Hidden transport error still triggers IsTransportLayerError and ClassifyRelayFailure", func(t *testing.T) {
		raw := &url.Error{Op: "Post", URL: "https://ark.example/v1", Err: fakeTLSHandshakeTimeoutError{}}
		hidden := types.NewError(raw, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
		require.True(t, IsTransportLayerError(hidden))
		cls := ClassifyRelayFailure(nil, hidden)
		require.Equal(t, "upstream_transport", cls.Class)
		require.Equal(t, "tls_timeout", cls.TransportKind)
	})

	t.Run("502 unknown upstream failure MUST remain Unknown/Ambiguous even with Canonical", func(t *testing.T) {
		resp := &http.Response{
			StatusCode: http.StatusBadGateway,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit exceeded during polling"}}`)),
		}
		apiErr := RelayErrorHandler(t.Context(), resp, false)
		c := apiErr.CanonicalError()
		require.NotNil(t, c)
		require.Equal(t, types.CertaintyAmbiguousInFlight, c.Certainty)
		require.False(t, c.Retryable)

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		ApplyImageRetryPolicy(ctx, apiErr, http.StatusBadGateway)
		require.True(t, ctx.GetBool(ImageNoRetryKey))
		require.True(t, types.IsSkipRetryError(apiErr))
		require.True(t, ctx.GetBool(ImageResultUnknownKey))
	})

	t.Run("VideoProviderErrorMessage uses unified UnwrapUpstreamEnvelope", func(t *testing.T) {
		ctx := presentationCtx(t, "beeftv.cn")
		msg, translated := VideoProviderErrorMessage(ctx, []byte(`{"error":{"code":400,"message":"aspect ratio must be between 0.4 and 2.5"}}`), VideoProviderErrorContext{})
		require.True(t, translated)
		require.Contains(t, msg, "0.4~2.5")
	})

	t.Run("Wrapping NewAPIError via NewErrorWithStatusCode preserves CanonicalError", func(t *testing.T) {
		canonical := &types.CanonicalError{
			Kind:       types.ErrKindUpstreamTransport,
			Certainty:  types.CertaintyPreSend,
			Retryable:  true,
			PublicCode: string(types.ErrorCodeDoRequestFailed),
		}
		inner := types.NewError(errors.New("dial tcp: i/o timeout"), types.ErrorCodeDoRequestFailed, types.ErrOptionWithCanonical(canonical))
		wrapped := types.NewErrorWithStatusCode(inner, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
		got := wrapped.CanonicalError()
		require.NotNil(t, got)
		require.Equal(t, types.CertaintyPreSend, got.Certainty)
		require.True(t, got.Retryable)
	})

	t.Run("Gemini HTTP 400 IMAGE_SAFETY promotes canonical error code on presentation", func(t *testing.T) {
		resp := &http.Response{
			StatusCode: http.StatusBadRequest,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":400,"status":"IMAGE_SAFETY","message":"blocked by image safety"}}`)),
		}
		apiErr := RelayErrorHandler(t.Context(), resp, false)
		ctx := presentationCtx(t, "beeftv.cn")
		PresentRelayErrorForUser(ctx, apiErr)
		require.Equal(t, types.ErrorCode("OutputImageSensitiveContentDetected"), apiErr.GetErrorCode())
		require.Contains(t, apiErr.Error(), "生成图片")
	})
}
