package helper

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAnalyticsTerminalSupportedProtocols(t *testing.T) {
	for _, data := range []string{
		`{"choices":[{"finish_reason":"stop"}]}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
		`{"status":"completed"}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
		`{"stop_reason":"stop_sequence"}`,
		`{"candidates":[{"finishReason":"STOP"}]}`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ObserveAnalyticsTerminal(c, data)
		require.True(t, c.GetBool("analytics_terminal_success"), data)
		require.False(t, c.GetBool("analytics_terminal_rejected"), data)
	}
	for _, data := range []string{`[DONE]`, `{"type":"message_stop"}`, `{"usage":{"total_tokens":1}}`, `{invalid`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ObserveAnalyticsTerminal(c, data)
		require.False(t, c.GetBool("analytics_terminal_success"), data)
	}
}

func TestAnalyticsTerminalFailureCannotBeOverwritten(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	ObserveAnalyticsTerminal(c, `{"choices":[{"finish_reason":"length"}]}`)
	ObserveAnalyticsTerminal(c, `{"choices":[{"finish_reason":"stop"}]}`)
	require.True(t, c.GetBool("analytics_terminal_rejected"))
}

func TestAnalyticsOutputEvidenceAndPendingToolBoundaries(t *testing.T) {
	for _, data := range []string{
		`{"choices":[{"delta":{"content":"hello"}}]}`,
		`{"type":"response.output_text.delta","delta":"hello"}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`,
		`{"usage":{"completion_tokens":1}}`,
		`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}]}}`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ObserveAnalyticsTerminal(c, data)
		require.True(t, c.GetBool("analytics_output_observed"), data)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	ObserveAnalyticsTerminal(c, `{"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":5},"output":[{"type":"function_call"}]}}`)
	require.True(t, c.GetBool("analytics_terminal_rejected"))
}
