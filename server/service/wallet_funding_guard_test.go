package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func walletQuota(t *testing.T, id int) int {
	t.Helper()
	q, err := model.GetUserQuota(id, true)
	require.NoError(t, err)
	return q
}

// PreConsume must REJECT (atomic guard) when the requested amount would
// push the wallet below zero — never silently drive it negative.
func TestWalletFunding_PreConsume_RejectsWhenInsufficient(t *testing.T) {
	truncate(t)
	seedUser(t, 9001, 100)

	wf := &WalletFunding{userId: 9001}
	err := wf.PreConsume(200)
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrInsufficientWalletQuota))
	assert.Equal(t, 100, walletQuota(t, 9001), "balance must not change on a rejected pre-consume")
}

// Sufficient balance pre-consume succeeds normally.
func TestWalletFunding_PreConsume_SufficientWorks(t *testing.T) {
	truncate(t)
	seedUser(t, 9002, 1000)

	wf := &WalletFunding{userId: 9002}
	require.NoError(t, wf.PreConsume(300))
	assert.Equal(t, 700, walletQuota(t, 9002))
}

// Settle(delta > 0) records the full actual cost after the upstream request
// completed, even when the wallet becomes negative.
func TestWalletFunding_Settle_PositiveDeltaCanBecomeNegative(t *testing.T) {
	truncate(t)
	seedUser(t, 9003, 200)

	wf := &WalletFunding{userId: 9003, consumed: 100}
	// Settle wants to deduct 500 more but user only has 200 left.
	require.NoError(t, wf.Settle(500))
	assert.Equal(t, -300, walletQuota(t, 9003))
	assert.EqualValues(t, 500, wf.settleDeltaApplied)
}

func TestWalletFunding_Settle_ZeroBalanceBecomesNegative(t *testing.T) {
	truncate(t)
	seedUser(t, 9004, 0)

	wf := &WalletFunding{userId: 9004}
	require.NoError(t, wf.Settle(750))
	assert.Equal(t, -750, walletQuota(t, 9004))
}

// Settle(delta < 0) is a refund — must still go through IncreaseUserQuota
// and credit back to the wallet. Verifies my Capped change didn't
// accidentally break the negative-delta refund path.
func TestWalletFunding_Settle_NegativeDeltaCredits(t *testing.T) {
	truncate(t)
	seedUser(t, 9005, 300)

	wf := &WalletFunding{userId: 9005}
	require.NoError(t, wf.Settle(-200))
	assert.Equal(t, 500, walletQuota(t, 9005))
}

// An already in-flight request may settle after another request made the
// account negative. It must still record its full actual cost.
func TestWalletFunding_Settle_InFlightRequestCanDeepenNegativeBalance(t *testing.T) {
	truncate(t)
	seedUser(t, 9006, -50)

	wf := &WalletFunding{userId: 9006}
	require.NoError(t, wf.Settle(100))
	assert.Equal(t, -150, walletQuota(t, 9006))
}
