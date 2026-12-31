package middleware

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type requestEndpointKind int

const (
	requestEndpointUnknown requestEndpointKind = iota
	requestEndpointText
	requestEndpointResponsesCompact
	requestEndpointWebSearch
	requestEndpointImage
	requestEndpointGeminiPredict
	requestEndpointVideoGeneration
	requestEndpointMediaUpscale
	requestEndpointVideoErase
	requestEndpointTokenHub3D
	requestEndpointAudioSpeech
	requestEndpointAudioTranscriptions
	requestEndpointEmbeddings
	requestEndpointRerank
)

func newModelEndpointIncompatibleAPIError(msg string) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{
		Message: msg,
		Type:    "invalid_request_error",
		Code:    string(types.ErrorCodeInvalidRequest),
	}, http.StatusBadRequest, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
}

func abortModelEndpointIncompatible(c *gin.Context, msg string) {
	if c != nil && c.Request != nil && c.Request.URL != nil && isClaudeMessagesPath(c.Request.URL.Path) {
		userId := c.GetInt("id")
		c.JSON(http.StatusBadRequest, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": service.MessageWithRequestIDForSite(c, msg, c.GetString(common.RequestIdKey)),
			},
		})
		c.Abort()
		logger.LogError(c.Request.Context(), fmt.Sprintf("user %d | %s", userId, msg))
		return
	}
	abortWithOpenAIInvalidRequestMessage(c, http.StatusBadRequest, msg, types.ErrorCodeInvalidRequest)
}

func isClaudeMessagesPath(path string) bool {
	return path == "/v1/messages" || strings.HasPrefix(path, "/v1/messages/")
}

func pathMatchesExactOrPrefix(path string, candidates ...string) bool {
	for _, candidate := range candidates {
		if path == candidate || strings.HasPrefix(path, candidate+"/") {
			return true
		}
	}
	return false
}

func classifyRequestEndpoint(method, path string) requestEndpointKind {
	if path == "" {
		return requestEndpointUnknown
	}
	if strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/") {
		if strings.HasSuffix(path, ":embedContent") || strings.HasSuffix(path, ":batchEmbedContents") {
			return requestEndpointEmbeddings
		}
		if strings.HasSuffix(path, ":predict") {
			return requestEndpointGeminiPredict
		}
		return requestEndpointText
	}
	if relayconstant.IsResponsesCompactPath(path) {
		return requestEndpointResponsesCompact
	}
	if pathMatchesExactOrPrefix(path, "/v1/alpha/search") {
		return requestEndpointWebSearch
	}
	if pathMatchesExactOrPrefix(path,
		"/v1/chat/completions",
		"/pg/chat/completions",
		"/v1/completions",
		"/v1/moderations",
		"/v1/messages",
		"/v1/messages/count_tokens",
		"/v1/realtime",
	) || relayconstant.IsResponsesPath(path) {
		return requestEndpointText
	}
	if pathMatchesExactOrPrefix(path,
		"/v1/images/generations",
		"/pg/images/generations",
		"/v1/images/edits",
		"/v1/edits",
		"/v1/images/generations/jobs",
		"/v1/images/edits/jobs",
	) {
		return requestEndpointImage
	}
	if method == http.MethodPost {
		switch path {
		case "/v1/videos", "/v1/video/generations", "/v1/videos/generations", "/v1/videos/edits":
			return requestEndpointVideoGeneration
		case "/v1/media-upscale/tasks", "/v1/media-upscale/estimate":
			return requestEndpointMediaUpscale
		case "/v1/3d/tasks":
			return requestEndpointTokenHub3D
		case "/v1/video-subtitle-erase/tasks", "/v1/video-subtitle-erase/estimate",
			"/v1/video-smart-erase/tasks", "/v1/video-smart-erase/estimate":
			return requestEndpointVideoErase
		case "/v1/audio/speech":
			return requestEndpointAudioSpeech
		case "/v1/audio/transcriptions", "/v1/audio/translations":
			return requestEndpointAudioTranscriptions
		case "/v1/embeddings":
			return requestEndpointEmbeddings
		case "/v1/rerank":
			return requestEndpointRerank
		}
		if strings.HasPrefix(path, "/v1/engines/") && strings.HasSuffix(path, "/embeddings") {
			return requestEndpointEmbeddings
		}
	}
	return requestEndpointUnknown
}

func validateModelEndpointCompatibility(c *gin.Context, channel *model.Channel, modelName string) (string, bool) {
	if c == nil || c.Request == nil || c.Request.URL == nil || channel == nil {
		return "", false
	}
	kind := classifyRequestEndpoint(c.Request.Method, c.Request.URL.Path)
	if kind == requestEndpointUnknown {
		return "", false
	}

	rawModel := strings.TrimSpace(modelName)
	baseModel := rawModel
	if base, ok := ratio_setting.CompactBaseModelName(baseModel); ok {
		baseModel = strings.TrimSpace(base)
	}
	if baseModel == "" {
		return "", false
	}

	mappedModel := ""
	if mapped, ok := relaycommon.ResolveModelMappingChain(baseModel, channel.GetModelMapping()); ok {
		mappedModel = strings.TrimSpace(mapped)
		if mappedModel == baseModel {
			mappedModel = ""
		}
	}

	currentEndpoint := formatCurrentRequestEndpoint(c.Request.Method, c.Request.URL.Path)

	if mediaType, ok := seedAudioManagedMediaType(baseModel, mappedModel); ok {
		platform := c.GetString("platform")
		if mediaType == "video" {
			if kind == requestEndpointVideoGeneration && platform == string(constant.TaskPlatformArkSeedAudio) {
				return "", false
			}
			return formatIncompatibleEndpointMessage(baseModel, currentEndpoint, "受管媒体任务接口 POST /v1/media/tasks（media_type=video，operation=video_translation）"), true
		}
		if kind == requestEndpointAudioSpeech && platform == string(constant.TaskPlatformArkSeedAudio) {
			return "", false
		}
		return formatIncompatibleEndpointMessage(baseModel, currentEndpoint, "受管媒体任务接口 POST /v1/media/tasks（media_type=audio）"), true
	}

	endpoints, hasExplicitOverride := resolveModelSupportedEndpoints(channel, rawModel, baseModel, mappedModel)
	hasTextEndpoint := containsTextEndpoint(endpoints)
	supportsText := hasTextEndpoint && (hasExplicitOverride || !isDedicatedNonTextModel(baseModel, mappedModel))
	allowHeuristicMedia := hasTextEndpoint && !hasExplicitOverride

	switch kind {
	case requestEndpointText:
		if supportsText {
			return "", false
		}
	case requestEndpointResponsesCompact:
		apiType, _ := common.ChannelType2APIType(channel.Type)
		if slices.Contains(endpoints, constant.EndpointTypeOpenAIResponseCompact) || (supportsText && apiType == constant.APITypeOpenAI) {
			return "", false
		}
	case requestEndpointWebSearch:
		if supportsText && (channel.Type == constant.ChannelTypeOpenAI || channel.Type == constant.ChannelTypeCodex) {
			return "", false
		}
	case requestEndpointImage:
		if slices.Contains(endpoints, constant.EndpointTypeImageGeneration) ||
			(allowHeuristicMedia && isKnownImageCapableModel(baseModel, mappedModel)) {
			return "", false
		}
	case requestEndpointGeminiPredict:
		isGeminiChannel := channel.Type == constant.ChannelTypeGemini ||
			channel.Type == constant.ChannelTypeVertexAi ||
			slices.Contains(endpoints, constant.EndpointTypeGemini)
		isImageCapable := slices.Contains(endpoints, constant.EndpointTypeImageGeneration) ||
			(allowHeuristicMedia && isKnownImageCapableModel(baseModel, mappedModel))
		if isGeminiChannel && isImageCapable {
			return "", false
		}
	case requestEndpointVideoGeneration:
		if !hasExplicitOverride && isHy3DModel(baseModel, mappedModel) {
			return formatIncompatibleEndpointMessage(baseModel, currentEndpoint, "3D 模型生成接口 POST /v1/3d/tasks"), true
		}
		if !hasExplicitOverride && isUpscaleModel(baseModel, mappedModel) {
			return formatIncompatibleEndpointMessage(baseModel, currentEndpoint, "画质增强接口 POST /v1/media-upscale/tasks"), true
		}
		if !hasExplicitOverride && isVideoEraseModel(baseModel, mappedModel) {
			return formatIncompatibleEndpointMessage(baseModel, currentEndpoint, "视频擦除接口 "+canonicalVideoEraseRouteHint(baseModel, mappedModel)), true
		}
		if slices.Contains(endpoints, constant.EndpointTypeOpenAIVideo) {
			return "", false
		}
	case requestEndpointMediaUpscale:
		if isUpscaleModel(baseModel, mappedModel) {
			return "", false
		}
	case requestEndpointVideoErase:
		if isVideoEraseModel(baseModel, mappedModel) {
			return "", false
		}
	case requestEndpointTokenHub3D:
		if isHy3DModel(baseModel, mappedModel) {
			return "", false
		}
	case requestEndpointAudioSpeech:
		if slices.Contains(endpoints, constant.EndpointTypeAudioSpeech) ||
			(allowHeuristicMedia && isKnownSpeechModel(baseModel, mappedModel)) {
			return "", false
		}
	case requestEndpointAudioTranscriptions:
		if slices.Contains(endpoints, constant.EndpointTypeAudioTranscriptions) ||
			(allowHeuristicMedia && isKnownTranscriptionModel(baseModel, mappedModel)) {
			return "", false
		}
	case requestEndpointEmbeddings:
		if slices.Contains(endpoints, constant.EndpointTypeEmbeddings) ||
			(allowHeuristicMedia && isKnownEmbeddingModel(baseModel, mappedModel)) {
			return "", false
		}
	case requestEndpointRerank:
		if slices.Contains(endpoints, constant.EndpointTypeJinaRerank) ||
			(allowHeuristicMedia && isKnownRerankModel(baseModel, mappedModel)) {
			return "", false
		}
	default:
		return "", false
	}

	hint := recommendedEndpointHint(baseModel, mappedModel, endpoints, hasExplicitOverride)
	return formatIncompatibleEndpointMessage(baseModel, currentEndpoint, hint), true
}

func resolveModelSupportedEndpoints(channel *model.Channel, rawModel, baseModel, mappedModel string) ([]constant.EndpointType, bool) {
	if rawModel != "" && rawModel != baseModel {
		if explicit, ok := model.GetModelExplicitEndpointTypes(rawModel); ok {
			return explicit, true
		}
	}
	if explicit, ok := model.GetModelExplicitEndpointTypes(baseModel); ok {
		return explicit, true
	}
	if mappedModel != "" && mappedModel != baseModel {
		if explicit, ok := model.GetModelExplicitEndpointTypes(mappedModel); ok {
			return explicit, true
		}
	}

	endpoints := slices.Clone(common.GetEndpointTypesByChannelType(channel.Type, baseModel))
	if mappedModel != "" && mappedModel != baseModel {
		mappedEndpoints := common.GetEndpointTypesByChannelType(channel.Type, mappedModel)
		if !containsAnySpecializedEndpoint(endpoints) && containsAnySpecializedEndpoint(mappedEndpoints) {
			endpoints = slices.Clone(mappedEndpoints)
		}
	}

	if !containsAnySpecializedEndpoint(endpoints) && isConfiguredVideoModel(baseModel, mappedModel) {
		endpoints = []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}

	if channel.Setting != nil && *channel.Setting != "" {
		settings := channel.GetSetting()
		if channelHasModelImageSetting(settings, baseModel) || (mappedModel != "" && channelHasModelImageSetting(settings, mappedModel)) {
			endpoints = appendEndpointIfMissing(endpoints, constant.EndpointTypeImageGeneration)
		}
		if settings.LaoliVideo != nil {
			endpoints = appendEndpointIfMissing(endpoints, constant.EndpointTypeOpenAIVideo)
		}
	}

	return endpoints, false
}

func isConfiguredVideoModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		if _, ok := ratio_setting.ConfiguredVideoModel(name); ok {
			return true
		}
		_, ok := ratio_setting.ResolveEnterpriseVideoModel(name)
		return ok
	})
}

func channelHasModelImageSetting(settings dto.ChannelSettings, modelName string) bool {
	if modelName == "" {
		return false
	}
	if _, ok := settings.ImageCapabilities[modelName]; ok {
		return true
	}
	if len(settings.ImageRoutes[modelName]) > 0 {
		return true
	}
	return strings.TrimSpace(settings.ImageMediaProtocol[modelName]) != ""
}

func appendEndpointIfMissing(endpoints []constant.EndpointType, target constant.EndpointType) []constant.EndpointType {
	if slices.Contains(endpoints, target) {
		return endpoints
	}
	return append(endpoints, target)
}

func containsAnySpecializedEndpoint(endpoints []constant.EndpointType) bool {
	for _, ep := range endpoints {
		switch ep {
		case constant.EndpointTypeImageGeneration,
			constant.EndpointTypeOpenAIVideo,
			constant.EndpointTypeAudioSpeech,
			constant.EndpointTypeAudioTranscriptions,
			constant.EndpointTypeEmbeddings,
			constant.EndpointTypeJinaRerank:
			return true
		}
	}
	return false
}

func containsTextEndpoint(endpoints []constant.EndpointType) bool {
	for _, ep := range endpoints {
		switch ep {
		case constant.EndpointTypeOpenAI,
			constant.EndpointTypeOpenAIResponse,
			constant.EndpointTypeAnthropic,
			constant.EndpointTypeGemini:
			return true
		}
	}
	return false
}

func seedAudioManagedMediaType(baseModel, mappedModel string) (string, bool) {
	for _, candidate := range []string{baseModel, mappedModel} {
		lower := strings.ToLower(strings.TrimSpace(candidate))
		if lower == "" {
			continue
		}
		if spec, ok := ratio_setting.SeedAudioForModel(lower); ok {
			return spec.MediaType, true
		}
		if strings.HasPrefix(lower, "dola-seed-audio-1-5") || strings.HasPrefix(lower, "doubao-seed-audio-1-5") {
			return "audio", true
		}
	}
	return "", false
}

func modelLeafSegment(lower string) string {
	if idx := strings.LastIndex(lower, "/"); idx >= 0 && idx+1 < len(lower) {
		return lower[idx+1:]
	}
	return lower
}

func anyModelMatches(baseModel, mappedModel string, fn func(string) bool) bool {
	if fn(baseModel) {
		return true
	}
	if mappedModel != "" && mappedModel != baseModel && fn(mappedModel) {
		return true
	}
	return false
}

func isDedicatedNonTextModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		return dedicatedNonTextEndpointHint(name) != ""
	})
}

func dedicatedNonTextEndpointHint(modelName string) string {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if lower == "" {
		return ""
	}
	for _, candidate := range []string{lower, modelLeafSegment(lower)} {
		switch {
		case strings.HasPrefix(candidate, "text-embedding-"),
			strings.HasPrefix(candidate, "doubao-embedding"),
			strings.HasPrefix(candidate, "qwen3-embedding"),
			strings.HasPrefix(candidate, "gemini-embedding"):
			return "向量嵌入接口 POST /v1/embeddings"
		case strings.HasPrefix(candidate, "bge-reranker"),
			strings.HasPrefix(candidate, "jina-reranker"),
			strings.HasPrefix(candidate, "cohere-rerank"):
			return "重排接口 POST /v1/rerank"
		case strings.HasPrefix(candidate, "whisper-"):
			return "语音转写接口 POST /v1/audio/transcriptions 或 POST /v1/audio/translations"
		case candidate == "tts-1",
			candidate == "tts-1-hd",
			strings.HasPrefix(candidate, "gpt-4o-mini-tts"):
			return "语音合成接口 POST /v1/audio/speech"
		}
	}
	return ""
}

func isKnownImageCapableModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, isSingleKnownImageCapableModel)
}

func isSingleKnownImageCapableModel(modelName string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if lower == "" {
		return false
	}
	if common.IsImageGenerationModel(lower) ||
		constant.SeedreamFamily(lower) != "" ||
		constant.TencentImageFamily(lower) != "" ||
		constant.IsGptImageToolModel(lower) {
		return true
	}
	seg := modelLeafSegment(lower)
	if seg == "dall-e" || strings.HasPrefix(seg, "dall-e-") {
		return true
	}
	if strings.Contains(lower, "video") ||
		strings.Contains(lower, "audio") ||
		strings.Contains(lower, "speech") ||
		strings.Contains(lower, "whisper") ||
		strings.Contains(lower, "-tts") ||
		strings.HasPrefix(seg, "tts-") ||
		strings.Contains(lower, "-asr") ||
		strings.HasPrefix(seg, "asr-") {
		return false
	}
	for _, token := range []string{
		"nano-banana",
		"cogview",
		"kolors",
		"wanx",
		"qwen-image",
		"grok-2-image",
		"grok-imagine-image",
		"seedream",
		"seededit",
		"imagen",
		"midjourney",
		"ideogram",
		"recraft",
		"stable-diffusion",
		"sdxl",
		"sd3",
		"hidream",
		"hunyuan-image",
		"hy-image",
		"kling-image",
		"jimeng-image",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return strings.Contains(lower, "-image") || strings.HasPrefix(seg, "image-")
}

func isHy3DModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		return ratio_setting.IsAny3DModel(name) || ratio_setting.IsArkSeed3DUpstreamModel(name)
	})
}

func isUpscaleModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return false
		}
		if route, ok := common.VideoOnlyTaskRoute(lower); ok && route == "/v1/media-upscale/tasks" {
			return true
		}
		if _, ok := ratio_setting.FalUpscaleForModel(lower); ok {
			return true
		}
		_, ok := ratio_setting.MPSUpscaleForModel(lower)
		return ok
	})
}

func isVideoEraseModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return false
		}
		if ratio_setting.IsMPSSubtitleEraseModel(lower) {
			return true
		}
		route, ok := common.VideoOnlyTaskRoute(lower)
		return ok && (route == "/v1/video-subtitle-erase/tasks" || route == "/v1/video-smart-erase/tasks")
	})
}

func canonicalVideoEraseRouteHint(baseModel, mappedModel string) string {
	for _, name := range []string{baseModel, mappedModel} {
		if route, ok := common.VideoOnlyTaskRoute(name); ok &&
			(route == "/v1/video-subtitle-erase/tasks" || route == "/v1/video-smart-erase/tasks") {
			return "POST " + route
		}
	}
	return "POST /v1/video-subtitle-erase/tasks 或 POST /v1/video-smart-erase/tasks"
}

func isKnownSpeechModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return false
		}
		seg := modelLeafSegment(lower)
		return strings.HasPrefix(seg, "tts-") ||
			strings.Contains(seg, "-tts") ||
			strings.HasPrefix(seg, "gpt-4o-mini-tts") ||
			strings.Contains(seg, "cosyvoice") ||
			strings.Contains(seg, "sambert") ||
			strings.Contains(seg, "fish-speech") ||
			strings.Contains(seg, "kokoro") ||
			seg == "bark" || strings.HasPrefix(seg, "bark-") ||
			strings.Contains(seg, "orpheus") ||
			strings.HasPrefix(seg, "speech-") ||
			strings.Contains(seg, "-speech-") ||
			strings.HasSuffix(seg, "-speech") ||
			strings.HasPrefix(seg, "minimax-speech-") ||
			strings.HasPrefix(seg, "minimax-music-") ||
			strings.HasPrefix(seg, "mureka-music-") ||
			strings.HasPrefix(seg, "seed-audio-") ||
			strings.HasPrefix(lower, "vod/minimaxmusic/") ||
			strings.HasPrefix(lower, "vod/mureka/") ||
			seg == "custom-model-sa-1.0" ||
			strings.Contains(seg, "qwen3-tts")
	})
}

func isKnownTranscriptionModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return false
		}
		seg := modelLeafSegment(lower)
		return strings.Contains(seg, "whisper") ||
			strings.Contains(seg, "-transcribe") ||
			strings.Contains(seg, "paraformer") ||
			strings.Contains(seg, "sensevoice") ||
			strings.Contains(seg, "fun-asr") ||
			strings.HasPrefix(seg, "asr-") ||
			strings.Contains(seg, "-asr-") ||
			strings.HasSuffix(seg, "-asr")
	})
}

func isKnownEmbeddingModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return false
		}
		seg := modelLeafSegment(lower)
		if strings.Contains(seg, "rerank") {
			return false
		}
		return strings.Contains(seg, "embedding") ||
			strings.Contains(seg, "embed") ||
			strings.HasPrefix(seg, "bge-") ||
			strings.HasPrefix(seg, "e5-") || strings.Contains(seg, "-e5-") ||
			strings.HasPrefix(seg, "gte-") ||
			strings.HasPrefix(seg, "m3e-") ||
			strings.HasPrefix(seg, "voyage-") ||
			strings.HasPrefix(seg, "embo-") ||
			strings.Contains(seg, "text-similarity") ||
			strings.Contains(seg, "text-search")
	})
}

func isKnownRerankModel(baseModel, mappedModel string) bool {
	return anyModelMatches(baseModel, mappedModel, func(name string) bool {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" {
			return false
		}
		return strings.Contains(modelLeafSegment(lower), "rerank")
	})
}

func formatCurrentRequestEndpoint(method, path string) string {
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.TrimSpace(path)
	if method == "" {
		return path
	}
	if path == "" {
		return method
	}
	return method + " " + path
}

func formatIncompatibleEndpointMessage(baseModel, currentEndpoint, recommended string) string {
	prefix := fmt.Sprintf("模型 %s 不支持当前接口", baseModel)
	if currentEndpoint != "" {
		prefix = fmt.Sprintf("模型 %s 不支持当前接口（%s）", baseModel, currentEndpoint)
	}
	if recommended == "" {
		return prefix
	}
	if strings.HasSuffix(recommended, "）") {
		return fmt.Sprintf("%s，请改用%s调用", prefix, recommended)
	}
	return fmt.Sprintf("%s，请改用%s 调用", prefix, recommended)
}

func recommendedEndpointHint(baseModel, mappedModel string, endpoints []constant.EndpointType, hasExplicitOverride bool) string {
	if !hasExplicitOverride {
		if isHy3DModel(baseModel, mappedModel) {
			return "3D 模型生成接口 POST /v1/3d/tasks"
		}
		if isUpscaleModel(baseModel, mappedModel) {
			return "画质增强接口 POST /v1/media-upscale/tasks"
		}
		if isVideoEraseModel(baseModel, mappedModel) {
			return "视频擦除接口 " + canonicalVideoEraseRouteHint(baseModel, mappedModel)
		}
		if hint := dedicatedNonTextEndpointHint(baseModel); hint != "" {
			return hint
		}
		if mappedModel != "" {
			if hint := dedicatedNonTextEndpointHint(mappedModel); hint != "" {
				return hint
			}
		}
	}

	categories := make([]string, 0, 2)
	paths := make([]string, 0, 3)
	addCategory := func(c string) {
		if c != "" && !slices.Contains(categories, c) {
			categories = append(categories, c)
		}
	}
	addPath := func(p string) {
		if p != "" && !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}

	hasTextNonOpenAI := slices.Contains(endpoints, constant.EndpointTypeAnthropic) ||
		slices.Contains(endpoints, constant.EndpointTypeGemini)

	for _, ep := range endpoints {
		switch ep {
		case constant.EndpointTypeOpenAIVideo:
			addCategory("视频生成")
			if route, ok := common.VideoOnlyTaskRoute(baseModel); ok {
				addPath("POST " + route)
			} else if mappedModel != "" {
				if route, ok := common.VideoOnlyTaskRoute(mappedModel); ok {
					addPath("POST " + route)
				} else {
					addPath("POST /v1/videos")
				}
			} else {
				addPath("POST /v1/videos")
			}
		case constant.EndpointTypeImageGeneration:
			addCategory("图片生成")
			addPath("POST /v1/images/generations")
			addPath("POST /v1/images/edits")
		case constant.EndpointTypeAudioSpeech:
			addCategory("语音合成")
			addPath("POST /v1/audio/speech")
		case constant.EndpointTypeAudioTranscriptions:
			addCategory("语音转写")
			addPath("POST /v1/audio/transcriptions")
			addPath("POST /v1/audio/translations")
		case constant.EndpointTypeEmbeddings:
			addCategory("向量嵌入")
			addPath("POST /v1/embeddings")
		case constant.EndpointTypeJinaRerank:
			addCategory("重排")
			addPath("POST /v1/rerank")
		case constant.EndpointTypeAnthropic:
			addCategory("对话")
			addPath("POST /v1/messages")
		case constant.EndpointTypeGemini:
			addCategory("对话")
			addPath("POST /v1beta/models/{model}:generateContent")
		case constant.EndpointTypeOpenAI:
			addCategory("对话")
			addPath("POST /v1/chat/completions")
			if !hasTextNonOpenAI && len(endpoints) == 1 {
				addPath("POST /v1/responses")
			}
		case constant.EndpointTypeOpenAIResponse:
			addCategory("对话")
			addPath("POST /v1/responses")
		case constant.EndpointTypeOpenAIResponseCompact:
			addCategory("对话")
			addPath("POST /v1/responses/compact")
		}
	}
	if len(paths) == 0 {
		return ""
	}
	if len(categories) == 0 {
		return strings.Join(paths, " 或 ")
	}
	return strings.Join(categories, "或") + "接口 " + strings.Join(paths, " 或 ")
}
