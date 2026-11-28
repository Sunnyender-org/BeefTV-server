package controller

import (
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

const (
	subscriptionPaymentReturnPage          = "/console/membership"
	subscriptionPaymentReturnStatusSuccess = "success"
	subscriptionPaymentReturnStatusPending = "pending"
	subscriptionPaymentReturnStatusFail    = "fail"
)

func subscriptionPaymentReturnPath(status string, tradeNo string) string {
	if strings.TrimSpace(status) == "" && strings.TrimSpace(tradeNo) == "" {
		return subscriptionPaymentReturnPage
	}
	values := url.Values{}
	if strings.TrimSpace(status) != "" {
		values.Set("pay", status)
	}
	if strings.TrimSpace(tradeNo) != "" {
		values.Set("order_id", tradeNo)
	}
	return subscriptionPaymentReturnPage + "?" + values.Encode()
}

func subscriptionPaymentReturnURL(status string, tradeNo string) string {
	return strings.TrimRight(system_setting.ServerAddress, "/") + subscriptionPaymentReturnPath(status, tradeNo)
}

func GetSubscriptionPaymentOrderStatus(c *gin.Context) {
	tradeNo := strings.TrimSpace(c.Param("trade_no"))
	order := model.GetSubscriptionOrderByTradeNo(tradeNo)
	if order == nil || order.UserId != c.GetInt("id") {
		common.ApiErrorMsg(c, "订单不存在")
		return
	}

	common.ApiSuccess(c, gin.H{
		"trade_no":      order.TradeNo,
		"status":        order.Status,
		"complete_time": order.CompleteTime,
	})
}
