package controller

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/stretchr/testify/require"
)

// A paused checkout must not strand orders that are already open.
//
// The checkout switches (StripeApiSecret/StripePriceId, CreemApiKey/
// CreemProducts, WaffoEnabled, PayPalEnabled, InfiniEnabled, and the Epay
// method list) control whether NEW orders can be created. Settlement of an
// existing order only needs the verification credential, so these tests pause
// the checkout and assert the callback still reaches signature verification
// instead of being turned away with the "channel not enabled" 503.
//
// Every case here is network-free: the verifiers either compute an HMAC locally
// or, for PayPal, return on the missing-signature-headers check before any
// outbound request is built.

func TestStripeSettlementSurvivesCheckoutConfigurationChange(t *testing.T) {
	setupUserManageControllerTestDB(t)
	prevSecret, prevAPI, prevPrice := setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId
	t.Cleanup(func() {
		setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = prevSecret, prevAPI, prevPrice
	})

	// Checkout paused (no API key, no price id) but the signing secret intact.
	setting.StripeWebhookSecret, setting.StripeApiSecret, setting.StripePriceId = "whsec_fake", "", ""

	ctx, recorder := webhookContext(t, "/api/stripe/webhook", []byte(`{"id":"evt_1"}`), map[string]string{"Stripe-Signature": "deadbeef"})
	StripeWebhook(ctx)

	require.Equal(t, http.StatusBadRequest, recorder.Code,
		"a paused checkout must not turn a signed callback into 503; it must reach verification")
}

func TestCreemSettlementSurvivesCheckoutConfigurationChange(t *testing.T) {
	setupUserManageControllerTestDB(t)
	prevSecret, prevKey, prevProducts := setting.CreemWebhookSecret, setting.CreemApiKey, setting.CreemProducts
	t.Cleanup(func() {
		setting.CreemWebhookSecret, setting.CreemApiKey, setting.CreemProducts = prevSecret, prevKey, prevProducts
	})

	// Checkout paused: no API key and an empty product list.
	setting.CreemWebhookSecret, setting.CreemApiKey, setting.CreemProducts = "fake-webhook-secret", "", "[]"

	body := []byte(`{"eventType":"checkout.completed","id":"evt_paused","object":{"request_id":"trade-paused","order":{"status":"paid","type":"onetime","amount_paid":100}}}`)
	ctx, recorder := webhookContext(t, "/api/creem/webhook", body, map[string]string{CreemSignatureHeader: strings.Repeat("0", 64)})
	CreemWebhook(ctx)

	require.Equal(t, http.StatusUnauthorized, recorder.Code,
		"the callback must reach signature verification while the checkout is paused")
}

func TestInfiniSettlementSurvivesCheckoutPause(t *testing.T) {
	setupUserManageControllerTestDB(t)
	prevEnabled := setting.InfiniEnabled
	prevKeyID, prevSecret, prevWebhook := setting.InfiniKeyId, setting.InfiniSecretKey, setting.InfiniWebhookSecret
	t.Cleanup(func() {
		setting.InfiniEnabled = prevEnabled
		setting.InfiniKeyId, setting.InfiniSecretKey, setting.InfiniWebhookSecret = prevKeyID, prevSecret, prevWebhook
	})

	setting.InfiniEnabled = false // new checkouts paused
	setting.InfiniKeyId, setting.InfiniSecretKey, setting.InfiniWebhookSecret = "key-id", "secret", "webhook-secret"

	ctx, recorder := webhookContext(t, "/api/infini/webhook", []byte(`{}`), nil)
	InfiniWebhook(ctx)

	require.Equal(t, http.StatusUnauthorized, recorder.Code,
		"a paused Infini checkout must still accept an existing order's callback")
}

func TestPayPalSettlementSurvivesCheckoutPause(t *testing.T) {
	setupUserManageControllerTestDB(t)
	prevEnabled, prevSandbox := setting.PayPalEnabled, setting.PayPalSandbox
	prevClient, prevSecret, prevWebhookID := setting.PayPalClientID, setting.PayPalClientSecret, setting.PayPalWebhookID
	t.Cleanup(func() {
		setting.PayPalEnabled, setting.PayPalSandbox = prevEnabled, prevSandbox
		setting.PayPalClientID, setting.PayPalClientSecret, setting.PayPalWebhookID = prevClient, prevSecret, prevWebhookID
	})

	setting.PayPalEnabled = false // new checkouts paused
	setting.PayPalClientID, setting.PayPalClientSecret, setting.PayPalWebhookID = "client", "secret", "WH-FIXTURE"

	// No PayPal-* headers: the verifier returns on its missing-header check
	// before it would build any outbound verification request.
	ctx, recorder := webhookContext(t, "/api/paypal/webhook", []byte(`{"id":"WH-EVT-1","event_type":"PAYMENT.CAPTURE.COMPLETED"}`), nil)
	PayPalWebhook(ctx)

	require.Equal(t, http.StatusUnauthorized, recorder.Code,
		"a paused PayPal checkout must still accept an existing order's callback")
}

func TestWaffoSettlementPredicateIgnoresCheckoutSwitch(t *testing.T) {
	prevEnabled, prevSandbox := setting.WaffoEnabled, setting.WaffoSandbox
	prevKey, prevPrivate, prevCert := setting.WaffoApiKey, setting.WaffoPrivateKey, setting.WaffoPublicCert
	t.Cleanup(func() {
		setting.WaffoEnabled, setting.WaffoSandbox = prevEnabled, prevSandbox
		setting.WaffoApiKey, setting.WaffoPrivateKey, setting.WaffoPublicCert = prevKey, prevPrivate, prevCert
	})

	setting.WaffoSandbox = false
	setting.WaffoApiKey, setting.WaffoPrivateKey, setting.WaffoPublicCert = "api", "private", "cert"

	setting.WaffoEnabled = true
	require.True(t, isWaffoWebhookConfigured())
	setting.WaffoEnabled = false
	require.True(t, isWaffoWebhookConfigured(),
		"the WaffoEnabled checkout switch must not be part of settlement availability")
}

func TestEpaySettlementPredicateIgnoresCheckoutMethodList(t *testing.T) {
	prevMethods := operation_setting.PayMethods
	prevAddress, prevID, prevKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	t.Cleanup(func() {
		operation_setting.PayMethods = prevMethods
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = prevAddress, prevID, prevKey
	})

	// Checkout paused by removing every selectable method; credentials intact.
	operation_setting.PayMethods = nil
	operation_setting.PayAddress = "https://epay.invalid"
	operation_setting.EpayId = "1001"
	operation_setting.EpayKey = "fixture-key"

	require.True(t, isEpayWebhookConfigured(),
		"the callback must be recognised as configured while the checkout method list is empty")
}

// readFunctionSource returns the body of a top-level func in a source file.
func readFunctionSource(t *testing.T, path string, name string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	source := string(raw)
	start := strings.Index(source, "func "+name+"(")
	require.GreaterOrEqual(t, start, 0, "func %s not found in %s", name, path)
	open := strings.Index(source[start:], "{")
	require.GreaterOrEqual(t, open, 0)
	depth := 0
	for i := start + open; i < len(source); i++ {
		switch source[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return source[start : i+1]
			}
		}
	}
	t.Fatalf("unterminated function %s", name)
	return ""
}

// TestAvailabilityPredicatesDoNotConsultCheckoutSwitches is the executable rule
// that keeps the settlement gate credential-based: re-introducing a checkout
// switch inside one of these predicates silently strands in-flight orders.
func TestAvailabilityPredicatesDoNotConsultCheckoutSwitches(t *testing.T) {
	// go test runs with the package directory as the working directory.
	const path = "payment_webhook_availability.go"
	predicates := []string{
		"isStripeWebhookConfigured",
		"isCreemWebhookConfigured",
		"isWaffoWebhookConfigured",
		"isPayPalWebhookConfigured",
		"isInfiniWebhookConfigured",
		"isEpayWebhookConfigured",
		"isAnywayWebhookEnabled",
	}
	checkoutSwitches := []string{
		"setting.StripeApiSecret",
		"setting.StripePriceId",
		"setting.CreemApiKey",
		"setting.CreemProducts",
		"setting.WaffoEnabled",
		"setting.PayPalEnabled",
		"setting.GlobalPayPalEnabled",
		"setting.InfiniEnabled",
		"PayMethods",
		"GlobalAnywayEnabled",
	}
	for _, predicate := range predicates {
		body := readFunctionSource(t, path, predicate)
		for _, flag := range checkoutSwitches {
			require.NotContains(t, body, flag,
				"%s must not consult the %s checkout switch", predicate, flag)
		}
	}
}
