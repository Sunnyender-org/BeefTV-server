package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resetAffiliateWithdrawalTables(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&User{}, &Log{}, &AffiliateWithdrawal{}, &AffiliateTransfer{}))
	DB.Exec("DELETE FROM affiliate_withdrawals")
	DB.Exec("DELETE FROM affiliate_transfers")
	DB.Exec("DELETE FROM users")
	DB.Exec("DELETE FROM logs")
	t.Cleanup(func() {
		DB.Exec("DELETE FROM affiliate_withdrawals")
		DB.Exec("DELETE FROM affiliate_transfers")
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM logs")
	})
}

func withAffiliateWithdrawalQuotaUnit(t *testing.T, quotaPerUnit float64) {
	t.Helper()
	prev := common.QuotaPerUnit
	common.QuotaPerUnit = quotaPerUnit
	t.Cleanup(func() {
		common.QuotaPerUnit = prev
	})
}

func createAffiliateWithdrawalUser(t *testing.T, suffix string, affQuota int) int {
	t.Helper()
	u := &User{
		Username:        fmt.Sprintf("aff_withdraw_%s_%d", suffix, time.Now().UnixNano()),
		AffCode:         fmt.Sprintf("aw_%s_%d", suffix, time.Now().UnixNano()),
		AffQuota:        affQuota,
		AffHistoryQuota: affQuota * 2,
		Status:          1,
	}
	require.NoError(t, DB.Create(u).Error)
	return u.Id
}

func affiliateWithdrawalUser(t *testing.T, userId int) User {
	t.Helper()
	var user User
	require.NoError(t, DB.Where("id = ?", userId).First(&user).Error)
	return user
}

func TestAffiliateWithdrawal_CreateDeductsAffQuotaAndLists(t *testing.T) {
	resetAffiliateWithdrawalTables(t)
	withAffiliateWithdrawalQuotaUnit(t, 500_000)

	userId := createAffiliateWithdrawalUser(t, "user", 2_000_000)
	adminId := createAffiliateWithdrawalUser(t, "admin", 0)

	withdrawal, err := CreateAffiliateWithdrawal(userId, adminId, 500_000, " June settlement ")
	require.NoError(t, err)
	require.NotNil(t, withdrawal)
	assert.Equal(t, userId, withdrawal.UserId)
	assert.Equal(t, adminId, withdrawal.AdminId)
	assert.Equal(t, 500_000, withdrawal.Amount)
	assert.Equal(t, AffiliateWithdrawalStatusCompleted, withdrawal.Status)
	assert.Equal(t, "June settlement", withdrawal.Remark)

	user := affiliateWithdrawalUser(t, userId)
	assert.Equal(t, 1_500_000, user.AffQuota)
	assert.Equal(t, 4_000_000, user.AffHistoryQuota)

	otherUserId := createAffiliateWithdrawalUser(t, "other", 1_000_000)
	_, err = CreateAffiliateWithdrawal(otherUserId, adminId, 500_000, "Other settlement")
	require.NoError(t, err)

	rows, total, err := ListAffiliateWithdrawals(userId, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	assert.Equal(t, withdrawal.Id, rows[0].Id)

	withdrawnQuota, err := GetAffiliateWithdrawnQuota(userId)
	require.NoError(t, err)
	assert.EqualValues(t, 500_000, withdrawnQuota)

	otherWithdrawnQuota, err := GetAffiliateWithdrawnQuota(otherUserId)
	require.NoError(t, err)
	assert.EqualValues(t, 500_000, otherWithdrawnQuota)

	var logs []Log
	require.NoError(t, LOG_DB.Where("user_id = ? AND type = ?", userId, LogTypeSystem).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Contains(t, logs[0].Content, "邀请收益提现")
}

func TestAffiliateWithdrawal_InsufficientAffQuotaDoesNotWrite(t *testing.T) {
	resetAffiliateWithdrawalTables(t)
	withAffiliateWithdrawalQuotaUnit(t, 100)

	userId := createAffiliateWithdrawalUser(t, "poor", 150)
	adminId := createAffiliateWithdrawalUser(t, "admin", 0)

	withdrawal, err := CreateAffiliateWithdrawal(userId, adminId, 200, "")
	require.Error(t, err)
	require.Nil(t, withdrawal)
	assert.True(t, strings.Contains(err.Error(), "邀请额度不足"))

	user := affiliateWithdrawalUser(t, userId)
	assert.Equal(t, 150, user.AffQuota)

	rows, total, err := ListAffiliateWithdrawals(userId, 0, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 0, total)
	assert.Empty(t, rows)
}

func TestAffiliateTransfer_DeductsAffQuotaAddsQuotaAndLists(t *testing.T) {
	resetAffiliateWithdrawalTables(t)
	withAffiliateWithdrawalQuotaUnit(t, 500_000)

	userId := createAffiliateWithdrawalUser(t, "transfer", 2_000_000)
	user := affiliateWithdrawalUser(t, userId)

	transfer, err := user.TransferAffQuotaToQuota(500_000)
	require.NoError(t, err)
	require.NotNil(t, transfer)
	assert.Equal(t, userId, transfer.UserId)
	assert.Equal(t, 500_000, transfer.Amount)

	user = affiliateWithdrawalUser(t, userId)
	assert.Equal(t, 1_500_000, user.AffQuota)
	assert.Equal(t, 500_000, user.Quota)
	assert.Equal(t, 4_000_000, user.AffHistoryQuota)

	rows, total, err := ListAffiliateTransfers(userId, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, rows, 1)
	assert.Equal(t, transfer.Id, rows[0].Id)

	transferredQuota, err := GetAffiliateTransferredQuota(userId)
	require.NoError(t, err)
	assert.EqualValues(t, 500_000, transferredQuota)

	var logs []Log
	require.NoError(t, LOG_DB.Where("user_id = ? AND type = ?", userId, LogTypeSystem).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Contains(t, logs[0].Content, "邀请收益划转到余额")
}

func TestAffiliateInviteCountHydratesFromInviterRows(t *testing.T) {
	resetAffiliateWithdrawalTables(t)

	inviterId := createAffiliateWithdrawalUser(t, "inviter", 0)
	inviter := affiliateWithdrawalUser(t, inviterId)
	for i := 0; i < 3; i++ {
		user := &User{
			Username:  fmt.Sprintf("aff_invitee_%d_%d", i, time.Now().UnixNano()),
			AffCode:   fmt.Sprintf("ai_%d_%d", i, time.Now().UnixNano()),
			InviterId: inviterId,
			Status:    1,
		}
		require.NoError(t, DB.Create(user).Error)
	}

	count, err := CountInviteesByInviterId(inviterId)
	require.NoError(t, err)
	assert.EqualValues(t, 3, count)

	users, _, err := GetAllUsers(&common.PageInfo{Page: 1, PageSize: 20})
	require.NoError(t, err)
	listUser := findAffiliateWithdrawalUser(users, inviterId)
	require.NotNil(t, listUser)
	assert.Equal(t, 3, listUser.AffCount)

	searchUsers, _, err := SearchUsers(inviter.Username, "", 0, 20)
	require.NoError(t, err)
	searchUser := findAffiliateWithdrawalUser(searchUsers, inviterId)
	require.NotNil(t, searchUser)
	assert.Equal(t, 3, searchUser.AffCount)
}

func findAffiliateWithdrawalUser(users []*User, userId int) *User {
	for _, user := range users {
		if user != nil && user.Id == userId {
			return user
		}
	}
	return nil
}
