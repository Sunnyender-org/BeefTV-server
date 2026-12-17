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

func isVODKlingChannelForModel(channel *model.Channel, modelName string) (isFlash bool, ok bool) {
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return false, false
	}
	if !strings.HasPrefix(strings.TrimSpace(channel.Key), "vod|") {
		return false, false
	}
	upstream, mapped := relaycommon.ResolveModelMappingChain(modelName, channel.GetModelMapping())
	if !mapped {
		return false, false
	}
	_, modelVersion, isFlash, valid := common.ParseVODKlingUpstream(upstream)
	if !valid {
		return false, false
	}
	if constant.IsKlingV4VideoModel(modelName) {
		wantV45 := constant.IsKlingV45PreviewModel(modelName)
		gotV45 := modelVersion == "4.5-preview"
		if wantV45 != gotV45 {
			return false, false
		}
		if !wantV45 && isFlash != ratio_setting.IsKlingV4FlashModel(modelName) {
			return false, false
		}
	}
	return isFlash, true
}

// vodKlingAllowsRequest gates ChannelTypeTencent channels for Kling 4.0 /
// 4.0-flash / 4.5-preview before priority selection:
//   - Only VOD TC3 channels (key prefix "vod|") with an explicit, tier-matching
//     vod/Kling/4.0, vod/Kling/4.0-flash, or vod/Kling/4.5-preview mapping may
//     serve Kling 4.x models; TokenHub channels and unmapped VOD channels always
//     reject them.
//   - Requests requiring Kling-Direct-only features (4.0: HDR, omni references,
//     video edit, elements, voices, audio=original, or watermark=true;
//     4.5-preview: duration=-1, watermark=true, or prompt_mode=precision) skip
//     VOD whenever an active ChannelTypeKlingV4 channel is available for the caller.
//   - When no active Direct Kling channel exists, entry is allowed so the VOD
//     adaptor returns an actionable 400 rather than 503.
func vodKlingAllowsRequest(c *gin.Context, group, name string, channel *model.Channel) (handled, allowed bool) {
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return false, false
	}
	upstream, mapped := relaycommon.ResolveModelMappingChain(name, channel.GetModelMapping())
	isVODKlingMapping := mapped && common.IsVODKlingUpstreamModel(upstream)
	isKlingModel := ratio_setting.IsKlingV4CatalogModel(group, name)
	if !isKlingModel && !isVODKlingMapping {
		return false, false
	}
	isFlash, validChannel := isVODKlingChannelForModel(channel, name)
	if !validChannel {
		return true, false
	}
	if !ratio_setting.VideoCatalogAllowsChannel(group, name, channel.Type) {
		return true, false
	}
	if c == nil {
		return true, true
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil || raw == nil {
		return true, true
	}
	var req relaycommon.KlingV4RouteRequirements
	if constant.IsKlingV45PreviewModel(name) {
		req = relaycommon.ClassifyKlingV45RouteRequirements(raw)
	} else {
		req = relaycommon.ClassifyKlingV4RouteRequirements(raw, isFlash)
	}
	if req.NeedsDirect && !req.NeedsVOD && hasActiveKlingV4DirectFallbackForRequest(c, group, name) {
		return true, false
	}
	return true, true
}

// klingV4DirectAllowsRequest gates ChannelTypeKlingV4 channels when a request
// asks for VOD-only capabilities (2k, duration=-1, T2V aspect_ratio=adaptive,
// empty prompt with keyframes, or flash last_frame / >720p / >20s) and an
// active Tencent VOD Kling channel is available for the caller in the same
// routing group.
func klingV4DirectAllowsRequest(c *gin.Context, group, name string, channel *model.Channel) (handled, allowed bool) {
	if channel == nil || channel.Type != constant.ChannelTypeKlingV4 {
		return false, false
	}
	if !ratio_setting.IsKlingV4CatalogModel(group, name) {
		return false, false
	}
	if !ratio_setting.VideoCatalogAllowsChannel(group, name, channel.Type) {
		return true, false
	}
	if constant.IsKlingV45PreviewModel(name) {
		return true, true
	}
	if c == nil {
		return true, true
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil || raw == nil {
		return true, true
	}
	req := relaycommon.ClassifyKlingV4RouteRequirements(raw, ratio_setting.IsKlingV4FlashModel(name))
	if req.NeedsVOD && !req.NeedsDirect && hasActiveVODKlingFallbackForRequest(c, group, name) {
		return true, false
	}
	return true, true
}
