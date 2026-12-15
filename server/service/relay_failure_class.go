package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const RelayErrorCodeClientDisconnected types.ErrorCode = "client_disconnected"

type RelayFailureClassification struct {
	Class         string
	Stage         string
	TransportKind string
}

// IsClientDisconnectRelayError separates downstream cancellation from
// upstream availability faults. A canceled request context is treated as a
// client disconnect only when the relay error also carries a cancellation or
// write-side signature. An explicit code from a known downstream operation
// or disconnect stream evidence also establishes the failure origin.
func IsClientDisconnectRelayError(c *gin.Context, err *types.NewAPIError) bool {
	if err != nil && err.GetErrorCode() == RelayErrorCodeClientDisconnected {
		return true
	}
	if evidence, ok := GetResponsesStreamEvidence(c); ok {
		switch evidence.TerminalStatus {
		case ResponsesStreamTerminalClientDisconnected, ResponsesStreamTerminalDownstreamWriteError:
			return true
		}
	}
	if c == nil || c.Request == nil || c.Request.Context().Err() == nil || err == nil {
		return false
	}
	// The relay layer hides raw transport text ("upstream error: do request
	// failed"), so a propagated context.Canceled must be checked on the error
	// chain, not only on the message.
	if errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.RawError())
	for _, marker := range []string{
		"context canceled",
		"client disconnected",
		"broken pipe",
		"connection reset by peer",
		"use of closed network connection",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func ClientDisconnectTerminalStatus(c *gin.Context) string {
	if evidence, ok := GetResponsesStreamEvidence(c); ok && evidence.TerminalStatus != "" {
		return evidence.TerminalStatus
	}
	return ResponsesStreamTerminalClientDisconnected
}

func ClassifyRelayFailure(c *gin.Context, err *types.NewAPIError) RelayFailureClassification {
	if IsClientDisconnectRelayError(c, err) || (err != nil && err.GetErrorCode() == RelayErrorCodeClientDisconnected) {
		return RelayFailureClassification{Class: "client_disconnect", Stage: "downstream"}
	}
	if err == nil {
		return RelayFailureClassification{Class: "unknown", Stage: "relay"}
	}
	var reference *ImageReferenceUploadError
	if errors.As(err, &reference) {
		return RelayFailureClassification{Class: "media_preparation", Stage: "reference_upload"}
	}

	kind := relayTransportKind(err.RawError() + " " + types.UnwrappedErrorText(err))
	switch err.GetErrorCode() {
	case types.ErrorCodeGetChannelFailed, types.ErrorCodeNoAvailableChannel, types.ErrorCodeChannelNoAvailableKey:
		return RelayFailureClassification{Class: "channel_selection", Stage: "selection"}
	case types.ErrorCodeDoRequestFailed:
		class := "upstream_request"
		if kind != "" {
			class = "upstream_transport"
		}
		return RelayFailureClassification{Class: class, Stage: "upstream_connect", TransportKind: kind}
	case types.ErrorCodeReadResponseBodyFailed:
		return RelayFailureClassification{Class: "upstream_response_read", Stage: "upstream_body", TransportKind: kind}
	case types.ErrorCodeAccessDenied:
		return RelayFailureClassification{Class: "access_denied", Stage: "upstream_status"}
	default:
		if err.StatusCode >= 400 {
			return RelayFailureClassification{Class: "upstream_response", Stage: "upstream_status"}
		}
		return RelayFailureClassification{Class: "relay_internal", Stage: "relay"}
	}
}

func relayTransportKind(message string) string {
	message = strings.ToLower(message)
	markers := []struct {
		needle string
		kind   string
	}{
		{"context deadline exceeded", "timeout"},
		{"i/o timeout", "timeout"},
		{"tls handshake timeout", "tls_timeout"},
		{"no such host", "dns"},
		{"connection refused", "connection_refused"},
		{"connection reset", "connection_reset"},
		{"network is unreachable", "network_unreachable"},
		{"server closed idle connection", "idle_connection_closed"},
		{"unexpected eof", "unexpected_eof"},
		{"broken pipe", "broken_pipe"},
		{"context canceled", "context_canceled"},
		{"eof", "eof"},
	}
	for _, marker := range markers {
		if strings.Contains(message, marker.needle) {
			return marker.kind
		}
	}
	return ""
}
