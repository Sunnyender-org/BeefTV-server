package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
)

type globalPaymentProduct struct {
	ID                  string
	AmountMinor         int64
	Currency            string
	Quota               int64
	AnywayProductID     string
	AnywayPaymentLinkID string
	AnywayPaymentLink   string
	PaymentMethod       string
	FlexibleAmount      bool
}

func knownNewGlobalCheckoutProduct(productID string) bool {
	switch strings.TrimSpace(productID) {
	case "global-credit", "global-credit-10", model.GlobalFlexibleCreditProductID:
		return true
	default:
		return false
	}
}

type globalCheckoutRequest struct {
	Provider      string `json:"provider"`
	ProductID     string `json:"product_id"`
	PaymentMethod string `json:"payment_method"`
	// CreditAmount is the wallet credit the buyer wants. New UI sends only this.
	CreditAmount json.Number `json:"credit_amount"`
	// IntendedAmount remains PAY correlation for legacy clients. Do not treat
	// it as credit. The hosted checkout page still owns the confirmed amount.
	IntendedAmount json.Number `json:"intended_amount"`
}

func jsonNumberPresent(value json.Number) bool {
	return strings.TrimSpace(value.String()) != ""
}

func parseCheckoutUSDMinor(value json.Number) (int64, error) {
	return model.USDStringToMinor(strings.TrimSpace(value.String()))
}

func checkoutCreditRangeMessage() string {
	minLabel := model.FormatUSDMinor(int64(setting.AnywayMinCreditUSD) * 100)
	maxLabel := model.FormatUSDMinor(int64(setting.AnywayMaxCreditUSD) * 100)
	return "Credit must be between $" + minLabel + " and $" + maxLabel
}

func flexibleGlobalCreditProduct(config setting.GlobalAnywayConfiguration, link setting.AnywayPaymentLinkConfiguration) globalPaymentProduct {
	return globalPaymentProduct{
		ID: model.GlobalFlexibleCreditProductID, Currency: "USD",
		AnywayProductID: config.ProductID, AnywayPaymentLinkID: link.PaymentLinkID,
		AnywayPaymentLink: link.PaymentLink, PaymentMethod: link.Method, FlexibleAmount: true,
	}
}

func CreateGlobalPaymentCheckout(c *gin.Context) {
	config := setting.GetGlobalAnywayConfiguration()
	site := middleware.GetSiteContext(c)
	if site.Market != "global" {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "global checkout requires the global site"})
		return
	}
	var req globalCheckoutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid checkout request"})
		return
	}
	req.Provider = strings.ToLower(strings.TrimSpace(req.Provider))
	if req.Provider == "" {
		req.Provider = "anyway"
	}
	if req.Provider != "anyway" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unsupported payment provider"})
		return
	}
	if !service.IsGlobalAnywayConfigurationReady(config) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Anyway checkout is not configured"})
		return
	}
	req.PaymentMethod = strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	if req.PaymentMethod == "" {
		req.PaymentMethod = setting.AnywayPaymentMethodCard
	}
	if !knownNewGlobalCheckoutProduct(req.ProductID) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unknown global product"})
		return
	}
	link, ok := config.PaymentLinkForMethod(req.PaymentMethod)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unknown global product"})
		return
	}
	if !link.FlexibleAmount {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "This payment method is not available"})
		return
	}
	product := flexibleGlobalCreditProduct(config, link)
	hasCredit := jsonNumberPresent(req.CreditAmount)
	hasPay := jsonNumberPresent(req.IntendedAmount)
	if hasCredit && hasPay {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Send credit_amount or intended_amount, not both"})
		return
	}
	if !hasCredit && !hasPay {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Credit amount is required"})
		return
	}
	minCreditMinor := int64(setting.AnywayMinCreditUSD) * 100
	maxCreditMinor := int64(setting.AnywayMaxCreditUSD) * 100
	userID := c.GetInt("id")
	var desiredCreditMinor int64
	var quotePayMinor int64
	if hasCredit {
		creditMinor, parseErr := parseCheckoutUSDMinor(req.CreditAmount)
		if parseErr != nil || creditMinor < minCreditMinor || creditMinor > maxCreditMinor {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": checkoutCreditRangeMessage()})
			return
		}
		desiredCreditMinor = creditMinor
	} else {
		payMinor, parseErr := parseCheckoutUSDMinor(req.IntendedAmount)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": checkoutCreditRangeMessage()})
			return
		}
		rateBps, rateErr := model.RechargePayRateBpsForUser(userID)
		if rateErr != nil {
			common.ApiError(c, rateErr)
			return
		}
		impliedCredit, creditErr := model.CreditMinorFromPaidMinor(payMinor, rateBps)
		if creditErr != nil || impliedCredit < minCreditMinor || impliedCredit > maxCreditMinor {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": checkoutCreditRangeMessage()})
			return
		}
		desiredCreditMinor = impliedCredit
		quotePayMinor = payMinor
	}
	transaction, topUp, err := model.CreateGlobalPaymentOrder(model.GlobalPaymentOrder{
		UserID: userID, Provider: req.Provider, PaymentMethod: product.PaymentMethod,
		ProductID: product.ID, PaymentAmountMinor: 0, PaymentCurrency: product.Currency, QuotaGranted: 0,
		Source:    firstNonEmptyCookieOrQuery(c, "utm_source", "beefapi_source"),
		Medium:    firstNonEmptyCookieOrQuery(c, "utm_medium", "beefapi_medium"),
		Campaign:  firstNonEmptyCookieOrQuery(c, "utm_campaign", "beefapi_campaign"),
		ClickID:   businessFirstNonEmpty(strings.TrimSpace(c.Query("click_id")), strings.TrimSpace(c.Query("utm_content"))),
		EntryHost: site.EntryHost,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if hasCredit {
		payMinor, payErr := model.PayMinorFromCreditMinor(desiredCreditMinor, transaction.RechargePayRateBps)
		if payErr != nil {
			common.ApiError(c, payErr)
			return
		}
		quotePayMinor = payMinor
	}
	intendedAmount := paymentAmountValue(quotePayMinor)
	checkoutURL, err := service.AnywayCheckoutURL(product.AnywayPaymentLink, topUp.TradeNo, userID, transaction.Source, intendedAmount)
	if err != nil {
		_, _ = model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{
			EventID: "create_invalid_" + topUp.TradeNo, EventType: "checkout.link.invalid",
			ReferenceID: topUp.TradeNo, PayloadDigest: common.Sha256([]byte(err.Error())),
		})
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "Anyway checkout failed"})
		return
	}
	creditQuota, quotaErr := model.QuotaGrantedFromPaidMinor(quotePayMinor, transaction.RechargePayRateBps)
	if quotaErr != nil {
		common.ApiError(c, quotaErr)
		return
	}
	creditMinor, creditErr := model.CreditMinorFromPaidMinor(quotePayMinor, transaction.RechargePayRateBps)
	if creditErr != nil {
		common.ApiError(c, creditErr)
		return
	}
	recordSuccessfulAnalyticsOperation(c, model.AnalyticsEventCheckoutCreated, topUp.TradeNo, "/console/topup")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"checkout_url":   checkoutURL,
			"provider":       req.Provider,
			"payment_method": product.PaymentMethod,
			"transaction_id": transaction.Id,
			"amount": gin.H{
				"currency": product.Currency, "minor": int64(0),
				"formatted": "$" + intendedAmount, "flexible": true,
				"intended": intendedAmount,
			},
			"credit": gin.H{"quota": creditQuota, "usd_value": paymentAmountValue(creditMinor), "flexible": true},
		},
	})
}

func paymentAmountValue(amountMinor int64) string {
	return model.FormatUSDMinor(amountMinor)
}

type anywayWebhookEvent struct {
	Type string `json:"type"`
	Data struct {
		Order struct {
			OrderID           string `json:"orderId"`
			MerchantReference string `json:"merchantReference"`
			Status            string `json:"status"`
			AmountCents       int64  `json:"amountCents"`
			Currency          string `json:"currency"`
			Product           struct {
				ID string `json:"id"`
			} `json:"product"`
			PaymentLinkID string `json:"paymentLinkId"`
		} `json:"order"`
	} `json:"data"`
}

var getAnywayOrder = service.GetAnywayOrderWithConfiguration
var verifyAnywayWebhook = service.VerifyAnywayWebhook
var sendTopUpReceiptForOrder = service.SendTopUpReceiptForOrder

func queueGlobalTopUpReceipt(credited bool, tradeNo string) {
	if !credited {
		return
	}
	tradeNo = strings.TrimSpace(tradeNo)
	if tradeNo == "" {
		return
	}
	topUp := model.GetTopUpByTradeNo(tradeNo)
	if topUp == nil || topUp.UserId <= 0 {
		return
	}
	sendTopUpReceiptForOrder(topUp.UserId, topUp.Money, topUp.Amount, topUp.TradeNo)
}

func AnywayWebhook(c *gin.Context) {
	// 未启用时直接 503：验签会去拉取 Anyway 的远程签名公钥，
	// 不能让未认证请求驱动这次外呼并消耗验签预算。
	if !isAnywayWebhookEnabled() {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	config := setting.GetGlobalAnywayConfiguration()
	payload, ok := readAnonymousWebhookBody(c)
	if !ok {
		return
	}
	if err := verifyAnywayWebhook(c.Request.Header, payload, time.Now()); err != nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	var event anywayWebhookEvent
	if err := common.Unmarshal(payload, &event); err != nil || strings.TrimSpace(event.Type) == "" {
		c.Status(http.StatusBadRequest)
		return
	}
	webhookID := strings.TrimSpace(c.GetHeader("webhook-id"))
	order := event.Data.Order
	switch event.Type {
	case "order.pending":
		c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true})
		return
	case "order.failed":
		if isAnywayMembershipTradeNo(order.MerchantReference) {
			if webhookID != "" && common.IsWebhookEventProcessed("anyway:"+webhookID) {
				c.JSON(http.StatusOK, gin.H{"success": true, "replayed": true})
				return
			}
			if strings.TrimSpace(order.OrderID) == "" {
				c.Status(http.StatusBadRequest)
				return
			}
			authoritative, err := getAnywayOrder(order.OrderID, config)
			if err != nil {
				c.Status(http.StatusServiceUnavailable)
				return
			}
			stored, dbErr := model.FindBeefTVMembershipOrderByTradeNo(order.MerchantReference)
			if dbErr != nil {
				c.Status(http.StatusServiceUnavailable)
				return
			}
			if stored == nil {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "membership order not found"})
				return
			}
			if authoritative.OrderID != order.OrderID ||
				authoritative.MerchantReference != order.MerchantReference ||
				strings.TrimSpace(stored.ProviderCheckoutID) == "" ||
				authoritative.CheckoutSessionID != stored.ProviderCheckoutID ||
				!config.AcceptsSettlementProduct(authoritative.ProductID) ||
				!strings.EqualFold(authoritative.Status, "FAILED") {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Anyway failed membership order facts mismatch"})
				return
			}
			// Do not mark the membership order terminal failed on a single declined
			// card attempt: the hosted Checkout Session stays open for 1h so retries
			// within the same session must still be able to settle.
			if webhookID != "" {
				common.MarkWebhookEventProcessed("anyway:" + webhookID)
			}
			c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true})
			return
		}
		if strings.HasPrefix(order.MerchantReference, "enterprise_") {
			authoritative, err := getAnywayOrder(order.OrderID, config)
			if err != nil {
				c.Status(http.StatusServiceUnavailable)
				return
			}
			_, matches := anywayOrderPaymentMethod(authoritative, config)
			if !matches || authoritative.OrderID != order.OrderID || authoritative.MerchantReference != order.MerchantReference || !strings.EqualFold(authoritative.Status, "FAILED") {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Anyway failed order facts mismatch"})
				return
			}
		}
		replayed, applyErr := model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{
			EventID: webhookID, EventType: event.Type, ReferenceID: order.MerchantReference,
			ProviderOrderID: order.OrderID, PayloadDigest: common.Sha256(payload),
		})
		if applyErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": applyErr.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "replayed": replayed})
		return
	case "order.paid":
	default:
		c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true})
		return
	}
	if order.OrderID == "" {
		c.Status(http.StatusBadRequest)
		return
	}
	authoritative, err := getAnywayOrder(order.OrderID, config)
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if authoritative.OrderID != order.OrderID {
		c.Status(http.StatusBadRequest)
		return
	}
	if isAnywayMembershipTradeNo(authoritative.MerchantReference) {
		handleAnywayMembershipNotify(c, authoritative, config, webhookID)
		return
	}
	credited, replayed, err := applyVerifiedAnywayOrder(authoritative, config, webhookID, event.Type, common.Sha256(payload))
	if err != nil {
		if errors.Is(err, model.ErrDatabase) {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	queueGlobalTopUpReceipt(credited, authoritative.MerchantReference)
	if err := model.SetPaymentProviderOrderIDByReference("anyway", authoritative.MerchantReference, authoritative.OrderID); err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "replayed": replayed})
}

// Only the product and session frozen on the server order can select enterprise.
// Global payment-link orders cannot mint enterprise credit, and vice versa.
func anywayOrderPaymentMethod(order service.AnywayOrder, config setting.GlobalAnywayConfiguration) (string, bool) {
	if !strings.HasPrefix(order.MerchantReference, "enterprise_") {
		return config.PaymentMethodForLinkID(order.PaymentLinkID)
	}
	var payment model.PaymentTransaction
	err := model.DB.Where("provider = ? AND market = ? AND product_id = ? AND top_up_id IN (?)", "anyway", model.WalletMarketEnterprise, model.EnterpriseCardCreditProductID,
		model.DB.Model(&model.TopUp{}).Select("id").Where("trade_no = ? AND product_type = ?", order.MerchantReference, model.TopUpProductTypeEnterpriseCredit)).First(&payment).Error
	return setting.AnywayPaymentMethodCard, err == nil && payment.ProviderCheckoutID != "" && payment.ProviderCheckoutID == order.CheckoutSessionID && payment.ProviderProductID == order.ProductID
}

// Shared by the signed webhook and the owner-scoped server reconciliation.
func applyVerifiedAnywayOrder(authoritative service.AnywayOrder, config setting.GlobalAnywayConfiguration, eventID, eventType, digest string) (bool, bool, error) {
	paymentMethod, knownLink := anywayOrderPaymentMethod(authoritative, config)
	if !strings.EqualFold(authoritative.Status, "PAID") ||
		(!strings.HasPrefix(authoritative.MerchantReference, "enterprise_") && !config.AcceptsSettlementProduct(authoritative.ProductID)) || !knownLink {
		return false, false, errors.New("Anyway order facts mismatch")
	}
	if paymentMethod == setting.AnywayPaymentMethodCrypto &&
		(strings.TrimSpace(authoritative.Chain) == "" ||
			strings.TrimSpace(authoritative.FromAddress) == "" ||
			strings.TrimSpace(authoritative.TransactionHash) == "") {
		return false, false, errors.New("Anyway crypto order facts incomplete")
	}
	if strings.HasPrefix(authoritative.MerchantReference, "enterprise_") && (authoritative.Refunded || authoritative.AmountRefunded > 0 || authoritative.Disputed) {
		return false, false, errors.New("Anyway order requires refund or dispute reconciliation")
	}
	return model.ApplyAnywayPaymentEvent(model.AnywayPaymentEventInput{
		EventID: eventID, EventType: eventType, ReferenceID: authoritative.MerchantReference,
		ProviderOrderID: authoritative.OrderID, ProviderPaymentID: authoritative.OrderID,
		AmountMinor: authoritative.AmountCents, Currency: service.AnywayWalletCurrency(paymentMethod, authoritative.Currency),
		PaymentMethod: paymentMethod, PaymentNetwork: authoritative.Chain,
		PayerAddress: authoritative.FromAddress, ProviderTxHash: authoritative.TransactionHash,
		FXStatus: "settlement_pending", PayloadDigest: digest,
	})
}

func GlobalStripeWebhook(c *gin.Context) {
	if setting.StripeWebhookSecret == "" {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	payload, ok := readAnonymousWebhookBody(c)
	if !ok {
		return
	}
	event, err := webhook.ConstructEventWithOptions(payload, c.GetHeader("Stripe-Signature"), setting.StripeWebhookSecret, webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	if event.Type != stripe.EventTypeCheckoutSessionCompleted && event.Type != stripe.EventTypeCheckoutSessionExpired &&
		event.Type != stripe.EventTypeChargeRefunded && event.Type != stripe.EventTypeChargeDisputeCreated {
		c.Status(http.StatusOK)
		return
	}
	if event.Type == stripe.EventTypeChargeRefunded {
		var charge stripe.Charge
		if err := common.Unmarshal(event.Data.Raw, &charge); err != nil || charge.PaymentIntent == nil {
			c.Status(http.StatusBadRequest)
			return
		}
		replayed, err := model.ApplyStripeRefundEvent(model.StripeRefundEventInput{
			EventID: event.ID, EventType: string(event.Type), ProviderPaymentID: charge.PaymentIntent.ID,
			RefundAmountMinor: charge.AmountRefunded, Currency: string(charge.Currency), PayloadDigest: common.Sha256(payload),
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "replayed": replayed})
		return
	}
	if event.Type == stripe.EventTypeChargeDisputeCreated {
		var dispute stripe.Dispute
		if err := common.Unmarshal(event.Data.Raw, &dispute); err != nil || dispute.PaymentIntent == nil {
			c.Status(http.StatusBadRequest)
			return
		}
		replayed, err := model.ApplyStripeDisputeEvent(model.StripeRefundEventInput{
			EventID: event.ID, EventType: string(event.Type), ProviderPaymentID: dispute.PaymentIntent.ID,
			PayloadDigest: common.Sha256(payload),
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "replayed": replayed})
		return
	}
	var checkout stripe.CheckoutSession
	if err := common.Unmarshal(event.Data.Raw, &checkout); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	if event.Type == stripe.EventTypeCheckoutSessionExpired {
		replayed, err := model.ApplyStripePaymentFailureEvent(model.StripePaymentEventInput{
			EventID: event.ID, EventType: string(event.Type), ReferenceID: checkout.ClientReferenceID,
			ProviderOrderID: checkout.ID, PayloadDigest: common.Sha256(payload),
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "replayed": replayed})
		return
	}
	if checkout.Status != stripe.CheckoutSessionStatusComplete || checkout.PaymentStatus != stripe.CheckoutSessionPaymentStatusPaid {
		c.Status(http.StatusBadRequest)
		return
	}
	providerPaymentID := ""
	if checkout.PaymentIntent != nil {
		providerPaymentID = checkout.PaymentIntent.ID
	}
	credited, replayed, err := model.ApplyStripePaymentEvent(model.StripePaymentEventInput{
		EventID: event.ID, EventType: string(event.Type), ReferenceID: checkout.ClientReferenceID,
		ProviderOrderID: checkout.ID, ProviderPaymentID: providerPaymentID, AmountMinor: checkout.AmountTotal,
		Currency: string(checkout.Currency), PayloadDigest: common.Sha256(payload),
	})
	if err != nil {
		if errors.Is(err, model.ErrDatabase) {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	queueGlobalTopUpReceipt(credited, checkout.ClientReferenceID)
	c.JSON(http.StatusOK, gin.H{"success": true, "replayed": replayed})
}

func GetG2MStrongAttributionPreview(c *gin.Context) {
	preview, err := model.GetG2MStrongAttributionPreview()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": preview})
}

func firstNonEmptyCookieOrQuery(c *gin.Context, queryKey string, cookieKey string) string {
	cookie, _ := c.Cookie(cookieKey)
	return businessFirstNonEmpty(strings.TrimSpace(c.Query(queryKey)), strings.TrimSpace(cookie))
}
