package types

import "strings"

// DeliveryCertainty states whether a failed request definitely never triggered
// upstream generation, definitely did not bill, finished with verified 0 outputs,
// or timed out mid-flight and must be reconciled rather than blindly refunded or replayed.
type DeliveryCertainty uint8

const (
	CertaintyUnknown DeliveryCertainty = iota
	CertaintyPreSend
	CertaintyDefiniteRejection
	CertaintyTerminalNoOutput
	CertaintyAmbiguousInFlight
)

func (c DeliveryCertainty) String() string {
	switch c {
	case CertaintyPreSend:
		return "pre_send"
	case CertaintyDefiniteRejection:
		return "definite_rejection"
	case CertaintyTerminalNoOutput:
		return "terminal_no_output"
	case CertaintyAmbiguousInFlight:
		return "ambiguous_in_flight"
	default:
		return "unknown"
	}
}

// CanSafelyRefund reports whether the error proves zero billable output was
// produced or accepted upstream. Ambiguous / unknown errors must stay held for
// reconciliation and must never be blindly refunded or replayed.
func (c DeliveryCertainty) CanSafelyRefund() bool {
	return c == CertaintyPreSend || c == CertaintyDefiniteRejection || c == CertaintyTerminalNoOutput
}

type ErrorKind string

const (
	ErrKindUnknown           ErrorKind = ""
	ErrKindClientDisconnect  ErrorKind = "client_disconnect"
	ErrKindCallerQuota       ErrorKind = "caller_quota"
	ErrKindLocalValidation   ErrorKind = "local_validation"
	ErrKindMediaConstraint   ErrorKind = "media_constraint"
	ErrKindMediaDownload     ErrorKind = "media_download"
	ErrKindMediaDownloadTime ErrorKind = "media_download_timeout"
	ErrKindContentPolicy     ErrorKind = "content_policy"
	ErrKindInvalidVoice      ErrorKind = "invalid_voice"
	ErrKindModelUnavailable  ErrorKind = "model_unavailable"
	ErrKindUpstreamAuth      ErrorKind = "upstream_auth"
	ErrKindUpstreamCapacity  ErrorKind = "upstream_capacity"
	ErrKindUpstreamTransport ErrorKind = "upstream_transport"
	ErrKindUpstreamInternal  ErrorKind = "upstream_internal"
	ErrKindResultUnknown     ErrorKind = "result_unknown"
)

type MediaSlotAttribution struct {
	Kind    string
	Ordinal int
	Role    string
}

type MediaPolicyDetail struct {
	Direction string // "input" | "output"
	Media     string // "text" | "image" | "video" | "audio" | "media"
	Cause     string // "" | "policyviolation" | "privacyinformation" | "deepfake"
}

type CanonicalError struct {
	Provider           string
	UpstreamHTTPStatus int
	UpstreamCode       string
	UpstreamSubCode    string
	UpstreamMessage    string
	UpstreamSource     string
	UpstreamTaskID     string
	UpstreamRequestID  string

	Kind              ErrorKind
	Certainty         DeliveryCertainty
	Retryable         bool
	IsGenericTemplate bool

	PublicCode      string
	PublicMessageZH string
	PublicMessageEN string

	Slot   *MediaSlotAttribution
	Policy *MediaPolicyDetail
}

func (c *CanonicalError) Clone() *CanonicalError {
	if c == nil {
		return nil
	}
	copied := *c
	if c.Slot != nil {
		slotCopy := *c.Slot
		copied.Slot = &slotCopy
	}
	if c.Policy != nil {
		policyCopy := *c.Policy
		copied.Policy = &policyCopy
	}
	return &copied
}

// CanonicalCertaintyFromHTTPStatus provides a conservative baseline certainty
// purely from an upstream HTTP status code when no stronger evidence exists.
func CanonicalCertaintyFromHTTPStatus(status int) DeliveryCertainty {
	switch {
	case status == 0, status == 408, status >= 500, (status >= 200 && status < 300):
		return CertaintyAmbiguousInFlight
	case status == 400, status == 401, status == 402, status == 403, status == 404, status == 413, status == 422, status == 429:
		return CertaintyDefiniteRejection
	default:
		return CertaintyUnknown
	}
}

// UnwrappedErrorText walks bounded Unwrap() chains so internal classifiers
// (such as transport cooldown detection) can inspect underlying net/TLS causes
// even when ErrOptionWithHideErrMsg masked the user-facing outer Err string.
func UnwrappedErrorText(err error) string {
	if err == nil {
		return ""
	}
	var parts []string
	var walk func(cur error, depth int)
	walk = func(cur error, depth int) {
		if cur == nil || depth > 16 {
			return
		}
		if text := strings.TrimSpace(cur.Error()); text != "" {
			parts = append(parts, text)
		}
		if multi, ok := cur.(interface{ Unwrap() []error }); ok {
			for _, sub := range multi.Unwrap() {
				walk(sub, depth+1)
			}
			return
		}
		if single, ok := cur.(interface{ Unwrap() error }); ok {
			walk(single.Unwrap(), depth+1)
		}
	}
	walk(err, 0)
	return strings.Join(parts, " | ")
}
