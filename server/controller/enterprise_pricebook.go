package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"net/http"
	"strings"
)

type enterprisePricebookOfficialTokenRate struct {
	Output float64 `json:"output,omitempty"`
	Input  float64 `json:"input,omitempty"`
}

// enterprisePricebookModelMeta carries read-only authoritative billing semantics
// derived from ratio_setting and official display prices so the admin editor
// classifies, labels, and previews models from the same source of truth as billing.
type enterprisePricebookModelMeta struct {
	Category               string                                          `json:"category,omitempty"`
	Unit                   string                                          `json:"unit,omitempty"`
	FieldLabel             string                                          `json:"field_label,omitempty"`
	ResolutionMultipliers  map[string]float64                              `json:"resolution_multipliers,omitempty"`
	OfficialPerSecond      map[string]float64                              `json:"official_per_second,omitempty"`
	OfficialVideoTokens    map[string]enterprisePricebookOfficialTokenRate `json:"official_video_tokens,omitempty"`
	SupportsReferenceVideo bool                                            `json:"supports_reference_video,omitempty"`
	SupportsReferenceImage bool                                            `json:"supports_reference_image,omitempty"`
	Note                   string                                          `json:"note,omitempty"`
}

func GetEnterprisePricebook(c *gin.Context) {
	prices, version, err := model.GetEnterpriseCNYPricebookOption()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"prices": prices, "version": version, "currency": "CNY",
		"unpriced_models": enterpriseUnpricedModels(prices),
		"model_meta":      enterprisePricebookMeta(prices),
	})
}

func enterprisePricebookMeta(prices map[string]ratio_setting.EnterpriseCNYModelPrice) map[string]enterprisePricebookModelMeta {
	if len(prices) == 0 {
		return map[string]enterprisePricebookModelMeta{}
	}
	officialPrices := model.OfficialPricesForDisplay()
	videoCatalog := ratio_setting.EffectiveVideoCatalog()
	meta := make(map[string]enterprisePricebookModelMeta)
	for name, price := range prices {
		if strings.Contains(name, "/") {
			continue
		}
		if item, ok := enterprisePricebookModelMetaFor(name, price, videoCatalog, officialPrices); ok {
			meta[name] = item
		}
	}
	return meta
}

func enterprisePricebookModelMetaFor(
	name string,
	price ratio_setting.EnterpriseCNYModelPrice,
	videoCatalog map[string]ratio_setting.VideoModelSpec,
	officialPrices map[string]model.OfficialModelPrice,
) (enterprisePricebookModelMeta, bool) {
	var item enterprisePricebookModelMeta
	official, hasOfficial := model.OfficialPriceForModel(name, officialPrices)
	copyPerSecond := func(src map[string]float64) map[string]float64 {
		if len(src) == 0 {
			return nil
		}
		dst := make(map[string]float64, len(src))
		for k, v := range src {
			if v > 0 {
				dst[strings.ToLower(strings.TrimSpace(k))] = v
			}
		}
		if len(dst) == 0 {
			return nil
		}
		return dst
	}

	if ratio_setting.IsAliOmniVideoModel(name) {
		item.Category = "video"
		item.Unit = "second"
		item.FieldLabel = "480p 基准秒价"
		if shape, ok := ratio_setting.ResolveVideoUSDShape(name); ok && len(shape.ResolutionMultipliers) > 0 {
			item.ResolutionMultipliers = copyPerSecond(shape.ResolutionMultipliers)
		}
		if hasOfficial {
			item.OfficialPerSecond = copyPerSecond(official.PerSecond)
		}
		switch name {
		case ratio_setting.Wan3VideoPrimeModel:
			item.Note = "按 480p 基准秒价换算（720p ×2、1080p ×4），生成与参考视频按合计秒数计费；高峰降级标准版时按 wan3.0-video 结算"
		case ratio_setting.HappyWanVideoPrimeModel:
			item.Note = "按 480p 输出基准秒价换算（720p ×2、1080p ×4、4K SDR ×7.375、4K HDR 另加 ×1.125），参考视频输入按 SDR 输出单价 60% 单独计费"
		case ratio_setting.HappyWanVideoModel:
			item.Note = "按 480p 基准秒价换算（720p ×2、1080p ×4），生成与参考视频按合计秒数计费（最长 45 秒）"
		default:
			item.Note = "按 480p 基准秒价换算（720p ×2、1080p ×4），生成与参考视频按合计秒数计费"
		}
		return item, true
	}

	if price.VideoPricing != nil {
		item.Category = "video"
		if hasOfficial {
			item.OfficialPerSecond = copyPerSecond(official.PerSecond)
			if len(official.VideoTokenRates) > 0 {
				rates := make(map[string]enterprisePricebookOfficialTokenRate, len(official.VideoTokenRates))
				for _, r := range official.VideoTokenRates {
					res := strings.ToLower(strings.TrimSpace(r.Resolution))
					if res != "" && (r.Output > 0 || r.Input > 0) {
						rates[res] = enterprisePricebookOfficialTokenRate{Output: r.Output, Input: r.Input}
					}
				}
				if len(rates) > 0 {
					item.OfficialVideoTokens = rates
				}
			}
		}
		if spec, inCatalog := videoCatalog[name]; inCatalog {
			if price.VideoPricing.Mode == "seconds" || price.VideoPricing.Mode == "kling_v4_seconds" {
				if (spec.Videos.Max > 0 && spec.Payload != ratio_setting.PayloadFalH3 && !ratio_setting.IsMagi2Payload(spec.Payload)) || spec.Payload == "grok-edit" {
					item.SupportsReferenceVideo = true
				}
				if spec.Images.Max > 0 && (spec.Payload == "grok" || spec.ID == ratio_setting.FalH3BaseModel || ratio_setting.IsVODPixVersePayload(spec.Payload) || ratio_setting.IsVODVegaLitePayload(spec.Payload)) {
					item.SupportsReferenceImage = true
				}
			}
		} else if resolved, ok := ratio_setting.ResolveEnterpriseVideoModelFromPrice(name, price); ok && (ratio_setting.IsVODPixVersePayload(resolved.Payload) || ratio_setting.IsVODVegaLitePayload(resolved.Payload)) {
			item.SupportsReferenceVideo = true
			item.SupportsReferenceImage = resolved.Images.Max > 0
		}
		if price.VideoPricing.Mode == "kling_v4_seconds" {
			if ratio_setting.IsKlingV45PreviewModel(name) {
				item.Note = "按实际输出秒数计费（3–45 秒）；支持 480p 样片预览与 14 天内基于样片生成 1080p 正片（两步独立计费）"
			} else if ratio_setting.IsKlingV4FlashModel(name) {
				item.Note = "无视频输入按输出秒数计费；含参考视频按 max(输出×2, 输入+输出) 秒 × 带视频单价计费（720p）"
			} else {
				item.Note = "无视频输入按输出秒数计费；含参考视频按 max(输出×2, 输入+输出) 秒 × 带视频单价计费；开启 HDR 按输出秒数另计 HDR 附加费"
			}
		}
		if ratio_setting.IsPixVerseV7Model(name) {
			item.Note = "按输出秒数与参考视频输入秒数（合计向上取整）分别计费；支持 3–60 秒、原生音画与多模态参考（30 秒以上为原厂 beta）"
		}
		if ratio_setting.IsWandVegaVideo15LiteModel(name) {
			item.Note = "按输出秒数与参考视频输入秒数（向上取整）分别计费（有参考视频时输入+输出合计 ≤ 30 秒）；支持 2–30 秒、原生音画、多模态参考及视频编辑/延长"
		}
		if spec, ok := ratio_setting.FalUpscaleForModel(name); ok && spec.SelfHosted && spec.MediaType == "video" {
			item.Note = "自部署视频超分，按输出分辨率档位与时长固定秒价结算"
		}
		return item, true
	}

	if price.FixedCNY != nil {
		if spec, ok := ratio_setting.SeedAudioForModel(name); ok {
			item.Unit = "minute"
			item.FieldLabel = "每分钟"
			if spec.ID == ratio_setting.SeedAudio15StemSeparation {
				item.Note = "按所有输出分轨合计分钟数精确结算"
			} else {
				item.Note = "按实际输出音频时长（分钟）精确结算"
			}
			return item, true
		}
		if spec, ok := ratio_setting.FalUpscaleForModel(name); ok {
			if spec.SelfHosted {
				item.Unit = "image"
				item.FieldLabel = "每张"
				item.Note = "自部署图片超分，按张固定计费"
			} else {
				item.Unit = "request"
				item.FieldLabel = "预扣上限"
				item.Note = "上游按实账结算，此处仅设置提交时的预扣上限"
			}
			return item, true
		}
		if _, ok := ratio_setting.MPSUpscaleForModel(name); ok || ratio_setting.IsMPSSubtitleEraseModel(name) {
			item.Unit = "request"
			item.FieldLabel = "启用占位值"
			item.Note = "按腾讯云 MPS 分辨率档位固定计费，此处仅用于启用模型，修改数值不会改变实际单价"
			return item, true
		}
		lower := strings.ToLower(strings.TrimSpace(name))
		if strings.Contains(lower, "music") {
			item.Unit = "song"
			item.FieldLabel = "每首"
			return item, true
		}
		if strings.EqualFold(strings.TrimSpace(name), service.SelfHostedBiRefNetModel) ||
			common.IsImageGenerationModel(name) ||
			strings.Contains(lower, "image") {
			item.Unit = "image"
			item.FieldLabel = "每张"
			return item, true
		}
	}

	return enterprisePricebookModelMeta{}, false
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
	} else if constant.IsKlingLongImageModel(name) {
		qualities, sizes = []string{"webpage", "ecommerce_short", "ecommerce_medium", "ecommerce_long"}, []string{"1K", "2K"}
	} else if constant.IsKlingV4ImageModel(name) {
		qualities, sizes = []string{"standard"}, []string{"2K", "4K", "8K"}
	} else if constant.IsNanoBanana3Model(name) {
		qualities, sizes = []string{"standard"}, []string{"1K", "2K", "4K", "8K"}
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
	if len(qualities) == 0 {
		for _, size := range []string{"1K", "2K"} {
			if p, ok := prices[name+"/standard/"+size]; ok && p.FixedCNY != nil && *p.FixedCNY > 0 {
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
