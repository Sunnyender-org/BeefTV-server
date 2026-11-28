package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func requireGlobalTopupCompletionEffects(t *testing.T, userID int, payment *PaymentTransaction, topUp *TopUp) {
	t.Helper()
	var persistedPayment PaymentTransaction
	require.NoError(t, DB.First(&persistedPayment, payment.Id).Error)
	payment = &persistedPayment
	billingKey := globalTopupCompletionBillingKey(topUp.TradeNo)
	var log Log
	require.NoError(t, LOG_DB.Where("billing_key = ?", billingKey).First(&log).Error)
	require.Equal(t, userID, log.UserId)
	require.Equal(t, LogTypeTopup, log.Type)
	require.Equal(t, WalletMarketGlobal, log.Market)
	require.Equal(t, WalletMarketGlobal, log.SiteVariant)
	require.Equal(t, WalletMarketGlobal, log.TokenSiteScope)
	require.Equal(t, "USD", log.BillingCurrency)
	require.Equal(t, payment.PricebookID, log.PricebookID)
	require.EqualValues(t, payment.QuotaGranted, log.Quota)
	require.Equal(t, topUp.TradeNo, log.RequestId)
	other, err := common.StrToMap(log.Other)
	require.NoError(t, err)
	require.Equal(t, payment.Source, other["source"])
	require.Equal(t, payment.Campaign, other["campaign"])
	require.Equal(t, payment.PaymentCurrency, other["payment_currency"])
	require.EqualValues(t, payment.PaymentAmountMinor, other["payment_amount_minor"])
	require.Equal(t, payment.ProviderOrderID, other["provider_order_id"])

	var logCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("billing_key = ?", billingKey).Count(&logCount).Error)
	require.EqualValues(t, 1, logCount)

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_id = ?", "topup:"+topUp.TradeNo).First(&event).Error)
	require.Equal(t, AnalyticsEventTopUp, event.EventType)
	require.Equal(t, topUp.TradeNo, event.OrderID)
	require.Equal(t, payment.Source, event.Source)
	require.Equal(t, payment.Campaign, event.Campaign)
	require.Equal(t, float64(payment.PaymentAmountMinor)/100, event.AmountUSD)
	require.Zero(t, event.AmountCNY)
	require.Equal(t, payment.QuotaGranted, event.Quota)
	metadata, err := common.StrToMap(event.MetadataText)
	require.NoError(t, err)
	require.Equal(t, payment.ProviderOrderID, metadata["provider_order_id"])

	globalLogs, globalTotal, err := GetUserLogs(userID, LogTypeTopup, 0, 0, "", "", 0, 10, "", "", false, WalletMarketGlobal)
	require.NoError(t, err)
	require.EqualValues(t, 1, globalTotal)
	require.Len(t, globalLogs, 1)
	_, domesticTotal, err := GetUserLogs(userID, LogTypeTopup, 0, 0, "", "", 0, 10, "", "", false, WalletMarketDomestic)
	require.NoError(t, err)
	require.Zero(t, domesticTotal)
}

func createGlobalPaymentFixture(t *testing.T, source string, campaign string) (*User, *PaymentTransaction, *TopUp) {
	return createGlobalPaymentFixtureForProvider(t, "stripe", source, campaign)
}

func createGlobalPaymentFixtureForProvider(t *testing.T, provider string, source string, campaign string) (*User, *PaymentTransaction, *TopUp) {
	t.Helper()
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "x", Quota: 100}
	require.NoError(t, DB.Create(user).Error)
	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: provider, ProductID: "global-credit-20", PaymentAmountMinor: 2000,
		PaymentCurrency: "USD", QuotaGranted: 10_000_000, Source: source,
		Campaign: campaign, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	providerOrderID := "cs_test_global"
	if provider == "paypal" {
		providerOrderID = "paypal_order_global"
	}
	require.NoError(t, SetPaymentProviderOrderID(payment.Id, providerOrderID))
	return user, payment, topUp
}

func TestApplyPayPalPaymentEventCreditsExactlyOnceAndRejectsWrongFacts(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "paypal", "g2m", "paypal-launch")
	wrongCases := []PayPalPaymentEventInput{
		{EventID: "paypal_wrong_currency", EventType: "PAYMENT.CAPTURE.COMPLETED", ReferenceID: topUp.TradeNo, ProviderOrderID: "paypal_order_global", ProviderPaymentID: "CAPTURE-1", AmountMinor: 2000, Currency: "EUR", PayloadDigest: "paypal-digest-1"},
		{EventID: "paypal_wrong_amount", EventType: "PAYMENT.CAPTURE.COMPLETED", ReferenceID: topUp.TradeNo, ProviderOrderID: "paypal_order_global", ProviderPaymentID: "CAPTURE-1", AmountMinor: 1999, Currency: "USD", PayloadDigest: "paypal-digest-2"},
		{EventID: "paypal_wrong_order", EventType: "PAYMENT.CAPTURE.COMPLETED", ReferenceID: topUp.TradeNo, ProviderOrderID: "PAYPAL-OTHER", ProviderPaymentID: "CAPTURE-1", AmountMinor: 2000, Currency: "USD", PayloadDigest: "paypal-digest-3"},
	}
	for _, input := range wrongCases {
		credited, replayed, err := ApplyPayPalPaymentEvent(input)
		require.Error(t, err)
		require.False(t, credited)
		require.False(t, replayed)
	}

	input := PayPalPaymentEventInput{
		EventID: "paypal_paid_once", EventType: "PAYMENT.CAPTURE.COMPLETED",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "paypal_order_global", ProviderPaymentID: "CAPTURE-1",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "paypal-digest-paid",
	}
	credited, replayed, err := ApplyPayPalPaymentEvent(input)
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	credited, replayed, err = ApplyPayPalPaymentEvent(input)
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)

	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusPaid, freshPayment.Status)
	require.Equal(t, "CAPTURE-1", freshPayment.ProviderPaymentID)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)
}

func TestApplyAnywayPaymentEventCreditsExactlyOnceFromServerFacts(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "g2m", "anyway-launch")
	input := AnywayPaymentEventInput{
		EventID: "anyway_paid_once", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", ProviderPaymentID: "ORD_ANYWAY",
		AmountMinor: 2000, Currency: "usd", FXStatus: "settlement_pending", PayloadDigest: "anyway-digest",
	}
	credited, replayed, err := ApplyAnywayPaymentEvent(input)
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	credited, replayed, err = ApplyAnywayPaymentEvent(input)
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusPaid, freshPayment.Status)
	require.Equal(t, "settlement_pending", freshPayment.FXStatus)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)
}

func TestApplyAnywayPaymentEventReplayRepairsMissingCompletionEffects(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "g2m", "anyway-replay")
	input := AnywayPaymentEventInput{
		EventID: "anyway_effect_retry", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", ProviderPaymentID: "ORD_EFFECT_RETRY",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "anyway-effect-retry-digest",
	}
	previousLogDB := LOG_DB
	LOG_DB = nil
	t.Cleanup(func() { LOG_DB = previousLogDB })

	credited, replayed, err := ApplyAnywayPaymentEvent(input)
	require.ErrorContains(t, err, "log database is unavailable")
	require.True(t, credited)
	require.False(t, replayed)

	globalQuota, quotaErr := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, quotaErr)
	require.Equal(t, 10_000_000, globalQuota)

	LOG_DB = previousLogDB
	credited, replayed, err = ApplyAnywayPaymentEvent(input)
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)

	globalQuota, quotaErr = GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, quotaErr)
	require.Equal(t, 10_000_000, globalQuota)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
}

func TestApplyAnywayPaymentEventReplayAfterFullRefundIsTerminalNoop(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "direct", "")
	input := AnywayPaymentEventInput{
		EventID: "anyway_refunded_replay", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", ProviderPaymentID: "ORD_REFUNDED_REPLAY",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "anyway-refunded-replay-digest",
	}
	previousLogDB := LOG_DB
	LOG_DB = nil
	t.Cleanup(func() { LOG_DB = previousLogDB })

	credited, replayed, err := ApplyAnywayPaymentEvent(input)
	require.Error(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	LOG_DB = previousLogDB
	require.NoError(t, DB.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(map[string]interface{}{
		"status": PaymentStatusRefunded, "refunded_at": common.GetTimestamp(),
	}).Error)

	credited, replayed, err = ApplyAnywayPaymentEvent(input)
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)
	globalQuota, quotaErr := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, quotaErr)
	require.Equal(t, 10_000_000, globalQuota)
	var logCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("billing_key = ?", globalTopupCompletionBillingKey(topUp.TradeNo)).Count(&logCount).Error)
	require.Zero(t, logCount)
}

func TestApplyAnywayPaymentEventRepairsStaleGlobalAnalyticsProjection(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "g2m", "authoritative-campaign")
	require.NoError(t, DB.Create(&AnalyticsEvent{
		EventID: "topup:" + topUp.TradeNo, EventType: AnalyticsEventTopUp,
		UserID: user.Id, Source: "wrong-source", Campaign: "wrong-campaign",
		OrderType: "topup", OrderID: topUp.TradeNo, AmountCNY: 999, Quota: 1,
	}).Error)

	_, _, err := ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_repair_analytics", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", ProviderPaymentID: "ORD_ANALYTICS",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "anyway-analytics-digest",
	})
	require.NoError(t, err)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)
}

func TestApplyAnywayPaymentEventSupportsSeparateLogDatabase(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "g2m", "separate-log-db")
	logDB, err := gorm.Open(sqlite.Open("file:"+common.GetUUID()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, logDB.AutoMigrate(&Log{}))
	previousLogDB := LOG_DB
	LOG_DB = logDB
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		if sqlDB, dbErr := logDB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	_, _, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_separate_log_db", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", ProviderPaymentID: "ORD_SEPARATE_LOG_DB",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "anyway-separate-log-digest",
	})
	require.NoError(t, err)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)
}

func TestBackfillGlobalTopupCompletionEffectsDoesNotCreditEitherWallet(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "g2m", "anyway-backfill")
	paidAt := common.GetTimestamp()
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		if err := IncreaseUserQuotaForMarketWithDB(tx, user.Id, WalletMarketGlobal, int(payment.QuotaGranted)); err != nil {
			return err
		}
		if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]interface{}{
			"status": common.TopUpStatusSuccess, "complete_time": paidAt,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(map[string]interface{}{
			"status": PaymentStatusPaid, "paid_at": paidAt, "provider_payment_id": "ORD_BACKFILL",
		}).Error
	}))

	beforeGlobal, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, beforeGlobal)

	require.NoError(t, BackfillGlobalTopupCompletionEffects(topUp.TradeNo))
	require.NoError(t, BackfillGlobalTopupCompletionEffects(topUp.TradeNo))
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)

	afterGlobal, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, beforeGlobal, afterGlobal)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
}

func TestBackfillGlobalTopupCompletionEffectsRejectsFullyRefundedOrder(t *testing.T) {
	_, payment, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "direct", "")
	paidAt := common.GetTimestamp()
	require.NoError(t, DB.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]interface{}{
		"status": common.TopUpStatusSuccess, "complete_time": paidAt,
	}).Error)
	require.NoError(t, DB.Model(&PaymentTransaction{}).Where("id = ?", payment.Id).Updates(map[string]interface{}{
		"status": PaymentStatusRefunded, "paid_at": paidAt, "refunded_at": paidAt,
	}).Error)

	require.ErrorContains(t, BackfillGlobalTopupCompletionEffects(topUp.TradeNo), "has not completed")
	var logCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("billing_key = ?", globalTopupCompletionBillingKey(topUp.TradeNo)).Count(&logCount).Error)
	require.Zero(t, logCount)
	var eventCount int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("event_id = ?", "topup:"+topUp.TradeNo).Count(&eventCount).Error)
	require.Zero(t, eventCount)
}

func TestBackfillGlobalTopupCompletionEffectsRejectsPendingOrder(t *testing.T) {
	_, _, topUp := createGlobalPaymentFixtureForProvider(t, "anyway", "direct", "")
	require.ErrorContains(t, BackfillGlobalTopupCompletionEffects(topUp.TradeNo), "has not completed")
	var logCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("billing_key = ?", globalTopupCompletionBillingKey(topUp.TradeNo)).Count(&logCount).Error)
	require.Zero(t, logCount)
}

func TestExpiredPayPalEventWinsOverLateCompletionWithoutCrediting(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixtureForProvider(t, "paypal", "direct", "")
	replayed, err := ApplyPayPalPaymentFailureEvent(PayPalPaymentEventInput{
		EventID: "paypal_expired", EventType: "CHECKOUT.ORDER.CANCELLED", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "paypal_order_global", PayloadDigest: "paypal-digest-expired",
	})
	require.NoError(t, err)
	require.False(t, replayed)
	credited, replayed, err := ApplyPayPalPaymentEvent(PayPalPaymentEventInput{
		EventID: "paypal_late_paid", EventType: "PAYMENT.CAPTURE.COMPLETED", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "paypal_order_global", ProviderPaymentID: "CAPTURE-LATE",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "paypal-digest-late",
	})
	require.NoError(t, err)
	require.False(t, credited)
	require.False(t, replayed)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusFailed, freshPayment.Status)
}

func TestPayPalRefundAndDisputeFactsAreIdempotent(t *testing.T) {
	_, payment, topUp := createGlobalPaymentFixtureForProvider(t, "paypal", "g2m", "paypal-refund")
	_, _, err := ApplyPayPalPaymentEvent(PayPalPaymentEventInput{
		EventID: "paypal_refund_paid", EventType: "PAYMENT.CAPTURE.COMPLETED", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "paypal_order_global", ProviderPaymentID: "CAPTURE-REFUND",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "paypal-refund-paid-digest",
	})
	require.NoError(t, err)
	refund := PayPalRefundEventInput{
		EventID: "paypal_partial_refund", EventType: "PAYMENT.CAPTURE.REFUNDED",
		ProviderPaymentID: "CAPTURE-REFUND", RefundAmountMinor: 500, Currency: "USD",
		PayloadDigest: "paypal-refund-digest",
	}
	replayed, err := ApplyPayPalRefundEvent(refund)
	require.NoError(t, err)
	require.False(t, replayed)
	replayed, err = ApplyPayPalRefundEvent(refund)
	require.NoError(t, err)
	require.True(t, replayed)
	secondRefund := refund
	secondRefund.EventID = "paypal_second_partial_refund"
	secondRefund.RefundAmountMinor = 700
	secondRefund.PayloadDigest = "paypal-second-refund-digest"
	replayed, err = ApplyPayPalRefundEvent(secondRefund)
	require.NoError(t, err)
	require.False(t, replayed)
	replayed, err = ApplyPayPalDisputeEvent(PayPalRefundEventInput{
		EventID: "paypal_dispute", EventType: "CUSTOMER.DISPUTE.CREATED",
		ProviderPaymentID: "CAPTURE-REFUND", PayloadDigest: "paypal-dispute-digest",
	})
	require.NoError(t, err)
	require.False(t, replayed)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusPartiallyRefunded, freshPayment.Status)
	require.EqualValues(t, 1200, freshPayment.RefundAmountMinor)
	require.Equal(t, "disputed", freshPayment.RiskStatus)
}

func TestApplyStripePaymentEventCreditsExactlyOnce(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixture(t, "g2m", "launch")
	input := StripePaymentEventInput{
		EventID: "evt_paid_once", EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_test_global",
		AmountMinor: 2000, Currency: "usd", PayloadDigest: "digest-paid-once",
	}
	credited, replayed, err := ApplyStripePaymentEvent(input)
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)

	credited, replayed, err = ApplyStripePaymentEvent(input)
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)

	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusPaid, freshPayment.Status)
	var eventCount int64
	require.NoError(t, DB.Model(&PaymentEvent{}).Count(&eventCount).Error)
	require.EqualValues(t, 1, eventCount)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)
}

func TestApplyStripePaymentEventRejectsWrongFactsThenAcceptsValidLaterEvent(t *testing.T) {
	user, _, topUp := createGlobalPaymentFixture(t, "direct", "")
	wrongCases := []StripePaymentEventInput{
		{EventID: "evt_wrong_currency", EventType: "checkout.session.completed", ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_test_global", AmountMinor: 2000, Currency: "EUR", PayloadDigest: "digest-1"},
		{EventID: "evt_wrong_amount", EventType: "checkout.session.completed", ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_test_global", AmountMinor: 1999, Currency: "USD", PayloadDigest: "digest-2"},
		{EventID: "evt_wrong_channel", EventType: "checkout.session.completed", ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_other", AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-3"},
	}
	for _, input := range wrongCases {
		credited, replayed, err := ApplyStripePaymentEvent(input)
		require.Error(t, err)
		require.False(t, credited)
		require.False(t, replayed)
	}
	var rejectedLogCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("billing_key = ?", globalTopupCompletionBillingKey(topUp.TradeNo)).Count(&rejectedLogCount).Error)
	require.Zero(t, rejectedLogCount)
	var rejectedAnalyticsCount int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("event_id = ?", "topup:"+topUp.TradeNo).Count(&rejectedAnalyticsCount).Error)
	require.Zero(t, rejectedAnalyticsCount)
	var before User
	require.NoError(t, DB.First(&before, user.Id).Error)
	require.Equal(t, 100, before.Quota)

	credited, replayed, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "evt_valid_after_rejections", EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_test_global",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-valid",
	})
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)

	var rejected int64
	require.NoError(t, DB.Model(&PaymentEvent{}).Where("status = ?", PaymentEventRejected).Count(&rejected).Error)
	require.EqualValues(t, 3, rejected)
}

func TestG2MPreviewOnlyAggregatesStrongGlobalAttribution(t *testing.T) {
	_, _, topUp := createGlobalPaymentFixture(t, "g2m", "signed-launch")
	_, _, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "evt_g2m_paid", EventType: "checkout.session.completed", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-g2m",
	})
	require.NoError(t, err)
	require.NoError(t, DB.Create(&PaymentTransaction{
		UserID: 999, TopUpID: 999, Provider: "alipay", Market: "domestic", SiteVariant: "cn",
		PricebookID: "domestic", ProductID: "domestic", PaymentCurrency: "CNY",
		PaymentAmountMinor: 999999, QuotaGranted: 1, Status: PaymentStatusPaid,
		FXStatus: "settled", StrongAttribution: true, CreatedAt: common.GetTimestamp(),
	}).Error)
	preview, err := GetG2MStrongAttributionPreview()
	require.NoError(t, err)
	require.EqualValues(t, 1, preview.PaidOrders)
	require.EqualValues(t, 2000, preview.GrossAmountMinor)
	require.EqualValues(t, 2000, preview.NetAmountMinor)
}

func TestExpiredStripeEventWinsOverLateCompletionWithoutCrediting(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixture(t, "g2m", "launch")
	replayed, err := ApplyStripePaymentFailureEvent(StripePaymentEventInput{
		EventID: "evt_expired", EventType: "checkout.session.expired", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", PayloadDigest: "digest-expired",
	})
	require.NoError(t, err)
	require.False(t, replayed)

	credited, replayed, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "evt_late_paid", EventType: "checkout.session.completed", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-late",
	})
	require.NoError(t, err)
	require.False(t, credited)
	require.False(t, replayed)

	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusFailed, freshPayment.Status)
	var logCount int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("billing_key = ?", globalTopupCompletionBillingKey(topUp.TradeNo)).Count(&logCount).Error)
	require.Zero(t, logCount)
	var analyticsCount int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("event_id = ?", "topup:"+topUp.TradeNo).Count(&analyticsCount).Error)
	require.Zero(t, analyticsCount)
}

func TestStripeRefundAndDisputeFactsAreIdempotentWithoutAutomaticQuotaClawback(t *testing.T) {
	user, payment, topUp := createGlobalPaymentFixture(t, "g2m", "refund-fixture")
	_, _, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "evt_refund_fixture_paid", EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_test_global", ProviderPaymentID: "pi_test_refund",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-refund-paid",
	})
	require.NoError(t, err)

	refund := StripeRefundEventInput{
		EventID: "evt_partial_refund", EventType: "charge.refunded", ProviderPaymentID: "pi_test_refund",
		RefundAmountMinor: 750, Currency: "usd", PayloadDigest: "digest-partial-refund",
	}
	replayed, err := ApplyStripeRefundEvent(refund)
	require.NoError(t, err)
	require.False(t, replayed)
	replayed, err = ApplyStripeRefundEvent(refund)
	require.NoError(t, err)
	require.True(t, replayed)

	replayed, err = ApplyStripeDisputeEvent(StripeRefundEventInput{
		EventID: "evt_dispute", EventType: "charge.dispute.created",
		ProviderPaymentID: "pi_test_refund", PayloadDigest: "digest-dispute",
	})
	require.NoError(t, err)
	require.False(t, replayed)

	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusPartiallyRefunded, freshPayment.Status)
	require.EqualValues(t, 750, freshPayment.RefundAmountMinor)
	require.Equal(t, "USD", freshPayment.RefundCurrency)
	require.Equal(t, "disputed", freshPayment.RiskStatus)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota, "global refunds must not touch the domestic wallet")
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota, "refunds require policy review before quota clawback")
}

func TestStripeRefundBeforePaymentIsRejectedButLaterPaymentCanSucceed(t *testing.T) {
	user, _, topUp := createGlobalPaymentFixture(t, "direct", "")
	_, err := ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "evt_refund_before_payment", EventType: "charge.refunded", ProviderPaymentID: "pi_out_of_order",
		RefundAmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-early-refund",
	})
	require.Error(t, err)
	credited, _, err := ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "evt_out_of_order_paid", EventType: "checkout.session.completed", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "cs_test_global", ProviderPaymentID: "pi_out_of_order",
		AmountMinor: 2000, Currency: "USD", PayloadDigest: "digest-later-payment",
	})
	require.NoError(t, err)
	require.True(t, credited)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota)
}

func grantPermanentRechargeDiscount(t *testing.T, userID int) {
	t.Helper()
	_, err := GrantUserRechargeDiscounts([]int{userID}, 1, common.RoleRootUser)
	require.NoError(t, err)
}

func TestCreateGlobalPaymentOrderSnapshotsDiscountAndCreditsPaidOverRate(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "x", Quota: 100}
	require.NoError(t, DB.Create(user).Error)
	grantPermanentRechargeDiscount(t, user.Id)

	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10",
		PaymentAmountMinor: 1000, PaymentCurrency: "USD", QuotaGranted: 5_000_000,
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.Equal(t, RechargePayRateDiscountBps, payment.RechargePayRateBps)
	require.EqualValues(t, 1000, payment.PaymentAmountMinor)
	require.EqualValues(t, 6_250_000, payment.QuotaGranted)
	require.Equal(t, 10.0, topUp.Money)
	require.EqualValues(t, 6_250_000, topUp.Amount)

	credited, replayed, err := ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_discount_fixed", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "ORD_DISCOUNT_FIXED", ProviderPaymentID: "ORD_DISCOUNT_FIXED",
		AmountMinor: 1000, Currency: "USD", PayloadDigest: "discount-fixed",
	})
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	credited, replayed, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_discount_fixed", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "ORD_DISCOUNT_FIXED", ProviderPaymentID: "ORD_DISCOUNT_FIXED",
		AmountMinor: 9999, Currency: "USD", PayloadDigest: "discount-fixed",
	})
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)

	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 100, freshUser.Quota)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 6_250_000, globalQuota)
	requireGlobalTopupCompletionEffects(t, user.Id, payment, topUp)
	var log Log
	require.NoError(t, LOG_DB.Where("billing_key = ?", globalTopupCompletionBillingKey(topUp.TradeNo)).First(&log).Error)
	require.Contains(t, log.Content, "Added USD 12.50 in credits")
	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_id = ?", "topup:"+topUp.TradeNo).First(&event).Error)
	require.Equal(t, 10.0, event.AmountUSD)
	require.EqualValues(t, 6_250_000, event.Quota)
}

func TestCreateGlobalPaymentOrderDoesNotSnapshotPaymentFloor(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "x", Quota: 20}
	require.NoError(t, DB.Create(user).Error)

	ordinary, _, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD", QuotaGranted: 0,
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.Zero(t, ordinary.PaymentAmountMinor)
	require.Zero(t, ordinary.QuotaGranted)
	require.Zero(t, ordinary.RechargePayRateBps)

	grantPermanentRechargeDiscount(t, user.Id)
	eligible, _, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD", QuotaGranted: 0,
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.Equal(t, RechargePayRateDiscountBps, eligible.RechargePayRateBps)
	require.Zero(t, eligible.PaymentAmountMinor)
	require.Zero(t, eligible.QuotaGranted)
}

func TestFlexibleSettlementCreditsVerifiedPaidRegardlessOfQuote(t *testing.T) {
	truncateTables(t)
	ordinary := &User{Username: common.GetUUID(), Password: "x", Quota: 11, AffCode: common.GetUUID()[:8]}
	eligible := &User{Username: common.GetUUID(), Password: "x", Quota: 12, AffCode: common.GetUUID()[:8]}
	legacy := &User{Username: common.GetUUID(), Password: "x", Quota: 13, AffCode: common.GetUUID()[:8]}
	require.NoError(t, DB.Create(ordinary).Error)
	require.NoError(t, DB.Create(eligible).Error)
	require.NoError(t, DB.Create(legacy).Error)
	grantPermanentRechargeDiscount(t, eligible.Id)

	ordinaryOrder, ordinaryTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: ordinary.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD",
	})
	require.NoError(t, err)
	credited, replayed, err := ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "ordinary_paid_four", EventType: "order.paid", ReferenceID: ordinaryTopUp.TradeNo,
		ProviderOrderID: "ORD_ORDINARY_FOUR", ProviderPaymentID: "ORD_ORDINARY_FOUR",
		AmountMinor: 400, Currency: "USD", PayloadDigest: "ordinary-four",
	})
	require.NoError(t, err)
	require.True(t, credited)
	require.False(t, replayed)
	ordinaryQuota, err := GetUserQuotaForMarket(ordinary.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.EqualValues(t, 2_000_000, ordinaryQuota)
	var ordinaryPayment PaymentTransaction
	require.NoError(t, DB.First(&ordinaryPayment, ordinaryOrder.Id).Error)
	require.EqualValues(t, 400, ordinaryPayment.PaymentAmountMinor)
	require.EqualValues(t, 2_000_000, ordinaryPayment.QuotaGranted)
	credited, replayed, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "ordinary_paid_four", EventType: "order.paid", ReferenceID: ordinaryTopUp.TradeNo,
		ProviderOrderID: "ORD_ORDINARY_FOUR", ProviderPaymentID: "ORD_ORDINARY_FOUR",
		AmountMinor: 400, Currency: "USD", PayloadDigest: "ordinary-four",
	})
	require.NoError(t, err)
	require.False(t, credited)
	require.True(t, replayed)
	ordinaryQuota, err = GetUserQuotaForMarket(ordinary.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.EqualValues(t, 2_000_000, ordinaryQuota)

	eligibleOrder, eligibleTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: eligible.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD",
	})
	require.NoError(t, err)
	credited, _, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "eligible_paid_four", EventType: "order.paid", ReferenceID: eligibleTopUp.TradeNo,
		ProviderOrderID: "ORD_ELIGIBLE_FOUR", ProviderPaymentID: "ORD_ELIGIBLE_FOUR",
		AmountMinor: 400, Currency: "USD", PayloadDigest: "eligible-four",
	})
	require.NoError(t, err)
	require.True(t, credited)
	eligibleQuota, err := GetUserQuotaForMarket(eligible.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.EqualValues(t, 2_500_000, eligibleQuota)
	var eligiblePayment PaymentTransaction
	require.NoError(t, DB.First(&eligiblePayment, eligibleOrder.Id).Error)
	require.EqualValues(t, 400, eligiblePayment.PaymentAmountMinor)
	require.EqualValues(t, 2_500_000, eligiblePayment.QuotaGranted)
	require.Equal(t, RechargePayRateDiscountBps, eligiblePayment.RechargePayRateBps)

	overpayUser := &User{Username: common.GetUUID(), Password: "x", Quota: 14, AffCode: common.GetUUID()[:8]}
	require.NoError(t, DB.Create(overpayUser).Error)
	grantPermanentRechargeDiscount(t, overpayUser.Id)
	_, overpayTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: overpayUser.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD",
	})
	require.NoError(t, err)
	credited, _, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "eligible_overpay", EventType: "order.paid", ReferenceID: overpayTopUp.TradeNo,
		ProviderOrderID: "ORD_OVERPAY", ProviderPaymentID: "ORD_OVERPAY",
		AmountMinor: 1000, Currency: "USD", PayloadDigest: "eligible-overpay",
	})
	require.NoError(t, err)
	require.True(t, credited)
	overpayQuota, err := GetUserQuotaForMarket(overpayUser.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.EqualValues(t, 6_250_000, overpayQuota)

	_, legacyTopUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: legacy.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD",
	})
	require.NoError(t, err)
	credited, _, err = ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "legacy_unmarked_four", EventType: "order.paid", ReferenceID: legacyTopUp.TradeNo,
		ProviderOrderID: "ORD_LEGACY_FOUR", ProviderPaymentID: "ORD_LEGACY_FOUR",
		AmountMinor: 400, Currency: "USD", PayloadDigest: "legacy-four",
	})
	require.NoError(t, err)
	require.True(t, credited)
	legacyQuota, err := GetUserQuotaForMarket(legacy.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.EqualValues(t, 2_000_000, legacyQuota)
	var legacyUser User
	require.NoError(t, DB.First(&legacyUser, legacy.Id).Error)
	require.Equal(t, 13, legacyUser.Quota)
}

func TestFlexibleDiscountSettlementUsesSnapshotNotClientAmount(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "x", Quota: 40}
	require.NoError(t, DB.Create(user).Error)
	grantPermanentRechargeDiscount(t, user.Id)

	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD", QuotaGranted: 0,
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.Zero(t, payment.PaymentAmountMinor)
	require.Zero(t, payment.QuotaGranted)
	require.Equal(t, RechargePayRateDiscountBps, payment.RechargePayRateBps)

	credited, _, err := ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_discount_flex", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "ORD_DISCOUNT_FLEX", ProviderPaymentID: "ORD_DISCOUNT_FLEX",
		AmountMinor: 8000, Currency: "USD", PayloadDigest: "discount-flex",
	})
	require.NoError(t, err)
	require.True(t, credited)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.EqualValues(t, 8000, freshPayment.PaymentAmountMinor)
	require.EqualValues(t, 50_000_000, freshPayment.QuotaGranted)
	require.Equal(t, RechargePayRateDiscountBps, freshPayment.RechargePayRateBps)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 50_000_000, globalQuota)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 40, freshUser.Quota)
	var freshTopUp TopUp
	require.NoError(t, DB.First(&freshTopUp, topUp.Id).Error)
	require.Equal(t, 80.0, freshTopUp.Money)
	require.EqualValues(t, 50_000_000, freshTopUp.Amount)
}

func TestPendingOrderCreatedBeforeGrantStaysUndiscounted(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "x", Quota: 15}
	require.NoError(t, DB.Create(user).Error)
	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10",
		PaymentAmountMinor: 1000, PaymentCurrency: "USD", QuotaGranted: 5_000_000,
	})
	require.NoError(t, err)
	require.Zero(t, payment.RechargePayRateBps)
	require.EqualValues(t, 5_000_000, payment.QuotaGranted)
	grantPermanentRechargeDiscount(t, user.Id)

	credited, _, err := ApplyAnywayPaymentEvent(AnywayPaymentEventInput{
		EventID: "anyway_pending_before_grant", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "ORD_BEFORE_GRANT", ProviderPaymentID: "ORD_BEFORE_GRANT",
		AmountMinor: 1000, Currency: "USD", PayloadDigest: "before-grant",
	})
	require.NoError(t, err)
	require.True(t, credited)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 5_000_000, globalQuota)
	var fresh PaymentTransaction
	require.NoError(t, DB.First(&fresh, payment.Id).Error)
	require.Zero(t, fresh.RechargePayRateBps)
	require.EqualValues(t, 5_000_000, fresh.QuotaGranted)
}

func TestDiscountedRefundKeepsPaidRevenueAndWalletCredit(t *testing.T) {
	truncateTables(t)
	user := &User{Username: common.GetUUID(), Password: "x", Quota: 8}
	require.NoError(t, DB.Create(user).Error)
	grantPermanentRechargeDiscount(t, user.Id)
	payment, topUp, err := CreateGlobalPaymentOrder(GlobalPaymentOrder{
		UserID: user.Id, Provider: "stripe", ProductID: "global-credit-10",
		PaymentAmountMinor: 1000, PaymentCurrency: "USD",
	})
	require.NoError(t, err)
	require.NoError(t, SetPaymentProviderOrderID(payment.Id, "cs_discount_refund"))
	_, _, err = ApplyStripePaymentEvent(StripePaymentEventInput{
		EventID: "evt_discount_paid", EventType: "checkout.session.completed",
		ReferenceID: topUp.TradeNo, ProviderOrderID: "cs_discount_refund",
		ProviderPaymentID: "pi_discount_refund", AmountMinor: 1000, Currency: "USD",
		PayloadDigest: "discount-refund-paid",
	})
	require.NoError(t, err)
	replayed, err := ApplyStripeRefundEvent(StripeRefundEventInput{
		EventID: "evt_discount_refund", EventType: "charge.refunded",
		ProviderPaymentID: "pi_discount_refund", RefundAmountMinor: 1000, Currency: "USD",
		PayloadDigest: "discount-refund",
	})
	require.NoError(t, err)
	require.False(t, replayed)
	var freshUser User
	require.NoError(t, DB.First(&freshUser, user.Id).Error)
	require.Equal(t, 8, freshUser.Quota)
	globalQuota, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 6_250_000, globalQuota)
	var freshPayment PaymentTransaction
	require.NoError(t, DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, PaymentStatusRefunded, freshPayment.Status)
	require.EqualValues(t, 1000, freshPayment.RefundAmountMinor)
	require.EqualValues(t, 1000, freshPayment.PaymentAmountMinor)
	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_id = ?", "topup:"+topUp.TradeNo).First(&event).Error)
	require.Equal(t, 10.0, event.AmountUSD)
}
