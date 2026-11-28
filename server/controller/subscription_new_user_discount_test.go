package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupNewUserSubscriptionDiscountTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	prevUsingSQLite := common.UsingSQLite
	prevUsingMySQL := common.UsingMySQL
	prevUsingPostgreSQL := common.UsingPostgreSQL
	prevRedisEnabled := common.RedisEnabled
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevNewUserDiscountSetting := *operation_setting.GetSubscriptionNewUserDiscountSetting()

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	*operation_setting.GetSubscriptionNewUserDiscountSetting() = operation_setting.SubscriptionNewUserDiscountSetting{
		Enabled:    true,
		Discount:   operation_setting.DefaultSubscriptionNewUserDiscountRate,
		WindowDays: operation_setting.DefaultSubscriptionNewUserDiscountWindowDays,
	}

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.TopUp{},
		&model.UserSubscription{},
		&model.AnalyticsEvent{},
		&model.AnalyticsUserAttribution{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, model.EnsureSQLiteSubscriptionTables())

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		*operation_setting.GetSubscriptionNewUserDiscountSetting() = prevNewUserDiscountSetting
		common.UsingSQLite = prevUsingSQLite
		common.UsingMySQL = prevUsingMySQL
		common.UsingPostgreSQL = prevUsingPostgreSQL
		common.RedisEnabled = prevRedisEnabled
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func createNewUserDiscountFixture(t *testing.T, db *gorm.DB, registeredAt int64) (*model.User, *model.SubscriptionPlan) {
	t.Helper()
	user := &model.User{
		Username: "new-user-sub-discount",
		Password: "x",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.AnalyticsUserAttribution{
		UserID:       user.Id,
		RegisteredAt: registeredAt,
		LastEventAt:  registeredAt,
	}).Error)
	plan := &model.SubscriptionPlan{
		Title:             "新人会员",
		PriceAmount:       100,
		Currency:          "USD",
		RenewalDiscount:   0.95,
		QuarterlyDiscount: 0.9,
		DurationUnit:      model.SubscriptionDurationMonth,
		DurationValue:     1,
		Enabled:           true,
		TotalAmount:       1000,
	}
	require.NoError(t, db.Create(plan).Error)
	return user, plan
}

func newUserDiscountWindowSecondsForTest() int64 {
	return operation_setting.GetSubscriptionNewUserDiscountSetting().Normalized().WindowSeconds()
}

func TestBuildSubscriptionPurchaseQuoteAppliesNewUserDiscount(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-3600)

	quote, err := buildSubscriptionPurchaseQuote(user.Id, plan, model.SubscriptionBillingCycleMonthly)

	require.NoError(t, err)
	require.False(t, quote.IsRenewal)
	require.True(t, quote.NewUserDiscountApplied)
	require.InDelta(t, 90, quote.PriceAmount, 0.000001)
	require.InDelta(t, 0.9, quote.AppliedDiscount, 0.000001)
	require.Equal(t, now-3600+newUserDiscountWindowSecondsForTest(), quote.NewUserDiscountExpiresAt)
}

func TestBuildSubscriptionPurchaseQuoteDoesNotApplyNewUserDiscountAfterSubscriptionPurchase(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-3600)
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:             user.Id,
		PlanId:             plan.Id,
		Money:              90,
		TradeNo:            "new-user-discount-used",
		Status:             common.TopUpStatusSuccess,
		CompleteTime:       now - 120,
		AppliedDiscount:    0.9,
		BillingCycle:       model.SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)

	quote, err := buildSubscriptionPurchaseQuote(user.Id, plan, model.SubscriptionBillingCycleMonthly)

	require.NoError(t, err)
	require.False(t, quote.NewUserDiscountApplied)
	require.InDelta(t, 100, quote.PriceAmount, 0.000001)
	require.InDelta(t, 1, quote.AppliedDiscount, 0.000001)
}

func TestBuildSubscriptionPurchaseQuoteStillAppliesNewUserDiscountAfterTopup(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-3600)
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        user.Id,
		Amount:        100,
		Money:         100,
		TradeNo:       "new-user-discount-topup-used",
		PaymentMethod: "alipay",
		CreateTime:    now - 180,
		CompleteTime:  now - 120,
		Status:        common.TopUpStatusSuccess,
	}).Error)

	quote, err := buildSubscriptionPurchaseQuote(user.Id, plan, model.SubscriptionBillingCycleMonthly)

	require.NoError(t, err)
	require.True(t, quote.NewUserDiscountApplied)
	require.InDelta(t, 90, quote.PriceAmount, 0.000001)
	require.InDelta(t, 0.9, quote.AppliedDiscount, 0.000001)
}

func TestBuildSubscriptionPurchaseQuoteDoesNotApplyNewUserDiscountAfterUserSubscriptionRecord(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-3600)
	require.NoError(t, db.Create(&model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: plan.TotalAmount,
		StartTime:   now - 7200,
		EndTime:     now - 120,
		Status:      "expired",
		Source:      "order",
	}).Error)

	quote, err := buildSubscriptionPurchaseQuote(user.Id, plan, model.SubscriptionBillingCycleMonthly)

	require.NoError(t, err)
	require.False(t, quote.NewUserDiscountApplied)
	require.InDelta(t, 100, quote.PriceAmount, 0.000001)
	require.InDelta(t, 1, quote.AppliedDiscount, 0.000001)
}

func TestBuildSubscriptionPurchaseQuoteDoesNotApplyExpiredNewUserDiscount(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-newUserDiscountWindowSecondsForTest()-1)

	quote, err := buildSubscriptionPurchaseQuote(user.Id, plan, model.SubscriptionBillingCycleMonthly)

	require.NoError(t, err)
	require.False(t, quote.NewUserDiscountApplied)
	require.InDelta(t, 100, quote.PriceAmount, 0.000001)
	require.InDelta(t, 1, quote.AppliedDiscount, 0.000001)
}

func TestBuildSubscriptionPurchaseQuoteUsesConfiguredNewUserDiscount(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	*operation_setting.GetSubscriptionNewUserDiscountSetting() = operation_setting.SubscriptionNewUserDiscountSetting{
		Enabled:    true,
		Discount:   0.8,
		WindowDays: 3,
	}
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-3600)

	quote, err := buildSubscriptionPurchaseQuote(user.Id, plan, model.SubscriptionBillingCycleMonthly)

	require.NoError(t, err)
	require.True(t, quote.NewUserDiscountApplied)
	require.InDelta(t, 80, quote.PriceAmount, 0.000001)
	require.InDelta(t, 0.8, quote.AppliedDiscount, 0.000001)
	require.Equal(t, now-3600+3*24*60*60, quote.NewUserDiscountExpiresAt)
}

func TestGetSubscriptionPlansIncludesNewUserDiscountDTO(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, _ := createNewUserDiscountFixture(t, db, now-3600)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/subscription/plans", nil, user.Id)
	GetSubscriptionPlans(ctx)

	var response struct {
		Success bool                  `json:"success"`
		Data    []SubscriptionPlanDTO `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data, 1)
	dto := response.Data[0]
	require.True(t, dto.NewUserDiscountAvailable)
	require.InDelta(t, 0.9, dto.NewUserDiscount, 0.000001)
	require.InDelta(t, 90, dto.NewUserDiscountPriceAmount, 0.000001)
	require.InDelta(t, 243, dto.NewUserDiscountQuarterlyPriceAmount, 0.000001)
	require.Equal(t, now-3600+newUserDiscountWindowSecondsForTest(), dto.NewUserDiscountExpiresAt)
}

func TestGetSubscriptionPlansHidesNewUserDiscountAfterUserSubscriptionRecord(t *testing.T) {
	db := setupNewUserSubscriptionDiscountTestDB(t)
	now := common.GetTimestamp()
	user, plan := createNewUserDiscountFixture(t, db, now-3600)
	require.NoError(t, db.Create(&model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: plan.TotalAmount,
		StartTime:   now - 7200,
		EndTime:     now - 120,
		Status:      "expired",
		Source:      "order",
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/subscription/plans", nil, user.Id)
	GetSubscriptionPlans(ctx)

	var response struct {
		Success bool                  `json:"success"`
		Data    []SubscriptionPlanDTO `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data, 1)
	require.False(t, response.Data[0].NewUserDiscountAvailable)
	require.Zero(t, response.Data[0].NewUserDiscount)
	require.Zero(t, response.Data[0].NewUserDiscountPriceAmount)
}
