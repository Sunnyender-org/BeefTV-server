package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Payment webhook hardening regression tests (GHSA-v828-m3pf-vq9q).
//
// Everything here runs against loopback httptest recorders, fake keys and a
// disposable SQLite database: no provider is contacted, no email is sent and no
// real payment state exists.

func withAnonymousLimitKB(t *testing.T, kb int) {
	t.Helper()
	previous := constant.AnonymousRequestBodyLimitKB
	constant.AnonymousRequestBodyLimitKB = kb
	t.Cleanup(func() { constant.AnonymousRequestBodyLimitKB = previous })
}

func webhookContext(t *testing.T, target string, body []byte, headers map[string]string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, target, strings.NewReader(string(body)))
	ctx.Request.ContentLength = -1
	for key, value := range headers {
		ctx.Request.Header.Set(key, value)
	}
	return ctx, recorder
}

func withCreemConfig(t *testing.T, apiKey, webhookSecret, products string) {
	t.Helper()
	prevKey, prevSecret, prevProducts := setting.CreemApiKey, setting.CreemWebhookSecret, setting.CreemProducts
	setting.CreemApiKey, setting.CreemWebhookSecret, setting.CreemProducts = apiKey, webhookSecret, products
	t.Cleanup(func() {
		setting.CreemApiKey, setting.CreemWebhookSecret, setting.CreemProducts = prevKey, prevSecret, prevProducts
	})
}

func TestCreemWebhookRejectsDisabledChannelBeforeReadingBody(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	withCreemConfig(t, "", "", "[]")

	// A payload that would create an order if it were ever processed.
	body := []byte(`{"eventType":"checkout.completed","id":"evt_disabled","object":{"request_id":"trade-disabled","order":{"status":"paid","type":"onetime","amount":100}}}`)
	ctx, recorder := webhookContext(t, "/api/creem/webhook", body, map[string]string{CreemSignatureHeader: "deadbeef"})

	CreemWebhook(ctx)

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	var orders int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&orders).Error)
	require.Zero(t, orders, "a disabled channel must not touch orders")
}

func TestCreemWebhookRejectsOversizedBody(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	withCreemConfig(t, "fake-api-key", "fake-webhook-secret", `[{"productId":"prod_1","name":"T","price":1,"currency":"USD","quota":500000}]`)
	withAnonymousLimitKB(t, 1)

	oversized := []byte(`{"eventType":"checkout.completed","padding":"` + strings.Repeat("x", 4096) + `"}`)
	ctx, recorder := webhookContext(t, "/api/creem/webhook", oversized, map[string]string{CreemSignatureHeader: "deadbeef"})

	CreemWebhook(ctx)

	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)

	var orders int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&orders).Error)
	require.Zero(t, orders)
}

func TestCreemWebhookRejectsBadSignatureWithoutSideEffects(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	withCreemConfig(t, "fake-api-key", "fake-webhook-secret", `[{"productId":"prod_1","name":"T","price":1,"currency":"USD","quota":500000}]`)

	body := []byte(`{"eventType":"checkout.completed","id":"evt_bad_sig","object":{"request_id":"trade-bad-sig","order":{"status":"paid","type":"onetime","amount":100}}}`)
	ctx, recorder := webhookContext(t, "/api/creem/webhook", body, map[string]string{CreemSignatureHeader: "0000000000000000000000000000000000000000000000000000000000000000"})

	CreemWebhook(ctx)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)

	var orders int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&orders).Error)
	require.Zero(t, orders, "an unsigned payload must never create an order")
}

func TestCreemWebhookAcceptsAValidFixtureAndIsIdempotent(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	const secret = "fake-webhook-secret"
	withCreemConfig(t, "fake-api-key", secret, `[{"productId":"prod_1","name":"T","price":1,"currency":"USD","quota":500000}]`)

	// Unknown reference id: the signed event is accepted but must not create or
	// credit anything.
	unknown := []byte(`{"eventType":"checkout.completed","id":"evt_unknown_ref","object":{"request_id":"trade-not-ours","order":{"status":"paid","type":"onetime","amount_paid":100}}}`)
	ctx, recorder := webhookContext(t, "/api/creem/webhook", unknown, map[string]string{CreemSignatureHeader: generateCreemSignature(string(unknown), secret)})
	CreemWebhook(ctx)
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var orders int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&orders).Error)
	require.Zero(t, orders, "an unknown request_id must not create or credit an order")

	// Legitimate provider format still settles: a signed checkout.completed for
	// a local pending order credits it exactly once.
	user := &model.User{Username: "creem-webhook-user", Email: "creem-webhook@example.com", AffCode: "creem-webhook-user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	const tradeNo = "trade-creem-valid"
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        user.Id,
		TradeNo:       tradeNo,
		PaymentMethod: PaymentMethodCreem,
		Amount:        1,
		Money:         1,
		Status:        common.TopUpStatusPending,
		CreateTime:    common.GetTimestamp(),
	}).Error)

	valid := []byte(`{"eventType":"checkout.completed","id":"evt_valid_fixture","object":{"request_id":"` + tradeNo + `","order":{"status":"paid","type":"onetime","amount_paid":100,"id":"order_fixture","currency":"USD"},"customer":{"email":"creem-webhook@example.com","name":"Fixture"}}}`)
	signature := generateCreemSignature(string(valid), secret)

	ctx, recorder = webhookContext(t, "/api/creem/webhook", valid, map[string]string{CreemSignatureHeader: signature})
	CreemWebhook(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	var refreshed model.User
	require.NoError(t, db.First(&refreshed, user.Id).Error)
	credited := refreshed.Quota
	require.NotZero(t, credited, "a verified fixture must settle the pending order")

	// Replaying the same signed event is deduplicated, not re-credited.
	ctx, recorder = webhookContext(t, "/api/creem/webhook", valid, map[string]string{CreemSignatureHeader: signature})
	CreemWebhook(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	var afterReplay model.User
	require.NoError(t, db.First(&afterReplay, user.Id).Error)
	require.Equal(t, credited, afterReplay.Quota, "a replayed event must not credit twice")
}

func TestWaffoWebhookReportsUnconfiguredAsUnavailable(t *testing.T) {
	setupUserManageControllerTestDB(t)

	prevEnabled := setting.WaffoEnabled
	prevKey := setting.WaffoApiKey
	prevPrivate := setting.WaffoPrivateKey
	prevCert := setting.WaffoPublicCert
	prevSandbox := setting.WaffoSandbox
	setting.WaffoEnabled = true
	setting.WaffoSandbox = false
	setting.WaffoApiKey = "" // configured "on" but no SDK credentials
	setting.WaffoPrivateKey = ""
	setting.WaffoPublicCert = ""
	t.Cleanup(func() {
		setting.WaffoEnabled = prevEnabled
		setting.WaffoApiKey = prevKey
		setting.WaffoPrivateKey = prevPrivate
		setting.WaffoPublicCert = prevCert
		setting.WaffoSandbox = prevSandbox
	})

	body := []byte(`{"eventType":"PAYMENT","result":{"merchantOrderId":"trade-waffo"}}`)
	ctx, recorder := webhookContext(t, "/api/waffo/webhook", body, map[string]string{"X-SIGNATURE": "deadbeef"})

	WaffoWebhook(ctx)

	// 503 (not enabled / not ready), never an anonymous 500.
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

func TestWaffoWebhookUnconfiguredChannelIsUnavailable(t *testing.T) {
	setupUserManageControllerTestDB(t)

	prevEnabled, prevSandbox := setting.WaffoEnabled, setting.WaffoSandbox
	prevKey, prevPrivate, prevCert := setting.WaffoApiKey, setting.WaffoPrivateKey, setting.WaffoPublicCert
	setting.WaffoEnabled = false
	setting.WaffoSandbox = false
	setting.WaffoApiKey, setting.WaffoPrivateKey, setting.WaffoPublicCert = "", "", ""
	t.Cleanup(func() {
		setting.WaffoEnabled, setting.WaffoSandbox = prevEnabled, prevSandbox
		setting.WaffoApiKey, setting.WaffoPrivateKey, setting.WaffoPublicCert = prevKey, prevPrivate, prevCert
	})

	ctx, recorder := webhookContext(t, "/api/waffo/webhook", []byte(`{}`), map[string]string{"X-SIGNATURE": "deadbeef"})
	WaffoWebhook(ctx)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

func TestStripeWebhookRejectsUnconfiguredAndBadSignature(t *testing.T) {
	setupUserManageControllerTestDB(t)

	prevSecret, prevAPI, prevPrice := setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId
	t.Cleanup(func() {
		setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = prevSecret, prevAPI, prevPrice
	})

	setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = "", "", ""
	ctx, recorder := webhookContext(t, "/api/stripe/webhook", []byte(`{}`), map[string]string{"Stripe-Signature": "deadbeef"})
	StripeWebhook(ctx)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	// A signing secret without the rest of the top-up configuration must stay
	// closed too: an empty-key HMAC would otherwise verify.
	// With the signing secret present the request must reach signature
	// verification even if the checkout configuration has been cleared: the
	// empty-key bypass is closed by requiring the secret, not the price id.
	setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = "whsec_fake", "", ""
	ctx, recorder = webhookContext(t, "/api/stripe/webhook", []byte(`{}`), map[string]string{"Stripe-Signature": "deadbeef"})
	StripeWebhook(ctx)
	require.Equal(t, http.StatusBadRequest, recorder.Code)

	setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = "whsec_fake", "sk_fake", "price_fake"
	ctx, recorder = webhookContext(t, "/api/stripe/webhook", []byte(`{"id":"evt_1"}`), map[string]string{"Stripe-Signature": "deadbeef"})
	StripeWebhook(ctx)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestPayPalAndInfiniWebhooksRejectUnconfiguredChannels(t *testing.T) {
	setupUserManageControllerTestDB(t)

	prevPayPalEnabled := setting.PayPalEnabled
	prevGlobalPayPalEnabled := setting.GlobalPayPalEnabled
	prevInfiniEnabled := setting.InfiniEnabled
	t.Cleanup(func() {
		setting.PayPalEnabled = prevPayPalEnabled
		setting.GlobalPayPalEnabled = prevGlobalPayPalEnabled
		setting.InfiniEnabled = prevInfiniEnabled
	})

	setting.PayPalEnabled, setting.GlobalPayPalEnabled = false, false
	ctx, recorder := webhookContext(t, "/api/paypal/webhook", []byte(`{"id":"WH-1"}`), nil)
	PayPalWebhook(ctx)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	setting.InfiniEnabled = false
	ctx, recorder = webhookContext(t, "/api/infini/webhook", []byte(`{}`), nil)
	InfiniWebhook(ctx)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

func TestAnywayWebhookRejectsUnconfiguredChannelWithoutKeyFetch(t *testing.T) {
	setupUserManageControllerTestDB(t)

	called := false
	previousVerifier := verifyAnywayWebhook
	verifyAnywayWebhook = func(_ http.Header, _ []byte, _ time.Time) error {
		called = true
		return nil
	}
	t.Cleanup(func() { verifyAnywayWebhook = previousVerifier })

	previousKey := setting.GlobalAnywayMerchantAPIKey
	setting.GlobalAnywayMerchantAPIKey = ""
	t.Cleanup(func() { setting.GlobalAnywayMerchantAPIKey = previousKey })

	ctx, recorder := webhookContext(t, "/api/payments/anyway/webhook", []byte(`{"type":"order.paid"}`), nil)
	AnywayWebhook(ctx)

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.False(t, called, "a channel without settlement credentials must not reach the verifier")
}

// TestAnywayWebhookStillSettlesWhenOnlyNewCheckoutsArePaused guards the
// existing product contract that the availability guard must not break: the
// GlobalAnywayEnabled switch pauses new card checkouts, not settlement of
// already-opened ones.
func TestAnywayWebhookAvailabilityIgnoresTheCheckoutKillSwitch(t *testing.T) {
	previousEnabled := setting.GlobalAnywayEnabled
	previousKey := setting.GlobalAnywayMerchantAPIKey
	setting.GlobalAnywayEnabled = false
	setting.GlobalAnywayMerchantAPIKey = "ak_fixture="
	t.Cleanup(func() {
		setting.GlobalAnywayEnabled = previousEnabled
		setting.GlobalAnywayMerchantAPIKey = previousKey
	})

	require.True(t, isAnywayWebhookEnabled(),
		"the settlement guard must not be tied to the new-checkout switch")
}

func TestReadAnonymousWebhookBodyEnforcesTheCap(t *testing.T) {
	withAnonymousLimitKB(t, 1)

	oversized := []byte(strings.Repeat("z", 4096))
	ctx, recorder := webhookContext(t, "/api/stripe/webhook", oversized, nil)
	body, ok := readAnonymousWebhookBody(ctx)
	require.False(t, ok)
	require.Nil(t, body)
	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)

	withinLimit := []byte(`{"ok":true}`)
	ctx, recorder = webhookContext(t, "/api/stripe/webhook", withinLimit, nil)
	body, ok = readAnonymousWebhookBody(ctx)
	require.True(t, ok)
	require.Equal(t, withinLimit, body)
	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestPaymentWebhookAvailabilityHelpersMatchTheirConfig(t *testing.T) {
	prevStripeSecret, prevStripeAPI, prevStripePrice := setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId
	t.Cleanup(func() {
		setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = prevStripeSecret, prevStripeAPI, prevStripePrice
	})

	setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = "", "", ""
	require.False(t, isStripeWebhookConfigured())
	setting.StripeWebhookSecret = "whsec"
	require.True(t, isStripeWebhookConfigured(), "the signing secret is the verification credential")
	setting.StripeApiSecret, setting.StripePriceId = "", ""
	require.True(t, isStripeWebhookConfigured(),
		"checkout configuration must not gate settlement of already-opened orders")

	// Legitimate provider payload formatting stays intact: the cap is a size
	// limit, not a schema restriction.
	require.LessOrEqual(t, int64(len([]byte(`{"eventType":"checkout.completed"}`))), common.GetAnonymousRequestBodyLimitBytes())
	_ = model.TopUp{}
}
