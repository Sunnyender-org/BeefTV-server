package common

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

// GetEndpointTypesByChannelType 获取渠道最优先端点类型（所有的渠道都支持 OpenAI 端点）
func GetEndpointTypesByChannelType(channelType int, modelName string) []constant.EndpointType {
	if channelType == constant.ChannelTypeVolcEngine && constant.SeedreamFamily(modelName) != "" {
		return []constant.EndpointType{constant.EndpointTypeImageGeneration}
	}
	if IsVideoOnlyModel(modelName) {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	if channelType == constant.ChannelTypeFal || channelType == constant.ChannelTypeHiggsfield {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	// TokenHub media models use dedicated audio routes, not chat completions.
	if channelType == constant.ChannelTypeTencent {
		name := strings.ToLower(strings.TrimSpace(modelName))
		switch {
		case name == "midjourney-v8.2" || strings.HasPrefix(name, "vod/mj/"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case name == "hy-image-v3" || strings.HasPrefix(name, "gpt-image-"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case name == "tencent-og-image2" || name == "tencent-og-image2.5-flare" || name == "tencent-og-image2.5-sunburst" || name == "tencent-og-image2.6-flare" || name == "tencent-og-image2.6-sunburst":
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case strings.HasPrefix(name, "vod/og/"):
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case name == "custom-model-og-v2" || name == "custom-model-og-v2.5-f" || name == "custom-model-og-v2.5-s" || name == "custom-model-og-v2.6-f" || name == "custom-model-og-v2.6-s":
			return []constant.EndpointType{constant.EndpointTypeImageGeneration}
		case name == "hy-asr-3.0-preview":
			return []constant.EndpointType{constant.EndpointTypeAudioTranscriptions}
		case strings.HasPrefix(name, "minimax-speech-"), strings.HasPrefix(name, "minimax-music-"):
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		case name == "seed-audio-1.0", name == "custom-model-sa-1.0":
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		case name == "mureka-music-v8", name == "mureka-music-v9", name == "vod/minimaxmusic/2.6", name == "vod/mureka/song_8", name == "vod/mureka/song_9":
			return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
		}
	}
	if channelType == constant.ChannelTypeDoubaoVideo {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	if channelType == constant.ChannelTypeAli && modelName == "wan3.0-video" {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	if channelType == constant.ChannelTypeOpenAI && strings.EqualFold(strings.TrimSpace(modelName), "qwen3-tts-beeftv") {
		return []constant.EndpointType{constant.EndpointTypeAudioSpeech}
	}
	if channelType == constant.ChannelTypeOpenAI && IsImageGenerationModel(modelName) {
		return []constant.EndpointType{constant.EndpointTypeImageGeneration}
	}
	var endpointTypes []constant.EndpointType
	switch channelType {
	case constant.ChannelTypeJina:
		endpointTypes = []constant.EndpointType{constant.EndpointTypeJinaRerank}
	//case constant.ChannelTypeMidjourney, constant.ChannelTypeMidjourneyPlus:
	//	endpointTypes = []constant.EndpointType{constant.EndpointTypeMidjourney}
	//case constant.ChannelTypeSunoAPI:
	//	endpointTypes = []constant.EndpointType{constant.EndpointTypeSuno}
	//case constant.ChannelTypeKling:
	//	endpointTypes = []constant.EndpointType{constant.EndpointTypeKling}
	//case constant.ChannelTypeJimeng:
	//	endpointTypes = []constant.EndpointType{constant.EndpointTypeJimeng}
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
	case constant.ChannelTypeSora:
		endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	default:
		if IsOpenAIResponseOnlyModel(modelName) {
			endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAIResponse}
		} else {
			endpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAI}
		}
	}
	if IsImageGenerationModel(modelName) {
		// add to first
		endpointTypes = append([]constant.EndpointType{constant.EndpointTypeImageGeneration}, endpointTypes...)
	}
	return endpointTypes
}
