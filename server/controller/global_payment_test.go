package controller

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
	"gorm.io/gorm"
)

func setupGlobalPaymentControllerTest(t *testing.T) *model.User {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousSecret := setting.StripeApiSecret
	previousWebhookSecret := setting.StripeWebhookSecret
	previousAnywayConfig := setting.GetGlobalAnywayConfiguration()
	previousCardPresets := setting.AnywayCardPresetLinks
	previousCryptoPresets := setting.AnywayCryptoPresetLinks
	setting.AnywayCardPresetLinks = nil
	setting.AnywayCryptoPresetLinks = nil
	previousAnywayVerifier := verifyAnywayWebhook
	previousAnywayOrderGetter := getAnywayOrder
	previousReceiptSender := sendTopUpReceiptForOrder
	previousQuotaPerUnit := common.QuotaPerUnit
	previousSQLite, previousMySQL, previousPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.TopUp{},
		&model.PaymentTransaction{},
		&model.UserRechargeDiscount{},
		&model.PaymentEvent{},
		&model.Log{},
		&model.AnalyticsEvent{},
		&model.AffiliateWallet{},
		&model.AffiliateRateOverride{},
		&model.AffiliateOrderFreeze{},
		&model.AffiliateAward{},
		&model.AffiliateClawback{},
		&model.AffiliateLedger{},
		&model.AffiliateTransfer{},
		&model.AffiliateWithdrawal{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	user := &model.User{Username: "global-checkout", Password: "x", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	setting.StripeApiSecret = "sk_test_local_fixture"
	setting.StripeWebhookSecret = "whsec_local_fixture"
	setting.GlobalAnywayEnabled = true
	setting.GlobalAnywayCardEnabled = true
	setting.GlobalAnywayFlexibleAmount = false
	setting.GlobalAnywayMerchantAPIKey = "ak_fixture="
	setting.GlobalAnywayCredit10ProductID = "PRD_FIXTURE"
	setting.GlobalAnywayCredit10PaymentLinkID = "PL_FIXTURE"
	setting.GlobalAnywayCredit10PaymentLink = "https://app.anyway.sh/pay/PL_FIXTURE"
	setting.GlobalAnywayCryptoEnabled = false
	setting.GlobalAnywayCryptoFlexibleAmount = false
	setting.GlobalAnywayCryptoProvider = ""
	setting.GlobalAnywayCryptoPaymentLinkID = ""
	setting.GlobalAnywayCryptoPaymentLink = ""
	common.QuotaPerUnit = 500_000
	verifyAnywayWebhook = func(http.Header, []byte, time.Time) error { return nil }
	sendTopUpReceiptForOrder = func(int, float64, int64, string) {}
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		setting.StripeApiSecret = previousSecret
		setting.StripeWebhookSecret = previousWebhookSecret
		setting.ApplyGlobalAnywayConfiguration(previousAnywayConfig)
		setting.AnywayCardPresetLinks = previousCardPresets
		setting.AnywayCryptoPresetLinks = previousCryptoPresets
		common.QuotaPerUnit = previousQuotaPerUnit
		verifyAnywayWebhook = previousAnywayVerifier
		getAnywayOrder = previousAnywayOrderGetter
		sendTopUpReceiptForOrder = previousReceiptSender
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = previousSQLite, previousMySQL, previousPostgres
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return user
}

func TestGlobalStripeWebhookVerifiesSignatureAndReplaysIdempotently(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, ProductID: "global-credit-20", PaymentAmountMinor: 2000,
		PaymentCurrency: "USD", QuotaGranted: 10_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, model.SetPaymentProviderOrderID(payment.Id, "cs_test_webhook"))
	payload, err := common.Marshal(map[string]any{
		"id": "evt_signed_webhook", "object": "event", "type": "checkout.session.completed",
		"api_version": stripe.APIVersion,
		"data": map[string]any{"object": map[string]any{
			"id": "cs_test_webhook", "object": "checkout.session", "client_reference_id": topUp.TradeNo,
			"status": "complete", "payment_status": "paid", "amount_total": 2000, "currency": "usd",
			"payment_intent": "pi_test_webhook",
		}},
	})
	require.NoError(t, err)
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{
		Payload: payload, Secret: setting.StripeWebhookSecret, Timestamp: time.Now(),
	})

	for attempt := 0; attempt < 2; attempt++ {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/stripe/webhook", bytes.NewReader(payload))
		c.Request.Header.Set("Stripe-Signature", signed.Header)
		GlobalStripeWebhook(c)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}
	var freshUser model.User
	require.NoError(t, model.DB.First(&freshUser, user.Id).Error)
	require.Zero(t, freshUser.Quota)
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota)

	refundPayload, err := common.Marshal(map[string]any{
		"id": "evt_signed_refund", "object": "event", "type": "charge.refunded", "api_version": stripe.APIVersion,
		"data": map[string]any{"object": map[string]any{
			"id": "ch_test_refund", "object": "charge", "payment_intent": "pi_test_webhook",
			"amount_refunded": 500, "currency": "usd",
		}},
	})
	require.NoError(t, err)
	refundSigned := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{
		Payload: refundPayload, Secret: setting.StripeWebhookSecret, Timestamp: time.Now(),
	})
	refundRecorder := httptest.NewRecorder()
	refundContext, _ := gin.CreateTestContext(refundRecorder)
	refundContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/stripe/webhook", bytes.NewReader(refundPayload))
	refundContext.Request.Header.Set("Stripe-Signature", refundSigned.Header)
	GlobalStripeWebhook(refundContext)
	require.Equal(t, http.StatusOK, refundRecorder.Code, refundRecorder.Body.String())
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, model.PaymentStatusPartiallyRefunded, freshPayment.Status)
	require.EqualValues(t, 500, freshPayment.RefundAmountMinor)

	badRecorder := httptest.NewRecorder()
	badContext, _ := gin.CreateTestContext(badRecorder)
	badContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/stripe/webhook", bytes.NewReader(payload))
	badSignature := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{
		Payload: payload, Secret: "whsec_wrong_fixture", Timestamp: time.Now(),
	})
	badContext.Request.Header.Set("Stripe-Signature", badSignature.Header)
	GlobalStripeWebhook(badContext)
	require.Equal(t, http.StatusBadRequest, badContext.Writer.Status())
}

func TestGlobalStripeWebhookReturns503AndReplayRepairsEffectsAfterLogFailure(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "stripe", ProductID: "global-credit-20", PaymentAmountMinor: 2000,
		PaymentCurrency: "USD", QuotaGranted: 10_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, model.SetPaymentProviderOrderIDByReference("stripe", topUp.TradeNo, "cs_effect_retry"))
	payload, err := common.Marshal(map[string]any{
		"id": "evt_stripe_effect_retry", "object": "event", "type": "checkout.session.completed",
		"api_version": stripe.APIVersion,
		"data": map[string]any{"object": map[string]any{
			"id": "cs_effect_retry", "object": "checkout.session", "client_reference_id": topUp.TradeNo,
			"status": "complete", "payment_status": "paid", "amount_total": 2000, "currency": "usd",
			"payment_intent": "pi_effect_retry",
		}},
	})
	require.NoError(t, err)
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{
		Payload: payload, Secret: setting.StripeWebhookSecret, Timestamp: time.Now(),
	})
	previousLogDB := model.LOG_DB
	model.LOG_DB = nil
	t.Cleanup(func() { model.LOG_DB = previousLogDB })

	failedRecorder := httptest.NewRecorder()
	failedContext, _ := gin.CreateTestContext(failedRecorder)
	failedContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/stripe/webhook", bytes.NewReader(payload))
	failedContext.Request.Header.Set("Stripe-Signature", signed.Header)
	GlobalStripeWebhook(failedContext)
	require.Equal(t, http.StatusServiceUnavailable, failedContext.Writer.Status())
	creditedQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, creditedQuota)

	model.LOG_DB = previousLogDB
	replayRecorder := httptest.NewRecorder()
	replayContext, _ := gin.CreateTestContext(replayRecorder)
	replayContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/stripe/webhook", bytes.NewReader(payload))
	replayContext.Request.Header.Set("Stripe-Signature", signed.Header)
	GlobalStripeWebhook(replayContext)
	require.Equal(t, http.StatusOK, replayRecorder.Code, replayRecorder.Body.String())
	afterReplayQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, creditedQuota, afterReplayQuota)
	var logCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("billing_key = ?", "topup:"+topUp.TradeNo).Count(&logCount).Error)
	require.EqualValues(t, 1, logCount)
}

func TestPayPalWebhookSelectsGlobalCredentialsFromProviderOrderFact(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, _, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "paypal", ProductID: "global-credit-20", PaymentAmountMinor: 2000,
		PaymentCurrency: "USD", QuotaGranted: 10_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, model.SetPaymentProviderOrderID(payment.Id, "PAYPAL-GLOBAL-ORDER"))

	event := paypalWebhookEvent{ID: "WH-GLOBAL", EventType: "PAYMENT.CAPTURE.COMPLETED"}
	event.Resource.SupplementaryData.RelatedIDs.OrderID = "PAYPAL-GLOBAL-ORDER"
	global, err := paypalWebhookUsesGlobalConfig(event)
	require.NoError(t, err)
	require.True(t, global)
}

func TestCreateGlobalPaymentCheckoutDerivesMarketAndPriceFromHost(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout?utm_source=g2m&utm_campaign=launch", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit-10","market":"domestic","amount_minor":1,"credit_amount":5}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, true, response["success"])

	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Equal(t, "global", payment.Market)
	require.Equal(t, "global_usd_v1", payment.PricebookID)
	require.Equal(t, "USD", payment.PaymentCurrency)
	require.Equal(t, model.GlobalFlexibleCreditProductID, payment.ProductID)
	require.Zero(t, payment.PaymentAmountMinor)
	require.Zero(t, payment.QuotaGranted)
	require.Equal(t, "anyway", payment.Provider)
	require.Empty(t, payment.ProviderOrderID)
	require.True(t, payment.StrongAttribution)
	require.Equal(t, "global.beefapi.com", payment.EntryHost)
	var checkout model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ? AND user_id = ?", model.AnalyticsEventCheckoutCreated, user.Id).First(&checkout).Error)
	require.Equal(t, "global", checkout.Market)
	var topup model.TopUp
	require.NoError(t, model.DB.First(&topup, payment.TopUpID).Error)
	require.Equal(t, topup.TradeNo, checkout.OrderID)

}

func TestCreateGlobalPaymentCheckoutRejectsDomesticHost(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit-10"}`))
	c.Request.Host = "beefapi.com"
	c.Set("id", user.Id)
	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusForbidden, recorder.Code)
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutKillSwitchBlocksNewOrders(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayEnabled = false
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","payment_method":"card"}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)
	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutCreatesUnpricedFlexibleOrder(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","credit_amount":5}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Equal(t, model.GlobalFlexibleCreditProductID, payment.ProductID)
	require.Zero(t, payment.PaymentAmountMinor, "buyer input cannot price a flexible checkout")
	require.Zero(t, payment.QuotaGranted)
	require.Contains(t, recorder.Body.String(), `"flexible":true`)
	require.Contains(t, recorder.Body.String(), `"intended":"5.00"`)
	require.Contains(t, recorder.Body.String(), `"usd_value":"5.00"`)
}

func TestCreateGlobalPaymentCheckoutRejectsMissingAmount(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit"}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)
	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "Credit amount is required")
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutSelectsConfiguredCryptoLinkServerSide(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","payment_method":"crypto","payment_link":"https://evil.example","credit_amount":5}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "https://app.anyway.sh/pay/PL_CRYPTO")
	require.NotContains(t, recorder.Body.String(), "evil.example")
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Equal(t, setting.AnywayPaymentMethodCrypto, payment.PaymentMethod)
	require.Equal(t, model.GlobalFlexibleCreditProductID, payment.ProductID)
}

func TestCreateGlobalPaymentCheckoutRejectsIntendedAmountBelowMinimum(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","intended_amount":4.99}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "Credit must be between $5.00 and $10000.00")
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutCarriesIntendedAmountAsCorrelation(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","intended_amount":25}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "intended_amount=25.00")
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Zero(t, payment.PaymentAmountMinor, "declared amount must not price the order")
	require.Zero(t, payment.QuotaGranted)
}

func TestCreateGlobalPaymentCheckoutIgnoresIntendedAmountOnFixedPriceLink(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","intended_amount":25}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "This payment method is not available")
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutUsesExactPresetLink(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	setting.AnywayCardPresetLinks = []setting.AnywayPaymentLinkConfiguration{{
		Method: setting.AnywayPaymentMethodCard, Provider: "STRIPE", AmountUSD: 20,
		PaymentLinkID: "PL_CARD20", PaymentLink: "https://app.anyway.sh/pay/PL_CARD20",
	}}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","intended_amount":20}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)

	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "https://app.anyway.sh/pay/PL_FIXTURE")
	require.NotContains(t, recorder.Body.String(), "PL_CARD20")
	require.Contains(t, recorder.Body.String(), "intended_amount=20.00")
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Equal(t, model.GlobalFlexibleCreditProductID, payment.ProductID)
	require.Zero(t, payment.PaymentAmountMinor)
	require.Zero(t, payment.QuotaGranted)
}

func TestCreateGlobalPaymentCheckoutCardPauseKeepsCryptoCheckoutOpen(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayCardEnabled = false
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"

	cardRecorder := httptest.NewRecorder()
	cardContext, _ := gin.CreateTestContext(cardRecorder)
	cardContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","payment_method":"card"}`))
	cardContext.Request.Host = "global.beefapi.com"
	cardContext.Request.Header.Set("Content-Type", "application/json")
	cardContext.Set("id", user.Id)
	CreateGlobalPaymentCheckout(cardContext)
	require.Equal(t, http.StatusBadRequest, cardRecorder.Code, cardRecorder.Body.String())

	cryptoRecorder := httptest.NewRecorder()
	cryptoContext, _ := gin.CreateTestContext(cryptoRecorder)
	cryptoContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","payment_method":"crypto","intended_amount":15}`))
	cryptoContext.Request.Host = "global.beefapi.com"
	cryptoContext.Request.Header.Set("Content-Type", "application/json")
	cryptoContext.Set("id", user.Id)
	CreateGlobalPaymentCheckout(cryptoContext)
	require.Equal(t, http.StatusOK, cryptoRecorder.Code, cryptoRecorder.Body.String())
	require.Contains(t, cryptoRecorder.Body.String(), "intended_amount=15.00")
	require.Contains(t, cryptoRecorder.Body.String(), "PL_CRYPTO")
}

func TestCreateGlobalPaymentCheckoutUsesCryptoCustomLinkForNonPreset(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL26V1KD8253LH9K"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL26V1KD8253LH9K"
	setting.AnywayCryptoPresetLinks = []setting.AnywayPaymentLinkConfiguration{{
		Method: setting.AnywayPaymentMethodCrypto, Provider: "CRYPTO", AmountUSD: 10,
		PaymentLinkID: "PL26HTSD7KBAZQ7Q", PaymentLink: "https://app.anyway.sh/pay/PL26HTSD7KBAZQ7Q",
	}}

	customRecorder := httptest.NewRecorder()
	customContext, _ := gin.CreateTestContext(customRecorder)
	customContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","payment_method":"crypto","intended_amount":15}`))
	customContext.Request.Host = "global.beefapi.com"
	customContext.Request.Header.Set("Content-Type", "application/json")
	customContext.Set("id", user.Id)
	CreateGlobalPaymentCheckout(customContext)
	require.Equal(t, http.StatusOK, customRecorder.Code, customRecorder.Body.String())
	require.Contains(t, customRecorder.Body.String(), "https://app.anyway.sh/pay/PL26V1KD8253LH9K")
	require.Contains(t, customRecorder.Body.String(), "intended_amount=15.00")

	presetRecorder := httptest.NewRecorder()
	presetContext, _ := gin.CreateTestContext(presetRecorder)
	presetContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","payment_method":"crypto","intended_amount":10}`))
	presetContext.Request.Host = "global.beefapi.com"
	presetContext.Request.Header.Set("Content-Type", "application/json")
	presetContext.Set("id", user.Id)
	CreateGlobalPaymentCheckout(presetContext)
	require.Equal(t, http.StatusOK, presetRecorder.Code, presetRecorder.Body.String())
	require.Contains(t, presetRecorder.Body.String(), "https://app.anyway.sh/pay/PL26V1KD8253LH9K")
	require.NotContains(t, presetRecorder.Body.String(), "PL26HTSD7KBAZQ7Q")
	require.Contains(t, presetRecorder.Body.String(), "intended_amount=10.00")
}

func TestAnywayWebhookReadsBackOrderAndCreditsIdempotently(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(orderID string, _ setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		require.Equal(t, "ORD_FIXTURE", orderID)
		return service.AnywayOrder{
			OrderID: "ORD_FIXTURE", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "usd", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_FIXTURE","merchantReference":"buyer-controlled"}}}`)
	type receiptCall struct {
		userID    int
		money     float64
		usdAmount int64
		orderID   string
	}
	var receipts []receiptCall
	sendTopUpReceiptForOrder = func(userID int, money float64, usdAmount int64, orderID string) {
		receipts = append(receipts, receiptCall{userID: userID, money: money, usdAmount: usdAmount, orderID: orderID})
	}
	for attempt := 0; attempt < 2; attempt++ {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
		c.Request.Header.Set("webhook-id", "evt_anyway_paid")
		AnywayWebhook(c)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}
	var freshUser model.User
	require.NoError(t, model.DB.First(&freshUser, user.Id).Error)
	require.Zero(t, freshUser.Quota)
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, int(10*common.QuotaPerUnit), globalQuota)
	require.Equal(t, 10.0, float64(globalQuota)/common.QuotaPerUnit, "a 10 USD payment must credit exactly 10 USD to the global wallet")
	globalWallet, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, int(10*common.QuotaPerUnit), globalWallet.Quota)
	require.Zero(t, globalWallet.UsedQuota)
	var eventCount int64
	require.NoError(t, model.DB.Model(&model.PaymentEvent{}).Where("provider = ?", "anyway").Count(&eventCount).Error)
	require.EqualValues(t, 1, eventCount, "replayed webhook must not create a second credit event")
	require.Len(t, receipts, 1, "replayed webhook must not send a second receipt")
	require.Equal(t, user.Id, receipts[0].userID)
	require.Equal(t, 10.0, receipts[0].money)
	require.EqualValues(t, 5_000_000, receipts[0].usdAmount)
	require.Equal(t, topUp.TradeNo, receipts[0].orderID)
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, model.PaymentStatusPaid, freshPayment.Status)
	require.Equal(t, "ORD_FIXTURE", freshPayment.ProviderOrderID)
	var topupLog model.Log
	require.NoError(t, model.LOG_DB.Where("billing_key = ?", "topup:"+topUp.TradeNo).First(&topupLog).Error)
	require.Equal(t, model.WalletMarketGlobal, topupLog.Market)
	require.Equal(t, "USD", topupLog.BillingCurrency)
	logFacts, err := common.StrToMap(topupLog.Other)
	require.NoError(t, err)
	require.Equal(t, "ORD_FIXTURE", logFacts["provider_order_id"])
	var analytics model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_id = ?", "topup:"+topUp.TradeNo).First(&analytics).Error)
	require.Equal(t, float64(10), analytics.AmountUSD)
}

func TestAnywayWebhookSettlesVerifiedCardOrderAfterCheckoutKillSwitch(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	setting.GlobalAnywayEnabled = false
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_DISABLED_CARD", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_DISABLED_CARD"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_disabled_card")
	AnywayWebhook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 5_000_000, globalQuota)
}

func TestAnywayLegacyEmptyPaymentMethodDefaultsToCardOnly(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Where("id = ?", payment.Id).Update("payment_method", "").Error)
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = false
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_LEGACY_CROSSED", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_CRYPTO",
			Chain: "base", FromAddress: "0xabc", TransactionHash: "0xhash",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_LEGACY_CROSSED"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_legacy_crossed")
	AnywayWebhook(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "payment method mismatch")
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, globalQuota)

	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_LEGACY_CARD", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	cardPayload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_LEGACY_CARD"}}}`)
	cardRecorder := httptest.NewRecorder()
	cardContext, _ := gin.CreateTestContext(cardRecorder)
	cardContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(cardPayload))
	cardContext.Request.Header.Set("webhook-id", "evt_anyway_legacy_card")
	AnywayWebhook(cardContext)
	require.Equal(t, http.StatusOK, cardRecorder.Code, cardRecorder.Body.String())
	globalQuota, err = model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 5_000_000, globalQuota)
	var fresh model.PaymentTransaction
	require.NoError(t, model.DB.First(&fresh, payment.Id).Error)
	require.Equal(t, setting.AnywayPaymentMethodCard, fresh.PaymentMethod)
}

func TestAnywayFlexibleWebhookAdoptsVerifiedAmountAndCreditsSameUSDValue(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: model.GlobalFlexibleCreditProductID,
		PaymentAmountMinor: 0, PaymentCurrency: "USD", QuotaGranted: 0, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_FLEXIBLE", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1234, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_FLEXIBLE"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_flexible")
	AnywayWebhook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 6_170_000, globalQuota)
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.EqualValues(t, 1234, freshPayment.PaymentAmountMinor)
	require.EqualValues(t, 6_170_000, freshPayment.QuotaGranted)
	var freshTopUp model.TopUp
	require.NoError(t, model.DB.First(&freshTopUp, topUp.Id).Error)
	require.EqualValues(t, 6_170_000, freshTopUp.Amount)
	require.Equal(t, 12.34, freshTopUp.Money)
}

func TestAnywayCryptoWebhookCreditsUSDCAsUSDWalletAndStoresChainFacts(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", PaymentMethod: setting.AnywayPaymentMethodCrypto,
		ProductID: model.GlobalFlexibleCreditProductID, PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_CRYPTO_USDC", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USDC", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_CRYPTO",
			Chain: "base", FromAddress: "0xabc", TransactionHash: "0xhash",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_CRYPTO_USDC"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_crypto_usdc")
	AnywayWebhook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, int(10*common.QuotaPerUnit), globalQuota)
	var fresh model.PaymentTransaction
	require.NoError(t, model.DB.First(&fresh, payment.Id).Error)
	require.Equal(t, setting.AnywayPaymentMethodCrypto, fresh.PaymentMethod)
	require.Equal(t, "USD", fresh.PaymentCurrency)
	require.Equal(t, "base", fresh.PaymentNetwork)
	require.Equal(t, "0xabc", fresh.PayerAddress)
	require.Equal(t, "0xhash", fresh.ProviderTxHash)
}

func TestAnywayCardWebhookRejectsUSDCCurrency(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_CARD_USDC", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USDC", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_CARD_USDC"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_card_usdc")
	AnywayWebhook(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, globalQuota)
}

func TestAnywayCryptoWebhookCreditsUSDWalletAndStoresChainFacts(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", PaymentMethod: setting.AnywayPaymentMethodCrypto,
		ProductID: model.GlobalFlexibleCreditProductID, PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_CRYPTO", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_CRYPTO",
			Chain: "base", FromAddress: "0xabc", TransactionHash: "0xhash",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_CRYPTO"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_crypto")
	AnywayWebhook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, int(10*common.QuotaPerUnit), globalQuota)
	var fresh model.PaymentTransaction
	require.NoError(t, model.DB.First(&fresh, payment.Id).Error)
	require.Equal(t, setting.AnywayPaymentMethodCrypto, fresh.PaymentMethod)
	require.Equal(t, "base", fresh.PaymentNetwork)
	require.Equal(t, "0xabc", fresh.PayerAddress)
	require.Equal(t, "0xhash", fresh.ProviderTxHash)
}

func TestAnywayCryptoOrderCannotBeCompletedByCardLink(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", PaymentMethod: setting.AnywayPaymentMethodCrypto,
		ProductID: model.GlobalFlexibleCreditProductID, PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_CROSSED", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_CROSSED"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_crossed")
	AnywayWebhook(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "payment method mismatch")
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, globalQuota)
}

func TestAnywayCryptoWebhookRejectsMissingChainFacts(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", PaymentMethod: setting.AnywayPaymentMethodCrypto,
		ProductID: model.GlobalFlexibleCreditProductID, PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_CRYPTO_NO_HASH", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_CRYPTO",
			Chain: "base", FromAddress: "0xabc",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_CRYPTO_NO_HASH"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_anyway_crypto_missing_facts")
	AnywayWebhook(c)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "crypto order facts incomplete")
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, globalQuota)
}

func TestAnywayWebhookReturns503AndReplayRepairsEffectsAfterLogFailure(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_EFFECT_RETRY", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_EFFECT_RETRY"}}}`)
	previousLogDB := model.LOG_DB
	model.LOG_DB = nil
	t.Cleanup(func() { model.LOG_DB = previousLogDB })

	failedRecorder := httptest.NewRecorder()
	failedContext, _ := gin.CreateTestContext(failedRecorder)
	failedContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	failedContext.Request.Header.Set("webhook-id", "evt_anyway_effect_retry")
	AnywayWebhook(failedContext)
	creditedQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, http.StatusServiceUnavailable, failedContext.Writer.Status(), "body=%s quota=%d", failedRecorder.Body.String(), creditedQuota)
	require.Equal(t, 5_000_000, creditedQuota)

	model.LOG_DB = previousLogDB
	replayRecorder := httptest.NewRecorder()
	replayContext, _ := gin.CreateTestContext(replayRecorder)
	replayContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	replayContext.Request.Header.Set("webhook-id", "evt_anyway_effect_retry")
	AnywayWebhook(replayContext)
	require.Equal(t, http.StatusOK, replayRecorder.Code, replayRecorder.Body.String())
	afterReplayQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, creditedQuota, afterReplayQuota)
	var logCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("billing_key = ?", "topup:"+topUp.TradeNo).Count(&logCount).Error)
	require.EqualValues(t, 1, logCount)
}

func TestAnywayWebhookRejectsMismatchedOrderFactsAndInvalidSignature(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	_, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	validOrder := service.AnywayOrder{
		OrderID: "ORD_MISMATCH", Status: "PAID", MerchantReference: topUp.TradeNo,
		AmountCents: 1000, Currency: "usd", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
	}
	cases := []struct {
		name   string
		mutate func(*service.AnywayOrder)
	}{
		{name: "amount", mutate: func(order *service.AnywayOrder) { order.AmountCents = 1 }},
		{name: "currency", mutate: func(order *service.AnywayOrder) { order.Currency = "eur" }},
		{name: "product", mutate: func(order *service.AnywayOrder) { order.ProductID = "PRD_OTHER" }},
		{name: "payment_link", mutate: func(order *service.AnywayOrder) { order.PaymentLinkID = "PL_OTHER" }},
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_MISMATCH"}}}`)
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			order := validOrder
			testCase.mutate(&order)
			getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) { return order, nil }
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
			c.Request.Header.Set("webhook-id", "evt_anyway_mismatch_"+testCase.name)
			AnywayWebhook(c)
			require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
		})
	}

	verifyAnywayWebhook = func(http.Header, []byte, time.Time) error { return errors.New("bad signature") }
	badRecorder := httptest.NewRecorder()
	badContext, _ := gin.CreateTestContext(badRecorder)
	badContext.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	AnywayWebhook(badContext)
	require.Equal(t, http.StatusUnauthorized, badContext.Writer.Status())

	var freshUser model.User
	require.NoError(t, model.DB.First(&freshUser, user.Id).Error)
	require.Zero(t, freshUser.Quota)
}

func TestAnywayPendingAfterPaidDoesNotRegressOrder(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: "global-credit-10", PaymentAmountMinor: 1000,
		PaymentCurrency: "USD", QuotaGranted: 5_000_000, EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	_, _, err = model.ApplyAnywayPaymentEvent(model.AnywayPaymentEventInput{
		EventID: "evt_paid_first", EventType: "order.paid", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "ORD_PAID", ProviderPaymentID: "ORD_PAID", AmountMinor: 1000,
		Currency: "usd", PayloadDigest: "digest",
	})
	require.NoError(t, err)
	payload := []byte(`{"type":"order.pending","data":{"order":{"orderId":"ORD_PAID","merchantReference":"` + topUp.TradeNo + `"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_pending_late")
	AnywayWebhook(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, model.PaymentStatusPaid, freshPayment.Status)
}

func TestAnywayFlexiblePaidAfterFailedIsIgnoredWithoutCredit(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: model.GlobalFlexibleCreditProductID,
		PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	_, err = model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{
		EventID: "evt_flexible_failed", EventType: "order.failed", ReferenceID: topUp.TradeNo,
		ProviderOrderID: "ORD_FLEXIBLE_FAILED", PayloadDigest: "failed-digest",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_FLEXIBLE_FAILED", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1234, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_FLEXIBLE_FAILED"}}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	c.Request.Header.Set("webhook-id", "evt_flexible_paid_late")
	AnywayWebhook(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, globalQuota)
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, model.PaymentStatusFailed, freshPayment.Status)
	require.Zero(t, freshPayment.PaymentAmountMinor)
}

func TestCreateGlobalPaymentCheckoutReportsDiscountedCreditForFixedPayAmount(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit-10","credit_amount":10}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)
	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	data := response["data"].(map[string]any)
	amount := data["amount"].(map[string]any)
	credit := data["credit"].(map[string]any)
	require.EqualValues(t, 0, amount["minor"])
	require.Equal(t, "8.00", amount["intended"])
	require.Equal(t, "$8.00", amount["formatted"])
	require.Equal(t, "10.00", credit["usd_value"])
	require.EqualValues(t, 5_000_000, credit["quota"])
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Equal(t, model.RechargePayRateDiscountBps, payment.RechargePayRateBps)
	require.Zero(t, payment.PaymentAmountMinor)
	require.Zero(t, payment.QuotaGranted)
}

func TestCreateGlobalPaymentCheckoutFlexibleIntendedIsPayAmount(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(`{"provider":"anyway","product_id":"global-credit","intended_amount":80}`))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", user.Id)
	CreateGlobalPaymentCheckout(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "intended_amount=80.00")
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	data := response["data"].(map[string]any)
	amount := data["amount"].(map[string]any)
	credit := data["credit"].(map[string]any)
	require.EqualValues(t, 0, amount["minor"])
	require.Equal(t, "80.00", amount["intended"])
	require.Equal(t, "100.00", credit["usd_value"])
	require.EqualValues(t, 50_000_000, credit["quota"])
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Zero(t, payment.PaymentAmountMinor)
	require.Zero(t, payment.QuotaGranted)
	require.Equal(t, model.RechargePayRateDiscountBps, payment.RechargePayRateBps)
}

func TestAnywayWebhookSettlesFlexibleDiscountFromVerifiedPaidAmount(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "anyway", ProductID: model.GlobalFlexibleCreditProductID,
		PaymentCurrency: "USD", EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: "ORD_DISCOUNT_FLEX", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 8000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	var receipts []int64
	sendTopUpReceiptForOrder = func(_ int, money float64, usdAmount int64, _ string) {
		require.Equal(t, 80.0, money)
		receipts = append(receipts, usdAmount)
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_DISCOUNT_FLEX","amountCents":1}}}`)
	for attempt := 0; attempt < 2; attempt++ {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
		c.Request.Header.Set("webhook-id", "evt_discount_flex")
		AnywayWebhook(c)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 50_000_000, globalQuota)
	var freshUser model.User
	require.NoError(t, model.DB.First(&freshUser, user.Id).Error)
	require.Zero(t, freshUser.Quota)
	require.Equal(t, []int64{50_000_000}, receipts)
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.EqualValues(t, 8000, freshPayment.PaymentAmountMinor)
	require.EqualValues(t, 50_000_000, freshPayment.QuotaGranted)
	var analytics model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_id = ?", "topup:"+topUp.TradeNo).First(&analytics).Error)
	require.Equal(t, 80.0, analytics.AmountUSD)
	require.EqualValues(t, 50_000_000, analytics.Quota)
}

func postGlobalCheckout(t *testing.T, userID int, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/payments/checkout", bytes.NewBufferString(body))
	c.Request.Host = "global.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", userID)
	CreateGlobalPaymentCheckout(c)
	return recorder
}

func TestCreateGlobalPaymentCheckoutCreditFiveOrdinaryPaysFive(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":5}`)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	data := response["data"].(map[string]any)
	amount := data["amount"].(map[string]any)
	credit := data["credit"].(map[string]any)
	require.Equal(t, "5.00", amount["intended"])
	require.Equal(t, "5.00", credit["usd_value"])
	require.EqualValues(t, 2_500_000, credit["quota"])
	require.Contains(t, recorder.Body.String(), "intended_amount=5.00")
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Zero(t, payment.PaymentAmountMinor)
}

func TestCreateGlobalPaymentCheckoutCreditFiveEligiblePaysFour(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	recorder := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":5}`)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	data := response["data"].(map[string]any)
	require.Equal(t, "4.00", data["amount"].(map[string]any)["intended"])
	require.Equal(t, "5.00", data["credit"].(map[string]any)["usd_value"])
	require.EqualValues(t, 2_500_000, data["credit"].(map[string]any)["quota"])
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.Equal(t, model.RechargePayRateDiscountBps, payment.RechargePayRateBps)
	require.Zero(t, payment.PaymentAmountMinor)
}

func TestCreateGlobalPaymentCheckoutCreditOneHundredEligiblePaysEighty(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	recorder := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":100}`)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), `"intended":"80.00"`)
	require.Contains(t, recorder.Body.String(), `"usd_value":"100.00"`)
	require.Contains(t, recorder.Body.String(), "intended_amount=80.00")
}

func TestCreateGlobalPaymentCheckoutCreditFiveOhOneRoundsPayUp(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	recorder := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":5.01}`)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	data := response["data"].(map[string]any)
	require.Equal(t, "4.01", data["amount"].(map[string]any)["intended"])
	require.Equal(t, "5.01", data["credit"].(map[string]any)["usd_value"])
	require.EqualValues(t, 2_506_250, data["credit"].(map[string]any)["quota"])
}

func TestCreateGlobalPaymentCheckoutRejectsCreditFourForOrdinaryAndEligible(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	ordinary := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":4}`)
	require.Equal(t, http.StatusBadRequest, ordinary.Code, ordinary.Body.String())
	require.Contains(t, ordinary.Body.String(), "Credit must be between $5.00")
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	eligible := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":4}`)
	require.Equal(t, http.StatusBadRequest, eligible.Code, eligible.Body.String())
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutIntendedFourOnlyEligible(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	ordinary := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","intended_amount":4}`)
	require.Equal(t, http.StatusBadRequest, ordinary.Code, ordinary.Body.String())
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	eligible := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","intended_amount":4}`)
	require.Equal(t, http.StatusOK, eligible.Code, eligible.Body.String())
	require.Contains(t, eligible.Body.String(), `"intended":"4.00"`)
	require.Contains(t, eligible.Body.String(), `"usd_value":"5.00"`)
}

func TestCreateGlobalPaymentCheckoutRejectsDualAmountFields(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	recorder := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":5,"intended_amount":5}`)
	require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "not both")
	var count int64
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateGlobalPaymentCheckoutIgnoresClientDiscountAndNeverUsesFixedLinks(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	setting.AnywayCardPresetLinks = []setting.AnywayPaymentLinkConfiguration{{
		Method: setting.AnywayPaymentMethodCard, Provider: "STRIPE", AmountUSD: 10,
		PaymentLinkID: "PL_CARD10", PaymentLink: "https://app.anyway.sh/pay/PL_CARD10",
	}, {
		Method: setting.AnywayPaymentMethodCard, Provider: "STRIPE", AmountUSD: 20,
		PaymentLinkID: "PL_CARD20", PaymentLink: "https://app.anyway.sh/pay/PL_CARD20",
	}, {
		Method: setting.AnywayPaymentMethodCard, Provider: "STRIPE", AmountUSD: 50,
		PaymentLinkID: "PL_CARD50", PaymentLink: "https://app.anyway.sh/pay/PL_CARD50",
	}, {
		Method: setting.AnywayPaymentMethodCard, Provider: "STRIPE", AmountUSD: 100,
		PaymentLinkID: "PL_CARD100", PaymentLink: "https://app.anyway.sh/pay/PL_CARD100",
	}}
	for _, amount := range []int{10, 20, 50, 100} {
		body := fmt.Sprintf(`{"provider":"anyway","product_id":"global-credit","credit_amount":%d,"pay_rate":0.1,"quota":1,"recharge_pay_rate_bps":8000}`, amount)
		recorder := postGlobalCheckout(t, user.Id, body)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Contains(t, recorder.Body.String(), "https://app.anyway.sh/pay/PL_FIXTURE")
		require.NotContains(t, recorder.Body.String(), "PL_CARD")
		require.Contains(t, recorder.Body.String(), fmt.Sprintf("intended_amount=%d.00", amount))
	}
	var payments []model.PaymentTransaction
	require.NoError(t, model.DB.Find(&payments).Error)
	require.Len(t, payments, 4)
	for _, payment := range payments {
		require.Equal(t, model.GlobalFlexibleCreditProductID, payment.ProductID)
		require.Zero(t, payment.PaymentAmountMinor)
		require.Zero(t, payment.QuotaGranted)
		require.Zero(t, payment.RechargePayRateBps)
	}
}

type localAnywayTransport func(*http.Request) (*http.Response, error)

func (f localAnywayTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func localAnywayJSONResponse(t *testing.T, value any) *http.Response {
	t.Helper()
	body, err := common.Marshal(value)
	require.NoError(t, err)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}
}

func localAnywayWebhookSigner(t *testing.T) func(webhookID string, body []byte) http.Header {
	t.Helper()
	// Deterministic test-only key keeps the service's signing-key cache valid across subtests.
	privateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	publicKey := privateKey.Public().(ed25519.PublicKey)
	previous := http.DefaultTransport
	http.DefaultTransport = localAnywayTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://api.anyway.sh/v1/webhooks/signing-key" {
			return nil, fmt.Errorf("unexpected test HTTP request: %s", r.URL)
		}
		return localAnywayJSONResponse(t, map[string]any{"keys": []any{map[string]string{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "x": base64.RawURLEncoding.EncodeToString(publicKey)}}}), nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	verifyAnywayWebhook = service.VerifyAnywayWebhook
	return func(webhookID string, body []byte) http.Header {
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		signed := append([]byte(webhookID+"."+timestamp+"."), body...)
		headers := make(http.Header)
		headers.Set("webhook-id", webhookID)
		headers.Set("webhook-timestamp", timestamp)
		headers.Set("webhook-signature", "v1a,"+base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, signed)))
		return headers
	}
}

func useLocalAnywayMerchantHTTP(t *testing.T, order func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error)) {
	t.Helper()
	previous := http.DefaultTransport
	config := setting.GetGlobalAnywayConfiguration()
	http.DefaultTransport = localAnywayTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "merchant-api-prod.anyway.sh" {
			return previous.RoundTrip(r)
		}
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, config.MerchantAPIKey, r.Header.Get("X-API-Key"))
		require.True(t, strings.HasPrefix(r.URL.Path, "/v1/orders/"))
		facts, err := order(strings.TrimPrefix(r.URL.Path, "/v1/orders/"), config)
		if err != nil {
			return nil, err
		}
		return localAnywayJSONResponse(t, map[string]any{"success": true, "data": facts}), nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	getAnywayOrder = service.GetAnywayOrderWithConfiguration
}

func postAnywayWebhook(t *testing.T, payload []byte, headers http.Header) (*httptest.ResponseRecorder, *gin.Context) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewReader(payload))
	request.Header = headers.Clone()
	c.Request = request
	AnywayWebhook(c)
	return recorder, c
}

func parseCheckoutTransactionID(t *testing.T, body []byte) int {
	t.Helper()
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			TransactionID int `json:"transaction_id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(body, &response))
	require.True(t, response.Success)
	require.Greater(t, response.Data.TransactionID, 0)
	return response.Data.TransactionID
}

func TestAnywayWebhookCreditsVerifiedPaidFromSignedCheckout(t *testing.T) {
	setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	setting.GlobalAnywayCryptoEnabled = true
	setting.GlobalAnywayCryptoFlexibleAmount = true
	setting.GlobalAnywayCryptoProvider = "CRYPTO"
	setting.GlobalAnywayCryptoPaymentLinkID = "PL_CRYPTO"
	setting.GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	sign := localAnywayWebhookSigner(t)

	cases := []struct {
		name         string
		entitled     bool
		crypto       bool
		creditAmount int
		paidMinor    int64
		wantQuota    int64
		linkID       string
	}{
		{name: "ordinary_card_credit10_paid4", creditAmount: 10, paidMinor: 400, wantQuota: 2_000_000, linkID: "PL_FIXTURE"},
		{name: "ordinary_card_credit10_paid8", creditAmount: 10, paidMinor: 800, wantQuota: 4_000_000, linkID: "PL_FIXTURE"},
		{name: "ordinary_card_credit10_paid10", creditAmount: 10, paidMinor: 1000, wantQuota: 5_000_000, linkID: "PL_FIXTURE"},
		{name: "entitled_card_credit10_paid4", entitled: true, creditAmount: 10, paidMinor: 400, wantQuota: 2_500_000, linkID: "PL_FIXTURE"},
		{name: "entitled_card_credit10_paid8", entitled: true, creditAmount: 10, paidMinor: 800, wantQuota: 5_000_000, linkID: "PL_FIXTURE"},
		{name: "entitled_card_credit10_paid10", entitled: true, creditAmount: 10, paidMinor: 1000, wantQuota: 6_250_000, linkID: "PL_FIXTURE"},
		{name: "entitled_card_credit100_paid4", entitled: true, creditAmount: 100, paidMinor: 400, wantQuota: 2_500_000, linkID: "PL_FIXTURE"},
		{name: "ordinary_crypto_credit10_paid4", crypto: true, creditAmount: 10, paidMinor: 400, wantQuota: 2_000_000, linkID: "PL_CRYPTO"},
		{name: "entitled_crypto_credit10_paid8", entitled: true, crypto: true, creditAmount: 10, paidMinor: 800, wantQuota: 5_000_000, linkID: "PL_CRYPTO"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user := &model.User{Username: common.GetUUID()[:12], Password: "x", Status: common.UserStatusEnabled, AffCode: common.GetUUID()[:8]}
			require.NoError(t, model.DB.Create(user).Error)
			if tc.entitled {
				_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
				require.NoError(t, err)
			}
			body := fmt.Sprintf(`{"provider":"anyway","product_id":"global-credit","credit_amount":%d}`, tc.creditAmount)
			if tc.crypto {
				body = fmt.Sprintf(`{"provider":"anyway","product_id":"global-credit","payment_method":"crypto","credit_amount":%d}`, tc.creditAmount)
			}
			checkout := postGlobalCheckout(t, user.Id, body)
			require.Equal(t, http.StatusOK, checkout.Code, checkout.Body.String())
			var payment model.PaymentTransaction
			require.NoError(t, model.DB.First(&payment, parseCheckoutTransactionID(t, checkout.Body.Bytes())).Error)
			var topUp model.TopUp
			require.NoError(t, model.DB.First(&topUp, payment.TopUpID).Error)

			orderID := "ORD_" + tc.name
			authoritativeOrder := func(gotID string, _ setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
				require.Equal(t, orderID, gotID)
				order := service.AnywayOrder{
					OrderID: orderID, Status: "PAID", MerchantReference: topUp.TradeNo,
					AmountCents: tc.paidMinor, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: tc.linkID,
				}
				if tc.crypto {
					order.Chain = "base"
					order.FromAddress = "0xabc"
					order.TransactionHash = "0xhash"
				}
				return order, nil
			}
			useLocalAnywayMerchantHTTP(t, authoritativeOrder)
			payload, err := common.Marshal(map[string]any{
				"type": "order.paid",
				"data": map[string]any{"order": map[string]any{
					"orderId": orderID, "merchantReference": "forged-reference", "amountCents": int64(1),
				}},
			})
			require.NoError(t, err)
			eventID := "evt_" + tc.name
			hook, _ := postAnywayWebhook(t, payload, sign(eventID, payload))
			require.Equal(t, http.StatusOK, hook.Code, hook.Body.String())
			quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
			require.NoError(t, err)
			require.EqualValues(t, tc.wantQuota, quota)

			replay, _ := postAnywayWebhook(t, payload, sign(eventID, payload))
			require.Equal(t, http.StatusOK, replay.Code, replay.Body.String())
			quota, err = model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
			require.NoError(t, err)
			require.EqualValues(t, tc.wantQuota, quota)

			var fresh model.PaymentTransaction
			require.NoError(t, model.DB.First(&fresh, payment.Id).Error)
			require.EqualValues(t, tc.paidMinor, fresh.PaymentAmountMinor)
			require.EqualValues(t, tc.wantQuota, fresh.QuotaGranted)
			if tc.crypto {
				require.Equal(t, setting.AnywayPaymentMethodCrypto, fresh.PaymentMethod)
				require.Equal(t, "base", fresh.PaymentNetwork)
				require.Equal(t, "0xabc", fresh.PayerAddress)
				require.Equal(t, "0xhash", fresh.ProviderTxHash)
			}
		})
	}
}

func TestAnywayWebhookSignedCheckoutRejectsForgeryWithoutCredit(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	setting.GlobalAnywayFlexibleAmount = true
	sign := localAnywayWebhookSigner(t)
	checkout := postGlobalCheckout(t, user.Id, `{"provider":"anyway","product_id":"global-credit","credit_amount":10}`)
	require.Equal(t, http.StatusOK, checkout.Code, checkout.Body.String())
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment, parseCheckoutTransactionID(t, checkout.Body.Bytes())).Error)
	var topUp model.TopUp
	require.NoError(t, model.DB.First(&topUp, payment.TopUpID).Error)

	payload, err := common.Marshal(map[string]any{
		"type": "order.paid",
		"data": map[string]any{"order": map[string]any{
			"orderId": "ORD_FORGE", "merchantReference": topUp.TradeNo, "amountCents": int64(99999),
		}},
	})
	require.NoError(t, err)

	lookups := 0
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		lookups++
		return service.AnywayOrder{
			OrderID: "ORD_FORGE", Status: "PAID", MerchantReference: topUp.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	verifyAnywayWebhook = service.VerifyAnywayWebhook
	badHeaders := http.Header{}
	badHeaders.Set("webhook-id", "evt_bad_sig")
	badHeaders.Set("webhook-timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	badHeaders.Set("webhook-signature", "v1a,"+base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)))
	require.ErrorContains(t, service.VerifyAnywayWebhook(badHeaders, payload, time.Now()), "invalid Anyway webhook signature")
	_, badContext := postAnywayWebhook(t, payload, badHeaders)
	require.Equal(t, http.StatusUnauthorized, badContext.Writer.Status())
	require.Zero(t, lookups)

	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		lookups++
		return service.AnywayOrder{
			OrderID: "ORD_FORGE", Status: "PAID", MerchantReference: "",
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	missing, _ := postAnywayWebhook(t, payload, sign("evt_missing_ref", payload))
	require.Equal(t, http.StatusBadRequest, missing.Code, missing.Body.String())
	require.Contains(t, missing.Body.String(), "incomplete anyway event")

	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		lookups++
		return service.AnywayOrder{
			OrderID: "ORD_FORGE", Status: "PAID", MerchantReference: "global_missing_order",
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", PaymentLinkID: "PL_FIXTURE",
		}, nil
	}
	wrong, _ := postAnywayWebhook(t, payload, sign("evt_wrong_ref", payload))
	require.Equal(t, http.StatusBadRequest, wrong.Code, wrong.Body.String())
	require.Contains(t, wrong.Body.String(), "payment order not found")

	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Zero(t, quota)
	var pending model.PaymentTransaction
	require.NoError(t, model.DB.First(&pending, payment.Id).Error)
	require.Equal(t, model.PaymentStatusPending, pending.Status)
	require.Zero(t, pending.PaymentAmountMinor)
}
