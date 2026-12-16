package helper

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type exactCNYPricebook struct {
	LongContextTier *ratio_setting.LongContextPriceTier
	ID, Version     string
	Price           ratio_setting.WorkBuddyCNYResolvedPrice
	Configured      bool
}

func exactCNYPricebookFor(info *relaycommon.RelayInfo) exactCNYPricebook {
	if info.WalletMarket == model.WalletMarketEnterprise && ratio_setting.EnterpriseCNYPricebookEnabled() {
		p, ok, version, tier := ratio_setting.ResolveEnterpriseCNYPriceSnapshot(info.OriginModelName)
		return exactCNYPricebook{ID: ratio_setting.EnterpriseCNYPricebookID, Version: version, Price: p, Configured: ok, LongContextTier: tier}
	}
	if ratio_setting.IsCNYPricebookGroup(info.UsingGroup) && ratio_setting.WorkBuddyCNYPricebookEnabled() {
		p, ok := ratio_setting.ResolveWorkBuddyCNYModelPrice(info.OriginModelName)
		return exactCNYPricebook{ID: ratio_setting.WorkBuddyCNYPricebookID, Version: ratio_setting.WorkBuddyCNYPricebookVersion(), Price: p, Configured: ok}
	}
	return exactCNYPricebook{}
}

func enterpriseOffersVideoTaskModel(modelName string) bool {
	if _, ok := ratio_setting.EnterpriseCNYModelPriceFor(modelName); ok {
		return true
	}
	if _, ok := ratio_setting.ResolveEnterpriseVideoModel(modelName); ok {
		return true
	}
	if _, ok := ratio_setting.FalUpscaleForModel(modelName); ok {
		return true
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(modelName) {
		return true
	}
	if _, ok := ratio_setting.MPSUpscaleForModel(modelName); ok {
		return true
	}
	if _, ok := ratio_setting.Hy3DForModel(modelName); ok {
		return true
	}
	if _, ok := ratio_setting.TokenHubPrevisPricingFor(modelName); ok {
		return true
	}
	return ratio_setting.IsMPSSubtitleEraseModel(modelName)
}

func videoOnlyRelayError(c *gin.Context, info *relaycommon.RelayInfo) error {
	if info == nil || (c != nil && c.GetString("platform") != "") {
		return nil
	}
	switch info.RelayMode {
	case relayconstant.RelayModeAudioSpeech,
		relayconstant.RelayModeAudioTranscription,
		relayconstant.RelayModeAudioTranslation,
		relayconstant.RelayModeVideoSubmit,
		relayconstant.RelayModeVideoFetchByID:
		return nil
	}
	if info.WalletMarket == model.WalletMarketEnterprise {
		if !enterpriseOffersVideoTaskModel(info.OriginModelName) {
			return nil
		}
		if route, ok := common.VideoOnlyTaskRoute(info.OriginModelName); ok {
			return fmt.Errorf("模型 %s 不支持当前接口，请改用 POST %s 调用", info.OriginModelName, route)
		}
		if _, ok := ratio_setting.ResolveEnterpriseVideoModel(info.OriginModelName); ok {
			return fmt.Errorf("模型 %s 不支持当前接口，请改用 POST /v1/videos 调用", info.OriginModelName)
		}
		return nil
	}
	if route, ok := common.VideoOnlyTaskRoute(info.OriginModelName); ok {
		return fmt.Errorf("模型 %s 不支持当前接口，请改用 POST %s 调用", info.OriginModelName, route)
	}
	return nil
}

func exactCNYPriceNotConfiguredError(c *gin.Context, info *relaycommon.RelayInfo) error {
	if info.WalletMarket == model.WalletMarketEnterprise {
		return fmt.Errorf("企业模型 %s 尚未配置价格", info.OriginModelName)
	}
	return workBuddyCNYPriceNotConfiguredError(c, info.OriginModelName)
}
