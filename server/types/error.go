package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type OpenAIError struct {
	Message  string          `json:"message"`
	Type     string          `json:"type"`
	Param    string          `json:"param"`
	Code     any             `json:"code"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// InvalidParameterError carries a caller-fixable parameter validation failure
// together with the exact request field name so HTTP handlers can return a
// structured 400 invalid_request_error / invalid_parameter response instead of
// a generic pricing or conversion error.
type InvalidParameterError struct {
	Param   string
	Message string
}

func (e *InvalidParameterError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func NewInvalidParameterError(param, message string) error {
	return &InvalidParameterError{
		Param:   strings.TrimSpace(param),
		Message: strings.TrimSpace(message),
	}
}

func NewInvalidParameterAPIError(err error) *NewAPIError {
	var paramErr *InvalidParameterError
	if !errors.As(err, &paramErr) || paramErr == nil {
		return nil
	}
	return WithOpenAIError(OpenAIError{
		Message: paramErr.Message,
		Type:    "invalid_request_error",
		Param:   paramErr.Param,
		Code:    string(ErrorCodeInvalidParameter),
	}, http.StatusBadRequest, ErrOptionWithSkipRetry(), ErrOptionWithUserFacingMessage())
}

type ClaudeError struct {
	Type    string `json:"type,omitempty"`
	Message string `json:"message,omitempty"`
}

type ErrorType string

const (
	ErrorTypeNewAPIError     ErrorType = "new_api_error"
	ErrorTypeOpenAIError     ErrorType = "openai_error"
	ErrorTypeClaudeError     ErrorType = "claude_error"
	ErrorTypeMidjourneyError ErrorType = "midjourney_error"
	ErrorTypeGeminiError     ErrorType = "gemini_error"
	ErrorTypeRerankError     ErrorType = "rerank_error"
	ErrorTypeUpstreamError   ErrorType = "upstream_error"
)

type ErrorCode string

const (
	ErrorCodeInvalidRequest         ErrorCode = "invalid_request"
	ErrorCodeInvalidParameter       ErrorCode = "invalid_parameter"
	ErrorCodeSensitiveWordsDetected ErrorCode = "sensitive_words_detected"
	ErrorCodeViolationFeeGrokCSAM   ErrorCode = "violation_fee.grok.csam"

	// new api error
	ErrorCodeCountTokenFailed  ErrorCode = "count_token_failed"
	ErrorCodeModelPriceError   ErrorCode = "model_price_error"
	ErrorCodeInvalidApiType    ErrorCode = "invalid_api_type"
	ErrorCodeJsonMarshalFailed ErrorCode = "json_marshal_failed"
	ErrorCodeDoRequestFailed   ErrorCode = "do_request_failed"
	ErrorCodeGetChannelFailed  ErrorCode = "get_channel_failed"
	// ErrorCodeNoAvailableChannel: the group has no channel that can serve
	// the model (or required capability). Unlike get_channel_failed, the
	// message carries no internal detail and is shown to the caller as-is.
	ErrorCodeNoAvailableChannel ErrorCode = "no_available_channel"
	ErrorCodeGenRelayInfoFailed ErrorCode = "gen_relay_info_failed"

	// channel error
	ErrorCodeChannelNoAvailableKey        ErrorCode = "channel:no_available_key"
	ErrorCodeChannelParamOverrideInvalid  ErrorCode = "channel:param_override_invalid"
	ErrorCodeChannelHeaderOverrideInvalid ErrorCode = "channel:header_override_invalid"
	ErrorCodeChannelModelMappedError      ErrorCode = "channel:model_mapped_error"
	ErrorCodeChannelAwsClientError        ErrorCode = "channel:aws_client_error"
	ErrorCodeChannelInvalidKey            ErrorCode = "channel:invalid_key"
	ErrorCodeChannelResponseTimeExceeded  ErrorCode = "channel:response_time_exceeded"

	// client request error
	ErrorCodeReadRequestBodyFailed ErrorCode = "read_request_body_failed"
	ErrorCodeConvertRequestFailed  ErrorCode = "convert_request_failed"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"
	// ErrorCodeKeySiteMismatch: the API key is scoped to the other BeefAPI site
	// (domestic vs global). The message tells the caller which API base to use.
	ErrorCodeKeySiteMismatch ErrorCode = "key_site_mismatch"

	// request error
	ErrorCodeBadRequestBody ErrorCode = "bad_request_body"
	// ErrorCodeContextMediaLimitExceeded tells clients to start a fresh conversation
	// instead of retrying an image-heavy history that cannot be processed safely.
	ErrorCodeContextMediaLimitExceeded ErrorCode = "context_media_limit_exceeded"
	// ErrorCodeMediaRequestCapacityExceeded is a transient process-wide media budget rejection.
	ErrorCodeMediaRequestCapacityExceeded ErrorCode = "media_request_capacity_exceeded"

	// response error
	ErrorCodeReadResponseBodyFailed            ErrorCode = "read_response_body_failed"
	ErrorCodeBadResponseStatusCode             ErrorCode = "bad_response_status_code"
	ErrorCodeBadResponse                       ErrorCode = "bad_response"
	ErrorCodeBadResponseBody                   ErrorCode = "bad_response_body"
	ErrorCodeEmptyResponse                     ErrorCode = "empty_response"
	ErrorCodeAwsInvokeError                    ErrorCode = "aws_invoke_error"
	ErrorCodeModelNotFound                     ErrorCode = "model_not_found"
	ErrorCodePromptBlocked                     ErrorCode = "prompt_blocked"
	ErrorCodeResponsesEncryptedContextMismatch ErrorCode = "responses_encrypted_context_mismatch"

	// sql error
	ErrorCodeQueryDataError  ErrorCode = "query_data_error"
	ErrorCodeUpdateDataError ErrorCode = "update_data_error"

	// quota error
	ErrorCodeInsufficientUserQuota      ErrorCode = "insufficient_user_quota"
	ErrorCodePreConsumeTokenQuotaFailed ErrorCode = "pre_consume_token_quota_failed"
	ErrorCodeVideoReservationFailed     ErrorCode = "video_reservation_failed"

	// Stable codes presented to end users in place of raw upstream / internal
	// failures. The original error is only kept in server logs.
	ErrorCodeThinkingDisableUnsupported ErrorCode = "thinking_disable_unsupported"
	ErrorCodeUpstreamCrowded            ErrorCode = "upstream_crowded"
	ErrorCodeUpstreamUnavailable        ErrorCode = "upstream_unavailable"
	ErrorCodeUpstreamRejected           ErrorCode = "upstream_rejected"
	ErrorCodeUpstreamError              ErrorCode = "upstream_error"
	ErrorCodeVODMusicResultUnknown      ErrorCode = "vod_music_result_unknown"
)

type NewAPIError struct {
	Err error
	// OriginalErr 保留 SetMessage / sanitize 之前的原始 Err，让内部判定（比如
	// service.ShouldDisableChannel 的关键词匹配）能看到上游真实文案而不被
	// user-facing sanitize 替换后的中性文案干扰。从未 sanitize 时为 nil。
	OriginalErr    error
	RelayError     any
	skipRetry      bool
	recordErrorLog *bool
	// userFacingMessage marks an error whose message was written by BeefAPI
	// for the end user and must be shown verbatim even though it is shaped
	// like an upstream (OpenAI / Claude) error. Upstream-parsed errors never
	// set this, so the presenter cannot be tricked by an upstream `code`.
	userFacingMessage bool
	errorType         ErrorType
	errorCode         ErrorCode
	StatusCode        int
	Metadata          json.RawMessage
	canonical         *CanonicalError
}

func (e *NewAPIError) CanonicalError() *CanonicalError {
	if e == nil {
		return nil
	}
	if e.canonical != nil {
		return e.canonical
	}
	for _, wrapped := range []error{e.Err, e.OriginalErr} {
		var inner *NewAPIError
		if wrapped != nil && errors.As(wrapped, &inner) && inner != e {
			if c := inner.CanonicalError(); c != nil {
				return c
			}
		}
	}
	return nil
}

func (e *NewAPIError) SetCanonicalError(c *CanonicalError) {
	if e == nil {
		return
	}
	e.canonical = c
}

// IsUserFacingMessage reports whether the message was authored by BeefAPI
// for the caller (see ErrOptionWithUserFacingMessage).
func (e *NewAPIError) IsUserFacingMessage() bool {
	return e != nil && e.userFacingMessage
}

// RawError 返回最原始（未 sanitize）的错误信息字符串，主要给 ShouldDisableChannel
// 之类需要看上游真实关键词的内部判定使用。如果从未被 sanitize，返回 e.Error()。
func (e *NewAPIError) RawError() string {
	if e == nil {
		return ""
	}
	if e.OriginalErr != nil {
		return e.OriginalErr.Error()
	}
	return e.Error()
}

// Unwrap enables errors.Is / errors.As to work with NewAPIError by exposing the underlying error.
func (e *NewAPIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *NewAPIError) GetErrorCode() ErrorCode {
	if e == nil {
		return ""
	}
	return e.errorCode
}

func (e *NewAPIError) SetErrorCode(code ErrorCode) {
	if e == nil {
		return
	}
	e.errorCode = code
	if v, ok := e.RelayError.(OpenAIError); ok {
		v.Code = code
		e.RelayError = v
	}
}

func (e *NewAPIError) GetErrorType() ErrorType {
	if e == nil {
		return ""
	}
	return e.errorType
}

func (e *NewAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		// fallback message when underlying error is missing
		return string(e.errorCode)
	}
	return e.Err.Error()
}

func (e *NewAPIError) ErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := e.Error()
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

func (e *NewAPIError) MaskSensitiveError() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.errorCode)
	}
	errStr := e.Err.Error()
	if e.errorCode == ErrorCodeCountTokenFailed {
		return errStr
	}
	return common.MaskSensitiveInfo(errStr)
}

func (e *NewAPIError) MaskSensitiveErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := e.MaskSensitiveError()
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

func (e *NewAPIError) MaskSensitiveRawErrorWithStatusCode() string {
	if e == nil {
		return ""
	}
	msg := common.MaskSensitiveInfo(e.RawError())
	if e.errorCode == ErrorCodeCountTokenFailed {
		msg = e.RawError()
	}
	if e.StatusCode == 0 {
		return msg
	}
	if msg == "" {
		return fmt.Sprintf("status_code=%d", e.StatusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", e.StatusCode, msg)
}

// SetMessage 把面向终端用户的错误文案替换成 message。
//
// 关键：除了更新 e.Err，还要把 e.RelayError 里的 Message 一起改——因为
// ToOpenAIError() / ToClaudeError() 在 errorType 是 OpenAIError / ClaudeError
// 时会直接读 RelayError 字段（type assertion 拿到 struct 后 result := v），
// 那条路径并不经过 e.Err；如果只改 Err 不改 RelayError，最终给用户的 JSON
// 里 message 仍是原文，sanitize 等于 no-op。
//
// 同时把第一次替换前的原 Err 存进 OriginalErr，让 service.ShouldDisableChannel
// 这类内部判定能拿到上游真实文案做关键词匹配。
func (e *NewAPIError) SetMessage(message string) {
	if e.OriginalErr == nil && e.Err != nil {
		e.OriginalErr = e.Err
	}
	e.Err = errors.New(message)
	switch v := e.RelayError.(type) {
	case OpenAIError:
		v.Message = message
		e.RelayError = v
	case ClaudeError:
		v.Message = message
		e.RelayError = v
	}
}

// Clone returns a shallow copy so callers can preview a presentation without
// mutating the error that retry / channel-health logic still depends on.
func (e *NewAPIError) Clone() *NewAPIError {
	if e == nil {
		return nil
	}
	copied := *e
	copied.canonical = e.canonical.Clone()
	return &copied
}

// Redact replaces everything the end user will see (message, type and code)
// with a neutral, BeefAPI-owned contract while keeping StatusCode and Metadata.
// The raw upstream error stays reachable through RawError() for logs and for
// channel health decisions. Use this when the original error came from an
// upstream provider or an internal failure that the caller cannot act on.
func (e *NewAPIError) Redact(message string, code ErrorCode) {
	if e == nil {
		return
	}
	if e.OriginalErr == nil && e.Err != nil {
		e.OriginalErr = e.Err
	}
	e.Err = errors.New(message)
	e.errorType = ErrorTypeUpstreamError
	e.errorCode = code
	e.RelayError = nil
}

func (e *NewAPIError) ToOpenAIError() OpenAIError {
	var result OpenAIError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = openAIError
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = OpenAIError{
				Message: e.Error(),
				Type:    claudeError.Type,
				Param:   "",
				Code:    e.errorCode,
			}
		}
	default:
		result = OpenAIError{
			Message: e.Error(),
			Type:    string(e.errorType),
			Param:   "",
			Code:    e.errorCode,
		}
	}
	if e.errorCode != ErrorCodeCountTokenFailed {
		result.Message = common.MaskSensitiveInfo(result.Message)
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	return result
}

func (e *NewAPIError) ToClaudeError() ClaudeError {
	var result ClaudeError
	switch e.errorType {
	case ErrorTypeOpenAIError:
		if openAIError, ok := e.RelayError.(OpenAIError); ok {
			result = ClaudeError{
				Message: e.Error(),
				Type:    fmt.Sprintf("%v", openAIError.Code),
			}
		}
	case ErrorTypeClaudeError:
		if claudeError, ok := e.RelayError.(ClaudeError); ok {
			result = claudeError
		}
	default:
		result = ClaudeError{
			Message: e.Error(),
			Type:    string(e.errorType),
		}
		// Anthropic-format errors only have `type`; surface our stable code
		// there (insufficient_user_quota, key_site_mismatch, upstream_crowded…)
		// so Claude-SDK callers can branch on it like OpenAI-SDK callers do.
		if e.errorCode != "" {
			result.Type = string(e.errorCode)
		}
	}
	if e.errorCode != ErrorCodeCountTokenFailed {
		result.Message = common.MaskSensitiveInfo(result.Message)
	}
	if result.Message == "" {
		result.Message = string(e.errorType)
	}
	return result
}

type NewAPIErrorOptions func(*NewAPIError)

func NewError(err error, errorCode ErrorCode, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	e := &NewAPIError{
		Err:        err,
		RelayError: nil,
		errorType:  ErrorTypeNewAPIError,
		StatusCode: http.StatusInternalServerError,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func NewOpenAIError(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	var newErr *NewAPIError
	// 保留深层传递的 new err
	if errors.As(err, &newErr) {
		if newErr.RelayError == nil {
			openaiError := OpenAIError{
				Message: newErr.Error(),
				Type:    string(errorCode),
				Code:    errorCode,
			}
			newErr.RelayError = openaiError
		}
		for _, op := range ops {
			op(newErr)
		}
		return newErr
	}
	openaiError := OpenAIError{
		Message: err.Error(),
		Type:    string(errorCode),
		Code:    errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func InitOpenAIError(errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	openaiError := OpenAIError{
		Type: string(errorCode),
		Code: errorCode,
	}
	return WithOpenAIError(openaiError, statusCode, ops...)
}

func NewErrorWithStatusCode(err error, errorCode ErrorCode, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	e := &NewAPIError{
		Err: err,
		RelayError: OpenAIError{
			Message: err.Error(),
			Type:    string(errorCode),
		},
		errorType:  ErrorTypeNewAPIError,
		StatusCode: statusCode,
		errorCode:  errorCode,
	}
	for _, op := range ops {
		op(e)
	}

	return e
}

func WithOpenAIError(openAIError OpenAIError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	code, ok := openAIError.Code.(string)
	if !ok {
		if openAIError.Code != nil {
			code = fmt.Sprintf("%v", openAIError.Code)
		} else {
			code = "unknown_error"
		}
	}
	if openAIError.Type == "" {
		openAIError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: openAIError,
		errorType:  ErrorTypeOpenAIError,
		StatusCode: statusCode,
		Err:        errors.New(openAIError.Message),
		errorCode:  ErrorCode(code),
	}
	// OpenRouter
	if len(openAIError.Metadata) > 0 {
		openAIError.Message = fmt.Sprintf("%s (%s)", openAIError.Message, openAIError.Metadata)
		e.Metadata = openAIError.Metadata
		e.RelayError = openAIError
		e.Err = errors.New(openAIError.Message)
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func WithClaudeError(claudeError ClaudeError, statusCode int, ops ...NewAPIErrorOptions) *NewAPIError {
	if claudeError.Type == "" {
		claudeError.Type = "upstream_error"
	}
	e := &NewAPIError{
		RelayError: claudeError,
		errorType:  ErrorTypeClaudeError,
		StatusCode: statusCode,
		Err:        errors.New(claudeError.Message),
		errorCode:  ErrorCode(claudeError.Type),
	}
	for _, op := range ops {
		op(e)
	}
	return e
}

func IsChannelError(err *NewAPIError) bool {
	if err == nil {
		return false
	}
	return strings.HasPrefix(string(err.errorCode), "channel:")
}

func IsSkipRetryError(err *NewAPIError) bool {
	if err == nil {
		return false
	}

	return err.skipRetry
}

func ErrOptionWithSkipRetry() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.skipRetry = true
	}
}

// ErrOptionWithUserFacingMessage declares that the message is BeefAPI's own
// wording for the caller and must survive upstream-error redaction. Only use
// it on errors whose text is fully controlled by our code.
func ErrOptionWithUserFacingMessage() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.userFacingMessage = true
	}
}

func ErrOptionWithNoRecordErrorLog() NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.recordErrorLog = common.GetPointer(false)
	}
}

func ErrOptionWithStatusCode(statusCode int) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.StatusCode = statusCode
	}
}

func ErrOptionWithMetadata(metadata json.RawMessage) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.Metadata = metadata
	}
}

func ErrOptionWithCanonical(c *CanonicalError) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		e.canonical = c
	}
}

// hiddenMessageError replaces the text of an error while keeping the original
// cause reachable through errors.Is / errors.As. RawError() and logs only see
// the replacement text, so the hidden message stays hidden.
type hiddenMessageError struct {
	message string
	cause   error
}

func (e *hiddenMessageError) Error() string { return e.message }

func (e *hiddenMessageError) Unwrap() error { return e.cause }

func ErrOptionWithHideErrMsg(replaceStr string) NewAPIErrorOptions {
	return func(e *NewAPIError) {
		if common.DebugEnabled {
			fmt.Printf("ErrOptionWithHideErrMsg: %s, origin error: %s", replaceStr, e.Err)
		}
		e.Err = &hiddenMessageError{message: replaceStr, cause: e.Err}
	}
}

func IsRecordErrorLog(e *NewAPIError) bool {
	if e == nil {
		return false
	}
	if e.recordErrorLog == nil {
		// default to true if not set
		return true
	}
	return *e.recordErrorLog
}
