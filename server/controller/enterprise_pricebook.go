package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"net/http"
)

func GetEnterprisePricebook(c *gin.Context) {
	prices, version, err := model.GetEnterpriseCNYPricebookOption()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"prices": prices, "version": version, "currency": "CNY",
		"unpriced_models": enterpriseUnpricedModels(prices),
	})
}

func enterpriseUnpricedModels(prices map[string]ratio_setting.EnterpriseCNYModelPrice) []gin.H {
	names, err := model.GetGroupEnabledModelsWithError(ratio_setting.EnterpriseBillingGroup)
	if err != nil {
		return []gin.H{}
	}
	known := map[string]model.Pricing{}
	for _, item := range model.GetPricing() {
		known[item.ModelName] = item
	}
	out := make([]gin.H, 0)
	for _, name := range names {
		if ratio_setting.IsSelfHostedVideoDepthModel(name) {
			continue
		}
		if _, priced := prices[constant.ImageDefaultPriceKey(name)]; priced {
			continue
		}
		if enterpriseHasImageOutputPrice(prices, name) {
			continue
		}
		key := constant.ImageDefaultPriceKey(name)
		billing := enterpriseUnpricedBilling(name, known[name])
		if key != name {
			billing = "fixed"
		}
		out = append(out, gin.H{"model_name": name, "price_key": key, "billing": billing})
	}
	return out
}

func enterpriseHasImageOutputPrice(prices map[string]ratio_setting.EnterpriseCNYModelPrice, name string) bool {
	family := name
	if alias := constant.TencentImageFallbackModel(name); alias != "" {
		family = alias
	}
	qualities, sizes := constant.TencentImageQualities(family), []string{"1K", "2K", "4K"}
	if constant.SeedreamFamily(name) != "" {
		qualities, sizes = []string{"standard", "layers"}, []string{"1K", "2K"}
	} else if name == constant.MidjourneyV82Model {
		qualities, sizes = []string{"standard"}, []string{"1K"}
	}
	for _, quality := range qualities {
		for _, size := range sizes {
			if p, ok := prices[name+"/"+quality+"/"+size]; ok && p.FixedCNY != nil && *p.FixedCNY > 0 {
				return true
			}
		}
	}
	return false
}

func enterpriseUnpricedBilling(name string, item model.Pricing) string {
	if len(item.GroupVideoTokenPrices) > 0 || len(item.GroupVideoSecondPrices) > 0 || len(item.VideoTokenPriceTiers) > 0 {
		return "video"
	}
	if _, ok := ratio_setting.ConfiguredVideoModel(name); ok {
		return "video"
	}
	if item.QuotaType == 1 || item.ModelPrice > 0 {
		return "fixed"
	}
	return "tokens"
}
func SaveEnterprisePricebook(c *gin.Context) {
	var req struct {
		Prices          map[string]ratio_setting.EnterpriseCNYModelPrice `json:"prices"`
		ExpectedVersion string                                           `json:"expected_version"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	raw, err := common.Marshal(req.Prices)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	for name, price := range req.Prices {
		if ratio_setting.IsSelfHostedVideoDepthModel(name) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "自部署视频深度捕捉模型按秒固定计价，无需在价格表中单独配置: " + name})
			return
		}
		if price.VideoPricing != nil {
			if !ratio_setting.ValidateSelfHostedUpscaleVideoPricing(name, price) {
				if _, ok := ratio_setting.ResolveEnterpriseVideoModelFromPrice(name, price); !ok {
					c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "视频价格与当前模型计费模式或分辨率不匹配: " + name})
					return
				}
			}
		}
	}
	err = model.UpdateEnterpriseCNYPricebookOption(req.ExpectedVersion, string(raw))
	if errors.Is(err, model.ErrOptionVersionConflict) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "企业价格已被其他管理员更新，请刷新后重新编辑"})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	GetEnterprisePricebook(c)
}
