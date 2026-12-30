package common

import (
	"strings"

	commonpkg "github.com/QuantumNous/new-api/common"
)

// SanitizeUnsupportedModelParams removes request fields that are known to be
// rejected by a model family even when clients send them through OpenAI-
// compatible endpoints or pass-through mode.
func SanitizeUnsupportedModelParams(jsonData []byte, info *RelayInfo) ([]byte, error) {
	var payload map[string]any
	if err := commonpkg.Unmarshal(jsonData, &payload); err != nil {
		return nil, err
	}

	changed := false
	switch {
	case isGPT5FamilyPayload(payload, info):
		for _, key := range []string{"temperature", "top_p", "logprobs", "top_logprobs"} {
			if _, ok := payload[key]; ok {
				delete(payload, key)
				changed = true
			}
		}
	case isKimiK32FlashPayload(payload, info):
		// Kimi K3.2 Flash enforces fixed sampling parameters on Ark/Moonshot:
		// temperature=1, presence_penalty=0, frequency_penalty=0.
		if val, ok := payload["temperature"]; ok && !jsonNumberEquals(val, 1) {
			delete(payload, "temperature")
			changed = true
		}
		for _, key := range []string{"presence_penalty", "frequency_penalty"} {
			if val, ok := payload[key]; ok && !jsonNumberEquals(val, 0) {
				delete(payload, key)
				changed = true
			}
		}
	default:
		return jsonData, nil
	}

	if !changed {
		return jsonData, nil
	}
	return commonpkg.Marshal(payload)
}

func jsonNumberEquals(value any, target float64) bool {
	switch v := value.(type) {
	case float64:
		return v == target
	case int:
		return float64(v) == target
	case int64:
		return float64(v) == target
	default:
		return false
	}
}

func isKimiK32FlashPayload(payload map[string]any, info *RelayInfo) bool {
	if model, _ := payload["model"].(string); isKimiK32FlashModel(model) {
		return true
	}
	if info == nil {
		return false
	}
	if isKimiK32FlashModel(info.OriginModelName) {
		return true
	}
	return info.ChannelMeta != nil && isKimiK32FlashModel(info.ChannelMeta.UpstreamModelName)
}

func isKimiK32FlashModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(lower, "kimi-k3.2-flash") || strings.HasPrefix(lower, "kimi-k3-2-flash")
}

func isGPT5FamilyPayload(payload map[string]any, info *RelayInfo) bool {
	if model, _ := payload["model"].(string); isGPT5FamilyModel(model) {
		return true
	}
	if info == nil {
		return false
	}
	if isGPT5FamilyModel(info.OriginModelName) {
		return true
	}
	return info.ChannelMeta != nil && isGPT5FamilyModel(info.ChannelMeta.UpstreamModelName)
}

func isGPT5FamilyModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-5")
}
