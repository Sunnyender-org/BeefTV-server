package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func setupRechargeDiscountControllerTest(t *testing.T) *model.User {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserRechargeDiscount{}))
	user := &model.User{Username: "recharge-self", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "recharge-self"}
	require.NoError(t, db.Create(user).Error)
	return user
}

func decodeRechargeDiscountFromRecorder(t *testing.T, recorder *httptest.ResponseRecorder, includeUserID bool) model.UserRechargeDiscountStatus {
	t.Helper()
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s body: %s", response.Message, recorder.Body.String())
	var status model.UserRechargeDiscountStatus
	require.NoError(t, common.Unmarshal(response.Data, &status))
	if !includeUserID {
		require.Zero(t, status.UserID)
	}
	return status
}

func TestGetSelfRechargeDiscountReturnsDisabledByDefault(t *testing.T) {
	user := setupRechargeDiscountControllerTest(t)
	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/recharge-discount", nil, user.Id)
	GetSelfRechargeDiscount(ctx)
	status := decodeRechargeDiscountFromRecorder(t, recorder, false)
	require.False(t, status.Enabled)
	require.Equal(t, 1.0, status.PayRate)
	require.False(t, status.Permanent)
	require.False(t, status.Unlimited)
	require.False(t, status.NoticePending)
	require.Zero(t, status.GrantedAt)
}

func TestGrantAndSeenKeepPermanentEntitlement(t *testing.T) {
	user := setupRechargeDiscountControllerTest(t)
	other := &model.User{Username: "recharge-other", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "recharge-other"}
	require.NoError(t, model.DB.Create(other).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/recharge-discounts/grant", map[string]any{
		"user_ids": []int{user.Id, other.Id},
	}, 99)
	ctx.Set("role", common.RoleRootUser)
	GrantUserRechargeDiscounts(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var granted []model.UserRechargeDiscountStatus
	require.NoError(t, common.Unmarshal(response.Data, &granted))
	require.Len(t, granted, 2)
	require.Equal(t, user.Id, granted[0].UserID)
	require.True(t, granted[0].Enabled)
	require.Equal(t, 0.8, granted[0].PayRate)
	require.True(t, granted[0].NoticePending)
	firstGrantedAt := granted[0].GrantedAt

	selfCtx, selfRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/recharge-discount", nil, user.Id)
	GetSelfRechargeDiscount(selfCtx)
	selfStatus := decodeRechargeDiscountFromRecorder(t, selfRecorder, false)
	require.True(t, selfStatus.Enabled)
	require.True(t, selfStatus.NoticePending)

	seenCtx, seenRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/recharge-discount/seen", map[string]any{
		"user_id": other.Id,
	}, user.Id)
	MarkSelfRechargeDiscountSeen(seenCtx)
	seenStatus := decodeRechargeDiscountFromRecorder(t, seenRecorder, false)
	require.True(t, seenStatus.Enabled)
	require.False(t, seenStatus.NoticePending)
	require.Equal(t, firstGrantedAt, seenStatus.GrantedAt)

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/recharge-discount", nil, other.Id)
	GetSelfRechargeDiscount(otherCtx)
	otherStatus := decodeRechargeDiscountFromRecorder(t, otherRecorder, false)
	require.True(t, otherStatus.NoticePending)

	regrantCtx, regrantRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/recharge-discounts/grant", map[string]any{
		"user_ids": []int{user.Id},
	}, 99)
	regrantCtx.Set("role", common.RoleRootUser)
	GrantUserRechargeDiscounts(regrantCtx)
	regrant := decodeAPIResponse(t, regrantRecorder)
	require.True(t, regrant.Success, regrant.Message)
	var regranted []model.UserRechargeDiscountStatus
	require.NoError(t, common.Unmarshal(regrant.Data, &regranted))
	require.Equal(t, firstGrantedAt, regranted[0].GrantedAt)
	require.False(t, regranted[0].NoticePending)
}

func TestGrantUserRechargeDiscountsRejectsUnknownIDsWithoutPartialWrite(t *testing.T) {
	user := setupRechargeDiscountControllerTest(t)
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/recharge-discounts/grant", map[string]any{
		"user_ids": []int{user.Id, 999999},
	}, 99)
	ctx.Set("role", common.RoleRootUser)
	GrantUserRechargeDiscounts(ctx)
	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	var count int64
	require.NoError(t, model.DB.Model(&model.UserRechargeDiscount{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestGrantUserRechargeDiscountsEnforcesAdminRole(t *testing.T) {
	_ = setupRechargeDiscountControllerTest(t)
	target := &model.User{Username: "recharge-admin-target", Password: "x", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AffCode: "recharge-admin-target"}
	require.NoError(t, model.DB.Create(target).Error)
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/recharge-discounts/grant", map[string]any{
		"user_ids": []int{target.Id},
	}, 7)
	ctx.Set("role", common.RoleAdminUser)
	GrantUserRechargeDiscounts(ctx)
	require.Equal(t, http.StatusForbidden, recorder.Code)
}

func TestGetUserRechargeDiscountsReturnsRequestedOrder(t *testing.T) {
	user := setupRechargeDiscountControllerTest(t)
	other := &model.User{Username: "recharge-list-b", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "recharge-list-b"}
	require.NoError(t, model.DB.Create(other).Error)
	_, err := model.GrantUserRechargeDiscounts([]int{other.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/recharge-discounts?user_ids="+itoa(other.Id)+","+itoa(user.Id), nil, 99)
	ctx.Set("role", common.RoleRootUser)
	GetUserRechargeDiscounts(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var statuses []model.UserRechargeDiscountStatus
	require.NoError(t, common.Unmarshal(response.Data, &statuses))
	require.Len(t, statuses, 2)
	require.Equal(t, other.Id, statuses[0].UserID)
	require.True(t, statuses[0].Enabled)
	require.Equal(t, user.Id, statuses[1].UserID)
	require.False(t, statuses[1].Enabled)
	require.Equal(t, 1.0, statuses[1].PayRate)
}
