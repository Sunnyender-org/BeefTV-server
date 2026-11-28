package model

import (
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var subAffSeq int64

func resetSubscriptionAffiliateTables(t *testing.T) {
	t.Helper()
	cleanup := func() {
		DB.Exec("DELETE FROM subscription_bonus_claims")
		DB.Exec("DELETE FROM user_subscriptions")
		DB.Exec("DELETE FROM subscription_orders")
		DB.Exec("DELETE FROM subscription_plans")
		DB.Exec("DELETE FROM top_ups")
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM logs")
	}
	cleanup()
	t.Cleanup(cleanup)
}

func withSubscriptionAffiliateGlobals(t *testing.T, rate float64, quotaPerUnit float64) {
	t.Helper()
	prevRate := common.QuotaForInviterRate
	prevQuotaPerUnit := common.QuotaPerUnit
	common.QuotaForInviterRate = rate
	common.QuotaPerUnit = quotaPerUnit
	t.Cleanup(func() {
		common.QuotaForInviterRate = prevRate
		common.QuotaPerUnit = prevQuotaPerUnit
	})
}

func disableSubscriptionBonusForAffiliateTest(t *testing.T) {
	t.Helper()
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = false
		s.NewPurchaseGrantEnabled = false
		s.NewPurchasePlanGrants = nil
	})
}

func subAffCreateUser(t *testing.T, suffix string, inviterId int, override *float64) int {
	t.Helper()
	n := atomic.AddInt64(&subAffSeq, 1)
	u := &User{
		Username:        fmt.Sprintf("sub_aff_%s_%d_%d", suffix, time.Now().UnixNano(), n),
		AffCode:         fmt.Sprintf("subaff_%s_%d_%d", suffix, time.Now().UnixNano(), n),
		InviterId:       inviterId,
		AffRateOverride: override,
		Status:          1,
	}
	require.NoError(t, DB.Create(u).Error)
	return u.Id
}

func subAffCreatePlan(t *testing.T, priceAmount float64) int {
	t.Helper()
	n := atomic.AddInt64(&subAffSeq, 1)
	p := &SubscriptionPlan{
		Title:         fmt.Sprintf("月卡返佣测试-%d", n),
		PriceAmount:   priceAmount,
		Currency:      "CNY",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   100,
	}
	require.NoError(t, DB.Create(p).Error)
	InvalidateSubscriptionPlanCache(p.Id)
	return p.Id
}

func subAffCreateOrder(t *testing.T, userId, planId int, tradeNo string) {
	t.Helper()
	order := &SubscriptionOrder{
		UserId:        userId,
		PlanId:        planId,
		Money:         10,
		TradeNo:       tradeNo,
		PaymentMethod: "epay",
		CreateTime:    common.GetTimestamp(),
		Status:        common.TopUpStatusPending,
	}
	require.NoError(t, DB.Create(order).Error)
}

func subAffUser(t *testing.T, userId int) User {
	t.Helper()
	var user User
	require.NoError(t, DB.Where("id = ?", userId).First(&user).Error)
	return user
}

func subAffLatestSubscription(t *testing.T, userId, planId int) UserSubscription {
	t.Helper()
	var sub UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", userId, planId).Order("id desc").First(&sub).Error)
	return sub
}

func TestSubscriptionAffiliateCommission_PaidPurchaseRewardsInviterAndReplaySafe(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)
	tradeNo := fmt.Sprintf("sub-aff-happy-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload-1"))
	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload-replay"))

	sub := subAffLatestSubscription(t, inviteeId, planId)
	assert.Equal(t, tradeNo, sub.OrderTradeNo)

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 1_000_000, inviter.AffQuota)
	assert.Equal(t, 1_000_000, inviter.AffHistoryQuota)

	logs, total, err := ListAffiliateRewardLogs(inviterId, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, logs, 1)
	assert.Contains(t, logs[0].Content, "购买订阅获得返佣")
	assert.Contains(t, logs[0].Content, tradeNo)
}

func TestSubscriptionAffiliateCommission_UsesInviterOverride(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0, 500_000)

	override := 0.25
	inviterId := subAffCreateUser(t, "override_inviter", 0, &override)
	inviteeId := subAffCreateUser(t, "override_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 8)
	tradeNo := fmt.Sprintf("sub-aff-override-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 1_000_000, inviter.AffQuota)
	assert.Equal(t, 1_000_000, inviter.AffHistoryQuota)
}

func TestSubscriptionAffiliateCommission_GlobalZeroNoOverrideNoops(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0, 500_000)

	inviterId := subAffCreateUser(t, "zero_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "zero_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)
	tradeNo := fmt.Sprintf("sub-aff-zero-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)
}

func TestSubscriptionAffiliateCommission_AdminBindDoesNotReward(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "admin_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "admin_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)

	_, err := AdminBindSubscription(inviteeId, planId, "admin test")
	require.NoError(t, err)

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)
}

func TestSubscriptionAffiliateCommission_AdminInvalidateRollsBackPaidPurchase(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "rollback_invalidate_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "rollback_invalidate_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)
	tradeNo := fmt.Sprintf("sub-aff-rollback-invalidate-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))
	sub := subAffLatestSubscription(t, inviteeId, planId)

	result, err := AdminInvalidateUserSubscription(sub.Id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.Message, "已回滚邀请返佣")
	require.NotNil(t, result.Clawback)
	assert.True(t, result.Clawback.Applied)
	assert.False(t, result.Clawback.NeedsConfirmation)
	assert.EqualValues(t, 1_000_000, result.Clawback.Reward)
	assert.EqualValues(t, 1_000_000, result.Clawback.AffQuotaDeduct)
	assert.EqualValues(t, 0, result.Clawback.BalanceQuotaDeduct)
	assert.EqualValues(t, 0, result.Clawback.ManualQuota)

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)

	var cancelled UserSubscription
	require.NoError(t, DB.Where("id = ?", sub.Id).First(&cancelled).Error)
	assert.Equal(t, "cancelled", cancelled.Status)

	logs, total, err := ListAffiliateRewardLogs(inviterId, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, logs, 2)
	assert.Contains(t, logs[0].Content, "订阅返佣回滚")
	assert.Contains(t, logs[0].Content, tradeNo)

	result, err = AdminInvalidateUserSubscription(sub.Id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.NotContains(t, result.Message, "已回滚邀请返佣")
	inviter = subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)
}

func TestSubscriptionAffiliateCommission_AdminDeleteRollsBackPaidPurchase(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "rollback_delete_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "rollback_delete_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)
	tradeNo := fmt.Sprintf("sub-aff-rollback-delete-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))
	sub := subAffLatestSubscription(t, inviteeId, planId)

	result, err := AdminDeleteUserSubscription(sub.Id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.Message, "已回滚邀请返佣")
	require.NotNil(t, result.Clawback)
	assert.True(t, result.Clawback.Applied)
	assert.EqualValues(t, 1_000_000, result.Clawback.AffQuotaDeduct)
	assert.EqualValues(t, 0, result.Clawback.BalanceQuotaDeduct)
	assert.EqualValues(t, 0, result.Clawback.ManualQuota)

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)

	var count int64
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Count(&count).Error)
	assert.EqualValues(t, 0, count)

	logs, total, err := ListAffiliateRewardLogs(inviterId, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, logs, 2)
	assert.Contains(t, logs[0].Content, "订阅返佣回滚")
	assert.Contains(t, logs[0].Content, tradeNo)
}

func TestSubscriptionAffiliateCommission_AdminDeleteAdminSubscriptionDoesNotRollback(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "admin_delete_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "admin_delete_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)

	_, err := AdminBindSubscription(inviteeId, planId, "admin test")
	require.NoError(t, err)
	sub := subAffLatestSubscription(t, inviteeId, planId)

	result, err := AdminDeleteUserSubscription(sub.Id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.NotContains(t, result.Message, "已回滚邀请返佣")

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)
}

func TestSubscriptionAffiliateCommission_RollbackInsufficientAffQuotaRequiresConfirmationThenDeductsBalance(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "rollback_insufficient_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "rollback_insufficient_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)
	tradeNo := fmt.Sprintf("sub-aff-rollback-insufficient-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))
	sub := subAffLatestSubscription(t, inviteeId, planId)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", inviterId).UpdateColumns(map[string]interface{}{
		"aff_quota": 0,
		"quota":     1_000_000,
	}).Error)

	result, err := AdminInvalidateUserSubscription(sub.Id)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.NeedsClawbackConfirmation)
	require.NotNil(t, result.Clawback)
	assert.True(t, result.Clawback.NeedsConfirmation)
	assert.False(t, result.Clawback.Applied)
	assert.EqualValues(t, 1_000_000, result.Clawback.Reward)
	assert.EqualValues(t, 0, result.Clawback.AffQuotaDeduct)
	assert.EqualValues(t, 1_000_000, result.Clawback.BalanceQuotaDeduct)
	assert.EqualValues(t, 0, result.Clawback.ManualQuota)

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 1_000_000, inviter.Quota)
	assert.Equal(t, 1_000_000, inviter.AffHistoryQuota)

	var active UserSubscription
	require.NoError(t, DB.Where("id = ?", sub.Id).First(&active).Error)
	assert.Equal(t, "active", active.Status)

	result, err = AdminInvalidateUserSubscription(sub.Id, AdminSubscriptionActionOptions{ForceClawback: true})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.False(t, result.NeedsClawbackConfirmation)
	require.NotNil(t, result.Clawback)
	assert.True(t, result.Clawback.Applied)
	assert.EqualValues(t, 0, result.Clawback.AffQuotaDeduct)
	assert.EqualValues(t, 1_000_000, result.Clawback.BalanceQuotaDeduct)
	assert.EqualValues(t, 0, result.Clawback.ManualQuota)

	inviter = subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.Quota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)

	var cancelled UserSubscription
	require.NoError(t, DB.Where("id = ?", sub.Id).First(&cancelled).Error)
	assert.Equal(t, "cancelled", cancelled.Status)
}

func TestSubscriptionAffiliateCommission_RollbackForceCreatesManualClawbackWhenBalanceInsufficient(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "rollback_manual_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "rollback_manual_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 20)
	tradeNo := fmt.Sprintf("sub-aff-rollback-manual-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload"))
	sub := subAffLatestSubscription(t, inviteeId, planId)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", inviterId).UpdateColumns(map[string]interface{}{
		"aff_quota": 0,
		"quota":     600_000,
	}).Error)

	result, err := AdminDeleteUserSubscription(sub.Id, AdminSubscriptionActionOptions{ForceClawback: true})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotNil(t, result.Clawback)
	assert.True(t, result.Clawback.Applied)
	assert.EqualValues(t, 0, result.Clawback.AffQuotaDeduct)
	assert.EqualValues(t, 600_000, result.Clawback.BalanceQuotaDeduct)
	assert.EqualValues(t, 400_000, result.Clawback.ManualQuota)

	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.Quota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)

	var count int64
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Count(&count).Error)
	assert.EqualValues(t, 0, count)

	var manualLog Log
	require.NoError(t, DB.Where("user_id = ? AND content LIKE ? AND content LIKE ?", inviterId, "%订阅返佣待人工追扣%", "%"+tradeNo+"%").
		Order("id desc").First(&manualLog).Error)
	assert.Contains(t, manualLog.Content, "仍需追扣")
}

func TestSubscriptionAffiliateCommission_SubscriptionBonusAndAffiliateDoNotInterfere(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	withSubscriptionAffiliateGlobals(t, 0.10, 500_000)

	inviterId := subAffCreateUser(t, "combo_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "combo_invitee", inviterId, nil)
	planId := subAffCreatePlan(t, 10)
	withSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = true
		s.NewPurchaseGrantEnabled = true
		s.NewPurchasePlanGrants = []operation_setting.SubscriptionBonusPlanGrant{
			{PlanId: planId, Bonus: 3 * dollar, Enabled: true},
		}
	})

	tradeNo := fmt.Sprintf("sub-aff-combo-%d", time.Now().UnixNano())
	subAffCreateOrder(t, inviteeId, planId, tradeNo)

	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload-1"))
	require.NoError(t, CompleteSubscriptionOrder(tradeNo, "payload-replay"))

	inviter := subAffUser(t, inviterId)
	invitee := subAffUser(t, inviteeId)
	assert.Equal(t, 500_000, inviter.AffQuota)
	assert.Equal(t, 500_000, inviter.AffHistoryQuota)
	assert.Equal(t, int(3*dollar), invitee.Quota)

	var claims int64
	require.NoError(t, DB.Model(&SubscriptionBonusClaim{}).Where("source_key = ?", newPurchaseSubscriptionBonusSourceKey(tradeNo)).Count(&claims).Error)
	assert.EqualValues(t, 1, claims)
}

func TestSubscriptionAffiliateCommission_BaseGuards(t *testing.T) {
	resetSubscriptionAffiliateTables(t)
	disableSubscriptionBonusForAffiliateTest(t)
	withSubscriptionAffiliateGlobals(t, 1.0, 500_000)

	base, ok := subscriptionAffiliateCommissionBaseQuota(0)
	assert.False(t, ok)
	assert.EqualValues(t, 0, base)

	base, ok = subscriptionAffiliateCommissionBaseQuota(0.005)
	assert.False(t, ok)
	assert.EqualValues(t, 0, base)

	prevQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 0
	base, ok = subscriptionAffiliateCommissionBaseQuota(10)
	assert.False(t, ok)
	assert.EqualValues(t, 0, base)
	common.QuotaPerUnit = prevQuotaPerUnit

	base, ok = subscriptionAffiliateCommissionBaseQuota(math.MaxFloat64)
	assert.False(t, ok)
	assert.EqualValues(t, 0, base)

	inviterId := subAffCreateUser(t, "cap_inviter", 0, nil)
	inviteeId := subAffCreateUser(t, "cap_invitee", inviterId, nil)
	RewardInviterForSubscriptionPurchase(
		inviteeId,
		1,
		"sub-aff-cap",
		float64(MaxSingleQuotaIncrease*2)/common.QuotaPerUnit,
	)
	inviter := subAffUser(t, inviterId)
	assert.Equal(t, 0, inviter.AffQuota)
	assert.Equal(t, 0, inviter.AffHistoryQuota)
}
