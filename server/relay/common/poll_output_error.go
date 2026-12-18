package common

import (
	"errors"
	"net/url"
	"strings"
)

// ErrTerminalSuccessMissingOutput marks a poll response where the upstream
// explicitly reported terminal success (e.g. FINISH / SUCCEEDED / COMPLETED)
// with no error, yet omitted or returned an unusable output media URL/path.
//
// The poller retries through a bounded grace window to absorb brief upstream
// read-replica lag, then transitions the task to failure and refunds the
// pre-consumed quota instead of polling forever.
var ErrTerminalSuccessMissingOutput = errors.New("finished task missing valid output media")

const (
	UpstreamEmptyOutputErrorCode     = "upstream_empty_output"
	UpstreamEmptyOutputPublicMessage = "上游已完成处理但未返回可用媒体结果，本次费用已退回，请重试"
)

type terminalSuccessMissingOutputError struct {
	detail string
}

func (e terminalSuccessMissingOutputError) Error() string {
	if e.detail != "" {
		return e.detail
	}
	return ErrTerminalSuccessMissingOutput.Error()
}

func (e terminalSuccessMissingOutputError) Is(target error) bool {
	return target == ErrTerminalSuccessMissingOutput
}

func NewTerminalSuccessMissingOutputError(detail string) error {
	return terminalSuccessMissingOutputError{detail: detail}
}

// IsDeliverableHTTPSMediaURL reports whether raw is a syntactically valid HTTPS
// URL with a non-empty hostname and no embedded credentials, opaque body, or
// fragment, matching the downstream media delivery invariants.
func IsDeliverableHTTPSMediaURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	return err == nil &&
		strings.EqualFold(parsed.Scheme, "https") &&
		parsed.User == nil &&
		parsed.Hostname() != "" &&
		parsed.Opaque == "" &&
		parsed.Fragment == ""
}
