package helper

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func seedreamPrice(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ImageRequest, book string, group types.GroupRatioInfo) (types.PriceData, error) {
	s, err := request.NormalizeSeedream()
	if err != nil {
		return types.PriceData{}, err
	}
	quality := "standard"
	if s.Layers {
		quality = "layers"
	}
	rawInputs := len(s.Images)
	if request.PriceReferenceCount != nil {
		rawInputs = *request.PriceReferenceCount
		maxRefs := 14
		if s.Family == "5.5" || s.Family == "pro" || s.Family == "flash" {
			maxRefs = 10
		}
		if rawInputs < 0 || rawInputs > maxRefs {
			return types.PriceData{}, errors.New("invalid Seedream image reference count")
		}
	}
	inputs := constant.SeedreamBillableReferenceCount(s.Family, rawInputs)
	if book != "" {
		group = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
	}
	if math.IsNaN(group.GroupRatio) || math.IsInf(group.GroupRatio, 0) || group.GroupRatio < 0 {
		return types.PriceData{}, errors.New("invalid image pricing group ratio")
	}
	output, reference, version, currency, err := ratio_setting.ResolveImageTierPrice(request.Model, quality, s.Tier, book, inputs)
	if err != nil {
		return types.PriceData{}, err
	}
	tiers := map[string]float64{s.Tier: output}
	if constant.SeedreamLowTierMaxPixels(s.Family) > 0 {
		for _, tier := range []string{"1K", "2K"} {
			price, _, v, _, e := ratio_setting.ResolveImageTierPrice(request.Model, quality, tier, book, 0)
			if e != nil {
				return types.PriceData{}, e
			}
			if v != version {
				return types.PriceData{}, errors.New("image prices changed during quote; retry")
			}
			tiers[tier] = price
			if s.Layers && request.Size == "auto" && price > output {
				output = price
			}
		}
	}
	pricing := &types.ImagePricing{Model: request.Model, Quality: quality, Size: request.Size, Resolution: s.Tier, ReferenceCount: inputs, ReferencePrice: reference, OutputCount: s.MaxOutputs, OutputPrice: output, OutputTierPrices: tiers, PricebookID: book, PricingVersion: version, Currency: currency}
	amount := decimal.NewFromFloat(output).Mul(decimal.NewFromInt(int64(s.MaxOutputs))).Add(decimal.NewFromFloat(reference).Mul(decimal.NewFromInt(int64(inputs))))
	price := types.PriceData{UsePrice: true, ModelPrice: output, ImagePricing: pricing, GroupRatioInfo: group, FreeModel: group.GroupRatio == 0, LongContextTierFrozen: true, QuotaToPreConsume: common.QuotaFromDecimal(amount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Mul(decimal.NewFromFloat(group.GroupRatio)))}
	info.PreConsumeChannelType = common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	info.PriceData = price
	c.Set("pricing_version", version)
	c.Set("image_pricing", *pricing)
	if book != "" {
		c.Set("pricebook_id", book)
		c.Set("billing_currency", currency)
	}
	return price, nil
}
