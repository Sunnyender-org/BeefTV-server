package controller

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type SubscriptionEpayPayRequest struct {
	PlanId                int    `json:"plan_id"`
	PaymentMethod         string `json:"payment_method"`
	BillingCycle          string `json:"billing_cycle"`
	RenewalSubscriptionId int    `json:"renewal_subscription_id"`
}

func SubscriptionRequestEpay(c *gin.Context) {
	var req SubscriptionEpayPayRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanId <= 0 {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	userId := c.GetInt("id")
	zpay := zpayCheckoutAllowed(c, true, req.PaymentMethod)
	if !zpay && !operation_setting.IsEpaySubscriptionPaymentMethodAllowed(req.PaymentMethod, userId) {
		common.ApiErrorMsg(c, "支付方式不存在")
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
	quote, err := buildSubscriptionPurchaseQuote(userId, plan, req.BillingCycle, req.RenewalSubscriptionId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if quote.PriceAmount < 0.01 {
		common.ApiErrorMsg(c, "套餐金额过低")
		return
	}

	callBackAddress := service.GetCallbackAddress()
	returnUrl, err := url.Parse(callBackAddress + "/api/subscription/epay/return")
	if err != nil {
		common.ApiErrorMsg(c, "回调地址配置错误")
		return
	}
	notifyUrl, err := url.Parse(callBackAddress + "/api/subscription/epay/notify")
	if err != nil {
		common.ApiErrorMsg(c, "回调地址配置错误")
		return
	}

	tradeNo := fmt.Sprintf("%s%d", common.GetRandomString(6), time.Now().Unix())
	tradeNo = fmt.Sprintf("SUBUSR%dNO%s", userId, tradeNo)
	if zpay {
		tradeNo = newZpayTradeNo(true)
	}
	provider := epayProviderForOrder(tradeNo)

	client := provider.client()
	if client == nil {
		common.ApiErrorMsg(c, "当前管理员未配置支付信息")
		return
	}

	order := &model.SubscriptionOrder{
		UserId:                userId,
		PlanId:                plan.Id,
		Money:                 quote.PriceAmount,
		TradeNo:               tradeNo,
		PaymentMethod:         req.PaymentMethod,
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
	uri, params, err := provider.purchase(&epay.PurchaseArgs{
		Type:           req.PaymentMethod,
		ServiceTradeNo: tradeNo,
		Name:           fmt.Sprintf("SUB:%s", plan.Title),
		Money:          strconv.FormatFloat(quote.PriceAmount, 'f', 2, 64),
		Device:         epay.PC,
		NotifyUrl:      notifyUrl,
		ReturnUrl:      returnUrl,
	})
	if err != nil {
		_ = model.ExpireSubscriptionOrder(tradeNo)
		common.ApiErrorMsg(c, "拉起支付失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": params, "url": uri})
}

func SubscriptionEpayNotify(c *gin.Context) {
	if !isEpayWebhookConfigured() {
		log.Printf("订阅易支付回调未配置渠道，拒绝请求 ip=%s", c.ClientIP())
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	params, ok := getEpayCallbackParams(c, true)
	if !ok {
		log.Printf("subscription epay notify unsupported method: method=%s ip=%s", c.Request.Method, c.ClientIP())
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	verifyInfo, err := verifyEpayCallback(params)
	if err != nil {
		log.Printf("订阅易支付回调验证失败: %v", err)
		common.SecurityAlert("sub_epay_sig_fail", fmt.Sprintf("ip=%s err=%v", c.ClientIP(), err))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	if verifyInfo.TradeStatus != epay.StatusTradeSuccess {
		log.Printf("订阅易支付异常回调: %v", verifyInfo)
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	dedupKey := fmt.Sprintf("sub_epay:%s:%s", verifyInfo.TradeNo, verifyInfo.ServiceTradeNo)
	if common.IsWebhookEventProcessed(dedupKey) {
		log.Printf("订阅易支付回调重复事件，跳过: %s", dedupKey)
		_, _ = c.Writer.Write([]byte("success"))
		return
	}

	LockOrder(verifyInfo.ServiceTradeNo)
	defer UnlockOrder(verifyInfo.ServiceTradeNo)

	order := model.GetSubscriptionOrderByTradeNo(verifyInfo.ServiceTradeNo)
	if order == nil {
		log.Printf("订阅易支付回调未找到订单: %s", verifyInfo.ServiceTradeNo)
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	if err := validateEpayCallbackMoney(verifyInfo.Money, order.Money); err != nil {
		log.Printf("订阅易支付回调 money 不匹配: callback=%q local=%.2f trade_no=%s err=%v",
			verifyInfo.Money, order.Money, verifyInfo.ServiceTradeNo, err)
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	if order.PaymentMethod != verifyInfo.Type {
		log.Printf("订阅易支付回调 payment_method 不匹配: callback=%s local=%s trade_no=%s",
			verifyInfo.Type, order.PaymentMethod, verifyInfo.ServiceTradeNo)
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	if err := model.CompleteSubscriptionOrder(verifyInfo.ServiceTradeNo, common.GetJsonString(verifyInfo)); err != nil {
		log.Printf("订阅易支付回调完成订单失败: %v trade_no=%s", err, verifyInfo.ServiceTradeNo)
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	log.Printf("订阅易支付回调成功: trade_no=%s money=%s", verifyInfo.ServiceTradeNo, verifyInfo.Money)
	common.MarkWebhookEventProcessed(dedupKey)
	_, _ = c.Writer.Write([]byte("success"))
}

func SubscriptionEpayReturn(c *gin.Context) {
	params, ok := getEpayCallbackParams(c, true)
	if !ok || len(params) == 0 {
		c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusFail, ""))
		return
	}

	verifyInfo, err := verifyEpayCallback(params)
	if err != nil {
		log.Printf("订阅易支付 return 验证失败: %v", err)
		c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusFail, ""))
		return
	}

	if verifyInfo.TradeStatus == epay.StatusTradeSuccess {
		order := model.GetSubscriptionOrderByTradeNo(verifyInfo.ServiceTradeNo)
		if order != nil && order.Status == common.TopUpStatusSuccess {
			c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusSuccess, verifyInfo.ServiceTradeNo))
			return
		}
		c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusPending, verifyInfo.ServiceTradeNo))
		return
	}
	c.Redirect(http.StatusFound, subscriptionPaymentReturnURL(subscriptionPaymentReturnStatusPending, verifyInfo.ServiceTradeNo))
}
