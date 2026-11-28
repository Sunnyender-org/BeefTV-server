package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withTopupBonus 设置/恢复运营配置，每个测试隔离
func withTopupBonus(t *testing.T, enabled bool, tiers []operation_setting.TopupBonusTier) {
	t.Helper()
	prev := *operation_setting.GetTopupBonusSetting()
	cur := operation_setting.GetTopupBonusSetting()
	cur.Enabled = enabled
	cur.Tiers = tiers
	t.Cleanup(func() {
		*operation_setting.GetTopupBonusSetting() = prev
	})
}

const dollar int64 = 500_000 // 1 USD = QuotaPerUnit quota

var defaultTestTiers = []operation_setting.TopupBonusTier{
	{Threshold: 100 * dollar, Bonus: 15 * dollar},
	{Threshold: 200 * dollar, Bonus: 40 * dollar},
	{Threshold: 500 * dollar, Bonus: 120 * dollar},
}

// 单元测试 ComputeTopupBonus —— 纯函数，覆盖典型边界
func TestComputeTopupBonus_TierPicking(t *testing.T) {
	withTopupBonus(t, true, defaultTestTiers)

	cases := []struct {
		name       string
		baseQuota  int64
		wantBonus  int64
	}{
		{"below first tier", 99 * dollar, 0},
		{"exact first tier", 100 * dollar, 15 * dollar},
		{"between 1 and 2", 199 * dollar, 15 * dollar},
		{"exact second tier", 200 * dollar, 40 * dollar},
		{"between 2 and 3", 499 * dollar, 40 * dollar},
		{"exact third tier", 500 * dollar, 120 * dollar},
		{"above all tiers", 1000 * dollar, 120 * dollar},
		{"zero base", 0, 0},
		{"negative base", -1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := operation_setting.ComputeTopupBonus(tc.baseQuota)
			assert.Equal(t, tc.wantBonus, got)
		})
	}
}

func TestComputeTopupBonus_Disabled(t *testing.T) {
	withTopupBonus(t, false, defaultTestTiers)
	assert.Equal(t, int64(0), operation_setting.ComputeTopupBonus(500*dollar))
}

func TestComputeTopupBonus_EmptyTiers(t *testing.T) {
	withTopupBonus(t, true, nil)
	assert.Equal(t, int64(0), operation_setting.ComputeTopupBonus(500*dollar))
}

// 同阈值出现两条时，SortedTiers 应当合并并保留更大的 bonus
func TestComputeTopupBonus_DuplicateThresholdKeepsLargerBonus(t *testing.T) {
	tiers := []operation_setting.TopupBonusTier{
		{Threshold: 100 * dollar, Bonus: 15 * dollar},
		{Threshold: 100 * dollar, Bonus: 30 * dollar}, // 重复阈值，bonus 更大
		{Threshold: 200 * dollar, Bonus: 40 * dollar},
	}
	withTopupBonus(t, true, tiers)
	// $100 命中第一档，应该拿 30（保留更大者），不是 15
	assert.Equal(t, int64(30*dollar), operation_setting.ComputeTopupBonus(150*dollar))
}

// 集成测试 ApplyTopupBonus —— DB 路径 + 幂等
func TestApplyTopupBonus_HappyPath(t *testing.T) {
	truncateTables(t)
	withTopupBonus(t, true, defaultTestTiers)
	// QuotaPerUnit 是全局，确保它对得上测试用的 dollar
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "alice", Password: "x", Quota: 100 * int(dollar)}
	require.NoError(t, DB.Create(user).Error)

	topUp := &TopUp{
		UserId:        user.Id,
		Amount:        100,
		Money:         100,
		TradeNo:       "trade-happy-1",
		PaymentMethod: "stripe",
		Status:        common.TopUpStatusSuccess,
	}
	require.NoError(t, DB.Create(topUp).Error)

	bonus := ApplyTopupBonus(user.Id, 100*dollar, "$100.00", topUp.TradeNo)
	assert.Equal(t, 15*dollar, bonus, "first call should grant tier-1 bonus")

	// User.quota 应该增加 15 USD（== 15*dollar quota）
	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	assert.Equal(t, int(100*dollar)+int(15*dollar), fresh.Quota,
		"user quota should have increased by exactly the bonus")

	// TopUp.bonus_quota 应该被标记
	var ft TopUp
	require.NoError(t, DB.Where("trade_no = ?", topUp.TradeNo).First(&ft).Error)
	assert.Equal(t, 15*dollar, ft.BonusQuota)
}

// 同一笔 trade_no 重复调用，第二次必须返回 0 且不再加余额
func TestApplyTopupBonus_Idempotent(t *testing.T) {
	truncateTables(t)
	withTopupBonus(t, true, defaultTestTiers)
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "bob", Password: "x", Quota: 0}
	require.NoError(t, DB.Create(user).Error)
	topUp := &TopUp{
		UserId:  user.Id,
		Amount:  200,
		Money:   200,
		TradeNo: "trade-replay-1",
		Status:  common.TopUpStatusSuccess,
	}
	require.NoError(t, DB.Create(topUp).Error)

	first := ApplyTopupBonus(user.Id, 200*dollar, "$200.00", topUp.TradeNo)
	assert.Equal(t, 40*dollar, first)

	// 模拟 webhook 重放
	second := ApplyTopupBonus(user.Id, 200*dollar, "$200.00", topUp.TradeNo)
	assert.Equal(t, int64(0), second, "second call must be a no-op (idempotent)")

	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	assert.Equal(t, int(40*dollar), fresh.Quota,
		"user quota must reflect exactly one bonus credit despite two calls")
}

// 不在档位内：返回 0，不写 bonus_quota，不影响余额
func TestApplyTopupBonus_BelowFirstTier(t *testing.T) {
	truncateTables(t)
	withTopupBonus(t, true, defaultTestTiers)
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "carol", Password: "x", Quota: 0}
	require.NoError(t, DB.Create(user).Error)
	topUp := &TopUp{
		UserId:  user.Id,
		Amount:  50,
		Money:   50,
		TradeNo: "trade-low",
		Status:  common.TopUpStatusSuccess,
	}
	require.NoError(t, DB.Create(topUp).Error)

	bonus := ApplyTopupBonus(user.Id, 50*dollar, "$50.00", topUp.TradeNo)
	assert.Equal(t, int64(0), bonus)

	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	assert.Equal(t, 0, fresh.Quota)
	var ft TopUp
	require.NoError(t, DB.Where("trade_no = ?", topUp.TradeNo).First(&ft).Error)
	assert.Equal(t, int64(0), ft.BonusQuota)
}

// 关闭开关：即使命中档位也不发奖
func TestApplyTopupBonus_DisabledNoCredit(t *testing.T) {
	truncateTables(t)
	withTopupBonus(t, false, defaultTestTiers)
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "dave", Password: "x", Quota: 0}
	require.NoError(t, DB.Create(user).Error)
	topUp := &TopUp{
		UserId:  user.Id,
		Amount:  500,
		Money:   500,
		TradeNo: "trade-disabled",
		Status:  common.TopUpStatusSuccess,
	}
	require.NoError(t, DB.Create(topUp).Error)

	bonus := ApplyTopupBonus(user.Id, 500*dollar, "$500.00", topUp.TradeNo)
	assert.Equal(t, int64(0), bonus)

	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	assert.Equal(t, 0, fresh.Quota)
}

// 缺 trade_no 时拒绝下发（避免无幂等键的双发风险）
func TestApplyTopupBonus_RefuseEmptyTradeNo(t *testing.T) {
	truncateTables(t)
	withTopupBonus(t, true, defaultTestTiers)
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "eve", Password: "x", Quota: 0}
	require.NoError(t, DB.Create(user).Error)

	bonus := ApplyTopupBonus(user.Id, 100*dollar, "$100.00", "")
	assert.Equal(t, int64(0), bonus)

	var fresh User
	require.NoError(t, DB.First(&fresh, user.Id).Error)
	assert.Equal(t, 0, fresh.Quota)
}

func TestDefaultTopupBonusTiers_Double11(t *testing.T) {
	withTopupBonus(t, true, operation_setting.DefaultTopupBonusTiers())
	assert.Equal(t, int64(0), operation_setting.ComputeTopupBonus(99*dollar))
	assert.Equal(t, 10*dollar, operation_setting.ComputeTopupBonus(100*dollar))
	assert.Equal(t, 30*dollar, operation_setting.ComputeTopupBonus(200*dollar))
	assert.Equal(t, 100*dollar, operation_setting.ComputeTopupBonus(500*dollar))
	assert.Equal(t, 300*dollar, operation_setting.ComputeTopupBonus(1000*dollar))
	assert.Equal(t, 300*dollar, operation_setting.ComputeTopupBonus(2000*dollar))
}

func TestApplyTopupBonus_EnterpriseWalletCreditsEnterpriseBalance(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserWallet{}))
	withTopupBonus(t, true, operation_setting.DefaultTopupBonusTiers())
	common.QuotaPerUnit = float64(dollar)

	user := &User{Username: "enterprise-bonus-user", Password: "x", Quota: 0, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(user).Error)

	topUp := &TopUp{
		UserId:        user.Id,
		Amount:        200,
		Money:         200,
		TradeNo:       "trade-enterprise-bonus-200",
		PaymentMethod: "alipay",
		ProductType:   "enterprise_credit",
		Status:        common.TopUpStatusSuccess,
	}
	require.NoError(t, DB.Create(topUp).Error)
	require.True(t, topUp.ShouldApplyTopupBonus())

	bonus := ApplyTopupBonus(user.Id, 200*dollar, "¥200.00", topUp.TradeNo)
	assert.Equal(t, 30*dollar, bonus)

	enterpriseQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	assert.Equal(t, int(30*dollar), enterpriseQuota)

	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	assert.Equal(t, 0, freshUser.Quota, "domestic quota should remain untouched")
}

func TestFirstTopupReferralReward_DualSidedTPlusOneAndRefundCancel(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UserWallet{}, &AffiliateLedger{}, &AffiliateFirstTopupReward{}))
	common.QuotaPerUnit = float64(dollar)

	inviter := &User{Username: "ref-inviter", Password: "x", AffCode: "REF1", Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(inviter).Error)
	invitee := &User{Username: "ref-invitee", Password: "x", AffCode: "REF2", InviterId: inviter.Id, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(invitee).Error)

	now := int64(1762260000)
	firstOrder := &TopUp{
		UserId:        invitee.Id,
		Amount:        20,
		Money:         20,
		TradeNo:       "trade-first-topup-20",
		PaymentMethod: "wxpay",
		ProductType:   "enterprise_credit",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  now,
	}
	require.NoError(t, DB.Create(firstOrder).Error)

	reward := RecordFirstTopupReferralReward(invitee.Id, 20*dollar, firstOrder.TradeNo)
	require.NotNil(t, reward)
	assert.Equal(t, FirstTopupRewardStatusPending, reward.Status)
	assert.Equal(t, 5*dollar, reward.InviterRewardQuota)
	assert.Equal(t, 5*dollar, reward.InviteeRewardQuota)
	assert.Equal(t, now+FirstTopupReferralDelaySeconds, reward.EligibleAt)

	// Re-calling on a second order must not create a second reward
	secondOrder := &TopUp{
		UserId:        invitee.Id,
		Amount:        50,
		Money:         50,
		TradeNo:       "trade-second-topup-50",
		PaymentMethod: "wxpay",
		ProductType:   "enterprise_credit",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  now + 60,
	}
	require.NoError(t, DB.Create(secondOrder).Error)
	assert.Nil(t, RecordFirstTopupReferralReward(invitee.Id, 50*dollar, secondOrder.TradeNo))

	// Before 24h, settlement does nothing
	settledCount, err := SettleDueFirstTopupReferralRewards(now + 3600)
	require.NoError(t, err)
	assert.Equal(t, 0, settledCount)

	// After 24h, settlement grants 5 CNY quota to both inviter and invitee in enterprise wallet
	settledCount, err = SettleDueFirstTopupReferralRewards(now + FirstTopupReferralDelaySeconds + 1)
	require.NoError(t, err)
	assert.Equal(t, 1, settledCount)

	inviterQuota, err := GetUserQuotaForMarket(inviter.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	inviteeQuota, err := GetUserQuotaForMarket(invitee.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	assert.Equal(t, int(5*dollar), inviterQuota)
	assert.Equal(t, int(5*dollar), inviteeQuota)

	// Refund cancellation before T+1 prevents payout
	invitee2 := &User{Username: "ref-invitee-2", Password: "x", AffCode: "REF3", InviterId: inviter.Id, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(invitee2).Error)
	refundOrder := &TopUp{
		UserId:        invitee2.Id,
		Amount:        20,
		Money:         20,
		TradeNo:       "trade-refund-first-topup",
		PaymentMethod: "anyway",
		ProductType:   "enterprise_credit",
		ProductKey:    EnterpriseCardCreditProductID,
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  now,
	}
	require.NoError(t, DB.Create(refundOrder).Error)
	pendingReward := RecordFirstTopupReferralReward(invitee2.Id, 20*dollar, refundOrder.TradeNo)
	require.NotNil(t, pendingReward)
	require.NoError(t, CancelPendingFirstTopupRewardForOrderTx(DB, refundOrder.Id, "order_refunded"))

	settledAfterCancel, err := SettleDueFirstTopupReferralRewards(now + FirstTopupReferralDelaySeconds + 10)
	require.NoError(t, err)
	assert.Equal(t, 0, settledAfterCancel)
	invitee2Quota, err := GetUserQuotaForMarket(invitee2.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	assert.Equal(t, 0, invitee2Quota)

	// Mark refundOrder as refunded in AffiliateAdminRefundFact, then a later valid top-up for invitee2 replaces the cancelled reward
	require.NoError(t, DB.AutoMigrate(&AffiliateAdminRefundFact{}))
	require.NoError(t, DB.Create(&AffiliateAdminRefundFact{
		TopUpID:   refundOrder.Id,
		TradeNo:   refundOrder.TradeNo,
		AdminId:   1,
		CreatedAt: now + 10,
	}).Error)
	replacementOrder := &TopUp{
		UserId:        invitee2.Id,
		Amount:        30,
		Money:         30,
		TradeNo:       "trade-replacement-first-topup",
		PaymentMethod: "wxpay",
		ProductType:   "enterprise_credit",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  now + 100,
	}
	require.NoError(t, DB.Create(replacementOrder).Error)
	replacedReward := RecordFirstTopupReferralReward(invitee2.Id, 30*dollar, replacementOrder.TradeNo)
	require.NotNil(t, replacedReward)
	assert.Equal(t, FirstTopupRewardStatusPending, replacedReward.Status)
	assert.Equal(t, replacementOrder.Id, replacedReward.TopUpID)

	// Post-T+1 refund on firstOrder claws back granted reward from both inviter and invitee
	require.NoError(t, CancelPendingFirstTopupRewardForOrderTx(DB, firstOrder.Id, "post_settle_refund"))
	inviterQuotaAfterClawback, err := GetUserQuotaForMarket(inviter.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	inviteeQuotaAfterClawback, err := GetUserQuotaForMarket(invitee.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	assert.Equal(t, 0, inviterQuotaAfterClawback)
	assert.Equal(t, 0, inviteeQuotaAfterClawback)

	// Global market and supply pack do not trigger the CNY first-topup campaign
	invitee3 := &User{Username: "ref-invitee-3", Password: "x", AffCode: "REF4", InviterId: inviter.Id, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(invitee3).Error)
	globalOrder := &TopUp{
		UserId:        invitee3.Id,
		Amount:        20,
		Money:         20,
		TradeNo:       "trade-global-20",
		PaymentMethod: "stripe",
		ProductType:   "global_credit",
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  now,
	}
	require.NoError(t, DB.Create(globalOrder).Error)
	assert.Nil(t, RecordFirstTopupReferralReward(invitee3.Id, 20*dollar, globalOrder.TradeNo))

	supplyPackOrder := &TopUp{
		UserId:        invitee3.Id,
		Amount:        50,
		Money:         25,
		TradeNo:       "trade-supply-pack-25",
		PaymentMethod: "wxpay",
		ProductType:   TopUpProductTypeSupplyPack,
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  now,
	}
	require.NoError(t, DB.Create(supplyPackOrder).Error)
	assert.Nil(t, RecordFirstTopupReferralReward(invitee3.Id, 25*dollar, supplyPackOrder.TradeNo))
}
