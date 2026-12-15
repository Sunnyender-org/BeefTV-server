package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// userActionableErrorCodes lists errors that BeefAPI itself produces with a
// message the caller can act on (fix the request, top up, use the right key or
// host, pick another model). Their message is already localized by the site
// language and is shown verbatim. Everything else is treated as an upstream
// or internal failure and is replaced by a neutral message.
var userActionableErrorCodes = map[types.ErrorCode]struct{}{
	types.ErrorCodeInvalidRequest:                               {},
	types.ErrorCodeInvalidParameter:                             {},
	types.ErrorCodeSensitiveWordsDetected:                       {},
	types.ErrorCodeViolationFeeGrokCSAM:                         {},
	types.ErrorCodeModelPriceError:                              {},
	types.ErrorCodeInvalidApiType:                               {},
	types.ErrorCodeGenRelayInfoFailed:                           {},
	types.ErrorCodeCountTokenFailed:                             {},
	types.ErrorCodeNoAvailableChannel:                           {},
	types.ErrorCodeReadRequestBodyFailed:                        {},
	types.ErrorCodeAccessDenied:                                 {},
	types.ErrorCodeKeySiteMismatch:                              {},
	types.ErrorCodeBadRequestBody:                               {},
	types.ErrorCodeContextMediaLimitExceeded:                    {},
	types.ErrorCodeMediaRequestCapacityExceeded:                 {},
	types.ErrorCodeModelNotFound:                                {},
	types.ErrorCodePromptBlocked:                                {},
	types.ErrorCodeResponsesEncryptedContextMismatch:            {},
	types.ErrorCodeInsufficientUserQuota:                        {},
	types.ErrorCodeUpstreamCrowded:                              {},
	types.ErrorCodeUpstreamUnavailable:                          {},
	types.ErrorCodeUpstreamRejected:                             {},
	types.ErrorCodeUpstreamError:                                {},
	types.ErrorCode("cursor_agent_v1_continuation_unavailable"): {},
	types.ErrorCode("system_cpu_overloaded"):                    {},
	types.ErrorCode("system_memory_overloaded"):                 {},
	types.ErrorCode("system_disk_overloaded"):                   {},
}

// upstreamRequestErrorPassthroughStatuses are upstream HTTP statuses whose
// body usually describes a problem in the caller's own request (unsupported
// parameter, oversized input, malformed tool schema). Those messages are kept
// so developers can fix the request; every other upstream status is redacted.
// Empty this set to hide upstream messages completely.
var upstreamRequestErrorPassthroughStatuses = map[int]struct{}{
	http.StatusBadRequest:            {},
	http.StatusRequestEntityTooLarge: {},
	http.StatusUnprocessableEntity:   {},
}

// crowdedUpstreamStatuses are treated as "the channel is busy" regardless of
// the body text.
var crowdedUpstreamStatuses = map[int]struct{}{
	http.StatusTooManyRequests:    {},
	http.StatusBadGateway:         {},
	http.StatusServiceUnavailable: {},
	http.StatusGatewayTimeout:     {},
	524:                           {},
}

// upstreamCredentialStatuses mean the *channel's* credential or account was
// rejected. Showing them as-is makes the caller believe their own key is bad,
// so they are reported as a 502 upstream_unavailable instead.
var upstreamCredentialStatuses = map[int]struct{}{
	http.StatusUnauthorized:    {},
	http.StatusPaymentRequired: {},
	http.StatusForbidden:       {},
}

// aspectRatioLimitPattern reads the allowed range out of an upstream media
// rejection so the replacement can quote the model's own limit instead of a
// hardcoded one. Video providers answer 400 with mixed Chinese/English copy
// such as "素材转换失败: Aspect ratio must be between 0.4 and 2.5."
var aspectRatioLimitPattern = regexp.MustCompile(
	`(?i)aspect ratio must be between\s+([0-9]+(?:\.[0-9]+)?)\s+and\s+([0-9]+(?:\.[0-9]+)?)`)

var mediaDimensionLimitPattern = regexp.MustCompile(`(?i)\b(height|width) must be between\s+(\d{1,6})\s*px\s+and\s+(\d{1,6})\s*px\b`)
var mediaDurationLimitPattern = regexp.MustCompile(`(?i)\bduration must be between\s+(\d{1,3}(?:\.\d{1,3})?)\s*s\s+and\s+(\d{1,3}(?:\.\d{1,3})?)\s*s\b`)
var referenceUnsupportedPattern = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference (images|videos|audios) are not supported by this model\b`)
var referenceTooManyPattern = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?too many reference (images|videos|audios): got (\d+), maximum is (\d+)\b`)
var referenceNotEnoughPattern = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?not enough reference (images|videos|audios): got (\d+), minimum is (\d+)\b`)

func referenceKindZh(plural string) string {
	switch strings.ToLower(plural) {
	case "images":
		return "图片"
	case "videos":
		return "视频"
	case "audios":
		return "音频"
	default:
		return "素材"
	}
}

// upstreamMediaValidationCopy replaces an upstream rejection of the caller's
// own source media with actionable copy. Without it the 400 passthrough rule
// (see upstreamRequestErrorPassthroughStatuses) hands the caller a provider
// sentence that names neither the failing input nor the fix.
//
// Matching stays narrow on purpose: only known media constraints are
// rewritten, so unrelated upstream request errors keep their raw text.
func canonicalErrorPresentation(c *gin.Context, apiErr *types.NewAPIError) (string, string, bool, bool) {
	if apiErr == nil || apiErr.IsUserFacingMessage() {
		return "", "", false, false
	}
	canonical := apiErr.CanonicalError()
	if canonical == nil {
		return "", "", false, false
	}
	switch canonical.Kind {
	case types.ErrKindContentPolicy, types.ErrKindMediaConstraint, types.ErrKindInvalidVoice,
		types.ErrKindMediaDownload, types.ErrKindMediaDownloadTime:
	default:
		return "", "", false, false
	}
	isEn := strings.HasPrefix(strings.ToLower(i18n.GetLangFromContext(c)), "en")
	msg, code, generic, ok := relaycommon.FormatCanonicalError(canonical, !isEn)
	return msg, code, generic, ok
}

func upstreamMediaValidationCopy(c *gin.Context, apiErr *types.NewAPIError) (string, bool) {
	if apiErr == nil || apiErr.IsUserFacingMessage() {
		return "", false
	}
	if _, allowed := upstreamRequestErrorPassthroughStatuses[apiErr.StatusCode]; !allowed {
		return "", false
	}
	return mediaValidationCopy(c, string(apiErr.GetErrorCode()), apiErr.RawError())
}

func mediaValidationCopy(c *gin.Context, code, raw string) (string, bool) {
	lowerRaw := strings.ToLower(raw)
	isEn := strings.HasPrefix(strings.ToLower(i18n.GetLangFromContext(c)), "en")
	if !isEn {
		if match := referenceUnsupportedPattern.FindStringSubmatch(raw); match != nil {
			kind := referenceKindZh(match[1])
			return fmt.Sprintf("当前模型暂不支持参考%s，请移除参考%s或更换模型后再提交", kind, kind), true
		}
		if match := referenceTooManyPattern.FindStringSubmatch(raw); match != nil {
			kind := referenceKindZh(match[1])
			return fmt.Sprintf("当前模型最多支持 %s 个参考%s，请减少参考%s（本次传入 %s 个）后再提交", match[3], kind, kind, match[2]), true
		}
		if match := referenceNotEnoughPattern.FindStringSubmatch(raw); match != nil {
			kind := referenceKindZh(match[1])
			return fmt.Sprintf("当前模型至少需要 %s 个参考%s，请补充参考%s（本次传入 %s 个）后再提交", match[3], kind, kind, match[2]), true
		}
		if strings.Contains(lowerRaw, "reference audio requires an image or video") {
			return "当前模型不支持仅使用参考音频，请同时添加参考图片或参考视频后再提交", true
		}
	}
	if strings.Contains(lowerRaw, "first/last frame content cannot be mixed with reference media content") {
		if isEn {
			return "First/last frame mode cannot be mixed with multi-asset reference mode (reference images/videos/audios). Please keep only first/last frames or only reference assets and try again", true
		}
		return "首尾帧模式不能与参考图、参考视频或参考音频同时混用，本次未扣费，请切换为纯首尾帧或纯多模态参考后重试（建议将客户端更新至最新版）", true
	}
	if imgMsg, _, ok := relaycommon.FormatUpstreamImageReferenceError(code, raw, relaycommon.GetImageReferenceSlots(c), !isEn); ok {
		return imgMsg, true
	}
	if policyMsg, _, ok := relaycommon.TranslateUpstreamMediaPolicyErrorWithCode(code, raw, !isEn); ok {
		return policyMsg, true
	}
	if localMsg, ok := relaycommon.LocalizeMediaValidationError(code, raw, !isEn); ok {
		return localMsg, true
	}
	if strings.Contains(raw, "@图片") || strings.Contains(lowerRaw, "@image") ||
		strings.Contains(raw, "本次未扣费") || strings.Contains(lowerRaw, "no video generation was submitted") {
		return "", false
	}
	if match := mediaDimensionLimitPattern.FindStringSubmatch(raw); match != nil {
		key := i18n.MsgRelayMediaHeight
		if strings.EqualFold(match[1], "width") {
			key = i18n.MsgRelayMediaWidth
		}
		return i18n.T(c, key, map[string]any{"Min": match[2], "Max": match[3]}), true
	}
	if strings.Contains(raw, "素材") || strings.Contains(strings.ToLower(raw), "reference") {
		if match := mediaDurationLimitPattern.FindStringSubmatch(raw); match != nil {
			return i18n.T(c, i18n.MsgRelayMediaDuration, map[string]any{"Min": match[1], "Max": match[2]}), true
		}
	}
	match := aspectRatioLimitPattern.FindStringSubmatch(raw)
	if match == nil {
		return "", false
	}
	return i18n.TForSite(c, i18n.MsgRelayMediaAspectRatio, map[string]any{"Min": match[1], "Max": match[2]}), true
}

// PresentRelayErrorForUser is the single place that decides what an API caller
// sees when a relay request fails. It must run after retries, channel health
// handling and error logging, right before the response is written:
//
//   - BeefAPI's own actionable errors keep their (already localized) message.
//   - Upstream and internal failures are replaced by a neutral message in the
//     language of the site being hit; the raw text stays in server logs.
//   - The request id is appended so support can find the raw error.
func PresentRelayErrorForUser(c *gin.Context, apiErr *types.NewAPIError) {
	presentRelayError(c, apiErr, false, true, imageRejectionReason(c, apiErr))
}

// PresentRelayErrorForProtocolClient is the variant for machine protocols
// (Codex Responses WebSocket) whose clients branch on `error.code` and the
// HTTP status: the raw upstream message is still replaced by a neutral,
// localized one, but control codes and status are preserved (e.g.
// `previous_response_not_found` must still start a fresh session). Capacity is
// the exception: Codex treats server_is_overloaded as terminal, so expose our
// retryable upstream_crowded code and let the client continue its current turn.
func PresentRelayErrorForProtocolClient(c *gin.Context, apiErr *types.NewAPIError) {
	presentRelayError(c, apiErr, true, true, imageRejectionReason(c, apiErr))
}

// PreviewRelayErrorForUser returns what the caller would see for apiErr
// (message with request id, code, status) without mutating it. Used when
// writing error logs so the user-visible log matches the API response while
// the raw upstream text stays admin-only.
func PreviewRelayErrorForUser(c *gin.Context, apiErr *types.NewAPIError) (message string, code types.ErrorCode, status int) {
	if apiErr == nil {
		return "", "", 0
	}
	// Resolve attempt ownership before cloning; the copy must keep the same
	// presentation without changing the original error or request context.
	imageReason := imageRejectionReason(c, apiErr)
	preview := apiErr.Clone()
	presentRelayError(c, preview, false, false, imageReason)
	return preview.Error(), preview.GetErrorCode(), preview.StatusCode
}

// Match only an explicit upstream rejection of disabling thinking. Model
// aliases and provider capabilities can differ, so the rejection owns this
// decision rather than a gateway-maintained model list.
var thinkingDisabledRejectionPattern = regexp.MustCompile(`(?i)(?:thinking[. _-]*(?:type[. _-]*)?disabled|\*\*\*\.\*\*\*\.disabled)["']?\s+(?:is not supported|isn't supported|is not allowed|isn't allowed)`)

func isThinkingDisabledRejection(apiErr *types.NewAPIError) bool {
	if apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	raw := apiErr.RawError()
	return strings.Contains(strings.ToLower(raw), "thinking") && thinkingDisabledRejectionPattern.MatchString(raw)
}

func presentRelayError(c *gin.Context, apiErr *types.NewAPIError, keepCodeAndStatus bool, logRedaction bool, imageReason string) {
	if apiErr == nil {
		return
	}
	// Status mappings must not turn an uncertain paid music submission back into
	// a retryable 5xx/409/429. Trust only our authored error, never an upstream code.
	if apiErr.GetErrorCode() == types.ErrorCodeVODMusicResultUnknown && apiErr.IsUserFacingMessage() && types.IsSkipRetryError(apiErr) {
		apiErr.StatusCode = http.StatusUnprocessableEntity
		if c != nil {
			c.Header("x-should-retry", "false")
		}
	}
	var reference *ImageReferenceUploadError
	if c != nil && errors.As(apiErr, &reference) && apiErr.IsUserFacingMessage() && !c.GetBool(ImageResultUnknownKey) {
		apiErr.SetMessage(i18n.T(c, "relay.image_reference_upload_failed"))
		apiErr.Metadata, _ = common.Marshal(map[string]string{"submission_state": "not_submitted"})
		if wire, ok := apiErr.RelayError.(types.OpenAIError); ok {
			wire.Metadata = apiErr.Metadata
			apiErr.RelayError = wire
		}
		c.Header("X-Image-Submission-State", "not_submitted")
	}
	if apiErr.IsUserFacingMessage() && (strings.HasPrefix(string(apiErr.GetErrorCode()), "vod_image_") || apiErr.GetErrorCode() == types.ErrorCode("content_policy_violation")) {
		key := "relay." + string(apiErr.GetErrorCode())
		if apiErr.GetErrorCode() == types.ErrorCode("content_policy_violation") {
			key = "relay.vod_image_moderation"
		}
		if message := i18n.TForSite(c, key); message != key {
			message += imageDiagnosticSuffix(c, apiErr.Error())
			apiErr.SetMessage(message)
		}
	}
	requestId := ""
	if c != nil {
		requestId = c.GetString(common.RequestIdKey)
	}
	// The gateway owns image retries. Stop SDK retry multiplication after the
	// gateway has either exhausted safe attempts or encountered an unsafe one.
	if c != nil && c.GetInt("image_attempt_count") > 0 {
		c.Header("x-should-retry", "false")
	}
	if c != nil && c.GetBool(ImageResultUnknownKey) {
		c.Header("X-Image-Submission-State", "")
		apiErr.Metadata = nil
		if wire, ok := apiErr.RelayError.(types.OpenAIError); ok {
			wire.Metadata = nil
			apiErr.RelayError = wire
		}
		message := i18n.T(c, "relay.image_result_unknown")
		if apiErr.IsUserFacingMessage() && strings.HasPrefix(string(apiErr.GetErrorCode()), "vod_image_") {
			message = apiErr.Error()
		}
		identity := GetSyncImageUpstreamIdentity(c)
		if identity.TaskID != "" && !strings.Contains(message, imageDiagnosticReference(c, "upstream_task_id", identity.TaskID)) {
			message += " " + imageDiagnosticReference(c, "upstream_task_id", identity.TaskID)
		}
		if identity.RequestID != "" && !strings.Contains(message, imageDiagnosticReference(c, "upstream_request_id", identity.RequestID)) {
			message += " " + imageDiagnosticReference(c, "upstream_request_id", identity.RequestID)
		}
		apiErr.Redact(message, types.ErrorCode("image_result_unknown"))
		apiErr.StatusCode = http.StatusConflict
		if c.GetHeader("Idempotency-Key") == "" && c.GetHeader("x-idempotency-key") == "" {
			// Even if an intermediary drops the retry header, standard SDKs
			// must not automatically repeat an unprotected paid generation.
			apiErr.StatusCode = http.StatusUnprocessableEntity
		}
		c.Header("x-should-retry", "false")
	} else if imageReason != "" {
		// Retry and presentation share the classification from the actual response,
		// before channel status mapping or end-of-loop message sanitization.
		if imageReason == types.ImageRejectionModelUnavailable {
			apiErr.Redact(i18n.T(c, "relay.image_model_unavailable"), types.ErrorCode("image_model_unavailable"))
		} else if imageReason == "review_required" {
			apiErr.Redact(i18n.T(c, "relay.image_review_required"), types.ErrorCode("image_review_required"))
			apiErr.StatusCode = http.StatusUnprocessableEntity
		} else {
			apiErr.Redact(i18n.T(c, "relay.image_capacity_unavailable"), types.ErrorCodeUpstreamCrowded)
		}
	} else if isThinkingDisabledRejection(apiErr) {
		apiErr.Redact(i18n.T(c, i18n.MsgRelayThinkingDisableUnsupported), types.ErrorCodeThinkingDisableUnsupported)
	} else if message, ok := upstreamMediaValidationCopy(c, apiErr); ok {
		// The caller can fix this by changing the source media, so the status
		// and code stay as the upstream sent them; only the copy is ours.
		apiErr.SetMessage(message)
	} else if msg, normCode, _, ok := canonicalErrorPresentation(c, apiErr); ok {
		apiErr.SetMessage(msg)
		existingCode := string(apiErr.GetErrorCode())
		if normCode != "" && (apiErr.GetErrorCode() == types.ErrorCodeBadResponseStatusCode ||
			apiErr.GetErrorCode() == types.ErrorCodeBadResponse ||
			apiErr.GetErrorCode() == "internal_server_error" ||
			apiErr.GetErrorCode() == "unknown_error" ||
			isBareHTTPStatusString(existingCode)) {
			apiErr.SetErrorCode(types.ErrorCode(normCode))
		}
	} else if !isUserActionableRelayError(apiErr) {
		raw := apiErr.MaskSensitiveRawErrorWithStatusCode()
		message, code, status := neutralUpstreamPresentation(c, apiErr)
		if keepCodeAndStatus {
			code = apiErr.GetErrorCode()
			status = apiErr.StatusCode
			if code == types.ErrorCode("server_is_overloaded") {
				code = types.ErrorCodeUpstreamCrowded
				message = i18n.TForSite(c, i18n.MsgRelayUpstreamCrowded)
			}
		}
		if logRedaction && c != nil && c.Request != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("relay error redacted for end user as %s: %s", code, raw))
		}
		message = openAIServiceFailurePresentation(c, apiErr, message)
		apiErr.Redact(message, code)
		apiErr.StatusCode = status
	} else if apiErr.Error() == CrowdedChannelUserMessage {
		// The retry loop already collapsed this into the crowded message using
		// the zh-CN constant; re-express it in the site language.
		apiErr.Redact(openAIServiceFailurePresentation(c, apiErr, i18n.TForSite(c, i18n.MsgRelayUpstreamCrowded)), types.ErrorCodeUpstreamCrowded)
	} else if apiErr.GetErrorCode() == types.ErrorCodeResponsesEncryptedContextMismatch {
		// Built without a request context; localize the fixed copy here.
		apiErr.SetMessage(i18n.T(c, i18n.MsgRelayEncryptedContextReset))
	} else if apiErr.Error() == UpstreamPolicyUserMessage {
		apiErr.SetMessage(i18n.TForSite(c, i18n.MsgRelayPolicyViolation))
	} else if apiErr.Error() == CyberPolicyUserMessage {
		apiErr.SetMessage(i18n.TForSite(c, i18n.MsgRelayCyberPolicyViolation))
	}
	if !apiErr.IsUserFacingMessage() {
		if cleaned := relaycommon.StripUpstreamRequestID(apiErr.Error()); cleaned != "" && cleaned != apiErr.Error() {
			apiErr.SetMessage(cleaned)
		}
	}
	if requestId != "" {
		apiErr.SetMessage(MessageWithRequestIDForSite(c, apiErr.Error(), requestId))
	}
}

func isUserActionableRelayError(apiErr *types.NewAPIError) bool {
	if apiErr.IsUserFacingMessage() {
		return true
	}
	code := apiErr.GetErrorCode()
	switch apiErr.GetErrorType() {
	case types.ErrorTypeOpenAIError, types.ErrorTypeClaudeError, types.ErrorTypeGeminiError, types.ErrorTypeUpstreamError:
		// Shaped like an upstream response body. The code is chosen by the
		// upstream (OpenAI returns model_not_found for project-level 403s,
		// for example), so it must not be trusted against our whitelist.
		if IsUpstreamCrowdedRelayError(apiErr) {
			return false
		}
		if _, crowded := crowdedUpstreamStatuses[apiErr.StatusCode]; crowded {
			return false
		}
		if looksLikeUpstreamBodyDump(apiErr.Error()) {
			return false
		}
		_, passthrough := upstreamRequestErrorPassthroughStatuses[apiErr.StatusCode]
		return passthrough
	default:
		// Constructed by our own code via NewError / NewErrorWithStatusCode.
		if _, ok := userActionableErrorCodes[code]; ok {
			return true
		}
		// Local 402 video_reservation_failed carries our own balance-shortfall
		// message ("insufficient balance for this video request") and structured
		// VideoReservationDetails for desktop clients and managed-media projection;
		// it must not be caught by the upstream "insufficient balance" crowding mask.
		// Non-402 video_reservation_failed (e.g. 503 storage/DB errors) stays redacted.
		if code == types.ErrorCodeVideoReservationFailed && apiErr.StatusCode == http.StatusPaymentRequired {
			return true
		}
		if IsUpstreamCrowdedRelayError(apiErr) {
			return false
		}
		if _, crowded := crowdedUpstreamStatuses[apiErr.StatusCode]; crowded {
			return false
		}
		if looksLikeUpstreamBodyDump(apiErr.Error()) {
			return false
		}
		// Unknown local code: keep 4xx (mostly request validation), hide
		// 5xx internals and channel failures.
		return apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 &&
			!types.IsChannelError(apiErr) &&
			!isInternalFailureCode(code)
	}
}

func isInternalFailureCode(code types.ErrorCode) bool {
	switch code {
	case types.ErrorCodeJsonMarshalFailed,
		types.ErrorCodeDoRequestFailed,
		types.ErrorCodeConvertRequestFailed,
		types.ErrorCodeReadResponseBodyFailed,
		types.ErrorCodeBadResponseStatusCode,
		types.ErrorCodeBadResponse,
		types.ErrorCodeBadResponseBody,
		types.ErrorCodeEmptyResponse,
		types.ErrorCodeAwsInvokeError,
		types.ErrorCodeQueryDataError,
		types.ErrorCodeUpdateDataError,
		types.ErrorCodePreConsumeTokenQuotaFailed:
		return true
	}
	return false
}

// looksLikeUpstreamBodyDump catches RelayErrorHandler's "bad response status
// code N, body: {...}" shape, which is a debugging string, not a user message.
func looksLikeUpstreamBodyDump(message string) bool {
	lower := strings.ToLower(message)
	return strings.HasPrefix(lower, "bad response status code") ||
		strings.Contains(lower, ", body: ")
}

func neutralUpstreamPresentation(c *gin.Context, apiErr *types.NewAPIError) (message string, code types.ErrorCode, status int) {
	if apiErr.GetErrorType() == types.ErrorTypeNewAPIError && apiErr.GetErrorCode() == types.ErrorCodePreConsumeTokenQuotaFailed {
		return i18n.TForSite(c, i18n.MsgRelayUpstreamFailed), types.ErrorCodeUpstreamError, http.StatusInternalServerError
	}
	status = apiErr.StatusCode
	_, crowdedStatus := crowdedUpstreamStatuses[status]
	if IsUpstreamCrowdedRelayError(apiErr) {
		if !crowdedStatus && status < 500 {
			// Text-matched crowding (upstream quota exhausted, usage limit)
			// often arrives as a 4xx; report it as a retryable 429 so SDKs
			// back off instead of treating it as a caller mistake.
			status = http.StatusTooManyRequests
		}
		return i18n.TForSite(c, i18n.MsgRelayUpstreamCrowded), types.ErrorCodeUpstreamCrowded, status
	}
	if crowdedStatus {
		return i18n.TForSite(c, i18n.MsgRelayUpstreamCrowded), types.ErrorCodeUpstreamCrowded, status
	}
	if _, credential := upstreamCredentialStatuses[status]; credential {
		return i18n.TForSite(c, i18n.MsgRelayUpstreamUnavailable), types.ErrorCodeUpstreamUnavailable, http.StatusBadGateway
	}
	if status >= 400 && status < 500 {
		return i18n.TForSite(c, i18n.MsgRelayUpstreamRejected), types.ErrorCodeUpstreamRejected, status
	}
	if status < 400 {
		status = http.StatusBadGateway
	}
	return i18n.TForSite(c, i18n.MsgRelayUpstreamFailed), types.ErrorCodeUpstreamError, status
}

// Attribute failures only when both the provider and cause are known. A bare
// 502, compatible API, or account quota failure keeps the neutral presentation.
// This is a terminal error response; retries have finished, so do not promise
// an ongoing channel switch.
func IsServerOverloadedRelayError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(fmt.Sprint(err.GetErrorCode())))
	if code == "server_is_overloaded" || code == "overloaded_error" {
		return true
	}
	raw := strings.ToLower(strings.TrimSpace(err.RawError()))
	return strings.Contains(raw, "servers are currently overloaded") ||
		strings.Contains(raw, "server is currently overloaded") ||
		strings.Contains(raw, "server overloaded") ||
		strings.Contains(raw, "upstream overloaded")
}

func openAIServiceFailurePresentation(c *gin.Context, apiErr *types.NewAPIError, fallback string) string {
	if c == nil || apiErr == nil {
		return fallback
	}
	switch common.GetContextKeyInt(c, constant.ContextKeyChannelType) {
	case constant.ChannelTypeOpenAI:
		baseURL := common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl)
		endpoint, err := url.Parse(baseURL)
		if err != nil || endpoint.Scheme != "https" || !strings.EqualFold(endpoint.Hostname(), "api.openai.com") {
			return fallback
		}
	default:
		return fallback
	}
	if IsServerOverloadedRelayError(apiErr) {
		return i18n.TForSite(c, i18n.MsgRelayOpenAIUnstable)
	}
	// Match the provider's generic server-error template even when a proxy
	// wraps it as status_code=502 or removes the help-center hostname. Do not
	// interpret client validation errors or arbitrary server_error text as it.
	raw := strings.ToLower(apiErr.RawError())
	if apiErr.StatusCode >= 500 && apiErr.StatusCode < 600 &&
		(strings.Contains(raw, "an error occurred while processing your request") ||
			strings.Contains(raw, "the server had an error while processing your request")) {
		return i18n.TForSite(c, i18n.MsgRelayOpenAIUnstable)
	}
	return fallback
}

func isBareHTTPStatusString(s string) bool {
	trimmed := strings.TrimSpace(s)
	return len(trimmed) == 3 && trimmed[0] >= '1' && trimmed[0] <= '5' && trimmed[1] >= '0' && trimmed[1] <= '9' && trimmed[2] >= '0' && trimmed[2] <= '9'
}
