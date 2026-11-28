package controller

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/thanhpk/randstr"
)

type SubscriptionInfiniPayRequest struct {
	PlanId                int    `json:"plan_id"`
	BillingCycle          string `json:"billing_cycle"`
	RenewalSubscriptionId int    `json:"renewal_subscription_id"`
}

// subscriptionInfiniUSDRate returns the CNY→USD rate Infini subscription should use.
// Mirrors getInfiniPayMoney precedence: InfiniUSDExchangeRate (channel override) > USDExchangeRate (global daily-synced) > 7.3 fallback.
func subscriptionInfiniUSDRate() float64 {
	usdRate := setting.InfiniUSDExchangeRate
	if usdRate <= 0 {
		usdRate = operation_setting.USDExchangeRate
	}
	if usdRate <= 0 {
		usdRate = 7.3
	}
	return usdRate
}

// SubscriptionRequestInfiniPay lifts a subscription plan into an Infini checkout.
// plan.PriceAmount is treated as CNY (same convention the alipay/wxpay epay flow uses); we
// convert to USD via USDExchangeRate before handing to Infini, which is USD-priced.
func SubscriptionRequestInfiniPay(c *gin.Context) {
	if !service.IsInfiniConfigured() {
		common.ApiErrorMsg(c, "Infini 未启用或配置不完整")
		return
	}

	var req SubscriptionInfiniPayRequest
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
	userId := c.GetInt("id")
	quote, err := buildSubscriptionPurchaseQuote(userId, plan, req.BillingCycle, req.RenewalSubscriptionId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if quote.PriceAmount < 0.01 {
		common.ApiErrorMsg(c, "套餐金额过低")
		return
	}

	usdAmount := quote.PriceAmount / subscriptionInfiniUSDRate()
	if usdAmount < 0.01 {
		common.ApiErrorMsg(c, "换算后金额过低")
		return
	}
	if usdAmount > 1_000_000 {
		common.ApiErrorMsg(c, "金额异常，请联系管理员")
		return
	}

	reference := fmt.Sprintf("sub-infini-ref-%d-%d-%s", userId, time.Now().UnixMilli(), randstr.String(4))
	referenceID := "sub_infini_ref_" + common.Sha256([]byte(reference))
	requestID := uuid.New().String()

	// NOTE on Money unit: epay subscription orders store CNY in Money (the plan.PriceAmount
	// it sends to alipay/wxpay); Infini subscription orders store USD here (the amount we
	// hand to Infini). The webhook only ever compares against the matching channel's order,
	// so this asymmetry is safe at runtime, but any cross-channel aggregate (admin totals /
	// reports) will mix units. Long-term we should add a `currency` column on the order.
	order := &model.SubscriptionOrder{
		UserId:                userId,
		PlanId:                plan.Id,
		Money:                 usdAmount,
		TradeNo:               referenceID,
		PaymentMethod:         PaymentMethodInfini,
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

	checkoutReq := &service.InfiniCreateCheckoutRequest{
		RequestID:       requestID,
		Amount:          strconv.FormatFloat(usdAmount, 'f', 2, 64),
		Currency:        "USD",
		OrderDesc:       fmt.Sprintf("SUB:%s", plan.Title),
		ClientReference: referenceID,
		SuccessURL:      getInfiniReturnURL("/console/topup?pay=success"),
		FailureURL:      getInfiniReturnURL("/console/topup?pay=fail"),
		CanceledURL:     getInfiniReturnURL("/console/topup?pay=pending"),
	}
	resp, err := service.CreateInfiniCheckout(checkoutReq)
	if err != nil {
		log.Printf("create subscription infini checkout failed: %v", err)
		_ = model.ExpireSubscriptionOrder(referenceID)
		common.ApiErrorMsg(c, "拉起支付失败")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data": gin.H{
			"checkout_url": resp.CheckoutURL,
			"order_id":     resp.OrderID,
			"trade_no":     referenceID,
		},
	})
}
