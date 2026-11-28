package model

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestPayMinorFromCreditMinorCeilingsToProtectChosenCredit(t *testing.T) {
	pay, err := PayMinorFromCreditMinor(500, RechargePayRateFullBps)
	require.NoError(t, err)
	require.EqualValues(t, 500, pay)

	pay, err = PayMinorFromCreditMinor(500, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 400, pay)

	pay, err = PayMinorFromCreditMinor(501, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 401, pay)

	credit, err := CreditMinorFromPaidMinor(401, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.GreaterOrEqual(t, credit, int64(501))

	pay, err = PayMinorFromCreditMinor(10000, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 8000, pay)

	_, err = PayMinorFromCreditMinor(0, RechargePayRateDiscountBps)
	require.Error(t, err)
}

func TestCreditMinorFromPaidMinorUsesIntegerPayRate(t *testing.T) {
	credit, err := CreditMinorFromPaidMinor(8000, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 10000, credit)

	credit, err = CreditMinorFromPaidMinor(1000, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 1250, credit)

	credit, err = CreditMinorFromPaidMinor(2000, 0)
	require.NoError(t, err)
	require.EqualValues(t, 2000, credit)

	credit, err = CreditMinorFromPaidMinor(2000, RechargePayRateFullBps)
	require.NoError(t, err)
	require.EqualValues(t, 2000, credit)

	_, err = CreditMinorFromPaidMinor(0, RechargePayRateDiscountBps)
	require.Error(t, err)
	_, err = CreditMinorFromPaidMinor(-1, RechargePayRateDiscountBps)
	require.Error(t, err)
	_, err = CreditMinorFromPaidMinor(math.MaxInt64, RechargePayRateDiscountBps)
	require.Error(t, err)
}

func TestNormalizeRechargePayRateBpsFailsClosedOnUnknownSnapshot(t *testing.T) {
	require.Equal(t, RechargePayRateFullBps, NormalizeRechargePayRateBps(0))
	require.Equal(t, RechargePayRateFullBps, NormalizeRechargePayRateBps(1))
	require.Equal(t, RechargePayRateFullBps, NormalizeRechargePayRateBps(5000))
	require.Equal(t, RechargePayRateDiscountBps, NormalizeRechargePayRateBps(RechargePayRateDiscountBps))
	require.Equal(t, RechargePayRateFull, PayRateFloatFromBps(0))
	require.Equal(t, RechargePayRateDiscount, PayRateFloatFromBps(RechargePayRateDiscountBps))
}

func TestQuotaGrantedFromPaidMinorMatchesWalletUnits(t *testing.T) {
	previous := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = previous })

	quota, err := QuotaGrantedFromPaidMinor(1000, 0)
	require.NoError(t, err)
	require.EqualValues(t, 5_000_000, quota)

	quota, err = QuotaGrantedFromPaidMinor(1000, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 6_250_000, quota)

	quota, err = QuotaGrantedFromPaidMinor(8000, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 50_000_000, quota)
}

func TestUSDStringToMinorRejectsFractionalCents(t *testing.T) {
	minor, err := USDStringToMinor("80")
	require.NoError(t, err)
	require.EqualValues(t, 8000, minor)
	minor, err = USDStringToMinor("12.50")
	require.NoError(t, err)
	require.EqualValues(t, 1250, minor)
	_, err = USDStringToMinor("10.001")
	require.Error(t, err)
	_, err = USDStringToMinor("")
	require.Error(t, err)
}

func TestDiscountQuotaPreservesFractionalCentCredit(t *testing.T) {
	previous := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = previous })
	quota, err := QuotaGrantedFromPaidMinor(8001, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 50_006_250, quota)
	// Display rounding must not feed the wallet ledger.
	cents, err := CreditMinorFromPaidMinor(8001, RechargePayRateDiscountBps)
	require.NoError(t, err)
	require.EqualValues(t, 10001, cents)
}
