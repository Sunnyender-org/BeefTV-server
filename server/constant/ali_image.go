package constant

import "strings"

const (
	// AliImageProtocolDashScopeAsyncV2 selects Alibaba Cloud DashScope's multimodal
	// asynchronous image generation & editing protocol:
	//   POST {base}/api/v1/services/aigc/image-generation/generation (X-DashScope-Async: enable)
	//   GET  {base}/api/v1/tasks/{task_id}
	AliImageProtocolDashScopeAsyncV2 = "dashscope_async_v2"

	AliAsyncImageLowTierMaxPixels       = int64(2_250_000)
	AliAsyncImageMinPixels              = int64(512 * 512)
	AliAsyncImageMaxPixels              = int64(2048 * 2048)
	AliAsyncImageMaxAspectRatio         = 8.0
	AliAsyncImageMaxReferences          = 10
	AliAsyncImageMaxOutputs             = 6
	AliAsyncImageNegativePromptMaxRunes = 500
)

// AliImageProtocolForRoute looks up an explicit per-model (or "default") protocol
// selector configured on a DashScope / Alibaba Cloud channel.
func AliImageProtocolForRoute(originModel, upstreamModel string, protocols map[string]string) string {
	if len(protocols) == 0 {
		return ""
	}
	for _, key := range []string{
		strings.TrimSpace(originModel),
		strings.TrimSpace(upstreamModel),
		"default",
	} {
		if key == "" {
			continue
		}
		if val := strings.ToLower(strings.TrimSpace(protocols[key])); val != "" {
			return val
		}
	}
	return ""
}

// IsAliDashScopeAsyncImageProtocol reports whether the selected route opts into
// the DashScope multimodal asynchronous image protocol.
func IsAliDashScopeAsyncImageProtocol(channelType int, originModel, upstreamModel string, protocols map[string]string) bool {
	if channelType != ChannelTypeAli {
		return false
	}
	return AliImageProtocolForRoute(originModel, upstreamModel, protocols) == AliImageProtocolDashScopeAsyncV2
}
