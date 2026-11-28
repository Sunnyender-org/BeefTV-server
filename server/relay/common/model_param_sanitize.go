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

	if !isGPT5FamilyPayload(payload, info) {
		return jsonData, nil
	}

	changed := false
	for _, key := range []string{"temperature", "top_p", "logprobs", "top_logprobs"} {
		if _, ok := payload[key]; ok {
			delete(payload, key)
			changed = true
		}
	}
	if !changed {
		return jsonData, nil
	}
	return commonpkg.Marshal(payload)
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
