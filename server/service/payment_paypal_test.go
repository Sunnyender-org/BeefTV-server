package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stretchr/testify/require"
)

func withPayPalTestServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	previousBaseURL := paypalBaseURLOverride
	previousClient := paypalHTTPClient
	previousClientID := setting.PayPalClientID
	previousClientSecret := setting.PayPalClientSecret
	previousWebhookID := setting.PayPalWebhookID
	previousGlobalEnabled := setting.GlobalPayPalEnabled
	previousGlobalClientID := setting.GlobalPayPalClientID
	previousGlobalClientSecret := setting.GlobalPayPalClientSecret
	previousGlobalWebhookID := setting.GlobalPayPalWebhookID
	previousGlobalSandbox := setting.GlobalPayPalSandbox
	paypalBaseURLOverride = server.URL
	paypalHTTPClient = server.Client()
	setting.PayPalClientID = "client-id"
	setting.PayPalClientSecret = "client-secret"
	setting.PayPalWebhookID = "webhook-id"
	setting.GlobalPayPalEnabled = true
	setting.GlobalPayPalClientID = "global-client-id"
	setting.GlobalPayPalClientSecret = "global-client-secret"
	setting.GlobalPayPalWebhookID = "global-webhook-id"
	setting.GlobalPayPalSandbox = true
	t.Cleanup(func() {
		server.Close()
		paypalBaseURLOverride = previousBaseURL
		paypalHTTPClient = previousClient
		setting.PayPalClientID = previousClientID
		setting.PayPalClientSecret = previousClientSecret
		setting.PayPalWebhookID = previousWebhookID
		setting.GlobalPayPalEnabled = previousGlobalEnabled
		setting.GlobalPayPalClientID = previousGlobalClientID
		setting.GlobalPayPalClientSecret = previousGlobalClientSecret
		setting.GlobalPayPalWebhookID = previousGlobalWebhookID
		setting.GlobalPayPalSandbox = previousGlobalSandbox
	})
}

func TestCreateGlobalPayPalOrderUsesIsolatedCredentials(t *testing.T) {
	withPayPalTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth2/token":
			clientID, secret, ok := r.BasicAuth()
			require.True(t, ok)
			require.Equal(t, "global-client-id", clientID)
			require.Equal(t, "global-client-secret", secret)
			writePayPalJSON(t, w, map[string]any{"access_token": "global-access-token"})
		case "/v2/checkout/orders":
			require.Equal(t, "Bearer global-access-token", r.Header.Get("Authorization"))
			writePayPalJSON(t, w, map[string]any{"id": "GLOBAL-ORDER-1"})
		default:
			http.NotFound(w, r)
		}
	})

	order, err := CreateGlobalPayPalOrder("global_ref_123", "20.00", "credit", "https://global.example/return", "https://global.example/cancel")
	require.NoError(t, err)
	require.Equal(t, "GLOBAL-ORDER-1", order.ID)
}

func TestGlobalPayPalConfigUsesConfiguredEnvironment(t *testing.T) {
	previous := setting.GlobalPayPalSandbox
	t.Cleanup(func() { setting.GlobalPayPalSandbox = previous })

	setting.GlobalPayPalSandbox = false
	require.False(t, globalPayPalConfig().Sandbox)
	require.Equal(t, "https://api-m.paypal.com", paypalBaseURL(globalPayPalConfig()))

	setting.GlobalPayPalSandbox = true
	require.True(t, globalPayPalConfig().Sandbox)
	require.Equal(t, "https://api-m.sandbox.paypal.com", paypalBaseURL(globalPayPalConfig()))
}

func writePayPalJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	payload, err := common.Marshal(value)
	require.NoError(t, err)
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(payload)
	require.NoError(t, err)
}

func TestCreatePayPalOrderUsesOAuthAndServerSideOrderContract(t *testing.T) {
	withPayPalTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/oauth2/token":
			clientID, secret, ok := r.BasicAuth()
			require.True(t, ok)
			require.Equal(t, "client-id", clientID)
			require.Equal(t, "client-secret", secret)
			writePayPalJSON(t, w, map[string]any{"access_token": "access-token"})
		case "/v2/checkout/orders":
			require.Equal(t, "Bearer access-token", r.Header.Get("Authorization"))
			require.Equal(t, "paypal_ref_123", r.Header.Get("PayPal-Request-Id"))
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var request map[string]any
			require.NoError(t, common.Unmarshal(body, &request))
			require.Equal(t, "CAPTURE", request["intent"])
			units := request["purchase_units"].([]any)
			unit := units[0].(map[string]any)
			require.Equal(t, "paypal_ref_123", unit["custom_id"])
			require.Equal(t, "paypal_ref_123", unit["invoice_id"])
			amount := unit["amount"].(map[string]any)
			require.Equal(t, "USD", amount["currency_code"])
			require.Equal(t, "12.34", amount["value"])
			writePayPalJSON(t, w, map[string]any{
				"id": "ORDER-1", "status": "PAYER_ACTION_REQUIRED",
				"links": []map[string]string{{"rel": "payer-action", "href": "https://paypal.test/approve"}},
			})
		default:
			http.NotFound(w, r)
		}
	})

	order, err := CreatePayPalOrder("paypal_ref_123", "12.34", "top-up", "https://example.com/return", "https://example.com/cancel")
	require.NoError(t, err)
	require.Equal(t, "ORDER-1", order.ID)
	require.Equal(t, "https://paypal.test/approve", PayPalApprovalURL(order))
}

func TestVerifyPayPalWebhookPostsOriginalEvent(t *testing.T) {
	raw := []byte(`{"id":"WH-1","event_type":"PAYMENT.CAPTURE.COMPLETED"}`)
	withPayPalTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/oauth2/token" {
			writePayPalJSON(t, w, map[string]any{"access_token": "access-token"})
			return
		}
		require.Equal(t, "/v1/notifications/verify-webhook-signature", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.True(t, strings.Contains(string(body), `"webhook_id":"webhook-id"`))
		require.True(t, strings.Contains(string(body), string(raw)))
		writePayPalJSON(t, w, map[string]any{"verification_status": "SUCCESS"})
	})
	header := http.Header{}
	header.Set("PayPal-Transmission-Id", "transmission-id")
	header.Set("PayPal-Transmission-Time", "2026-08-12T00:00:00Z")
	header.Set("PayPal-Cert-Url", "https://api.paypal.com/cert.pem")
	header.Set("PayPal-Auth-Algo", "SHA256withRSA")
	header.Set("PayPal-Transmission-Sig", "signature")
	require.NoError(t, VerifyPayPalWebhook(header, raw))
}
