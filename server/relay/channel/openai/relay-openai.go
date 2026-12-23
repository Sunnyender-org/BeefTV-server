package openai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/sjson"
)

func sendStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	if data == "" {
		return nil
	}

	if err := sendRiskVisibleWarningCompletionStreamData(c, info, data); err != nil {
		return err
	}
	if err := sendRiskVisibleWarningStreamData(c, info, data); err != nil {
		return err
	}

	if !forceFormat && !thinkToContent {
		return helper.StringData(c, data)
	}

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &lastStreamResponse); err != nil {
		return err
	}

	if !thinkToContent {
		return helper.ObjectData(c, lastStreamResponse)
	}

	hasThinkingContent := false
	hasContent := false
	var thinkingContent strings.Builder
	for _, choice := range lastStreamResponse.Choices {
		if len(choice.Delta.GetReasoningContent()) > 0 {
			hasThinkingContent = true
			thinkingContent.WriteString(choice.Delta.GetReasoningContent())
		}
		if len(choice.Delta.GetContentString()) > 0 {
			hasContent = true
		}
	}

	// Handle think to content conversion
	if info.ThinkingContentInfo.IsFirstThinkingContent {
		if hasThinkingContent {
			response := lastStreamResponse.Copy()
			for i := range response.Choices {
				// send `think` tag with thinking content
				response.Choices[i].Delta.SetContentString("<think>\n" + thinkingContent.String())
				response.Choices[i].Delta.ReasoningContent = nil
				response.Choices[i].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.IsFirstThinkingContent = false
			info.ThinkingContentInfo.HasSentThinkingContent = true
			return helper.ObjectData(c, response)
		}
	}

	if lastStreamResponse.Choices == nil || len(lastStreamResponse.Choices) == 0 {
		return helper.ObjectData(c, lastStreamResponse)
	}

	// Process each choice
	for i, choice := range lastStreamResponse.Choices {
		// Handle transition from thinking to content
		// only send `</think>` tag when previous thinking content has been sent
		if hasContent && !info.ThinkingContentInfo.SendLastThinkingContent && info.ThinkingContentInfo.HasSentThinkingContent {
			response := lastStreamResponse.Copy()
			for j := range response.Choices {
				response.Choices[j].Delta.SetContentString("\n</think>\n")
				response.Choices[j].Delta.ReasoningContent = nil
				response.Choices[j].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.SendLastThinkingContent = true
			if err := helper.ObjectData(c, response); err != nil {
				return err
			}
		}

		// Convert reasoning content to regular content if any
		if len(choice.Delta.GetReasoningContent()) > 0 {
			lastStreamResponse.Choices[i].Delta.SetContentString(choice.Delta.GetReasoningContent())
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		} else if !hasThinkingContent && !hasContent {
			// flush thinking content
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		}
	}

	return helper.ObjectData(c, lastStreamResponse)
}

func sendRiskVisibleWarningStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string) error {
	if info == nil || info.RelayFormat != types.RelayFormatOpenAI || info.RelayMode != relayconstant.RelayModeChatCompletions {
		return nil
	}
	warning := service.ConsumeRiskVisibleWarning(c)
	if warning == "" {
		return nil
	}

	var base dto.ChatCompletionsStreamResponse
	_ = common.UnmarshalJsonStr(data, &base)
	responseId := base.Id
	if responseId == "" {
		responseId = helper.GetResponseID(c)
	}
	createAt := base.Created
	if createAt == 0 {
		createAt = time.Now().Unix()
	}
	model := base.Model
	if model == "" {
		model = info.UpstreamModelName
	}
	if model == "" {
		model = info.OriginModelName
	}
	warningText := warning + "\n\n"
	warningResponse := &dto.ChatCompletionsStreamResponse{
		Id:                responseId,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: base.SystemFingerprint,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Index: 0,
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: &warningText,
				},
			},
		},
	}
	return helper.ObjectData(c, warningResponse)
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	model := info.UpstreamModelName
	var responseId string
	var createAt int64 = 0
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}
	var streamItems []string // store stream items
	var lastStreamData string
	var secondLastStreamData string // 存储倒数第二个stream data，用于音频模型

	// 检查是否为音频模型
	isAudioModel := strings.Contains(strings.ToLower(model), "audio")

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if lastStreamData != "" {
			if err := HandleStreamFormat(c, info, lastStreamData, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
				common.SysLog("error handling stream format: " + err.Error())
				sr.Error(err)
			}
		}
		if len(data) > 0 {
			// 对音频模型，保存倒数第二个stream data
			if isAudioModel && lastStreamData != "" {
				secondLastStreamData = lastStreamData
			}

			lastStreamData = data
			streamItems = append(streamItems, data)
		}
	})
	if lastStreamData == "" {
		endReason := relaycommon.StreamEndReasonNone
		if info.StreamStatus != nil {
			endReason = info.StreamStatus.EndReason
		}
		if endReason == relaycommon.StreamEndReasonClientGone || endReason == relaycommon.StreamEndReasonPingFail {
			cause := info.StreamStatus.EndError
			if cause == nil {
				cause = context.Canceled
			}
			return nil, types.NewErrorWithStatusCode(
				cause,
				service.RelayErrorCodeClientDisconnected,
				499,
				types.ErrOptionWithSkipRetry(),
			)
		}
		return nil, types.NewOpenAIError(
			fmt.Errorf("empty stream response from upstream, end_reason=%s", endReason),
			types.ErrorCodeEmptyResponse,
			http.StatusBadGateway,
		)
	}
	downstreamDisconnected := info.StreamStatus != nil &&
		(info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone ||
			info.StreamStatus.EndReason == relaycommon.StreamEndReasonPingFail)
	if info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() && !downstreamDisconnected {
		streamErr := info.StreamStatus.EndError
		if streamErr == nil {
			streamErr = fmt.Errorf("upstream stream interrupted, end_reason=%s", info.StreamStatus.EndReason)
		}
		return nil, types.NewOpenAIError(
			streamErr,
			types.ErrorCodeReadResponseBodyFailed,
			http.StatusBadGateway,
		)
	}

	// 对音频模型，从倒数第二个stream data中提取usage信息
	if isAudioModel && secondLastStreamData != "" {
		var streamResp struct {
			Usage *dto.Usage `json:"usage"`
		}
		err := common.Unmarshal([]byte(secondLastStreamData), &streamResp)
		if err == nil && streamResp.Usage != nil && service.ValidUsage(streamResp.Usage) {
			usage = streamResp.Usage
			containStreamUsage = true

			if common.DebugEnabled {
				logger.LogDebug(c, fmt.Sprintf("Audio model usage extracted from second last SSE: PromptTokens=%d, CompletionTokens=%d, TotalTokens=%d, InputTokens=%d, OutputTokens=%d",
					usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens,
					usage.InputTokens, usage.OutputTokens))
			}
		}
	}

	// 处理最后的响应
	shouldSendLastResp := true
	if err := handleLastResponse(lastStreamData, &responseId, &createAt, &systemFingerprint, &model, &usage,
		&containStreamUsage, info, &shouldSendLastResp); err != nil {
		logger.LogError(c, fmt.Sprintf("error handling last response: %s, lastStreamData: [%s]", err.Error(), lastStreamData))
	}
	for _, item := range streamItems {
		var chunk dto.ChatCompletionsStreamResponse
		if common.Unmarshal(common.StringToByteSlice(item), &chunk) != nil {
			continue
		}
	}

	if !downstreamDisconnected && info.RelayFormat == types.RelayFormatOpenAI {
		if shouldSendLastResp {
			_ = sendStreamData(c, info, lastStreamData, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent)
		}
	}

	// 处理token计算
	if err := processTokens(info.RelayMode, streamItems, &responseTextBuilder, &toolCount); err != nil {
		logger.LogError(c, "error processing tokens: "+err.Error())
	}

	if !containStreamUsage {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}

	applyUsagePostProcessing(info, usage, common.StringToByteSlice(lastStreamData))

	// Downstream disconnected after receiving partial output: still return
	// computed usage for billing so early disconnects cannot bypass charges,
	// without writing a fabricated [DONE] terminator.
	if downstreamDisconnected {
		return usage, nil
	}

	HandleFinalResponse(c, info, lastStreamData, responseId, createAt, model, systemFingerprint, usage, containStreamUsage)

	return usage, nil
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	var simpleResponse dto.OpenAITextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	if common.DebugEnabled {
		println("upstream response body:", string(responseBody))
	}
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, fmt.Sprintf("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	helper.ObserveAnalyticsTerminal(c, string(responseBody))
	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := simpleResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	for _, choice := range simpleResponse.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
			break
		}
	}

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	usageModified := false
	if simpleResponse.Usage.PromptTokens == 0 {
		completionTokens := simpleResponse.Usage.CompletionTokens
		if completionTokens == 0 {
			for _, choice := range simpleResponse.Choices {
				ctkm := service.CountTextToken(choice.Message.StringContent()+choice.Message.ReasoningContent+choice.Message.Reasoning, info.UpstreamModelName)
				completionTokens += ctkm
			}
		}
		simpleResponse.Usage = dto.Usage{
			PromptTokens:     info.GetEstimatePromptTokens(),
			CompletionTokens: completionTokens,
			TotalTokens:      info.GetEstimatePromptTokens() + completionTokens,
		}
		usageModified = true
	}

	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			var bodyMap map[string]interface{}
			err = common.Unmarshal(responseBody, &bodyMap)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			bodyMap["usage"] = simpleResponse.Usage
			responseBody, _ = common.Marshal(bodyMap)
		}
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		}
		if info.RelayMode == relayconstant.RelayModeChatCompletions {
			warning := service.ConsumeRiskVisibleWarning(c)
			if warning != "" {
				responseBody, err = prependRiskVisibleWarningToOpenAIChatResponseBody(responseBody, warning)
				if err != nil {
					return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
				}
			}
		} else if info.RelayMode == relayconstant.RelayModeCompletions {
			warning := service.ConsumeRiskVisibleWarning(c)
			if warning != "" {
				responseBody, err = prependRiskVisibleWarningToCompletionResponseBody(responseBody, warning)
				if err != nil {
					return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
				}
			}
		}
	case types.RelayFormatClaude:
		claudeResp := service.ResponseOpenAI2Claude(&simpleResponse, info)
		claudeRespStr, err := common.Marshal(claudeResp)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		geminiResp := service.ResponseOpenAI2Gemini(&simpleResponse, info)
		geminiRespStr, err := common.Marshal(geminiResp)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &simpleResponse.Usage, nil
}

func prependRiskVisibleWarningToOpenAIChatResponseBody(responseBody []byte, warning string) ([]byte, error) {
	warning = strings.TrimSpace(warning)
	if warning == "" {
		return responseBody, nil
	}
	var bodyMap map[string]any
	if err := common.Unmarshal(responseBody, &bodyMap); err != nil {
		return nil, err
	}
	choices, ok := bodyMap["choices"].([]any)
	if !ok || len(choices) == 0 {
		return responseBody, nil
	}
	prefix := warning + "\n\n"
	for _, choice := range choices {
		choiceMap, ok := choice.(map[string]any)
		if !ok {
			continue
		}
		message, ok := choiceMap["message"].(map[string]any)
		if !ok {
			continue
		}
		switch content := message["content"].(type) {
		case string:
			message["content"] = prefix + content
		case nil:
			message["content"] = strings.TrimSpace(warning)
		case []any:
			message["content"] = append([]any{map[string]any{
				"type": "text",
				"text": prefix,
			}}, content...)
		default:
			message["content"] = prefix + fmt.Sprintf("%v", content)
		}
	}
	return common.Marshal(bodyMap)
}

func streamTTSResponse(c *gin.Context, resp *http.Response) {
	c.Writer.WriteHeaderNow()

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		logger.LogWarn(c, "streaming not supported")
		_, err := io.Copy(c.Writer, resp.Body)
		if err != nil {
			logger.LogWarn(c, err.Error())
		}
		return
	}

	buffer := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buffer)
		//logger.LogInfo(c, fmt.Sprintf("streamTTSResponse read %d bytes", n))
		if n > 0 {
			if _, writeErr := c.Writer.Write(buffer[:n]); writeErr != nil {
				logger.LogError(c, writeErr.Error())
				break
			}
			flusher.Flush()
		}
		if err != nil {
			if err != io.EOF {
				logger.LogError(c, err.Error())
			}
			break
		}
	}
}

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs

	clientClosed := make(chan struct{})
	targetClosed := make(chan struct{})
	sendChan := make(chan []byte, 100)
	receiveChan := make(chan []byte, 100)
	errChan := make(chan error, 2)

	usage := &dto.RealtimeUsage{}
	localUsage := &dto.RealtimeUsage{}
	sumUsage := &dto.RealtimeUsage{}

	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in client reader: %v", r)
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := clientConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						errChan <- fmt.Errorf("error reading from client: %v", err)
					}
					close(clientClosed)
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}

				if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdate {
					if realtimeEvent.Session != nil {
						if realtimeEvent.Session.Tools != nil {
							info.RealtimeTools = realtimeEvent.Session.Tools
						}
					}
				}

				textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
				if err != nil {
					errChan <- fmt.Errorf("error counting text token: %v", err)
					return
				}
				logger.LogInfo(c, fmt.Sprintf("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
				localUsage.TotalTokens += textToken + audioToken
				localUsage.InputTokens += textToken + audioToken
				localUsage.InputTokenDetails.TextTokens += textToken
				localUsage.InputTokenDetails.AudioTokens += audioToken

				err = helper.WssString(c, targetConn, string(message))
				if err != nil {
					errChan <- fmt.Errorf("error writing to target: %v", err)
					return
				}

				select {
				case sendChan <- message:
				default:
				}
			}
		}
	})

	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in target reader: %v", r)
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := targetConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						errChan <- fmt.Errorf("error reading from target: %v", err)
					}
					close(targetClosed)
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}

				if realtimeEvent.Type == dto.RealtimeEventTypeResponseDone {
					realtimeUsage := realtimeEvent.Response.Usage
					if realtimeUsage != nil {
						usage.TotalTokens += realtimeUsage.TotalTokens
						usage.InputTokens += realtimeUsage.InputTokens
						usage.OutputTokens += realtimeUsage.OutputTokens
						usage.InputTokenDetails.AudioTokens += realtimeUsage.InputTokenDetails.AudioTokens
						usage.InputTokenDetails.CachedTokens += realtimeUsage.InputTokenDetails.CachedTokens
						usage.InputTokenDetails.TextTokens += realtimeUsage.InputTokenDetails.TextTokens
						usage.OutputTokenDetails.AudioTokens += realtimeUsage.OutputTokenDetails.AudioTokens
						usage.OutputTokenDetails.TextTokens += realtimeUsage.OutputTokenDetails.TextTokens
						err := preConsumeUsage(c, info, usage, sumUsage)
						if err != nil {
							errChan <- fmt.Errorf("error consume usage: %v", err)
							return
						}
						// 本次计费完成，清除
						usage = &dto.RealtimeUsage{}

						localUsage = &dto.RealtimeUsage{}
					} else {
						textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
						if err != nil {
							errChan <- fmt.Errorf("error counting text token: %v", err)
							return
						}
						logger.LogInfo(c, fmt.Sprintf("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
						localUsage.TotalTokens += textToken + audioToken
						info.IsFirstRequest = false
						localUsage.InputTokens += textToken + audioToken
						localUsage.InputTokenDetails.TextTokens += textToken
						localUsage.InputTokenDetails.AudioTokens += audioToken
						err = preConsumeUsage(c, info, localUsage, sumUsage)
						if err != nil {
							errChan <- fmt.Errorf("error consume usage: %v", err)
							return
						}
						// 本次计费完成，清除
						localUsage = &dto.RealtimeUsage{}
						// print now usage
					}
					logger.LogInfo(c, fmt.Sprintf("realtime streaming sumUsage: %v", sumUsage))
					logger.LogInfo(c, fmt.Sprintf("realtime streaming localUsage: %v", localUsage))
					logger.LogInfo(c, fmt.Sprintf("realtime streaming localUsage: %v", localUsage))

				} else if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdated || realtimeEvent.Type == dto.RealtimeEventTypeSessionCreated {
					realtimeSession := realtimeEvent.Session
					if realtimeSession != nil {
						// update audio format
						info.InputAudioFormat = common.GetStringIfEmpty(realtimeSession.InputAudioFormat, info.InputAudioFormat)
						info.OutputAudioFormat = common.GetStringIfEmpty(realtimeSession.OutputAudioFormat, info.OutputAudioFormat)
					}
				} else {
					textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
					if err != nil {
						errChan <- fmt.Errorf("error counting text token: %v", err)
						return
					}
					logger.LogInfo(c, fmt.Sprintf("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
					localUsage.TotalTokens += textToken + audioToken
					localUsage.OutputTokens += textToken + audioToken
					localUsage.OutputTokenDetails.TextTokens += textToken
					localUsage.OutputTokenDetails.AudioTokens += audioToken
				}

				err = helper.WssString(c, clientConn, string(message))
				if err != nil {
					errChan <- fmt.Errorf("error writing to client: %v", err)
					return
				}

				recordRealtimeAnalyticsSuccess(c, info, message)

				select {
				case receiveChan <- message:
				default:
				}
			}
		}
	})

	select {
	case <-clientClosed:
	case <-targetClosed:
	case err := <-errChan:
		//return service.OpenAIErrorWrapper(err, "realtime_error", http.StatusInternalServerError), nil
		logger.LogError(c, "realtime error: "+err.Error())
	case <-c.Done():
	}

	if usage.TotalTokens != 0 {
		_ = preConsumeUsage(c, info, usage, sumUsage)
	}

	if localUsage.TotalTokens != 0 {
		_ = preConsumeUsage(c, info, localUsage, sumUsage)
	}

	// check usage total tokens, if 0, use local usage

	return nil, sumUsage
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) error {
	if usage == nil || totalUsage == nil {
		return fmt.Errorf("invalid usage pointer")
	}

	totalUsage.TotalTokens += usage.TotalTokens
	totalUsage.InputTokens += usage.InputTokens
	totalUsage.OutputTokens += usage.OutputTokens
	totalUsage.InputTokenDetails.CachedTokens += usage.InputTokenDetails.CachedTokens
	totalUsage.InputTokenDetails.TextTokens += usage.InputTokenDetails.TextTokens
	totalUsage.InputTokenDetails.AudioTokens += usage.InputTokenDetails.AudioTokens
	totalUsage.OutputTokenDetails.TextTokens += usage.OutputTokenDetails.TextTokens
	totalUsage.OutputTokenDetails.AudioTokens += usage.OutputTokenDetails.AudioTokens
	// clear usage
	err := service.PreWssConsumeQuota(ctx, info, usage)
	return err
}

func OpenaiHandlerWithUsage(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, resp)
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	if msg := summarizeNonJSONUpstreamBody(responseBody); msg != "" {
		return nil, types.NewOpenAIError(errors.New(msg), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}

	var usageResp dto.SimpleResponse
	err = common.Unmarshal(responseBody, &usageResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// Validate image-generation / image-edit responses BEFORE piping bytes
	// to the client. Some 3rd-party OpenAI-compatible upstreams (e.g. the
	// china.claudecoder.me relay on channel 119) return HTTP 200 with
	// `{ data: [{ revised_prompt: "..." }] }` and NO url/b64_json when the
	// underlying image generation soft-fails. Without this check the relay
	// silently bills the user (image_handler.go billing fires on success
	// path) and the playground shows only metadata text. The gpt_image
	// dedicated bridge (channel type 59) already fail-fasts on missing
	// image output via ParseImageSSE; mirror that contract for plain
	// OpenAI-compatible channels.
	usageResponseBody := responseBody
	if service.DirectImageMedia(c) && (info.RelayMode == relayconstant.RelayModeImagesGenerations || info.RelayMode == relayconstant.RelayModeImagesEdits) {
		if service.ShouldUseDirectImageDelivery(c, info) && service.IsDirectImageDeliveryBody(responseBody) {
			if validateErr := service.ValidateDirectImageResponse(responseBody); validateErr != nil {
				return nil, types.NewOpenAIError(validateErr, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			info.DirectImageDelivery = true
		} else {
			normalized, normalizeErr := service.NormalizeDirectImageResponse(c.Request.Context(), info.RequestId, responseBody)
			if normalizeErr != nil {
				return nil, types.NewOpenAIError(normalizeErr, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			responseBody = normalized
		}
		service.CaptureDirectImageAudit(c, responseBody)
	}
	stableRequired := false
	if !service.DirectImageMedia(c) && (info.RelayMode == relayconstant.RelayModeImagesGenerations ||
		info.RelayMode == relayconstant.RelayModeImagesEdits) {
		stableRequired = c.GetHeader("X-BeefAPI-Require-Stable-Image") == "1" && info.TokenGroup == "workbuddy" && service.IsImageRedirectMode(service.ImageDeliveryMode())
		var imageResp dto.ImageResponse
		// `usageResp` already unmarshalled the body above; if it parsed,
		// the body is valid JSON. This second unmarshal narrows to the
		// image-response shape — if it succeeds we have enough fields to
		// validate, if it fails (extremely unlikely after the first pass)
		// we leave validation off and pipe the body as before so we don't
		// block on schema drift.
		if jsonErr := common.Unmarshal(responseBody, &imageResp); jsonErr == nil {
			if stableRequired && len(imageResp.Data) != 1 {
				return nil, stableImageDeliveryError("stable image response must contain exactly one image")
			}
			hasImage := false
			for _, d := range imageResp.Data {
				// TrimSpace defends against a misbehaving relay returning
				// whitespace-only url/b64 placeholders; the gpt_image
				// dedicated bridge does the equivalent inside ParseImageSSE.
				if strings.TrimSpace(d.Url) != "" || strings.TrimSpace(d.B64Json) != "" {
					hasImage = true
					break
				}
			}
			if !hasImage {
				// Bytes have NOT been streamed yet — image_handler.go's
				// caller sees this error and skips PostTextConsumeQuota,
				// so the user is not charged for a no-image response.
				// Channel selection will also retry on another channel
				// per the existing retry policy for ErrorCodeBadResponse.
				if stableRequired {
					return nil, stableImageDeliveryError("stable image response contains no image data")
				}
				return nil, types.NewOpenAIError(
					errors.New("upstream returned no image data (only revised_prompt/metadata)"),
					types.ErrorCodeBadResponse,
					http.StatusBadGateway,
				)
			}
			directDelivery := !stableRequired && service.ShouldUseDirectImageDelivery(c, info) && service.IsDirectImageDeliveryBody(responseBody)
			if directDelivery {
				info.DirectImageDelivery = true
				c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
			} else if pref, prefErr := service.ImageDeliveryPreference(c); prefErr == nil && pref != "" {
				c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
			}
			stabilizeCtx, cancelStabilize := service.StableOpenAIImageContext(service.WithImageTransferRequest(c.Request.Context(), info.RequestId))
			defer cancelStabilize()
			var (
				isRedirect           bool
				redirectPublicBase   string
				redirectPublicBaseOK bool
				stabilizedBatch      []service.StabilizedImageURLResult
			)
			if !stableRequired && !directDelivery {
				isRedirect = service.IsImageRedirectMode(service.ImageDeliveryMode())
				if isRedirect {
					redirectPublicBase, redirectPublicBaseOK = stableImagePublicBase(system_setting.ServerAddress)
					if redirectPublicBaseOK {
						batchURLs := make([]string, len(imageResp.Data))
						for i, item := range imageResp.Data {
							batchURLs[i] = item.Url
						}
						stabilizedBatch = service.StabilizeOpenAIImageURLs(stabilizeCtx, batchURLs, nil)
					}
				}
			}
			if !directDelivery {
				for index, data := range imageResp.Data {
					imageURL := strings.TrimSpace(data.Url)
					encoded := strings.TrimSpace(data.B64Json)
					if stableRequired && imageURL == "" && encoded == "" {
						return nil, stableImageDeliveryError("stable image response item contains no image bytes")
					}
					if stableRequired && encoded != "" {
						if validateErr := validateStableImageBase64(encoded); validateErr != nil {
							return nil, stableImageDeliveryError("stable inline image response is invalid")
						}
						if rewritten, rewriteErr := sjson.DeleteBytes(responseBody, fmt.Sprintf("data.%d.url", index)); rewriteErr == nil {
							responseBody = rewritten
							continue
						}
						return nil, stableImageDeliveryError("stable inline image response could not be normalized")
					}
					if stableRequired && strings.HasPrefix(strings.ToLower(imageURL), "data:image/") {
						comma := strings.IndexByte(imageURL, ',')
						if comma < 0 || len(strings.TrimSpace(imageURL[comma+1:])) > base64.StdEncoding.EncodedLen(int(service.MaxStableOpenAIImageBytes)) {
							return nil, stableImageDeliveryError("stable inline image response is invalid")
						}
						inline, _, inlineErr := parseLegacyResponsesImageDataURL(imageURL)
						if inlineErr != nil || validateStableImageBase64(inline) != nil {
							return nil, stableImageDeliveryError("stable inline image response is invalid")
						}
						rewritten, rewriteErr := sjson.SetBytes(responseBody, fmt.Sprintf("data.%d.b64_json", index), inline)
						if rewriteErr == nil {
							rewritten, rewriteErr = sjson.DeleteBytes(rewritten, fmt.Sprintf("data.%d.url", index))
						}
						if rewriteErr != nil {
							return nil, stableImageDeliveryError("stable inline image response could not be normalized")
						}
						responseBody = rewritten
						continue
					}
					if strings.HasPrefix(strings.ToLower(imageURL), "https://") {
						if stableRequired {
							body, _, handled, fetchErr := service.FetchStableOpenAIImageURL(stabilizeCtx, imageURL)
							if handled && fetchErr == nil && len(body) > 0 {
								rewritten, rewriteErr := sjson.SetBytes(responseBody, fmt.Sprintf("data.%d.b64_json", index), base64.StdEncoding.EncodeToString(body))
								if rewriteErr == nil {
									rewritten, rewriteErr = sjson.DeleteBytes(rewritten, fmt.Sprintf("data.%d.url", index))
								}
								if rewriteErr == nil {
									responseBody = rewritten
									continue
								}
							}
							return nil, stableImageDeliveryError("stable image delivery is temporarily unavailable")
						}
						// In redirect mode, own and verify the bytes before returning a
						// stable BeefAPI capability URL. Ordinary clients preserve their
						// provider URL on failure.
						if isRedirect {
							if !redirectPublicBaseOK {
								continue
							}
							res := stabilizedBatch[index]
							if res.Handled && res.Err == nil && res.Token != "" {
								stableURL := redirectPublicBase + "/v1/images/proxy?t=" + url.QueryEscape(res.Token)
								if rewritten, rewriteErr := sjson.SetBytes(responseBody, fmt.Sprintf("data.%d.url", index), stableURL); rewriteErr == nil {
									responseBody = rewritten
									if c.GetString(service.SyncImageAuditResultContextKey) == "" {
										c.Set(service.SyncImageAuditResultContextKey, res.Token)
									}
								}
							}
							continue
						}
						// Shadow mode must never rewrite or delay the user response.
						_, _ = service.ShadowOpenAIImageURL(imageURL)
						continue
					}
					if imageURL != "" && stableRequired {
						return nil, stableImageDeliveryError("stable image delivery requires HTTPS or inline image bytes")
					}
					if encoded != "" {
						// Some compatible providers return inline bytes even when URL was requested.
						_, _ = service.ShadowOpenAIImageBase64(encoded)
					}
				}
			}
		} else if stableRequired {
			return nil, stableImageDeliveryError("stable image response could not be decoded")
		}
	}

	// Strip gateway-internal attribution fields before writing any image response.
	if info != nil && info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeOpenAI &&
		service.ResolveSelfHostedUtilityOpenAIModel(info.OriginModelName, info.UpstreamModelName) != "" &&
		service.ValidateSelfHostedOpenAIBaseURL(info.ChannelBaseUrl) == nil {
		responseBody = service.StripSelfHostedInternalJSONFields(responseBody)
	}

	// 写入新的 response body. WorkBuddy's stable contract owns settlement:
	// a downstream delivery failure must not be reported as successful usage.
	if stableRequired {
		if writeErr := service.IOCopyBytes(c, resp, responseBody); writeErr != nil {
			return nil, stableImageDeliveryWriteError(writeErr)
		}
	} else {
		service.IOCopyBytesGracefully(c, resp, responseBody)
	}

	// Once we've written to the client, we should not return errors anymore
	// because the upstream has already consumed resources and returned content
	// We should still perform billing even if parsing fails
	// format
	if usageResp.InputTokens > 0 {
		usageResp.PromptTokens += usageResp.InputTokens
	}
	if usageResp.OutputTokens > 0 {
		usageResp.CompletionTokens += usageResp.OutputTokens
	}
	if usageResp.InputTokensDetails != nil {
		usageResp.PromptTokensDetails.ImageTokens += usageResp.InputTokensDetails.ImageTokens
		usageResp.PromptTokensDetails.TextTokens += usageResp.InputTokensDetails.TextTokens
	}
	applyUsagePostProcessing(info, &usageResp.Usage, usageResponseBody)
	return &usageResp.Usage, nil
}

func stableImageDeliveryError(message string) *types.NewAPIError {
	return types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponse, http.StatusFailedDependency, types.ErrOptionWithSkipRetry())
}

// IOCopyBytes copies an in-memory buffer to the downstream response writer.
// Its error cannot originate from the upstream; error text and context state
// need not identify a socket disconnect (for example, a short writer).
func stableImageDeliveryWriteError(writeErr error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("stable image response could not be delivered: %w", writeErr),
		service.RelayErrorCodeClientDisconnected,
		499,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func stableImagePublicBase(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || !service.ValidImagePublicBaseSchemeAndHost(parsed) {
		return "", false
	}
	return parsed.String(), true
}

func validateStableImageBase64(encoded string) error {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" || len(encoded) > base64.StdEncoding.EncodedLen(int(service.MaxStableOpenAIImageBytes)) {
		return fmt.Errorf("stable image base64 is empty or oversized")
	}
	decoded, err := io.ReadAll(io.LimitReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)), service.MaxStableOpenAIImageBytes+1))
	if err != nil || len(decoded) == 0 || int64(len(decoded)) > service.MaxStableOpenAIImageBytes {
		return fmt.Errorf("stable image base64 is invalid")
	}
	if _, err := imagefetch.Validate(decoded); err != nil {
		return fmt.Errorf("stable image base64 is not a decodable supported image")
	}
	return nil
}

func summarizeNonJSONUpstreamBody(body []byte) string {
	s := strings.TrimSpace(string(body))
	if s == "" {
		return ""
	}
	trimmed := strings.TrimLeft(s, " \t\r\n\ufeff")
	lowerTrimmed := strings.ToLower(trimmed)
	if strings.HasPrefix(lowerTrimmed, "<!doctype") ||
		strings.HasPrefix(lowerTrimmed, "<html") ||
		strings.HasPrefix(lowerTrimmed, "<?xml") ||
		strings.HasPrefix(lowerTrimmed, "<") {
		return "upstream returned non-JSON response (HTML page; likely a reverse-proxy / Cloudflare block or upstream fallback)"
	}
	return ""
}

func applyUsagePostProcessing(info *relaycommon.RelayInfo, usage *dto.Usage, responseBody []byte) {
	if info == nil || usage == nil {
		return
	}

	applyWandUsage(info, usage, responseBody)

	switch info.ChannelType {
	case constant.ChannelTypeDeepSeek:
		if usage.PromptTokensDetails.CachedTokens == 0 && usage.PromptCacheHitTokens != 0 {
			usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
		}
	case constant.ChannelTypeZhipu_v4:
		// 智普的cached_tokens在标准位置: usage.prompt_tokens_details.cached_tokens
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
			} else if cachedTokens, ok := extractCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if usage.PromptCacheHitTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
			}
		}
	case constant.ChannelTypeMoonshot:
		// Moonshot的cached_tokens在非标准位置: choices[].usage.cached_tokens
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
			} else if cachedTokens, ok := extractMoonshotCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if cachedTokens, ok := extractCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if usage.PromptCacheHitTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
			}
		}
	case constant.ChannelTypeOpenAI:
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if cachedTokens, ok := extractLlamaCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			}
		}
	}
}

func extractCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Usage struct {
			PromptTokensDetails struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CachedTokens         *int `json:"cached_tokens"`
			PromptCacheHitTokens *int `json:"prompt_cache_hit_tokens"`
		} `json:"usage"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	if payload.Usage.PromptTokensDetails.CachedTokens != nil {
		return *payload.Usage.PromptTokensDetails.CachedTokens, true
	}
	if payload.Usage.CachedTokens != nil {
		return *payload.Usage.CachedTokens, true
	}
	if payload.Usage.PromptCacheHitTokens != nil {
		return *payload.Usage.PromptCacheHitTokens, true
	}
	return 0, false
}

// extractMoonshotCachedTokensFromBody 从Moonshot的非标准位置提取cached_tokens
// Moonshot的流式响应格式: {"choices":[{"usage":{"cached_tokens":111}}]}
func extractMoonshotCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Choices []struct {
			Usage struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"usage"`
		} `json:"choices"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	// 遍历choices查找cached_tokens
	for _, choice := range payload.Choices {
		if choice.Usage.CachedTokens != nil && *choice.Usage.CachedTokens > 0 {
			return *choice.Usage.CachedTokens, true
		}
	}

	return 0, false
}

// extractLlamaCachedTokensFromBody 从llama.cpp的非标准位置提取cache_n
func extractLlamaCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Timings struct {
			CachedTokens *int `json:"cache_n"`
		} `json:"timings"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	if payload.Timings.CachedTokens == nil {
		return 0, false
	}
	return *payload.Timings.CachedTokens, true
}
