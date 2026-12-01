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

func midjourneyPrice(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ImageRequest, book string, group types.GroupRatioInfo, promptTokens int, meta *types.TokenCountMeta) (types.PriceData, error) {
	if request.N != nil && *request.N != 4 {
		return types.PriceData{}, types.NewInvalidParameterError("n", "Midjourney generates four images per request; omit n or set n=4")
	}
	selection, err := dto.NormalizeMidjourneyV82(request.Prompt, request.Size, request.Quality)
	if err != nil {
		return types.PriceData{}, err
	}
	if book != "" {
		group = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
	}
	if math.IsNaN(group.GroupRatio) || math.IsInf(group.GroupRatio, 0) || group.GroupRatio < 0 {
		return types.PriceData{}, errors.New("invalid image pricing group ratio")
	}
	const n = 4
	output, _, version, currency, tierErr := ratio_setting.ResolveImageTierPrice(request.Model, "standard", selection.Tier, book, 0)
	if tierErr != nil {
		// 2K (--hd) always requires an explicit 2K price entry so it can never
		// silently bill at the lower 1K rate. Legacy flat-only 1K pricebooks
		// continue through modelPriceHelper for backward compatibility.
		if selection.Tier == "2K" {
			return types.PriceData{}, tierErr
		}
		originalReq := info.Request
		if request.N == nil {
			reqCopy := *request
			reqCopy.N = common.GetPointer(uint(n))
			info.Request = &reqCopy
			defer func() { info.Request = originalReq }()
		}
		price, err := modelPriceHelper(c, info, promptTokens, meta)
		if err != nil {
			return types.PriceData{}, err
		}
		if !price.UsePrice || price.ModelPrice <= 0 {
			return types.PriceData{}, errors.New("Midjourney requires an explicit per-image price")
		}
		if pv := c.GetString("pricing_version"); pv != "" {
			version = pv
		} else {
			c.Set("pricing_version", version)
		}
		pricing := &types.ImagePricing{
			Model:          request.Model,
			Quality:        "standard",
			Size:           request.Size,
			Resolution:     selection.Tier,
			OutputCount:    n,
			OutputPrice:    price.ModelPrice,
			PricebookID:    book,
			PricingVersion: version,
			Currency:       currency,
		}
		price.ImagePricing = pricing
		info.PriceData = price
		c.Set("image_pricing", *pricing)
		return price, nil
	}
	pricing := &types.ImagePricing{
		Model:          request.Model,
		Quality:        "standard",
		Size:           request.Size,
		Resolution:     selection.Tier,
		OutputCount:    n,
		OutputPrice:    output,
		PricebookID:    book,
		PricingVersion: version,
		Currency:       currency,
	}
	amount := decimal.NewFromFloat(output).Mul(decimal.NewFromInt(int64(n)))
	price := types.PriceData{
		UsePrice:              true,
		ModelPrice:            output,
		ImagePricing:          pricing,
		GroupRatioInfo:        group,
		FreeModel:             group.GroupRatio == 0,
		LongContextTierFrozen: book == ratio_setting.EnterpriseCNYPricebookID,
		QuotaToPreConsume:     common.QuotaFromDecimal(amount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Mul(decimal.NewFromFloat(group.GroupRatio))),
	}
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
