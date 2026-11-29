package volcengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/common"
	channelconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

const (
	contextKeyTTSRequest     = "volcengine_tts_request"
	contextKeyResponseFormat = "response_format"
)

type Adaptor struct {
}

func (a *Adaptor) ConvertGeminiRequest(*gin.Context, *relaycommon.RelayInfo, *dto.GeminiChatRequest) (any, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.ClaudeRequest) (any, error) {
	if _, _, ok := volcengineCodingPlanBases(info.ChannelBaseUrl); ok {
		adaptor := claude.Adaptor{}
		return adaptor.ConvertClaudeRequest(c, info, req)
	}
	adaptor := openai.Adaptor{}
	return adaptor.ConvertClaudeRequest(c, info, req)
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	if info.RelayMode != constant.RelayModeAudioSpeech {
		return nil, errors.New("unsupported audio relay mode")
	}

	appID, token, err := parseVolcengineAuth(info.ApiKey)
	if err != nil {
		return nil, err
	}

	voiceType := mapVoiceType(request.Voice)
	speedRatio := lo.FromPtrOr(request.Speed, 0.0)
	encoding := mapEncoding(request.ResponseFormat)

	c.Set(contextKeyResponseFormat, encoding)

	volcRequest := VolcengineTTSRequest{
		App: VolcengineTTSApp{
			AppID:   appID,
			Token:   token,
			Cluster: "volcano_tts",
		},
		User: VolcengineTTSUser{
			UID: "openai_relay_user",
		},
		Audio: VolcengineTTSAudio{
			VoiceType:  voiceType,
			Encoding:   encoding,
			SpeedRatio: speedRatio,
			Rate:       24000,
		},
		Request: VolcengineTTSReqInfo{
			ReqID:     generateRequestID(),
			Text:      request.Input,
			Operation: "submit",
			Model:     info.OriginModelName,
		},
	}

	if len(request.Metadata) > 0 {
		if err = json.Unmarshal(request.Metadata, &volcRequest); err != nil {
			return nil, fmt.Errorf("error unmarshalling metadata to volcengine request: %w", err)
		}
	}

	c.Set(contextKeyTTSRequest, volcRequest)

	if volcRequest.Request.Operation == "submit" {
		info.IsStream = true
	}

	jsonData, err := json.Marshal(volcRequest)
	if err != nil {
		return nil, fmt.Errorf("error marshalling volcengine request: %w", err)
	}

	return bytes.NewReader(jsonData), nil
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if dto.SeedreamFamily(request.Model) != "" {
		return convertSeedreamImage(c, info, request)
	}
	switch info.RelayMode {
	case constant.RelayModeImagesGenerations:
		return request, nil
	// 根据官方文档,并没有发现豆包生图支持表单请求:https://www.volcengine.com/docs/82379/1824121
	//case constant.RelayModeImagesEdits:
	//
	//	var requestBody bytes.Buffer
	//	writer := multipart.NewWriter(&requestBody)
	//
	//	writer.WriteField("model", request.Model)
	//
	//	formData := c.Request.PostForm
	//	for key, values := range formData {
	//		if key == "model" {
	//			continue
	//		}
	//		for _, value := range values {
	//			writer.WriteField(key, value)
	//		}
	//	}
	//
	//	if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
	//		return nil, errors.New("failed to parse multipart form")
	//	}
	//
	//	if c.Request.MultipartForm != nil && c.Request.MultipartForm.File != nil {
	//		var imageFiles []*multipart.FileHeader
	//		var exists bool
	//
	//		if imageFiles, exists = c.Request.MultipartForm.File["image"]; !exists || len(imageFiles) == 0 {
	//			if imageFiles, exists = c.Request.MultipartForm.File["image[]"]; !exists || len(imageFiles) == 0 {
	//				foundArrayImages := false
	//				for fieldName, files := range c.Request.MultipartForm.File {
	//					if strings.HasPrefix(fieldName, "image[") && len(files) > 0 {
	//						foundArrayImages = true
	//						for _, file := range files {
	//							imageFiles = append(imageFiles, file)
	//						}
	//					}
	//				}
	//
	//				if !foundArrayImages && (len(imageFiles) == 0) {
	//					return nil, errors.New("image is required")
	//				}
	//			}
	//		}
	//
	//		for i, fileHeader := range imageFiles {
	//			file, err := fileHeader.Open()
	//			if err != nil {
	//				return nil, fmt.Errorf("failed to open image file %d: %w", i, err)
	//			}
	//			defer file.Close()
	//
	//			fieldName := "image"
	//			if len(imageFiles) > 1 {
	//				fieldName = "image[]"
	//			}
	//
	//			mimeType := detectImageMimeType(fileHeader.Filename)
	//
	//			h := make(textproto.MIMEHeader)
	//			h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fieldName, fileHeader.Filename))
	//			h.Set("Content-Type", mimeType)
	//
	//			part, err := writer.CreatePart(h)
	//			if err != nil {
	//				return nil, fmt.Errorf("create form part failed for image %d: %w", i, err)
	//			}
	//
	//			if _, err := io.Copy(part, file); err != nil {
	//				return nil, fmt.Errorf("copy file failed for image %d: %w", i, err)
	//			}
	//		}
	//
	//		if maskFiles, exists := c.Request.MultipartForm.File["mask"]; exists && len(maskFiles) > 0 {
	//			maskFile, err := maskFiles[0].Open()
	//			if err != nil {
	//				return nil, errors.New("failed to open mask file")
	//			}
	//			defer maskFile.Close()
	//
	//			mimeType := detectImageMimeType(maskFiles[0].Filename)
	//
	//			h := make(textproto.MIMEHeader)
	//			h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="mask"; filename="%s"`, maskFiles[0].Filename))
	//			h.Set("Content-Type", mimeType)
	//
	//			maskPart, err := writer.CreatePart(h)
	//			if err != nil {
	//				return nil, errors.New("create form file failed for mask")
	//			}
	//
	//			if _, err := io.Copy(maskPart, maskFile); err != nil {
	//				return nil, errors.New("copy mask file failed")
	//			}
	//		}
	//	} else {
	//		return nil, errors.New("no multipart form data found")
	//	}
	//
	//	writer.Close()
	//	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	//	return bytes.NewReader(requestBody.Bytes()), nil

	default:
		return request, nil
	}
}

func detectImageMimeType(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	default:
		if strings.HasPrefix(ext, ".jp") {
			return "image/jpeg"
		}
		return "image/png"
	}
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	baseUrl := info.ChannelBaseUrl
	if baseUrl == "" {
		baseUrl = channelconstant.ChannelBaseURLs[channelconstant.ChannelTypeVolcEngine]
	}
	claudeCodingBase, openAICodingBase, hasCodingPlan := volcengineCodingPlanBases(baseUrl)

	switch info.RelayFormat {
	case types.RelayFormatClaude:
		if hasCodingPlan {
			path := "v1/messages"
			if info.RelayMode == constant.RelayModeClaudeCountTokens {
				path = "v1/messages/count_tokens?beta=true"
			}
			return fmt.Sprintf("%s/%s", claudeCodingBase, path), nil
		}
		if strings.HasPrefix(info.UpstreamModelName, "bot") {
			return fmt.Sprintf("%s/api/v3/bots/chat/completions", baseUrl), nil
		}
		return fmt.Sprintf("%s/api/v3/chat/completions", baseUrl), nil
	default:
		switch info.RelayMode {
		case constant.RelayModeChatCompletions:
			if hasCodingPlan {
				return fmt.Sprintf("%s/chat/completions", openAICodingBase), nil
			}
			if strings.HasPrefix(info.UpstreamModelName, "bot") {
				return volcengineOpenAIURL(baseUrl, "bots/chat/completions"), nil
			}
			return volcengineOpenAIURL(baseUrl, "chat/completions"), nil
		case constant.RelayModeEmbeddings:
			return volcengineOpenAIURL(baseUrl, "embeddings"), nil
		//豆包的图生图也走generations接口: https://www.volcengine.com/docs/82379/1824121
		case constant.RelayModeImagesGenerations, constant.RelayModeImagesEdits:
			return volcengineOpenAIURL(baseUrl, "images/generations"), nil
		//case constant.RelayModeImagesEdits:
		//	return fmt.Sprintf("%s/api/v3/images/edits", baseUrl), nil
		case constant.RelayModeRerank:
			return volcengineOpenAIURL(baseUrl, "rerank"), nil
		case constant.RelayModeResponses:
			if hasCodingPlan {
				return fmt.Sprintf("%s/responses", openAICodingBase), nil
			}
			return volcengineOpenAIURL(baseUrl, "responses"), nil
		case constant.RelayModeAudioSpeech:
			if baseUrl == channelconstant.ChannelBaseURLs[channelconstant.ChannelTypeVolcEngine] {
				return "wss://openspeech.bytedance.com/api/v1/tts/ws_binary", nil
			}
			return fmt.Sprintf("%s/v1/audio/speech", baseUrl), nil
		default:
		}
	}
	return "", fmt.Errorf("unsupported relay mode: %d", info.RelayMode)
}

// volcengineOpenAIURL accepts both the historical service root and the
// versioned OpenAI-compatible bases published by Ark. In particular, Coding
// Plan must stay on /api/coding/v3 so requests consume the plan rather than
// falling through to the separately billed /api/v3 data plane.
func volcengineOpenAIURL(baseUrl string, endpoint string) string {
	baseUrl = strings.TrimRight(baseUrl, "/")
	endpoint = strings.TrimLeft(endpoint, "/")
	if strings.HasSuffix(baseUrl, "/api/coding") {
		return fmt.Sprintf("%s/v3/%s", baseUrl, endpoint)
	}
	if strings.HasSuffix(baseUrl, "/api/v3") || strings.HasSuffix(baseUrl, "/api/coding/v3") {
		return fmt.Sprintf("%s/%s", baseUrl, endpoint)
	}
	return fmt.Sprintf("%s/api/v3/%s", baseUrl, endpoint)
}

// volcengineCodingPlanBases turns either official Coding Plan URL into one
// logical dual-protocol channel. Anthropic requests use /api/coding while
// OpenAI-compatible requests use /api/coding/v3. The legacy alias remains
// readable for existing channels but is no longer required for new ones.
func volcengineCodingPlanBases(baseUrl string) (claudeBase string, openAIBase string, ok bool) {
	baseUrl = strings.TrimRight(baseUrl, "/")
	if specialPlan, exists := channelconstant.ChannelSpecialBases[baseUrl]; exists &&
		specialPlan.ClaudeBaseURL != "" && specialPlan.OpenAIBaseURL != "" {
		return specialPlan.ClaudeBaseURL, specialPlan.OpenAIBaseURL, true
	}
	if strings.HasSuffix(baseUrl, "/api/coding/v3") {
		return strings.TrimSuffix(baseUrl, "/v3"), baseUrl, true
	}
	if strings.HasSuffix(baseUrl, "/api/coding") {
		return baseUrl, baseUrl + "/v3", true
	}
	return "", "", false
}

func usesNativeCodingPlanResponses(baseUrl string) bool {
	_, _, ok := volcengineCodingPlanBases(baseUrl)
	return ok
}

// SupportsNativeClaudeCountTokens reports whether this base exposes the
// Anthropic-compatible count_tokens endpoint. Ordinary pay-as-you-go Ark bases
// expose OpenAI-compatible chat/Responses only, so BeefAPI must estimate the
// Claude Code sizing probe locally instead of sending it as a chat completion.
func SupportsNativeClaudeCountTokens(baseUrl string) bool {
	_, _, ok := volcengineCodingPlanBases(baseUrl)
	return ok
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	if info.RelayFormat == types.RelayFormatClaude {
		if _, _, ok := volcengineCodingPlanBases(info.ChannelBaseUrl); ok {
			anthropicVersion := c.Request.Header.Get("anthropic-version")
			if anthropicVersion == "" {
				anthropicVersion = "2023-06-01"
			}
			req.Set("anthropic-version", anthropicVersion)
			claude.CommonClaudeHeadersOperation(c, req, info)
			if info.RelayMode == constant.RelayModeClaudeCountTokens {
				req.Set("anthropic-beta", mergeVolcengineClaudeCountTokensBeta(req.Get("anthropic-beta")))
			}
		}
	}

	if info.RelayMode == constant.RelayModeAudioSpeech {
		parts := strings.Split(info.ApiKey, "|")
		if len(parts) == 2 {
			req.Set("Authorization", "Bearer;"+parts[1])
		}
		req.Set("Content-Type", "application/json")
		return nil
	} else if info.RelayMode == constant.RelayModeImagesEdits {
		req.Set("Content-Type", gin.MIMEJSON)
	}

	req.Set("Authorization", "Bearer "+info.ApiKey)
	return nil
}

func mergeVolcengineClaudeCountTokensBeta(existing string) string {
	const tokenCountingBeta = "token-counting-2024-11-01"
	parts := make([]string, 0, 4)
	seen := map[string]struct{}{}
	for _, item := range strings.Split(existing, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		parts = append(parts, item)
		seen[item] = struct{}{}
	}
	if _, ok := seen[tokenCountingBeta]; !ok {
		parts = append(parts, tokenCountingBeta)
	}
	return strings.Join(parts, ",")
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	// Channel tests build a GeneralOpenAIRequest even when exercising the
	// Anthropic endpoint. Keep that probe on the same native Claude path as a
	// real /v1/messages request.
	if info.RelayFormat == types.RelayFormatClaude {
		if _, _, ok := volcengineCodingPlanBases(info.ChannelBaseUrl); ok {
			adaptor := claude.Adaptor{}
			return adaptor.ConvertOpenAIRequest(c, info, request)
		}
	}

	if !model_setting.ShouldPreserveThinkingSuffix(info.OriginModelName) &&
		strings.HasSuffix(info.UpstreamModelName, "-thinking") &&
		strings.HasPrefix(info.UpstreamModelName, "deepseek") {
		info.UpstreamModelName = strings.TrimSuffix(info.UpstreamModelName, "-thinking")
		request.Model = info.UpstreamModelName
		request.THINKING = json.RawMessage(`{"type": "enabled"}`)
	}
	return request, nil
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return request, nil
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	// Codex remote compaction v2 has no Ark equivalent. Strip the transport-only
	// trigger, then serve the turn as one unary summary request whose result
	// DoResponse wraps back into the compaction lifecycle.
	remoteCompactionV2 := claude.PrepareResponsesRemoteCompactionV2(c, info, &request)
	if remoteCompactionV2 {
		if err := applyArkResponsesCompactionRequest(&request); err != nil {
			return nil, err
		}
		info.IsStream = false
	}

	// Coding Plan keeps the lighter sanitization path. Ordinary pay-as-you-go
	// Ark Responses uses the full compatibility convertor (namespace flatten,
	// assistant status fill, function_call qualification, additional_tools merge).
	if usesNativeCodingPlanResponses(info.ChannelBaseUrl) {
		// Ark's Responses API rejects Codex's client-only metadata extension with
		// `InvalidParameter: unknown field "client_metadata"`. This field describes
		// the Codex client build/session rather than model input, so remove it at the
		// provider boundary while preserving the standard `metadata` field.
		request.ClientMetadata = nil
		input, err := normalizeVolcengineResponsesInput(request.Input)
		if err != nil {
			return nil, err
		}
		request.Input = input

		tools, err := normalizeVolcengineResponsesTools(request.Tools)
		if err != nil {
			return nil, err
		}
		request.Tools = tools
		return request, nil
	}

	converted, mapping, err := convertOrdinaryArkResponsesRequest(request)
	if err != nil {
		return nil, err
	}
	storeResponsesFunctionNamespaceMap(c, mapping)
	return converted, nil
}

// Ark's pay-as-you-go Responses contract currently accepts the standard
// reasoning effort control, but rejects Codex/OpenAI request-side extensions
// such as summary and context as unknown fields. Keep the provider boundary
// explicit so newer Codex clients cannot leak those extensions upstream.
func normalizeVolcengineResponsesReasoning(reasoning *dto.Reasoning) *dto.Reasoning {
	if reasoning == nil || reasoning.Effort == "" {
		return nil
	}
	return &dto.Reasoning{Effort: reasoning.Effort}
}

func normalizeVolcengineResponsesInput(input json.RawMessage) (json.RawMessage, error) {
	if len(input) == 0 {
		return input, nil
	}

	// Validate every input shape, including the string form accepted by the
	// Responses API. Only arrays can contain replayed response items.
	var validated json.RawMessage
	if err := common.Unmarshal(input, &validated); err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses input: %w", err)
	}
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return input, nil
	}

	var entries []json.RawMessage
	if err := common.Unmarshal(input, &entries); err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses input items: %w", err)
	}

	changed := false
	filtered := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		var item map[string]json.RawMessage
		if err := common.Unmarshal(entry, &item); err != nil {
			// Responses input arrays may contain non-object values. They are not
			// Codex replay items, so leave them untouched for Ark to validate.
			filtered = append(filtered, entry)
			continue
		}

		itemType, err := decodeJSONStringField(item, "type")
		if err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses input item type: %w", err)
		}
		// Codex replays compaction items it received from the gateway. Ark has no
		// such input type, so the summary becomes a user message and the
		// transport-only trigger is dropped.
		if replacement, drop, handled, replayErr := arkResponsesCompactionReplay(item, itemType); replayErr != nil {
			return nil, replayErr
		} else if handled {
			changed = true
			if !drop {
				filtered = append(filtered, replacement)
			}
			continue
		}

		itemChanged := false
		for _, field := range []string{
			"internal_chat_message_metadata_passthrough",
			"transformer_metadata",
			"additional_tools",
		} {
			if _, ok := item[field]; ok {
				delete(item, field)
				itemChanged = true
			}
		}
		if !itemChanged {
			filtered = append(filtered, entry)
			continue
		}

		encodedEntry, err := common.Marshal(item)
		if err != nil {
			return nil, fmt.Errorf("encode Volcengine Responses input item: %w", err)
		}
		filtered = append(filtered, encodedEntry)
		changed = true
	}
	if !changed {
		return input, nil
	}

	encoded, err := common.Marshal(filtered)
	if err != nil {
		return nil, fmt.Errorf("encode Volcengine Responses input: %w", err)
	}
	return encoded, nil
}

func normalizeVolcengineResponsesTools(tools json.RawMessage) (json.RawMessage, error) {
	if len(tools) == 0 {
		return tools, nil
	}

	var entries []json.RawMessage
	if err := common.Unmarshal(tools, &entries); err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses tools: %w", err)
	}

	filtered := make([]json.RawMessage, 0, len(entries))
	changed := false
	for _, entry := range entries {
		var tool map[string]json.RawMessage
		if err := common.Unmarshal(entry, &tool); err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses tool: %w", err)
		}
		var toolType string
		if rawType, ok := tool["type"]; ok {
			if err := common.Unmarshal(rawType, &toolType); err != nil {
				return nil, fmt.Errorf("decode Volcengine Responses tool type: %w", err)
			}
		}
		if toolType == "namespace" {
			changed = true
			continue
		}
		if toolType == "web_search" {
			if _, ok := tool["external_web_access"]; ok {
				delete(tool, "external_web_access")
				encodedEntry, err := common.Marshal(tool)
				if err != nil {
					return nil, fmt.Errorf("encode Volcengine Responses web search tool: %w", err)
				}
				entry = encodedEntry
				changed = true
			}
		}
		filtered = append(filtered, entry)
	}
	if !changed {
		return tools, nil
	}

	encoded, err := common.Marshal(filtered)
	if err != nil {
		return nil, fmt.Errorf("encode Volcengine Responses tools: %w", err)
	}
	return encoded, nil
}

func (a *Adaptor) RequiresImageRequestConversion(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	return dto.SeedreamFamily(info.UpstreamModelName) != "" || dto.SeedreamFamily(info.OriginModelName) != ""
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	if dto.SeedreamFamily(info.UpstreamModelName) != "" && (info.RelayMode == constant.RelayModeImagesGenerations || info.RelayMode == constant.RelayModeImagesEdits) {
		body, err := io.ReadAll(requestBody)
		if err != nil {
			return nil, err
		}
		if err = validateSeedreamDispatch(info, body); err != nil {
			return nil, err
		}
		requestBody = bytes.NewReader(body)
	}
	// A compaction turn is unary upstream but streamed downstream; keep the
	// client connection alive until the summary is ready.
	if stopKeepAlive := applyArkResponsesCompactionKeepAlive(c, info); stopKeepAlive != nil {
		storeArkResponsesCompactionKeepAlive(c, stopKeepAlive)
	}

	// Ordinary Volcengine Responses always stays on native POST /api/v3/responses.
	// Explicit cpa_sidecar must not redirect this mode through Chat/CPA; Coding
	// Plan and Chat relay paths are unaffected by this rule.
	if info.RelayMode == constant.RelayModeAudioSpeech {
		baseUrl := info.ChannelBaseUrl
		if baseUrl == "" {
			baseUrl = channelconstant.ChannelBaseURLs[channelconstant.ChannelTypeVolcEngine]
		}

		if baseUrl == channelconstant.ChannelBaseURLs[channelconstant.ChannelTypeVolcEngine] {
			if info.IsStream {
				return nil, nil
			}
		}
	}
	response, requestErr := channel.DoApiRequest(a, c, info, requestBody)
	if requestErr != nil {
		// No DoResponse will run for a failed dispatch, so the compaction
		// keep-alive must not outlive the request.
		if stopKeepAlive := consumeArkResponsesCompactionKeepAlive(c); stopKeepAlive != nil {
			stopKeepAlive()
		}
	}
	return response, requestErr
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if (info.RelayMode == constant.RelayModeImagesGenerations || info.RelayMode == constant.RelayModeImagesEdits) && dto.SeedreamFamily(info.UpstreamModelName) != "" {
		return seedreamImageResponse(c, resp, info)
	}
	if claude.IsResponsesRemoteCompactionV2(c) {
		if resp == nil || resp.Body == nil {
			return nil, types.NewError(errors.New("volcengine channel: empty upstream response"), types.ErrorCodeBadResponseBody)
		}
		if stopKeepAlive := consumeArkResponsesCompactionKeepAlive(c); stopKeepAlive != nil {
			defer stopKeepAlive()
		}
		if info != nil && info.ClientWantsStream {
			return arkResponsesCompactionStreamHandler(c, resp, info)
		}
		return arkResponsesCompactionHandler(c, resp, info)
	}
	if info.RelayFormat == types.RelayFormatClaude {
		if _, _, ok := volcengineCodingPlanBases(info.ChannelBaseUrl); ok {
			adaptor := claude.Adaptor{}
			return adaptor.DoResponse(c, resp, info)
		}
	}

	if info.RelayMode == constant.RelayModeAudioSpeech {
		encoding := mapEncoding(c.GetString(contextKeyResponseFormat))
		if info.IsStream {
			volcRequestInterface, exists := c.Get(contextKeyTTSRequest)
			if !exists {
				return nil, types.NewErrorWithStatusCode(
					errors.New("volcengine TTS request not found in context"),
					types.ErrorCodeBadRequestBody,
					http.StatusInternalServerError,
				)
			}

			volcRequest, ok := volcRequestInterface.(VolcengineTTSRequest)
			if !ok {
				return nil, types.NewErrorWithStatusCode(
					errors.New("invalid volcengine TTS request type"),
					types.ErrorCodeBadRequestBody,
					http.StatusInternalServerError,
				)
			}

			// Get the WebSocket URL
			requestURL, urlErr := a.GetRequestURL(info)
			if urlErr != nil {
				return nil, types.NewErrorWithStatusCode(
					urlErr,
					types.ErrorCodeBadRequestBody,
					http.StatusInternalServerError,
				)
			}
			return handleTTSWebSocketResponse(c, requestURL, volcRequest, info, encoding)
		}
		return handleTTSResponse(c, resp, info, encoding)
	}

	// Ordinary native Responses: normalize Ark SSE events for Codex and restore
	// name+namespace when request conversion produced a qualified-name map.
	if info.RelayMode == constant.RelayModeResponses &&
		!usesNativeCodingPlanResponses(info.ChannelBaseUrl) {
		mapping := loadResponsesFunctionNamespaceMap(c)
		rewritten, rewriteErr := maybeRewriteOrdinaryArkResponsesBody(resp, mapping)
		if rewriteErr != nil {
			return nil, types.NewError(rewriteErr, types.ErrorCodeBadResponseBody)
		}
		resp = rewritten
	}

	adaptor := openai.Adaptor{}
	usage, err = adaptor.DoResponse(c, resp, info)
	return
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
