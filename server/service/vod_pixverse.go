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

func isVODPixVerseChannelForModel(channel *model.Channel, modelName string) bool {
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return false
	}
	if !strings.HasPrefix(strings.TrimSpace(channel.Key), "vod|") {
		return false
	}
	upstream, mapped := relaycommon.ResolveModelMappingChain(modelName, channel.GetModelMapping())
	if !mapped {
		return false
	}
	_, modelVersion, valid := common.ParseVODPixVerseUpstream(upstream)
	if !valid {
		return false
	}
	if constant.IsPixVerseV7Model(modelName) && modelVersion != "v7" {
		return false
	}
	return true
}

// vodPixVerseAllowsRequest gates ChannelTypeTencent channels for PixVerse V7
// before priority selection: only VOD TC3 channels (key prefix "vod|") with an
// explicit vod/PixVerse/v7 model mapping may serve the model; unmapped or
// non-VOD Tencent channels always reject it.
func vodPixVerseAllowsRequest(c *gin.Context, group, name string, channel *model.Channel) (handled, allowed bool) {
	if channel == nil || channel.Type != constant.ChannelTypeTencent {
		return false, false
	}
	upstream, mapped := relaycommon.ResolveModelMappingChain(name, channel.GetModelMapping())
	isVODMapping := mapped && common.IsVODPixVerseUpstreamModel(upstream)
	isPixVerseModel := ratio_setting.IsVODPixVerseCatalogModel(group, name)
	if !isPixVerseModel && !isVODMapping {
		return false, false
	}
	if !isVODPixVerseChannelForModel(channel, name) {
		return true, false
	}
	if !ratio_setting.VideoCatalogAllowsChannel(group, name, channel.Type) {
		return true, false
	}
	return true, true
}
