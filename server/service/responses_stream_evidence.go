package service

import (
	"fmt"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const responsesStreamEvidenceContextKey = "responses_stream_evidence"

const (
	ResponsesStreamTerminalCompleted            = "completed"
	ResponsesStreamTerminalUpstreamError        = "upstream_error"
	ResponsesStreamTerminalDownstreamWriteError = "downstream_write_error"
	ResponsesStreamTerminalClientDisconnected   = "client_disconnected"
	ResponsesStreamTerminalScannerError         = "scanner_error"
	ResponsesStreamTerminalLifecycleIncomplete  = "lifecycle_incomplete"
	ResponsesStreamTerminalIncomplete           = "incomplete"
	ResponsesStreamTerminalCancelled            = "cancelled"
	ResponsesStreamTerminalUnknown              = "unknown"
)

type ResponsesStreamEvidence struct {
	DataFrames             int
	ContentDeltaFrames     int
	ContentChars           int
	HasContentPartAdded    bool
	HasContentPartDone     bool
	HasCompleted           bool
	TerminalEvent          string
	TerminalForwarded      bool
	UsageSeen              bool
	TerminalStatus         string
	UpstreamErrorEvent     string
	UpstreamStatusCode     int
	UpstreamErrorType      string
	UpstreamErrorCode      string
	DownstreamWriteErrored bool
}

func NewResponsesStreamEvidence() *ResponsesStreamEvidence {
	return &ResponsesStreamEvidence{}
}

func AttachResponsesStreamEvidence(c *gin.Context, evidence *ResponsesStreamEvidence) {
	if c == nil || evidence == nil {
		return
	}
	c.Set(responsesStreamEvidenceContextKey, evidence)
}

func GetResponsesStreamEvidence(c *gin.Context) (*ResponsesStreamEvidence, bool) {
	if c == nil {
		return nil, false
	}
	value, ok := c.Get(responsesStreamEvidenceContextKey)
	if !ok {
		return nil, false
	}
	evidence, ok := value.(*ResponsesStreamEvidence)
	return evidence, ok && evidence != nil
}

func (e *ResponsesStreamEvidence) RecordEvent(eventType string, delta string, usageSeen bool) {
	if e == nil {
		return
	}
	e.DataFrames++
	switch eventType {
	case "response.content_part.added":
		e.HasContentPartAdded = true
	case "response.content_part.done":
		e.HasContentPartDone = true
	case "response.output_text.delta":
		e.ContentDeltaFrames++
		e.ContentChars += len(delta)
	case "response.completed", "response.done":
		e.HasCompleted = true
	}
	if usageSeen {
		e.UsageSeen = true
	}
}

// RecordForwardedEvent records protocol milestones only after their complete
// SSE frame has been written and flushed downstream. Seeing a terminal event
// upstream is not enough to prove that the client received it.
func (e *ResponsesStreamEvidence) RecordForwardedEvent(eventType string) {
	if e == nil {
		return
	}
	switch eventType {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		e.TerminalEvent = eventType
		e.TerminalForwarded = true
	}
}

func (e *ResponsesStreamEvidence) RecordUpstreamError(eventType string, apiErr *types.NewAPIError) {
	if e == nil {
		return
	}
	e.TerminalStatus = ResponsesStreamTerminalUpstreamError
	e.UpstreamErrorEvent = eventType
	if apiErr == nil {
		return
	}
	e.UpstreamStatusCode = apiErr.StatusCode
	e.UpstreamErrorType = string(apiErr.GetErrorType())
	e.UpstreamErrorCode = string(apiErr.GetErrorCode())
}

func (e *ResponsesStreamEvidence) RecordDownstreamWriteError() {
	if e == nil {
		return
	}
	e.DownstreamWriteErrored = true
	e.TerminalStatus = ResponsesStreamTerminalDownstreamWriteError
}

func (e *ResponsesStreamEvidence) Finalize(streamStatus *relaycommon.StreamStatus) {
	if e == nil || e.TerminalStatus != "" {
		return
	}
	if e.TerminalForwarded {
		switch e.TerminalEvent {
		case "response.completed", "response.done":
			e.TerminalStatus = ResponsesStreamTerminalCompleted
		case "response.incomplete":
			e.TerminalStatus = ResponsesStreamTerminalIncomplete
		case "response.cancelled", "response.canceled":
			e.TerminalStatus = ResponsesStreamTerminalCancelled
		}
		if e.TerminalStatus != "" {
			return
		}
	}
	if streamStatus != nil {
		switch streamStatus.EndReason {
		case relaycommon.StreamEndReasonClientGone:
			e.TerminalStatus = ResponsesStreamTerminalClientDisconnected
			return
		case relaycommon.StreamEndReasonScannerErr, relaycommon.StreamEndReasonPanic, relaycommon.StreamEndReasonPingFail, relaycommon.StreamEndReasonTimeout:
			e.TerminalStatus = ResponsesStreamTerminalScannerError
			return
		}
	}
	if e.DataFrames > 0 {
		e.TerminalStatus = ResponsesStreamTerminalLifecycleIncomplete
		return
	}
	e.TerminalStatus = ResponsesStreamTerminalUnknown
}

func (e *ResponsesStreamEvidence) ToLogFields() map[string]interface{} {
	if e == nil {
		return nil
	}
	fields := map[string]interface{}{
		"sse_data_frames":          e.DataFrames,
		"content_delta_frames":     e.ContentDeltaFrames,
		"content_chars":            e.ContentChars,
		"has_content_part_added":   e.HasContentPartAdded,
		"has_content_part_done":    e.HasContentPartDone,
		"has_completed":            e.HasCompleted,
		"terminal_event":           e.TerminalEvent,
		"terminal_forwarded":       e.TerminalForwarded,
		"usage_seen":               e.UsageSeen,
		"terminal_status":          terminalStatusOrUnknown(e.TerminalStatus),
		"downstream_write_errored": e.DownstreamWriteErrored,
	}
	if e.UpstreamErrorEvent != "" {
		fields["upstream_error_event"] = e.UpstreamErrorEvent
	}
	if e.UpstreamStatusCode != 0 {
		fields["upstream_status_code"] = e.UpstreamStatusCode
	}
	if e.UpstreamErrorType != "" {
		fields["upstream_error_type"] = e.UpstreamErrorType
	}
	if e.UpstreamErrorCode != "" {
		fields["upstream_error_code"] = e.UpstreamErrorCode
	}
	return fields
}

func terminalStatusOrUnknown(status string) string {
	if status == "" {
		return ResponsesStreamTerminalUnknown
	}
	return status
}

func retryPrimaryCauseLogFields(lastErr *types.NewAPIError, retryIndex int) map[string]interface{} {
	if lastErr == nil {
		return nil
	}
	fields := map[string]interface{}{
		"primary_cause":       "last_relay_error",
		"primary_status_code": lastErr.StatusCode,
		"primary_error_code":  string(lastErr.GetErrorCode()),
		"primary_error_type":  string(lastErr.GetErrorType()),
		"primary_skip_retry":  types.IsSkipRetryError(lastErr),
	}
	if retryIndex > 0 {
		fields["retry_index"] = retryIndex
	}
	return fields
}

func FormatRetryPrimaryCauseForLog(lastErr *types.NewAPIError, retryIndex int) string {
	fields := retryPrimaryCauseLogFields(lastErr, retryIndex)
	if len(fields) == 0 {
		return ""
	}
	return fmt.Sprintf("primary_cause=%s primary_status_code=%v primary_error_code=%s primary_error_type=%s primary_skip_retry=%v retry_index=%v",
		fields["primary_cause"],
		fields["primary_status_code"],
		fields["primary_error_code"],
		fields["primary_error_type"],
		fields["primary_skip_retry"],
		fields["retry_index"],
	)
}
