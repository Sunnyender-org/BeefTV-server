package relay

import (
	"errors"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// The selected native protocol must yield an anonymous public URL or write to
// our owned upload target. Binary/authenticated-only video engines keep their
// legacy contract and cannot silently inherit the managed media promise.
func validateManagedVideoRoute(info *relaycommon.RelayInfo) error {
	if info.ChannelSetting.LaoliVideo != nil {
		return errors.New("selected video route requires legacy authenticated content delivery")
	}
	switch info.ChannelType {
	case constant.ChannelTypeDoubaoVideo, constant.ChannelTypeTencent, constant.ChannelTypeFal, constant.ChannelTypeHiggsfield, constant.ChannelTypeSandAI, constant.ChannelTypeKlingV4, constant.ChannelTypeAli, constant.ChannelTypeKling, constant.ChannelTypeVidu, constant.ChannelTypeJimeng, constant.ChannelTypeGrokBuild:
		return nil
	case constant.ChannelTypeVolcEngine:
		if _, ok := ratio_setting.SeedAudioForModel(info.OriginModelName); ok {
			return nil
		}
	case constant.ChannelTypeOpenAI:
		// Existing WhatsToken/TokenBox native URL protocols are recognized by the
		// same route/catalog helpers, not public-model client transport rules.
		if relaycommon.IsWhatsTokenBaseURL(info.ChannelBaseUrl) || ratio_setting.IsTokenBoxVideoRoute(info.UsingGroup, info.OriginModelName) {
			return nil
		}
	}
	return errors.New("selected video route does not support managed public URL delivery")
}
