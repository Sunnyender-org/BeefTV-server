package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

var createAnywayCheckoutSession = service.CreateAnywayCheckoutSession
var getAnywayCheckoutSession = service.GetAnywayCheckoutSession

func enterpriseCardConfiguration() (setting.GlobalAnywayConfiguration, string, bool) {
	config := setting.GetGlobalAnywayConfiguration()
	fx := operation_setting.USDExchangeRate
	ready := setting.EnterpriseAnywayEnabled.Load() && config.Enabled && config.CardEnabled &&
		strings.TrimSpace(config.MerchantAPIKey) != "" && strings.TrimSpace(config.ProductID) != "" &&
		fx > 0 && !math.IsNaN(fx) && !math.IsInf(fx, 0)
	if !ready {
		return config, "", false
	}
	return config, strconv.FormatFloat(fx, 'f', -1, 64), true
}

func applyEnterpriseCardTopUpInfo(data gin.H) {
	_, fx, ready := enterpriseCardConfiguration()
	data["enable_anyway_topup"] = ready
	if ready {
		data["anyway_card"] = gin.H{"payment_currency": "USD", "credit_currency": "CNY", "min_amount": setting.AnywayMinCreditUSD, "max_amount": setting.AnywayMaxCreditUSD, "usd_cny_rate": fx}
	}
}

func enterpriseCardSessionMatches(session service.AnywayCheckoutSession, payment *model.PaymentTransaction, order *model.TopUp) bool {
	return (payment.ProviderCheckoutID == "" || payment.ProviderCheckoutID == session.ID) && session.MerchantReference == order.TradeNo &&
		session.Amount == payment.PaymentAmountMinor && session.Currency == "USD" && session.Provider == "STRIPE" && session.Product.ProductID == payment.ProviderProductID
}

func CreateEnterpriseCardCheckout(c *gin.Context) {
	site := middleware.GetSiteContext(c)
	if site.Market != service.SiteMarketEnterprise {
		c.JSON(403, gin.H{"success": false, "message": "请在 BeefTV 账户中心充值"})
		return
	}
	var req struct {
		AmountUSD     json.Number `json:"amount_usd"`
		TradeNo       string      `json:"trade_no"`
		Currency      string      `json:"currency"`
		PaymentMethod string      `json:"payment_method"`
	}
	if c.ShouldBindJSON(&req) != nil || (req.Currency != "" && req.Currency != "USD") || (req.PaymentMethod != "" && req.PaymentMethod != "card") {
		c.JSON(400, gin.H{"success": false, "message": "请选择美元银行卡付款"})
		return
	}
	config, fx, ready := enterpriseCardConfiguration()
	if !ready {
		c.JSON(503, gin.H{"success": false, "message": "银行卡付款暂不可用，请稍后重试"})
		return
	}
	var payment *model.PaymentTransaction
	var order *model.TopUp
	if strings.TrimSpace(req.TradeNo) != "" {
		payment, order = ownedEnterpriseCardOrder(c, req.TradeNo)
		if order == nil {
			c.JSON(404, gin.H{"success": false, "message": "充值订单不存在"})
			return
		}
		if order.Status != common.TopUpStatusPending || payment.Status != model.PaymentStatusPending {
			c.JSON(409, gin.H{"success": false, "message": "订单状态已更新，请刷新查看"})
			return
		}
	} else {
		amount, err := model.USDStringToMinor(req.AmountUSD.String())
		if err != nil || amount < int64(setting.AnywayMinCreditUSD)*100 || amount > int64(setting.AnywayMaxCreditUSD)*100 {
			c.JSON(400, gin.H{"success": false, "message": fmt.Sprintf("付款金额须为 %d 至 %d 美元，最多两位小数", setting.AnywayMinCreditUSD, setting.AnywayMaxCreditUSD)})
			return
		}
		payment, order, err = model.CreateEnterpriseCardOrder(model.EnterpriseCardOrder{UserID: c.GetInt("id"), IntendedAmountMinor: amount, FXRateSnapshot: fx, SiteVariant: site.SiteVariant, EntryHost: site.EntryHost, ProviderProductID: config.ProductID})
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	session, err := enterpriseCardSession(c, payment, order, config)
	if err != nil {
		var providerError *service.AnywaySessionHTTPError
		if errors.As(err, &providerError) && providerError.StatusCode == http.StatusConflict {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "原付款入口已结束，请查询此订单；如已扣款，请凭订单号联系支持。", "data": gin.H{"trade_no": order.TradeNo, "recoverable": false}})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "暂时无法打开付款页，请从此订单继续付款；如已扣款，请勿重复支付。", "data": gin.H{"trade_no": order.TradeNo, "recoverable": true}})
		return
	}
	if session.Status != "CREATED" || session.URL == "" {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "付款状态已更新，请查询此订单结果。", "data": gin.H{"trade_no": order.TradeNo, "recoverable": true}})
		return
	}
	common.ApiSuccess(c, gin.H{"checkout_url": session.URL, "trade_no": order.TradeNo, "transaction_id": payment.Id, "provider": "anyway", "payment_method": "card", "fx_rate": payment.FXRateSnapshot,
		"amount": gin.H{"currency": "USD", "value": model.FormatUSDMinor(payment.PaymentAmountMinor)}, "credit": gin.H{"currency": "CNY", "value": model.EnterpriseCardCreditValue(payment.QuotaGranted), "quota": payment.QuotaGranted}})
}

func ownedEnterpriseCardOrder(c *gin.Context, tradeNo string) (*model.PaymentTransaction, *model.TopUp) {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		return nil, nil
	}
	var order model.TopUp
	if model.DB.Where("trade_no = ? AND user_id = ? AND product_type = ? AND product_key = ? AND payment_method = ?", strings.TrimSpace(tradeNo), c.GetInt("id"), model.TopUpProductTypeEnterpriseCredit, model.EnterpriseCardCreditProductID, "anyway").First(&order).Error != nil {
		return nil, nil
	}
	var payment model.PaymentTransaction
	if model.DB.Where("top_up_id = ? AND market = ? AND provider = ?", order.Id, model.WalletMarketEnterprise, "anyway").First(&payment).Error != nil {
		return nil, nil
	}
	return &payment, &order
}

func enterpriseCardSession(c *gin.Context, payment *model.PaymentTransaction, order *model.TopUp, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
	var session service.AnywayCheckoutSession
	var err error
	if payment.ProviderCheckoutID != "" {
		session, err = getAnywayCheckoutSession(c.Request.Context(), payment.ProviderCheckoutID, config)
	} else {
		returnURL := constant.BeefTVOrigin + "/console/topup?" + url.Values{"payment": {"success"}, "order_id": {order.TradeNo}}.Encode()
		session, err = createAnywayCheckoutSession(c.Request.Context(), service.AnywayCheckoutSessionInput{ProductID: payment.ProviderProductID, AmountMinor: payment.PaymentAmountMinor, TradeNo: order.TradeNo, UserID: order.UserId, SuccessURL: returnURL, CancelURL: constant.BeefTVOrigin + "/console/topup"}, config)
	}
	if err != nil {
		return session, err
	}
	if !enterpriseCardSessionMatches(session, payment, order) {
		return session, fmt.Errorf("Anyway session facts mismatch")
	}
	if payment.ProviderCheckoutID == session.ID {
		return session, nil
	}
	result := model.DB.Model(&model.PaymentTransaction{}).Where("id = ? AND (provider_checkout_id = '' OR provider_checkout_id = ?)", payment.Id, session.ID).Update("provider_checkout_id", session.ID)
	if result.Error != nil {
		return session, result.Error
	}
	if result.RowsAffected != 1 {
		var current model.PaymentTransaction
		if err := model.DB.Select("provider_checkout_id").First(&current, payment.Id).Error; err != nil || current.ProviderCheckoutID != session.ID {
			return session, fmt.Errorf("Anyway session binding changed")
		}
	}
	payment.ProviderCheckoutID = session.ID
	return session, nil
}

func ReconcileEnterpriseCardTopUp(c *gin.Context) {
	var req struct {
		TradeNo string `json:"trade_no"`
	}
	if c.ShouldBindJSON(&req) != nil || strings.TrimSpace(req.TradeNo) == "" {
		c.JSON(400, gin.H{"success": false, "message": "充值订单号不能为空"})
		return
	}
	payment, order := ownedEnterpriseCardOrder(c, req.TradeNo)
	if order == nil {
		c.JSON(404, gin.H{"success": false, "message": "充值订单不存在"})
		return
	}
	if order.Status != common.TopUpStatusPending {
		common.ApiSuccess(c, gin.H{"status": order.Status, "credited": false})
		return
	}
	if payment.ProviderCheckoutID == "" {
		common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "credited": false, "retry_after": 20, "message": "付款页尚未确认，可从原订单继续付款；如已扣款，请勿重复支付。"})
		return
	}
	config := setting.GetGlobalAnywayConfiguration()
	session, err := enterpriseCardSession(c, payment, order, config)
	if err != nil {
		common.ApiErrorMsg(c, "暂时无法确认付款，请勿重复支付，稍后可重试查询")
		return
	}
	if session.OrderID == "" {
		status := common.TopUpStatusPending
		if session.Status == "EXPIRED" || session.Status == "FAILED" {
			_, err = model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{EventID: "session_terminal_" + session.ID, EventType: "checkout." + strings.ToLower(session.Status), ReferenceID: order.TradeNo, PayloadDigest: common.Sha256([]byte(session.ID + session.Status))})
			if err != nil {
				common.ApiError(c, err)
				return
			}
			status = common.TopUpStatusExpired
		}
		common.ApiSuccess(c, gin.H{"status": status, "credited": false, "retry_after": 20, "message": "等待银行卡支付确认。如已扣款，请勿重复付款，可凭订单号联系支持。"})
		return
	}
	verified, err := getAnywayOrder(session.OrderID, config)
	if err != nil {
		common.ApiErrorMsg(c, "暂时无法确认付款，请稍后重试")
		return
	}
	if verified.OrderID != session.OrderID || verified.MerchantReference != order.TradeNo {
		common.ApiErrorMsg(c, "付款信息不一致，请联系支持")
		return
	}
	if _, matches := anywayOrderPaymentMethod(verified, config); !matches || !strings.EqualFold(verified.Currency, "USD") || verified.AmountCents != payment.PaymentAmountMinor {
		common.ApiErrorMsg(c, "付款信息不一致，请勿重复支付，可联系支持核查")
		return
	}
	if verified.Refunded || verified.AmountRefunded > 0 || verified.Disputed || strings.EqualFold(verified.Status, "REFUNDED") {
		common.ApiErrorMsg(c, "此付款涉及退款或争议，请凭订单号联系支持核查")
		return
	}
	if strings.EqualFold(verified.Status, "FAILED") {
		_, err := model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{EventID: "reconcile_failed_" + verified.OrderID, EventType: "order.failed", ReferenceID: order.TradeNo, ProviderOrderID: verified.OrderID, PayloadDigest: common.Sha256([]byte(verified.OrderID + verified.Status))})
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, gin.H{"status": common.TopUpStatusExpired, "credited": false})
		return
	}
	if !strings.EqualFold(verified.Status, "PAID") {
		common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "credited": false, "retry_after": 20, "message": "等待银行卡支付确认。如已扣款，请勿重复付款。"})
		return
	}
	digest, _ := common.Marshal(verified)
	credited, _, err := applyVerifiedAnywayOrder(verified, config, "reconcile_"+verified.OrderID, "order.paid", common.Sha256(digest))
	if err != nil {
		common.ApiErrorMsg(c, "付款尚未确认，请勿重复付款，可联系支持核查")
		return
	}
	queueGlobalTopUpReceipt(credited, order.TradeNo)
	common.ApiSuccess(c, gin.H{"status": common.TopUpStatusSuccess, "credited": credited})
}
