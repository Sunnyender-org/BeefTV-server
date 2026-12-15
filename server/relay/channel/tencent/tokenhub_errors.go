package tencent

import "strings"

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

func (e *tokenHubUpstreamError) isBusinessPolicyViolation() bool {
	if e == nil {
		return false
	}
	lowerMsg := strings.ToLower(strings.TrimSpace(e.Message + " " + e.MessageZH))
	if !strings.Contains(lowerMsg, "type:business") {
		return false
	}
	return strings.Contains(lowerMsg, "violates policy") ||
		strings.Contains(lowerMsg, "policy violation") ||
		strings.Contains(lowerMsg, "content moderation") ||
		strings.Contains(lowerMsg, "sensitive content") ||
		strings.Contains(lowerMsg, "sensitive_content")
}
