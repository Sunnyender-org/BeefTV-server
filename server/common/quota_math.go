package common

import (
	"math"

	"github.com/shopspring/decimal"
)

const (
	MaxQuota = math.MaxInt32
	MinQuota = math.MinInt32
)

// QuotaFromFloat converts a computed quota value to int with saturation.
// Billing products may include user-controlled multipliers such as image
// count, task duration, or token caps; oversized values must never wrap into
// negative quota and become a credit.
func QuotaFromFloat(value float64) int {
	switch {
	case math.IsNaN(value):
		return 0
	case value >= MaxQuota:
		return MaxQuota
	case value <= MinQuota:
		return MinQuota
	default:
		return int(value)
	}
}

// QuotaRound converts a computed quota value using half-away-from-zero
// rounding, then applies the same saturation policy as QuotaFromFloat.
func QuotaRound(value float64) int {
	return QuotaFromFloat(math.Round(value))
}

// QuotaFromDecimal converts a computed decimal quota using half-away-from-zero
// rounding, then applies the shared saturation policy.
func QuotaFromDecimal(value decimal.Decimal) int {
	f, _ := value.Round(0).Float64()
	return QuotaFromFloat(f)
}
