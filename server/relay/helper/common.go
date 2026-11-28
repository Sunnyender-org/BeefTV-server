package helper

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const responseStreamWriteChunkSize = 256 << 10

func FlushWriter(c *gin.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("flush panic recovered: %v", r)
		}
	}()

	if c == nil || c.Writer == nil {
		return nil
	}

	if c.Request != nil && c.Request.Context().Err() != nil {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	flusher, ok := c.Writer.(http.Flusher)
	if flushErrorWriter := findFlushErrorWriter(c.Writer); flushErrorWriter != nil {
		c.Writer.WriteHeaderNow()
		if err := flushErrorWriter.FlushError(); err != nil {
			return fmt.Errorf("flush stream failed: %w", err)
		}
		return nil
	}
	if ok {
		flusher.Flush()
		return nil
	}
	return errors.New("streaming error: flusher not found")
}

type responseWriterWithFlushError interface {
	FlushError() error
}

type responseWriterUnwrapper interface {
	Unwrap() http.ResponseWriter
}

func findFlushErrorWriter(writer http.ResponseWriter) responseWriterWithFlushError {
	for writer != nil {
		if flushErrorWriter, ok := writer.(responseWriterWithFlushError); ok {
			return flushErrorWriter
		}
		unwrapper, ok := writer.(responseWriterUnwrapper)
		if !ok {
			return nil
		}
		next := unwrapper.Unwrap()
		if next == nil || next == writer {
			return nil
		}
		writer = next
	}
	return nil
}

func SetEventStreamHeaders(c *gin.Context) {
	// 检查是否已经设置过头部
	if _, exists := c.Get("event_stream_headers_set"); exists {
		return
	}

	// 设置标志，表示头部已经设置过
	c.Set("event_stream_headers_set", true)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache, no-transform")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("Transfer-Encoding", "chunked")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
}

func ClaudeData(c *gin.Context, resp dto.ClaudeResponse) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if c.Request != nil && c.Request.Context().Err() != nil {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}
	jsonData, err := common.Marshal(resp)
	if err != nil {
		common.SysError("error marshalling stream response: " + err.Error())
	} else {
		c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("event: %s\n", resp.Type)})
		c.Render(-1, common.CustomEvent{Data: "data: " + string(jsonData)})
	}
	_ = FlushWriter(c)
	return nil
}

func ClaudeChunkData(c *gin.Context, resp dto.ClaudeResponse, data string) {
	if c == nil || c.Writer == nil || (c.Request != nil && c.Request.Context().Err() != nil) {
		return
	}
	c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("event: %s\n", resp.Type)})
	c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("data: %s\n", data)})
	_ = FlushWriter(c)
}

func ResponseChunkData(c *gin.Context, resp dto.ResponsesStreamResponse, data string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if c.Request != nil && c.Request.Context().Err() != nil {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}
	defer ClearWriteDeadline(c)
	if err := writeResponsesStreamString(c, "event: "+resp.Type+"\n"); err != nil {
		return fmt.Errorf("write responses event failed: %w", err)
	}
	if err := writeResponsesStreamString(c, "data: "); err != nil {
		return fmt.Errorf("write responses data prefix failed: %w", err)
	}
	for offset := 0; offset < len(data); offset += responseStreamWriteChunkSize {
		end := offset + responseStreamWriteChunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := writeResponsesStreamString(c, data[offset:end]); err != nil {
			return fmt.Errorf("write responses data failed: %w", err)
		}
	}
	if err := writeResponsesStreamString(c, "\n\n"); err != nil {
		return fmt.Errorf("finish responses event failed: %w", err)
	}
	if err := FlushWriter(c); err != nil {
		return err
	}
	nextSequence := c.GetInt("responses_stream_next_sequence") + 1
	if resp.SequenceNumber != nil {
		nextSequence = *resp.SequenceNumber + 1
	}
	c.Set("responses_stream_next_sequence", nextSequence)
	if resp.Response != nil {
		rememberResponsesStreamIdentity(c, resp.Response, data)
	}
	return nil
}

func writeResponsesStreamString(c *gin.Context, data string) error {
	ExtendWriteDeadline(c)
	_, err := c.Writer.WriteString(data)
	return err
}

func StringData(c *gin.Context, str string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if c.Request != nil && c.Request.Context().Err() != nil {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	c.Render(-1, common.CustomEvent{Data: "data: " + str})
	return FlushWriter(c)
}

func PingData(c *gin.Context) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if c.Request != nil && c.Request.Context().Err() != nil {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	if _, err := c.Writer.Write([]byte(": PING\n\n")); err != nil {
		return fmt.Errorf("write ping data failed: %w", err)
	}
	return FlushWriter(c)
}

func ObjectData(c *gin.Context, object interface{}) error {
	if object == nil {
		return errors.New("object is nil")
	}
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	return StringData(c, string(jsonData))
}

func Done(c *gin.Context) {
	_ = StringData(c, "[DONE]")
}

// WriteStreamError emits a relay error to a streaming client as an SSE error
// event instead of a JSON body. A client that requested stream=true
// expects text/event-stream; a JSON error body makes its SSE parser treat the
// response as a broken stream (e.g. codex shows "Reconnecting / high demand"
// and retries instead of surfacing the real error).
//
// Returns true if an SSE error was written; false if the caller should fall
// back to a normal JSON response (unsupported format). If the response is
// already committed, appending an SSE error frame is still valid and gives the
// client a terminal reason instead of an unexplained EOF.
func WriteStreamError(c *gin.Context, relayFormat types.RelayFormat, apiErr *types.NewAPIError) bool {
	if c == nil || c.Writer == nil || apiErr == nil {
		return false
	}

	var errObj any
	switch relayFormat {
	case types.RelayFormatClaude:
		errObj = gin.H{"type": "error", "error": apiErr.ToClaudeError()}
	case types.RelayFormatOpenAIAudio:
		// Preserve HTTP errors before the audio SSE facade starts. Once a
		// heartbeat commits it, terminate with a readable SSE error event.
		if !c.Writer.Written() {
			return false
		}
		errObj = gin.H{"error": apiErr.ToOpenAIError()}
	case types.RelayFormatOpenAI:
		errObj = gin.H{"error": apiErr.ToOpenAIError()}
	case types.RelayFormatOpenAIResponses,
		types.RelayFormatOpenAIResponsesCompaction:
		return WriteResponsesStreamError(c, apiErr) == nil
	default:
		// Gemini / image / other formats have no well-defined SSE error
		// frame here — let the caller fall back to a JSON body.
		return false
	}

	jsonData, err := common.Marshal(errObj)
	if err != nil {
		return false
	}

	SetEventStreamHeaders(c)
	// Frame: `event: error\ndata: {...}\n\n`. The named `error` event is
	// Claude/Responses convention; OpenAI chat clients read the `data:` line.
	c.Render(-1, common.CustomEvent{Data: "event: error\n"})
	c.Render(-1, common.CustomEvent{Data: "data: " + string(jsonData)})
	_ = FlushWriter(c)
	return true
}

func WssString(c *gin.Context, ws *websocket.Conn, str string) error {
	if ws == nil {
		logger.LogError(c, "websocket connection is nil")
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", str))
	return ws.WriteMessage(1, []byte(str))
}

func WssObject(c *gin.Context, ws *websocket.Conn, object interface{}) error {
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	if ws == nil {
		logger.LogError(c, "websocket connection is nil")
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", jsonData))
	return ws.WriteMessage(1, jsonData)
}

func WssError(c *gin.Context, ws *websocket.Conn, openaiError types.OpenAIError) {
	if ws == nil {
		return
	}
	errorObj := &dto.RealtimeEvent{
		Type:    "error",
		EventId: GetLocalRealtimeID(c),
		Error:   &openaiError,
	}
	_ = WssObject(c, ws, errorObj)
}

func GetResponseID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("chatcmpl-%s", logID)
}

func GetLocalRealtimeID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("evt_%s", logID)
}

func GenerateStartEmptyResponse(id string, createAt int64, model string, systemFingerprint *string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: systemFingerprint,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: common.GetPointer(""),
				},
			},
		},
	}
}

func GenerateStopResponse(id string, createAt int64, model string, finishReason string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				FinishReason: &finishReason,
			},
		},
	}
}

func GenerateFinalUsageResponse(id string, createAt int64, model string, usage dto.Usage) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices:           make([]dto.ChatCompletionsStreamResponseChoice, 0),
		Usage:             &usage,
	}
}
