package model

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

const (
	// RechargePayRateFullBps is pay-rate 1.0 (no discount), stored as 10_000 bps.
	RechargePayRateFullBps = 10000
	// RechargePayRateDiscountBps is the only granted rate: pay 0.8, credit = paid / 0.8.
	RechargePayRateDiscountBps = 8000
	RechargePayRateFull        = 1.0
	RechargePayRateDiscount    = 0.8
)

var errRechargeAmountRange = errors.New("payment amount is outside the supported range")

// NormalizeRechargePayRateBps maps stored snapshots onto the two legal rates.
// 0 and any unrecognized value are rate 1 so a corrupt snapshot cannot mint credit.
func NormalizeRechargePayRateBps(bps int) int {
	if bps == RechargePayRateDiscountBps {
		return RechargePayRateDiscountBps
	}
	return RechargePayRateFullBps
}

func PayRateFloatFromBps(bps int) float64 {
	if NormalizeRechargePayRateBps(bps) == RechargePayRateDiscountBps {
		return RechargePayRateDiscount
	}
	return RechargePayRateFull
}

// PayMinorFromCreditMinor converts desired wallet credit cents into the pay
// amount in cents at the snapshot rate. Rounding is toward +inf so later
// credited cents are never below the chosen credit.
func PayMinorFromCreditMinor(creditMinor int64, payRateBps int) (int64, error) {
	if creditMinor <= 0 {
		return 0, errRechargeAmountRange
	}
	bps := int64(NormalizeRechargePayRateBps(payRateBps))
	if bps <= 0 || bps > int64(RechargePayRateFullBps) {
		return 0, errRechargeAmountRange
	}
	if creditMinor > (math.MaxInt64-int64(RechargePayRateFullBps)+1)/bps {
		return 0, errRechargeAmountRange
	}
	numerator := creditMinor * bps
	pay := (numerator + int64(RechargePayRateFullBps) - 1) / int64(RechargePayRateFullBps)
	if pay <= 0 {
		return 0, errRechargeAmountRange
	}
	return pay, nil
}

// CreditMinorFromPaidMinor converts verified USD cents paid into wallet credit cents.
// pay 80 → credit 100; pay 10 → credit 12.50. Rounding is half-up to the nearest cent.
func CreditMinorFromPaidMinor(paidMinor int64, payRateBps int) (int64, error) {
	if paidMinor <= 0 {
		return 0, errRechargeAmountRange
	}
	bps := int64(NormalizeRechargePayRateBps(payRateBps))
	if bps <= 0 {
		return 0, errRechargeAmountRange
	}
	if paidMinor > (math.MaxInt64-bps/2)/int64(RechargePayRateFullBps) {
		return 0, errRechargeAmountRange
	}
	numerator := paidMinor * int64(RechargePayRateFullBps)
	credit := (numerator + bps/2) / bps
	if credit <= 0 {
		return 0, errRechargeAmountRange
	}
	return credit, nil
}

// QuotaFromUSDCents converts USD cents of wallet credit into quota units.
func QuotaFromUSDCents(amountMinor int64) (int64, error) {
	quotaPerUSD := int64(common.QuotaPerUnit)
	if amountMinor <= 0 || quotaPerUSD <= 0 || float64(quotaPerUSD) != common.QuotaPerUnit ||
		amountMinor > math.MaxInt64/quotaPerUSD {
		return 0, errors.New("flexible payment amount is outside the supported range")
	}
	quotaNumerator := amountMinor * quotaPerUSD
	if quotaNumerator%100 != 0 {
		return 0, errors.New("flexible payment amount cannot be represented as quota")
	}
	quota := quotaNumerator / 100
	if quota <= 0 {
		return 0, errors.New("flexible payment amount is too small")
	}
	return quota, nil
}

// QuotaGrantedFromPaidMinor is credit quota for a verified paid amount and snapshot rate.
func QuotaGrantedFromPaidMinor(paidMinor int64, payRateBps int) (int64, error) {
	paidQuota, err := QuotaFromUSDCents(paidMinor)
	if err != nil {
		return 0, err
	}
	if NormalizeRechargePayRateBps(payRateBps) == RechargePayRateFullBps {
		return paidQuota, nil
	}
	// Wallet precision is finer than a cent. Apply the exact 5/4 multiplier
	// before truncating to the smallest quota unit, never round credit to cents.
	credit := decimal.NewFromInt(paidQuota).Mul(decimal.NewFromInt(5)).Div(decimal.NewFromInt(4))
	if credit.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errRechargeAmountRange
	}
	return credit.IntPart(), nil
}

func FormatUSDMinor(amountMinor int64) string {
	if amountMinor <= 0 {
		return ""
	}
	return fmt.Sprintf("%.2f", float64(amountMinor)/100)
}

func USDStringToMinor(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errRechargeAmountRange
	}
	amount, err := decimal.NewFromString(raw)
	if err != nil {
		return 0, errRechargeAmountRange
	}
	cents := amount.Mul(decimal.NewFromInt(100))
	if !cents.Equal(cents.Truncate(0)) {
		return 0, errRechargeAmountRange
	}
	if !cents.IsPositive() || !cents.LessThanOrEqual(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errRechargeAmountRange
	}
	return cents.IntPart(), nil
}

func QuotaUSDLabel(quota int64) string {
	if quota <= 0 || common.QuotaPerUnit <= 0 {
		return ""
	}
	return fmt.Sprintf("%.2f", float64(quota)/common.QuotaPerUnit)
}
