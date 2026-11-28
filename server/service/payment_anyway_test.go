package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stretchr/testify/require"
)

func withAnywayTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	previousClient := anywayHTTPClient
	previousMerchantURL := anywayMerchantAPIBaseURL
	previousSigningURL := anywaySigningKeyURL
	previousConfig := setting.GetGlobalAnywayConfiguration()
	previousProbe := probeAnywayPaymentLink
	anywayHTTPClient = server.Client()
	anywayMerchantAPIBaseURL = server.URL
	anywaySigningKeyURL = server.URL + "/v1/webhooks/signing-key"
	fixtureConfig := previousConfig
	fixtureConfig.MerchantAPIKey = "ak_fixture="
	fixtureConfig.Enabled = true
	setting.ApplyGlobalAnywayConfiguration(fixtureConfig)
	anywayKeyCache.Lock()
	anywayKeyCache.keys = nil
	anywayKeyCache.expiresAt = time.Time{}
	anywayKeyCache.Unlock()
	t.Cleanup(func() {
		server.Close()
		anywayHTTPClient = previousClient
		anywayMerchantAPIBaseURL = previousMerchantURL
		anywaySigningKeyURL = previousSigningURL
		setting.ApplyGlobalAnywayConfiguration(previousConfig)
		probeAnywayPaymentLink = previousProbe
		anywayKeyCache.Lock()
		anywayKeyCache.keys = nil
		anywayKeyCache.expiresAt = time.Time{}
		anywayKeyCache.Unlock()
	})
	return server
}

func TestValidateAnywayConfigurationReadsBackPublishedFixedUSDProduct(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/product/PRD_FIXTURE", r.URL.Path)
		require.Equal(t, "ak_fixture=", r.Header.Get("X-API-Key"))
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{{
				"amount": 10, "currency": "USD", "flexibleAmount": false, "isActive": true,
				"paymentLinkUrl": nil, "pricingId": "PL_FIXTURE", "pricingType": "ONE_TIME",
			}},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, MerchantAPIKey: "ak_fixture=", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
	})
	require.NoError(t, err)
}

func TestValidateAnywayConfigurationAcceptsFixedTwentyUSD(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{
				{"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
					"pricingId": "PL_FLEX", "pricingType": "ONE_TIME", "provider": "STRIPE"},
				{"amount": 20, "currency": "USD", "flexibleAmount": false, "isActive": true,
					"pricingId": "PL_TWENTY", "pricingType": "ONE_TIME", "provider": "STRIPE"},
			},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture=", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FLEX", PaymentLink: "https://app.anyway.sh/pay/PL_FLEX",
		CardPresets: []setting.AnywayPaymentLinkConfiguration{{
			Method: setting.AnywayPaymentMethodCard, Provider: "STRIPE", AmountUSD: 20,
			PaymentLinkID: "PL_TWENTY", PaymentLink: "https://app.anyway.sh/pay/PL_TWENTY",
		}},
	})
	require.NoError(t, err)
}

func TestValidateAnywayConfigurationRejectsWrongAmount(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{{
				"amount": 20, "currency": "USD", "flexibleAmount": false, "isActive": true,
				"pricingId": "PL_FIXTURE", "pricingType": "ONE_TIME",
			}},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, MerchantAPIKey: "ak_fixture=", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
	})
	require.ErrorContains(t, err, "exactly one active fixed 10 USD")
}

func TestValidateAnywayConfigurationAcceptsFlexibleUSDLink(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{{
				"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
				"paymentLinkUrl": nil, "pricingId": "PL_FIXTURE", "pricingType": "ONE_TIME",
			}},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
	})
	require.NoError(t, err)
}

func TestValidateAnywayConfigurationRejectsFixedLinkInFlexibleMode(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{{
				"amount": 10, "currency": "USD", "flexibleAmount": false, "isActive": true,
				"paymentLinkUrl": nil, "pricingId": "PL_FIXTURE", "pricingType": "ONE_TIME",
			}},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
	})
	require.ErrorContains(t, err, "flexible USD")
}

func TestValidateAnywayConfigurationRejectsMismatchedPricingID(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{{
				"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
				"paymentLinkUrl": "https://checkout.anyway.sh/b/flexible-link", "pricingId": "PL_OTHER", "pricingType": "ONE_TIME",
			}},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://checkout.anyway.sh/b/flexible-link",
	})
	require.ErrorContains(t, err, "flexible USD")
}

func TestValidateAnywayConfigurationAcceptsDistinctCardAndCryptoLinks(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{
				{"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
					"pricingId": "PL_CARD", "pricingType": "ONE_TIME", "provider": "STRIPE"},
				{"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
					"pricingId": "PL_CRYPTO", "pricingType": "ONE_TIME", "provider": "CRYPTO"},
			},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_CARD", PaymentLink: "https://app.anyway.sh/pay/PL_CARD",
		CryptoEnabled: true, CryptoFlexibleAmount: true, CryptoProvider: "CRYPTO",
		CryptoPaymentLinkID: "PL_CRYPTO", CryptoPaymentLink: "https://app.anyway.sh/pay/PL_CRYPTO",
	})
	require.NoError(t, err)
}

func TestValidateAnywayConfigurationAcceptsCryptoLinkIdAndUSDC(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{
				{"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
					"linkId": "PL_CARD", "pricingId": "PRC_CARD", "pricingType": "ONE_TIME", "provider": "STRIPE"},
				{"amount": nil, "currency": "USDC", "flexibleAmount": true, "isActive": true,
					"linkId": "PL_CRYPTO", "pricingId": "PRC_CRYPTO", "pricingType": "ONE_TIME", "provider": "CRYPTO"},
			},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_CARD", PaymentLink: "https://app.anyway.sh/pay/PL_CARD",
		CryptoEnabled: true, CryptoFlexibleAmount: true, CryptoProvider: "CRYPTO",
		CryptoPaymentLinkID: "PL_CRYPTO", CryptoPaymentLink: "https://app.anyway.sh/pay/PL_CRYPTO",
	})
	require.NoError(t, err)
}

func TestAnywayWalletCurrencyMapsUSDCToUSDForCryptoOnly(t *testing.T) {
	require.Equal(t, "USD", AnywayWalletCurrency(setting.AnywayPaymentMethodCrypto, "usdc"))
	require.Equal(t, "USD", AnywayWalletCurrency(setting.AnywayPaymentMethodCrypto, "USD"))
	require.Equal(t, "EUR", AnywayWalletCurrency(setting.AnywayPaymentMethodCrypto, "eur"))
	require.Equal(t, "USDC", AnywayWalletCurrency(setting.AnywayPaymentMethodCard, "USDC"))
	require.Equal(t, "USD", AnywayWalletCurrency(setting.AnywayPaymentMethodCard, "usd"))
}

func TestValidateAnywayConfigurationRejectsCryptoProviderMismatch(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"productId": "PRD_FIXTURE", "status": "PUBLISHED",
			"paymentLinks": []map[string]any{
				{"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
					"pricingId": "PL_CARD", "pricingType": "ONE_TIME", "provider": "STRIPE"},
				{"amount": nil, "currency": "USD", "flexibleAmount": true, "isActive": true,
					"pricingId": "PL_CRYPTO", "pricingType": "ONE_TIME", "provider": "OTHER"},
			},
		}})
	})
	probeAnywayPaymentLink = func(context.Context, string) error { return nil }
	err := ValidateAnywayConfiguration(context.Background(), setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_CARD", PaymentLink: "https://app.anyway.sh/pay/PL_CARD",
		CryptoEnabled: true, CryptoFlexibleAmount: true, CryptoProvider: "CRYPTO",
		CryptoPaymentLinkID: "PL_CRYPTO", CryptoPaymentLink: "https://app.anyway.sh/pay/PL_CRYPTO",
	})
	require.ErrorContains(t, err, "provider mismatch")
}

func TestVerifyAnywayWebhookSignatureAndTimestamp(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/webhooks/signing-key", r.URL.Path)
		writeAnywayTestJSON(t, w, map[string]any{"keys": []map[string]string{{
			"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA",
			"x": base64.RawURLEncoding.EncodeToString(publicKey),
		}}})
	})

	now := time.Unix(1_787_000_000, 0)
	body := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_FIXTURE"}}}`)
	timestamp := strconv.FormatInt(now.Unix(), 10)
	signed := append([]byte("evt_fixture."+timestamp+"."), body...)
	headers := http.Header{}
	headers.Set("webhook-id", "evt_fixture")
	headers.Set("webhook-timestamp", timestamp)
	headers.Set("webhook-signature", "v1a,"+base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, signed)))
	require.NoError(t, VerifyAnywayWebhook(headers, body, now))

	headers.Set("webhook-signature", "v1a,"+base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)))
	require.ErrorContains(t, VerifyAnywayWebhook(headers, body, now), "invalid Anyway webhook signature")
	headers.Set("webhook-timestamp", strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10))
	require.ErrorContains(t, VerifyAnywayWebhook(headers, body, now), "stale Anyway webhook timestamp")
}

func TestGetAnywayOrderUsesMerchantAPIKey(t *testing.T) {
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/orders/ORD_FIXTURE", r.URL.Path)
		require.Equal(t, "ak_fixture=", r.Header.Get("X-API-Key"))
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{
			"orderId": "ORD_FIXTURE", "status": "PAID", "merchantReference": "global_fixture",
			"amountCents": 1000, "currency": "usd", "productId": "PRD_FIXTURE", "paymentLinkId": "PL_FIXTURE",
		}})
	})
	current := setting.GetGlobalAnywayConfiguration()
	current.MerchantAPIKey = "ak_other"
	setting.ApplyGlobalAnywayConfiguration(current)
	requestConfig := current
	requestConfig.MerchantAPIKey = "ak_fixture="
	order, err := GetAnywayOrderWithConfiguration("ORD_FIXTURE", requestConfig)
	require.NoError(t, err)
	require.Equal(t, int64(1000), order.AmountCents)
	require.Equal(t, "global_fixture", order.MerchantReference)
}

func writeAnywayTestJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	body, err := common.Marshal(value)
	require.NoError(t, err)
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(body)
	require.NoError(t, err)
}

func TestAnywayCheckoutURLCarriesOnlyCorrelationFacts(t *testing.T) {
	checkoutURL, err := AnywayCheckoutURL("https://app.anyway.sh/pay/PL_FIXTURE", "global_fixture", 42, "g2m", "")
	require.NoError(t, err)
	require.Contains(t, checkoutURL, "merchant_reference=global_fixture")
	require.Contains(t, checkoutURL, "user_id=42")
	require.Contains(t, checkoutURL, "source=g2m")
	require.NotContains(t, checkoutURL, "amount")
}

func TestAnywayCheckoutURLCarriesIntendedAmountAsMetadata(t *testing.T) {
	checkoutURL, err := AnywayCheckoutURL("https://app.anyway.sh/pay/PL_FIXTURE", "global_fixture", 42, "g2m", "25.00")
	require.NoError(t, err)
	require.Contains(t, checkoutURL, "intended_amount=25.00")
	require.Contains(t, checkoutURL, "merchant_reference=global_fixture")
}

func TestAnywayCheckoutURLAcceptsCurrentHostedCheckoutShape(t *testing.T) {
	checkoutURL, err := AnywayCheckoutURL("https://checkout.anyway.sh/b/flexible-link", "global_fixture", 42, "g2m", "")
	require.NoError(t, err)
	require.Contains(t, checkoutURL, "merchant_reference=global_fixture")
	require.Contains(t, checkoutURL, "user_id=42")

	_, err = AnywayCheckoutURL("https://checkout.anyway.sh.evil.example/b/flexible-link", "global_fixture", 42, "g2m", "")
	require.Error(t, err)
}

func TestAnywayReadinessRequiresAnEnabledMethod(t *testing.T) {
	base := setting.GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, MerchantAPIKey: "key", ProductID: "PRD",
		PaymentLinkID: "PL_CARD", PaymentLink: "https://app.anyway.sh/pay/PL_CARD",
	}
	require.True(t, IsGlobalAnywayConfigurationReady(base))

	cryptoOnly := base
	cryptoOnly.CardEnabled = false
	cryptoOnly.PaymentLinkID = ""
	cryptoOnly.PaymentLink = ""
	require.False(t, IsGlobalAnywayConfigurationReady(cryptoOnly), "no method enabled")

	cryptoOnly.CryptoEnabled = true
	cryptoOnly.CryptoProvider = "CRYPTO"
	cryptoOnly.CryptoPaymentLinkID = "PL_CRYPTO"
	cryptoOnly.CryptoPaymentLink = "https://app.anyway.sh/pay/PL_CRYPTO"
	require.True(t, IsGlobalAnywayConfigurationReady(cryptoOnly), "crypto-only without card facts")

	cardOff := base
	cardOff.CardEnabled = false
	require.False(t, IsGlobalAnywayConfigurationReady(cardOff), "card off and crypto off")
}
