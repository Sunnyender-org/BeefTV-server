package service

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsageEvidenceIntegerConversionRejectsOverflow(t *testing.T) {
	for _, value := range []any{uint64(math.MaxUint64), uint64(math.MaxInt) + 1, uint(math.MaxInt) + 1} {
		_, valid := coerceInt(value)
		require.False(t, valid, "out-of-range usage cannot wrap into a signed count")
	}
	for _, value := range []any{uint64(math.MaxInt), uint(math.MaxInt), int64(math.MaxInt)} {
		count, valid := coerceInt(value)
		require.True(t, valid)
		require.Equal(t, math.MaxInt, count)
	}
}
