package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// Each supplier variant remains a normal channel with its own mapping and
// priority. Check the mapped model before selection, without changing billing.
func whatsTokenVideoAllowsRequest(c *gin.Context, group, name string, channel *model.Channel) bool {
	portrait := ratio_setting.SeedancePortraitBase(name) != ""
	if portrait {
		_, configured := ratio_setting.ResolveVideoModel(name, group)
		if c != nil && c.GetString("token_site_scope") == model.WalletMarketEnterprise {
			_, configured = ratio_setting.ResolveEnterpriseVideoModel(name)
		}
		if !configured {
			return false
		}
	}
	if channel.Type != constant.ChannelTypeDoubaoVideo {
		return !portrait
	}
	upstream := name
	if raw := channel.GetModelMapping(); raw != "" {
		var mapping map[string]string
		if common.UnmarshalJsonStr(raw, &mapping) != nil {
			return false
		}
		if mapped := mapping[name]; mapped != "" {
			upstream = mapped
		}
	}
	if !relaycommon.WhatsTokenPortraitMappingAllowed(name, channel.GetBaseURL(), upstream) {
		return false
	}
	if !relaycommon.IsWhatsTokenSeedance(channel.GetBaseURL(), upstream) {
		return true
	}
	if c == nil || c.Request == nil {
		return false
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil {
		return false
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return false
	}
	if relaycommon.WhatsTokenOfficialRelayRequestError(channel.GetBaseURL(), upstream, eff, c.GetString("seedance_managed_callback_url")) != nil {
		return false
	}
	resolution := ""
	if eff.Resolution != nil {
		resolution = *eff.Resolution
	}
	if resolution == "" {
		spec, ok := ratio_setting.ResolveVideoCapability(name, group)
		if c.GetString("token_site_scope") == model.WalletMarketEnterprise {
			spec, ok = ratio_setting.ResolveEnterpriseVideoModel(name)
		}
		if ok {
			resolution = spec.EffectiveDefaultResolution(eff.Draft)
		}
	}
	return relaycommon.WhatsTokenSeedanceRequestError(channel.GetBaseURL(), upstream, resolution, eff.GenerateAudio) == nil
}
