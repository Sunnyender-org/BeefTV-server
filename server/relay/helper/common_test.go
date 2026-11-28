package helper

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type failingWriteResponseWriter struct {
	gin.ResponseWriter
}

type instrumentedStreamResponseWriter struct {
	header    http.Header
	body      strings.Builder
	deadlines []time.Time
	flushErr  error
}

func (w *instrumentedStreamResponseWriter) Header() http.Header {
	return w.header
}

func (w *instrumentedStreamResponseWriter) Write(data []byte) (int, error) {
	return w.body.Write(data)
}

func (w *instrumentedStreamResponseWriter) WriteHeader(_ int) {}

func (w *instrumentedStreamResponseWriter) FlushError() error {
	return w.flushErr
}

func (w *instrumentedStreamResponseWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

func (w failingWriteResponseWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("downstream write failed")
}

func (w failingWriteResponseWriter) WriteString(_ string) (int, error) {
	return 0, errors.New("downstream write failed")
}

func TestWriteStreamErrorResponsesUsesTypedEventPayload(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set("original_model", "grok-4.6")
		apiErr := types.WithOpenAIError(types.OpenAIError{Code: "context_length_exceeded", Type: "invalid_request_error", Message: "context too long"}, http.StatusBadRequest)
		require.True(t, WriteStreamError(c, format, apiErr))
		require.True(t, WriteStreamError(c, format, apiErr), "finalizer must not duplicate handler's failure")
		require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
		eventName, eventData := parseSingleSSEEvent(t, recorder.Body.String())
		require.Equal(t, "response.failed", eventName)
		require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: response.failed"))
		var event struct {
			Response map[string]any `json:"response"`
		}
		require.NoError(t, common.UnmarshalJsonStr(eventData, &event))
		require.NotEmpty(t, event.Response["id"])
		require.Greater(t, event.Response["created_at"].(float64), float64(0))
		require.Equal(t, "grok-4.6", event.Response["model"])
		require.Equal(t, "failed", event.Response["status"])
		require.Equal(t, []any{}, event.Response["output"])
		require.Equal(t, "context_length_exceeded", event.Response["error"].(map[string]any)["code"])
	}
}

func TestWriteStreamErrorTerminatesCommittedClaudeStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	_, err := c.Writer.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\"}\n\n")
	require.NoError(t, err)
	require.True(t, c.Writer.Written())

	apiErr := types.NewErrorWithStatusCode(
		errors.New("cursor run failed"),
		types.ErrorCodeBadResponse,
		http.StatusBadGateway,
	)
	require.True(t, WriteStreamError(c, types.RelayFormatClaude, apiErr))
	require.Contains(t, recorder.Body.String(), "event: error")
	require.Contains(t, recorder.Body.String(), "cursor run failed")
}

func TestWriteStreamErrorTerminatesCommittedOpenAIStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	_, err := c.Writer.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	require.NoError(t, err)
	require.True(t, c.Writer.Written())

	apiErr := types.NewErrorWithStatusCode(
		errors.New("cursor run failed"),
		types.ErrorCodeBadResponse,
		http.StatusBadGateway,
	)
	require.True(t, WriteStreamError(c, types.RelayFormatOpenAI, apiErr))
	require.Contains(t, recorder.Body.String(), "event: error")
	require.Contains(t, recorder.Body.String(), "cursor run failed")
}

func TestSetEventStreamHeadersDisablesProxyTransformation(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)

	SetEventStreamHeaders(c)

	require.Contains(t, recorder.Header().Get("Cache-Control"), "no-cache")
	require.Contains(t, recorder.Header().Get("Cache-Control"), "no-transform")
}

func TestResponseChunkDataReturnsDownstreamWriteError(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Writer = failingWriteResponseWriter{ResponseWriter: c.Writer}

	err := ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.output_text.delta"}, `{"type":"response.output_text.delta","delta":"x"}`)

	require.ErrorContains(t, err, "downstream write failed")
}

func TestResponseChunkDataReturnsFlushError(t *testing.T) {
	writer := &instrumentedStreamResponseWriter{
		header:   make(http.Header),
		flushErr: errors.New("flush transport failed"),
	}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	err := ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.completed"}, `{"type":"response.completed"}`)

	require.ErrorContains(t, err, "flush transport failed")
}

func TestResponseChunkDataRefreshesAndClearsDeadlineForLargeFrame(t *testing.T) {
	writer := &instrumentedStreamResponseWriter{header: make(http.Header)}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	data := strings.Repeat("x", responseStreamWriteChunkSize*2+1)

	err := ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.output_text.delta"}, data)

	require.NoError(t, err)
	require.GreaterOrEqual(t, len(writer.deadlines), 7)
	for _, deadline := range writer.deadlines[:len(writer.deadlines)-1] {
		require.False(t, deadline.IsZero(), "each write segment should refresh a non-zero deadline")
	}
	require.True(t, writer.deadlines[len(writer.deadlines)-1].IsZero(), "write deadline must be cleared after the frame")
	require.Contains(t, writer.body.String(), "event: response.output_text.delta\n")
	require.Contains(t, writer.body.String(), "data: "+data)
}

func parseSingleSSEEvent(t *testing.T, body string) (string, string) {
	t.Helper()

	var eventName string
	var dataLines []string
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	require.NotEmpty(t, eventName)
	require.NotEmpty(t, dataLines)
	return eventName, strings.Join(dataLines, "\n")
}

func TestAudioStreamErrorPreservesPreflightHTTPStatus(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	apiErr := types.NewErrorWithStatusCode(errors.New("invalid music input"), types.ErrorCodeConvertRequestFailed, http.StatusBadRequest)
	require.False(t, WriteStreamError(c, types.RelayFormatOpenAIAudio, apiErr))
	require.False(t, c.Writer.Written())
	c.JSON(apiErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.NotContains(t, recorder.Header().Get("Content-Type"), "event-stream")
}

func TestAudioStreamErrorTerminatesAfterHeartbeat(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
	SetEventStreamHeaders(c)
	require.NoError(t, PingData(c))
	apiErr := types.NewErrorWithStatusCode(errors.New("music upstream failed"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	require.True(t, WriteStreamError(c, types.RelayFormatOpenAIAudio, apiErr))
	require.Contains(t, recorder.Body.String(), "event: error")
	require.Contains(t, recorder.Body.String(), "music upstream failed")
	require.NotContains(t, recorder.Body.String(), "speech.audio.done")
}
