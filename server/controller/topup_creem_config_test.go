package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCreemPayRejectsMissingWebhookConfiguration(t *testing.T) {
	previousAPIKey := setting.CreemApiKey
	previousWebhookSecret := setting.CreemWebhookSecret
	previousProducts := setting.CreemProducts
	setting.CreemApiKey = "test-api-key"
	setting.CreemWebhookSecret = ""
	setting.CreemProducts = `[{"productId":"prod_1","name":"Test","price":1,"currency":"USD","quota":500000}]`
	t.Cleanup(func() {
		setting.CreemApiKey = previousAPIKey
		setting.CreemWebhookSecret = previousWebhookSecret
		setting.CreemProducts = previousProducts
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	creemAdaptor.RequestPay(ctx, &CreemPayRequest{ProductId: "prod_1", PaymentMethod: PaymentMethodCreem})
	require.Equal(t, 200, recorder.Code)
	require.Contains(t, recorder.Body.String(), "Creem 未启用或配置不完整")
}
