package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// tokenHubMagi2AllowsRequest gates ChannelTypeTencent channels (both TokenHub
// and explicit Tencent Cloud VOD "vod/MAGI/2.0" routes) for MAGI-2 before
// priority selection:
//   - VOD TC3 channels (key prefix "vod|") serve MAGI-2 ONLY when explicitly
//     mapped to "vod/MAGI/2.0"; unrelated VOD channels always reject MAGI-2.
//   - Requests that require Sand AI-only features (first_frame/last_frame
//     keyframes, watermark=true, empty prompt, or non-HTTPS/inline data: media)
//     skip Tencent channels whenever a qualifying active Sand AI channel exists
//     in the same routing group, so the distributor routes them seamlessly to
//     Sand AI. TokenHub also routes reference_video off to Sand AI when active.
//   - When no qualifying Sand AI channel is active in the group, entry is
//     allowed so the adaptor returns an actionable 400 rather than 503.
func tokenHubMagi2AllowsRequest(c *gin.Context, group, name string, channel *model.Channel) (handled, allowed bool) {
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return false, false
	}
	isVODKey := strings.HasPrefix(strings.TrimSpace(channel.Key), "vod|")
	upstream, mapped := relaycommon.ResolveModelMappingChain(name, channel.GetModelMapping())
	isVODMagiMapping := mapped && strings.EqualFold(strings.TrimSpace(upstream), common.VODMagi2UpstreamModel)

	if isVODKey {
		if !isVODMagiMapping {
			if ratio_setting.IsTokenHubMagiModel(group, name) {
				return true, false
			}
			return false, false
		}
	} else {
		if !mapped {
			if ratio_setting.IsTokenHubMagiModel(group, name) {
				return true, false
			}
			return false, false
		}
		if !ratio_setting.IsTokenHubMagiModel(group, name, upstream) {
			return false, false
		}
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
	needsSandAI := req.NeedsSandAI
	if !isVODKey && req.HasReferenceVideo {
		// TokenHub's native MAGI-2 endpoint has unstable/unsupported reference_video;
		// route reference_video to Sand AI when active.
		needsSandAI = true
	}
	if !needsSandAI && !req.NeedsDomesticWatermark {
		return true, true
	}
	if req.NeedsDomesticWatermark && hasActiveSandAIFallbackForRequest(c, group, name, true) {
		return true, false
	}
	if needsSandAI && !req.NeedsDomesticWatermark && hasActiveSandAIFallbackForRequest(c, group, name, false) {
		return true, false
	}
	return true, true
}

// tokenHubNativeAllowsRequest ensures Hunyuan 3D and WAND Previs only route to
// enterprise non-VOD Tencent TokenHub channels, skipping unrelated vod| channels
// during Distribute() channel selection.
func tokenHubNativeAllowsRequest(c *gin.Context, name string, channel *model.Channel) (handled, allowed bool) {
	if !ratio_setting.IsHy3DUpstreamModel(name) && !ratio_setting.IsTokenHubPrevisModel("", name) {
		return false, false
	}
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return true, false
	}
	if strings.HasPrefix(strings.TrimSpace(channel.Key), "vod|") {
		return true, false
	}
	if c != nil {
		if scope := c.GetString("token_site_scope"); scope != model.WalletMarketEnterprise && scope != model.WalletMarketGlobal {
			return true, false
		}
	}
	return true, true
}
