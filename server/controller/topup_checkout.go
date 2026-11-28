package controller

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// Both first checkout and resume use the existing Epay signing implementation.
func epayCheckout(tradeNo, method, name string, money float64, origin string) (string, map[string]string, error) {
	provider := epayProviderForOrder(tradeNo)
	client := provider.client()
	if client == nil {
		return "", nil, fmt.Errorf("当前管理员未配置支付信息")
	}
	returnURL, err := url.Parse(strings.TrimRight(origin, "/") + "/console/topup")
	if err != nil {
		return "", nil, fmt.Errorf("付款返回地址无效")
	}
	q := returnURL.Query()
	q.Set("show_history", "true")
	q.Set("payment_return", "1")
	q.Set("order_id", tradeNo)
	returnURL.RawQuery = q.Encode()
	if provider.Zpay {
		returnURL, err = url.Parse(service.GetCallbackAddress() + "/api/user/epay/return")
		if err != nil {
			return "", nil, fmt.Errorf("付款返回地址无效")
		}
	}
	notifyURL, err := url.Parse(service.GetCallbackAddress() + "/api/user/epay/notify")
	if err != nil {
		return "", nil, fmt.Errorf("付款通知地址无效")
	}
	uri, params, err := provider.purchase(&epay.PurchaseArgs{Type: method, ServiceTradeNo: tradeNo, Name: name, Money: fmt.Sprintf("%.2f", money), Device: epay.PC, NotifyUrl: notifyURL, ReturnUrl: returnURL})
	if err != nil {
		return "", nil, fmt.Errorf("拉起支付失败")
	}
	return uri, params, nil
}

// Resume only signs the original enterprise order. It never creates or credits an order.
func ResumeEnterpriseEpayTopUp(c *gin.Context) {
	var req struct {
		TradeNo string `json:"trade_no"`
	}
	if c.ShouldBindJSON(&req) != nil || strings.TrimSpace(req.TradeNo) == "" {
		c.JSON(400, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	var order model.TopUp
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise || model.DB.Where("trade_no = ? AND user_id = ?", strings.TrimSpace(req.TradeNo), c.GetInt("id")).First(&order).Error != nil || order.WalletMarket() != model.WalletMarketEnterprise {
		c.JSON(404, gin.H{"message": "error", "data": "充值订单不存在"})
		return
	}
	if order.Status != common.TopUpStatusPending {
		c.JSON(409, gin.H{"message": "error", "data": "订单状态已更新，请刷新查看"})
		return
	}
	allowed := operation_setting.IsEpayTopupPaymentMethodAllowed(order.PaymentMethod, order.UserId)
	if operation_setting.IsZpayTradeNo(order.TradeNo) {
		allowed = zpayCheckoutAllowed(c, false, order.PaymentMethod)
	}
	if !isReconciliableEpayMethod(order.PaymentMethod) || !allowed {
		c.JSON(400, gin.H{"message": "error", "data": "当前订单暂不支持继续付款"})
		return
	}
	uri, params, err := epayCheckout(order.TradeNo, order.PaymentMethod, fmt.Sprintf("TUC%d", order.Amount), order.Money, service.SiteContextForTopUp(&order).AppOrigin)
	if err != nil {
		c.JSON(400, gin.H{"message": "error", "data": err.Error()})
		return
	}
	c.JSON(200, gin.H{"message": "success", "data": params, "url": uri})
}
