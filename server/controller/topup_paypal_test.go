package controller

import (
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPayPalReturnURLTrustsHostInsteadOfSiteQuery(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.com"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	domestic := &gin.Context{Request: httptest.NewRequest("GET", "https://beefapi.com/api/paypal/return?site=global", nil)}
	require.Equal(t, "https://beefapi.com/console/topup?pay=success&show_history=true", paypalTopupReturnURLForRequest(domestic, "success"))
	global := &gin.Context{Request: httptest.NewRequest("GET", "https://global.beefapi.com/api/paypal/return", nil)}
	require.Equal(t, "https://global.beefapi.com/console/topup?payment=success", paypalTopupReturnURLForRequest(global, "success"))
}

func TestPayPalAmountMatchesRequiresExactUSDCapture(t *testing.T) {
	require.True(t, paypalAmountMatches(12.34, service.PayPalAmount{CurrencyCode: "USD", Value: "12.34"}))
	require.False(t, paypalAmountMatches(12.34, service.PayPalAmount{CurrencyCode: "EUR", Value: "12.34"}))
	require.False(t, paypalAmountMatches(12.34, service.PayPalAmount{CurrencyCode: "USD", Value: "12.35"}))
	require.False(t, paypalAmountMatches(12.34, service.PayPalAmount{CurrencyCode: "USD", Value: "invalid"}))
}

func TestPayPalAmountMinorRequiresExactUSDCents(t *testing.T) {
	minor, err := paypalAmountMinor(service.PayPalAmount{CurrencyCode: "USD", Value: "20.00"})
	require.NoError(t, err)
	require.EqualValues(t, 2000, minor)
	_, err = paypalAmountMinor(service.PayPalAmount{CurrencyCode: "EUR", Value: "20.00"})
	require.Error(t, err)
	_, err = paypalAmountMinor(service.PayPalAmount{CurrencyCode: "USD", Value: "20.001"})
	require.Error(t, err)
}

func TestPayPalCaptureFinancialFactsRequireConsistentUSDBreakdown(t *testing.T) {
	capture := service.PayPalCapture{Amount: service.PayPalAmount{CurrencyCode: "USD", Value: "20.00"}}
	capture.SellerReceivableBreakdown = service.PayPalSellerReceivableBreakdown{
		GrossAmount: service.PayPalAmount{CurrencyCode: "USD", Value: "20.00"},
		PayPalFee:   service.PayPalAmount{CurrencyCode: "USD", Value: "0.88"},
		NetAmount:   service.PayPalAmount{CurrencyCode: "USD", Value: "19.12"},
	}
	fee, net, present, err := paypalCaptureFinancialFacts(capture)
	require.NoError(t, err)
	require.True(t, present)
	require.EqualValues(t, 88, fee)
	require.EqualValues(t, 1912, net)
	capture.SellerReceivableBreakdown.NetAmount.Value = "19.11"
	_, _, _, err = paypalCaptureFinancialFacts(capture)
	require.Error(t, err)
}

func TestPayPalDisputeCaptureIDSupportsOfficialShapes(t *testing.T) {
	var direct paypalWebhookEvent
	direct.Resource.DisputedTransactions = make([]paypalDisputedTransaction, 1)
	direct.Resource.DisputedTransactions[0].SellerTransactionID = "CAPTURE-DIRECT"
	require.Equal(t, "CAPTURE-DIRECT", paypalDisputeCaptureID(direct))

	var nested paypalWebhookEvent
	nested.Resource.DisputedTransactions = make([]paypalDisputedTransaction, 1)
	nested.Resource.DisputedTransactions[0].TransactionInfo.SellerTransactionID = "CAPTURE-NESTED"
	require.Equal(t, "CAPTURE-NESTED", paypalDisputeCaptureID(nested))
}

func TestGetPayPalSubscriptionMoneyConvertsCNYToUSD(t *testing.T) {
	previousRate := operation_setting.USDExchangeRate
	previousMultiplier := setting.PayPalUnitPrice
	operation_setting.USDExchangeRate = 7.2
	setting.PayPalUnitPrice = 1
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = previousRate
		setting.PayPalUnitPrice = previousMultiplier
	})

	require.Equal(t, 10.0, getPayPalSubscriptionMoney(72))
	setting.PayPalUnitPrice = 1.05
	require.Equal(t, 10.5, getPayPalSubscriptionMoney(72))
}

func TestNormalizePayPalMoneyUsesOneCanonicalHalfCentRounding(t *testing.T) {
	require.Equal(t, 0.29, normalizePayPalMoney(0.285))
	require.Equal(t, "0.29", strconv.FormatFloat(normalizePayPalMoney(0.285), 'f', 2, 64))
	require.Equal(t, 12.34, normalizePayPalMoney(12.344))
}

func TestCompleteGlobalPayPalOrderCreditsFactLayerExactlyOnce(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "paypal", ProductID: "global-credit-20",
		PaymentAmountMinor: 2000, PaymentCurrency: "USD", QuotaGranted: 10_000_000,
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, model.SetPaymentProviderOrderID(payment.Id, "PAYPAL-ORDER-CAPTURE"))
	unit := service.PayPalPurchaseUnit{CustomID: topUp.TradeNo, InvoiceID: topUp.TradeNo}
	unit.Payments.Captures = []service.PayPalCapture{{
		ID: "PAYPAL-CAPTURE-1", Status: "COMPLETED",
		Amount: service.PayPalAmount{CurrencyCode: "USD", Value: "20.00"},
		SellerReceivableBreakdown: service.PayPalSellerReceivableBreakdown{
			GrossAmount: service.PayPalAmount{CurrencyCode: "USD", Value: "20.00"},
			PayPalFee:   service.PayPalAmount{CurrencyCode: "USD", Value: "0.88"},
			NetAmount:   service.PayPalAmount{CurrencyCode: "USD", Value: "19.12"},
		},
	}}
	order := &service.PayPalOrder{
		ID: "PAYPAL-ORDER-CAPTURE", Status: "COMPLETED",
		PurchaseUnits: []service.PayPalPurchaseUnit{unit},
	}

	for attempt := 0; attempt < 2; attempt++ {
		isSubscription, referenceID, completeErr := completePayPalOrder(
			order, "PAYPAL-WEBHOOK-CAPTURE-1", "PAYMENT.CAPTURE.COMPLETED", "paypal-webhook-digest",
		)
		require.NoError(t, completeErr)
		require.False(t, isSubscription)
		require.Equal(t, topUp.TradeNo, referenceID)
	}
	var freshUser model.User
	require.NoError(t, model.DB.First(&freshUser, user.Id).Error)
	require.Zero(t, freshUser.Quota)
	globalQuota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketGlobal, true)
	require.NoError(t, err)
	require.Equal(t, 10_000_000, globalQuota)
	var freshPayment model.PaymentTransaction
	require.NoError(t, model.DB.First(&freshPayment, payment.Id).Error)
	require.Equal(t, model.PaymentStatusPaid, freshPayment.Status)
	require.Equal(t, "PAYPAL-CAPTURE-1", freshPayment.ProviderPaymentID)
	require.EqualValues(t, 88, freshPayment.FeeAmountMinor)
	require.EqualValues(t, 1912, freshPayment.SettlementAmountMinor)
	require.Equal(t, "USD", freshPayment.FeeCurrency)
	require.Equal(t, "USD", freshPayment.SettlementCurrency)
	require.Equal(t, "not_required", freshPayment.FXStatus)
	var eventCount int64
	require.NoError(t, model.DB.Model(&model.PaymentEvent{}).Where("provider = ?", "paypal").Count(&eventCount).Error)
	require.EqualValues(t, 1, eventCount)
}

func TestCompleteGlobalPayPalOrderRejectsWrongAmountWithoutCredit(t *testing.T) {
	user := setupGlobalPaymentControllerTest(t)
	payment, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: user.Id, Provider: "paypal", ProductID: "global-credit-20",
		PaymentAmountMinor: 2000, PaymentCurrency: "USD", QuotaGranted: 10_000_000,
		EntryHost: "global.beefapi.com",
	})
	require.NoError(t, err)
	require.NoError(t, model.SetPaymentProviderOrderID(payment.Id, "PAYPAL-ORDER-WRONG"))
	unit := service.PayPalPurchaseUnit{CustomID: topUp.TradeNo, InvoiceID: topUp.TradeNo}
	unit.Payments.Captures = []service.PayPalCapture{{
		ID: "PAYPAL-CAPTURE-WRONG", Status: "COMPLETED",
		Amount: service.PayPalAmount{CurrencyCode: "USD", Value: "19.99"},
	}}
	_, _, err = completePayPalOrder(
		&service.PayPalOrder{ID: "PAYPAL-ORDER-WRONG", Status: "COMPLETED", PurchaseUnits: []service.PayPalPurchaseUnit{unit}},
		"PAYPAL-WEBHOOK-WRONG", "PAYMENT.CAPTURE.COMPLETED", common.Sha256([]byte("wrong")),
	)
	require.Error(t, err)
	var freshUser model.User
	require.NoError(t, model.DB.First(&freshUser, user.Id).Error)
	require.Zero(t, freshUser.Quota)
}
