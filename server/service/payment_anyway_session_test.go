package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stretchr/testify/require"
)

func TestAnywaySessionUsesStableIdempotencyAndFixedBeefTVReturn(t *testing.T) {
	calls := 0
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "ak_fixture=", r.Header.Get("X-API-Key"))
		if r.Method == http.MethodPost {
			calls++
			require.Equal(t, "/v1/checkout-sessions", r.URL.Path)
			require.Equal(t, "enterprise_fixture", r.Header.Get("Idempotency-Key"))
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			require.Equal(t, "STRIPE", body["provider"])
			require.Equal(t, "enterprise_fixture", body["merchantReference"])
			require.Equal(t, "https://beeftv.app/console/topup?payment=success", body["successUrl"])
			require.Equal(t, "https://beeftv.app/console/topup", body["cancelUrl"])
			pricing := body["pricingData"].(map[string]any)
			require.Equal(t, "PRD_FIXTURE", pricing["productId"])
			require.EqualValues(t, 1000, pricing["amount"])
			require.Equal(t, "USD", pricing["currency"])
			require.Equal(t, "ONE_TIME", pricing["pricingType"])
		} else {
			require.Equal(t, "/v1/checkout-sessions/CS_FIXTURE", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{"id": "CS_FIXTURE", "status": "CREATED", "url": "https://app.anyway.sh/checkout/CS_FIXTURE", "amount": 1000, "currency": "USD", "provider": "STRIPE", "merchantReference": "enterprise_fixture", "product": map[string]string{"productId": "PRD_FIXTURE"}}})
	})
	input := AnywayCheckoutSessionInput{ProductID: "PRD_FIXTURE", AmountMinor: 1000, TradeNo: "enterprise_fixture", UserID: 42, SuccessURL: "https://beeftv.app/console/topup?payment=success", CancelURL: "https://beeftv.app/console/topup"}
	for i := 0; i < 2; i++ {
		session, err := CreateAnywayCheckoutSession(context.Background(), input, setting.GetGlobalAnywayConfiguration())
		require.NoError(t, err)
		require.Equal(t, "CS_FIXTURE", session.ID)
	}
	require.Equal(t, 2, calls)
	session, err := GetAnywayCheckoutSession(context.Background(), "CS_FIXTURE", setting.GetGlobalAnywayConfiguration())
	require.NoError(t, err)
	require.Equal(t, "PRD_FIXTURE", session.Product.ProductID)
}

func TestAnywaySessionRejectsUntrustedCheckoutURLAndHTTPFailure(t *testing.T) {
	status := http.StatusOK
	withAnywayTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		writeAnywayTestJSON(t, w, map[string]any{"success": true, "data": map[string]any{"id": "CS_FIXTURE", "url": "https://evil.example/checkout"}})
	})
	_, err := GetAnywayCheckoutSession(context.Background(), "CS_FIXTURE", setting.GetGlobalAnywayConfiguration())
	require.ErrorContains(t, err, "URL")
	status = http.StatusServiceUnavailable
	_, err = GetAnywayCheckoutSession(context.Background(), "CS_FIXTURE", setting.GetGlobalAnywayConfiguration())
	require.ErrorContains(t, err, "503")
}

func TestEnterpriseCardReceiptNamesBothCurrencies(t *testing.T) {
	subject, body := buildBeefTVCardTopUpEmail("reader@example.com", "10.00", "67.814", "enterprise_test", "67.81")
	assertMigratedEnterpriseEmail(t, subject, body)
	require.Contains(t, body, "USD 10.00")
	require.Contains(t, body, "¥67.814")
	require.NotContains(t, body, "¥10.00")
}
