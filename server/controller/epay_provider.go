package controller

import (
	"fmt"
	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type epayOrderProvider struct {
	Gateway, PID, Key, CID, AlipayCID string
	Zpay                              bool
}

// The server-generated, persisted order number is immutable provider provenance.
// Never choose callback/query credentials using today's checkout switch or a client pid.
func epayProviderForOrder(tradeNo string) epayOrderProvider {
	if operation_setting.IsZpayTradeNo(tradeNo) {
		s := operation_setting.GetZpaySettingSnapshot()
		return epayOrderProvider{Gateway: s.Gateway, PID: s.PID, Key: s.APIKey, CID: s.CID, AlipayCID: s.AlipayCID, Zpay: true}
	}
	return epayOrderProvider{Gateway: operation_setting.PayAddress, PID: operation_setting.EpayId, Key: operation_setting.EpayKey}
}
func (p epayOrderProvider) client() *epay.Client {
	if p.Gateway == "" || p.PID == "" || p.Key == "" {
		return nil
	}
	c, err := epay.NewClient(&epay.Config{PartnerID: p.PID, Key: p.Key}, p.Gateway)
	if err != nil {
		return nil
	}
	return c
}
func newZpayTradeNo(subscription bool) string {
	prefix := "ZPT"
	if subscription {
		prefix = "ZPS"
	}
	return prefix + common.GetRandomString(18) + strconv.FormatInt(time.Now().Unix(), 36)
}
func (p epayOrderProvider) purchase(args *epay.PurchaseArgs) (string, map[string]string, error) {
	client := p.client()
	if client == nil {
		return "", nil, fmt.Errorf("payment provider not configured")
	}
	if p.Zpay {
		if (args.Type != "wxpay" && args.Type != "alipay") || (args.Type == "wxpay" && p.CID == "") || (args.Type == "alipay" && p.AlipayCID == "") {
			return "", nil, fmt.Errorf("ZPAY payment channel not configured")
		}
		if err := operation_setting.ValidateZpayGateway(p.Gateway); err != nil {
			return "", nil, err
		}
	}
	uri, params, err := client.Purchase(args)
	if err != nil {
		return "", nil, err
	}
	if p.Zpay {
		params["cid"] = p.CID
		if args.Type == "alipay" {
			params["cid"] = p.AlipayCID
		}
		params = epay.GenerateParams(params, p.Key)
	}
	return uri, params, nil
}

// Browser return only selects the owned-order reconciliation UI; it never credits.
func EpayTopUpReturn(c *gin.Context) {
	params, ok := getEpayCallbackParams(c, true)
	if !ok {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	verified, err := verifyEpayCallback(params)
	if err != nil {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	order := model.GetTopUpByTradeNo(verified.ServiceTradeNo)
	if order == nil {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	// The callback host is shared. Only the persisted order owns the destination
	// market; neither the browser's host nor the account's group can select it.
	origin := service.SiteContextForTopUp(order).AppOrigin
	target, _ := url.Parse(strings.TrimRight(origin, "/") + "/console/topup")
	q := target.Query()
	q.Set("show_history", "true")
	q.Set("payment_return", "1")
	q.Set("order_id", order.TradeNo)
	target.RawQuery = q.Encode()
	c.Redirect(http.StatusFound, target.String())
}

func zpayCheckoutAllowed(c *gin.Context, subscription bool, method string) bool {
	market := middleware.GetSiteContext(c).Market
	// Enterprise recharge uses ZPAY. Subscriptions stay on the domestic site.
	if subscription {
		if market != service.SiteMarketDomestic {
			return false
		}
	} else if market != service.SiteMarketDomestic && market != service.SiteMarketEnterprise {
		return false
	}
	return operation_setting.GetZpaySettingSnapshot().AllowsMethod(c.GetInt("id"), subscription, method)
}
func withZpayMethods(c *gin.Context, methods []map[string]string, subscription bool) []map[string]string {
	for _, method := range []map[string]string{
		{"name": "微信", "type": "wxpay", "color": "rgba(var(--semi-green-5), 1)"},
		{"name": "支付宝", "type": "alipay", "color": "rgba(var(--semi-blue-5), 1)"},
	} {
		if !zpayCheckoutAllowed(c, subscription, method["type"]) {
			continue
		}
		found := false
		for _, existing := range methods {
			if existing["type"] == method["type"] {
				found = true
				break
			}
		}
		if !found {
			methods = append(methods, method)
		}
	}
	return methods
}

// The verified CID's live API reports wxpay2; normalize only this observed alias
// and only for ZPAY orders. Callback signatures must be checked on raw fields.
func epayOrderMethod(tradeNo, method string) string {
	if operation_setting.IsZpayTradeNo(tradeNo) && method == "wxpay2" {
		return "wxpay"
	}
	return method
}
