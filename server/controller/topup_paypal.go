package controller

import (
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/thanhpk/randstr"
)

const PaymentMethodPayPal = "paypal"

type PayPalPayRequest struct {
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
}

type SubscriptionPayPalPayRequest struct {
	PlanId                int    `json:"plan_id"`
	BillingCycle          string `json:"billing_cycle"`
	RenewalSubscriptionId int    `json:"renewal_subscription_id"`
}

type paypalDisputedTransaction struct {
	SellerTransactionID string `json:"seller_transaction_id"`
	TransactionInfo     struct {
		SellerTransactionID string `json:"seller_transaction_id"`
	} `json:"transaction_info"`
}

type paypalWebhookEvent struct {
	ID        string `json:"id"`
	EventType string `json:"event_type"`
	Resource  struct {
		ID                   string                      `json:"id"`
		Status               string                      `json:"status"`
		Amount               service.PayPalAmount        `json:"amount"`
		DisputeAmount        service.PayPalAmount        `json:"dispute_amount"`
		DisputedTransactions []paypalDisputedTransaction `json:"disputed_transactions"`
		SupplementaryData    struct {
			RelatedIDs struct {
				OrderID   string `json:"order_id"`
				CaptureID string `json:"capture_id"`
			} `json:"related_ids"`
		} `json:"supplementary_data"`
	} `json:"resource"`
}

func RequestPayPalAmount(c *gin.Context) {
	if !operation_setting.IsPaymentRolloutAllowed(c.GetInt("id")) {
		common.ApiErrorMsg(c, "该支付方式暂未对当前账号开放")
		return
	}
	var req PayPalPayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	if req.Amount < getPayPalMinTopup() {
		common.ApiErrorMsg(c, fmt.Sprintf("充值数量不能小于 %d", getPayPalMinTopup()))
		return
	}
	group, err := model.GetUserGroup(c.GetInt("id"), true)
	if err != nil {
		common.ApiErrorMsg(c, "获取用户分组失败")
		return
	}
	amount := getPayPalPayMoney(req.Amount, group)
	if amount < 0.01 {
		common.ApiErrorMsg(c, "充值金额过低")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": strconv.FormatFloat(amount, 'f', 2, 64)})
}

func RequestPayPalPay(c *gin.Context) {
	if !operation_setting.IsPaymentRolloutAllowed(c.GetInt("id")) {
		common.ApiErrorMsg(c, "该支付方式暂未对当前账号开放")
		return
	}
	if !service.IsPayPalConfigured() {
		common.ApiErrorMsg(c, "PayPal 未启用或配置不完整")
		return
	}
	if strings.TrimSpace(system_setting.ServerAddress) == "" {
		common.ApiErrorMsg(c, "请先配置服务器地址")
		return
	}
	var req PayPalPayRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.PaymentMethod != PaymentMethodPayPal {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	if req.Amount < getPayPalMinTopup() {
		common.ApiErrorMsg(c, fmt.Sprintf("充值数量不能小于 %d", getPayPalMinTopup()))
		return
	}
	if req.Amount > MaxSingleTopupAmount {
		common.ApiErrorMsg(c, fmt.Sprintf("单次充值不能超过 %d", MaxSingleTopupAmount))
		return
	}

	userID := c.GetInt("id")
	user, err := model.GetUserById(userID, false)
	if err != nil || user == nil {
		common.ApiErrorMsg(c, "用户不存在")
		return
	}
	group, err := model.GetUserGroup(userID, true)
	if err != nil {
		common.ApiErrorMsg(c, "获取用户分组失败")
		return
	}
	payMoney := getPayPalPayMoney(req.Amount, group)
	if payMoney < 0.01 {
		common.ApiErrorMsg(c, "充值金额过低")
		return
	}

	reference := fmt.Sprintf("new-api-paypal-ref-%d-%d-%s", userID, time.Now().UnixMilli(), randstr.String(4))
	referenceID := "paypal_ref_" + common.Sha256([]byte(reference))
	topUp := &model.TopUp{
		UserId:        userID,
		Amount:        normalizeTopupStorageAmount(req.Amount),
		Money:         payMoney,
		TradeNo:       referenceID,
		PaymentMethod: PaymentMethodPayPal,
		CreateTime:    time.Now().Unix(),
		Status:        common.TopUpStatusPending,
	}
	if err := topUp.Insert(); err != nil {
		common.ApiErrorMsg(c, "创建订单失败")
		return
	}

	baseURL := strings.TrimRight(system_setting.ServerAddress, "/")
	returnURL := baseURL + "/api/paypal/return"
	cancelURL := baseURL + "/console/topup?pay=pending"
	brand := "BeefAPI"
	if service.IsDedicatedBeefTVServer() || (c != nil && c.Request != nil && middleware.GetSiteContext(c).Brand == "beeftv") {
		brand = "BeefTV"
	}
	order, err := service.CreatePayPalOrder(
		referenceID,
		strconv.FormatFloat(payMoney, 'f', 2, 64),
		fmt.Sprintf("%s top-up %d", brand, req.Amount),
		returnURL,
		cancelURL,
	)
	if err != nil {
		log.Printf("create paypal order failed: trade_no=%s err=%v", referenceID, err)
		topUp.Status = common.TopUpStatusFailed
		_ = topUp.Update()
		common.ApiErrorMsg(c, "拉起 PayPal 支付失败")
		return
	}
	approvalURL := service.PayPalApprovalURL(order)
	if approvalURL == "" {
		topUp.Status = common.TopUpStatusFailed
		_ = topUp.Update()
		common.ApiErrorMsg(c, "PayPal 未返回支付链接")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data":    gin.H{"checkout_url": approvalURL, "order_id": order.ID, "trade_no": referenceID},
	})
}

func SubscriptionRequestPayPalPay(c *gin.Context) {
	userID := c.GetInt("id")
	if !operation_setting.IsPaymentRolloutAllowed(userID) {
		common.ApiErrorMsg(c, "该支付方式暂未对当前账号开放")
		return
	}
	if !service.IsPayPalConfigured() {
		common.ApiErrorMsg(c, "PayPal 未启用或配置不完整")
		return
	}
	if strings.TrimSpace(system_setting.ServerAddress) == "" {
		common.ApiErrorMsg(c, "请先配置服务器地址")
		return
	}

	var req SubscriptionPayPalPayRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanId <= 0 {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	plan, err := model.GetSubscriptionPlanById(req.PlanId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !plan.Enabled {
		common.ApiErrorMsg(c, "套餐未启用")
		return
	}
	quote, err := buildSubscriptionPurchaseQuote(userID, plan, req.BillingCycle, req.RenewalSubscriptionId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	payMoney := getPayPalSubscriptionMoney(quote.PriceAmount)
	if payMoney < 0.01 || payMoney > 1_000_000 {
		common.ApiErrorMsg(c, "套餐金额异常")
		return
	}

	reference := fmt.Sprintf("sub-paypal-ref-%d-%d-%s", userID, time.Now().UnixMilli(), randstr.String(4))
	referenceID := "sub_paypal_ref_" + common.Sha256([]byte(reference))
	order := &model.SubscriptionOrder{
		UserId:                userID,
		PlanId:                plan.Id,
		Money:                 payMoney,
		TradeNo:               referenceID,
		PaymentMethod:         PaymentMethodPayPal,
		CreateTime:            time.Now().Unix(),
		Status:                common.TopUpStatusPending,
		IsRenewal:             quote.IsRenewal,
		RenewalSubscriptionId: quote.RenewalSubscriptionId,
		RenewalBaseEndTime:    quote.RenewalBaseEndTime,
		AppliedDiscount:       quote.AppliedDiscount,
		BillingCycle:          quote.BillingCycle,
		DurationMultiplier:    quote.DurationMultiplier,
	}
	if err := order.Insert(); err != nil {
		common.ApiErrorMsg(c, "创建订单失败")
		return
	}

	baseURL := strings.TrimRight(system_setting.ServerAddress, "/")
	brand := "BeefAPI"
	if service.IsDedicatedBeefTVServer() || (c != nil && c.Request != nil && middleware.GetSiteContext(c).Brand == "beeftv") {
		brand = "BeefTV"
	}
	paypalOrder, err := service.CreatePayPalOrder(
		referenceID,
		strconv.FormatFloat(payMoney, 'f', 2, 64),
		fmt.Sprintf("%s subscription %s", brand, plan.Title),
		baseURL+"/api/paypal/return",
		subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusPending, referenceID),
	)
	if err != nil {
		log.Printf("create paypal subscription order failed: trade_no=%s err=%v", referenceID, err)
		_ = model.ExpireSubscriptionOrder(referenceID)
		common.ApiErrorMsg(c, "拉起 PayPal 支付失败")
		return
	}
	approvalURL := service.PayPalApprovalURL(paypalOrder)
	if approvalURL == "" {
		_ = model.ExpireSubscriptionOrder(referenceID)
		common.ApiErrorMsg(c, "PayPal 未返回支付链接")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data":    gin.H{"checkout_url": approvalURL, "order_id": paypalOrder.ID, "trade_no": referenceID},
	})
}

func PayPalReturn(c *gin.Context) {
	orderID := strings.TrimSpace(c.Query("token"))
	if orderID == "" || len(orderID) > 64 {
		c.Redirect(http.StatusFound, paypalTopupReturnURLForRequest(c, "fail"))
		return
	}
	globalOrder, err := model.PaymentFactExistsByProviderOrderID(PaymentMethodPayPal, orderID)
	if err != nil {
		c.Redirect(http.StatusFound, paypalTopupReturnURLForRequest(c, "pending"))
		return
	}
	order, err := capturePayPalOrderForScope(orderID, globalOrder)
	if err != nil {
		// A browser refresh can retry the return URL after the first capture.
		// In that case, read the completed order instead of treating it as loss.
		order, err = getPayPalOrderForScope(orderID, globalOrder)
	}
	if err != nil || order == nil || order.Status != "COMPLETED" {
		log.Printf("capture paypal order failed: order_id=%s err=%v", orderID, err)
		c.Redirect(http.StatusFound, paypalTopupReturnURLForRequest(c, "pending"))
		return
	}
	isSubscription, referenceID, err := completePayPalOrder(
		order,
		"",
		"CHECKOUT.RETURN.CAPTURED",
		common.Sha256([]byte(common.GetJsonString(order))),
	)
	if err != nil {
		log.Printf("complete paypal order failed: order_id=%s err=%v", orderID, err)
		if isSubscription {
			c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusFail, referenceID))
			return
		}
		c.Redirect(http.StatusFound, paypalTopupReturnURLForRequest(c, "fail"))
		return
	}
	if isSubscription {
		c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusSuccess, referenceID))
		return
	}
	c.Redirect(http.StatusFound, paypalTopupReturnURLForRequest(c, "success"))
}

func PayPalWebhook(c *gin.Context) {
	// PayPal 与 Global PayPal 各自独立启用；具体走哪套配置要等解析出事件体，
	// 所以先用「任一渠道是否启用」做粗筛，避免未配置时仍读取并解析 body。
	if !isPayPalWebhookConfigured(false) && !isPayPalWebhookConfigured(true) {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	rawBody, ok := readAnonymousWebhookBody(c)
	if !ok {
		return
	}
	var event paypalWebhookEvent
	if err := common.Unmarshal(rawBody, &event); err != nil || event.ID == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	globalEvent, err := paypalWebhookUsesGlobalConfig(event)
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	verifyWebhook := service.VerifyPayPalWebhook
	if globalEvent {
		verifyWebhook = service.VerifyGlobalPayPalWebhook
	}
	if err := verifyWebhook(c.Request.Header, rawBody); err != nil {
		log.Printf("paypal webhook verify failed: %v", err)
		common.SecurityAlert("paypal_sig_fail", fmt.Sprintf("ip=%s err=%v", c.ClientIP(), err))
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	dedupKey := "paypal:" + event.ID
	if common.IsWebhookEventProcessed(dedupKey) {
		c.Status(http.StatusOK)
		return
	}
	switch event.EventType {
	case "PAYMENT.CAPTURE.REFUNDED", "PAYMENT.CAPTURE.REVERSED":
		captureID := strings.TrimSpace(event.Resource.SupplementaryData.RelatedIDs.CaptureID)
		if captureID == "" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		structured, lookupErr := model.PaymentFactExistsByProviderPaymentID("paypal", captureID)
		if lookupErr != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if !structured {
			common.MarkWebhookEventProcessed(dedupKey)
			c.Status(http.StatusOK)
			return
		}
		amountMinor, amountErr := paypalAmountMinor(event.Resource.Amount)
		if amountErr != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if _, refundErr := model.ApplyPayPalRefundEvent(model.PayPalRefundEventInput{
			EventID: event.ID, EventType: event.EventType, ProviderPaymentID: captureID,
			RefundAmountMinor: amountMinor, Currency: event.Resource.Amount.CurrencyCode,
			PayloadDigest: common.Sha256(rawBody),
		}); refundErr != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		common.MarkWebhookEventProcessed(dedupKey)
		c.Status(http.StatusOK)
		return
	case "CUSTOMER.DISPUTE.CREATED":
		captureID := paypalDisputeCaptureID(event)
		if captureID == "" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		structured, lookupErr := model.PaymentFactExistsByProviderPaymentID("paypal", captureID)
		if lookupErr != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if !structured {
			common.MarkWebhookEventProcessed(dedupKey)
			c.Status(http.StatusOK)
			return
		}
		if _, disputeErr := model.ApplyPayPalDisputeEvent(model.PayPalRefundEventInput{
			EventID: event.ID, EventType: event.EventType, ProviderPaymentID: captureID,
			PayloadDigest: common.Sha256(rawBody),
		}); disputeErr != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		common.MarkWebhookEventProcessed(dedupKey)
		c.Status(http.StatusOK)
		return
	case "PAYMENT.CAPTURE.DECLINED", "PAYMENT.CAPTURE.DENIED":
		orderID := strings.TrimSpace(event.Resource.SupplementaryData.RelatedIDs.OrderID)
		if orderID == "" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		order, readErr := getPayPalOrderForScope(orderID, globalEvent)
		if readErr != nil || order == nil || len(order.PurchaseUnits) != 1 {
			c.AbortWithStatus(http.StatusBadGateway)
			return
		}
		referenceID := strings.TrimSpace(order.PurchaseUnits[0].CustomID)
		topUp := model.GetTopUpByTradeNo(referenceID)
		if topUp != nil && topUp.ProductType == "global_credit" {
			if _, failureErr := model.ApplyPayPalPaymentFailureEvent(model.PayPalPaymentEventInput{
				EventID: event.ID, EventType: event.EventType, ReferenceID: referenceID,
				ProviderOrderID: orderID, PayloadDigest: common.Sha256(rawBody),
			}); failureErr != nil {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
		}
		common.MarkWebhookEventProcessed(dedupKey)
		c.Status(http.StatusOK)
		return
	case "PAYMENT.CAPTURE.COMPLETED":
		// Continue below and read the authoritative order before crediting.
	default:
		common.MarkWebhookEventProcessed(dedupKey)
		c.Status(http.StatusOK)
		return
	}
	orderID := strings.TrimSpace(event.Resource.SupplementaryData.RelatedIDs.OrderID)
	if orderID == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	order, err := getPayPalOrderForScope(orderID, globalEvent)
	if err != nil || order == nil || order.Status != "COMPLETED" {
		log.Printf("paypal webhook order read failed: order_id=%s err=%v", orderID, err)
		c.AbortWithStatus(http.StatusBadGateway)
		return
	}
	if _, _, err := completePayPalOrder(order, event.ID, event.EventType, common.Sha256(rawBody)); err != nil {
		log.Printf("paypal webhook complete failed: order_id=%s err=%v", orderID, err)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	common.MarkWebhookEventProcessed(dedupKey)
	c.Status(http.StatusOK)
}

func capturePayPalOrderForScope(orderID string, global bool) (*service.PayPalOrder, error) {
	if global {
		return service.CaptureGlobalPayPalOrder(orderID)
	}
	return service.CapturePayPalOrder(orderID)
}

func getPayPalOrderForScope(orderID string, global bool) (*service.PayPalOrder, error) {
	if global {
		return service.GetGlobalPayPalOrder(orderID)
	}
	return service.GetPayPalOrder(orderID)
}

// paypalWebhookUsesGlobalConfig only uses the unverified event to choose the
// credential namespace. No event state is applied until the selected PayPal
// webhook signature has been verified.
func paypalWebhookUsesGlobalConfig(event paypalWebhookEvent) (bool, error) {
	orderID := strings.TrimSpace(event.Resource.SupplementaryData.RelatedIDs.OrderID)
	if orderID != "" {
		global, err := model.PaymentFactExistsByProviderOrderID(PaymentMethodPayPal, orderID)
		if err != nil || global {
			return global, err
		}
	}
	captureID := strings.TrimSpace(event.Resource.SupplementaryData.RelatedIDs.CaptureID)
	if captureID == "" {
		captureID = paypalDisputeCaptureID(event)
	}
	if captureID == "" && strings.HasPrefix(event.EventType, "PAYMENT.CAPTURE.") {
		captureID = strings.TrimSpace(event.Resource.ID)
	}
	if captureID == "" {
		return false, nil
	}
	return model.PaymentFactExistsByProviderPaymentID(PaymentMethodPayPal, captureID)
}

func paypalDisputeCaptureID(event paypalWebhookEvent) string {
	for _, disputed := range event.Resource.DisputedTransactions {
		if captureID := strings.TrimSpace(disputed.SellerTransactionID); captureID != "" {
			return captureID
		}
		if captureID := strings.TrimSpace(disputed.TransactionInfo.SellerTransactionID); captureID != "" {
			return captureID
		}
	}
	return ""
}

func completePayPalOrder(order *service.PayPalOrder, eventID string, eventType string, payloadDigest string) (bool, string, error) {
	if order == nil || order.Status != "COMPLETED" || len(order.PurchaseUnits) != 1 {
		return false, "", fmt.Errorf("PayPal 订单状态或商品项无效")
	}
	unit := order.PurchaseUnits[0]
	referenceID := strings.TrimSpace(unit.CustomID)
	if referenceID == "" || unit.InvoiceID != referenceID || len(unit.Payments.Captures) != 1 {
		return false, referenceID, fmt.Errorf("PayPal 订单引用或 capture 无效")
	}
	capture := unit.Payments.Captures[0]
	if strings.TrimSpace(capture.ID) == "" || capture.Status != "COMPLETED" {
		return false, referenceID, fmt.Errorf("PayPal capture 尚未完成")
	}

	LockOrder(referenceID)
	defer UnlockOrder(referenceID)
	if subscriptionOrder := model.GetSubscriptionOrderByTradeNo(referenceID); subscriptionOrder != nil {
		if subscriptionOrder.PaymentMethod != PaymentMethodPayPal {
			return true, referenceID, fmt.Errorf("订阅订单支付渠道不匹配")
		}
		if !paypalAmountMatches(subscriptionOrder.Money, capture.Amount) {
			return true, referenceID, fmt.Errorf("订阅订单到账金额或币种不匹配")
		}
		if err := model.CompleteSubscriptionOrder(referenceID, common.GetJsonString(order)); err != nil {
			return true, referenceID, err
		}
		return true, referenceID, nil
	}
	topUp := model.GetTopUpByTradeNo(referenceID)
	if topUp == nil {
		return false, referenceID, fmt.Errorf("充值订单不存在")
	}
	if topUp.ProductType == "global_credit" {
		amountMinor, err := paypalAmountMinor(capture.Amount)
		if err != nil {
			return false, referenceID, err
		}
		feeAmountMinor, settlementAmountMinor, hasSettlementFacts, err := paypalCaptureFinancialFacts(capture)
		if err != nil {
			return false, referenceID, err
		}
		if strings.TrimSpace(eventID) == "" {
			eventID = "return_" + strings.TrimSpace(capture.ID)
		}
		paymentEvent := model.PayPalPaymentEventInput{
			EventID: eventID, EventType: eventType, ReferenceID: referenceID,
			ProviderOrderID: order.ID, ProviderPaymentID: capture.ID,
			AmountMinor: amountMinor, Currency: capture.Amount.CurrencyCode,
			FXStatus: "not_required", PayloadDigest: payloadDigest,
		}
		if hasSettlementFacts {
			paymentEvent.FeeAmountMinor = feeAmountMinor
			paymentEvent.FeeCurrency = capture.SellerReceivableBreakdown.PayPalFee.CurrencyCode
			paymentEvent.SettlementAmountMinor = settlementAmountMinor
			paymentEvent.SettlementCurrency = capture.SellerReceivableBreakdown.NetAmount.CurrencyCode
		}
		credited, _, err := model.ApplyPayPalPaymentEvent(paymentEvent)
		if err != nil {
			return false, referenceID, err
		}
		if credited {
			service.SendTopUpReceiptForOrder(topUp.UserId, topUp.Money, topUp.Amount, topUp.TradeNo)
		}
		return false, referenceID, nil
	}
	wasPending := topUp.Status == common.TopUpStatusPending
	if err := model.RechargePayPal(referenceID, capture.Amount.Value, capture.Amount.CurrencyCode); err != nil {
		return false, referenceID, err
	}
	if wasPending {
		service.SendTopUpReceiptForOrder(topUp.UserId, topUp.Money, topUp.Amount, topUp.TradeNo)
	}
	return false, referenceID, nil
}

func paypalAmountMinor(amount service.PayPalAmount) (int64, error) {
	return paypalAmountMinorExact(amount, false)
}

func paypalAmountMinorExact(amount service.PayPalAmount, allowZero bool) (int64, error) {
	if !strings.EqualFold(strings.TrimSpace(amount.CurrencyCode), service.PayPalCurrency()) {
		return 0, fmt.Errorf("PayPal 到账币种不匹配")
	}
	value, err := decimal.NewFromString(strings.TrimSpace(amount.Value))
	if err != nil || value.IsNegative() || (!allowZero && value.IsZero()) || !value.Equal(value.Round(2)) {
		return 0, fmt.Errorf("PayPal 到账金额无效")
	}
	minor := value.Mul(decimal.NewFromInt(100))
	if !minor.Equal(minor.Truncate(0)) || !minor.IsInteger() {
		return 0, fmt.Errorf("PayPal 到账金额精度无效")
	}
	return minor.IntPart(), nil
}

func paypalCaptureFinancialFacts(capture service.PayPalCapture) (feeAmountMinor int64, settlementAmountMinor int64, present bool, err error) {
	breakdown := capture.SellerReceivableBreakdown
	if strings.TrimSpace(breakdown.GrossAmount.Value) == "" && strings.TrimSpace(breakdown.PayPalFee.Value) == "" && strings.TrimSpace(breakdown.NetAmount.Value) == "" {
		return 0, 0, false, nil
	}
	grossAmountMinor, err := paypalAmountMinorExact(breakdown.GrossAmount, false)
	if err != nil {
		return 0, 0, false, fmt.Errorf("PayPal gross amount 无效: %w", err)
	}
	feeAmountMinor, err = paypalAmountMinorExact(breakdown.PayPalFee, true)
	if err != nil {
		return 0, 0, false, fmt.Errorf("PayPal fee 无效: %w", err)
	}
	settlementAmountMinor, err = paypalAmountMinorExact(breakdown.NetAmount, true)
	if err != nil {
		return 0, 0, false, fmt.Errorf("PayPal net amount 无效: %w", err)
	}
	captureAmountMinor, err := paypalAmountMinor(capture.Amount)
	if err != nil || grossAmountMinor != captureAmountMinor || feeAmountMinor+settlementAmountMinor != grossAmountMinor {
		return 0, 0, false, fmt.Errorf("PayPal settlement breakdown 不一致")
	}
	return feeAmountMinor, settlementAmountMinor, true, nil
}

func paypalAmountMatches(expected float64, actual service.PayPalAmount) bool {
	if !strings.EqualFold(strings.TrimSpace(actual.CurrencyCode), service.PayPalCurrency()) {
		return false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(actual.Value), 64)
	if err != nil {
		return false
	}
	return math.Abs(value-expected) < 0.005
}

func getPayPalPayMoney(amount int64, group string) float64 {
	cnyAmount := getPayMoney(amount, group)
	usdRate := operation_setting.USDExchangeRate
	if usdRate <= 0 {
		usdRate = 7.3
	}
	multiplier := setting.PayPalUnitPrice
	if multiplier <= 0 {
		multiplier = 1
	}
	return normalizePayPalMoney(cnyAmount / usdRate * multiplier)
}

func getPayPalSubscriptionMoney(cnyAmount float64) float64 {
	usdRate := operation_setting.USDExchangeRate
	if usdRate <= 0 {
		usdRate = 7.3
	}
	multiplier := setting.PayPalUnitPrice
	if multiplier <= 0 {
		multiplier = 1
	}
	return normalizePayPalMoney(cnyAmount / usdRate * multiplier)
}

// normalizePayPalMoney produces the exact two-decimal amount that is both
// stored locally and sent to PayPal. Keeping one canonical value prevents a
// capture from being rejected because binary float formatting and settlement
// validation rounded a half-cent differently.
func normalizePayPalMoney(value float64) float64 {
	rounded := decimal.NewFromFloat(value).Round(2).StringFixed(2)
	normalized, err := strconv.ParseFloat(rounded, 64)
	if err != nil {
		return 0
	}
	return normalized
}

func getPayPalMinTopup() int64 {
	minTopup := setting.PayPalMinTopUp
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		minTopup *= int(common.QuotaPerUnit)
	}
	return int64(minTopup)
}

func paypalTopupReturnURL(status string) string {
	path := "/console/topup?pay=" + status + "&show_history=true"
	if strings.TrimSpace(system_setting.ServerAddress) == "" {
		return path
	}
	return strings.TrimRight(system_setting.ServerAddress, "/") + path
}

func paypalTopupReturnURLForRequest(c *gin.Context, status string) string {
	site := middleware.GetSiteContext(c)
	if site.Market == service.SiteMarketGlobal {
		return strings.TrimRight(site.AppOrigin, "/") + "/console/topup?payment=" + status
	}
	return paypalTopupReturnURL(status)
}
