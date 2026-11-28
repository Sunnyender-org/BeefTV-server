package relay

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
)

func TextHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)

	textReq, ok := info.Request.(*dto.GeneralOpenAIRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected dto.GeneralOpenAIRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	resetChatStreamModeForAttempt(c, info, textReq)

	request, err := common.DeepCopy(textReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to GeneralOpenAIRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	if request.WebSearchOptions != nil {
		c.Set("chat_completion_web_search_context_size", request.WebSearchOptions.SearchContextSize)
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	includeUsage := true
	// 判断用户是否需要返回使用情况
	if request.StreamOptions != nil {
		includeUsage = request.StreamOptions.IncludeUsage
	}

	// 如果不支持StreamOptions，将StreamOptions设置为nil
	if !info.SupportStreamOptions || !lo.FromPtrOr(request.Stream, false) {
		request.StreamOptions = nil
	} else {
		// 如果支持StreamOptions，且请求中没有设置StreamOptions，根据配置文件设置StreamOptions
		if constant.ForceStreamOption {
			request.StreamOptions = &dto.StreamOptions{
				IncludeUsage: true,
			}
		}
	}

	info.ShouldIncludeUsage = includeUsage

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	passThroughGlobal := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	if shouldUseChatCompletionsViaResponses(info, passThroughGlobal) {
		applySystemPromptIfNeeded(c, info, request)
		usage, newApiErr := chatCompletionsViaResponses(c, info, adaptor, request)
		if newApiErr != nil {
			return newApiErr
		}

		var containAudioTokens = usage.CompletionTokenDetails.AudioTokens > 0 || usage.PromptTokensDetails.AudioTokens > 0
		var containsAudioRatios = ratio_setting.ContainsAudioRatio(info.OriginModelName) || ratio_setting.ContainsAudioCompletionRatio(info.OriginModelName)

		if containAudioTokens && containsAudioRatios {
			service.PostAudioConsumeQuota(c, info, usage, "")
		} else {
			service.PostTextConsumeQuota(c, info, usage, nil)
		}
		return nil
	}

	// Phase 2.6 defensive strip: 走到此处 = 不经 chatCompletionsViaResponses 的
	// 普通 Chat Completions 路径。除 *-search-preview 系列外，上游 OpenAI 兼容
	// endpoint 不接受 web_search_options，硬透传会被上游 400。
	// 前端在 toggle 联网时基于 NATIVE_WEB_SEARCH_PATTERNS 已发该字段，这里兜底
	// 防御：只放行 *-search-preview，其他 chat 模型剥掉避免上游报错。
	// Anthropic 走 claude_handler.go（独立路径，不受影响）。
	//
	// 已知 gap (Codex review gated_auto): pass-through 模式 (PassThroughRequestEnabled
	// 或 channel PassThroughBodyEnabled) 下，下面 requestBody 用 common.GetBodyStorage
	// 原始字节透传，本 strip 改的是 request struct 不进 wire。pass-through 本质
	// "客户自负" 模式 — 客户主动开 pass-through 就接受字段透传后果，不强行兜底。
	if request.WebSearchOptions != nil &&
		!strings.Contains(strings.ToLower(info.OriginModelName), "-search-preview") {
		request.WebSearchOptions = nil
	}

	var requestBody io.Reader

	// OpenAI Chat and Claude Messages have different tool, system and cache formats.
	// A body passthrough flag must not bypass the required Claude conversion.
	if (passThroughGlobal || info.ChannelSetting.PassThroughBodyEnabled) && info.ApiType != constant.APITypeAnthropic {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		bodyBytes, err := storage.Bytes()
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		bodyBytes, err = service.ApplyOpenAISafetyIdentifier(c, info, bodyBytes)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		bodyBytes, err = relaycommon.SanitizeUnsupportedModelParams(bodyBytes, info)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		logCompatibleRequestBodyIfAllowed(c, "requestBody", bodyBytes)
		requestBody = bytes.NewBuffer(bodyBytes)
	} else {
		convertedRequest, err := adaptor.ConvertOpenAIRequest(c, info, request)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

		if info.ChannelSetting.SystemPrompt != "" {
			// 如果有系统提示，则将其添加到请求中
			request, ok := convertedRequest.(*dto.GeneralOpenAIRequest)
			if ok {
				containSystemPrompt := false
				for _, message := range request.Messages {
					if message.Role == request.GetSystemRoleName() {
						containSystemPrompt = true
						break
					}
				}
				if !containSystemPrompt {
					// 如果没有系统提示，则添加系统提示
					systemMessage := dto.Message{
						Role:    request.GetSystemRoleName(),
						Content: info.ChannelSetting.SystemPrompt,
					}
					request.Messages = append([]dto.Message{systemMessage}, request.Messages...)
				} else if info.ChannelSetting.SystemPromptOverride {
					common.SetContextKey(c, constant.ContextKeySystemPromptOverride, true)
					// 如果有系统提示，且允许覆盖，则拼接到前面
					for i, message := range request.Messages {
						if message.Role == request.GetSystemRoleName() {
							if message.IsStringContent() {
								request.Messages[i].SetStringContent(info.ChannelSetting.SystemPrompt + "\n" + message.StringContent())
							} else {
								contents := message.ParseContent()
								contents = append([]dto.MediaContent{
									{
										Type: dto.ContentTypeText,
										Text: info.ChannelSetting.SystemPrompt,
									},
								}, contents...)
								request.Messages[i].Content = contents
							}
							break
						}
					}
				}
			}
		}

		jsonData, err := common.Marshal(convertedRequest)
		if err != nil {
			return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
		}

		// remove disabled fields for OpenAI API
		jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		jsonData, err = service.ApplyOpenAISafetyIdentifier(c, info, jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// apply param override
		if len(info.ParamOverride) > 0 {
			jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
			if err != nil {
				return newAPIErrorFromParamOverride(err)
			}
		}
		jsonData, err = relaycommon.SanitizeUnsupportedModelParams(jsonData, info)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if err := syncCPACodexChatStreamModeFromFinalPayload(info, jsonData); err != nil {
			return types.NewError(err, types.ErrorCodeChannelParamOverrideInvalid, types.ErrOptionWithSkipRetry())
		}

		logCompatibleRequestBodyIfAllowed(c, "text request body", jsonData)

		requestBody = bytes.NewBuffer(jsonData)
	}

	var httpResp *http.Response
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)
		info.IsStream = info.IsStream || strings.HasPrefix(httpResp.Header.Get("Content-Type"), "text/event-stream")
		if httpResp.StatusCode != http.StatusOK {
			newApiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			// reset status code 重置状态码
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return newApiErr
		}
	}

	if apiErr := probeOpenAIPreOutput(c, info, httpResp); apiErr != nil {
		return apiErr
	}
	usage, newApiErr := adaptor.DoResponse(c, httpResp, info)
	if newApiErr != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newApiErr, statusCodeMappingStr)
		return newApiErr
	}

	var containAudioTokens = usage.(*dto.Usage).CompletionTokenDetails.AudioTokens > 0 || usage.(*dto.Usage).PromptTokensDetails.AudioTokens > 0
	var containsAudioRatios = ratio_setting.ContainsAudioRatio(info.OriginModelName) || ratio_setting.ContainsAudioCompletionRatio(info.OriginModelName)

	if containAudioTokens && containsAudioRatios {
		service.PostAudioConsumeQuota(c, info, usage.(*dto.Usage), "")
	} else {
		service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), nil)
	}
	return nil
}

func syncCPACodexChatStreamModeFromFinalPayload(info *relaycommon.RelayInfo, payload []byte) error {
	if info == nil ||
		info.RelayMode != relayconstant.RelayModeChatCompletions ||
		info.ChannelType != constant.ChannelTypeCodex ||
		!info.ChannelSetting.UsesCodexCPAExecutionEngine() {
		return nil
	}

	var finalRequest struct {
		Stream *bool `json:"stream"`
	}
	if err := common.Unmarshal(payload, &finalRequest); err != nil {
		return fmt.Errorf("invalid CPA Codex Chat stream override: %w", err)
	}
	finalStream := finalRequest.Stream != nil && *finalRequest.Stream
	info.IsStream = finalStream
	info.ClientWantsStream = finalStream
	return nil
}

func resetChatStreamModeForAttempt(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) {
	if info == nil || request == nil || info.RelayMode != relayconstant.RelayModeChatCompletions {
		return
	}
	clientStream := lo.FromPtrOr(request.Stream, false)
	info.IsStream = clientStream
	info.ClientWantsStream = clientStream
	if c != nil {
		common.SetContextKey(c, constant.ContextKeyIsStream, clientStream)
	}
}

func shouldUseChatCompletionsViaResponses(info *relaycommon.RelayInfo, passThroughGlobal bool) bool {
	if info == nil || info.RelayMode != relayconstant.RelayModeChatCompletions {
		return false
	}
	if info.ChannelType == constant.ChannelTypeCodex {
		// CPA owns both sides of the Chat compatibility contract. Legacy Codex
		// engines still need BeefAPI's Chat -> Responses bridge.
		return !info.ChannelSetting.UsesCodexCPAExecutionEngine()
	}
	return !passThroughGlobal &&
		!info.ChannelSetting.PassThroughBodyEnabled &&
		service.ShouldChatCompletionsUseResponsesGlobal(info.ChannelId, info.ChannelType, info.OriginModelName)
}

func shouldLogCompatibleRequestBody(c *gin.Context) bool {
	// TokenAuth resolves this server-side from the authenticated token. Unlike
	// a caller-controlled header, the dedicated BeefMan capability remains
	// trustworthy when the request enters through public ingress.
	if c.GetString("token_name") == "beefman-feishu-todo-v1" {
		return false
	}
	if c.GetHeader("X-BeefAPI-Private-Inference") != "beefman-todo-v1" {
		return true
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		host = strings.Trim(c.Request.RemoteAddr, "[]")
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func logCompatibleRequestBodyIfAllowed(c *gin.Context, label string, body []byte) {
	if common.DebugEnabled && shouldLogCompatibleRequestBody(c) {
		logger.LogDebug(c, fmt.Sprintf("%s: %s", label, string(body)))
	}
}
