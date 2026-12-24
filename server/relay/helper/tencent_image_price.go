package helper

import (
	"errors"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// Tier entries live in the existing market pricebook. Existing image aliases
// continue through the unchanged generic price helper.
func ModelPriceHelper(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (types.PriceData, error) {
	request, ok := info.Request.(*dto.ImageRequest)
	if !ok || request == nil {
		return modelPriceHelper(c, info, promptTokens, meta)
	}
	if request.Model != info.OriginModelName {
		return types.PriceData{}, errors.New("image pricing requires the original public model")
	}
	group := HandleGroupRatio(c, info)
	book := ""
	if info.WalletMarket == model.WalletMarketEnterprise && ratio_setting.EnterpriseCNYPricebookEnabled() {
		book = ratio_setting.EnterpriseCNYPricebookID
	} else if info.UsingGroup == ratio_setting.GlobalUSDPricebookGroup {
		book = ratio_setting.GlobalUSDPricebookID
	} else if ratio_setting.IsCNYPricebookGroup(info.UsingGroup) && ratio_setting.WorkBuddyCNYPricebookEnabled() {
		book = ratio_setting.WorkBuddyCNYPricebookID
	}
	if dto.SeedreamFamily(info.OriginModelName) != "" {
		return seedreamPrice(c, info, request, book, group)
	}
	if constant.IsKlingV4ImageModel(info.OriginModelName) {
		return klingImagePrice(c, info, request, book, group)
	}
	if constant.IsNanoBanana3Model(info.OriginModelName) {
		return nanoBanana3Price(c, info, request, book, group)
	}
	if info.OriginModelName == constant.MidjourneyV82Model {
		return midjourneyPrice(c, info, request, book, group, promptTokens, meta)
	}
	dedicated := dto.TencentImageFamily(info.OriginModelName) != ""
	priceTable := ratio_setting.ImagePrices(info.OriginModelName, book)
	if !dedicated && priceTable != nil && priceTable.TierMode == "area_1k_2k" {
		sel, err := request.NormalizeAliAsyncImage()
		if err != nil {
			return types.PriceData{}, err
		}
		inputs := len(sel.References)
		if request.PriceReferenceCount != nil {
			inputs = *request.PriceReferenceCount
			if inputs < 0 || inputs > constant.AliAsyncImageMaxReferences {
				return types.PriceData{}, errors.New("invalid image reference count")
			}
		}
		priceData, err := settleStandardImageTierPrice(c, info, request, "standard", sel.Tier, inputs, sel.N, book, group)
		if err != nil {
			return types.PriceData{}, err
		}
		if priceData.ImagePricing != nil {
			priceData.ImagePricing.TierMode = priceTable.TierMode
			c.Set("image_pricing", *priceData.ImagePricing)
		}
		return priceData, nil
	}
	if !dedicated && priceTable == nil {
		return modelPriceHelper(c, info, promptTokens, meta)
	}
	selection := *request
	if !dedicated {
		selection.Model = constant.TencentImageFallbackModel(info.OriginModelName)
		selection.Quality = dto.DefaultImageQuality(info.OriginModelName, selection.Quality)
		if selection.Quality == "auto" {
			selection.Quality = ""
		}
		if strings.EqualFold(strings.TrimSpace(selection.Size), "auto") && !dto.TencentImageSupportsAdaptiveSize(selection.Model) {
			selection.Size = ""
		}
	}
	tier, inputs, err := selection.NormalizeTencentImageAs(info.OriginModelName)
	if err != nil {
		return types.PriceData{}, err
	}
	if dedicated {
		request.Quality = selection.Quality
	} else {
		request.Quality = dto.DefaultImageQuality(info.OriginModelName, request.Quality)
	}
	request.Size = selection.Size
	if request.PriceReferenceCount != nil {
		inputs = *request.PriceReferenceCount
		if inputs < 0 || inputs > 17 {
			return types.PriceData{}, errors.New("invalid image reference count")
		}
	}
	if book != "" {
		group = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
	}
	if math.IsNaN(group.GroupRatio) || math.IsInf(group.GroupRatio, 0) || group.GroupRatio < 0 {
		return types.PriceData{}, errors.New("invalid image pricing group ratio")
	}
	output, reference, version, currency, err := ratio_setting.ResolveImageTierPrice(info.OriginModelName, selection.Quality, tier, book, inputs)
	if err != nil {
		return types.PriceData{}, err
	}
	n := 1
	if request.N != nil {
		n = int(*request.N)
	}
	pricing := &types.ImagePricing{Model: info.OriginModelName, Quality: selection.Quality, Size: request.Size, Resolution: tier, ReferenceCount: inputs, ReferencePrice: reference, OutputCount: n, OutputPrice: output, PricebookID: book, PricingVersion: version, Currency: currency}
	amount := decimal.NewFromFloat(output).Mul(decimal.NewFromInt(int64(n))).Add(decimal.NewFromFloat(reference).Mul(decimal.NewFromInt(int64(inputs))))
	price := types.PriceData{UsePrice: true, ModelPrice: output, ImagePricing: pricing, GroupRatioInfo: group, FreeModel: group.GroupRatio == 0, LongContextTierFrozen: book == ratio_setting.EnterpriseCNYPricebookID,
		QuotaToPreConsume: common.QuotaFromDecimal(amount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Mul(decimal.NewFromFloat(group.GroupRatio)))}
	info.PreConsumeChannelType = common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	info.PreConsumeCursorRuntimeProfile = ""
	info.PriceData = price
	c.Set("pricing_version", version)
	if book != "" {
		c.Set("pricebook_id", book)
		c.Set("billing_currency", currency)
	}
	c.Set("image_pricing", *pricing)
	return price, nil
}
