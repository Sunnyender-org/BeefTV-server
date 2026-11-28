package model

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func resetAffiliateMarketTables(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(
		&User{},
		&UserWallet{},
		&Log{},
		&TopUp{},
		&PaymentTransaction{},
		&PaymentEvent{},
		&AffiliateWallet{},
		&AffiliateRateOverride{},
		&AffiliateOrderFreeze{},
		&AffiliateAward{},
		&AffiliateClawback{},
		&AffiliateLedger{},
		&AffiliateTransfer{},
		&AffiliateWithdrawal{},
		&AffiliateAdminRefundFact{},
	))
	truncateTables(t)
	prevUnit := common.QuotaPerUnit
	prevDomestic := common.QuotaForInviterRate
	prevGlobal := common.QuotaForInviterRateGlobal
	prevEnterprise := common.QuotaForInviterRateEnterprise
	common.QuotaPerUnit = 500_000
	common.QuotaForInviterRate = 0.2
	common.QuotaForInviterRateGlobal = 0.10
	common.QuotaForInviterRateEnterprise = 0.10
	t.Cleanup(func() {
		common.QuotaPerUnit = prevUnit
		common.QuotaForInviterRate = prevDomestic
		common.QuotaForInviterRateGlobal = prevGlobal
		common.QuotaForInviterRateEnterprise = prevEnterprise
	})
}

func createAffiliatePair(t *testing.T, suffix string) (inviter *User, invitee *User) {
	t.Helper()
	inviter = &User{
		Username:        "aff-inviter-" + suffix,
		AffCode:         "AI" + suffix,
		Status:          1,
		AffQuota:        700,
		AffHistoryQuota: 900,
	}
	invitee = &User{
		Username: "aff-invitee-" + suffix,
		AffCode:  "AE" + suffix,
		Status:   1,
	}
	require.NoError(t, DB.Create(inviter).Error)
	invitee.InviterId = inviter.Id
	require.NoError(t, DB.Create(invitee).Error)
	return inviter, invitee
}

func payGlobalOrder(t *testing.T, invitee *User, amountMinor int64) (*PaymentTransaction, *TopUp) {
	t.Helper()
	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID:             invitee.Id,
		Provider:           "stripe",
		ProductID:          "global-credit-20",
		PaymentAmountMinor: amountMinor,
		PaymentCurrency:    "USD",
		EntryHost:          "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, SetPaymentProviderOrderID(payment.Id, "cs_"+topUp.TradeNo))
	credited, replayed, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID:           "paid_" + topUp.TradeNo,
		EventType:         "checkout.session.completed",
		ReferenceID:       topUp.TradeNo,
		ProviderOrderID:   "cs_" + topUp.TradeNo,
		ProviderPaymentID: "pi_" + topUp.TradeNo,
		AmountMinor:       amountMinor,
		Currency:          "USD",
		PayloadDigest:     "digest_" + topUp.TradeNo,
	})
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	return payment, topUp
}

func TestAffiliateThreeMarketsStayIsolated(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "iso")
	domesticRate := 0.5
	require.NoError(t, SetAffiliateRateOverride(inviter.Id, WalletMarketDomestic, &domesticRate))

	RewardInviterForTopup(invitee.Id, 1_000_000)
	_, topUp := payGlobalOrder(t, invitee, 2000)

	enterpriseOrder := &TopUp{
		UserId:        invitee.Id,
		Amount:        30,
		Money:         30,
		TradeNo:       "ent-iso-1",
		PaymentMethod: "wxpay",
		Status:        common.TopUpStatusSuccess,
		ProductType:   TopUpProductTypeEnterpriseCredit,
		CompleteTime:  common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(enterpriseOrder).Error)
	require.NoError(t, FreezeAffiliateForTopUp(enterpriseOrder))
	require.NoError(t, AwardFrozenAffiliateForTopUp(enterpriseOrder))

	var fresh User
	require.NoError(t, DB.First(&fresh, inviter.Id).Error)
	require.Equal(t, 700+500_000, fresh.AffQuota, "domestic personal override must not leak")
	require.Equal(t, 900+500_000, fresh.AffHistoryQuota)

	globalBal, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, globalBal.AffQuota)
	enterpriseBal, err := GetAffiliateBalance(inviter.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1_500_000, enterpriseBal.AffQuota)

	domesticWallet, err := GetUserQuotaForMarket(inviter.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Zero(t, domesticWallet)
	inviterGlobal, err := GetUserQuotaForMarket(inviter.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, inviterGlobal)
	inviteeGlobal, err := GetUserQuotaForMarket(invitee.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, int(topUp.Amount), inviteeGlobal)
}

func TestAffiliateActualPayExcludesGrantAndUsesFrozenRate(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "pay")
	override := 0.25
	require.NoError(t, SetAffiliateRateOverride(inviter.Id, WalletMarketGlobal, &override))

	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID:             invitee.Id,
		Provider:           "stripe",
		ProductID:          "global-credit-20",
		PaymentAmountMinor: 1000,
		PaymentCurrency:    "USD",
		EntryHost:          "global.beefapi.com",
	})
	require.NoError(t, err)
	var freeze AffiliateOrderFreeze
	require.NoError(t, DB.Where("top_up_id = ?", topUp.Id).First(&freeze).Error)
	require.Equal(t, inviter.Id, freeze.InviterUserID)
	require.InDelta(t, 0.25, freeze.Rate, 1e-9)

	later := 0.9
	require.NoError(t, SetAffiliateRateOverride(inviter.Id, WalletMarketGlobal, &later))
	require.NoError(t, SetPaymentProviderOrderID(payment.Id, "cs_pay"))
	_, _, err = ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "paid_pay", EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_pay", ProviderPaymentID: "pi_pay",
		AmountMinor: 1000, Currency: "USD", PayloadDigest: "digest_pay",
	})
	require.NoError(t, err)

	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1_250_000, balance.AffQuota, "commission uses actual $10 pay at frozen 25%, not granted credit or later 90%")
	require.EqualValues(t, 1_250_000, balance.AffHistory)
}

func TestAffiliateZeroOverrideDisablesAndNullInherits(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "rate")
	zero := 0.0
	require.NoError(t, SetAffiliateRateOverride(inviter.Id, WalletMarketGlobal, &zero))
	payGlobalOrder(t, invitee, 2000)
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, balance.AffQuota)

	require.NoError(t, SetAffiliateRateOverride(inviter.Id, WalletMarketGlobal, nil))
	invitee2 := &User{Username: "aff-invitee-rate2", AffCode: "AR2", InviterId: inviter.Id, Status: 1}
	require.NoError(t, DB.Create(invitee2).Error)
	payGlobalOrder(t, invitee2, 2000)
	balance, err = GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, balance.AffQuota)
}

func TestAffiliatePaymentReplayAndConcurrentAwardOnce(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "once")
	payment, topUp := payGlobalOrder(t, invitee, 2000)

	credited, replayed, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "paid_" + topUp.TradeNo, EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_" + topUp.TradeNo, ProviderPaymentID: "pi_" + topUp.TradeNo,
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest_" + topUp.TradeNo,
	})
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)

	var awards int64
	require.NoError(t, DB.Model(&AffiliateAward{}).Where("top_up_id = ?", topUp.Id).Count(&awards).Error)
	require.EqualValues(t, 1, awards)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = awardFrozenAffiliateCommission(topUp.Id)
		}()
	}
	wg.Wait()
	require.NoError(t, DB.Model(&AffiliateAward{}).Where("top_up_id = ?", topUp.Id).Count(&awards).Error)
	require.EqualValues(t, 1, awards)
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, balance.AffQuota)
	require.Equal(t, payment.TopUpID, topUp.Id)
}

func TestAffiliatePartialThenFullRefundCreatesDebtWithoutTouchingWallet(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "ref")
	payment, _ := payGlobalOrder(t, invitee, 2000)
	require.NoError(t, DB.First(payment, payment.Id).Error)

	_, err := TransferAffiliateQuotaToWallet(inviter.Id, WalletMarketGlobal, 1_000_000)
	require.NoError(t, err)
	wallet, err := GetUserQuotaForMarket(inviter.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 1_000_000, wallet)

	replayed, err := ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "refund_partial", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 500,
		Currency: "USD", PayloadDigest: "refund-partial",
	})
	require.NoError(t, err)
	require.False(t, replayed)
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, balance.AffQuota)
	require.EqualValues(t, 250_000, balance.AffDebt)

	replayed, err = ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "refund_partial", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 500,
		Currency: "USD", PayloadDigest: "refund-partial",
	})
	require.NoError(t, err)
	require.True(t, replayed)

	replayed, err = ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "refund_full", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 2000,
		Currency: "USD", PayloadDigest: "refund-full",
	})
	require.NoError(t, err)
	require.False(t, replayed)
	balance, err = GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, balance.AffQuota)
	require.EqualValues(t, 1_000_000, balance.AffDebt)

	afterWallet, err := GetUserQuotaForMarket(inviter.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, wallet, afterWallet, "refund must not debit the regular wallet")
	domestic, err := GetUserQuotaForMarket(inviter.Id, WalletMarketDomestic, true)
	require.NoError(t, err)
	require.Zero(t, domestic)

	invitee2 := &User{Username: "aff-invitee-ref2", AffCode: "RF2", InviterId: inviter.Id, Status: 1}
	require.NoError(t, DB.Create(invitee2).Error)
	payGlobalOrder(t, invitee2, 2000)
	balance, err = GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, balance.AffQuota)
	require.Zero(t, balance.AffDebt)
	require.EqualValues(t, 2_000_000, balance.AffHistory)
}

func TestAffiliateTransferAndWithdrawalStayOnRequestedMarket(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "move")
	payGlobalOrder(t, invitee, 2000)
	enterpriseOrder := &TopUp{
		UserId: invitee.Id, Amount: 30, Money: 30, TradeNo: "ent-move",
		PaymentMethod: "wxpay", Status: common.TopUpStatusSuccess,
		ProductType: TopUpProductTypeEnterpriseCredit, CompleteTime: common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(enterpriseOrder).Error)
	require.NoError(t, FreezeAffiliateForTopUp(enterpriseOrder))
	require.NoError(t, AwardFrozenAffiliateForTopUp(enterpriseOrder))

	_, err := TransferAffiliateQuotaToWallet(inviter.Id, WalletMarketGlobal, 500_000)
	require.NoError(t, err)
	_, err = TransferAffiliateQuotaToWallet(inviter.Id, WalletMarketEnterprise, 1_000_000)
	require.NoError(t, err)
	_, err = CreateAffiliateWithdrawalForMarket(inviter.Id, inviter.Id, 500_000, "global offline", WalletMarketGlobal)
	require.NoError(t, err)

	globalWallet, err := GetUserQuotaForMarket(inviter.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	enterpriseWallet, err := GetUserQuotaForMarket(inviter.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 500_000, globalWallet)
	require.Equal(t, 1_000_000, enterpriseWallet)

	var fresh User
	require.NoError(t, DB.First(&fresh, inviter.Id).Error)
	require.Equal(t, 700, fresh.AffQuota)
	require.Equal(t, 0, fresh.Quota)

	_, err = TransferAffiliateQuotaToWallet(inviter.Id, WalletMarketGlobal, 500_000)
	require.Error(t, err)
	_, err = CreateAffiliateWithdrawalForMarket(inviter.Id, inviter.Id, 1_000_000, "too much", WalletMarketEnterprise)
	require.Error(t, err)

	_, err = TransferAffiliateQuotaToWallet(inviter.Id, WalletMarketEnterprise, 500_000)
	require.NoError(t, err)
	_, err = TransferAffiliateQuotaToWallet(inviter.Id, WalletMarketEnterprise, 500_000)
	require.Error(t, err)
}

func TestAffiliateRegistrationBonusSkippedOverseas(t *testing.T) {
	resetAffiliateMarketTables(t)
	prevInviter, prevInvitee := common.QuotaForInviter, common.QuotaForInvitee
	common.QuotaForInviter, common.QuotaForInvitee = 100, 50
	t.Cleanup(func() {
		common.QuotaForInviter, common.QuotaForInvitee = prevInviter, prevInvitee
	})
	inviter := &User{Username: "bonus-inviter", AffCode: "BON1", Status: 1}
	require.NoError(t, DB.Create(inviter).Error)
	invitee := &User{
		Username:           "bonus-invitee",
		AffCode:            "BON2",
		Status:             1,
		InviterId:          inviter.Id,
		RegistrationMarket: WalletMarketGlobal,
	}
	require.NoError(t, invitee.Insert(inviter.Id))
	var fresh User
	require.NoError(t, DB.First(&fresh, inviter.Id).Error)
	require.Zero(t, fresh.AffQuota)
	require.Zero(t, fresh.AffCount)
	var created User
	require.NoError(t, DB.First(&created, invitee.Id).Error)
	require.Equal(t, inviter.Id, created.InviterId)
	require.Equal(t, common.QuotaForNewUser, created.Quota)
}

func TestAffiliateDefaultRatesAreIndependent(t *testing.T) {
	resetAffiliateMarketTables(t)
	require.InDelta(t, 0.2, DefaultAffiliateRate(WalletMarketDomestic), 1e-9)
	require.InDelta(t, 0.10, DefaultAffiliateRate(WalletMarketGlobal), 1e-9)
	require.InDelta(t, 0.10, DefaultAffiliateRate(WalletMarketEnterprise), 1e-9)
	domestic := 0.4
	require.NoError(t, SetAffiliateRateOverride(1, WalletMarketDomestic, &domestic))
	resolved, err := ResolveAffiliateRate(1, WalletMarketGlobal)
	require.NoError(t, err)
	require.InDelta(t, 0.10, resolved.Rate, 1e-9)
	require.False(t, resolved.Overridden)
}
