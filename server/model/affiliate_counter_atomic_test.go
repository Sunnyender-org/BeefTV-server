package model

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Affiliate counters must move atomically and must never be written back from a
// caller's whole-row snapshot. The two paths here were the only ones still doing
// a read-modify-write (`DB.Save` / `tx.Save` on a loaded struct); the reward,
// withdrawal and market paths already used conditional `gorm.Expr` updates.

func seedAffiliateUser(t *testing.T, userId int, affQuota, affHistory int, quota int) *User {
	t.Helper()
	user := &User{
		Id:              userId,
		Username:        "affiliate-atomic",
		AffCode:         "affiliate-atomic-" + itoa(userId),
		Role:            common.RoleCommonUser,
		Status:          common.UserStatusEnabled,
		Quota:           quota,
		AffQuota:        affQuota,
		AffHistoryQuota: affHistory,
		AffCount:        0,
	}
	require.NoError(t, DB.Create(user).Error)
	return user
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// TestInviteUserCreditsCountersAtomically runs concurrent invites and requires
// the exact totals. The pre-fix read-modify-write loses increments because two
// goroutines both apply their increment to the same loaded snapshot.
func TestInviteUserCreditsCountersAtomically(t *testing.T) {
	truncateTables(t)
	previous := common.QuotaForInviter
	common.QuotaForInviter = 100
	t.Cleanup(func() { common.QuotaForInviter = previous })

	const userId = 9501
	seedAffiliateUser(t, userId, 0, 0, 7777)

	const workers = 16
	const perWorker = 4
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				require.NoError(t, inviteUser(userId))
			}
		}()
	}
	wg.Wait()

	total := workers * perWorker
	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Equal(t, total, refreshed.AffCount, "every concurrent invite must be counted")
	require.Equal(t, total*100, refreshed.AffQuota, "no increment may be lost")
	require.Equal(t, total*100, refreshed.AffHistoryQuota, "history must match the credit")
	require.Equal(t, 7777, refreshed.Quota, "the invite path must not touch the wallet")
	require.Equal(t, "affiliate-atomic", refreshed.Username, "the invite path must not rewrite other columns")
}

// TestInviteUserDoesNotRevertAConcurrentWalletDebit is the single-threaded form
// of the same defect: the old DB.Save(user) wrote the loaded snapshot's quota
// back over a debit that landed after the read.
func TestInviteUserDoesNotRevertAConcurrentWalletDebit(t *testing.T) {
	truncateTables(t)
	previous := common.QuotaForInviter
	common.QuotaForInviter = 50
	t.Cleanup(func() { common.QuotaForInviter = previous })

	const userId = 9502
	seedAffiliateUser(t, userId, 0, 0, 1000)

	// A wallet debit lands first; inviteUser must leave it alone.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Update("quota", 400).Error)
	require.NoError(t, inviteUser(userId))

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Equal(t, 400, refreshed.Quota, "the invite path must not restore the spent balance")
	require.Equal(t, 1, refreshed.AffCount)
	require.Equal(t, 50, refreshed.AffQuota)
}

func TestTransferAffiliateQuotaMovesBalanceExactlyOnce(t *testing.T) {
	truncateTables(t)
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const userId = 9503
	seedAffiliateUser(t, userId, 5000, 5000, 100)

	user := &User{Id: userId}
	transfer, err := user.TransferAffQuotaToQuota(5000)
	require.NoError(t, err)
	require.NotNil(t, transfer)

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Zero(t, refreshed.AffQuota, "the transferred amount must leave the affiliate balance")
	require.Equal(t, 5100, refreshed.Quota, "the wallet must receive it exactly once")
	require.Equal(t, 5000, refreshed.AffHistoryQuota, "history is gross earnings and must not shrink")
}

func TestTransferAffiliateQuotaCannotBeSpentTwice(t *testing.T) {
	truncateTables(t)
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const userId = 9504
	seedAffiliateUser(t, userId, 5000, 5000, 0)

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	results := make([]error, workers)
	for i := 0; i < workers; i++ {
		go func(index int) {
			defer wg.Done()
			u := &User{Id: userId}
			_, err := u.TransferAffQuotaToQuota(5000)
			results[index] = err
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
		}
	}
	require.Equal(t, 1, succeeded, "exactly one concurrent transfer may debit the affiliate balance")

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Zero(t, refreshed.AffQuota, "the balance must not go negative or double-debit")
	require.Equal(t, 5000, refreshed.Quota, "the wallet must be credited exactly once")
}

func TestTransferAffiliateQuotaRejectsOverdraw(t *testing.T) {
	truncateTables(t)
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const userId = 9505
	seedAffiliateUser(t, userId, 0, 900, 250)

	user := &User{Id: userId}
	_, err := user.TransferAffQuotaToQuota(5000)
	require.Error(t, err)

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Zero(t, refreshed.AffQuota)
	require.Equal(t, 250, refreshed.Quota, "a rejected transfer must not credit the wallet")
	require.Equal(t, 900, refreshed.AffHistoryQuota)
}

// TestTransferAffiliateQuotaRejectsBelowMinimum keeps the existing product rule
// (the amount must be at least one quota unit) untouched.
func TestTransferAffiliateQuotaRejectsBelowMinimum(t *testing.T) {
	truncateTables(t)
	previous := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previous })

	const userId = 9506
	seedAffiliateUser(t, userId, 900000, 900000, 0)

	user := &User{Id: userId}
	_, err := user.TransferAffQuotaToQuota(1000)
	require.Error(t, err)

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Equal(t, 900000, refreshed.AffQuota)
	require.Zero(t, refreshed.Quota)
}

// The generic profile write must not carry a stale affiliate snapshot either.
// Same defect class as the wallet columns: the caller read the row before the
// commission moved.
func TestUserUpdateDoesNotRestoreSpentAffiliateQuota(t *testing.T) {
	truncateTables(t)

	const userId = 9601
	seedAffiliateUser(t, userId, 5000, 9000, 100)

	// The caller's snapshot: commission balance still 5000.
	stale := &User{Id: userId}
	require.NoError(t, DB.First(stale, userId).Error)
	stale.Username = "affiliate-renamed"

	// Commission is spent and the count/counter move on, after the read.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"aff_quota":   gorm.Expr("aff_quota - ?", 4000),
		"aff_history": gorm.Expr("aff_history + ?", 700),
		"aff_count":   3,
	}).Error)

	require.NoError(t, stale.Update(false))

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Equal(t, 1000, refreshed.AffQuota, "a profile write must not revive spent commission")
	require.Equal(t, 9700, refreshed.AffHistoryQuota, "nor erase commission credited since the read")
	require.Equal(t, 3, refreshed.AffCount)
	require.Equal(t, "affiliate-renamed", refreshed.Username, "the intended field must still be written")
	require.Equal(t, 100, refreshed.Quota)
}

// Same for a commission credit landing between the read and the write.
func TestUserUpdateDoesNotEraseAConcurrentReward(t *testing.T) {
	truncateTables(t)

	const userId = 9602
	seedAffiliateUser(t, userId, 0, 0, 0)

	stale := &User{Id: userId}
	require.NoError(t, DB.First(stale, userId).Error)
	stale.DisplayName = "rewarded"

	// The reward path credits atomically after the snapshot was taken.
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"aff_quota":   gorm.Expr("aff_quota + ?", 2500),
		"aff_history": gorm.Expr("aff_history + ?", 2500),
	}).Error)

	require.NoError(t, stale.Update(false))

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Equal(t, 2500, refreshed.AffQuota)
	require.Equal(t, 2500, refreshed.AffHistoryQuota)
	require.Equal(t, "rewarded", refreshed.DisplayName)
}

// The withdrawal path debits aff_quota with a guard; a stale profile write must
// not put the debited amount back.
func TestUserUpdateAfterWithdrawalDoesNotRestoreAffiliateQuota(t *testing.T) {
	truncateTables(t)

	const userId = 9603
	seedAffiliateUser(t, userId, 10000, 10000, 0)

	stale := &User{Id: userId}
	require.NoError(t, DB.First(stale, userId).Error)
	stale.Remark = "post-withdrawal"

	// Shape of the withdrawal debit: guarded, atomic.
	result := DB.Model(&User{}).Where("id = ? AND aff_quota >= ?", userId, 9000).Update("aff_quota", gorm.Expr("aff_quota - ?", 9000))
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)

	require.NoError(t, stale.Update(false))

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Equal(t, 1000, refreshed.AffQuota, "the withdrawal must survive a profile write")
	require.Equal(t, "post-withdrawal", refreshed.Remark)
}

// A stale snapshot must not undo a commission movement that happened through
// the transfer path either.
func TestUserUpdateDoesNotUndoAnAffiliateTransfer(t *testing.T) {
	truncateTables(t)
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })

	const userId = 9604
	seedAffiliateUser(t, userId, 8000, 8000, 0)

	stale := &User{Id: userId}
	require.NoError(t, DB.First(stale, userId).Error)
	stale.Group = "vip"

	mover := &User{Id: userId}
	_, err := mover.TransferAffQuotaToQuota(8000)
	require.NoError(t, err)

	require.NoError(t, stale.Update(false))

	var refreshed User
	require.NoError(t, DB.First(&refreshed, userId).Error)
	require.Zero(t, refreshed.AffQuota, "the transferred commission must not be restored")
	require.Equal(t, 8000, refreshed.Quota, "the credited balance must not be reverted")
	require.Equal(t, "vip", refreshed.Group)
}
