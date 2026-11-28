package common

import (
	"math"
	"testing"

	"github.com/shopspring/decimal"
)

func TestQuotaFromFloatSaturatesExtremeValues(t *testing.T) {
	tests := []struct {
		name string
		in   float64
		want int
	}{
		{name: "normal", in: 42.9, want: 42},
		{name: "overflow", in: float64(math.MaxInt32) * 1000, want: MaxQuota},
		{name: "underflow", in: float64(math.MinInt32) * 1000, want: MinQuota},
		{name: "positive infinity", in: math.Inf(1), want: MaxQuota},
		{name: "negative infinity", in: math.Inf(-1), want: MinQuota},
		{name: "nan", in: math.NaN(), want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := QuotaFromFloat(tt.in); got != tt.want {
				t.Fatalf("QuotaFromFloat(%v) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestQuotaFromDecimalSaturatesExtremeValues(t *testing.T) {
	huge := decimal.NewFromInt(math.MaxInt32).Mul(decimal.NewFromInt(1000))
	if got := QuotaFromDecimal(huge); got != MaxQuota {
		t.Fatalf("QuotaFromDecimal(huge) = %d, want %d", got, MaxQuota)
	}

	if got := QuotaRound(41.5); got != 42 {
		t.Fatalf("QuotaRound(41.5) = %d, want 42", got)
	}
}
