package relay

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type ResponsesWebSocketWriter func(data []byte) error

// ResponsesWebSocketHelper executes a downstream WebSocket response.create by
// reusing the Codex CPA sidecar adaptor path, then forwards upstream Responses
// SSE data as JSON WebSocket text frames.
func ResponsesWebSocketHelper(c *gin.Context, info *relaycommon.RelayInfo, writeFrame ResponsesWebSocketWriter) *types.NewAPIError {
	if info == nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("relay info is nil"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if writeFrame == nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("websocket writer is nil"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	info.InitChannelMeta(c)
	if info.ChannelMeta == nil || info.ChannelType != appconstant.ChannelTypeCodex {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("Codex Responses WebSocket canary requires a Codex channel"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if !info.ChannelSetting.UsesCodexCPAExecutionEngine() {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("Codex Responses WebSocket canary requires CPA execution"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	responsesReq, ok := info.Request.(*dto.OpenAIResponsesRequest)
	if !ok || responsesReq == nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIResponsesRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	stream := true
	responsesReq.Stream = &stream
	info.IsStream = true
	info.ClientWantsStream = true
	info.DisablePing = true
	if info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}

	request, err := common.DeepCopy(responsesReq)
	if err != nil {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("failed to copy responses request: %w", err),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	requestBody, newAPIError := buildResponsesWebSocketRequestBody(c, adaptor, info, request)
	if newAPIError != nil {
		return newAPIError
	}

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	httpResp, _ := resp.(*http.Response)
	if httpResp == nil {
		return types.NewOpenAIError(fmt.Errorf("invalid upstream response"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	if httpResp.StatusCode != http.StatusOK {
		newAPIError := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		newAPIError = service.NormalizeResponsesEncryptedContextMismatch(c.Request.Context(), newAPIError)
		service.ResetStatusCode(newAPIError, c.GetString("status_code_mapping"))
		return newAPIError
	}

	usage, newAPIError := streamResponsesToWebSocket(c, info, httpResp, writeFrame)
	if newAPIError != nil {
		service.ResetStatusCode(newAPIError, c.GetString("status_code_mapping"))
		return newAPIError
	}
	service.AttachCodexResponsesWebSocketLogFields(c, map[string]interface{}{
		"billing_usage_seen":        usage != nil && usage.TotalTokens > 0,
		"usage_input_tokens":        usage.InputTokens,
		"usage_output_tokens":       usage.OutputTokens,
		"usage_cached_input_tokens": usage.PromptTokensDetails.CachedTokens,
	})
	service.PostTextConsumeQuota(c, info, usage, nil)
	return nil
}

func buildResponsesWebSocketRequestBody(c *gin.Context, adaptor any, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (io.Reader, *types.NewAPIError) {
	responsesAdaptor, ok := adaptor.(interface {
		ConvertOpenAIResponsesRequest(*gin.Context, *relaycommon.RelayInfo, dto.OpenAIResponsesRequest) (any, error)
	})
	if !ok {
		return nil, types.NewErrorWithStatusCode(
			fmt.Errorf("adaptor does not support OpenAI Responses conversion"),
			types.ErrorCodeConvertRequestFailed,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	convertedRequest, err := responsesAdaptor.ConvertOpenAIResponsesRequest(c, info, *request)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

	jsonData, err := common.Marshal(convertedRequest)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, err = service.ApplyOpenAISafetyIdentifier(c, info, jsonData)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	jsonData, err = relaycommon.SanitizeOpenAIResponsesPayload(jsonData)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if service.ShouldForceResponsesFreshSession(c) {
		jsonData, err = service.SanitizeOpenAIResponsesFreshSessionPayload(jsonData)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, newAPIErrorFromParamOverride(err)
		}
	}
	jsonData, err = relaycommon.SanitizeUnsupportedModelParams(jsonData, info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if common.DebugEnabled {
		println("requestBody: ", string(jsonData))
	}
	return bytes.NewBuffer(jsonData), nil
}

func streamResponsesToWebSocket(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, writeFrame ResponsesWebSocketWriter) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid upstream response"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	defer service.CloseResponseBodyGracefully(resp)

	usage := &dto.Usage{}
	var responseText strings.Builder
	evidence := service.NewResponsesStreamEvidence()
	service.AttachResponsesStreamEvidence(c, evidence)

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, helper.InitialScannerBufferSize), helper.DefaultMaxScannerBufferSize)
	scanner.Split(bufio.ScanLines)

	parser := responsesWebSocketSSEFrameParser{}
	var streamErr *types.NewAPIError
	terminalSeen := false
	completed := false

	processFrame := func(frame responsesWebSocketSSEFrame) bool {
		data := strings.TrimSpace(frame.Data)
		if data == "" {
			return false
		}
		if data == "[DONE]" {
			return false
		}

		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
			evidence.RecordUpstreamError(frame.EventType, streamErr)
			return true
		}
		if streamResponse.Type == "" {
			streamResponse.Type = strings.TrimSpace(frame.EventType)
		}

		helper.ObserveAnalyticsTerminal(c, data)
		evidence.RecordEvent(streamResponse.Type, streamResponse.Delta, responsesWebSocketUsageSeen(streamResponse))
		if writeErr := writeFrame([]byte(data)); writeErr != nil {
			streamErr = types.NewOpenAIError(writeErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			evidence.RecordDownstreamWriteError()
			if info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			}
			return true
		}
		if info != nil {
			info.SetFirstResponseTime()
			if info.StreamStatus != nil {
				info.StreamStatus.RecordChunk(timeNow())
			}
		}

		if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
			mergeResponsesWebSocketUsage(usage, streamResponse.Response.Usage)
		}
		switch streamResponse.Type {
		case "response.output_text.delta":
			responseText.WriteString(streamResponse.Delta)
		case dto.ResponsesOutputTypeItemDone:
			if streamResponse.Item != nil {
				recordResponsesWebSocketEncryptedContinuity(c, []dto.ResponsesOutput{*streamResponse.Item})
				if streamResponse.Item.Type == dto.BuildInCallWebSearchCall && info != nil && info.ResponsesUsageInfo != nil {
					if webSearchTool := info.ResponsesUsageInfo.EnsureWebSearchToolInfo(); webSearchTool != nil {
						webSearchTool.CallCount++
					}
				}
			}
		}

		if streamResponse.Type == "error" || streamResponse.Type == "response.error" {
			terminalSeen = true
			service.AttachCodexResponsesWebSocketLogFields(c, map[string]interface{}{
				"terminal_event":      streamResponse.Type,
				"terminal_completed":  false,
				"terminal_usage_seen": responsesWebSocketUsageSeen(streamResponse),
			})
			streamErr = responsesWebSocketTerminalError(resp.StatusCode, streamResponse)
			evidence.RecordUpstreamError(streamResponse.Type, streamErr)
			return true
		}
		if responsesWebSocketTerminalEvent(streamResponse.Type) {
			terminalSeen = true
			if streamResponse.Type == "response.done" {
				evidence.HasCompleted = true
			}
			if streamResponse.Response != nil {
				recordResponsesWebSocketEncryptedContinuity(c, streamResponse.Response.Output)
				if streamResponse.Response.HasImageGenerationCall() {
					c.Set("image_generation_call", true)
					c.Set("image_generation_call_quality", streamResponse.Response.GetQuality())
					c.Set("image_generation_call_size", streamResponse.Response.GetSize())
				}
			}
			if streamResponse.Type == "response.completed" || streamResponse.Type == "response.done" {
				completed = true
				if streamResponse.Response != nil && streamResponse.Response.ID != "" {
					requestID := common.GetContextKeyString(c, common.RequestIdKey)
					if requestID != "" {
						c.Set("analytics_operation_id", requestID+":"+streamResponse.Response.ID)
					}
				}
				service.AttachCodexResponsesWebSocketLogFields(c, map[string]interface{}{
					"terminal_event":      streamResponse.Type,
					"terminal_completed":  true,
					"terminal_usage_seen": responsesWebSocketUsageSeen(streamResponse),
				})
				if info != nil && info.StreamStatus != nil {
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				}
				return true
			}
			streamErr = responsesWebSocketTerminalError(resp.StatusCode, streamResponse)
			evidence.RecordUpstreamError(streamResponse.Type, streamErr)
			return true
		}
		return false
	}

	for scanner.Scan() {
		frame, ok := parser.AddLine(scanner.Text())
		if !ok {
			continue
		}
		if processFrame(frame) {
			break
		}
	}
	if streamErr == nil {
		if err := scanner.Err(); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)
			evidence.TerminalStatus = service.ResponsesStreamTerminalScannerError
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
			}
		} else if frame, ok := parser.Finish(); ok {
			processFrame(frame)
		}
	}

	evidence.Finalize(nil)
	if streamErr != nil {
		return usage, streamErr
	}
	if !terminalSeen || !completed {
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, fmt.Errorf("responses stream ended before terminal completion"))
		}
		return usage, types.NewOpenAIError(
			fmt.Errorf("responses stream ended before terminal completion"),
			types.ErrorCodeBadResponse,
			http.StatusBadGateway,
		)
	}

	if usage.CompletionTokens == 0 && responseText.Len() > 0 {
		modelName := ""
		if info != nil {
			modelName = info.UpstreamModelName
		}
		usage.CompletionTokens = service.CountTextToken(responseText.String(), modelName)
	}
	if usage.PromptTokens == 0 && usage.CompletionTokens != 0 && info != nil {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage, nil
}

type responsesWebSocketSSEFrame struct {
	EventType string
	Data      string
}

type responsesWebSocketSSEFrameParser struct {
	eventType string
	dataParts []string
}

func (p *responsesWebSocketSSEFrameParser) AddLine(line string) (responsesWebSocketSSEFrame, bool) {
	trimmed := strings.TrimRight(line, "\r")
	if trimmed == "" {
		return p.Finish()
	}
	if strings.HasPrefix(trimmed, ":") {
		return responsesWebSocketSSEFrame{}, false
	}
	if strings.HasPrefix(trimmed, "event:") {
		p.eventType = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		return responsesWebSocketSSEFrame{}, false
	}
	if strings.HasPrefix(trimmed, "data:") {
		p.dataParts = append(p.dataParts, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
	}
	return responsesWebSocketSSEFrame{}, false
}

func (p *responsesWebSocketSSEFrameParser) Finish() (responsesWebSocketSSEFrame, bool) {
	if len(p.dataParts) == 0 {
		p.eventType = ""
		return responsesWebSocketSSEFrame{}, false
	}
	frame := responsesWebSocketSSEFrame{
		EventType: p.eventType,
		Data:      strings.Join(p.dataParts, "\n"),
	}
	p.eventType = ""
	p.dataParts = nil
	return frame, true
}

func responsesWebSocketTerminalEvent(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func responsesWebSocketTerminalError(statusCode int, streamResponse dto.ResponsesStreamResponse) *types.NewAPIError {
	if streamResponse.Type == "error" || streamResponse.Type == "response.error" {
		openAIError := dto.GetOpenAIError(streamResponse.Error)
		if openAIError == nil {
			openAIError = &types.OpenAIError{
				Message: "upstream responses stream error",
				Type:    "upstream_error",
				Code:    types.ErrorCodeBadResponse,
			}
		}
		return types.WithOpenAIError(*openAIError, normalizedResponsesWebSocketStatusCode(statusCode))
	}
	if streamResponse.Type == "response.failed" && streamResponse.Response != nil {
		if openAIError := streamResponse.Response.GetOpenAIError(); openAIError != nil {
			return types.WithOpenAIError(*openAIError, normalizedResponsesWebSocketStatusCode(statusCode))
		}
	}
	return types.NewOpenAIError(
		fmt.Errorf("upstream responses stream ended with terminal event %s", streamResponse.Type),
		types.ErrorCodeBadResponse,
		http.StatusBadGateway,
	)
}

func normalizedResponsesWebSocketStatusCode(statusCode int) int {
	if statusCode >= http.StatusBadRequest {
		return statusCode
	}
	return http.StatusBadGateway
}

func responsesWebSocketUsageSeen(streamResponse dto.ResponsesStreamResponse) bool {
	return streamResponse.Response != nil && streamResponse.Response.Usage != nil
}

func mergeResponsesWebSocketUsage(usage *dto.Usage, responsesUsage *dto.Usage) {
	if usage == nil || responsesUsage == nil {
		return
	}
	if responsesUsage.InputTokens != 0 {
		usage.PromptTokens = responsesUsage.InputTokens
		usage.InputTokens = responsesUsage.InputTokens
	}
	if responsesUsage.OutputTokens != 0 {
		usage.CompletionTokens = responsesUsage.OutputTokens
		usage.OutputTokens = responsesUsage.OutputTokens
	}
	if responsesUsage.TotalTokens != 0 {
		usage.TotalTokens = responsesUsage.TotalTokens
	}
	if responsesUsage.InputTokensDetails != nil {
		usage.PromptTokensDetails.CachedTokens = responsesUsage.InputTokensDetails.CachedTokens
		usage.PromptTokensDetails.CachedCreationTokens = responsesUsage.InputTokensDetails.GetCacheCreationTokens()
		usage.PromptTokensDetails.ImageTokens = responsesUsage.InputTokensDetails.ImageTokens
		usage.PromptTokensDetails.AudioTokens = responsesUsage.InputTokensDetails.AudioTokens
	}
	if responsesUsage.CompletionTokenDetails.ReasoningTokens != 0 {
		usage.CompletionTokenDetails.ReasoningTokens = responsesUsage.CompletionTokenDetails.ReasoningTokens
	}
}

func recordResponsesWebSocketEncryptedContinuity(c *gin.Context, outputs []dto.ResponsesOutput) {
	for _, output := range outputs {
		if output.Type != "reasoning" {
			continue
		}
		service.RecordResponsesEncryptedContinuity(c, output.ID, output.EncryptedContent)
	}
}

func timeNow() time.Time {
	return time.Now()
}
