package tencent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/kitbridge"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const tokenHubNamespaceMapContextKey = "tokenhub_responses_namespace_map" // #nosec G101 -- Gin context key label only; no credential value is embedded.

type tokenHubFunctionIdentity struct {
	Name      string
	Namespace string
}

type tokenHubNamespaceMap map[string]tokenHubFunctionIdentity

// TokenHubAdaptor retains the generic OpenAI-compatible transport and adds the
// Codex namespace boundary that TokenHub's Responses compatibility layer lacks.
type TokenHubAdaptor struct {
	openai.Adaptor
	ogImageEdit         bool
	pricedImageContract [32]byte
	murekaPath          string
}

func (a *TokenHubAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info != nil {
		model := tokenHubEffectiveModel(info)
		switch info.RelayMode {
		case relayconstant.RelayModeResponses:
			return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, "/v1/chat/completions", info.ChannelType), nil
		case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
			if isTokenHubOGModel(model) {
				path := ogImageEndpointPrefix + "generation"
				if a.ogImageEdit || info.RelayMode == relayconstant.RelayModeImagesEdits {
					path = ogImageEndpointPrefix + "edits"
				}
				return relaycommon.GetFullRequestURL(strings.TrimRight(info.ChannelBaseUrl, "/"), path, info.ChannelType), nil
			}
			if isTokenHubImageModel(model) {
				return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, wandImageV3Path, info.ChannelType), nil
			}
		case relayconstant.RelayModeAudioSpeech:
			if isTokenHubSeedAudioModel(model) {
				return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, wandSeedAudioTTSPath, info.ChannelType), nil
			}
			if isTokenHubSpeechModel(model) {
				return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, wandTTSPath, info.ChannelType), nil
			}
			if isTokenHubMurekaMusicModel(model) {
				path := a.murekaPath
				if path == "" {
					path = wandMurekaGenerationPath
				}
				return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, path, info.ChannelType), nil
			}
			if isTokenHubMusicModel(model) {
				return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, wandMusicPath, info.ChannelType), nil
			}
		case relayconstant.RelayModeAudioTranscription:
			if isTokenHubASRModel(model) {
				return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, wandASRPath, info.ChannelType), nil
			}
		}
	}
	return a.Adaptor.GetRequestURL(info)
}

// SetupRequestHeader keeps the OpenAI-compatible headers, except on the
// transcription surface: the client body is multipart there, while TokenHub
// expects a JSON body, so the inherited Content-Type must be replaced.
func (a *TokenHubAdaptor) SetupRequestHeader(
	c *gin.Context,
	header *http.Header,
	info *relaycommon.RelayInfo,
) error {
	if err := a.Adaptor.SetupRequestHeader(c, header, info); err != nil {
		return err
	}
	if info != nil && ((info.RelayMode == relayconstant.RelayModeAudioTranscription && isTokenHubASRModel(tokenHubEffectiveModel(info))) || isTokenHubOGModel(tokenHubEffectiveModel(info))) {
		header.Set("Content-Type", "application/json")
	}
	return nil
}

// ConvertImageRequest routes TokenHub image models to the /v1/wand extension
// protocol; every other model keeps the OpenAI-compatible behaviour.
func (a *TokenHubAdaptor) ConvertImageRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request dto.ImageRequest,
) (any, error) {
	if isTokenHubOGModel(tokenHubEffectiveModel(info)) {
		return a.buildOGImageRequest(info, request)
	}
	if isTokenHubImageModel(request.Model) || isTokenHubImageModel(tokenHubEffectiveModel(info)) {
		return buildTokenHubImageV3Request(info, request)
	}
	return a.Adaptor.ConvertImageRequest(c, info, request)
}

// ConvertAudioRequest routes TokenHub speech, music and ASR models to the
// /v1/wand extension protocol; every other model keeps the OpenAI behaviour.
func (a *TokenHubAdaptor) ConvertAudioRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request dto.AudioRequest,
) (io.Reader, error) {
	if info != nil {
		model := firstNonEmpty(request.Model, tokenHubEffectiveModel(info))
		switch info.RelayMode {
		case relayconstant.RelayModeAudioSpeech:
			if isTokenHubAudioSpeechModel(model) {
				body, err := tokenHubSpeechRequestBody(c, info, request)
				if subPath := c.GetString("tokenhub_mureka_path"); subPath != "" {
					a.murekaPath = subPath
				}
				return body, err
			}
		case relayconstant.RelayModeAudioTranscription:
			if isTokenHubASRModel(model) {
				return tokenHubASRRequestBody(c, info, request)
			}
		}
	}
	return a.Adaptor.ConvertAudioRequest(c, info, request)
}

func (a *TokenHubAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	musicStream := info != nil && info.RelayMode == relayconstant.RelayModeAudioSpeech && (isTokenHubMusicModel(tokenHubEffectiveModel(info)) || isTokenHubMurekaMusicModel(tokenHubEffectiveModel(info))) && info.ClientWantsStream
	if musicStream {
		// TokenHub renders synchronously. Only the downstream is SSE; leaving
		// IsStream set would also start the generic upstream stream pinger.
		info.IsStream = false
		stop, err := channel.StartRequiredDownstreamKeepAlive(c, 15*time.Second)
		if err != nil {
			return nil, err
		}
		defer stop()
	}
	if isTokenHubOGModel(tokenHubEffectiveModel(info)) && (info.RelayMode == relayconstant.RelayModeImagesGenerations || info.RelayMode == relayconstant.RelayModeImagesEdits) {
		body, err := io.ReadAll(requestBody)
		if err != nil {
			return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: err}
		}
		contract, err := imageContractHash(body, false)
		if err != nil || contract != a.pricedImageContract {
			return nil, &service.OnlineExperienceSafeChannelRetryError{Cause: fmt.Errorf("TokenHub overrides must preserve the priced image model, tier and counts")}
		}
		requestBody = bytes.NewReader(body)
	}
	response, err := channel.DoApiRequest(a, c, info, requestBody)
	if err != nil || !musicStream {
		return response, err
	}
	// The provider may send headers before the render body. Keep heartbeats
	// running until that body is complete, then join before emitting SSE events.
	defer response.Body.Close()
	const maxMusicResponse = 64 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, maxMusicResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read music response: %w", err)
	}
	if len(body) > maxMusicResponse {
		return nil, fmt.Errorf("music response exceeds 64 MiB")
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	return response, nil
}

func (a *TokenHubAdaptor) ConvertOpenAIRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request *dto.GeneralOpenAIRequest,
) (any, error) {
	converted, err := a.Adaptor.ConvertOpenAIRequest(c, info, request)
	if err != nil {
		return nil, err
	}
	if chatRequest, ok := converted.(*dto.GeneralOpenAIRequest); ok {
		normalizeTokenHubChatThinkingPolicy(chatRequest)
	}
	return converted, nil
}

func (a *TokenHubAdaptor) ConvertClaudeRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request *dto.ClaudeRequest,
) (any, error) {
	chatRequest, err := service.ClaudeToOpenAIRequest(*request, info)
	if err != nil {
		return nil, err
	}
	applyTokenHubClaudeThinkingPolicy(chatRequest, request)
	if info.SupportStreamOptions && info.IsStream {
		chatRequest.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}
	return a.ConvertOpenAIRequest(c, info, chatRequest)
}

func (a *TokenHubAdaptor) ConvertOpenAIResponsesRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request dto.OpenAIResponsesRequest,
) (any, error) {
	converted, err := a.Adaptor.ConvertOpenAIResponsesRequest(c, info, request)
	if err != nil {
		return nil, err
	}
	responsesRequest, ok := converted.(dto.OpenAIResponsesRequest)
	if !ok {
		return converted, nil
	}
	mapping := make(tokenHubNamespaceMap)
	seenNames := make(map[string]tokenHubFunctionIdentity)
	tools, err := flattenTokenHubTools(responsesRequest.Tools, mapping, seenNames)
	if err != nil {
		return nil, err
	}
	responsesRequest.Tools = tools
	responsesRequest.ToolChoice, err = normalizeTokenHubToolChoice(responsesRequest.ToolChoice, mapping, seenNames)
	if err != nil {
		return nil, err
	}
	responsesRequest.Input, responsesRequest.Tools, err = normalizeTokenHubInput(responsesRequest.Input, responsesRequest.Tools, mapping, seenNames)
	if err != nil {
		return nil, err
	}
	if len(mapping) > 0 {
		c.Set(tokenHubNamespaceMapContextKey, mapping)
	}
	convertedChat, err := kitbridge.ConvertRequest(c, info, types.RelayFormatOpenAI, &responsesRequest)
	if err != nil {
		return nil, err
	}
	chatRequest := convertedChat.(*dto.GeneralOpenAIRequest)
	filterTokenHubChatTools(chatRequest)
	normalizeTokenHubChatMessageRoles(chatRequest)
	applyTokenHubResponsesChatPolicy(chatRequest)
	c.Set(relaycommon.ResponsesUpstreamChatPayloadContextKey, true)
	if chatRequest.Stream != nil && *chatRequest.Stream {
		chatRequest.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}
	return chatRequest, nil
}

func normalizeTokenHubChatMessageRoles(request *dto.GeneralOpenAIRequest) {
	if request == nil {
		return
	}
	for i := range request.Messages {
		if strings.EqualFold(strings.TrimSpace(request.Messages[i].Role), "developer") {
			request.Messages[i].Role = "system"
		}
	}
}

// TokenHub's Chat Completions endpoint accepts function tools only. Codex also
// advertises Responses-native tools (for example web_search and
// image_generation); forwarding those entries makes TokenHub reject the whole
// request before it can use the ordinary shell/function tools.
func filterTokenHubChatTools(request *dto.GeneralOpenAIRequest) {
	if request == nil || len(request.Tools) == 0 {
		return
	}
	functionTools := make([]dto.ToolCallRequest, 0, len(request.Tools))
	for _, tool := range request.Tools {
		if strings.EqualFold(strings.TrimSpace(tool.Type), "function") {
			functionTools = append(functionTools, tool)
		}
	}
	request.Tools = functionTools
	if len(functionTools) == 0 {
		request.ToolChoice = nil
	}
}

func (a *TokenHubAdaptor) DoResponse(
	c *gin.Context,
	resp *http.Response,
	info *relaycommon.RelayInfo,
) (usage any, apiErr *types.NewAPIError) {
	if info != nil && info.RelayMode == relayconstant.RelayModeResponses {
		mapping := tokenHubNamespaceMapFromContext(c)
		transform := func(payload []byte) ([]byte, error) {
			return rewriteTokenHubJSON(payload, mapping)
		}
		if info.IsStream {
			return openai.OaiChatToResponsesStreamHandlerWithTransformer(c, info, resp, transform)
		}
		return openai.OaiChatToResponsesHandlerWithTransformer(c, info, resp, transform)
	}
	if info != nil && (info.RelayMode == relayconstant.RelayModeImagesGenerations || info.RelayMode == relayconstant.RelayModeImagesEdits) && isTokenHubOGModel(tokenHubEffectiveModel(info)) {
		return handleTokenHubOGResponse(c, resp, info)
	}
	if info != nil && info.RelayMode == relayconstant.RelayModeImagesGenerations &&
		isTokenHubImageModel(tokenHubEffectiveModel(info)) {
		return handleTokenHubImageV3Response(c, resp, info)
	}
	if info != nil && info.RelayMode == relayconstant.RelayModeAudioSpeech &&
		isTokenHubAudioSpeechModel(tokenHubEffectiveModel(info)) {
		return handleTokenHubAudioResponse(c, resp, info)
	}
	if info != nil && info.RelayMode == relayconstant.RelayModeAudioTranscription &&
		isTokenHubASRModel(tokenHubEffectiveModel(info)) {
		return handleTokenHubASRResponse(c, resp, info, c.GetString("tokenhub_asr_response_format"))
	}
	return a.Adaptor.DoResponse(c, resp, info)
}

func isTokenHubAlwaysOnThinkingMiniMax(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "minimax-m4", "minimax-m3.1-flash":
		return true
	default:
		return false
	}
}

// TokenHub's MiniMax-M4 and MiniMax-M3.1-Flash keep adaptive thinking always on
// (defaulting to max when effort is omitted) and reject thinking.type="disabled"
// or reasoning_effort="none" with 400001. Strip unsupported disable flags and
// fall back to the lowest supported effort ("low") unless the caller explicitly
// chose another supported effort.
func normalizeTokenHubChatThinkingPolicy(request *dto.GeneralOpenAIRequest) {
	if request == nil || !isTokenHubAlwaysOnThinkingMiniMax(request.Model) {
		return
	}
	requestedDisable := false
	if len(request.THINKING) > 0 && strings.EqualFold(strings.TrimSpace(gjson.GetBytes(request.THINKING, "type").String()), "disabled") {
		request.THINKING = nil
		requestedDisable = true
	}
	if strings.EqualFold(strings.TrimSpace(request.ReasoningEffort), "none") {
		request.ReasoningEffort = ""
		requestedDisable = true
	}
	if requestedDisable && strings.TrimSpace(request.ReasoningEffort) == "" {
		request.ReasoningEffort = "low"
	}
}

func applyTokenHubResponsesChatPolicy(request *dto.GeneralOpenAIRequest) {
	if request == nil {
		return
	}
	model := strings.ToLower(strings.TrimSpace(request.Model))
	if strings.HasPrefix(model, "deepseek-v4-") && request.ReasoningEffort == "" && len(request.THINKING) == 0 {
		request.THINKING = json.RawMessage(`{"type":"disabled"}`)
	}
	if strings.HasPrefix(model, "kimi-k2.7-code") && tokenHubForcedToolChoice(request.ToolChoice) {
		request.ToolChoice = "auto"
	}
	normalizeTokenHubChatThinkingPolicy(request)
}

func applyTokenHubClaudeThinkingPolicy(chatRequest *dto.GeneralOpenAIRequest, request *dto.ClaudeRequest) {
	if chatRequest == nil || request == nil {
		return
	}
	model := strings.ToLower(strings.TrimSpace(chatRequest.Model))
	if effort := strings.TrimSpace(request.GetEfforts()); effort != "" {
		chatRequest.ReasoningEffort = effort
	}
	if request.Thinking == nil {
		if model == "glm-5.2" && strings.TrimSpace(chatRequest.ReasoningEffort) == "" {
			chatRequest.ReasoningEffort = "none"
		}
		return
	}
	thinkingType := strings.ToLower(strings.TrimSpace(request.Thinking.Type))
	if strings.HasPrefix(model, "minimax-m") && thinkingType == "enabled" {
		thinkingType = "adaptive"
	}
	if thinkingType == "" {
		return
	}
	thinking := map[string]any{"type": thinkingType}
	if request.Thinking.BudgetTokens != nil && thinkingType != "adaptive" {
		thinking["budget_tokens"] = *request.Thinking.BudgetTokens
	}
	chatRequest.THINKING, _ = common.Marshal(thinking)
}

func tokenHubForcedToolChoice(choice any) bool {
	switch value := choice.(type) {
	case string:
		return strings.EqualFold(strings.TrimSpace(value), "required")
	case map[string]any:
		return strings.EqualFold(strings.TrimSpace(common.Interface2String(value["type"])), "function")
	default:
		return false
	}
}

func flattenTokenHubTools(
	raw json.RawMessage,
	mapping tokenHubNamespaceMap,
	seenNames map[string]tokenHubFunctionIdentity,
) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	var tools []map[string]json.RawMessage
	if err := common.Unmarshal(raw, &tools); err != nil {
		return nil, fmt.Errorf("decode TokenHub Responses tools: %w", err)
	}
	out := make([]map[string]json.RawMessage, 0, len(tools))
	for _, tool := range tools {
		toolType, err := tokenHubStringField(tool, "type")
		if err != nil {
			return nil, fmt.Errorf("decode TokenHub Responses tool type: %w", err)
		}
		if toolType != "namespace" {
			if toolType == "function" || toolType == "" {
				name, err := tokenHubStringField(tool, "name")
				if err != nil {
					return nil, fmt.Errorf("decode TokenHub Responses function name: %w", err)
				}
				if strings.TrimSpace(name) != "" {
					registered, err := registerTokenHubFunctionName(seenNames, mapping, name, tokenHubFunctionIdentity{Name: name}, false)
					if err != nil {
						return nil, err
					}
					if !registered {
						continue
					}
				}
			}
			out = append(out, tool)
			continue
		}
		namespace, err := tokenHubStringField(tool, "name")
		if err != nil {
			return nil, fmt.Errorf("decode TokenHub namespace name: %w", err)
		}
		namespace = strings.TrimSpace(namespace)
		if namespace == "" {
			return nil, fmt.Errorf("TokenHub namespace tool is missing name")
		}
		var children []map[string]json.RawMessage
		if err := common.Unmarshal(tool["tools"], &children); err != nil {
			return nil, fmt.Errorf("decode TokenHub namespace tools: %w", err)
		}
		for _, child := range children {
			childType, err := tokenHubStringField(child, "type")
			if err != nil || (childType != "" && childType != "function") {
				return nil, fmt.Errorf("TokenHub namespace %q contains unsupported child type %q", namespace, childType)
			}
			name, err := tokenHubStringField(child, "name")
			if err != nil {
				return nil, fmt.Errorf("decode TokenHub namespace child name: %w", err)
			}
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, fmt.Errorf("TokenHub namespace %q contains a function without name", namespace)
			}
			qualified := qualifyTokenHubNamespaceToolName(namespace, name)
			identity := tokenHubFunctionIdentity{Name: name, Namespace: namespace}
			registered, err := registerTokenHubFunctionName(seenNames, mapping, qualified, identity, true)
			if err != nil {
				return nil, err
			}
			if !registered {
				continue
			}
			child["type"] = json.RawMessage(`"function"`)
			encodedName, _ := common.Marshal(qualified)
			child["name"] = encodedName
			out = append(out, child)
		}
	}
	return common.Marshal(out)
}

func normalizeTokenHubToolChoice(
	raw json.RawMessage,
	mapping tokenHubNamespaceMap,
	seenNames map[string]tokenHubFunctionIdentity,
) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	var choice map[string]json.RawMessage
	if err := common.Unmarshal(raw, &choice); err != nil {
		// String choices such as auto, none, and required pass through.
		return raw, nil
	}
	changed, err := qualifyTokenHubFunctionIdentity(choice, mapping, seenNames)
	if err != nil {
		return nil, err
	}
	if toolsRaw, ok := choice["tools"]; ok {
		var allowed []map[string]json.RawMessage
		if err := common.Unmarshal(toolsRaw, &allowed); err != nil {
			return nil, fmt.Errorf("decode TokenHub allowed tools: %w", err)
		}
		for _, tool := range allowed {
			itemChanged, err := qualifyTokenHubFunctionIdentity(tool, mapping, seenNames)
			if err != nil {
				return nil, err
			}
			changed = changed || itemChanged
		}
		if changed {
			encoded, err := common.Marshal(allowed)
			if err != nil {
				return nil, err
			}
			choice["tools"] = encoded
		}
	}
	if !changed {
		return raw, nil
	}
	return common.Marshal(choice)
}

func normalizeTokenHubInput(
	rawInput json.RawMessage,
	rawTools json.RawMessage,
	mapping tokenHubNamespaceMap,
	seenNames map[string]tokenHubFunctionIdentity,
) (json.RawMessage, json.RawMessage, error) {
	trimmed := bytes.TrimSpace(rawInput)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return rawInput, rawTools, nil
	}
	var items []map[string]json.RawMessage
	if err := common.Unmarshal(rawInput, &items); err != nil {
		return nil, rawTools, fmt.Errorf("decode TokenHub Responses input: %w", err)
	}
	out := make([]map[string]json.RawMessage, 0, len(items))
	tools := rawTools
	for _, item := range items {
		itemType, err := tokenHubStringField(item, "type")
		if err != nil {
			return nil, tools, err
		}
		if itemType == "additional_tools" {
			additional, err := flattenTokenHubTools(item["tools"], mapping, seenNames)
			if err != nil {
				return nil, tools, err
			}
			tools, err = mergeTokenHubTools(tools, additional)
			if err != nil {
				return nil, tools, err
			}
			continue
		}
		if itemType == "function_call" {
			if _, err := qualifyTokenHubFunctionIdentity(item, mapping, seenNames); err != nil {
				return nil, tools, err
			}
		}
		if itemType == "message" {
			role, _ := tokenHubStringField(item, "role")
			if role == "assistant" {
				if _, exists := item["status"]; !exists {
					item["status"] = json.RawMessage(`"completed"`)
				}
			}
		}
		out = append(out, item)
	}
	encoded, err := common.Marshal(out)
	return encoded, tools, err
}

func registerTokenHubFunctionName(
	seenNames map[string]tokenHubFunctionIdentity,
	mapping tokenHubNamespaceMap,
	name string,
	identity tokenHubFunctionIdentity,
	fromNamespace bool,
) (bool, error) {
	if existing, exists := seenNames[name]; exists && existing != identity {
		return false, fmt.Errorf(
			"TokenHub Responses function name collision on %q (existing %s/%s, new %s/%s)",
			name,
			existing.Namespace,
			existing.Name,
			identity.Namespace,
			identity.Name,
		)
	}
	if _, exists := seenNames[name]; exists {
		return false, nil
	}
	seenNames[name] = identity
	if fromNamespace {
		mapping[name] = identity
	}
	return true, nil
}

func mergeTokenHubTools(left, right json.RawMessage) (json.RawMessage, error) {
	var merged []json.RawMessage
	for _, raw := range []json.RawMessage{left, right} {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var entries []json.RawMessage
		if err := common.Unmarshal(raw, &entries); err != nil {
			return nil, err
		}
		merged = append(merged, entries...)
	}
	return common.Marshal(merged)
}

func qualifyTokenHubFunctionIdentity(
	item map[string]json.RawMessage,
	mapping tokenHubNamespaceMap,
	seenNames map[string]tokenHubFunctionIdentity,
) (bool, error) {
	namespace, err := tokenHubStringField(item, "namespace")
	if err != nil || strings.TrimSpace(namespace) == "" {
		return false, err
	}
	name, err := tokenHubStringField(item, "name")
	if err != nil || strings.TrimSpace(name) == "" {
		return false, err
	}
	qualified := qualifyTokenHubNamespaceToolName(namespace, name)
	identity := tokenHubFunctionIdentity{Name: name, Namespace: namespace}
	if _, err := registerTokenHubFunctionName(seenNames, mapping, qualified, identity, true); err != nil {
		return false, err
	}
	encoded, _ := common.Marshal(qualified)
	item["name"] = encoded
	delete(item, "namespace")
	return true, nil
}

func qualifyTokenHubNamespaceToolName(namespace, name string) string {
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if namespace == "" || name == "" || strings.HasPrefix(name, "mcp__") {
		return name
	}
	if strings.HasSuffix(namespace, "__") {
		if strings.HasPrefix(name, namespace) {
			return name
		}
		return namespace + name
	}
	if strings.HasPrefix(name, namespace+"__") {
		return name
	}
	return namespace + "__" + name
}

func tokenHubStringField(item map[string]json.RawMessage, key string) (string, error) {
	raw := bytes.TrimSpace(item[key])
	if len(raw) == 0 {
		return "", nil
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func tokenHubNamespaceMapFromContext(c *gin.Context) tokenHubNamespaceMap {
	if c == nil {
		return nil
	}
	value, exists := c.Get(tokenHubNamespaceMapContextKey)
	if !exists {
		return nil
	}
	mapping, _ := value.(tokenHubNamespaceMap)
	return mapping
}

func rewriteTokenHubResponsesBody(resp *http.Response, mapping tokenHubNamespaceMap) (*http.Response, error) {
	if resp == nil || resp.Body == nil || len(mapping) == 0 {
		return resp, nil
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Body = newTokenHubSSERewriter(resp.Body, mapping)
		return resp, nil
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	rewritten, err := rewriteTokenHubJSON(raw, mapping)
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(rewritten))
	resp.ContentLength = int64(len(rewritten))
	resp.Header.Del("Content-Length")
	return resp, nil
}

func rewriteTokenHubJSON(raw []byte, mapping tokenHubNamespaceMap) ([]byte, error) {
	var root map[string]json.RawMessage
	if err := common.Unmarshal(raw, &root); err != nil {
		return raw, nil
	}
	changed := false
	if output, exists := root["output"]; exists {
		rewritten, outputChanged, err := rewriteTokenHubOutput(output, mapping)
		if err != nil {
			return nil, err
		}
		if outputChanged {
			root["output"] = rewritten
			changed = true
		}
	}
	if response, exists := root["response"]; exists {
		var nested map[string]json.RawMessage
		if common.Unmarshal(response, &nested) == nil {
			if output, ok := nested["output"]; ok {
				rewritten, outputChanged, err := rewriteTokenHubOutput(output, mapping)
				if err != nil {
					return nil, err
				}
				if outputChanged {
					nested["output"] = rewritten
					root["response"], _ = common.Marshal(nested)
					changed = true
				}
			}
		}
	}
	if item, exists := root["item"]; exists {
		rewritten, itemChanged, err := rewriteTokenHubFunctionCall(item, mapping)
		if err != nil {
			return nil, err
		}
		if itemChanged {
			root["item"] = rewritten
			changed = true
		}
	}
	if !changed {
		return raw, nil
	}
	return common.Marshal(root)
}

func rewriteTokenHubOutput(raw json.RawMessage, mapping tokenHubNamespaceMap) (json.RawMessage, bool, error) {
	var items []json.RawMessage
	if err := common.Unmarshal(raw, &items); err != nil {
		return raw, false, nil
	}
	changed := false
	for index, item := range items {
		rewritten, itemChanged, err := rewriteTokenHubFunctionCall(item, mapping)
		if err != nil {
			return nil, false, err
		}
		if itemChanged {
			items[index] = rewritten
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	encoded, err := common.Marshal(items)
	return encoded, true, err
}

func rewriteTokenHubFunctionCall(raw json.RawMessage, mapping tokenHubNamespaceMap) (json.RawMessage, bool, error) {
	var item map[string]json.RawMessage
	if err := common.Unmarshal(raw, &item); err != nil {
		return raw, false, nil
	}
	itemType, err := tokenHubStringField(item, "type")
	if err != nil || itemType != "function_call" {
		return raw, false, err
	}
	name, err := tokenHubStringField(item, "name")
	if err != nil {
		return nil, false, err
	}
	identity, exists := mapping[name]
	if !exists {
		return raw, false, nil
	}
	item["name"], _ = common.Marshal(identity.Name)
	item["namespace"], _ = common.Marshal(identity.Namespace)
	encoded, err := common.Marshal(item)
	return encoded, true, err
}

type tokenHubSSERewriter struct {
	scanner *bufio.Scanner
	source  io.ReadCloser
	mapping tokenHubNamespaceMap
	pending []byte
	done    bool
	err     error
}

func newTokenHubSSERewriter(source io.ReadCloser, mapping tokenHubNamespaceMap) *tokenHubSSERewriter {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	return &tokenHubSSERewriter{scanner: scanner, source: source, mapping: mapping}
}

func (r *tokenHubSSERewriter) Read(p []byte) (int, error) {
	if r.err != nil && len(r.pending) == 0 {
		return 0, r.err
	}
	for len(r.pending) == 0 {
		if r.done {
			return 0, io.EOF
		}
		if !r.scanner.Scan() {
			r.done = true
			if err := r.scanner.Err(); err != nil {
				r.err = err
				return 0, err
			}
			return 0, io.EOF
		}
		line := r.scanner.Text()
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload != "" && payload != "[DONE]" {
				rewritten, err := rewriteTokenHubJSON([]byte(payload), r.mapping)
				if err != nil {
					r.err = err
					return 0, err
				}
				line = "data: " + string(rewritten)
			}
		}
		r.pending = append([]byte(line), '\n')
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *tokenHubSSERewriter) Close() error {
	r.done = true
	return r.source.Close()
}
