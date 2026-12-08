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

func klingImagePrice(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ImageRequest, book string, group types.GroupRatioInfo) (types.PriceData, error) {
	s, err := request.NormalizeKlingImage()
	if err != nil {
		return types.PriceData{}, err
	}
	inputs := s.TotalReferenceCount()
	maxRefs := dto.KlingImageMaxReferences
	if s.IsLongImage {
		if s.Skill == "webpage" {
			maxRefs = 2
		} else {
			maxRefs = dto.KlingLongImageMaxEcommerceRefs
		}
	}
	if request.PriceReferenceCount != nil {
		inputs = *request.PriceReferenceCount
		if inputs < 0 || inputs > maxRefs {
			return types.PriceData{}, errors.New("invalid Kling image reference count")
		}
	}
	if book != "" {
		group = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
	}
	if math.IsNaN(group.GroupRatio) || math.IsInf(group.GroupRatio, 0) || group.GroupRatio < 0 {
		return types.PriceData{}, errors.New("invalid image pricing group ratio")
	}
	quality := s.PriceQuality
	if quality == "" {
		quality = "standard"
	}
	output, reference, version, currency, err := ratio_setting.ResolveImageTierPrice(request.Model, quality, s.Tier, book, inputs)
	if err != nil {
		return types.PriceData{}, err
	}
	pricing := &types.ImagePricing{
		Model:            request.Model,
		Quality:          quality,
		Size:             request.Size,
		Resolution:       s.Tier,
		ReferenceCount:   inputs,
		ReferencePrice:   reference,
		OutputCount:      s.MaxOutputs,
		OutputPrice:      output,
		OutputTierPrices: map[string]float64{s.Tier: output},
		PricebookID:      book,
		PricingVersion:   version,
		Currency:         currency,
	}
	amount := decimal.NewFromFloat(output).Mul(decimal.NewFromInt(int64(s.MaxOutputs))).
		Add(decimal.NewFromFloat(reference).Mul(decimal.NewFromInt(int64(inputs))))
	price := types.PriceData{
		UsePrice:              true,
		ModelPrice:            output,
		ImagePricing:          pricing,
		GroupRatioInfo:        group,
		FreeModel:             group.GroupRatio == 0,
		LongContextTierFrozen: true,
		QuotaToPreConsume:     common.QuotaFromDecimal(amount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Mul(decimal.NewFromFloat(group.GroupRatio))),
	}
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
