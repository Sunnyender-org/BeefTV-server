package openai

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"strings"
)

// WAND reports media tokens inside prompt_tokens. They must never be added a
// second time. Only normalize the alternate cache counter when cached_tokens
// is absent; zero is an explicit observation, not a missing value.
func applyWandUsage(info *relaycommon.RelayInfo, usage *dto.Usage, body []byte) {
	name := strings.ToLower(strings.TrimSpace(info.UpstreamModelName))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(info.OriginModelName))
	}
	if !strings.HasPrefix(name, "wand-vega-vl-") && !strings.HasPrefix(name, "wand-vega-vl1.0-") {
		return
	}
	var envelope struct {
		Usage struct {
			Details struct {
				Cached *int `json:"cached_tokens"`
				Read   *int `json:"cache_read_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if common.Unmarshal(body, &envelope) != nil {
		return
	}
	details := envelope.Usage.Details
	if details.Cached == nil && details.Read != nil && *details.Read >= 0 && *details.Read <= usage.PromptTokens {
		usage.PromptTokensDetails.CachedTokens = *details.Read
	}
}
