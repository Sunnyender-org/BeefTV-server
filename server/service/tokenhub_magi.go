package service

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// tokenHubMagi2AllowsRequest gates TokenHub (ChannelTypeTencent) channels for
// MAGI-2 before priority selection:
//   - VOD TC3 channels (key prefix "vod|") never serve TokenHub MAGI-2.
//   - Requests that require Sand AI-only features (first_frame/last_frame
//     keyframes, watermark=true, empty prompt, or inline data: media) skip
//     TokenHub whenever a qualifying active Sand AI channel exists in the same
//     routing group, so the distributor routes them seamlessly to Sand AI.
//   - When no qualifying Sand AI channel is active in the group, entry is
//     allowed so MagiTaskAdaptor returns an actionable 400 rather than 503.
func tokenHubMagi2AllowsRequest(c *gin.Context, group, name string, channel *model.Channel) (handled, allowed bool) {
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return false, false
	}
	upstream, ok := relaycommon.ResolveModelMappingChain(name, channel.GetModelMapping())
	if !ok {
		if ratio_setting.IsTokenHubMagiModel(group, name) {
			return true, false
		}
		return false, false
	}
	if !ratio_setting.IsTokenHubMagiModel(group, name, upstream) {
		return false, false
	}
	if strings.HasPrefix(strings.TrimSpace(channel.Key), "vod|") {
		return true, false
	}
	if !ratio_setting.VideoCatalogAllowsChannel(group, name, channel.Type) {
		return true, false
	}
	if c == nil || c.Request == nil {
		return true, true
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil {
		return true, true
	}
	req := relaycommon.ClassifyMagi2SandAIRequirements(raw)
	if !req.NeedsSandAI && !req.NeedsDomesticWatermark {
		return true, true
	}
	if req.NeedsDomesticWatermark && HasActiveDomesticSandAIRoute(group, name) {
		return true, false
	}
	if req.NeedsSandAI && !req.NeedsDomesticWatermark && HasActiveVideoRouteChannelType(group, name, constant.ChannelTypeSandAI) {
		return true, false
	}
	return true, true
}
