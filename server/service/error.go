package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

func MidjourneyErrorWrapper(code int, desc string) *dto.MidjourneyResponse {
	return &dto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *dto.MidjourneyResponseWithStatusCode {
	return &dto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(fmt.Sprintf("error: %s", text))
			text = "请求上游地址失败"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)
	var errResponse dto.GeneralErrorResponse
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, string(responseBody))
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, string(responseBody))
	}

	err = common.Unmarshal(responseBody, &errResponse)
	canonical := relaycommon.ClassifyCanonicalError(relaycommon.CanonicalClassifyInput{
		HTTPStatus:         resp.StatusCode,
		RawMessage:         string(responseBody),
		InFlightDispatched: resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout,
	})
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, fmt.Sprintf("bad response status code %d, body: %s", resp.StatusCode, string(responseBody)))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		}
		newApiErr.SetCanonicalError(canonical)
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			var retryPolicy struct {
				SafeToRetry *bool `json:"safe_to_retry"`
			}
			if common.Unmarshal(errResponse.Error, &retryPolicy) == nil && retryPolicy.SafeToRetry != nil {
				newApiErr.Metadata = errResponse.Error
			}
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			newApiErr.SetCanonicalError(canonical)
			sanitizeRelayErrorMessage(ctx, newApiErr)
			return
		}
	}
	newApiErr = types.NewOpenAIError(errors.New(errResponse.ToMessage()), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	newApiErr.SetCanonicalError(canonical)
	sanitizeRelayErrorMessage(ctx, newApiErr)
	return
}

const CrowdedChannelUserMessage = "渠道拥挤，本次请求未能完成，请稍后重试。如持续出现，请联系支持并提供请求 ID。"

var upstreamCrowdedMessagePatterns = []string{
	// 网关/传输异常：这类多数来自外部 Plus / ClaudeVIP 等渠道，终端用户
	// 只需要知道当前渠道拥挤；原始 502/524/do request failed 留在 RawError。
	"bad response status code 502",
	"bad response status code 524",
	"status_code=502",
	"status_code=524",
	"upstream request failed",
	"do request failed",
	// 中文：new-api 系列上游"预扣费"语义错误，泄漏内部金额
	"预扣费额度失败",
	"用户剩余额度",
	"需要预扣费额度",
	"用户分组剩余额度",
	// userQuota <= 0 走的另一条分支（service/billing_session.go:
	// "用户额度不足, 剩余额度: %s"）。和"用户剩余额度"是两条独立 case，
	// 不能只匹一条——上游账户欠费时返回的就是这条文案。
	"用户额度不足",
	// 英文：ChatGPT Plus / OpenAI 类"使用上限"，原文常带 plan_type / resets_at
	// 等内部用户态信息，对终端用户无意义而且暴露上游订阅层级
	"usage_limit_reached",
	"usage limit has been reached",
	"plan_type", // 出现在上游 JSON body 里就够看出是订阅层级泄漏
	"resets_at",
	// 通用速率/配额限制：上游说"忙不过来"，对我方用户体感就是"拥挤"
	"rate limit reached",
	"rate limit exceeded",
	"rate_limit_exceeded",
	"ratelimitexceeded",
	"quota_exceeded",
	"insufficient_quota",
	// 外部账号/订阅余额：对我方终端用户不是他的账户余额问题。
	"insufficient account balance",
	"account balance is insufficient",
	"insufficientbalance",
	"insufficient balance",
	// Anthropic 直连账号欠费时返回的是 400 invalid_request_error，文案里带
	// "credit balance is too low"，同样是渠道方的问题而不是我方用户的。
	"credit balance is too low",
	"billing_hard_limit_reached",
	"exceeded your current quota",
}

func IsResponsesEncryptedContextMismatchMessage(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "invalid_encrypted_content") ||
		strings.Contains(lower, "invalid signature in thinking block") ||
		strings.Contains(lower, "cannot resolve the encrypted conversation group") ||
		strings.Contains(lower, "session group is ambiguous; start a new conversation") {
		return true
	}
	if !strings.Contains(lower, "encrypted content") {
		return false
	}
	return strings.Contains(lower, "could not be verified") ||
		strings.Contains(lower, "could not be decrypted") ||
		strings.Contains(lower, "could not be decrypted or parsed")
}

func NewResponsesEncryptedContextMismatchError(rawMessage string, statusCode int) *types.NewAPIError {
	statusCode = ResponsesEncryptedContextMismatchStatusCode(statusCode)
	metadata, _ := common.Marshal(map[string]any{
		"recoverable":                     true,
		"fresh_session_required":          true,
		"retry_without_encrypted_context": true,
		"recovery_action":                 "fork_fresh_session",
	})
	apiErr := types.NewOpenAIError(
		errors.New(i18n.Translate("zh-CN", i18n.MsgRelayEncryptedContextReset)),
		types.ErrorCodeResponsesEncryptedContextMismatch,
		statusCode,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithMetadata(metadata),
		types.ErrOptionWithUserFacingMessage(),
	)
	if rawMessage != "" {
		apiErr.OriginalErr = errors.New(rawMessage)
	}
	if openAIError, ok := apiErr.RelayError.(types.OpenAIError); ok {
		openAIError.Metadata = metadata
		apiErr.RelayError = openAIError
	}
	return apiErr
}

func NormalizeResponsesEncryptedContextMismatch(ctx context.Context, newApiErr *types.NewAPIError) *types.NewAPIError {
	if newApiErr == nil {
		return nil
	}
	raw := newApiErr.RawError()
	if raw == "" {
		raw = newApiErr.Error()
	}
	code := strings.ToUpper(strings.TrimSpace(string(newApiErr.GetErrorCode())))
	if code != "SESSION_GROUP_UNKNOWN" && code != "SESSION_GROUP_AMBIGUOUS" && !IsResponsesEncryptedContextMismatchMessage(raw) {
		return newApiErr
	}
	logger.LogError(ctx, fmt.Sprintf("responses encrypted context mismatch: %s", raw))
	return NewResponsesEncryptedContextMismatchError(raw, newApiErr.StatusCode)
}

func hasUpstreamCrowdedSignal(raw string) bool {
	lower := strings.ToLower(raw)
	for _, p := range upstreamCrowdedMessagePatterns {
		if strings.Contains(lower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

func IsUpstreamCrowdedRelayError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if IsTransportLayerError(err) {
		return true
	}
	raw := err.RawError()
	if raw == "" {
		raw = err.Error()
	}
	return hasUpstreamCrowdedSignal(raw)
}

// sanitizeRelayErrorMessage 在把上游错误返回给最终用户之前过一次：当上游
// 是另一个 new-api 兄弟实例、且错误文案泄漏了"上游用户的内部余额数字 / 上游
// 内部 quota 状态"时，用一个中性提示替换。
//
// 触发场景示例（来自 service/billing_session.go: "预扣费额度失败, 用户剩余额度
// $0.000218, 需要预扣费额度: $0.091714"）：
// 我们的 BeefAPI 用户在我方还有大量余额，但我方 forward 到的某个上游渠道的
// "用户" 余额已耗尽——上游返回这条带美元数字 + request_id 的错误，原样转发
// 给我方终端用户会让用户莫名其妙（"我账户明明还有钱"）并暴露上游的内部 user
// state。这里只把面向用户的 message 替换；原文经 logger.LogError 仍会留底，
// 管理员可以查到具体是哪条渠道在缺额度。
//
// 该 sanitize **只**改 user-facing message，不影响：
//   - newApiErr.StatusCode (依然 4xx，触发上层重试 / channel auto-disable)
//   - errorCode / errorType (ShouldDisableChannel 仍可正常工作)
//   - logger 输出（原文已在 logger.LogError 里）
//
// 配合 AutomaticDisableKeywords 默认值更新（"预扣费额度失败" / "用户剩余额度"
// 已加入），命中此 sanitize 路径的渠道下次会被 auto-disable，避免持续踩坑。
func sanitizeRelayErrorMessage(ctx context.Context, newApiErr *types.NewAPIError) {
	if newApiErr == nil || newApiErr.Err == nil {
		return
	}
	raw := newApiErr.Err.Error()
	if raw == "" {
		return
	}
	if hasUpstreamCrowdedSignal(raw) {
		logger.LogError(ctx, fmt.Sprintf("upstream quota/limit error sanitized for end user: %s", raw))
		newApiErr.SetMessage(CrowdedChannelUserMessage)
		return
	}
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *dto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

func TaskErrorWrapper(err error, code string, statusCode int) *dto.TaskError {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(fmt.Sprintf("error: %s", text))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text)
	}
	//避免暴露内部错误
	taskError := &dto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError converts a gateway NewAPIError (e.g., billing or channel selection) into a TaskError.
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *dto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &dto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    apiErr.Error(),
		StatusCode: apiErr.StatusCode,
		Error:      apiErr.Err,
		// Errors we construct ourselves (insufficient quota, billing session
		// failures) are the caller's to act on. Without this flag the task
		// loop treated a 402 quota error as a channel failure: it was logged
		// against the channel, retried on every channel, and then redacted
		// to a 502 upstream_unavailable that told the user nothing.
		LocalError: apiErr.GetErrorType() == types.ErrorTypeNewAPIError,
		UserFacing: apiErr.IsUserFacingMessage(),
	}
}
