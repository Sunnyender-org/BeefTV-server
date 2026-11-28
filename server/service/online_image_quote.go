package service

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"math"
)

// OnlineExperienceImageReservationEstimate mirrors SubmitOnlineExperienceTask:
// reserve at least its fallback successful charge, retaining canonical precharge
// for usage-based billing. This is not an upper bound on final token usage.
func OnlineExperienceImageReservationEstimate(price types.PriceData) (int64, bool, error) {
	if price.QuotaToPreConsume < 0 {
		return 0, false, errors.New("invalid image estimate")
	}
	snapshot := NewOnlineExperienceTaskPricingSnapshot(price)
	actual, err := calculateOnlineExperienceImageActualQuota(snapshot, dto.Usage{})
	if err != nil {
		return 0, false, err
	}
	if price.FreeModel {
		return 0, false, nil
	}
	quota := int64(price.QuotaToPreConsume)
	if actual > quota {
		quota = actual
	}
	if quota <= 0 {
		return 0, false, errors.New("paid image estimate unavailable")
	}
	return quota, !price.UsePrice, nil
}

// OnlineMediaQuoteAmount follows the actual pricebook currency where supplied.
// Only legacy USD quota uses the shared display conversion settings.
func OnlineMediaQuoteAmount(quota int64, billingCurrency string, host string) (string, float64, error) {
	if quota < 0 || common.QuotaPerUnit <= 0 {
		return "", 0, errors.New("invalid quote quota")
	}
	amount := float64(quota) / common.QuotaPerUnit
	currency := billingCurrency
	if currency == "" {
		site := ResolveSiteContext(host)
		currency = site.DisplayCurrency
		if currency == "" {
			currency = operation_setting.GetQuotaDisplayType()
			if currency == operation_setting.QuotaDisplayTypeTokens {
				return "QUOTA", float64(quota), nil
			}
			amount *= operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)
		}
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
		return "", 0, errors.New("invalid quote amount")
	}
	return currency, amount, nil
}
