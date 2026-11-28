package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resetSubscriptionBonusTables(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		DB.Exec("DELETE FROM subscription_bonus_claims")
		DB.Exec("DELETE FROM user_subscriptions")
		DB.Exec("DELETE FROM subscription_orders")
		DB.Exec("DELETE FROM subscription_plans")
		DB.Exec("DELETE FROM top_ups")
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM logs")
	})
}

func withSubscriptionBonusSetting(t *testing.T, fn func(*operation_setting.SubscriptionBonusSetting)) {
	t.Helper()
	setting := operation_setting.GetSubscriptionBonusSetting()
	prev := *setting
	prevGrants := append([]operation_setting.SubscriptionBonusPlanGrant(nil), setting.NewPurchasePlanGrants...)
	t.Cleanup(func() {
		*setting = prev
		setting.NewPurchasePlanGrants = prevGrants
	})
	fn(setting)
}

func subBonusCreateUser(t *testing.T, suffix string, quota int) int {
	t.Helper()
	u := &User{
		Username: fmt.Sprintf("sub_bonus_%s_%d", suffix, time.Now().UnixNano()),
		AffCode:  fmt.Sprintf("sba_%s_%d", suffix, time.Now().UnixNano()),
		Quota:    quota,
		Status:   1,
	}
	require.NoError(t, DB.Create(u).Error)
	return u.Id
}

func subBonusCreatePlan(t *testing.T, title string) int {
	t.Helper()
	p := &SubscriptionPlan{
		Title:         title,
		PriceAmount:   10,
		Currency:      "CNY",
		DurationUnit:  SubscriptionDurationDay,
		DurationValue: 30,
		Enabled:       true,
		TotalAmount:   100,
	}
	require.NoError(t, DB.Create(p).Error)
	return p.Id
}

func subBonusCreateSub(t *testing.T, userId, planId int, startOffset, endOffset int64, status string) int {
	t.Helper()
	now := common.GetTimestamp()
	sub := &UserSubscription{
		UserId:      userId,
		PlanId:      planId,
		AmountTotal: 100,
		StartTime:   now + startOffset,
		EndTime:     now + endOffset,
		Status:      status,
		Source:      "test",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	require.NoError(t, DB.Create(sub).Error)
	return sub.Id
}

func subBonusUserQuota(t *testing.T, userId int) int {
	t.Helper()
	var u User
	require.NoError(t, DB.Select("quota").Where("id = ?", userId).First(&u).Error)
	return u.Quota
}

func TestSubscriptionBonusExistingActive_CurrentOnlyOncePerUser(t *testing.T) {
	truncateTables(t)
	resetSubscriptionBonusTables(t)
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = true
		s.ExistingActiveGrantEnabled = true
		s.ExistingActiveCampaignKey = "test-current-only"
		s.ExistingActiveBonus = 1000
	})

	planId := subBonusCreatePlan(t, "精选会员")
	currentUser := subBonusCreateUser(t, "current", 0)
	futureUser := subBonusCreateUser(t, "future", 0)
	expiredUser := subBonusCreateUser(t, "expired", 0)
	cancelledUser := subBonusCreateUser(t, "cancelled", 0)

	subBonusCreateSub(t, currentUser, planId, -3600, 86400, "active")
	subBonusCreateSub(t, currentUser, planId, -1800, 172800, "active")
	subBonusCreateSub(t, futureUser, planId, 3600, 172800, "active")
	subBonusCreateSub(t, expiredUser, planId, -172800, -3600, "active")
	subBonusCreateSub(t, cancelledUser, planId, -3600, 86400, "cancelled")

	summary, err := GrantExistingActiveSubscriptionBonuses()
	require.NoError(t, err)
	assert.Equal(t, 1, summary.GrantedUsers)
	assert.Equal(t, int64(1000), summary.GrantedQuota)
	assert.Equal(t, 1000, subBonusUserQuota(t, currentUser))
	assert.Equal(t, 0, subBonusUserQuota(t, futureUser))
	assert.Equal(t, 0, subBonusUserQuota(t, expiredUser))
	assert.Equal(t, 0, subBonusUserQuota(t, cancelledUser))

	summary, err = GrantExistingActiveSubscriptionBonuses()
	require.NoError(t, err)
	assert.Equal(t, 0, summary.GrantedUsers)
	assert.Equal(t, 1, summary.SkippedUsers)
	assert.Equal(t, 1000, subBonusUserQuota(t, currentUser))
}

func TestSubscriptionBonusExistingActive_NewCampaignKeyGrantsAgain(t *testing.T) {
	truncateTables(t)
	resetSubscriptionBonusTables(t)
	setting := operation_setting.GetSubscriptionBonusSetting()
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = true
		s.ExistingActiveGrantEnabled = true
		s.ExistingActiveCampaignKey = "campaign-a"
		s.ExistingActiveBonus = 500
	})

	planId := subBonusCreatePlan(t, "和牛会员")
	userId := subBonusCreateUser(t, "campaign", 0)
	subBonusCreateSub(t, userId, planId, -3600, 86400, "active")

	first, err := GrantExistingActiveSubscriptionBonuses()
	require.NoError(t, err)
	assert.Equal(t, 1, first.GrantedUsers)
	setting.ExistingActiveCampaignKey = "campaign-b"
	second, err := GrantExistingActiveSubscriptionBonuses()
	require.NoError(t, err)
	assert.Equal(t, 1, second.GrantedUsers)
	assert.Equal(t, 1000, subBonusUserQuota(t, userId))
}

func TestSubscriptionBonusExistingActive_DisabledSettingReturnsError(t *testing.T) {
	truncateTables(t)
	resetSubscriptionBonusTables(t)
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = false
		s.ExistingActiveGrantEnabled = true
		s.ExistingActiveCampaignKey = "disabled-setting"
		s.ExistingActiveBonus = 1000
	})

	summary, err := GrantExistingActiveSubscriptionBonuses()
	require.Error(t, err)
	assert.Nil(t, summary)
	assert.Contains(t, err.Error(), "未启用")
}

func TestSubscriptionBonusClaimRecordsIncludeUserAndPlan(t *testing.T) {
	truncateTables(t)
	resetSubscriptionBonusTables(t)
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = true
		s.ExistingActiveGrantEnabled = true
		s.ExistingActiveCampaignKey = "records-test"
		s.ExistingActiveBonus = 1234
	})

	planId := subBonusCreatePlan(t, "记录会员")
	userId := subBonusCreateUser(t, "records", 0)
	subId := subBonusCreateSub(t, userId, planId, -3600, 86400, "active")

	summary, err := GrantExistingActiveSubscriptionBonuses()
	require.NoError(t, err)
	require.Equal(t, 1, summary.GrantedUsers)

	records, total, err := ListSubscriptionBonusClaimRecords(0, 20)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	assert.Equal(t, userId, records[0].UserId)
	assert.Contains(t, records[0].Username, "sub_bonus_records_")
	assert.Equal(t, subId, records[0].UserSubscriptionId)
	assert.Equal(t, planId, records[0].PlanId)
	assert.Equal(t, "记录会员", records[0].PlanTitle)
	assert.Equal(t, SubscriptionBonusClaimTypeExistingActive, records[0].ClaimType)
	assert.Equal(t, "records-test", records[0].CampaignKey)
	assert.Equal(t, int64(1234), records[0].GrantedQuota)
}

func TestSubscriptionBonusNewPurchase_PlanMappingAndReplaySafe(t *testing.T) {
	truncateTables(t)
	resetSubscriptionBonusTables(t)
	var claims int64
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = true
		s.NewPurchaseGrantEnabled = true
		s.NewPurchasePlanGrants = []operation_setting.SubscriptionBonusPlanGrant{
			{PlanId: 0, Bonus: 9999, Enabled: false},
		}
	})

	planA := subBonusCreatePlan(t, "精选会员")
	planB := subBonusCreatePlan(t, "和牛会员")
	userId := subBonusCreateUser(t, "purchase", 0)
	setting := operation_setting.GetSubscriptionBonusSetting()
	setting.NewPurchasePlanGrants = []operation_setting.SubscriptionBonusPlanGrant{
		{PlanId: planA, Bonus: operation_setting.BalanceAmountToQuota(10), Enabled: true},
		{PlanId: planB, Bonus: operation_setting.BalanceAmountToQuota(100), Enabled: true},
	}

	order := &SubscriptionOrder{
		UserId:        userId,
		PlanId:        planB,
		Money:         100,
		TradeNo:       "sub-bonus-trade-1",
		PaymentMethod: "epay",
		Status:        common.TopUpStatusPending,
		CreateTime:    common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(order).Error)

	require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "payload-1"))
	assert.Equal(t, int(operation_setting.BalanceAmountToQuota(100)), subBonusUserQuota(t, userId))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", userId).Count(&claims).Error)
	assert.EqualValues(t, 1, claims)
	require.NoError(t, DB.Model(&SubscriptionBonusClaim{}).Where("claim_type = ?", SubscriptionBonusClaimTypeNewPurchase).Count(&claims).Error)
	assert.EqualValues(t, 1, claims)
	var logs int64
	require.NoError(t, DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND content LIKE ?", userId, LogTypeSystem, "%会员购买赠送%").
		Count(&logs).Error)
	assert.EqualValues(t, 1, logs)
	require.NoError(t, DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND content LIKE ?", userId, LogTypeSystem, "%会员赠送活动：类型 new_purchase%").
		Count(&logs).Error)
	assert.EqualValues(t, 0, logs)

	require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, "payload-replay"))
	assert.Equal(t, int(operation_setting.BalanceAmountToQuota(100)), subBonusUserQuota(t, userId))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", userId).Count(&claims).Error)
	assert.EqualValues(t, 1, claims)
	require.NoError(t, DB.Model(&SubscriptionBonusClaim{}).Where("claim_type = ?", SubscriptionBonusClaimTypeNewPurchase).Count(&claims).Error)
	assert.EqualValues(t, 1, claims)
	require.NoError(t, DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND content LIKE ?", userId, LogTypeSystem, "%会员购买赠送%").
		Count(&logs).Error)
	assert.EqualValues(t, 1, logs)

	secondOrder := &SubscriptionOrder{
		UserId:        userId,
		PlanId:        planA,
		Money:         10,
		TradeNo:       "sub-bonus-trade-2",
		PaymentMethod: "epay",
		Status:        common.TopUpStatusPending,
		CreateTime:    common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(secondOrder).Error)
	require.NoError(t, CompleteSubscriptionOrder(secondOrder.TradeNo, "payload-2"))
	assert.Equal(t, int(operation_setting.BalanceAmountToQuota(110)), subBonusUserQuota(t, userId))
	require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", userId).Count(&claims).Error)
	assert.EqualValues(t, 2, claims)
	require.NoError(t, DB.Model(&SubscriptionBonusClaim{}).Where("claim_type = ?", SubscriptionBonusClaimTypeNewPurchase).Count(&claims).Error)
	assert.EqualValues(t, 2, claims)
	require.NoError(t, DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND content LIKE ?", userId, LogTypeSystem, "%会员购买赠送%").
		Count(&logs).Error)
	assert.EqualValues(t, 2, logs)
	require.NoError(t, DB.Model(&Log{}).
		Where("user_id = ? AND type = ? AND content LIKE ?", userId, LogTypeSystem, "%会员赠送活动：类型 new_purchase%").
		Count(&logs).Error)
	assert.EqualValues(t, 0, logs)
}

func TestSubscriptionBonusAdminBindDoesNotGrantNewPurchaseBonus(t *testing.T) {
	truncateTables(t)
	resetSubscriptionBonusTables(t)
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = true
		s.NewPurchaseGrantEnabled = true
	})

	planId := subBonusCreatePlan(t, "特选会员")
	userId := subBonusCreateUser(t, "admin", 0)
	operation_setting.GetSubscriptionBonusSetting().NewPurchasePlanGrants = []operation_setting.SubscriptionBonusPlanGrant{
		{PlanId: planId, Bonus: 333, Enabled: true},
	}

	_, err := AdminBindSubscription(userId, planId, "")
	require.NoError(t, err)
	assert.Equal(t, 0, subBonusUserQuota(t, userId))
	var claims int64
	require.NoError(t, DB.Model(&SubscriptionBonusClaim{}).Count(&claims).Error)
	assert.EqualValues(t, 0, claims)
}
