package model

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func useSubscriptionSQLiteTestDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	previousDB := DB
	previousLogDB := LOG_DB
	previousSQLite := common.UsingSQLite
	previousMySQL := common.UsingMySQL
	previousPostgreSQL := common.UsingPostgreSQL
	DB = db
	LOG_DB = db
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	t.Cleanup(func() {
		DB = previousDB
		LOG_DB = previousLogDB
		common.UsingSQLite = previousSQLite
		common.UsingMySQL = previousMySQL
		common.UsingPostgreSQL = previousPostgreSQL
	})
}

func seedLegacySubscriptionSQLiteSchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`CREATE TABLE subscription_plans (
id integer,
title varchar(128) NOT NULL,
subtitle varchar(255) DEFAULT '',
price_amount decimal(10,6) NOT NULL,
currency varchar(8) NOT NULL DEFAULT 'USD',
duration_unit varchar(16) NOT NULL DEFAULT 'month',
duration_value integer NOT NULL DEFAULT 1,
custom_seconds bigint NOT NULL DEFAULT 0,
enabled numeric DEFAULT 1,
sort_order integer DEFAULT 0,
stripe_price_id varchar(128) DEFAULT '',
creem_product_id varchar(128) DEFAULT '',
max_purchase_per_user integer DEFAULT 0,
upgrade_group varchar(64) DEFAULT '',
total_amount bigint NOT NULL DEFAULT 0,
quota_reset_period varchar(16) DEFAULT 'never',
quota_reset_custom_seconds bigint DEFAULT 0,
created_at bigint,
updated_at bigint,
max_total_purchases bigint DEFAULT 0,
current_sales_count bigint DEFAULT 0,
renewal_discount decimal(5,4) NOT NULL DEFAULT 1,
PRIMARY KEY (id)
)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE subscription_orders (
id integer,
user_id integer,
plan_id integer,
money real,
trade_no varchar(255) UNIQUE,
payment_method varchar(50),
status text,
create_time integer,
complete_time integer,
provider_payload text,
is_renewal numeric DEFAULT false,
renewal_subscription_id integer,
renewal_base_end_time integer,
applied_discount decimal(5,4) NOT NULL DEFAULT 1.000000,
PRIMARY KEY (id)
)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO subscription_plans (id, title, price_amount, currency, renewal_discount) VALUES (1, 'legacy', 22.024491, 'USD', 0.95)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO subscription_orders (id, user_id, plan_id, money, trade_no, status, applied_discount) VALUES (1, 42, 1, 22.024491, 'legacy-trade', 'success', 0.95)`).Error)
}

func assertLegacySubscriptionSQLiteSchemaRepaired(t *testing.T, db *gorm.DB) {
	t.Helper()
	var tableSQL []string
	require.NoError(t, db.Raw(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name IN ('subscription_plans', 'subscription_orders')`).Scan(&tableSQL).Error)
	require.NotContains(t, strings.Join(tableSQL, "\n"), "decimal(")

	var uniqueTradeNoIndexes int
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM pragma_index_list('subscription_orders') WHERE name = 'idx_subscription_orders_trade_no' AND "unique" = 1`).Scan(&uniqueTradeNoIndexes).Error)
	require.Equal(t, 1, uniqueTradeNoIndexes)

	var plan SubscriptionPlan
	require.NoError(t, db.First(&plan, 1).Error)
	require.InDelta(t, 22.024491, plan.PriceAmount, 0.000001)
	require.InDelta(t, 0.95, plan.RenewalDiscount, 0.000001)
	require.InDelta(t, 0.9, plan.QuarterlyDiscount, 0.000001)

	var order SubscriptionOrder
	require.NoError(t, db.First(&order, 1).Error)
	require.InDelta(t, 22.024491, order.Money, 0.000001)
	require.InDelta(t, 0.95, order.AppliedDiscount, 0.000001)
	require.Equal(t, SubscriptionBillingCycleMonthly, order.NormalizedBillingCycle())
	require.Equal(t, 1, order.NormalizedDurationMultiplier())
}

func TestSubscriptionDecimalTagsPreserveCrossDatabasePrecision(t *testing.T) {
	planType := reflect.TypeOf(SubscriptionPlan{})
	priceAmount, ok := planType.FieldByName("PriceAmount")
	require.True(t, ok)
	require.Contains(t, string(priceAmount.Tag), `gorm:"type:decimal(10,6);not null;default:0"`)

	renewalDiscount, ok := planType.FieldByName("RenewalDiscount")
	require.True(t, ok)
	require.Contains(t, string(renewalDiscount.Tag), `gorm:"type:decimal(5,4);not null;default:1"`)

	quarterlyDiscount, ok := planType.FieldByName("QuarterlyDiscount")
	require.True(t, ok)
	require.Contains(t, string(quarterlyDiscount.Tag), `gorm:"type:decimal(5,4);not null;default:0.9"`)

	orderType := reflect.TypeOf(SubscriptionOrder{})
	appliedDiscount, ok := orderType.FieldByName("AppliedDiscount")
	require.True(t, ok)
	require.Contains(t, string(appliedDiscount.Tag), `gorm:"type:decimal(5,4);not null;default:1"`)

	billingCycle, ok := orderType.FieldByName("BillingCycle")
	require.True(t, ok)
	require.Contains(t, string(billingCycle.Tag), `gorm:"type:varchar(16);not null;default:'monthly';index"`)

	durationMultiplier, ok := orderType.FieldByName("DurationMultiplier")
	require.True(t, ok)
	require.Contains(t, string(durationMultiplier.Tag), `gorm:"type:int;not null;default:1"`)
}

func TestSubscriptionSQLiteTablesUseSafeTypes(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	useSubscriptionSQLiteTestDB(t, db)

	require.NoError(t, EnsureSQLiteSubscriptionTables())

	var tableSQL []string
	require.NoError(t, db.Raw(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name IN ('subscription_plans', 'subscription_orders')`).Scan(&tableSQL).Error)
	schema := strings.Join(tableSQL, "\n")
	require.NotContains(t, schema, "decimal(")
	require.Contains(t, schema, "price_amount")
	require.Contains(t, schema, "renewal_discount")
	require.Contains(t, schema, "quarterly_discount")
	require.Contains(t, schema, "applied_discount")
	require.Contains(t, schema, "billing_cycle")
	require.Contains(t, schema, "duration_multiplier")
}

func TestSubscriptionSQLiteLegacyDecimalSchemaIsRepairedBeforeMigrate(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	useSubscriptionSQLiteTestDB(t, db)

	seedLegacySubscriptionSQLiteSchema(t, db)

	require.NoError(t, migrateDB())
	assertLegacySubscriptionSQLiteSchemaRepaired(t, db)
}

func TestSubscriptionSQLiteLegacyDecimalSchemaIsRepairedBeforeFastMigrate(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	useSubscriptionSQLiteTestDB(t, db)

	seedLegacySubscriptionSQLiteSchema(t, db)

	require.NoError(t, migrateDBFast())
	assertLegacySubscriptionSQLiteSchemaRepaired(t, db)
}

func resetSubscriptionPurchaseLimitTables(t *testing.T) {
	t.Helper()
	cleanup := func() {
		DB.Exec("DELETE FROM logs")
		DB.Exec("DELETE FROM top_ups")
		DB.Exec("DELETE FROM subscription_orders")
		DB.Exec("DELETE FROM user_subscriptions")
		DB.Exec("DELETE FROM subscription_plans")
		DB.Exec("DELETE FROM users")
	}
	cleanup()
	t.Cleanup(cleanup)
}

func TestSubscriptionPurchaseLimitIgnoresExpiredSubscriptions(t *testing.T) {
	resetSubscriptionPurchaseLimitTables(t)

	user := &User{
		Username: "sub_limit_renew_user",
		AffCode:  "sub_limit_renew_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:              "精选会员",
		PriceAmount:        150,
		Currency:           "CNY",
		DurationUnit:       SubscriptionDurationMonth,
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        10,
		MaxPurchasePerUser: 1,
	}
	require.NoError(t, DB.Create(plan).Error)

	now := common.GetTimestamp()
	require.NoError(t, DB.Create(&UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 10,
		AmountUsed:  3,
		StartTime:   now - 40*24*3600,
		EndTime:     now - 10*24*3600,
		Status:      "expired",
		Source:      "test",
	}).Error)

	count, err := CountActiveUserSubscriptionsByPlan(user.Id, plan.Id)
	require.NoError(t, err)
	require.EqualValues(t, 0, count)

	err = DB.Transaction(func(tx *gorm.DB) error {
		_, createErr := CreateUserSubscriptionFromPlanTx(tx, user.Id, plan, "renewal")
		return createErr
	})
	require.NoError(t, err)

	count, err = CountActiveUserSubscriptionsByPlan(user.Id, plan.Id)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	err = DB.Transaction(func(tx *gorm.DB) error {
		_, createErr := CreateUserSubscriptionFromPlanTx(tx, user.Id, plan, "renewal")
		return createErr
	})
	require.ErrorContains(t, err, "已达到该套餐购买上限")
}

func TestSubscriptionRenewalExtendsActiveSubscriptionWithDiscount(t *testing.T) {
	resetSubscriptionPurchaseLimitTables(t)

	user := &User{
		Username: "sub_renew_active_user",
		AffCode:  "sub_renew_active_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:              "精选会员",
		PriceAmount:        150,
		RenewalDiscount:    0.95,
		Currency:           "CNY",
		DurationUnit:       SubscriptionDurationMonth,
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        10,
		MaxPurchasePerUser: 1,
		CurrentSalesCount:  1,
		QuotaResetPeriod:   SubscriptionResetDaily,
	}
	require.NoError(t, DB.Create(plan).Error)

	now := common.GetTimestamp()
	originalEnd := now + 5*24*3600
	nextReset := now + 3600
	sub := &UserSubscription{
		UserId:               user.Id,
		PlanId:               plan.Id,
		AmountTotal:          10,
		AmountUsed:           7,
		StartTime:            now - 10*24*3600,
		EndTime:              originalEnd,
		Status:               "active",
		Source:               "order",
		NextResetTime:        nextReset,
		ExpiryReminderSentAt: now - 1,
	}
	require.NoError(t, DB.Create(sub).Error)

	tradeNo := "renewal-order-1"
	order := &SubscriptionOrder{
		UserId:                user.Id,
		PlanId:                plan.Id,
		Money:                 142.50,
		TradeNo:               tradeNo,
		PaymentMethod:         "alipay",
		Status:                common.TopUpStatusPending,
		CreateTime:            now,
		IsRenewal:             true,
		RenewalSubscriptionId: sub.Id,
		RenewalBaseEndTime:    originalEnd,
		AppliedDiscount:       0.95,
	}
	require.NoError(t, DB.Create(order).Error)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))

	var subs []UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)

	expectedEnd, err := calcPlanEndTime(time.Unix(originalEnd, 0), plan)
	require.NoError(t, err)
	renewed := subs[0]
	require.EqualValues(t, expectedEnd, renewed.EndTime)
	require.EqualValues(t, 7, renewed.AmountUsed)
	require.EqualValues(t, nextReset, renewed.NextResetTime)
	require.EqualValues(t, 0, renewed.ExpiryReminderSentAt)
	require.Equal(t, "active", renewed.Status)

	var completed SubscriptionOrder
	require.NoError(t, DB.Where("trade_no = ?", tradeNo).First(&completed).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
	require.True(t, completed.IsRenewal)

	var planAfter SubscriptionPlan
	require.NoError(t, DB.Where("id = ?", plan.Id).First(&planAfter).Error)
	require.EqualValues(t, 1, planAfter.CurrentSalesCount)
}

func TestSubscriptionRenewalReactivatesExpiredSubscriptionWithFreshPeriod(t *testing.T) {
	resetSubscriptionPurchaseLimitTables(t)

	user := &User{
		Username: "sub_renew_expired_user",
		AffCode:  "sub_renew_expired_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:              "精选会员",
		PriceAmount:        150,
		RenewalDiscount:    0.95,
		Currency:           "CNY",
		DurationUnit:       SubscriptionDurationMonth,
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        10,
		MaxPurchasePerUser: 1,
		CurrentSalesCount:  1,
		QuotaResetPeriod:   SubscriptionResetDaily,
	}
	require.NoError(t, DB.Create(plan).Error)

	now := common.GetTimestamp()
	originalEnd := now - 3*24*3600
	sub := &UserSubscription{
		UserId:               user.Id,
		PlanId:               plan.Id,
		AmountTotal:          10,
		AmountUsed:           10,
		StartTime:            now - 40*24*3600,
		EndTime:              originalEnd,
		Status:               "active",
		Source:               "order",
		LastResetTime:        now - 4*24*3600,
		NextResetTime:        now - 3*24*3600,
		ResetEpoch:           2,
		ExpiryReminderSentAt: now - 1,
	}
	require.NoError(t, DB.Create(sub).Error)

	tradeNo := "renewal-expired-order-1"
	order := &SubscriptionOrder{
		UserId:                user.Id,
		PlanId:                plan.Id,
		Money:                 142.50,
		TradeNo:               tradeNo,
		PaymentMethod:         "alipay",
		Status:                common.TopUpStatusPending,
		CreateTime:            now,
		IsRenewal:             true,
		RenewalSubscriptionId: sub.Id,
		RenewalBaseEndTime:    originalEnd,
		AppliedDiscount:       0.95,
	}
	require.NoError(t, DB.Create(order).Error)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))

	var subs []UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)

	expectedEnd, err := calcPlanEndTime(time.Unix(now, 0), plan)
	require.NoError(t, err)
	renewed := subs[0]
	require.EqualValues(t, expectedEnd, renewed.EndTime)
	require.EqualValues(t, 0, renewed.AmountUsed)
	require.EqualValues(t, now, renewed.LastResetTime)
	require.Greater(t, renewed.NextResetTime, now)
	require.EqualValues(t, 3, renewed.ResetEpoch)
	require.EqualValues(t, 0, renewed.ExpiryReminderSentAt)
	require.Equal(t, "active", renewed.Status)

	var completed SubscriptionOrder
	require.NoError(t, DB.Where("trade_no = ?", tradeNo).First(&completed).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
	require.True(t, completed.IsRenewal)

	var planAfter SubscriptionPlan
	require.NoError(t, DB.Where("id = ?", plan.Id).First(&planAfter).Error)
	require.EqualValues(t, 1, planAfter.CurrentSalesCount)
}

func TestSubscriptionQuarterlyPurchaseCreatesThreeMonthSubscription(t *testing.T) {
	resetSubscriptionPurchaseLimitTables(t)
	previousHook := SubscriptionActivatedHook
	var activatedDurationMultiplier int
	SubscriptionActivatedHook = func(_ int, _ *SubscriptionPlan, durationMultiplier int) {
		activatedDurationMultiplier = durationMultiplier
	}
	t.Cleanup(func() {
		SubscriptionActivatedHook = previousHook
	})

	user := &User{
		Username: "sub_quarter_user",
		AffCode:  "sub_quarter_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:              "精选会员",
		PriceAmount:        150,
		QuarterlyDiscount:  0.9,
		Currency:           "CNY",
		DurationUnit:       SubscriptionDurationMonth,
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        10,
		MaxPurchasePerUser: 1,
		MaxTotalPurchases:  10,
		QuotaResetPeriod:   SubscriptionResetDaily,
	}
	require.NoError(t, DB.Create(plan).Error)
	InvalidateSubscriptionPlanCache(plan.Id)
	require.EqualValues(t, 405, CalculateSubscriptionQuarterlyPrice(plan))

	now := common.GetTimestamp()
	tradeNo := "quarter-order-1"
	order := &SubscriptionOrder{
		UserId:             user.Id,
		PlanId:             plan.Id,
		Money:              405,
		TradeNo:            tradeNo,
		PaymentMethod:      "alipay",
		Status:             common.TopUpStatusPending,
		CreateTime:         now,
		AppliedDiscount:    0.9,
		BillingCycle:       SubscriptionBillingCycleQuarterly,
		DurationMultiplier: SubscriptionQuarterlyDurationMultiplier,
	}
	require.NoError(t, DB.Create(order).Error)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))

	var sub UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).First(&sub).Error)
	expectedEnd, err := calcPlanEndTimeWithMultiplier(time.Unix(sub.StartTime, 0), plan, SubscriptionQuarterlyDurationMultiplier)
	require.NoError(t, err)
	require.EqualValues(t, expectedEnd, sub.EndTime)
	require.EqualValues(t, 0, sub.AmountUsed)
	require.Equal(t, "active", sub.Status)

	var completed SubscriptionOrder
	require.NoError(t, DB.Where("trade_no = ?", tradeNo).First(&completed).Error)
	require.Equal(t, common.TopUpStatusSuccess, completed.Status)
	require.Equal(t, SubscriptionBillingCycleQuarterly, completed.NormalizedBillingCycle())
	require.Equal(t, SubscriptionQuarterlyDurationMultiplier, completed.NormalizedDurationMultiplier())
	require.Equal(t, SubscriptionQuarterlyDurationMultiplier, activatedDurationMultiplier)
	require.InDelta(t, 0.9, completed.AppliedDiscount, 0.000001)

	var planAfter SubscriptionPlan
	require.NoError(t, DB.Where("id = ?", plan.Id).First(&planAfter).Error)
	require.EqualValues(t, 1, planAfter.CurrentSalesCount)
}

func TestAdminBindSubscriptionWithQuarterlyBillingCycleCreatesThreeMonthSubscription(t *testing.T) {
	resetSubscriptionPurchaseLimitTables(t)

	user := &User{
		Username: "admin_quarter_user",
		AffCode:  "admin_quarter_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:              "精选会员",
		PriceAmount:        150,
		QuarterlyDiscount:  0.9,
		Currency:           "CNY",
		DurationUnit:       SubscriptionDurationMonth,
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        10,
		MaxPurchasePerUser: 1,
		MaxTotalPurchases:  10,
		QuotaResetPeriod:   SubscriptionResetDaily,
	}
	require.NoError(t, DB.Create(plan).Error)
	InvalidateSubscriptionPlanCache(plan.Id)

	msg, err := AdminBindSubscriptionWithBillingCycle(user.Id, plan.Id, SubscriptionBillingCycleQuarterly, "")
	require.NoError(t, err)
	require.Empty(t, msg)

	var sub UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).First(&sub).Error)
	expectedEnd, err := calcPlanEndTimeWithMultiplier(time.Unix(sub.StartTime, 0), plan, SubscriptionQuarterlyDurationMultiplier)
	require.NoError(t, err)
	require.EqualValues(t, expectedEnd, sub.EndTime)
	require.Equal(t, "admin", sub.Source)
	require.Equal(t, "active", sub.Status)
}

func TestAdminBindSubscriptionWithInvalidBillingCycleFallsBackToMonthly(t *testing.T) {
	resetSubscriptionPurchaseLimitTables(t)

	user := &User{
		Username: "admin_monthly_fallback_user",
		AffCode:  "admin_monthly_fallback_aff",
		Status:   1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:              "精选会员",
		PriceAmount:        150,
		QuarterlyDiscount:  0.9,
		Currency:           "CNY",
		DurationUnit:       SubscriptionDurationMonth,
		DurationValue:      1,
		Enabled:            true,
		TotalAmount:        10,
		MaxPurchasePerUser: 1,
		QuotaResetPeriod:   SubscriptionResetDaily,
	}
	require.NoError(t, DB.Create(plan).Error)
	InvalidateSubscriptionPlanCache(plan.Id)

	_, err := AdminBindSubscriptionWithBillingCycle(user.Id, plan.Id, "weekly", "")
	require.NoError(t, err)

	var sub UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).First(&sub).Error)
	expectedEnd, err := calcPlanEndTimeWithMultiplier(time.Unix(sub.StartTime, 0), plan, 1)
	require.NoError(t, err)
	require.EqualValues(t, expectedEnd, sub.EndTime)
	require.Equal(t, "admin", sub.Source)
	require.Equal(t, "active", sub.Status)
}
