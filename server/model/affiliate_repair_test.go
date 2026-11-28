package model

import (
	"errors"
	"math"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestAffiliateAwardFailureRollsBackPaymentThenRetrySucceeds(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "fail")
	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID:             invitee.Id,
		Provider:           "stripe",
		ProductID:          "global-credit-20",
		PaymentAmountMinor: 2000,
		PaymentCurrency:    "USD",
		EntryHost:          "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, SetPaymentProviderOrderID(payment.Id, "cs_fail"))

	var calls atomic.Int32
	AffiliateAwardWriteHook = func() error {
		if calls.Add(1) == 1 {
			return errors.New("injected affiliate award failure")
		}
		return nil
	}
	t.Cleanup(func() { AffiliateAwardWriteHook = nil })

	input := StripePaymentEventInput{
		EventID: "paid_fail", EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_fail", ProviderPaymentID: "pi_fail",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest_fail",
	}
	credited, replayed, err := ApplyStripePaymentEvent(input)
	require.Error(t, err)
	require.False(t, credited)
	require.False(t, replayed)

	var pending TopUp
	require.NoError(t, DB.First(&pending, topUp.Id).Error)
	require.Equal(t, common.TopUpStatusPending, pending.Status)
	inviteeWallet, err := GetUserQuotaForMarket(invitee.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, inviteeWallet)
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, balance.AffQuota)
	var awards int64
	require.NoError(t, DB.Model(&AffiliateAward{}).Where("top_up_id = ?", topUp.Id).Count(&awards).Error)
	require.Zero(t, awards)

	credited, replayed, err = ApplyStripePaymentEvent(input)
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	inviteeWallet, err = GetUserQuotaForMarket(invitee.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, int(topUp.Amount), inviteeWallet)
	balance, err = GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, balance.AffQuota)
}

func TestAffiliatePayPalAndAnywayCompletionAwardInsideProviderEntrypoint(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "prov")

	paypal, paypalTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: invitee.Id, Provider: "paypal", ProductID: "global-credit-20",
		PaymentAmountMinor: 2000, PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, SetPaymentProviderOrderID(paypal.Id, "pp_prov"))
	credited, _, err := ApplyPayPalPaymentEvent(PayPalPaymentEventInput{
		EventID: "paypal_paid_prov", EventType: "PAYMENT.CAPTURE.COMPLETED",
		ReferenceID: paypalTopUp.TradeNo, ProviderOrderID: "pp_prov", ProviderPaymentID: "CAP_PROV",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "paypal-prov",
	})
	require.NoError(t, err)
	require.True(t, credited)

	invitee2 := &User{Username: "aff-invitee-prov2", AffCode: "PR2", InviterId: inviter.Id, Status: 1}
	require.NoError(t, DB.Create(invitee2).Error)
	anyway, anywayTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: invitee2.Id, Provider: "anyway", ProductID: "global-credit-20",
		PaymentAmountMinor: 2000, PaymentCurrency: "USD", PaymentMethod: "card",
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	credited, _, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_paid_prov", EventType: "order.paid",
		ReferenceID: anywayTopUp.TradeNo, ProviderOrderID: "aw_prov", ProviderPaymentID: "ORD_PROV",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "anyway-prov",
	})
	require.NoError(t, err)
	require.True(t, credited)

	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 2_000_000, balance.AffQuota)
	require.Equal(t, paypal.TopUpID, paypalTopUp.Id)
	require.Equal(t, anyway.TopUpID, anywayTopUp.Id)
}

func TestEnterpriseInsertFreezesAndCompleteAwardsAtomically(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "entx")
	order := &TopUp{
		UserId: invitee.Id, Amount: 20, Money: 20, TradeNo: "ent-insert-1",
		PaymentMethod: "alipay", Status: common.TopUpStatusPending,
		ProductType: TopUpProductTypeEnterpriseCredit, CreateTime: common.GetTimestamp(),
	}
	require.NoError(t, order.Insert())
	var freeze AffiliateOrderFreeze
	require.NoError(t, DB.Where("top_up_id = ?", order.Id).First(&freeze).Error)
	require.Equal(t, inviter.Id, freeze.InviterUserID)

	var calls atomic.Int32
	AffiliateAwardWriteHook = func() error {
		if calls.Add(1) == 1 {
			return errors.New("injected enterprise award failure")
		}
		return nil
	}
	t.Cleanup(func() { AffiliateAwardWriteHook = nil })

	require.Error(t, ManualCompleteTopUp(order.TradeNo))
	var pending TopUp
	require.NoError(t, DB.First(&pending, order.Id).Error)
	require.Equal(t, common.TopUpStatusPending, pending.Status)
	enterpriseWallet, err := GetUserQuotaForMarket(invitee.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, enterpriseWallet)

	require.NoError(t, ManualCompleteTopUp(order.TradeNo))
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, balance.AffQuota)
}

func TestEnterpriseOldPendingCompleteDoesNotCreateFreeze(t *testing.T) {
	resetAffiliateMarketTables(t)
	_, invitee := createAffiliatePair(t, "oldp")
	order := &TopUp{
		UserId: invitee.Id, Amount: 10, Money: 10, TradeNo: "ent-old-pending",
		PaymentMethod: "wxpay", Status: common.TopUpStatusPending,
		ProductType: TopUpProductTypeEnterpriseCredit, CreateTime: common.GetTimestamp(),
	}
	require.NoError(t, DB.Create(order).Error)
	require.NoError(t, ManualCompleteTopUp(order.TradeNo))
	var freezeCount int64
	require.NoError(t, DB.Model(&AffiliateOrderFreeze{}).Where("top_up_id = ?", order.Id).Count(&freezeCount).Error)
	require.Zero(t, freezeCount)
	var awards int64
	require.NoError(t, DB.Model(&AffiliateAward{}).Where("top_up_id = ?", order.Id).Count(&awards).Error)
	require.Zero(t, awards)
}

func TestOverseasAffiliateReversalQuotaExactAndOverflowSafe(t *testing.T) {
	require.EqualValues(t, 100, overseasAffiliateReversalQuota(100, 2000, 2000))
	require.EqualValues(t, 0, overseasAffiliateReversalQuota(100, 2000, 0))
	awarded := int64(math.MaxInt64 / 2)
	got := overseasAffiliateReversalQuota(awarded, 5, 3)
	require.Greater(t, got, int64(0))
	require.LessOrEqual(t, got, awarded)
	require.Equal(t, awarded, overseasAffiliateReversalQuota(awarded, 5, 5))
}

func TestReverseOverseasAffiliateTxPropagatesQueryError(t *testing.T) {
	resetAffiliateMarketTables(t)
	tx := DB.Begin()
	require.NoError(t, tx.Error)
	require.NoError(t, tx.Rollback().Error)
	err := reverseOverseasAffiliateTx(tx, 1, 100, 10, 10, "rolled-back-tx")
	require.Error(t, err)
}

func TestStripeCumulativeRefundsAreMonotonicAndFinalEqualsAward(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "mono")
	payment, _ := payGlobalOrder(t, invitee, 2000)
	require.NoError(t, DB.First(payment, payment.Id).Error)

	_, err := ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "ref_30", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 30,
		Currency: "USD", PayloadDigest: "ref-30",
	})
	require.NoError(t, err)
	_, err = ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "ref_50", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 50,
		Currency: "USD", PayloadDigest: "ref-50",
	})
	require.NoError(t, err)
	_, err = ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "ref_stale_30", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 30,
		Currency: "USD", PayloadDigest: "ref-stale-30",
	})
	require.NoError(t, err)
	var afterStale PaymentTransaction
	require.NoError(t, DB.First(&afterStale, payment.Id).Error)
	require.EqualValues(t, 50, afterStale.RefundAmountMinor)

	_, err = ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "ref_100", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 100,
		Currency: "USD", PayloadDigest: "ref-100",
	})
	require.NoError(t, err)
	_, err = ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "ref_full", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 2000,
		Currency: "USD", PayloadDigest: "ref-full",
	})
	require.NoError(t, err)

	var freeze AffiliateOrderFreeze
	require.NoError(t, DB.Where("top_up_id = ?", payment.TopUpID).First(&freeze).Error)
	require.Equal(t, freeze.AwardedQuota, freeze.ReversedQuota)
	balance, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, balance.AffQuota)
}

func TestPayPalIncrementalRefundReplayAndDisputeDoesNotReverse(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "ppinc")
	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: invitee.Id, Provider: "paypal", ProductID: "global-credit-20",
		PaymentAmountMinor: 2000, PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, SetPaymentProviderOrderID(payment.Id, "pp_inc"))
	_, _, err = ApplyPayPalPaymentEvent(PayPalPaymentEventInput{
		EventID: "paypal_paid_inc", EventType: "PAYMENT.CAPTURE.COMPLETED",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "pp_inc", ProviderPaymentID: "CAP_INC",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "paypal-inc-paid",
	})
	require.NoError(t, err)
	require.NoError(t, DB.First(payment, payment.Id).Error)

	replayed, err := ApplyPayPalRefundEvent(PayPalRefundEventInput{
		EventID: "pp_ref_1", EventType: "PAYMENT.CAPTURE.REFUNDED",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 500,
		Currency: "USD", PayloadDigest: "pp-ref-1",
	})
	require.NoError(t, err)
	require.False(t, replayed)
	replayed, err = ApplyPayPalRefundEvent(PayPalRefundEventInput{
		EventID: "pp_ref_1", EventType: "PAYMENT.CAPTURE.REFUNDED",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 500,
		Currency: "USD", PayloadDigest: "pp-ref-1",
	})
	require.NoError(t, err)
	require.True(t, replayed)
	replayed, err = ApplyPayPalRefundEvent(PayPalRefundEventInput{
		EventID: "pp_ref_2", EventType: "PAYMENT.CAPTURE.REFUNDED",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 500,
		Currency: "USD", PayloadDigest: "pp-ref-2",
	})
	require.NoError(t, err)
	require.False(t, replayed)

	beforeDispute, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	_, err = ApplyPayPalDisputeEvent(PayPalRefundEventInput{
		EventID: "pp_dispute", EventType: "CUSTOMER.DISPUTE.CREATED",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 1000,
		Currency: "USD", PayloadDigest: "pp-dispute",
	})
	require.NoError(t, err)
	afterDispute, err := GetAffiliateBalance(inviter.Id, WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, beforeDispute.AffQuota, afterDispute.AffQuota)
	require.Equal(t, beforeDispute.AffDebt, afterDispute.AffDebt)
}

func TestAffiliateReverseFailureRollsBackPaymentRefund(t *testing.T) {
	resetAffiliateMarketTables(t)
	_, invitee := createAffiliatePair(t, "revrb")
	payment, _ := payGlobalOrder(t, invitee, 2000)
	require.NoError(t, DB.First(payment, payment.Id).Error)
	AffiliateReverseWriteHook = func() error { return errors.New("injected reverse failure") }
	t.Cleanup(func() { AffiliateReverseWriteHook = nil })
	_, err := ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "ref_rb", EventType: "charge.refunded",
		ProviderPaymentID: payment.ProviderPaymentID, RefundAmountMinor: 500,
		Currency: "USD", PayloadDigest: "ref-rb",
	})
	require.Error(t, err)
	var fresh PaymentTransaction
	require.NoError(t, DB.First(&fresh, payment.Id).Error)
	require.EqualValues(t, 0, fresh.RefundAmountMinor)
	require.Equal(t, PaymentStatusPaid, fresh.Status)
}

func TestAdminAffiliateRefundFactEnterpriseAndAnyway(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "admr")
	admin := &User{Username: "admin-refund", AffCode: "ADM1", Role: common.RoleAdminUser, Status: 1}
	require.NoError(t, DB.Create(admin).Error)

	order := &TopUp{
		UserId: invitee.Id, Amount: 20, Money: 20, TradeNo: "ent-refund-fact",
		PaymentMethod: "alipay", Status: common.TopUpStatusPending,
		ProductType: TopUpProductTypeEnterpriseCredit, CreateTime: common.GetTimestamp(),
	}
	require.NoError(t, order.Insert())
	require.NoError(t, ManualCompleteTopUp(order.TradeNo))
	beforeWallet, err := GetUserQuotaForMarket(invitee.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)

	result, err := RecordAdminAffiliateRefundFact(admin.Id, order.TradeNo, 10, "customer refunded in channel", "admin-refund-key-0001")
	require.NoError(t, err)
	require.False(t, result.Replayed)
	replay, err := RecordAdminAffiliateRefundFact(admin.Id, order.TradeNo, 10, "customer refunded in channel", "admin-refund-key-0001")
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	_, err = RecordAdminAffiliateRefundFact(admin.Id, order.TradeNo, 12, "different amount", "admin-refund-key-0001")
	require.ErrorIs(t, err, ErrAffiliateAdminRefundIdempotencyConflict)

	full, err := RecordAdminAffiliateRefundFact(admin.Id, order.TradeNo, 20, "full refund", "admin-refund-key-0002")
	require.NoError(t, err)
	require.False(t, full.Replayed)
	var freeze AffiliateOrderFreeze
	require.NoError(t, DB.Where("top_up_id = ?", order.Id).First(&freeze).Error)
	require.Equal(t, freeze.AwardedQuota, freeze.ReversedQuota)
	afterWallet, err := GetUserQuotaForMarket(invitee.Id, WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, beforeWallet, afterWallet)

	stripePayment, stripeTopUp := payGlobalOrder(t, invitee, 2000)
	_, err = RecordAdminAffiliateRefundFact(admin.Id, stripeTopUp.TradeNo, 5, "nope", "admin-refund-key-stripe")
	require.ErrorIs(t, err, ErrAffiliateAdminRefundNotAllowed)
	require.NotZero(t, stripePayment.Id)

	invitee3 := &User{Username: "aff-invitee-anyway-rf", AffCode: "AWR", InviterId: inviter.Id, Status: 1}
	require.NoError(t, DB.Create(invitee3).Error)
	anywayPay, anywayTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: invitee3.Id, Provider: "anyway", ProductID: "global-credit-20",
		PaymentAmountMinor: 2000, PaymentCurrency: "USD", PaymentMethod: "card",
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	_, _, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_paid_rf", EventType: "order.paid",
		ReferenceID: anywayTopUp.TradeNo, ProviderOrderID: "aw_rf", ProviderPaymentID: "ORD_RF",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "anyway-rf",
	})
	require.NoError(t, err)
	inviteeWalletBefore, err := GetUserQuotaForMarket(invitee3.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	anywayResult, err := RecordAdminAffiliateRefundFact(admin.Id, anywayTopUp.TradeNo, 10, "recorded anyway refund", "admin-refund-key-anyway-0001")
	require.NoError(t, err)
	require.False(t, anywayResult.Replayed)
	var anywayFresh PaymentTransaction
	require.NoError(t, DB.First(&anywayFresh, anywayPay.Id).Error)
	require.EqualValues(t, 1000, anywayFresh.RefundAmountMinor)
	inviteeWalletAfter, err := GetUserQuotaForMarket(invitee3.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, inviteeWalletBefore, inviteeWalletAfter)
	var anywayFreeze AffiliateOrderFreeze
	require.NoError(t, DB.Where("top_up_id = ?", anywayTopUp.Id).First(&anywayFreeze).Error)
	require.EqualValues(t, anywayFreeze.AwardedQuota/2, anywayFreeze.ReversedQuota)
}

func TestDomesticRewardLogsExcludeOverseasAndKeepDomestic(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "logs")
	RewardInviterForTopup(invitee.Id, 1_000_000)
	RecordLogForMarket(inviter.Id, LogTypeSystem, "邀请用户 9 充值获得返佣 $2.00", WalletMarketGlobal)
	RecordLogForMarket(inviter.Id, LogTypeSystem, "邀请用户 9 充值获得返佣 ¥2.00", WalletMarketEnterprise)
	logs, total, err := ListAffiliateRewardLogs(inviter.Id, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, logs, 1)
	require.Contains(t, logs[0].Content, "返佣")
	require.NotEqual(t, WalletMarketGlobal, logs[0].Market)
	require.NotEqual(t, WalletMarketEnterprise, logs[0].Market)
}

func TestValidateAffiliateRateRejectsNonFiniteAndPreservesZero(t *testing.T) {
	require.Error(t, ValidateAffiliateRate(math.NaN()))
	require.Error(t, ValidateAffiliateRate(math.Inf(1)))
	require.NoError(t, ValidateAffiliateRate(0))
	require.NoError(t, ValidateAffiliateRate(0.1))
	require.Zero(t, AffiliateQuotaFromMoney(math.NaN()))
	require.Zero(t, AffiliateQuotaFromMoney(math.Inf(1)))
	require.Zero(t, AffiliateQuotaFromMoney(0))
}

func TestAffiliateTransferAndWithdrawalIdempotency(t *testing.T) {
	resetAffiliateMarketTables(t)
	inviter, invitee := createAffiliatePair(t, "idemp")
	payGlobalOrder(t, invitee, 2000)
	first, err := TransferAffiliateQuotaToWalletWithKey(inviter.Id, WalletMarketGlobal, 500_000, "aff-transfer-key-0001")
	require.NoError(t, err)
	replay, err := TransferAffiliateQuotaToWalletWithKey(inviter.Id, WalletMarketGlobal, 500_000, "aff-transfer-key-0001")
	require.NoError(t, err)
	require.Equal(t, first.Id, replay.Id)
	_, err = TransferAffiliateQuotaToWalletWithKey(inviter.Id, WalletMarketGlobal, 1_000_000, "aff-transfer-key-0001")
	require.ErrorIs(t, err, ErrAffiliateIdempotencyConflict)

	wd1, err := CreateAffiliateWithdrawalForMarketWithKey(inviter.Id, inviter.Id, 500_000, "settled", WalletMarketGlobal, "aff-withdraw-key-0001")
	require.NoError(t, err)
	wdReplay, err := CreateAffiliateWithdrawalForMarketWithKey(inviter.Id, inviter.Id, 500_000, "settled", WalletMarketGlobal, "aff-withdraw-key-0001")
	require.NoError(t, err)
	require.Equal(t, wd1.Id, wdReplay.Id)
	_, err = CreateAffiliateWithdrawalForMarketWithKey(inviter.Id, inviter.Id, 500_000, "other remark", WalletMarketGlobal, "aff-withdraw-key-0001")
	require.ErrorIs(t, err, ErrAffiliateIdempotencyConflict)

	invitee2 := &User{Username: "aff-invitee-idemp2", AffCode: "ID2", InviterId: inviter.Id, Status: 1}
	require.NoError(t, DB.Create(invitee2).Error)
	payGlobalOrder(t, invitee2, 2000)
	second, err := TransferAffiliateQuotaToWalletWithKey(inviter.Id, WalletMarketGlobal, 500_000, "aff-transfer-key-0002")
	require.NoError(t, err)
	require.NotEqual(t, first.Id, second.Id)
}

func TestBusinessAffiliateWithdrawalsConvertOnlyGlobalUSD(t *testing.T) {
	resetAffiliateMarketTables(t)
	previousQuota := common.QuotaPerUnit
	previousRate := operation_setting.USDExchangeRate
	common.QuotaPerUnit = 100
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuota
		operation_setting.USDExchangeRate = previousRate
	})
	now := common.GetTimestamp()
	require.NoError(t, DB.Create(&[]AffiliateWithdrawal{
		{UserId: 1, AdminId: 1, Amount: 100, Status: AffiliateWithdrawalStatusCompleted, Market: WalletMarketDomestic, CreatedAt: now, UpdatedAt: now},
		{UserId: 2, AdminId: 1, Amount: 100, Status: AffiliateWithdrawalStatusCompleted, Market: WalletMarketEnterprise, CreatedAt: now, UpdatedAt: now},
		{UserId: 3, AdminId: 1, Amount: 100, Status: AffiliateWithdrawalStatusCompleted, Market: WalletMarketGlobal, CreatedAt: now, UpdatedAt: now},
	}).Error)
	amounts, err := businessAffiliateWithdrawalAmountsBetween(now-10, now+10, nil, 7)
	require.NoError(t, err)
	require.EqualValues(t, 3, amounts.TotalCount)
	require.InDelta(t, 9, amounts.TotalCost, 0.000001)

	require.NoError(t, DB.Create(&User{Username: "biz-aff-dom", AffCode: "BAD1", AffQuota: 300, AffHistoryQuota: 400, Status: 1}).Error)
	require.NoError(t, DB.Create(&AffiliateWallet{UserID: 3, Market: WalletMarketGlobal, AffQuota: 700, AffHistory: 800}).Error)
	require.NoError(t, DB.Create(&AffiliateTransfer{UserId: 1, Market: WalletMarketDomestic, Amount: 50, CreatedAt: now, UpdatedAt: now}).Error)
	require.NoError(t, DB.Create(&AffiliateTransfer{UserId: 3, Market: WalletMarketGlobal, Amount: 90, CreatedAt: now, UpdatedAt: now}).Error)
	summary, err := businessAffiliateSummary(7)
	require.NoError(t, err)
	require.EqualValues(t, 300, summary.CurrentRewardQuota)
	require.EqualValues(t, 50, summary.TransferredQuota)
	require.EqualValues(t, 100, summary.WithdrawnQuota)
	require.EqualValues(t, 700, summary.Markets[WalletMarketGlobal].CurrentRewardQuota)
	require.EqualValues(t, 90, summary.Markets[WalletMarketGlobal].TransferredQuota)
	require.EqualValues(t, 100, summary.Markets[WalletMarketGlobal].WithdrawnQuota)
	require.EqualValues(t, 100, summary.Markets[WalletMarketEnterprise].WithdrawnQuota)
}

func TestValidateOptionRejectsNonFiniteAffiliateRates(t *testing.T) {
	require.Error(t, validateOptionValue("QuotaForInviterRate", "NaN"))
	require.Error(t, validateOptionValue("QuotaForInviterRateGlobal", "Inf"))
	require.Error(t, validateOptionValue("QuotaForInviterRateEnterprise", "-Inf"))
	require.NoError(t, validateOptionValue("QuotaForInviterRateGlobal", "0"))
	require.NoError(t, validateOptionValue("QuotaForInviterRateEnterprise", "0.10"))
}
