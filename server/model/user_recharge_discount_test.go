package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestGrantUserRechargeDiscountsIsIdempotentAndKeepsSeen(t *testing.T) {
	truncateTables(t)
	first := &User{Username: "discount-a", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "discount-a"}
	second := &User{Username: "discount-b", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "discount-b"}
	require.NoError(t, DB.Create(first).Error)
	require.NoError(t, DB.Create(second).Error)

	statuses, err := GrantUserRechargeDiscounts([]int{first.Id, second.Id}, 99, common.RoleRootUser)
	require.NoError(t, err)
	require.Len(t, statuses, 2)
	require.True(t, statuses[0].Enabled)
	require.Equal(t, RechargePayRateDiscount, statuses[0].PayRate)
	require.True(t, statuses[0].Permanent)
	require.True(t, statuses[0].Unlimited)
	require.True(t, statuses[0].NoticePending)
	require.Greater(t, statuses[0].GrantedAt, int64(0))
	firstGrantedAt := statuses[0].GrantedAt

	seen, err := MarkUserRechargeDiscountSeen(first.Id)
	require.NoError(t, err)
	require.True(t, seen.Enabled)
	require.False(t, seen.NoticePending)
	require.Equal(t, firstGrantedAt, seen.GrantedAt)

	repeated, err := GrantUserRechargeDiscounts([]int{first.Id}, 100, common.RoleRootUser)
	require.NoError(t, err)
	require.Len(t, repeated, 1)
	require.Equal(t, firstGrantedAt, repeated[0].GrantedAt)
	require.False(t, repeated[0].NoticePending)
	require.True(t, repeated[0].Enabled)

	var row UserRechargeDiscount
	require.NoError(t, DB.First(&row, first.Id).Error)
	require.Equal(t, 99, row.GrantedBy)
	require.Equal(t, firstGrantedAt, row.GrantedAt)
	require.Greater(t, row.SeenAt, int64(0))
}

func TestGrantUserRechargeDiscountsFailsAtomicallyOnUnknownUser(t *testing.T) {
	truncateTables(t)
	user := &User{Username: "discount-valid", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)

	_, err := GrantUserRechargeDiscounts([]int{user.Id, user.Id + 99}, 1, common.RoleRootUser)
	require.ErrorIs(t, err, ErrRechargeDiscountUserNotFound)
	var count int64
	require.NoError(t, DB.Model(&UserRechargeDiscount{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestGrantUserRechargeDiscountsRejectsEqualRoleUnlessRoot(t *testing.T) {
	truncateTables(t)
	admin := &User{Username: "discount-admin-target", Password: "x", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(admin).Error)
	_, err := GrantUserRechargeDiscounts([]int{admin.Id}, 7, common.RoleAdminUser)
	require.ErrorIs(t, err, ErrRechargeDiscountForbidden)
	_, err = GrantUserRechargeDiscounts([]int{admin.Id}, 7, common.RoleRootUser)
	require.NoError(t, err)
}

func TestNormalizeRechargeDiscountUserIDsCapsBatch(t *testing.T) {
	ids := make([]int, MaxRechargeDiscountGrantBatch+1)
	for i := range ids {
		ids[i] = i + 1
	}
	_, err := NormalizeRechargeDiscountUserIDs(ids)
	require.ErrorIs(t, err, ErrRechargeDiscountBatchTooLarge)
	_, err = NormalizeRechargeDiscountUserIDs(nil)
	require.ErrorIs(t, err, ErrRechargeDiscountEmptyBatch)
	_, err = NormalizeRechargeDiscountUserIDs([]int{1, 0})
	require.ErrorIs(t, err, ErrRechargeDiscountInvalidUser)
	out, err := NormalizeRechargeDiscountUserIDs([]int{3, 3, 2})
	require.NoError(t, err)
	require.Equal(t, []int{3, 2}, out)
}

func TestMarkUserRechargeDiscountSeenWithoutGrantIsNoop(t *testing.T) {
	truncateTables(t)
	user := &User{Username: "discount-ungranted", Password: "x", Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)
	status, err := MarkUserRechargeDiscountSeen(user.Id)
	require.NoError(t, err)
	require.False(t, status.Enabled)
	require.Equal(t, RechargePayRateFull, status.PayRate)
	require.Zero(t, status.GrantedAt)
	var count int64
	require.NoError(t, DB.Model(&UserRechargeDiscount{}).Count(&count).Error)
	require.Zero(t, count)
}
