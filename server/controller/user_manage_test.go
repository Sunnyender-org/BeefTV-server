package controller

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUserManageControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	prevUsingSQLite := common.UsingSQLite
	prevUsingMySQL := common.UsingMySQL
	prevUsingPostgreSQL := common.UsingPostgreSQL
	prevRedisEnabled := common.RedisEnabled
	prevQuotaPerUnit := common.QuotaPerUnit
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevOptionMap := common.OptionMap
	prevRewardHook := model.ActivityRewardNotifyHook
	// Controller tests capture events explicitly; never start background SMTP.
	model.ActivityRewardNotifyHook = nil

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.QuotaPerUnit = 500000
	common.OptionMap = map[string]string{}

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserWallet{}, &model.AdminWalletAdjustment{}, &model.Token{},
		&model.AnalyticsUserAttribution{}, &model.Log{}, &model.Option{}, &model.TopUp{},
		&model.RiskUserState{}, &model.RiskProviderState{}, &model.RiskEvent{},
		// Identity uniqueness: every bind/registration path now reserves the value
		// through this table, so the disposable SQLite schema must carry it.
		&model.UserIdentityClaim{}, &model.UserIdentityBackfillState{},
	))

	t.Cleanup(func() {
		model.ActivityRewardNotifyHook = prevRewardHook
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevUsingSQLite
		common.UsingMySQL = prevUsingMySQL
		common.UsingPostgreSQL = prevUsingPostgreSQL
		common.RedisEnabled = prevRedisEnabled
		common.QuotaPerUnit = prevQuotaPerUnit
		common.OptionMap = prevOptionMap
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestAdjustUserWalletCreditsOnlyRequestedMarketAndRecordsAudit(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{Username: "wallet-adjust-user", Email: "wallet-adjust@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 700}
	require.NoError(t, db.Create(user).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/1/wallets/global/adjust", map[string]any{
		"mode": "add", "value": 500, "reason": "customer support credit", "idempotency_key": "controller-global-adjust-1",
	}, 99)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(user.Id)}, {Key: "market", Value: model.WalletMarketGlobal}}
	ctx.Set("role", common.RoleRootUser)
	AdjustUserWallet(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	domestic, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketDomestic)
	require.NoError(t, err)
	global, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 700, domestic.Quota)
	require.Equal(t, 500, global.Quota)

	var adjustment model.AdminWalletAdjustment
	require.NoError(t, db.Where("idempotency_key = ?", "controller-global-adjust-1").First(&adjustment).Error)
	require.Equal(t, 99, adjustment.AdminUserID)
	var audit model.Log
	require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeManage).First(&audit).Error)
	require.Contains(t, audit.Content, "global")
}

func preserveRiskControlWhitelistForTest(t *testing.T) {
	t.Helper()
	oldWhitelist := setting.RiskControlUserWhitelist
	common.OptionMapRWMutex.RLock()
	oldOptionValue, oldOptionExists := common.OptionMap[model.RiskControlUserWhitelistOptionKey]
	common.OptionMapRWMutex.RUnlock()
	t.Cleanup(func() {
		setting.RiskControlUserWhitelist = oldWhitelist
		common.OptionMapRWMutex.Lock()
		if oldOptionExists {
			common.OptionMap[model.RiskControlUserWhitelistOptionKey] = oldOptionValue
		} else {
			delete(common.OptionMap, model.RiskControlUserWhitelistOptionKey)
		}
		common.OptionMapRWMutex.Unlock()
	})
}

func TestManageUserGrantNewUserQuotaAddsBalanceAndNotifies(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{
		Username: "new-user-grant",
		Email:    "new-user-grant@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    100,
	}
	require.NoError(t, db.Create(user).Error)

	var got model.ActivityRewardNotification
	model.ActivityRewardNotifyHook = func(notification model.ActivityRewardNotification) {
		got = notification
	}

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id":     user.Id,
		"action": "grant_new_user_quota",
		"amount": 5,
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, 100+5*500000, refreshed.Quota)

	var log model.Log
	require.NoError(t, model.LOG_DB.Where(
		"user_id = ? AND type = ? AND content LIKE ?",
		user.Id,
		model.LogTypeSystem,
		"%新用户体验额度已到账%",
	).First(&log).Error)
	require.Contains(t, log.Content, "market=domestic")
	require.Contains(t, log.Content, "体验额度")

	require.Equal(t, user.Id, got.UserId)
	require.Equal(t, "新用户体验额度已到账", got.Title)
	require.NotContains(t, got.Content, "market=")
	require.Equal(t, model.WalletMarketDomestic, got.Market)
	require.Contains(t, got.Content, "你已获得体验额度")
	require.Contains(t, got.Content, "可在账户中查看")
}

func TestManageUserGrantNewUserQuotaCanTargetGlobalWallet(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{Username: "global-new-user-grant", Email: "global-grant@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 100}
	require.NoError(t, db.Create(user).Error)

	var notice model.ActivityRewardNotification
	model.ActivityRewardNotifyHook = func(n model.ActivityRewardNotification) { notice = n }

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id": user.Id, "action": "grant_new_user_quota", "value": 500000, "market": model.WalletMarketGlobal,
	}, 99)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	domestic, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketDomestic)
	require.NoError(t, err)
	global, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 100, domestic.Quota)
	require.Equal(t, 500000, global.Quota)
	require.Equal(t, model.WalletMarketGlobal, notice.Market)
	require.Equal(t, "Global credit added", notice.Title)
	require.Equal(t, "You received $1.00 in trial credit. View your balance in your account.", notice.Content)
	var audit model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", user.Id, model.LogTypeSystem).First(&audit).Error)
	require.Contains(t, audit.Content, "market=global")
}

func TestManageUserGrantNewUserQuotaAllowsPaidUser(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{
		Username: "paid-user-grant",
		Email:    "paid-user-grant@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    100,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        user.Id,
		Amount:        5,
		Money:         5,
		TradeNo:       "paid-user-grant-smoke",
		PaymentMethod: "manual",
		Status:        common.TopUpStatusSuccess,
		CreateTime:    common.GetTimestamp(),
		CompleteTime:  common.GetTimestamp(),
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id":     user.Id,
		"action": "grant_new_user_quota",
		"amount": 5,
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, 100+5*500000, refreshed.Quota)
}

func TestSetUserRiskControlWhitelistTogglesOption(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	preserveRiskControlWhitelistForTest(t)
	user := &model.User{
		Id:       1383,
		Username: "risk-whitelist-toggle",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.UpdateOption(model.RiskControlUserWhitelistOptionKey, "1139"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/1383/risk_control_whitelist", map[string]any{
		"whitelisted": true,
	}, 1)
	ctx.Params = gin.Params{{Key: "id", Value: "1383"}}
	ctx.Set("role", common.RoleRootUser)
	SetUserRiskControlWhitelist(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	require.Equal(t, "1139,1383", setting.RiskControlUserWhitelist)
	require.True(t, setting.IsRiskControlWhitelistedUser(1383))

	var option model.Option
	require.NoError(t, db.First(&option, "key = ?", model.RiskControlUserWhitelistOptionKey).Error)
	require.Equal(t, "1139,1383", option.Value)

	ctx, recorder = newAuthenticatedContext(t, http.MethodPut, "/api/user/1383/risk_control_whitelist", map[string]any{
		"whitelisted": false,
	}, 1)
	ctx.Params = gin.Params{{Key: "id", Value: "1383"}}
	ctx.Set("role", common.RoleRootUser)
	SetUserRiskControlWhitelist(ctx)

	response = decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	require.Equal(t, "1139", setting.RiskControlUserWhitelist)
	require.False(t, setting.IsRiskControlWhitelistedUser(1383))
}

func TestSetUserRiskControlWhitelistRequiresRoot(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	preserveRiskControlWhitelistForTest(t)
	user := &model.User{
		Username: "risk-whitelist-admin-reject",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.UpdateOption(model.RiskControlUserWhitelistOptionKey, ""))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/1/risk_control_whitelist", map[string]any{
		"whitelisted": true,
	}, 1)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(user.Id)}}
	ctx.Set("role", common.RoleAdminUser)
	SetUserRiskControlWhitelist(ctx)

	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)
	require.False(t, setting.IsRiskControlWhitelistedUser(user.Id))
}

func TestSetUserRiskControlWhitelistNoopKeepsOption(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	preserveRiskControlWhitelistForTest(t)
	user := &model.User{
		Id:       1102,
		Username: "risk-whitelist-noop",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.UpdateOption(model.RiskControlUserWhitelistOptionKey, "1102"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/1102/risk_control_whitelist", map[string]any{
		"whitelisted": true,
	}, 1)
	ctx.Params = gin.Params{{Key: "id", Value: "1102"}}
	ctx.Set("role", common.RoleRootUser)
	SetUserRiskControlWhitelist(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	require.Equal(t, "1102", setting.RiskControlUserWhitelist)

	var option model.Option
	require.NoError(t, db.First(&option, "key = ?", model.RiskControlUserWhitelistOptionKey).Error)
	require.Equal(t, "1102", option.Value)
}

func TestSetUserRiskControlWhitelistRejectsMissingUser(t *testing.T) {
	_ = setupUserManageControllerTestDB(t)
	preserveRiskControlWhitelistForTest(t)
	require.NoError(t, model.UpdateOption(model.RiskControlUserWhitelistOptionKey, "1102"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/9999/risk_control_whitelist", map[string]any{
		"whitelisted": true,
	}, 1)
	ctx.Params = gin.Params{{Key: "id", Value: "9999"}}
	ctx.Set("role", common.RoleRootUser)
	SetUserRiskControlWhitelist(ctx)

	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)
	require.Equal(t, "1102", setting.RiskControlUserWhitelist)
}

func TestGetUsersIncludesRiskControlWhitelistState(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	preserveRiskControlWhitelistForTest(t)
	user := &model.User{
		Id:       1102,
		Username: "risk-whitelist-listed",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.UpdateOption(model.RiskControlUserWhitelistOptionKey, "1102"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/?p=1&page_size=10", nil, 1)
	ctx.Set("role", common.RoleRootUser)
	GetAllUsers(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	var page struct {
		Items []struct {
			Id                     int  `json:"id"`
			RiskControlWhitelisted bool `json:"risk_control_whitelisted"`
		} `json:"items"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &page))
	require.Len(t, page.Items, 1)
	require.Equal(t, 1102, page.Items[0].Id)
	require.True(t, page.Items[0].RiskControlWhitelisted)
}

func TestManageUserStatusChangeClearsTemporaryRiskRestoreMarker(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{
		Username: "temp-risk-clear",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusDisabled,
	}
	require.NoError(t, db.Create(user).Error)
	restoreAt := time.Now().Add(time.Hour)
	require.NoError(t, model.UpsertRiskUserState(&model.RiskUserState{
		UserId:        user.Id,
		State:         model.RiskStateFrozen,
		FrozenUntil:   &restoreAt,
		ReasonCode:    model.RiskSignalManualTempDisableUser,
		ReasonSummary: "temporary disable",
		UpdatedBy:     "admin:1",
	}))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id":     user.Id,
		"action": "enable",
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, common.UserStatusEnabled, refreshed.Status)

	state, err := model.GetRiskUserState(user.Id)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateClear, state.State)
	require.Equal(t, model.RiskSignalManualTempRestoreUser, state.ReasonCode)
	require.Nil(t, state.FrozenUntil)
	require.Contains(t, state.ReasonSummary, "管理员手动恢复临时停用账号")

	var event model.RiskEvent
	require.NoError(t, db.Where("user_id = ? AND source = ? AND signal = ?", user.Id, model.RiskSourceManual, model.RiskSignalManualTempRestoreUser).First(&event).Error)
	require.Equal(t, model.RiskActionNone, event.Action)
	require.Contains(t, event.MetadataJson, "admin:1")
}

func TestManageUserStatusChangeRecordsManualDisableRiskAudit(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{
		Username: "manual-risk-disable",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id":     user.Id,
		"action": "disable",
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Equal(t, common.UserStatusDisabled, refreshed.Status)

	state, err := model.GetRiskUserState(user.Id)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, model.RiskStateFrozen, state.State)
	require.Equal(t, model.RiskSignalManualDisableUser, state.ReasonCode)

	var event model.RiskEvent
	require.NoError(t, db.Where("user_id = ? AND source = ? AND signal = ?", user.Id, model.RiskSourceManual, model.RiskSignalManualDisableUser).First(&event).Error)
	require.Equal(t, model.RiskActionDisableUser, event.Action)
	require.Contains(t, event.MetadataJson, "admin:1")
}

func TestManageUserEnableClearsProviderRestriction(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{
		Username: "provider-restricted-enable",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusDisabled,
	}
	require.NoError(t, db.Create(user).Error)
	expiresAt := time.Now().Add(24 * time.Hour)
	require.NoError(t, model.UpsertRiskProviderState(&model.RiskProviderState{
		UserId:        user.Id,
		Provider:      model.RiskProviderOpenAI,
		Scope:         model.RiskProviderScopeProvider,
		ScopeValue:    model.RiskProviderOpenAI,
		State:         model.RiskStateRestricted,
		ReasonCode:    model.RiskSignalPolicyViolation,
		ReasonSummary: "Repeated upstream policy violations reached restrict threshold",
		ExpiresAt:     &expiresAt,
		UpdatedBy:     "risk-control:auto",
	}))

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id":     user.Id,
		"action": "enable",
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	providerState, err := model.GetRiskProviderState(user.Id, model.RiskProviderOpenAI, model.RiskProviderScopeProvider, model.RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, providerState)
	require.Equal(t, model.RiskStateClear, providerState.State)
	require.False(t, model.IsRiskProviderStateActive(providerState))
	require.Nil(t, providerState.ExpiresAt)
	require.Equal(t, model.RiskSignalManualUnrestrict, providerState.ReasonCode)
	require.Equal(t, "admin:1", providerState.UpdatedBy)

	var event model.RiskEvent
	require.NoError(t, db.Where("user_id = ? AND source = ? AND signal = ?", user.Id, model.RiskSourceManual, model.RiskSignalManualEnableUser).First(&event).Error)
	require.Contains(t, event.MetadataJson, `"unrestricted_providers":1`)
}

func TestSetUserInviterUpdatesRelationshipAndCounts(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	oldInviter := &model.User{
		Username: "old-inviter",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCount: 1,
		AffCode:  "old1",
	}
	newInviter := &model.User{
		Username: "new-inviter",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "new1",
	}
	target := &model.User{
		Username: "target-invitee",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "tgt1",
	}
	require.NoError(t, db.Create(oldInviter).Error)
	require.NoError(t, db.Create(newInviter).Error)
	target.InviterId = oldInviter.Id
	require.NoError(t, db.Create(target).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/"+strconv.Itoa(target.Id)+"/inviter", map[string]any{
		"inviter_id": newInviter.Id,
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = append(ctx.Params, gin.Param{Key: "id", Value: strconv.Itoa(target.Id)})
	SetUserInviter(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)

	var refreshedTarget model.User
	require.NoError(t, db.First(&refreshedTarget, target.Id).Error)
	require.Equal(t, newInviter.Id, refreshedTarget.InviterId)

	var refreshedOld model.User
	require.NoError(t, db.First(&refreshedOld, oldInviter.Id).Error)
	require.Equal(t, 0, refreshedOld.AffCount)

	var refreshedNew model.User
	require.NoError(t, db.First(&refreshedNew, newInviter.Id).Error)
	require.Equal(t, 1, refreshedNew.AffCount)
}

func TestSetUserInviterRejectsSelfInvite(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{
		Username: "self-invite",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "self",
	}
	require.NoError(t, db.Create(user).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/"+strconv.Itoa(user.Id)+"/inviter", map[string]any{
		"inviter_id": user.Id,
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = append(ctx.Params, gin.Param{Key: "id", Value: strconv.Itoa(user.Id)})
	SetUserInviter(ctx)

	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	require.Zero(t, refreshed.InviterId)
}

func TestResolveNewUserExperienceQuotaValidation(t *testing.T) {
	prevQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		common.QuotaPerUnit = prevQuotaPerUnit
	})

	quota, amountUSD, err := resolveNewUserExperienceQuota(ManageRequest{Amount: 5})
	require.NoError(t, err)
	require.Equal(t, 2500000, quota)
	require.Equal(t, 5.0, amountUSD)

	quota, amountUSD, err = resolveNewUserExperienceQuota(ManageRequest{Value: 500000})
	require.NoError(t, err)
	require.Equal(t, 500000, quota)
	require.Equal(t, 1.0, amountUSD)

	_, _, err = resolveNewUserExperienceQuota(ManageRequest{Amount: 0})
	require.Error(t, err)

	_, _, err = resolveNewUserExperienceQuota(ManageRequest{Amount: math.Inf(1)})
	require.Error(t, err)

	_, _, err = resolveNewUserExperienceQuota(ManageRequest{Value: int(model.MaxSingleQuotaIncrease) + 1})
	require.Error(t, err)

	common.QuotaPerUnit = 0
	_, _, err = resolveNewUserExperienceQuota(ManageRequest{Amount: 5})
	require.Error(t, err)
}

func TestManageUserGrantNewUserQuotaCanTargetEnterpriseWallet(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{Username: "enterprise-new-user-grant", Email: "enterprise-grant@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 100}
	require.NoError(t, db.Create(user).Error)

	var notice model.ActivityRewardNotification
	model.ActivityRewardNotifyHook = func(n model.ActivityRewardNotification) { notice = n }

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{
		"id": user.Id, "action": "grant_new_user_quota", "value": 500000, "market": model.WalletMarketEnterprise,
	}, 99)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	domestic, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketDomestic)
	require.NoError(t, err)
	enterprise, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 100, domestic.Quota)
	require.Equal(t, 500000, enterprise.Quota)
	require.Equal(t, "新用户体验额度已到账", notice.Title)
	require.Equal(t, model.WalletMarketEnterprise, notice.Market)
	require.Equal(t, "你已获得 ¥1.00 体验额度，可用于创作。", notice.Content)
	var audit model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", user.Id, model.LogTypeSystem).First(&audit).Error)
	require.Contains(t, audit.Content, "market=enterprise")
}

func TestManageUserGrantRejectsUnknownMarketWithoutCredit(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	user := &model.User{Username: "unknown-grant", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 123}
	require.NoError(t, db.Create(user).Error)
	ctx, w := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", map[string]any{"id": user.Id, "action": "grant_new_user_quota", "value": 500000, "market": "entprise"}, 99)
	ctx.Set("role", common.RoleRootUser)
	ManageUser(ctx)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.NoError(t, db.First(user, user.Id).Error)
	require.Equal(t, 123, user.Quota)
	var n int64
	require.NoError(t, db.Model(&model.UserWallet{}).Count(&n).Error)
	require.Zero(t, n)
}

// A soft-deleted old inviter is exactly the dangling reference an operator is
// repairing, so the reassignment must go through. The previous implementation
// read the old inviter's row with the default scope inside the transaction and
// answered "record not found" instead — on every engine, SQLite included.
func TestSetUserInviterRepairsADanglingSoftDeletedInviter(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	oldInviter := &model.User{
		Username: "soft-deleted-inviter",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "sdel",
	}
	newInviter := &model.User{
		Username: "repair-target-inviter",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "rpr1",
	}
	target := &model.User{
		Username: "dangling-invitee",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "dng1",
	}
	require.NoError(t, db.Create(oldInviter).Error)
	require.NoError(t, db.Create(newInviter).Error)
	target.InviterId = oldInviter.Id
	require.NoError(t, db.Create(target).Error)
	require.NoError(t, oldInviter.Delete())

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/"+strconv.Itoa(target.Id)+"/inviter", map[string]any{
		"inviter_id": newInviter.Id,
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = append(ctx.Params, gin.Param{Key: "id", Value: strconv.Itoa(target.Id)})
	SetUserInviter(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "a soft-deleted old inviter must not block the repair: %s", response.Message)

	var refreshedTarget model.User
	require.NoError(t, db.First(&refreshedTarget, target.Id).Error)
	require.Equal(t, newInviter.Id, refreshedTarget.InviterId)
}

// A soft-deleted account must not become a new inviter, and the refusal must
// leave the relationship untouched.
func TestSetUserInviterRejectsASoftDeletedNewInviter(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	currentInviter := &model.User{
		Username: "current-inviter",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "cur1",
	}
	deletedCandidate := &model.User{
		Username: "deleted-candidate",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "del1",
	}
	target := &model.User{
		Username: "protected-invitee",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		AffCode:  "prt1",
	}
	require.NoError(t, db.Create(currentInviter).Error)
	require.NoError(t, db.Create(deletedCandidate).Error)
	target.InviterId = currentInviter.Id
	require.NoError(t, db.Create(target).Error)
	require.NoError(t, deletedCandidate.Delete())

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/"+strconv.Itoa(target.Id)+"/inviter", map[string]any{
		"inviter_id": deletedCandidate.Id,
	}, 1)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = append(ctx.Params, gin.Param{Key: "id", Value: strconv.Itoa(target.Id)})
	SetUserInviter(ctx)

	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success, "a soft-deleted account must not be accepted as an inviter")

	var refreshedTarget model.User
	require.NoError(t, db.First(&refreshedTarget, target.Id).Error)
	require.Equal(t, currentInviter.Id, refreshedTarget.InviterId, "a refused reassignment must change nothing")
}
