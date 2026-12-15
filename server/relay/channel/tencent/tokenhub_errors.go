package tencent

import (
	"net/http"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

// tokenHubUpstreamError is the gateway envelope TokenHub returns when it rejects
// a request itself (bad key, unopened postpaid, transient backend failure).
// Several of its routes answer with HTTP 200 and this body instead of a 4xx/5xx,
// so it has to be checked before the payload shape — otherwise a transient
// gateway error is reported as "the provider returned no data", which is both
// wrong and impossible to act on.
type tokenHubUpstreamError struct {
	Code      string `json:"code"`
	Type      string `json:"type"`
	Message   string `json:"message"`
	MessageZH string `json:"message_zh"`
	RequestID string `json:"request_id"`
}

func (e *tokenHubUpstreamError) isSet() bool {
	return e != nil && (strings.TrimSpace(e.Code) != "" || strings.TrimSpace(e.Message) != "" ||
		strings.TrimSpace(e.MessageZH) != "")
}

// text renders the most useful message for an operator log while staying short
// enough for a client-visible error.
func (e *tokenHubUpstreamError) text() string {
	if e == nil {
		return ""
	}
	message := strings.TrimSpace(e.MessageZH)
	if message == "" {
		message = strings.TrimSpace(e.Message)
	}
	switch {
	case message != "" && strings.TrimSpace(e.Code) != "":
		return "TokenHub error " + strings.TrimSpace(e.Code) + ": " + message
	case message != "":
		return "TokenHub error: " + message
	case strings.TrimSpace(e.Code) != "":
		return "TokenHub error " + strings.TrimSpace(e.Code)
	default:
		return "TokenHub gateway error"
	}
}

func (e *tokenHubUpstreamError) businessPolicyAPIError(requestID string) (*types.NewAPIError, bool) {
	if e == nil {
		return nil, false
	}
	raw := strings.TrimSpace(e.Message + " " + e.MessageZH)
	if !relaycommon.IsTokenHubBusinessPolicyRejection(raw) {
		return nil, false
	}
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		reqID = strings.TrimSpace(e.RequestID)
	}
	canonical := relaycommon.ClassifyCanonicalError(relaycommon.CanonicalClassifyInput{
		Provider:          "tokenhub",
		HTTPStatus:        http.StatusOK,
		Code:              e.Code,
		RawMessage:        raw,
		UpstreamRequestID: reqID,
	})
	code := "InputTextSensitiveContentDetected"
	if canonical != nil && canonical.PublicCode != "" {
		code = canonical.PublicCode
	}
	msg := e.text()
	if reqID != "" {
		msg += " (request_id: " + reqID + ")"
	}
	return types.WithOpenAIError(types.OpenAIError{
		Code:    code,
		Type:    "invalid_request_error",
		Message: msg,
	}, http.StatusBadRequest, types.ErrOptionWithSkipRetry(), types.ErrOptionWithCanonical(canonical)), true
}
