package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func presentationCtx(t *testing.T, host string) *gin.Context {
	t.Helper()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(SiteLocaleForHost)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Host = host
	c.Set(common.RequestIdKey, "req-test-1")
	return c
}

func upstreamError(message, errType, code string, status int) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{Message: message, Type: errType, Code: code}, status)
}

func TestPresentEncryptedContextFailureDoesNotPromiseRecovery(t *testing.T) {
	for _, host := range []string{"beefapi.com", "global.beefapi.com"} {
		for _, protocol := range []bool{false, true} {
			c := presentationCtx(t, host)
			apiErr := NewResponsesEncryptedContextMismatchError("SESSION_GROUP_UNKNOWN", http.StatusBadRequest)
			if protocol {
				PresentRelayErrorForProtocolClient(c, apiErr)
			} else {
				PresentRelayErrorForUser(c, apiErr)
			}
			if host == "beefapi.com" {
				require.Contains(t, apiErr.Error(), "保留原会话")
				require.Contains(t, apiErr.Error(), "文字摘要")
				require.NotContains(t, apiErr.Error(), "正在为你恢复")
			} else {
				require.Contains(t, apiErr.Error(), "Keep this conversation")
				require.Contains(t, apiErr.Error(), "text summary")
				require.NotContains(t, apiErr.Error(), "being started")
			}
			require.Equal(t, types.ErrorCodeResponsesEncryptedContextMismatch, apiErr.GetErrorCode())
			require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		}
	}
	copy := i18n.Translate("zh-TW", i18n.MsgRelayEncryptedContextReset)
	require.Contains(t, copy, "保留原會話")
	require.Contains(t, copy, "文字摘要")
	require.NotContains(t, copy, "正在為你恢復")
}

func TestProtocolPresentationMakesCapacityRetryableWithoutChangingControlErrors(t *testing.T) {
	for _, code := range []string{"server_is_overloaded", "insufficient_quota", "context_length_exceeded", "previous_response_not_found", "invalid_prompt", "cyber_policy"} {
		t.Run(code, func(t *testing.T) {
			c := presentationCtx(t, "global.beefapi.com")
			apiErr := upstreamError("private-upstream-diagnostic", "server_error", code, http.StatusOK)
			PresentRelayErrorForProtocolClient(c, apiErr)
			want := types.ErrorCode(code)
			if code == "server_is_overloaded" {
				want = types.ErrorCodeUpstreamCrowded
				require.Contains(t, apiErr.Error(), "busy")
			}
			require.Equal(t, want, apiErr.GetErrorCode())
			require.Equal(t, http.StatusOK, apiErr.StatusCode)
			require.NotContains(t, apiErr.Error(), "private-upstream-diagnostic")
			require.Contains(t, apiErr.RawError(), "private-upstream-diagnostic")
			require.Contains(t, apiErr.Error(), "req-test-1")
		})
	}
}

func TestPresentRedactsUpstreamCredentialFailureAsBadGateway(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")
	apiErr := upstreamError("Incorrect API key provided: sk-abc. You can find your API key at https://platform.openai.com", "invalid_request_error", "invalid_api_key", http.StatusUnauthorized)

	PresentRelayErrorForUser(c, apiErr)

	oai := apiErr.ToOpenAIError()
	require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeUpstreamUnavailable, oai.Code)
	require.Equal(t, "upstream_error", oai.Type)
	require.Contains(t, oai.Message, "temporarily unavailable")
	require.Contains(t, oai.Message, "(request id: req-test-1)")
	require.NotContains(t, oai.Message, "sk-abc")
	require.NotContains(t, oai.Message, "openai")
	require.Contains(t, apiErr.RawError(), "Incorrect API key provided", "raw text must survive for logs and channel health")
}

func TestPresentKeepsUpstreamRequestShapeErrors(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")
	apiErr := upstreamError("max_tokens: 900000 > 128000, which is the maximum allowed", "invalid_request_error", "invalid_value", http.StatusBadRequest)

	PresentRelayErrorForUser(c, apiErr)

	oai := apiErr.ToOpenAIError()
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Contains(t, oai.Message, "max_tokens: 900000 > 128000")
	require.Contains(t, oai.Message, "(request id: req-test-1)")
}

// A video provider's rejection of the caller's own source media is the one
// upstream 400 the passthrough rule cannot leave verbatim: it names neither
// the failing input nor the fix. BeefAPI keeps the status, the code and the
// raw text, and replaces only the copy.
func TestPresentReplacesUpstreamMediaRejectionCopy(t *testing.T) {
	raw := `{"error":{"code":"400","message":"素材转换失败: Aspect ratio must be between 0.4 and 2.5.","type":"api_error"}}`

	zh := presentationCtx(t, "beefapi.com")
	zhErr := upstreamError(raw, "api_error", "400", http.StatusBadRequest)

	PresentRelayErrorForUser(zh, zhErr)

	require.Equal(t, http.StatusBadRequest, zhErr.StatusCode, "the caller's own media is at fault, so this stays a 400")
	require.Equal(t, types.ErrorCode("400"), zhErr.GetErrorCode())
	require.Contains(t, zhErr.Error(), "宽高比")
	require.Contains(t, zhErr.Error(), "0.4~2.5", "the model's own limit is quoted back")
	require.Contains(t, zhErr.Error(), "(request id: req-test-1)")
	require.NotContains(t, zhErr.Error(), "素材转换失败")
	require.Contains(t, zhErr.RawError(), "Aspect ratio must be between 0.4 and 2.5", "raw upstream text must survive for logs and channel health")

	en := presentationCtx(t, "global.beefapi.com")
	enErr := upstreamError(raw, "api_error", "400", http.StatusBadRequest)

	PresentRelayErrorForUser(en, enErr)

	require.Contains(t, enErr.Error(), "0.4 and 2.5")

	// The task submit path prefixes the upstream body with its status before
	// presentation, so the same constraint must be recognized there too.
	prefixed := presentationCtx(t, "beefapi.com")
	prefixedErr := upstreamError("status_code=400, "+raw, "api_error", "400", http.StatusBadRequest)

	PresentRelayErrorForUser(prefixed, prefixedErr)

	require.Contains(t, prefixedErr.Error(), "0.4~2.5")
	require.NotContains(t, prefixedErr.Error(), "素材转换失败")
}

// Only the recognized media constraint is rewritten: every other upstream 400
// still reaches the caller verbatim so developers can fix their request.
func TestPresentKeepsUnrecognizedUpstreamVideoRejection(t *testing.T) {
	c := presentationCtx(t, "beefapi.com")
	apiErr := upstreamError("unsupported video parameter n", "api_error", "invalid_video_parameters", http.StatusBadRequest)

	PresentRelayErrorForUser(c, apiErr)

	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.Contains(t, apiErr.Error(), "unsupported video parameter n")

	crossModelErr := upstreamError("unsupported video parameter prompt_expansion_mode", "api_error", "invalid_video_parameters", http.StatusBadRequest)
	PresentRelayErrorForUser(c, crossModelErr)
	require.Equal(t, http.StatusBadRequest, crossModelErr.StatusCode)
	require.Contains(t, crossModelErr.Error(), "提示词增强")
	require.Contains(t, crossModelErr.Error(), "prompt_expansion_mode")
	require.Contains(t, crossModelErr.Error(), "本次未扣费")
}

func TestPresentLocalizesVideoReferenceCountLimitsByMediaKind(t *testing.T) {
	zh := presentationCtx(t, "beefapi.com")
	zhImages := types.NewErrorWithStatusCode(errors.New("too many reference images: got 10, maximum is 9"), types.ErrorCode("invalid_video_parameters"), http.StatusBadRequest)
	PresentRelayErrorForUser(zh, zhImages)
	require.Equal(t, http.StatusBadRequest, zhImages.StatusCode)
	require.Equal(t, types.ErrorCode("invalid_video_parameters"), zhImages.GetErrorCode())
	require.Contains(t, zhImages.Error(), "当前模型最多支持 9 个参考图片，请减少参考图片（本次传入 10 个）后再提交")
	require.NotContains(t, zhImages.Error(), "参考视频")
	require.Equal(t, "too many reference images: got 10, maximum is 9", zhImages.RawError())

	zhUnsupported := types.NewErrorWithStatusCode(errors.New("reference audios are not supported by this model"), types.ErrorCode("invalid_video_parameters"), http.StatusBadRequest)
	PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), zhUnsupported)
	require.Contains(t, zhUnsupported.Error(), "当前模型暂不支持参考音频，请移除参考音频或更换模型后再提交")

	zhMinVideos := types.NewErrorWithStatusCode(errors.New("not enough reference videos: got 0, minimum is 1"), types.ErrorCode("invalid_video_parameters"), http.StatusBadRequest)
	PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), zhMinVideos)
	require.Contains(t, zhMinVideos.Error(), "当前模型至少需要 1 个参考视频，请补充参考视频（本次传入 0 个）后再提交")

	zhAudioOnly := types.NewErrorWithStatusCode(errors.New("reference audio requires an image or video"), types.ErrorCode("invalid_video_parameters"), http.StatusBadRequest)
	PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), zhAudioOnly)
	require.Contains(t, zhAudioOnly.Error(), "当前模型不支持仅使用参考音频，请同时添加参考图片或参考视频后再提交")

	en := presentationCtx(t, "global.beefapi.com")
	enImages := types.NewErrorWithStatusCode(errors.New("too many reference images: got 10, maximum is 9"), types.ErrorCode("invalid_video_parameters"), http.StatusBadRequest)
	PresentRelayErrorForUser(en, enImages)
	require.Contains(t, enImages.Error(), "too many reference images: got 10, maximum is 9")
	require.Equal(t, "too many reference images: got 10, maximum is 9", enImages.RawError())

	enUnsupported := types.NewErrorWithStatusCode(errors.New("reference audios are not supported by this model"), types.ErrorCode("invalid_video_parameters"), http.StatusBadRequest)
	PresentRelayErrorForUser(presentationCtx(t, "global.beefapi.com"), enUnsupported)
	require.Contains(t, enUnsupported.Error(), "reference audios are not supported by this model")
}

func TestPresentTreatsUpstreamBillingFailureAsCrowded(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")
	apiErr := upstreamError("Your credit balance is too low to access the Anthropic API.", "invalid_request_error", "", http.StatusBadRequest)

	PresentRelayErrorForUser(c, apiErr)

	oai := apiErr.ToOpenAIError()
	require.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeUpstreamCrowded, oai.Code)
	require.NotContains(t, oai.Message, "Anthropic")
	require.Contains(t, oai.Message, "busy")
}

func TestPresentRedactsBodyDumpsAndTransportFailures(t *testing.T) {
	c := presentationCtx(t, "beefapi.com")

	dump := types.NewOpenAIError(errors.New(`bad response status code 500, body: {"detail":"internal","trace":"..."}`), types.ErrorCodeBadResponseStatusCode, http.StatusInternalServerError)
	PresentRelayErrorForUser(c, dump)
	require.Equal(t, http.StatusInternalServerError, dump.StatusCode)
	require.Equal(t, types.ErrorCodeUpstreamError, dump.GetErrorCode())
	require.NotContains(t, dump.Error(), "trace")
	require.Contains(t, dump.Error(), "请求处理失败")

	transport := types.NewError(errors.New("do request failed: dial tcp 1.2.3.4:443: i/o timeout"), types.ErrorCodeDoRequestFailed)
	PresentRelayErrorForUser(c, transport)
	require.Equal(t, http.StatusInternalServerError, transport.StatusCode, "5xx transport failures keep their status")
	require.Equal(t, types.ErrorCodeUpstreamCrowded, transport.GetErrorCode())
	require.NotContains(t, transport.Error(), "1.2.3.4")
	require.Contains(t, transport.Error(), "本次请求未能完成")
}

func TestPresentKeepsOwnActionableErrors(t *testing.T) {
	c := presentationCtx(t, "beefapi.com")
	apiErr := types.NewErrorWithStatusCode(errors.New("账户余额不足，请充值后重试。当前剩余额度: ¥0.00"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden)

	PresentRelayErrorForUser(c, apiErr)

	require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
	require.Equal(t, "账户余额不足，请充值后重试。当前剩余额度: ¥0.00 (request id: req-test-1)", apiErr.Error())
}

func TestPresentLocalizesCrowdedMessageBySite(t *testing.T) {
	domestic := types.NewError(errors.New("do request failed"), types.ErrorCodeGetChannelFailed)
	domestic.SetMessage(CrowdedChannelUserMessage)
	PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), domestic)
	require.Contains(t, domestic.Error(), "本次请求未能完成")

	global := types.NewError(errors.New("do request failed"), types.ErrorCodeGetChannelFailed)
	global.SetMessage(CrowdedChannelUserMessage)
	PresentRelayErrorForUser(presentationCtx(t, "global.beefapi.com"), global)
	require.Contains(t, global.Error(), "channel is busy")
	require.NotContains(t, global.Error(), "渠道")
	require.Equal(t, types.ErrorCodeUpstreamCrowded, global.GetErrorCode())
}

// Channel selection failures embed cache/database detail and channel ids;
// only the "nothing can serve this model in this group" case is shown as-is.
func TestPresentRedactsChannelSelectionInternalsButKeepsNoAvailableChannel(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")

	internal := types.NewErrorWithStatusCode(
		errors.New(`Failed to get available channel for model gpt-5 under group default (distributor): channel #42 missing from ability cache, sqlite: database is locked`),
		types.ErrorCodeGetChannelFailed, http.StatusServiceUnavailable)
	PresentRelayErrorForUser(c, internal)
	require.NotContains(t, internal.Error(), "#42")
	require.NotContains(t, internal.Error(), "sqlite")
	require.NotContains(t, internal.Error(), "cache")
	require.Equal(t, types.ErrorCodeUpstreamCrowded, internal.GetErrorCode())

	none := types.NewErrorWithStatusCode(
		errors.New("No available channel for model gpt-5 under group default (retry)"),
		types.ErrorCodeNoAvailableChannel, http.StatusServiceUnavailable)
	PresentRelayErrorForUser(c, none)
	require.Equal(t, types.ErrorCodeNoAvailableChannel, none.GetErrorCode())
	require.Contains(t, none.Error(), "No available channel for model gpt-5 under group default")
}

// An upstream may return a code that happens to match one of ours (OpenAI
// answers project-level 403s with model_not_found). The whitelist must only
// apply to errors we constructed ourselves.
func TestPresentDoesNotTrustUpstreamCodesAgainstWhitelist(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")

	spoofed := upstreamError("Project proj_LEAK does not have access to model gpt-5. Your organization must be verified.", "invalid_request_error", "model_not_found", http.StatusForbidden)
	PresentRelayErrorForUser(c, spoofed)
	require.Equal(t, http.StatusBadGateway, spoofed.StatusCode)
	require.Equal(t, types.ErrorCodeUpstreamUnavailable, spoofed.GetErrorCode())
	require.NotContains(t, spoofed.Error(), "proj_LEAK")

	quota := upstreamError("You exceeded your current quota, please check your plan and billing details.", "insufficient_quota", "insufficient_user_quota", http.StatusTooManyRequests)
	PresentRelayErrorForUser(c, quota)
	require.Equal(t, types.ErrorCodeUpstreamCrowded, quota.GetErrorCode())
	require.NotContains(t, quota.Error(), "billing details")

	// Our own OpenAI-shaped model_not_found is explicitly user-facing and stays.
	own := types.WithOpenAIError(types.OpenAIError{Message: `The model "gpt-9" does not exist or you do not have access to it.`, Type: "invalid_request_error", Code: string(types.ErrorCodeModelNotFound)}, http.StatusNotFound, types.ErrOptionWithUserFacingMessage())
	PresentRelayErrorForUser(c, own)
	require.Equal(t, http.StatusNotFound, own.StatusCode)
	require.Contains(t, own.Error(), `The model "gpt-9" does not exist`)
}

// An upstream that answers with a `violation_fee.*` code must not be able to
// smuggle its raw text past redaction; only the BeefAPI-owned policy wording
// produced by NormalizeRiskSignalUserError is shown, localized by site.
func TestPresentDoesNotTrustUpstreamViolationFeeCodes(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")

	spoofed := upstreamError("Incorrect API key provided: sk-upstream-LEAK for project proj_LEAK", "invalid_request_error", "violation_fee.custom", http.StatusForbidden)
	spoofed = NormalizeViolationFeeError(spoofed)
	require.False(t, spoofed.IsUserFacingMessage())
	PresentRelayErrorForUser(c, spoofed)
	require.NotContains(t, spoofed.Error(), "sk-upstream-LEAK")
	require.NotContains(t, spoofed.Error(), "proj_LEAK")
	require.Equal(t, types.ErrorCodeUpstreamUnavailable, spoofed.GetErrorCode())

	csam := upstreamError("Content violates usage guidelines. Failed check: SAFETY_CHECK_TYPE internal-detail-LEAK", "invalid_request_error", "", http.StatusForbidden)
	csam = NormalizeRiskSignalUserError(NormalizeViolationFeeError(csam))
	require.True(t, IsViolationFeeCode(csam.GetErrorCode()))
	PresentRelayErrorForUser(c, csam)
	require.True(t, IsViolationFeeCode(csam.GetErrorCode()), "fee code survives presentation")
	require.NotContains(t, csam.Error(), "internal-detail-LEAK")
	require.Contains(t, csam.Error(), "content safety policy")

	domestic := upstreamError("Content violates usage guidelines", "invalid_request_error", "", http.StatusForbidden)
	domestic = NormalizeRiskSignalUserError(NormalizeViolationFeeError(domestic))
	PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), domestic)
	require.Contains(t, domestic.Error(), "上游内容安全策略")
}

func TestPresentPreservesRetryMetadata(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")
	apiErr := upstreamError("Overloaded", "overloaded_error", "", http.StatusServiceUnavailable)
	apiErr.Metadata = []byte(`{"safe_to_retry":true}`)

	PresentRelayErrorForUser(c, apiErr)

	require.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeUpstreamCrowded, apiErr.GetErrorCode())
	require.JSONEq(t, `{"safe_to_retry":true}`, string(apiErr.Metadata))
}

func TestPresentOpenAIServiceFailureCopyIsProviderAndCauseSpecific(t *testing.T) {
	const newCopy = "OpenAI 官方上游服务暂时不稳定，请稍后重试。"
	for _, tc := range []struct {
		name        string
		channelType int
		baseURL     string
		message     string
		code        string
		status      int
		wantOpenAI  bool
	}{
		{"codex overload code", constant.ChannelTypeCodex, "", "Overloaded", "server_is_overloaded", 503, true},
		{"codex overload text", constant.ChannelTypeCodex, "", "Our servers are currently overloaded. Please try again later.", "server_error", 503, true},
		{"official OpenAI", constant.ChannelTypeOpenAI, "https://api.openai.com/v1", "Overloaded", "overloaded_error", 503, true},
		{"codex generic error", constant.ChannelTypeCodex, "", "An error occurred while processing your request.You can retry your request, or contact us through our help center at help.openai.com if the error persists. Please include the request ID req-upstream-example in your message.", "server_error", 500, true},
		{"wrapped masked error", constant.ChannelTypeCodex, "", "status_code=502, An error occurred while processing your request. You can retry your request, or contact us through our help center at ***.***.com if the error persists. Please include the request ID req-upstream-example in your message.", "", 502, true},
		{"official generic error", constant.ChannelTypeOpenAI, "https://api.openai.com/v1", "The server had an error while processing your request", "server_error", 500, true},
		{"proxy generic error", constant.ChannelTypeOpenAI, "https://proxy.example/v1", "An error occurred while processing your request", "server_error", 502, false},
		{"claude generic error", constant.ChannelTypeAnthropic, "", "An error occurred while processing your request", "server_error", 502, false},
		{"generic code alone", constant.ChannelTypeCodex, "", "Internal gateway error", "server_error", 502, false},
		{"caller validation", constant.ChannelTypeCodex, "", "An error occurred while processing your request: invalid parameter", "invalid_request_error", 400, false},
		{"compatible proxy", constant.ChannelTypeOpenAI, "https://proxy.example/v1", "Overloaded", "server_is_overloaded", 503, false},
		{"lookalike host", constant.ChannelTypeOpenAI, "https://api.openai.com.example/v1", "Overloaded", "server_is_overloaded", 503, false},
		{"unknown endpoint", constant.ChannelTypeOpenAI, "", "Overloaded", "server_is_overloaded", 503, false},
		{"claude overload", constant.ChannelTypeAnthropic, "", "Overloaded", "overloaded_error", 503, false},
		{"codex quota", constant.ChannelTypeCodex, "", "usage limit has been reached", "usage_limit_reached", 429, false},
		{"codex gateway", constant.ChannelTypeCodex, "", "bad response status code 502", "", 502, false},
		{"codex disconnect", constant.ChannelTypeCodex, "", "stream disconnected before completion", "", 504, false},
		{"own balance", constant.ChannelTypeCodex, "", "insufficient account balance", "insufficient_quota", 429, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, protocol := range []bool{false, true} {
				c := presentationCtx(t, "beefapi.com")
				common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, tc.baseURL)
				apiErr := upstreamError(tc.message, "server_error", tc.code, tc.status)
				apiErr.Metadata = []byte(`{"safe_to_retry":false}`)
				if protocol {
					PresentRelayErrorForProtocolClient(c, apiErr)
				} else {
					PresentRelayErrorForUser(c, apiErr)
				}
				if tc.wantOpenAI {
					require.Equal(t, newCopy+" (request id: req-test-1)", apiErr.Error())
				} else {
					require.NotContains(t, apiErr.Error(), "OpenAI 官方")
				}
				require.Equal(t, tc.message, apiErr.RawError())
				require.Equal(t, tc.status, apiErr.StatusCode)
				require.JSONEq(t, `{"safe_to_retry":false}`, string(apiErr.Metadata))
				if protocol {
					wantCode := types.ErrorCode(tc.code)
					if tc.code == "server_is_overloaded" {
						wantCode = types.ErrorCodeUpstreamCrowded
					}
					require.Equal(t, wantCode, apiErr.GetErrorCode())
				}
			}
		})
	}
}

func TestPresentOpenAIServiceFailureCopyLocalizesAndPreviews(t *testing.T) {
	c := presentationCtx(t, "global.beefapi.com")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeCodex)
	apiErr := upstreamError("Our servers are currently overloaded.", "server_error", "server_is_overloaded", 503)
	apiErr.SetMessage(CrowdedChannelUserMessage)
	message, _, _ := PreviewRelayErrorForUser(c, apiErr)
	require.Contains(t, message, "OpenAI is experiencing temporary service instability")
	require.Equal(t, CrowdedChannelUserMessage, apiErr.Error(), "preview must not mutate the original")
	PresentRelayErrorForUser(c, apiErr)
	require.Equal(t, message, apiErr.Error())
}

func TestThinkingDisabledPresentation(t *testing.T) {
	for _, message := range []string{
		`"thinking.type.disabled" is not supported for this model. Thinking defaults to adaptive mode when not specified; use "thinking.type.enabled" with "budget_tokens" for extended thinking. (request id: upstream-private)`,
		`"***.***.disabled" is not supported for this model. Thinking defaults to adaptive mode when not specified.`,
	} {
		for _, host := range []string{"beefapi.com", "global.beefapi.com"} {
			c := presentationCtx(t, host)
			// Site language wins over the client language preference.
			if host == "beefapi.com" {
				c.Set(string(constant.ContextKeyLanguage), "en")
			} else {
				c.Set(string(constant.ContextKeyLanguage), "zh-CN")
			}
			err := upstreamError(message, "invalid_request_error", "unknown_error", 400)
			preview, code, status := PreviewRelayErrorForUser(c, err)
			require.Equal(t, types.ErrorCodeThinkingDisableUnsupported, code)
			require.Equal(t, 400, status)
			require.Equal(t, message, err.Error())
			PresentRelayErrorForUser(c, err)
			require.Equal(t, preview, err.Error())
			require.Equal(t, message, err.RawError())
			require.NotContains(t, err.Error(), "upstream-private")
			require.Equal(t, 1, strings.Count(err.Error(), "request id:"))
			require.Contains(t, err.Error(), "thinking")
			require.NotContains(t, err.ToClaudeError().Message, "***")
			require.Equal(t, string(code), err.ToClaudeError().Type)
			require.Equal(t, code, err.ToOpenAIError().Code)
			if host == "beefapi.com" {
				require.Contains(t, err.Error(), "开启思考")
			} else {
				require.Contains(t, err.Error(), "Enable thinking")
			}
		}
	}
}

func TestThinkingPresentationDoesNotRewriteOtherFailures(t *testing.T) {
	for _, tc := range []struct {
		message string
		status  int
	}{
		{`thinking budget_tokens must be at least 1024`, 400},
		{`Parameter "disabled" is not supported. thinking budget_tokens must be at least 1024`, 400},
		{`The field "disabled" is not allowed for this request. See thinking docs`, 400},
		{`thinking.type.enabled is not supported for this model`, 400},
		{`thinking.type.disabled is not supported for this model`, 503},
		{`thinking.type.disabled is not supported for this model`, 401},
	} {
		err := upstreamError(tc.message, "invalid_request_error", "invalid_value", tc.status)
		PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), err)
		require.NotEqual(t, types.ErrorCodeThinkingDisableUnsupported, err.GetErrorCode())
		if tc.status == 400 {
			require.Equal(t, types.ErrorCode("invalid_value"), err.GetErrorCode())
			require.Equal(t, tc.message, err.RawError())
		}
	}
}

func TestFinalCapacityCopyDoesNotPromiseAnotherAttempt(t *testing.T) {
	for _, host := range []string{"beefapi.com", "global.beefapi.com"} {
		err := upstreamError("private upstream 503", "server_error", "unavailable", 503)
		PresentRelayErrorForUser(presentationCtx(t, host), err)
		require.Equal(t, 503, err.StatusCode)
		require.Equal(t, types.ErrorCodeUpstreamCrowded, err.GetErrorCode())
		require.NotContains(t, err.Error(), "正在")
		require.NotContains(t, err.Error(), "switching")
	}
}

// A provider-controlled code alone must not bypass error redaction or impose
// the gateway's paid-submission contract on unrelated requests.
func TestVODMusicUnknownPresentationRequiresAuthoredError(t *testing.T) {
	c := presentationCtx(t, "beefapi.com")
	apiErr := types.WithOpenAIError(types.OpenAIError{
		Code: string(types.ErrorCodeVODMusicResultUnknown), Message: "PRIVATE_PROVIDER_DETAIL",
	}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	PresentRelayErrorForUser(c, apiErr)
	require.NotEqual(t, types.ErrorCodeVODMusicResultUnknown, apiErr.GetErrorCode())
	require.NotContains(t, apiErr.ToOpenAIError().Message, "PRIVATE_PROVIDER_DETAIL")
	require.Empty(t, c.Writer.Header().Get("x-should-retry"))
}

func TestPresentLocalizesMediaCopyrightAndSensitiveModerationAndStripsUpstreamReqID(t *testing.T) {
	zh := presentationCtx(t, "beefapi.com")
	copyrightErr := upstreamError(
		"The output image may be related to copyright restrictions. Request id: 02177618162364000000000000000000000ffffac157dc3be0e19",
		"invalid_request_error", "OutputImageCopyrightRestricted", http.StatusBadRequest,
	)
	PresentRelayErrorForUser(zh, copyrightErr)
	require.Equal(t, http.StatusBadRequest, copyrightErr.StatusCode)
	require.Equal(t, "生成图片未通过上游版权审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。 (request id: req-test-1)", copyrightErr.Error())
	require.NotContains(t, copyrightErr.Error(), "02177618162364")

	en := presentationCtx(t, "global.beefapi.com")
	enCopyright := upstreamError(
		"The input image may be related to copyright restrictions. Request id: 02177618162364000000000000000000000ffffac157dc3be0e19",
		"invalid_request_error", "InputImageCopyrightRestricted", http.StatusBadRequest,
	)
	PresentRelayErrorForUser(en, enCopyright)
	require.Contains(t, enCopyright.Error(), "Reference image triggered copyright or portrait restrictions. Please replace the reference image and try again")
	require.NotContains(t, enCopyright.Error(), "02177618162364")
	require.Contains(t, enCopyright.Error(), "(request id: req-test-1)")

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"image width must be at least 300px. Request id: 02177618162364999999", "image width must be at least 300px (request id: req-test-1)"},
		{"image width must be at least 300px with Request id: 02177618162364999999", "image width must be at least 300px (request id: req-test-1)"},
		{"image width must be at least 300px (RequestId: 02177618162364999999)", "image width must be at least 300px (request id: req-test-1)"},
		{"RequestId: 02177618162364999999, image width must be at least 300px", "image width must be at least 300px (request id: req-test-1)"},
		{"RequestId: 0217: invalid parameter", "invalid parameter (request id: req-test-1)"},
		{"RequestId: 0217/invalid parameter", "invalid parameter (request id: req-test-1)"},
		{"InvalidParameter: request_id: 0217, please retry", "InvalidParameter: please retry (request id: req-test-1)"},
		{"InvalidParameter: (RequestId: 0217), please retry", "InvalidParameter: please retry (request id: req-test-1)"},
		{"field error: request_id: must, RequestId: 02177618162364", "field error: request_id: must (request id: req-test-1)"},
		{"invalid parameter request_id: 0217 please retry", "invalid parameter please retry (request id: req-test-1)"},
		{"invalid parameter. Request id: 0217. Please retry", "invalid parameter. Please retry (request id: req-test-1)"},
		{"invalid parameter request_id: 0217, try again", "invalid parameter, try again (request id: req-test-1)"},
	} {
		other := upstreamError(tc.raw, "invalid_request_error", "InvalidParameter", http.StatusBadRequest)
		PresentRelayErrorForUser(presentationCtx(t, "beefapi.com"), other)
		require.Equal(t, tc.want, other.Error(), tc.raw)
	}
}

func TestPresentLocalizesWan3SeedreamAndPreservesUserFacingErrors(t *testing.T) {
	zhWan := types.NewErrorWithStatusCode(errors.New("wan3.0-video duration must be between 3 and 15 seconds"), "invalid_video_parameters", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	PresentRelayErrorForUser(presentationCtx(t, "beeftv.cn"), zhWan)
	require.Equal(t, http.StatusBadRequest, zhWan.StatusCode)
	require.Contains(t, zhWan.Error(), "Wan 3.0 生成时长需在 3–15 秒之间")

	enWan := types.NewErrorWithStatusCode(errors.New("wan3.0-video duration must be between 3 and 15 seconds"), "invalid_video_parameters", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	PresentRelayErrorForUser(presentationCtx(t, "global.beefapi.com"), enWan)
	require.Contains(t, enWan.Error(), "wan3.0-video duration must be between 3 and 15 seconds")

	zhSeedream := upstreamError(
		"The parameter `image` specified in the request are not valid: expected the pixel to be at most 36000000px, but received a 4168x10063px image instead",
		"invalid_request_error", "InvalidParameter", http.StatusBadRequest,
	)
	PresentRelayErrorForUser(presentationCtx(t, "beeftv.cn"), zhSeedream)
	require.Contains(t, zhSeedream.Error(), "4168×10063")
	require.Contains(t, zhSeedream.Error(), "3600 万像素")

	// Author-crafted IsUserFacingMessage errors must never be rewritten by mediaValidationCopy.
	userFacing := types.WithOpenAIError(types.OpenAIError{
		Code:    string(types.ErrorCodeVODMusicResultUnknown),
		Type:    string(types.ErrorCodeVODMusicResultUnknown),
		Message: "音频提交结果未确认，可能已收费，请勿重试。",
	}, http.StatusBadGateway, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
	PresentRelayErrorForUser(presentationCtx(t, "beeftv.cn"), userFacing)
	require.Contains(t, userFacing.Error(), "可能已收费")

	// Non-4xx/401/403 upstream errors carrying validation-looking text must still be redacted,
	// never bypassing neutralUpstreamPresentation or claiming "本次未扣费".
	for _, tc := range []struct {
		status int
		code   string
		raw    string
	}{
		{http.StatusBadGateway, string(types.ErrorCodeVODMusicResultUnknown), "tts failed: voice id not exist"},
		{http.StatusBadGateway, "upstream_error", "generated image hit security rule"},
		{http.StatusServiceUnavailable, "InvalidParameter", "Duration should be at most 15s, got 16.747s (media[2], url: )"},
		{http.StatusUnauthorized, "InvalidParameter", "role must be specified for image contents"},
		{http.StatusForbidden, "InvalidParameter", "voice id not exist"},
	} {
		errObj := upstreamError(tc.raw, "upstream_error", tc.code, tc.status)
		PresentRelayErrorForUser(presentationCtx(t, "beeftv.cn"), errObj)
		require.NotContains(t, errObj.Error(), "本次未扣费", "status=%d raw=%s", tc.status, tc.raw)
		require.NotContains(t, errObj.Error(), "音色不存在", "status=%d raw=%s", tc.status, tc.raw)
		require.NotContains(t, errObj.Error(), "16.7 秒", "status=%d raw=%s", tc.status, tc.raw)
	}
}
