package service

import (
	"context"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestResponsesStreamEvidenceRequiresForwardedTerminal(t *testing.T) {
	t.Run("completed forwarded wins over trailing client disconnect", func(t *testing.T) {
		evidence := NewResponsesStreamEvidence()
		evidence.RecordEvent("response.completed", "", true)
		evidence.RecordForwardedEvent("response.completed")
		status := relaycommon.NewStreamStatus()
		status.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)

		evidence.Finalize(status)

		require.Equal(t, ResponsesStreamTerminalCompleted, evidence.TerminalStatus)
	})

	t.Run("completed forwarded wins over trailing scanner error", func(t *testing.T) {
		evidence := NewResponsesStreamEvidence()
		evidence.RecordEvent("response.completed", "", true)
		evidence.RecordForwardedEvent("response.completed")
		status := relaycommon.NewStreamStatus()
		status.SetEndReason(relaycommon.StreamEndReasonScannerErr, context.DeadlineExceeded)

		evidence.Finalize(status)

		require.Equal(t, ResponsesStreamTerminalCompleted, evidence.TerminalStatus)
	})

	t.Run("completed seen but not forwarded is disconnected", func(t *testing.T) {
		evidence := NewResponsesStreamEvidence()
		evidence.RecordEvent("response.completed", "", true)
		status := relaycommon.NewStreamStatus()
		status.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)

		evidence.Finalize(status)

		require.Equal(t, ResponsesStreamTerminalClientDisconnected, evidence.TerminalStatus)
	})

	t.Run("downstream write error overrides terminal seen but not forwarded", func(t *testing.T) {
		evidence := NewResponsesStreamEvidence()
		evidence.RecordEvent("response.completed", "", true)
		evidence.RecordDownstreamWriteError()

		evidence.Finalize(nil)

		require.Equal(t, ResponsesStreamTerminalDownstreamWriteError, evidence.TerminalStatus)
		require.False(t, evidence.TerminalForwarded)
	})

	t.Run("incomplete is a delivered protocol terminal", func(t *testing.T) {
		evidence := NewResponsesStreamEvidence()
		evidence.RecordEvent("response.incomplete", "", true)
		evidence.RecordForwardedEvent("response.incomplete")

		evidence.Finalize(nil)

		require.Equal(t, ResponsesStreamTerminalIncomplete, evidence.TerminalStatus)
	})

}
