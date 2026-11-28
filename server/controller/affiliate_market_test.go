package controller

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupAffiliateMarketControllerTest(t *testing.T) *gin.Context {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AffiliateWallet{},
		&model.AffiliateRateOverride{},
		&model.AffiliateOrderFreeze{},
		&model.AffiliateAward{},
		&model.AffiliateClawback{},
		&model.AffiliateLedger{},
		&model.AffiliateTransfer{},
		&model.AffiliateWithdrawal{},
		&model.TopUp{},
		&model.PaymentTransaction{},
		&model.PaymentEvent{},
		&model.Log{},
		&model.AffiliateAdminRefundFact{},
	))
	prevUnit := common.QuotaPerUnit
	prevGlobal := common.QuotaForInviterRateGlobal
	common.QuotaPerUnit = 500_000
	common.QuotaForInviterRateGlobal = 0.10
	t.Cleanup(func() {
		common.QuotaPerUnit = prevUnit
		common.QuotaForInviterRateGlobal = prevGlobal
	})
	return nil
}

func TestAffiliateSummaryAndTransferHonorSiteMarket(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	inviter := &model.User{Username: "ctrl-inviter", AffCode: "CINV", Status: common.UserStatusEnabled, AffQuota: 800_000}
	invitee := &model.User{Username: "ctrl-invitee", AffCode: "CINV2", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(inviter).Error)
	invitee.InviterId = inviter.Id
	require.NoError(t, model.DB.Create(invitee).Error)
	require.NoError(t, model.DB.Create(&model.AffiliateWallet{
		UserID: inviter.Id, Market: model.WalletMarketGlobal, AffQuota: 1_000_000, AffHistory: 1_000_000,
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/aff/summary", nil, inviter.Id)
	ctx.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketGlobal})
	GetAffiliateSummary(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data map[string]any
	require.NoError(t, common.Unmarshal(response.Data, &data))
	require.Equal(t, "global", data["market"])
	require.Equal(t, "USD", data["currency"])
	require.EqualValues(t, 1_000_000, data["aff_quota"])
	require.EqualValues(t, 0, data["invite_bonus"])

	domesticCtx, domesticRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/aff/summary", nil, inviter.Id)
	domesticCtx.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketDomestic})
	GetAffiliateSummary(domesticCtx)
	domesticResp := decodeAPIResponse(t, domesticRecorder)
	require.True(t, domesticResp.Success, domesticResp.Message)
	var domesticData map[string]any
	require.NoError(t, common.Unmarshal(domesticResp.Data, &domesticData))
	require.EqualValues(t, 800_000, domesticData["aff_quota"])

	transferCtx, transferRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/aff_transfer", map[string]any{"quota": 500_000}, inviter.Id)
	transferCtx.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketGlobal})
	TransferAffQuota(transferCtx)
	transferResp := decodeAPIResponse(t, transferRecorder)
	require.True(t, transferResp.Success, transferResp.Message)
	globalWallet, err := model.GetUserQuotaForMarket(inviter.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 500_000, globalWallet)
	var fresh model.User
	require.NoError(t, model.DB.First(&fresh, inviter.Id).Error)
	require.Equal(t, 800_000, fresh.AffQuota)
	require.Equal(t, 0, fresh.Quota)
}

func TestSetUserAffRateMarketDoesNotCopyDomesticOverride(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	admin := &model.User{Username: "ctrl-admin", AffCode: "CADM", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	target := &model.User{Username: "ctrl-target", AffCode: "CTGT", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(admin).Error)
	require.NoError(t, model.DB.Create(target).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/"+strconv.Itoa(target.Id)+"/aff_rate", map[string]any{
		"rate": 0.3, "market": "global",
	}, admin.Id)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	ctx.Set("role", common.RoleAdminUser)
	SetUserAffRate(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)

	resolvedGlobal, err := model.ResolveAffiliateRate(target.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.InDelta(t, 0.3, resolvedGlobal.Rate, 1e-9)
	resolvedDomestic, err := model.ResolveAffiliateRate(target.Id, model.WalletMarketDomestic)
	require.NoError(t, err)
	require.InDelta(t, common.QuotaForInviterRate, resolvedDomestic.Rate, 1e-9)
	require.False(t, resolvedDomestic.Overridden)
}

func TestAdminWithdrawalRejectsWrongMarketAndDuplicate(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	admin := &model.User{Username: "wd-admin", AffCode: "WADM", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	target := &model.User{Username: "wd-target", AffCode: "WTGT", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffQuota: 100_000}
	require.NoError(t, model.DB.Create(admin).Error)
	require.NoError(t, model.DB.Create(target).Error)
	require.NoError(t, model.DB.Create(&model.AffiliateWallet{
		UserID: target.Id, Market: model.WalletMarketEnterprise, AffQuota: 500_000, AffHistory: 500_000,
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", map[string]any{
		"quota": 500_000, "remark": "enterprise settlement", "market": "enterprise",
	}, admin.Id)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	ctx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateWithdrawal(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)

	dupCtx, dupRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", map[string]any{
		"quota": 500_000, "remark": "replay", "market": "enterprise",
	}, admin.Id)
	dupCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	dupCtx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateWithdrawal(dupCtx)
	dupResp := decodeAPIResponse(t, dupRecorder)
	require.False(t, dupResp.Success)

	wrongCtx, wrongRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", map[string]any{
		"quota": 500_000, "remark": "nope", "market": "moon",
	}, admin.Id)
	wrongCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	wrongCtx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateWithdrawal(wrongCtx)
	wrongResp := decodeAPIResponse(t, wrongRecorder)
	require.False(t, wrongResp.Success)

	var fresh model.User
	require.NoError(t, model.DB.First(&fresh, target.Id).Error)
	require.Equal(t, 100_000, fresh.AffQuota)
}

func TestAdminWithdrawalSameKeyReplaysWhenBalanceRemains(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	admin := &model.User{Username: "wd-idemp-admin", AffCode: "WIAD", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	target := &model.User{Username: "wd-idemp-target", AffCode: "WITG", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffQuota: 2_000_000}
	require.NoError(t, model.DB.Create(admin).Error)
	require.NoError(t, model.DB.Create(target).Error)

	body := map[string]any{
		"quota": 500_000, "remark": "same request", "market": "domestic",
		"idempotency_key": "aff-withdraw-replay-0001",
	}
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", body, admin.Id)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	ctx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateWithdrawal(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	dupCtx, dupRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", body, admin.Id)
	dupCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	dupCtx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateWithdrawal(dupCtx)
	require.True(t, decodeAPIResponse(t, dupRecorder).Success)

	conflictCtx, conflictRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", map[string]any{
		"quota": 1_000_000, "remark": "same request", "market": "domestic",
		"idempotency_key": "aff-withdraw-replay-0001",
	}, admin.Id)
	conflictCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	conflictCtx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateWithdrawal(conflictCtx)
	require.False(t, decodeAPIResponse(t, conflictRecorder).Success)

	var count int64
	require.NoError(t, model.DB.Model(&model.AffiliateWithdrawal{}).Where("user_id = ?", target.Id).Count(&count).Error)
	require.EqualValues(t, 1, count)
	var fresh model.User
	require.NoError(t, model.DB.First(&fresh, target.Id).Error)
	require.Equal(t, 1_500_000, fresh.AffQuota)
}

func TestAdminWithdrawalDistinctKeysConcurrent(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	admin := &model.User{Username: "wd-conc-admin", AffCode: "WCAD", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	target := &model.User{Username: "wd-conc-target", AffCode: "WCTG", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffQuota: 2_000_000}
	require.NoError(t, model.DB.Create(admin).Error)
	require.NoError(t, model.DB.Create(target).Error)

	if sqlDB, err := model.DB.DB(); err == nil {
		sqlDB.SetMaxOpenConns(4)
	}
	keys := []string{"aff-withdraw-conc-0001", "aff-withdraw-conc-0002"}
	var wg sync.WaitGroup
	success := make([]bool, len(keys))
	for i, key := range keys {
		wg.Add(1)
		go func(idx int, idempotencyKey string) {
			defer wg.Done()
			for attempt := 0; attempt < 8; attempt++ {
				ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+strconv.Itoa(target.Id)+"/aff_withdraw", map[string]any{
					"quota": 500_000, "remark": "distinct", "market": "domestic",
					"idempotency_key": idempotencyKey,
				}, admin.Id)
				ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
				ctx.Set("role", common.RoleAdminUser)
				AdminCreateAffiliateWithdrawal(ctx)
				resp := decodeAPIResponse(t, recorder)
				if resp.Success {
					success[idx] = true
					return
				}
				if !strings.Contains(strings.ToLower(resp.Message), "lock") &&
					!strings.Contains(strings.ToLower(resp.Message), "deadlock") {
					return
				}
				time.Sleep(time.Duration(5*(attempt+1)) * time.Millisecond)
			}
		}(i, key)
	}
	wg.Wait()
	require.True(t, success[0])
	require.True(t, success[1])
	var count int64
	require.NoError(t, model.DB.Model(&model.AffiliateWithdrawal{}).Where("user_id = ?", target.Id).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestTransferSameKeyReplaysAndDistinctKeysCreateTwo(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	user := &model.User{Username: "tr-idemp", AffCode: "TRID", Status: common.UserStatusEnabled, AffQuota: 2_000_000}
	require.NoError(t, model.DB.Create(user).Error)

	body := map[string]any{"quota": 500_000, "idempotency_key": "aff-transfer-replay-0001"}
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/aff_transfer", body, user.Id)
	ctx.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketDomestic})
	TransferAffQuota(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	dupCtx, dupRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/aff_transfer", body, user.Id)
	dupCtx.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketDomestic})
	TransferAffQuota(dupCtx)
	require.True(t, decodeAPIResponse(t, dupRecorder).Success)

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/aff_transfer", map[string]any{
		"quota": 500_000, "idempotency_key": "aff-transfer-replay-0002",
	}, user.Id)
	otherCtx.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketDomestic})
	TransferAffQuota(otherCtx)
	require.True(t, decodeAPIResponse(t, otherRecorder).Success)

	var count int64
	require.NoError(t, model.DB.Model(&model.AffiliateTransfer{}).Where("user_id = ?", user.Id).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestAdminRecordAffiliateRefundFactRejectsStripe(t *testing.T) {
	_ = setupAffiliateMarketControllerTest(t)
	admin := &model.User{Username: "rf-admin", AffCode: "RFAD", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(admin).Error)
	order := &model.TopUp{
		UserId: admin.Id, Amount: 10, Money: 10, TradeNo: "global_stripe_rf",
		PaymentMethod: "stripe", Status: common.TopUpStatusSuccess,
		ProductType: "global_credit", CompleteTime: common.GetTimestamp(),
	}
	require.NoError(t, model.DB.Create(order).Error)
	require.NoError(t, model.DB.Create(&model.PaymentTransaction{
		UserID: admin.Id, TopUpID: order.Id, Provider: "stripe", Market: "global",
		SiteVariant: "global", PricebookID: "global_usd_v1", ProductID: "global-credit-20",
		PaymentCurrency: "USD", PaymentAmountMinor: 1000, QuotaGranted: 5_000_000,
		Status: model.PaymentStatusPaid,
	}).Error)
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/topup/"+order.TradeNo+"/refund_fact", map[string]any{
		"refund_amount": 5, "reason": "should reject stripe", "idempotency_key": "admin-refund-stripe-0001",
	}, admin.Id)
	ctx.Params = gin.Params{{Key: "trade_no", Value: order.TradeNo}}
	ctx.Set("role", common.RoleAdminUser)
	AdminRecordAffiliateRefundFact(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)
}
