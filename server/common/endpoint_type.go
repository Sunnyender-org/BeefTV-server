package common

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

// GetEndpointTypesByChannelType 获取渠道最优先端点类型（所有的渠道都支持 OpenAI 端点）
func GetEndpointTypesByChannelType(channelType int, modelName string) []constant.EndpointType {
	trimmedLower := strings.ToLower(strings.TrimSpace(modelName))
	if channelType != constant.ChannelTypeOpenRouter && constant.SeedreamFamily(trimmedLower) != "" {
		return []constant.EndpointType{constant.EndpointTypeImageGeneration}
	}
	if channelType == constant.ChannelTypeVolcEngine || channelType == constant.ChannelTypeDoubaoVideo {
		switch {
		case trimmedLower == "seed-audio-1.5-video-translation":
			return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
		case trimmedLower == "seed-audio-1.5",
			trimmedLower == "seed-audio-1.5-stem-separation",
			trimmedLower == "seed-audio-1.5-video-dubbing",
			strings.HasPrefix(trimmedLower, "dola-seed-audio-1-5"),
			strings.HasPrefix(trimmedLower, "doubao-seed-audio-1-5"):
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		case trimmedLower == "coze-2-2-turbo" || strings.HasPrefix(trimmedLower, "coze-2-2-turbo-"):
			return []constant.EndpointType{constant.EndpointTypeOpenAIResponse, constant.EndpointTypeOpenAI}
		}
	}
	if IsVideoOnlyModel(modelName) {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	switch channelType {
	case constant.ChannelTypeFal,
		constant.ChannelTypeHiggsfield,
		constant.ChannelTypeSandAI,
		constant.ChannelTypeDoubaoVideo,
		constant.ChannelTypeSora,
		constant.ChannelTypeKling,
		constant.ChannelTypeVidu:
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	case constant.ChannelTypeGptImage,
		constant.ChannelTypeMidjourney,
		constant.ChannelTypeMidjourneyPlus:
		return []constant.EndpointType{constant.EndpointTypeImageGeneration}
	case constant.ChannelTypeJimeng:
		switch {
		case strings.Contains(trimmedLower, "video"):
			return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
		case strings.Contains(trimmedLower, "aes"),
			strings.Contains(trimmedLower, "t2i"),
			strings.Contains(trimmedLower, "i2i"),
			strings.Contains(trimmedLower, "image"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		default:
			return []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAIVideo}
		}
	case constant.ChannelTypeKlingV4:
		switch {
		case constant.IsKlingV4ImageModel(trimmedLower) || strings.Contains(trimmedLower, "image"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		default:
			return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
		}
	case constant.ChannelTypeJina:
		switch {
		case strings.Contains(trimmedLower, "rerank"):
			return []constant.EndpointType{constant.EndpointTypeJinaRerank}
		case strings.Contains(trimmedLower, "embed"), strings.Contains(trimmedLower, "clip"):
			return []constant.EndpointType{constant.EndpointTypeEmbeddings}
		default:
			return []constant.EndpointType{constant.EndpointTypeJinaRerank, constant.EndpointTypeEmbeddings}
		}
	}
	// TokenHub and provider-specific media / embedding models use dedicated routes, not chat completions.
	switch channelType {
	case constant.ChannelTypeTencent:
		switch {
		case trimmedLower == "midjourney-v8.2" || strings.HasPrefix(trimmedLower, "vod/mj/"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case trimmedLower == "nano-banana-3" || strings.HasPrefix(trimmedLower, "vod/gg/"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case trimmedLower == "hy-image-v3" || strings.HasPrefix(trimmedLower, "gpt-image-"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case trimmedLower == "tencent-og-image2" || trimmedLower == "tencent-og-image2.5-flare" || trimmedLower == "tencent-og-image2.5-sunburst" || trimmedLower == "tencent-og-image2.6-flare" || trimmedLower == "tencent-og-image2.6-sunburst":
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case strings.HasPrefix(trimmedLower, "vod/og/"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case trimmedLower == "custom-model-og-v2" || trimmedLower == "custom-model-og-v2.5-f" || trimmedLower == "custom-model-og-v2.5-s" || trimmedLower == "custom-model-og-v2.6-f" || trimmedLower == "custom-model-og-v2.6-s":
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case strings.HasPrefix(trimmedLower, TokenHubMagiUpstreamModelPrefix) || strings.HasPrefix(trimmedLower, VODMagiUpstreamModelPrefix) || strings.HasPrefix(trimmedLower, VODKlingUpstreamModelPrefix) || strings.HasPrefix(trimmedLower, VODPixVerseUpstreamModelPrefix) || strings.HasPrefix(trimmedLower, "wand-vega-previs-"):
			return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
		case trimmedLower == "hy-asr-3.0-preview":
			return []constant.EndpointType{constant.EndpointTypeAudioTranscriptions}
		case strings.HasPrefix(trimmedLower, "minimax-speech-"), strings.HasPrefix(trimmedLower, "minimax-music-"):
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		case trimmedLower == "seed-audio-1.0", trimmedLower == "custom-model-sa-1.0":
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		case trimmedLower == "mureka-music-v8", trimmedLower == "mureka-music-v9", trimmedLower == "mureka-music-v9.5", trimmedLower == "vod/minimaxmusic/2.6", trimmedLower == "vod/mureka/song_8", trimmedLower == "vod/mureka/song_9":
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		}
	case constant.ChannelTypeOpenAI:
		if trimmedLower == "qwen3-tts-beeftv" {
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		}
	case constant.ChannelTypeMiniMax:
		if strings.HasPrefix(trimmedLower, "embo-01") {
			return []constant.EndpointType{constant.EndpointTypeEmbeddings}
		}
	}
	if IsImageGenerationModel(modelName) || isPureProviderImageModel(trimmedLower) {
		if channelType == constant.ChannelTypeOpenRouter {
			return []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI}
		}
		return []constant.EndpointType{constant.EndpointTypeImageGeneration}
	}
	var endpointTypes []constant.EndpointType
	switch channelType {
	case constant.ChannelTypeAws:
		fallthrough
	case constant.ChannelTypeAnthropic:
		endpointTypes = []constant.EndpointType{constant.EndpointTypeAnthropic, constant.EndpointTypeOpenAI}
	case constant.ChannelTypeVertexAi:
		fallthrough
	case constant.ChannelTypeGemini:
		endpointTypes = []constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeOpenAI}
	case constant.ChannelTypeOpenRouter: // OpenRouter 只支持 OpenAI 端点
		endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAI}
	case constant.ChannelTypeXai:
		endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse}
	default:
		if IsOpenAIResponseOnlyModel(modelName) {
			endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAIResponse}
		} else {
			endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAI}
		}
	}
	return endpointTypes
}

func isPureProviderImageModel(trimmedLower string) bool {
	if trimmedLower == "" {
		return false
	}
	seg := trimmedLower
	if idx := strings.LastIndex(trimmedLower, "/"); idx >= 0 && idx+1 < len(trimmedLower) {
		seg = trimmedLower[idx+1:]
	}
	for _, candidate := range []string{trimmedLower, seg} {
		if strings.HasPrefix(candidate, "image-01") ||
			strings.HasPrefix(candidate, "grok-2-image") ||
			strings.HasPrefix(candidate, "grok-imagine-image") ||
			strings.HasPrefix(candidate, "wanx") ||
			(strings.HasPrefix(candidate, "wan") && (strings.Contains(candidate, "-t2i") || strings.Contains(candidate, "-i2i"))) ||
			strings.HasPrefix(candidate, "qwen-image") ||
			strings.HasPrefix(candidate, "doubao-seededit") ||
			strings.HasPrefix(candidate, "cogview") {
			return true
		}
	}
	return false
}
