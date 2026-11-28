package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	helper.ObserveAnalyticsTerminal(c, string(responseBody))
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, service.NormalizeResponsesEncryptedContextMismatch(c.Request.Context(), types.WithOpenAIError(*oaiError, resp.StatusCode))
	}
	if apiErr := validateUnaryResponsesCompaction(c, info, &responsesResponse); apiErr != nil {
		return nil, apiErr
	}
	upstreamHadImageGenerationCall := responsesResponse.HasImageGenerationCall()
	upstreamImageQuality := responsesResponse.GetQuality()
	upstreamImageSize := responsesResponse.GetSize()
	legacyImageNormalized, err := normalizeLegacyResponsesImageText(info, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	if legacyImageNormalized {
		responseBody, err = common.Marshal(&responsesResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
		}
	}
	recordResponsesEncryptedContinuity(c, responsesResponse.Output)

	if upstreamHadImageGenerationCall {
		c.Set("image_generation_call", true)
		c.Set("image_generation_call_quality", upstreamImageQuality)
		c.Set("image_generation_call_size", upstreamImageSize)
	}

	if warning := service.ConsumeRiskVisibleWarning(c); warning != "" {
		responseBody, err = prependRiskVisibleWarningToResponsesBody(responseBody, warning)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := dto.Usage{}
	if responsesResponse.Usage != nil {
		usage.PromptTokens = responsesResponse.Usage.InputTokens
		usage.CompletionTokens = responsesResponse.Usage.OutputTokens
		usage.TotalTokens = responsesResponse.Usage.TotalTokens
		if responsesResponse.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = responsesResponse.Usage.InputTokensDetails.CachedTokens
			usage.PromptTokensDetails.CachedCreationTokens = responsesResponse.Usage.InputTokensDetails.GetCacheCreationTokens()
		}
	}
	if info == nil || info.ResponsesUsageInfo == nil || info.ResponsesUsageInfo.BuiltInTools == nil {
		return &usage, nil
	}
	recordResponsesOutputBuiltInToolCalls(info, responsesResponse.Output)
	// 解析 Tools 用量
	for _, toolType := range recordResponsesBuiltInToolCalls(info, responsesResponse.Tools) {
		logger.LogError(c, fmt.Sprintf("BuiltInTools not found for tool type: %s", toolType))
	}
	return &usage, nil
}

func recordResponsesBuiltInToolCalls(info *relaycommon.RelayInfo, tools []map[string]any) []string {
	if info == nil || info.ResponsesUsageInfo == nil || info.ResponsesUsageInfo.BuiltInTools == nil {
		return nil
	}
	missing := make([]string, 0)
	for _, tool := range tools {
		toolType := common.Interface2String(tool["type"])
		// image_generation availability is commonly added by the upstream
		// catalog. Actual image calls are detected from image_generation_call
		// output items and billed through the dedicated image-call path.
		if toolType == dto.BuildInToolImageGeneration {
			continue
		}
		// Responses echoes available web-search tools in the response catalog.
		// Charge only when an actual web_search_call output item is present.
		if toolType == dto.BuildInToolWebSearch || toolType == dto.BuildInToolWebSearchPreview {
			continue
		}
		buildToolInfo, ok := info.ResponsesUsageInfo.BuiltInTools[toolType]
		if !ok || buildToolInfo == nil {
			missing = append(missing, toolType)
			continue
		}
		buildToolInfo.CallCount++
	}
	return missing
}

func recordResponsesOutputBuiltInToolCalls(info *relaycommon.RelayInfo, output []dto.ResponsesOutput) {
	if info == nil || info.ResponsesUsageInfo == nil {
		return
	}
	for _, item := range output {
		if item.Type != dto.BuildInCallWebSearchCall {
			continue
		}
		if webSearchTool := info.ResponsesUsageInfo.EnsureWebSearchToolInfo(); webSearchTool != nil {
			webSearchTool.CallCount++
		}
	}
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var usage = &dto.Usage{}
	var responseTextBuilder strings.Builder
	visibleRiskWarning := service.ConsumeRiskVisibleWarning(c)
	visibleRiskWarningDeltaSent := false
	var streamErr *types.NewAPIError
	evidence := service.NewResponsesStreamEvidence()
	service.AttachResponsesStreamEvidence(c, evidence)
	imageNormalizer := newLegacyResponsesImageStreamNormalizer(info)
	legacyImageNormalized := false
	seenOutputItem := false
	compactionExpected := requiresResponsesCompactionItem(info)
	compactionDoneCount := 0
	compactionDoneValid := false
	if compactionExpected {
		c.Set(relaycommon.ResponsesCompactionEvidenceKey, map[string]any{"mode": "native", "output_items": 0})
	}

	applyForwardedEffects := func(streamResponse dto.ResponsesStreamResponse, normalizedLegacyImage bool) {
		switch streamResponse.Type {
		case "response.completed", "response.done", "response.incomplete", "response.cancelled", "response.canceled":
			if streamResponse.Response != nil {
				if streamResponse.Response.Usage != nil {
					mergeResponsesUsage(usage, streamResponse.Response.Usage)
				}
				if streamResponse.Response.HasImageGenerationCall() && !normalizedLegacyImage {
					c.Set("image_generation_call", true)
					c.Set("image_generation_call_quality", streamResponse.Response.GetQuality())
					c.Set("image_generation_call_size", streamResponse.Response.GetSize())
				}
				recordResponsesEncryptedContinuity(c, streamResponse.Response.Output)
			}
		case "response.output_text.delta":
			responseTextBuilder.WriteString(streamResponse.Delta)
		case dto.ResponsesOutputTypeItemDone:
			if streamResponse.Item != nil {
				recordResponsesEncryptedContinuity(c, []dto.ResponsesOutput{*streamResponse.Item})
				switch streamResponse.Item.Type {
				case dto.BuildInCallWebSearchCall:
					if info != nil && info.ResponsesUsageInfo != nil {
						if webSearchTool := info.ResponsesUsageInfo.EnsureWebSearchToolInfo(); webSearchTool != nil {
							webSearchTool.CallCount++
						}
					}
				}
			}
		}
	}

	forwardEvent := func(event responsesStreamForwardEvent, normalizedLegacyImage bool, sr *helper.StreamResult) bool {
		forwardData := event.data
		streamResponse := event.response
		if visibleRiskWarning != "" && !normalizedLegacyImage {
			if streamResponse.Type == "response.output_text.delta" && !visibleRiskWarningDeltaSent {
				warningResponse, warningData, err := buildRiskVisibleWarningResponsesDelta(streamResponse, visibleRiskWarning)
				if err != nil {
					logger.LogError(c, "failed to build responses risk warning delta: "+err.Error())
					sr.Error(err)
					return false
				}
				if err := sendResponsesStreamData(c, warningResponse, warningData); err != nil {
					evidence.RecordDownstreamWriteError()
					sr.Stop(err)
					return false
				}
				visibleRiskWarningDeltaSent = true
			}
			modifiedData, modified, err := prependRiskVisibleWarningToResponsesStreamFinalEvent(forwardData, streamResponse.Type, visibleRiskWarning)
			if err != nil {
				logger.LogError(c, "failed to rewrite responses risk warning event: "+err.Error())
				sr.Error(err)
				return false
			}
			if modified {
				forwardData = modifiedData
			}
		}

		if err := sendResponsesStreamData(c, streamResponse, forwardData); err != nil {
			evidence.RecordDownstreamWriteError()
			sr.Stop(err)
			return false
		}
		evidence.RecordForwardedEvent(streamResponse.Type)
		applyForwardedEffects(streamResponse, normalizedLegacyImage)
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
			sr.Error(err)
			return
		}
		normalizedData := data
		if streamResponse.Type == "" && strings.TrimSpace(sr.EventType()) != "" {
			streamResponse.Type = strings.TrimSpace(sr.EventType())
			var err error
			normalizedData, err = sjson.Set(data, "type", streamResponse.Type)
			if err != nil {
				logger.LogError(c, "failed to normalize responses SSE event type: "+err.Error())
				sr.Error(err)
				return
			}
		}
		evidence.RecordEvent(streamResponse.Type, streamResponse.Delta, responsesStreamUsageSeen(streamResponse))

		if streamResponse.Item != nil {
			seenOutputItem = true
		}
		if compactionExpected && streamResponse.Type == "response.output_item.done" && streamResponse.Item != nil && streamResponse.Item.Type == "compaction" {
			compactionDoneCount++
			c.Set(relaycommon.ResponsesCompactionEvidenceKey, map[string]any{"mode": "native", "output_items": compactionDoneCount})
			compactionDoneValid = strings.TrimSpace(streamResponse.Item.EncryptedContent) != ""
		}
		terminalErr := responsesTerminalStreamError(c, resp.StatusCode, streamResponse)
		if terminalErr == nil && compactionExpected {
			terminalErr = validateResponsesCompactionCompletion(streamResponse, compactionDoneCount, compactionDoneValid)
		}

		if terminalErr == nil && isEmptyCodexCompletion(info, streamResponse, seenOutputItem || responseTextBuilder.Len() > 0) {
			terminalErr = types.WithOpenAIError(types.OpenAIError{
				Type: "server_error", Code: "server_error",
				Message: "Upstream completed without any output. Please retry.",
			}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		if terminalErr != nil {
			if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
				mergeResponsesUsage(usage, streamResponse.Response.Usage)
			}
			streamErr = terminalErr
			evidence.RecordUpstreamError(streamResponse.Type, terminalErr)
			// Preserve transport status separately from the semantic error status.
			evidence.UpstreamStatusCode = resp.StatusCode
			if c.Writer != nil && c.Writer.Written() {
				if err := sendResponsesStreamError(c, terminalErr); err != nil {
					evidence.RecordDownstreamWriteError()
					sr.Stop(err)
					return
				}
				evidence.RecordForwardedEvent("response.failed")
			}
			sr.Stop(terminalErr)
			return
		}

		events, consumed, normalizeErr := imageNormalizer.Process(streamResponse, normalizedData)
		if normalizeErr != nil {
			streamErr = types.NewOpenAIError(
				normalizeErr,
				types.ErrorCodeBadResponseBody,
				http.StatusBadGateway,
				types.ErrOptionWithSkipRetry(),
			)
			sr.Stop(streamErr)
			return
		}
		if consumed {
			if imageNormalizer.mode == legacyResponsesImageStreamNormalize {
				legacyImageNormalized = true
			}
			for _, event := range events {
				if !forwardEvent(event, legacyImageNormalized, sr) {
					return
				}
			}
			return
		}

		if !forwardEvent(responsesStreamForwardEvent{response: streamResponse, data: normalizedData}, false, sr) {
			return
		}
	})
	var streamStatus *relaycommon.StreamStatus
	if info != nil {
		streamStatus = info.StreamStatus
	}
	evidence.Finalize(streamStatus)
	if imageNormalizer.canonical {
		c.Set("image_generation_call", true)
		c.Set("image_generation_call_quality", imageNormalizer.imageQuality)
		c.Set("image_generation_call_size", imageNormalizer.imageSize)
	}

	if streamErr != nil {
		return usage, streamErr
	}
	switch evidence.TerminalStatus {
	case service.ResponsesStreamTerminalCompleted,
		service.ResponsesStreamTerminalIncomplete,
		service.ResponsesStreamTerminalCancelled:
		// A complete protocol terminal was delivered. Settle normally.
	default:
		return usage, types.NewOpenAIError(
			fmt.Errorf("responses stream ended without a delivered terminal event: %s", evidence.TerminalStatus),
			types.ErrorCodeBadResponseBody,
			http.StatusBadGateway,
			types.ErrOptionWithSkipRetry(),
		)
	}

	if usage.CompletionTokens == 0 && !legacyImageNormalized {
		// 计算输出文本的 token 数量
		tempStr := responseTextBuilder.String()
		if len(tempStr) > 0 {
			// 非正常结束，使用输出文本的 token 数量
			completionTokens := service.CountTextToken(tempStr, info.UpstreamModelName)
			usage.CompletionTokens = completionTokens
		}
	}

	if usage.PromptTokens == 0 && usage.CompletionTokens != 0 {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}

	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens

	return usage, nil
}

type responsesSSEFrame struct {
	EventType string
	Data      string
}

type responsesSSEFrameParser struct {
	eventType string
	dataParts []string
}

func (p *responsesSSEFrameParser) AddLine(line string) (responsesSSEFrame, bool) {
	trimmed := strings.TrimRight(line, "\r")
	if trimmed == "" {
		return p.finish()
	}
	if strings.HasPrefix(trimmed, ":") {
		return responsesSSEFrame{}, false
	}
	if strings.HasPrefix(trimmed, "event:") {
		p.eventType = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		return responsesSSEFrame{}, false
	}
	if strings.HasPrefix(trimmed, "data:") {
		p.dataParts = append(p.dataParts, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
	}
	return responsesSSEFrame{}, false
}

func (p *responsesSSEFrameParser) Finish() (responsesSSEFrame, bool) {
	return p.finish()
}

func (p *responsesSSEFrameParser) finish() (responsesSSEFrame, bool) {
	if len(p.dataParts) == 0 {
		p.eventType = ""
		return responsesSSEFrame{}, false
	}
	frame := responsesSSEFrame{
		EventType: p.eventType,
		Data:      strings.Join(p.dataParts, "\n"),
	}
	p.eventType = ""
	p.dataParts = nil
	return frame, true
}

type responsesStreamOutputAccumulator struct {
	outputText                  strings.Builder
	reasoningText               strings.Builder
	outputs                     []dto.ResponsesOutput
	outputIDs                   map[string]struct{}
	toolCallOrder               []string
	toolCallIndexByID           map[string]int
	toolCallNameByID            map[string]string
	toolCallArgsByID            map[string]string
	toolCallNamespaceByID       map[string]string
	toolCallAsyncByID           map[string]*bool
	toolCallCanonicalIDByItemID map[string]string
}

func newResponsesStreamOutputAccumulator() *responsesStreamOutputAccumulator {
	return &responsesStreamOutputAccumulator{
		outputIDs:                   make(map[string]struct{}),
		toolCallIndexByID:           make(map[string]int),
		toolCallNameByID:            make(map[string]string),
		toolCallArgsByID:            make(map[string]string),
		toolCallNamespaceByID:       make(map[string]string),
		toolCallAsyncByID:           make(map[string]*bool),
		toolCallCanonicalIDByItemID: make(map[string]string),
	}
}

func (a *responsesStreamOutputAccumulator) Process(streamResp dto.ResponsesStreamResponse) {
	if a == nil {
		return
	}
	switch streamResp.Type {
	case "response.output_text.delta":
		if streamResp.Delta != "" {
			a.outputText.WriteString(streamResp.Delta)
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if streamResp.Delta != "" {
			a.reasoningText.WriteString(streamResp.Delta)
		}
	case dto.ResponsesOutputTypeItemAdded, dto.ResponsesOutputTypeItemDone:
		if streamResp.Item == nil {
			return
		}
		if streamResp.Item.Type == "function_call" {
			a.processFunctionCallItem(*streamResp.Item)
			return
		}
		if streamResp.Type == dto.ResponsesOutputTypeItemDone {
			a.appendCompletedOutput(*streamResp.Item)
		}
	case "response.function_call_arguments.delta":
		itemID := strings.TrimSpace(streamResp.ItemID)
		callID := a.toolCallCanonicalIDByItemID[itemID]
		if callID == "" {
			callID = itemID
		}
		if callID == "" {
			return
		}
		a.reserveToolCall(callID)
		a.toolCallArgsByID[callID] += streamResp.Delta
	}
}

func (a *responsesStreamOutputAccumulator) processFunctionCallItem(item dto.ResponsesOutput) {
	itemID := strings.TrimSpace(item.ID)
	callID := strings.TrimSpace(item.CallId)
	if callID == "" {
		callID = itemID
	}
	if callID == "" {
		return
	}
	if itemID != "" {
		a.toolCallCanonicalIDByItemID[itemID] = callID
	}
	a.reserveToolCall(callID)
	if name := strings.TrimSpace(item.Name); name != "" {
		a.toolCallNameByID[callID] = name
	}
	if item.Arguments != "" {
		a.toolCallArgsByID[callID] = item.Arguments
	}
	if item.Namespace != "" {
		a.toolCallNamespaceByID[callID] = item.Namespace
	}
	if item.Async != nil {
		a.toolCallAsyncByID[callID] = item.Async
	}
}

func (a *responsesStreamOutputAccumulator) reserveToolCall(callID string) {
	if _, ok := a.toolCallIndexByID[callID]; ok {
		return
	}
	a.toolCallIndexByID[callID] = len(a.toolCallOrder)
	a.toolCallOrder = append(a.toolCallOrder, callID)
}

func (a *responsesStreamOutputAccumulator) appendCompletedOutput(output dto.ResponsesOutput) {
	if output.ID != "" {
		if _, exists := a.outputIDs[output.ID]; exists {
			return
		}
		a.outputIDs[output.ID] = struct{}{}
	}
	a.outputs = append(a.outputs, output)
}

func (a *responsesStreamOutputAccumulator) HasContent() bool {
	return a != nil && (a.outputText.Len() > 0 || a.reasoningText.Len() > 0 || len(a.outputs) > 0 || len(a.toolCallOrder) > 0)
}

func (a *responsesStreamOutputAccumulator) BuildOutput() []dto.ResponsesOutput {
	if a == nil {
		return nil
	}
	outputs := make([]dto.ResponsesOutput, 0, len(a.outputs)+2+len(a.toolCallOrder))
	outputs = append(outputs, a.outputs...)

	if a.reasoningText.Len() > 0 {
		outputs = append(outputs, dto.ResponsesOutput{
			Type:    "reasoning",
			ID:      "rs_stream",
			Status:  "completed",
			Content: []dto.ResponsesOutputContent{{Type: "summary_text", Text: a.reasoningText.String(), Annotations: []interface{}{}}},
		})
	}

	if a.outputText.Len() > 0 && !responsesOutputHasMessage(outputs) {
		outputs = append(outputs, dto.ResponsesOutput{
			Type:   "message",
			ID:     "msg_stream",
			Status: "completed",
			Role:   "assistant",
			Content: []dto.ResponsesOutputContent{
				{Type: "output_text", Text: a.outputText.String(), Annotations: []interface{}{}},
			},
		})
	}

	for _, callID := range a.toolCallOrder {
		outputs = append(outputs, dto.ResponsesOutput{
			Type:      "function_call",
			ID:        callID,
			Status:    "completed",
			CallId:    callID,
			Name:      a.toolCallNameByID[callID],
			Arguments: a.toolCallArgsByID[callID],
			Namespace: a.toolCallNamespaceByID[callID],
			Async:     a.toolCallAsyncByID[callID],
		})
	}
	return outputs
}

func responsesOutputHasMessage(outputs []dto.ResponsesOutput) bool {
	for _, output := range outputs {
		if output.Type == "message" {
			return true
		}
	}
	return false
}

func supplementResponsesOutputFromStream(resp *dto.OpenAIResponsesResponse, acc *responsesStreamOutputAccumulator) {
	if resp == nil || len(resp.Output) > 0 || acc == nil || !acc.HasContent() {
		return
	}
	resp.Output = acc.BuildOutput()
}

func buildResponsesFallbackFromStream(info *relaycommon.RelayInfo, acc *responsesStreamOutputAccumulator) *dto.OpenAIResponsesResponse {
	if acc == nil || !acc.HasContent() {
		return nil
	}
	modelName := ""
	responseID := "resp_stream"
	if info != nil {
		modelName = info.UpstreamModelName
		if modelName == "" {
			modelName = info.OriginModelName
		}
		if info.RequestId != "" {
			responseID = "resp_" + info.RequestId
		}
	}
	return &dto.OpenAIResponsesResponse{
		ID:        responseID,
		Object:    "response",
		CreatedAt: int(time.Now().Unix()),
		Status:    json.RawMessage(`"completed"`),
		Model:     modelName,
		Output:    acc.BuildOutput(),
	}
}

func countResponsesStreamTextToken(c *gin.Context, text string, modelName string) (tokens int) {
	defer func() {
		if r := recover(); r != nil {
			logger.LogError(c, fmt.Sprintf("failed to count responses stream fallback tokens: %v", r))
			tokens = 0
		}
	}()
	return service.CountTextToken(text, modelName)
}

func responsesStreamTerminalEvent(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

// OaiResponsesStreamToNonStreamHandler consumes upstream /v1/responses SSE and
// returns a single JSON Responses object for clients that explicitly requested
// stream=false while the upstream channel only supports streaming.
func OaiResponsesStreamToNonStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}
	defer service.CloseResponseBodyGracefully(resp)

	usage := &dto.Usage{}
	acc := newResponsesStreamOutputAccumulator()
	evidence := service.NewResponsesStreamEvidence()
	service.AttachResponsesStreamEvidence(c, evidence)

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, helper.InitialScannerBufferSize), helper.DefaultMaxScannerBufferSize)
	scanner.Split(bufio.ScanLines)

	parser := responsesSSEFrameParser{}
	var finalResponse *dto.OpenAIResponsesResponse
	var streamErr *types.NewAPIError
	terminalEventType := ""
	sawDone := false

	processFrame := func(frame responsesSSEFrame) bool {
		data := strings.TrimSpace(frame.Data)
		if data == "" {
			return false
		}
		if data == "[DONE]" {
			sawDone = true
			return true
		}

		helper.ObserveAnalyticsTerminal(c, data)
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, "failed to unmarshal responses stream event (non-stream relay): "+err.Error())
			return false
		}
		if streamResponse.Type == "" {
			streamResponse.Type = strings.TrimSpace(frame.EventType)
		}

		evidence.RecordEvent(streamResponse.Type, streamResponse.Delta, responsesStreamUsageSeen(streamResponse))
		acc.Process(streamResponse)

		if terminalErr := responsesTerminalStreamError(c, resp.StatusCode, streamResponse); terminalErr != nil {
			if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
				mergeResponsesUsage(usage, streamResponse.Response.Usage)
			}
			streamErr = terminalErr
			evidence.RecordUpstreamError(streamResponse.Type, terminalErr)
			// Preserve transport status separately from the semantic error status.
			evidence.UpstreamStatusCode = resp.StatusCode
			return true
		}

		if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
			mergeResponsesUsage(usage, streamResponse.Response.Usage)
		}
		if responsesStreamTerminalEvent(streamResponse.Type) && streamResponse.Response != nil {
			finalResponse = streamResponse.Response
			terminalEventType = streamResponse.Type
			supplementResponsesOutputFromStream(finalResponse, acc)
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
			evidence.TerminalStatus = service.ResponsesStreamTerminalScannerError
			return usage, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
		}
		if frame, ok := parser.Finish(); ok {
			processFrame(frame)
		}
	}
	upstreamModelName := ""
	if info != nil {
		upstreamModelName = info.UpstreamModelName
	}

	if streamErr != nil {
		return usage, streamErr
	}
	if finalResponse == nil && sawDone {
		finalResponse = buildResponsesFallbackFromStream(info, acc)
	}
	if finalResponse == nil {
		var streamStatus *relaycommon.StreamStatus
		if info != nil {
			streamStatus = info.StreamStatus
		}
		evidence.Finalize(streamStatus)
		return usage, types.NewOpenAIError(fmt.Errorf("responses stream ended before terminal response"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}

	if finalResponse.Usage != nil {
		mergeResponsesUsage(usage, finalResponse.Usage)
	}
	upstreamHadImageGenerationCall := finalResponse.HasImageGenerationCall()
	upstreamImageQuality := finalResponse.GetQuality()
	upstreamImageSize := finalResponse.GetSize()
	legacyImageNormalized, normalizeErr := normalizeLegacyResponsesImageText(info, finalResponse)
	if normalizeErr != nil {
		return usage, types.NewOpenAIError(normalizeErr, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	if usage.CompletionTokens == 0 && acc.outputText.Len() > 0 && !legacyImageNormalized {
		usage.CompletionTokens = countResponsesStreamTextToken(c, acc.outputText.String(), upstreamModelName)
	}
	if usage.PromptTokens == 0 && usage.CompletionTokens != 0 {
		if info != nil {
			usage.PromptTokens = info.GetEstimatePromptTokens()
		}
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if finalResponse.Usage == nil {
		finalResponse.Usage = usage
	}

	if oaiError := finalResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return usage, service.NormalizeResponsesEncryptedContextMismatch(c.Request.Context(), types.WithOpenAIError(*oaiError, resp.StatusCode))
	}
	if apiErr := validateUnaryResponsesCompaction(c, info, finalResponse); apiErr != nil {
		return usage, apiErr
	}
	recordResponsesEncryptedContinuity(c, finalResponse.Output)

	if upstreamHadImageGenerationCall {
		c.Set("image_generation_call", true)
		c.Set("image_generation_call_quality", upstreamImageQuality)
		c.Set("image_generation_call_size", upstreamImageSize)
	}

	responseBody, err := common.Marshal(finalResponse)
	if err != nil {
		return usage, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	if warning := service.ConsumeRiskVisibleWarning(c); warning != "" {
		responseBody, err = prependRiskVisibleWarningToResponsesBody(responseBody, warning)
		if err != nil {
			return usage, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusOK)
	if _, err := c.Writer.Write(responseBody); err != nil {
		evidence.RecordDownstreamWriteError()
		return usage, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	if terminalEventType == "" {
		// A [DONE]-only legacy stream was converted into and successfully
		// delivered as a complete non-stream JSON response.
		terminalEventType = "response.completed"
	}
	evidence.RecordForwardedEvent(terminalEventType)
	evidence.Finalize(nil)

	if info == nil || info.ResponsesUsageInfo == nil || info.ResponsesUsageInfo.BuiltInTools == nil {
		return usage, nil
	}
	for _, toolType := range recordResponsesBuiltInToolCalls(info, finalResponse.Tools) {
		logger.LogError(c, fmt.Sprintf("BuiltInTools not found for tool type: %s", toolType))
	}
	return usage, nil
}

func mergeResponsesUsage(usage *dto.Usage, responsesUsage *dto.Usage) {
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

func recordResponsesEncryptedContinuity(c *gin.Context, outputs []dto.ResponsesOutput) {
	for _, output := range outputs {
		if output.Type != "reasoning" {
			continue
		}
		service.RecordResponsesEncryptedContinuity(c, output.ID, output.EncryptedContent)
	}
}

func responsesTerminalStreamError(c *gin.Context, statusCode int, streamResponse dto.ResponsesStreamResponse) *types.NewAPIError {
	var openAIError *types.OpenAIError
	switch streamResponse.Type {
	case "error", "response.error":
		openAIError = dto.GetOpenAIError(streamResponse.Error)
	case "response.failed":
		if streamResponse.Response != nil {
			openAIError = streamResponse.Response.GetOpenAIError()
		}
	default:
		return nil
	}
	if openAIError == nil || openAIError.Message == "" {
		return nil
	}
	// HTTP 200 describes the SSE transport, not whether the request succeeded.
	// Keep context failures actionable for Codex and hide estimator internals.
	if openAIError.Code == "context_length_exceeded" || openAIError.Code == "compaction_input_too_large" {
		openAIError.Code = "context_length_exceeded"
		openAIError.Type = "invalid_request_error"
		openAIError.Message = "Your input exceeds the context window of this model. Please adjust your input and try again."
		statusCode = http.StatusBadRequest
	}
	// Ark maps actionable tool configuration failures to invalid_prompt.
	// Preserve that existing contract even when the SSE transport was HTTP 200;
	// otherwise presentation mistakes the failure for an internal outage.
	if openAIError.Code == "invalid_prompt" && statusCode < http.StatusBadRequest {
		statusCode = http.StatusBadRequest
	}
	apiErr := types.WithOpenAIError(*openAIError, statusCode, types.ErrOptionWithSkipRetry())
	ctx := contextOrBackground(c)
	return service.NormalizeResponsesEncryptedContextMismatch(ctx, apiErr)
}

func responsesStreamUsageSeen(streamResponse dto.ResponsesStreamResponse) bool {
	return streamResponse.Response != nil && streamResponse.Response.Usage != nil
}

func sendResponsesStreamError(c *gin.Context, apiErr *types.NewAPIError) error {
	if apiErr == nil {
		return nil
	}
	// Preserve machine control codes while redacting internal error messages.
	// Generic user presentation would erase codes such as insufficient_quota.
	publicErr := apiErr.Clone()
	service.PresentRelayErrorForProtocolClient(c, publicErr)
	return helper.WriteResponsesStreamError(c, publicErr)
}

func contextOrBackground(c *gin.Context) context.Context {
	if c != nil && c.Request != nil {
		return c.Request.Context()
	}
	return context.Background()
}
