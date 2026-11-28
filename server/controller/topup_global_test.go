package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestApplyGlobalTopUpBoundaryExposesOnlyConfiguredPayPal(t *testing.T) {
	previousEnabled := setting.GlobalPayPalEnabled
	previousClientID := setting.GlobalPayPalClientID
	previousClientSecret := setting.GlobalPayPalClientSecret
	previousWebhookID := setting.GlobalPayPalWebhookID
	previousSandbox := setting.GlobalPayPalSandbox
	t.Cleanup(func() {
		setting.GlobalPayPalEnabled = previousEnabled
		setting.GlobalPayPalClientID = previousClientID
		setting.GlobalPayPalClientSecret = previousClientSecret
		setting.GlobalPayPalWebhookID = previousWebhookID
		setting.GlobalPayPalSandbox = previousSandbox
	})

	setting.GlobalPayPalEnabled = true
	setting.GlobalPayPalClientID = "paypal-client-fixture"
	setting.GlobalPayPalClientSecret = "paypal-secret-fixture"
	setting.GlobalPayPalWebhookID = "paypal-webhook-fixture"
	setting.GlobalPayPalSandbox = false
	data := gin.H{
		"enable_online_topup": true,
		"enable_infini_topup": true,
		"enable_paypal_topup": true,
		"pay_methods":         []map[string]string{{"type": "alipay"}},
	}

	applyGlobalTopUpBoundary(data)

	require.Equal(t, false, data["enable_online_topup"])
	require.Equal(t, false, data["enable_infini_topup"])
	require.Equal(t, true, data["enable_paypal_topup"])
	require.Equal(t, false, data["paypal_sandbox"])
	require.Equal(t, false, data["enable_stripe_topup"])
	require.Equal(t, []map[string]string{{"name": "PayPal", "type": "paypal", "min_topup": "20"}}, data["pay_methods"])
}

func TestApplyGlobalTopUpBoundaryDoesNotReuseDomesticLivePayPal(t *testing.T) {
	previousDomesticEnabled := setting.PayPalEnabled
	previousDomesticSandbox := setting.PayPalSandbox
	previousDomesticClientID := setting.PayPalClientID
	previousDomesticClientSecret := setting.PayPalClientSecret
	previousDomesticWebhookID := setting.PayPalWebhookID
	previousGlobalEnabled := setting.GlobalPayPalEnabled
	previousGlobalClientID := setting.GlobalPayPalClientID
	previousGlobalClientSecret := setting.GlobalPayPalClientSecret
	previousGlobalWebhookID := setting.GlobalPayPalWebhookID
	t.Cleanup(func() {
		setting.PayPalEnabled = previousDomesticEnabled
		setting.PayPalSandbox = previousDomesticSandbox
		setting.PayPalClientID = previousDomesticClientID
		setting.PayPalClientSecret = previousDomesticClientSecret
		setting.PayPalWebhookID = previousDomesticWebhookID
		setting.GlobalPayPalEnabled = previousGlobalEnabled
		setting.GlobalPayPalClientID = previousGlobalClientID
		setting.GlobalPayPalClientSecret = previousGlobalClientSecret
		setting.GlobalPayPalWebhookID = previousGlobalWebhookID
	})

	setting.PayPalEnabled = true
	setting.PayPalSandbox = false
	setting.PayPalClientID = "domestic-live-client"
	setting.PayPalClientSecret = "domestic-live-secret"
	setting.PayPalWebhookID = "domestic-live-webhook"
	setting.GlobalPayPalEnabled = false
	setting.GlobalPayPalClientID = ""
	setting.GlobalPayPalClientSecret = ""
	setting.GlobalPayPalWebhookID = ""
	data := gin.H{"enable_paypal_topup": true}

	applyGlobalTopUpBoundary(data)

	require.Equal(t, false, data["enable_paypal_topup"])
	require.Empty(t, data["pay_methods"])
}

func TestGlobalHostRejectsLegacyClientAmountStripeCheckout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/api/user/stripe/pay", bytes.NewBufferString(`{"amount":20,"payment_method":"stripe"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Host = "global.beefapi.com"
	context.Request = request

	RequestStripePay(context)

	require.Equal(t, http.StatusForbidden, recorder.Code)
	require.Contains(t, recorder.Body.String(), "server-priced global checkout")
}
