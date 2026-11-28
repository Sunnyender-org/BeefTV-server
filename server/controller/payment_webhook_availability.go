package controller

import (
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// readAnonymousWebhookBody reads an unauthenticated callback body under the
// anonymous request-body cap.
//
// The router also installs middleware.AnonymousRequestBodyLimit on these
// routes; re-applying the cap here keeps handlers that are invoked directly
// (unit tests, future mounts) bounded, and it is the read that matters — the
// limit is enforced with io.LimitReader rather than Content-Length, so a
// missing/forged Content-Length or a chunked upload is capped too.
//
// ok=false means the response has already been written and the caller must
// return immediately.
func readAnonymousWebhookBody(c *gin.Context) ([]byte, bool) {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return nil, false
	}
	maxBytes := common.GetAnonymousRequestBodyLimitBytes()
	var reader io.Reader = c.Request.Body
	if maxBytes > 0 {
		reader = io.LimitReader(c.Request.Body, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return nil, false
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		c.AbortWithStatus(http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return data, true
}

// Payment webhook availability.
//
// Every one of these handlers is reachable without authentication, so the
// channel check must happen before the body is read or verified: an
// unconfigured provider must answer "not enabled" instead of parsing an
// attacker-controlled payload and reporting an internal error.
//
// Mirrors upstream QuantumNous/new-api controller/payment_webhook_availability.go
// (fix commit d2f7f9ee3adf3ef66798783a60d7bc712451c85c) adapted to this fork's
// settings surface, which has no payment-compliance gate.

func isStripeWebhookConfigured() bool {
	return strings.TrimSpace(setting.StripeWebhookSecret) != ""
}

// NOTE on the checkout/switch flags: StripeApiSecret, StripePriceId,
// CreemApiKey, CreemProducts, WaffoEnabled, PayPalEnabled and InfiniEnabled
// gate *opening new checkouts*. They must NOT gate settlement: a callback for an
// order that was already opened has to keep working while the operator has the
// channel paused, which is the same contract the Anyway path documents. The
// predicates below therefore key off the credential each verifier actually
// needs. Note what those credentials are for: fulfilment itself is local (every
// handler settles from the verified payload through model.Recharge*), but
// two verifiers do call the provider — PayPal posts to
// /v1/notifications/verify-webhook-signature, and Anyway fetches the remote
// signing keys — which is why the PayPal predicate needs the API client
// credentials and the Anyway predicate needs the merchant key. Local HMAC/SDK
// verifiers (Stripe, Creem, Waffo, Infini) need only their signing secret.

func isCreemWebhookConfigured() bool {
	return strings.TrimSpace(setting.CreemWebhookSecret) != ""
}

func isWaffoWebhookConfigured() bool {
	if setting.WaffoSandbox {
		return strings.TrimSpace(setting.WaffoSandboxApiKey) != "" &&
			strings.TrimSpace(setting.WaffoSandboxPrivateKey) != "" &&
			strings.TrimSpace(setting.WaffoSandboxPublicCert) != ""
	}
	return strings.TrimSpace(setting.WaffoApiKey) != "" &&
		strings.TrimSpace(setting.WaffoPrivateKey) != "" &&
		strings.TrimSpace(setting.WaffoPublicCert) != ""
}

// isPayPalWebhookConfigured requires the webhook id plus the API client
// credentials: verifyPayPalWebhook calls PayPal's verification endpoint, which
// needs an OAuth token (the verifier itself only validates the webhook id).
func isPayPalWebhookConfigured(global bool) bool {
	if global {
		return strings.TrimSpace(setting.GlobalPayPalWebhookID) != "" &&
			strings.TrimSpace(setting.GlobalPayPalClientID) != "" &&
			strings.TrimSpace(setting.GlobalPayPalClientSecret) != ""
	}
	return strings.TrimSpace(setting.PayPalWebhookID) != "" &&
		strings.TrimSpace(setting.PayPalClientID) != "" &&
		strings.TrimSpace(setting.PayPalClientSecret) != ""
}

func isInfiniWebhookConfigured() bool {
	return strings.TrimSpace(setting.InfiniKeyId) != "" &&
		strings.TrimSpace(setting.InfiniSecretKey) != "" &&
		strings.TrimSpace(setting.InfiniWebhookSecret) != ""
}

// isAnywayWebhookEnabled reports whether an Anyway callback can be verified and
// settled.
//
// It deliberately does NOT consult GlobalAnywayEnabled: that flag is the
// "open new card checkouts" kill switch, and the existing product contract is
// that turning it off pauses new checkouts without stranding already-opened
// ones (see TestAnywayWebhookSettlesVerifiedCardOrderAfterCheckoutKillSwitch).
// Settlement needs the stored merchant API key to fetch the authoritative
// order, so that key — not the checkout switch — is the availability fact.
func isAnywayWebhookEnabled() bool {
	config := setting.GetGlobalAnywayConfiguration()
	return strings.TrimSpace(config.MerchantAPIKey) != ""
}

func isEpayWebhookConfigured() bool {
	zpay := operation_setting.GetZpaySettingSnapshot()
	return zpay.ConfiguredFor("wxpay") || zpay.ConfiguredFor("alipay") || (strings.TrimSpace(operation_setting.PayAddress) != "" &&
		strings.TrimSpace(operation_setting.EpayId) != "" &&
		strings.TrimSpace(operation_setting.EpayKey) != "")
}
