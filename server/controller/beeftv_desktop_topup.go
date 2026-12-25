package controller

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	enterpriseTopUpLaunchPath    = "/api/payments/enterprise/topup-launch"
	enterpriseTopUpLaunchTTLSec  = int64(900)
	enterpriseTopUpLaunchMaxSkew = int64(1800)
)

type epayLaunchField struct {
	Name  string
	Value string
}

var enterpriseEpayLaunchTemplate = template.Must(template.New("epay-launch").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>正在打开收银台…</title>
<style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0f1115;color:#f5f6f8;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif}
main{max-width:360px;padding:28px 24px;text-align:center}
p{margin:0 0 18px;font-size:15px;line-height:1.6;color:#aeb4c0}
button{padding:10px 20px;border:0;border-radius:8px;background:#f5f6f8;color:#0f1115;font-size:14px;font-weight:500;cursor:pointer}
</style>
</head>
<body>
<main>
<p>正在前往支付收银台，如未自动跳转请点击下方按钮。</p>
<form id="epay-form" method="POST" action="{{.Action}}">
{{- range .Fields}}
<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{- end}}
<button type="submit">继续前往支付</button>
</form>
</main>
<script>document.getElementById("epay-form").submit();</script>
</body>
</html>`))

func appendBeefTVWalletFields(payload gin.H, userID int) {
	if payload == nil || userID <= 0 || common.QuotaPerUnit <= 0 {
		return
	}
	now := time.Now()
	if common.IsBizCreditsEnabled() {
		summary, sumErr := model.GetBizCreditSummaryForUser(userID, now)
		if sumErr == nil {
			payload["billing_unit"] = common.BizBillingUnitCredits
			payload["credits_per_cny"] = common.BizCreditsPerCNY()
			payload["credits_balance"] = summary.CreditsBalance
			payload["next_expiring_credits"] = summary.NextExpiringCredits
			payload["next_expiring_at"] = summary.NextExpiringAt
			payload["expiring_soon"] = summary.ExpiringSoon
			payload["credits_expiry_policy"] = common.BizExpiryPolicyNextMonth
		}
	}
	if common.IsBizEdition() {
		payload["edition"] = common.BizEditionName
		payload["allow_custom_channels"] = common.BizAllowCustomChannels()
	}
	wallet, err := model.GetUserWalletForMarket(userID, model.WalletMarketEnterprise)
	if err != nil {
		return
	}
	displayQuota := wallet.Quota
	if displayQuota < 0 {
		displayQuota = 0
	}
	balanceCNY := decimal.NewFromInt(int64(displayQuota)).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		StringFixed(2)
	payload["currency"] = "CNY"
	payload["quota"] = wallet.Quota
	payload["quota_per_unit"] = int64(common.QuotaPerUnit)
	payload["balance_cny"] = balanceCNY
}

func epayGatewayConfigured() bool {
	return strings.TrimSpace(operation_setting.PayAddress) != "" &&
		strings.TrimSpace(operation_setting.EpayId) != "" &&
		strings.TrimSpace(operation_setting.EpayKey) != ""
}

func zpayDesktopMethodAllowed(c *gin.Context, userID int, method string) bool {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		return false
	}
	return operation_setting.GetZpaySettingSnapshot().AllowsMethod(userID, false, method)
}

func desktopWeChatNativeAllowed(c *gin.Context, userID int) bool {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		return false
	}
	return operation_setting.AllowsWeChatNative(userID)
}

func desktopAlipayDirectAllowed(c *gin.Context, userID int) bool {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		return false
	}
	return operation_setting.AllowsAlipayDirect(userID)
}

func desktopCNYMethodAllowed(c *gin.Context, userID int, method string) bool {
	if method != "wxpay" && method != "alipay" {
		return false
	}
	if method == "wxpay" && desktopWeChatNativeAllowed(c, userID) {
		return true
	}
	if method == "alipay" && desktopAlipayDirectAllowed(c, userID) {
		return true
	}
	if zpayDesktopMethodAllowed(c, userID, method) {
		return true
	}
	return epayGatewayConfigured() && operation_setting.IsEpayTopupPaymentMethodAllowed(method, userID)
}

// replaceOrInsertPayMethod replaces the first entry matching any type in
// matchTypes with replacement (dropping duplicates of those types), or inserts
// replacement at the front/back when none matched. Shared by web and desktop
// enterprise pay-method lists.
func replaceOrInsertPayMethod(methods []map[string]string, matchTypes []string, replacement map[string]string, prepend bool) []map[string]string {
	matches := func(t string) bool {
		for _, target := range matchTypes {
			if t == target {
				return true
			}
		}
		return false
	}
	replaced := false
	result := make([]map[string]string, 0, len(methods)+1)
	for _, existing := range methods {
		if matches(existing["type"]) {
			if !replaced {
				result = append(result, replacement)
				replaced = true
			}
			continue
		}
		result = append(result, existing)
	}
	if !replaced {
		if prepend {
			result = append([]map[string]string{replacement}, result...)
		} else {
			result = append(result, replacement)
		}
	}
	return result
}

func desktopAvailableCNYPayMethods(c *gin.Context, userID int) []map[string]string {
	var raw []map[string]string
	if epayGatewayConfigured() {
		raw = operation_setting.GetEpayTopupPayMethods(userID)
	}
	combined := withZpayMethods(c, raw, false)
	filtered := make([]map[string]string, 0, 2)
	seen := make(map[string]bool, 2)
	for _, item := range combined {
		mType := strings.ToLower(strings.TrimSpace(item["type"]))
		if seen[mType] || !desktopCNYMethodAllowed(c, userID, mType) {
			continue
		}
		seen[mType] = true
		copied := make(map[string]string, len(item))
		for k, v := range item {
			copied[k] = v
		}
		copied["type"] = mType
		filtered = append(filtered, copied)
	}
	if desktopWeChatNativeAllowed(c, userID) {
		filtered = replaceOrInsertPayMethod(filtered, []string{"wxpay"}, map[string]string{
			"name":      "微信支付",
			"type":      "wxpay",
			"color":     "rgba(var(--semi-green-5), 1)",
			"min_topup": strconv.Itoa(operation_setting.GetWeChatPayNativeMinTopUp()),
			"inline_qr": "true",
		}, true)
	}
	if desktopAlipayDirectAllowed(c, userID) {
		filtered = replaceOrInsertPayMethod(filtered, []string{"alipay"}, map[string]string{
			"name":      "支付宝",
			"type":      "alipay",
			"color":     "rgba(var(--semi-blue-5), 1)",
			"min_topup": strconv.Itoa(operation_setting.GetAlipayDirectMinTopUp()),
			"inline_qr": "true",
		}, false)
	}
	return filtered
}

func GetBeefTVTopUpInfo(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, _, user, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	payMethods := desktopAvailableCNYPayMethods(c, user.Id)
	minTopUp := operation_setting.MinTopUp
	if minTopUp < 1 {
		minTopUp = 1
	}
	data := gin.H{
		"currency":            "CNY",
		"enable_online_topup": len(payMethods) > 0,
		"pay_methods":         payMethods,
		"min_topup":           minTopUp,
		"max_topup":           MaxSingleTopupAmount,
		"amount_options":      []int{50, 100, 200, 500},
		"topup_bonus":         buildTopupBonusInfo(),
	}
	applyEnterpriseCardTopUpInfo(data)
	_, fx, cardReady := enterpriseCardConfiguration()
	data["enable_card_topup"] = cardReady
	if cardReady {
		data["card"] = gin.H{
			"payment_currency": "USD",
			"credit_currency":  "CNY",
			"min_amount":       setting.AnywayMinCreditUSD,
			"max_amount":       setting.AnywayMaxCreditUSD,
			"usd_cny_rate":     fx,
		}
	}
	appendBeefTVWalletFields(data, user.Id)
	common.ApiSuccess(c, data)
}

type beefTVTopUpCheckoutRequest struct {
	PaymentMethod string      `json:"payment_method"`
	Amount        int64       `json:"amount"`
	AmountUSD     json.Number `json:"amount_usd"`
	TradeNo       string      `json:"trade_no"`
}

func CreateBeefTVTopUpCheckout(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, _, user, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	var req beefTVTopUpCheckoutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "充值参数无效"})
		return
	}
	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	switch method {
	case "card":
		createBeefTVCardCheckout(c, user.Id, req)
	case "wxpay", "alipay":
		createBeefTVEpayCheckout(c, user.Id, method, req)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请选择有效的支付方式"})
	}
}

func createBeefTVCardCheckout(c *gin.Context, userID int, req beefTVTopUpCheckoutRequest) {
	site := middleware.GetSiteContext(c)
	origin := strings.TrimRight(strings.TrimSpace(site.AppOrigin), "/")
	if origin == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "充值服务地址未就绪"})
		return
	}
	config, fx, ready := enterpriseCardConfiguration()
	if !ready {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "银行卡付款暂不可用，请稍后重试"})
		return
	}
	var payment *model.PaymentTransaction
	var order *model.TopUp
	if strings.TrimSpace(req.TradeNo) != "" {
		payment, order = ownedEnterpriseCardOrder(c, req.TradeNo)
		if order == nil || order.UserId != userID {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
			return
		}
		if order.Status != common.TopUpStatusPending || payment.Status != model.PaymentStatusPending {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "订单状态已更新，请刷新查看"})
			return
		}
	} else {
		amountMinor, err := model.USDStringToMinor(req.AmountUSD.String())
		if err != nil || amountMinor < int64(setting.AnywayMinCreditUSD)*100 || amountMinor > int64(setting.AnywayMaxCreditUSD)*100 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": fmt.Sprintf("付款金额须为 %d 至 %d 美元，最多两位小数", setting.AnywayMinCreditUSD, setting.AnywayMaxCreditUSD)})
			return
		}
		payment, order, err = model.CreateEnterpriseCardOrder(model.EnterpriseCardOrder{
			UserID:              userID,
			IntendedAmountMinor: amountMinor,
			FXRateSnapshot:      fx,
			SiteVariant:         site.SiteVariant,
			EntryHost:           site.EntryHost,
			ProviderProductID:   config.ProductID,
		})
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
	launchURL, err := buildEnterpriseCardLaunchURL(origin, order, payment, time.Now().Unix()+enterpriseTopUpLaunchTTLSec)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "生成付款入口失败，请稍后重试"})
		return
	}
	common.ApiSuccess(c, gin.H{
		"checkout_url":   launchURL,
		"trade_no":       order.TradeNo,
		"transaction_id": payment.Id,
		"payment_method": "card",
		"fx_rate":        payment.FXRateSnapshot,
		"amount":         gin.H{"currency": "USD", "value": model.FormatUSDMinor(payment.PaymentAmountMinor)},
		"credit":         gin.H{"currency": "CNY", "value": model.EnterpriseCardCreditValue(payment.QuotaGranted), "quota": payment.QuotaGranted},
	})
}

func enterpriseEpayProductName(amount int64, zpay bool, brand string) string {
	if brand == "beeftv" {
		return "BeefTV 创作额度充值"
	}
	if zpay {
		return "BeefAPI API服务额度充值"
	}
	return fmt.Sprintf("TUC%d", amount)
}

func createBeefTVWeChatNativeCheckout(c *gin.Context, userID int, origin string, req beefTVTopUpCheckoutRequest) {
	site := middleware.GetSiteContext(c)
	created, errStatus, errMsg := createWeChatNativeOrder(c.Request.Context(), site, userID, req.Amount)
	if errStatus != 0 {
		c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		return
	}
	launchURL, err := buildEnterpriseWeChatLaunchURL(origin, created.TopUp, time.Now().Unix())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "生成付款入口失败，请稍后重试"})
		return
	}
	quota := decimal.NewFromInt(created.TopUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	common.ApiSuccess(c, gin.H{
		"checkout_url":   launchURL,
		"trade_no":       created.TopUp.TradeNo,
		"payment_method": "wxpay",
		"qr_code_url":    created.CodeURL,
		"qr_expires_at":  created.ExpiresAt.Format(time.RFC3339),
		"amount":         gin.H{"currency": "CNY", "value": created.AmountCNY},
		"credit":         gin.H{"currency": "CNY", "value": decimal.NewFromInt(created.TopUp.Amount).StringFixed(2), "quota": quota},
	})
}

func resumeBeefTVWeChatNativeCheckout(c *gin.Context, origin string, existing *model.TopUp) {
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !operation_setting.IsWeChatNativeTradeNo(existing.TradeNo) || !desktopWeChatNativeAllowed(c, existing.UserId) || !cfg.Configured() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "当前订单暂不支持继续付款"})
		return
	}
	now := time.Now().Unix()
	expiresAt := enterpriseWeChatOrderExpiry(existing)
	codeURL := strings.TrimSpace(existing.PaymentCodeURL)
	if !strings.HasPrefix(codeURL, "weixin://wxpay/") || expiresAt.IsZero() || expiresAt.Unix() <= now {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "二维码已过期，请重新发起充值"})
		return
	}
	launchURL, err := buildEnterpriseWeChatLaunchURL(origin, existing, now)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "二维码已过期，请重新发起充值"})
		return
	}
	quota := decimal.NewFromInt(existing.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	common.ApiSuccess(c, gin.H{
		"checkout_url":   launchURL,
		"trade_no":       existing.TradeNo,
		"payment_method": "wxpay",
		"qr_code_url":    codeURL,
		"qr_expires_at":  expiresAt.In(enterpriseWeChatLaunchBeijingZone).Format(time.RFC3339),
		"amount":         gin.H{"currency": "CNY", "value": fmt.Sprintf("%.2f", existing.Money)},
		"credit":         gin.H{"currency": "CNY", "value": decimal.NewFromInt(existing.Amount).StringFixed(2), "quota": quota},
	})
}

func createBeefTVAlipayDirectCheckout(c *gin.Context, userID int, origin string, req beefTVTopUpCheckoutRequest) {
	site := middleware.GetSiteContext(c)
	created, errStatus, errMsg := createAlipayDirectOrder(site, userID, req.Amount, alipayDesktopInlineQRWidth)
	if errStatus != 0 {
		c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		return
	}
	launchURL, err := buildEnterpriseAlipayLaunchURL(origin, created.TopUp, time.Now().Unix())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "生成付款入口失败，请稍后重试"})
		return
	}
	quota := decimal.NewFromInt(created.TopUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	resp := gin.H{
		"checkout_url":   launchURL,
		"trade_no":       created.TopUp.TradeNo,
		"payment_method": "alipay",
		"qr_expires_at":  created.Form.ExpiresAt.In(enterpriseWeChatLaunchBeijingZone).Format(time.RFC3339),
		"amount":         gin.H{"currency": "CNY", "value": created.AmountCNY},
		"credit":         gin.H{"currency": "CNY", "value": decimal.NewFromInt(created.TopUp.Amount).StringFixed(2), "quota": quota},
	}
	if created.QRForm != nil {
		resp["qr_embed"] = gin.H{
			"action_url": created.QRForm.ActionURL,
			"fields":     created.QRForm.Fields,
		}
	}
	common.ApiSuccess(c, resp)
}

func resumeBeefTVAlipayDirectCheckout(c *gin.Context, origin string, existing *model.TopUp) {
	cfg := operation_setting.GetAlipayDirectConfig()
	// Allow resuming an already-created pending unexpired order even after
	// rollout mode is switched off so in-flight desktop orders are not stranded.
	if !operation_setting.IsAlipayDirectTradeNo(existing.TradeNo) || middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise || !cfg.Configured() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "当前订单暂不支持继续付款"})
		return
	}
	now := time.Now().Unix()
	expiresAt := enterpriseAlipayOrderExpiry(existing)
	if expiresAt.IsZero() || expiresAt.Unix() <= now {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "支付链接已过期，请重新发起充值"})
		return
	}
	launchURL, err := buildEnterpriseAlipayLaunchURL(origin, existing, now)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "支付链接已过期，请重新发起充值"})
		return
	}
	orderSite := service.SiteContextForTopUp(existing)
	brand := orderSite.Brand
	if brand == "" {
		brand = middleware.GetSiteContext(c).Brand
	}
	qrForm, qrErr := buildAlipayDirectQREmbedForm(cfg, brand, existing, expiresAt, alipayDesktopInlineQRWidth)
	if qrErr != nil {
		log.Printf("beeftv alipay resume 构建内嵌二维码失败: trade_no=%s err=%v", existing.TradeNo, qrErr)
	}
	quota := decimal.NewFromInt(existing.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	resp := gin.H{
		"checkout_url":   launchURL,
		"trade_no":       existing.TradeNo,
		"payment_method": "alipay",
		"qr_expires_at":  expiresAt.In(enterpriseWeChatLaunchBeijingZone).Format(time.RFC3339),
		"amount":         gin.H{"currency": "CNY", "value": fmt.Sprintf("%.2f", existing.Money)},
		"credit":         gin.H{"currency": "CNY", "value": decimal.NewFromInt(existing.Amount).StringFixed(2), "quota": quota},
	}
	if qrForm != nil {
		resp["qr_embed"] = gin.H{
			"action_url": qrForm.ActionURL,
			"fields":     qrForm.Fields,
		}
	}
	common.ApiSuccess(c, resp)
}

func createBeefTVEpayCheckout(c *gin.Context, userID int, method string, req beefTVTopUpCheckoutRequest) {
	site := middleware.GetSiteContext(c)
	origin := strings.TrimRight(strings.TrimSpace(site.AppOrigin), "/")
	if origin == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "充值服务地址未就绪"})
		return
	}
	if trimmedTradeNo := strings.TrimSpace(req.TradeNo); trimmedTradeNo != "" {
		var existing model.TopUp
		if err := model.DB.Where("trade_no = ? AND user_id = ?", trimmedTradeNo, userID).First(&existing).Error; err != nil || existing.WalletMarket() != model.WalletMarketEnterprise {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
			return
		}
		if existing.Status != common.TopUpStatusPending {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "订单状态已更新，请刷新查看"})
			return
		}
		if existing.PaymentMethod == PaymentMethodWeChatNative {
			if method != "wxpay" {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "当前订单暂不支持继续付款"})
				return
			}
			resumeBeefTVWeChatNativeCheckout(c, origin, &existing)
			return
		}
		if existing.PaymentMethod == PaymentMethodAlipayDirect {
			if method != "alipay" {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "当前订单暂不支持继续付款"})
				return
			}
			resumeBeefTVAlipayDirectCheckout(c, origin, &existing)
			return
		}
		allowed := epayGatewayConfigured() && operation_setting.IsEpayTopupPaymentMethodAllowed(existing.PaymentMethod, existing.UserId)
		if operation_setting.IsZpayTradeNo(existing.TradeNo) {
			allowed = zpayDesktopMethodAllowed(c, existing.UserId, existing.PaymentMethod)
		}
		if !isReconciliableEpayMethod(existing.PaymentMethod) || !allowed {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "当前订单暂不支持继续付款"})
			return
		}
		orderCtx := service.SiteContextForTopUp(&existing)
		returnOrigin := strings.TrimRight(orderCtx.AppOrigin, "/")
		if returnOrigin == "" {
			returnOrigin = origin
		}
		if _, _, err := epayCheckout(existing.TradeNo, existing.PaymentMethod, enterpriseEpayProductName(existing.Amount, operation_setting.IsZpayTradeNo(existing.TradeNo), orderCtx.Brand), existing.Money, returnOrigin); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
			return
		}
		launchURL, err := buildEnterpriseEpayLaunchURL(origin, &existing, time.Now().Unix()+enterpriseTopUpLaunchTTLSec)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "生成付款入口失败，请稍后重试"})
			return
		}
		quota := decimal.NewFromInt(existing.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
		common.ApiSuccess(c, gin.H{
			"checkout_url":   launchURL,
			"trade_no":       existing.TradeNo,
			"payment_method": existing.PaymentMethod,
			"amount":         gin.H{"currency": "CNY", "value": fmt.Sprintf("%.2f", existing.Money)},
			"credit":         gin.H{"currency": "CNY", "value": decimal.NewFromInt(existing.Amount).StringFixed(2), "quota": quota},
		})
		return
	}

	if method == "wxpay" && desktopWeChatNativeAllowed(c, userID) {
		createBeefTVWeChatNativeCheckout(c, userID, origin, req)
		return
	}
	if method == "alipay" && desktopAlipayDirectAllowed(c, userID) {
		createBeefTVAlipayDirectCheckout(c, userID, origin, req)
		return
	}

	if !desktopCNYMethodAllowed(c, userID, method) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "当前支付方式暂不可用"})
		return
	}
	zpay := zpayDesktopMethodAllowed(c, userID, method)
	minimum := int64(operation_setting.MinTopUp)
	if minimum < 1 {
		minimum = 1
	}
	if req.Amount < minimum {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": fmt.Sprintf("充值金额不能小于 %d 元", minimum)})
		return
	}
	if req.Amount > MaxSingleTopupAmount {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": fmt.Sprintf("单次充值不能超过 %d 元", MaxSingleTopupAmount)})
		return
	}
	payMoney := enterprisePayMoney(req.Amount)
	if payMoney < 0.01 || payMoney > 1_000_000 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "充值金额异常，请稍后重试"})
		return
	}
	tradeNo := fmt.Sprintf("USR%dNO%s%d", userID, common.GetRandomString(6), time.Now().Unix())
	if zpay {
		tradeNo = newZpayTradeNo(false)
	}
	productName := enterpriseEpayProductName(req.Amount, zpay, site.Brand)
	if _, _, err := epayCheckout(tradeNo, method, productName, payMoney, origin); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	topUp := &model.TopUp{
		UserId:        userID,
		Amount:        req.Amount,
		Money:         payMoney,
		TradeNo:       tradeNo,
		PaymentMethod: method,
		CreateTime:    time.Now().Unix(),
		Status:        common.TopUpStatusPending,
		EntryHost:     site.EntryHost,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
	}
	if err := model.CreateTopUpWithSupplyPackLimit(topUp); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建充值订单失败，请稍后重试"})
		return
	}
	launchURL, err := buildEnterpriseEpayLaunchURL(origin, topUp, time.Now().Unix()+enterpriseTopUpLaunchTTLSec)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "生成付款入口失败，请稍后重试"})
		return
	}
	quota := decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	common.ApiSuccess(c, gin.H{
		"checkout_url":   launchURL,
		"trade_no":       topUp.TradeNo,
		"payment_method": method,
		"amount":         gin.H{"currency": "CNY", "value": fmt.Sprintf("%.2f", payMoney)},
		"credit":         gin.H{"currency": "CNY", "value": decimal.NewFromInt(topUp.Amount).StringFixed(2), "quota": quota},
	})
}

func deriveLaunchKey(domain, rawSecret string) ([]byte, error) {
	if strings.TrimSpace(rawSecret) == "" {
		return nil, errors.New("launch secret not configured")
	}
	secret := rawSecret
	if common.CryptoSecretConfigured && strings.TrimSpace(common.CryptoSecret) != "" {
		secret = common.CryptoSecret + "|" + rawSecret
	}
	sum := sha256.Sum256([]byte(domain + ":" + secret))
	return sum[:], nil
}

func signEnterpriseEpayLaunch(order *model.TopUp, exp int64) (string, error) {
	if order == nil || strings.TrimSpace(order.TradeNo) == "" {
		return "", errors.New("invalid order")
	}
	provider := epayProviderForOrder(order.TradeNo)
	key, err := deriveLaunchKey("beeftv-enterprise-epay-launch-v1", provider.Key)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s|%d|%d|%d|%s|%.2f", order.TradeNo, order.UserId, order.CreateTime, exp, order.PaymentMethod, order.Money)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func signEnterpriseCardLaunch(order *model.TopUp, payment *model.PaymentTransaction, exp int64) (string, error) {
	if order == nil || payment == nil || strings.TrimSpace(order.TradeNo) == "" {
		return "", errors.New("invalid card order")
	}
	config, _, ready := enterpriseCardConfiguration()
	if !ready {
		return "", errors.New("card provider not configured")
	}
	key, err := deriveLaunchKey("beeftv-enterprise-card-launch-v1", config.MerchantAPIKey)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s|%d|%d|%d|%s|%d|%s", order.TradeNo, order.UserId, order.CreateTime, exp, order.PaymentMethod, payment.PaymentAmountMinor, payment.ProviderProductID)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func formatEnterpriseTopUpLaunchURL(origin, tradeNo string, exp int64, sig string) string {
	query := url.Values{
		"trade_no": {tradeNo},
		"exp":      {strconv.FormatInt(exp, 10)},
		"sig":      {sig},
	}
	return strings.TrimRight(origin, "/") + enterpriseTopUpLaunchPath + "?" + query.Encode()
}

func buildEnterpriseEpayLaunchURL(origin string, order *model.TopUp, exp int64) (string, error) {
	sig, err := signEnterpriseEpayLaunch(order, exp)
	if err != nil {
		return "", err
	}
	return formatEnterpriseTopUpLaunchURL(origin, order.TradeNo, exp, sig), nil
}

func buildEnterpriseCardLaunchURL(origin string, order *model.TopUp, payment *model.PaymentTransaction, exp int64) (string, error) {
	sig, err := signEnterpriseCardLaunch(order, payment, exp)
	if err != nil {
		return "", err
	}
	return formatEnterpriseTopUpLaunchURL(origin, order.TradeNo, exp, sig), nil
}

func rejectInvalidTopUpLaunch(c *gin.Context, alertReason string) {
	if alertReason != "" {
		common.SecurityAlert("beeftv_topup_launch_invalid", fmt.Sprintf("ip=%s reason=%s", c.ClientIP(), alertReason))
	}
	c.String(http.StatusForbidden, "支付链接无效，请返回应用重新发起充值。")
}

func LaunchEnterpriseTopUp(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Frame-Options", "DENY")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; form-action https: http:; base-uri 'none'; frame-ancestors 'none'")

	site := middleware.GetSiteContext(c)
	if site.Market != service.SiteMarketEnterprise {
		c.String(http.StatusNotFound, "页面不存在")
		return
	}
	tradeNo := strings.TrimSpace(c.Query("trade_no"))
	expRaw := strings.TrimSpace(c.Query("exp"))
	sigHex := strings.TrimSpace(c.Query("sig"))
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	now := time.Now().Unix()
	if tradeNo == "" || sigHex == "" || err != nil || exp < now || exp > now+enterpriseTopUpLaunchMaxSkew {
		c.String(http.StatusBadRequest, "支付链接已过期，请返回应用重新发起充值。")
		return
	}
	suppliedBytes, hexErr := hex.DecodeString(sigHex)
	if hexErr != nil || len(suppliedBytes) != sha256.Size {
		rejectInvalidTopUpLaunch(c, "malformed_sig")
		return
	}

	var order model.TopUp
	if err := model.DB.Where("trade_no = ?", tradeNo).First(&order).Error; err != nil || order.WalletMarket() != model.WalletMarketEnterprise {
		rejectInvalidTopUpLaunch(c, "unknown_or_wrong_market")
		return
	}

	orderSite := service.SiteContextForTopUp(&order)
	returnOrigin := strings.TrimRight(orderSite.AppOrigin, "/")
	if returnOrigin == "" {
		returnOrigin = strings.TrimRight(site.AppOrigin, "/")
	}

	if order.PaymentMethod == "anyway" {
		if order.ProductType != model.TopUpProductTypeEnterpriseCredit || order.ProductKey != model.EnterpriseCardCreditProductID {
			rejectInvalidTopUpLaunch(c, "invalid_card_product")
			return
		}
		var payment model.PaymentTransaction
		if err := model.DB.Where("top_up_id = ? AND market = ? AND provider = ?", order.Id, model.WalletMarketEnterprise, "anyway").First(&payment).Error; err != nil {
			rejectInvalidTopUpLaunch(c, "missing_card_tx")
			return
		}
		expectedHex, signErr := signEnterpriseCardLaunch(&order, &payment, exp)
		if signErr != nil {
			c.String(http.StatusServiceUnavailable, "支付渠道暂不可用，请稍后重试。")
			return
		}
		expectedBytes, _ := hex.DecodeString(expectedHex)
		if !hmac.Equal(suppliedBytes, expectedBytes) {
			rejectInvalidTopUpLaunch(c, "card_sig_mismatch")
			return
		}
		if order.Status != common.TopUpStatusPending || payment.Status != model.PaymentStatusPending {
			c.Redirect(http.StatusSeeOther, returnOrigin+"/console/topup?order_id="+url.QueryEscape(order.TradeNo))
			return
		}
		config, _, ready := enterpriseCardConfiguration()
		if !ready {
			c.String(http.StatusServiceUnavailable, "银行卡付款暂不可用，请稍后重试。")
			return
		}
		session, sessionErr := enterpriseCardSession(c, &payment, &order, config)
		if sessionErr != nil || session.Status != "CREATED" || strings.TrimSpace(session.URL) == "" {
			c.String(http.StatusBadGateway, "暂时无法打开银行卡收银台，请返回应用重试。")
			return
		}
		parsedCardURL, parseErr := url.Parse(strings.TrimSpace(session.URL))
		if parseErr != nil || parsedCardURL.Scheme != "https" || parsedCardURL.Host == "" || parsedCardURL.User != nil {
			c.String(http.StatusBadGateway, "支付网关地址无效。")
			return
		}
		c.Redirect(http.StatusSeeOther, parsedCardURL.String())
		return
	}

	if order.PaymentMethod == PaymentMethodWeChatNative {
		handleEnterpriseWeChatLaunch(c, site, orderSite, &order, exp, suppliedBytes)
		return
	}
	if order.PaymentMethod == PaymentMethodAlipayDirect {
		handleEnterpriseAlipayLaunch(c, site, orderSite, returnOrigin, &order, exp, suppliedBytes)
		return
	}

	if !isReconciliableEpayMethod(order.PaymentMethod) {
		rejectInvalidTopUpLaunch(c, "unsupported_method")
		return
	}
	expectedHex, signErr := signEnterpriseEpayLaunch(&order, exp)
	if signErr != nil {
		c.String(http.StatusServiceUnavailable, "支付渠道暂不可用，请稍后重试。")
		return
	}
	expectedBytes, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(suppliedBytes, expectedBytes) {
		rejectInvalidTopUpLaunch(c, "epay_sig_mismatch")
		return
	}
	if order.Status != common.TopUpStatusPending {
		c.Redirect(http.StatusSeeOther, returnOrigin+"/console/topup?order_id="+url.QueryEscape(order.TradeNo))
		return
	}
	allowed := epayGatewayConfigured() && operation_setting.IsEpayTopupPaymentMethodAllowed(order.PaymentMethod, order.UserId)
	if operation_setting.IsZpayTradeNo(order.TradeNo) {
		allowed = zpayDesktopMethodAllowed(c, order.UserId, order.PaymentMethod)
	}
	if !allowed {
		c.String(http.StatusBadRequest, "当前支付方式暂不可用，请返回应用重新选择。")
		return
	}
	brand := orderSite.Brand
	if brand == "" {
		brand = site.Brand
	}
	productName := enterpriseEpayProductName(order.Amount, operation_setting.IsZpayTradeNo(order.TradeNo), brand)
	uri, params, err := epayCheckout(order.TradeNo, order.PaymentMethod, productName, order.Money, returnOrigin)
	if err != nil {
		c.String(http.StatusBadGateway, "拉起支付收银台失败，请稍后重试。")
		return
	}
	parsedURI, parseErr := url.Parse(uri)
	if parseErr != nil || (parsedURI.Scheme != "https" && parsedURI.Scheme != "http") || parsedURI.Host == "" {
		c.String(http.StatusBadGateway, "支付网关地址无效。")
		return
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := make([]epayLaunchField, 0, len(keys))
	for _, k := range keys {
		fields = append(fields, epayLaunchField{Name: k, Value: params[k]})
	}
	var buf bytes.Buffer
	if err := enterpriseEpayLaunchTemplate.Execute(&buf, struct {
		Action string
		Fields []epayLaunchField
	}{
		Action: parsedURI.String(),
		Fields: fields,
	}); err != nil {
		c.String(http.StatusInternalServerError, "渲染支付页面失败。")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

// GetBeefTVTopUpStatus returns read-only order status and latest enterprise
// wallet balance for an owned BeefTV desktop top-up order without triggering
// upstream payment gateway queries or consuming the reconcile rate budget.
// Route: GET /v1/beeftv/topup/status (TokenAuth + DesktopTopUpStatusRateLimit)
func GetBeefTVTopUpStatus(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, _, user, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	tradeNo := strings.TrimSpace(c.Query("trade_no"))
	if tradeNo == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "充值订单号不能为空"})
		return
	}
	var order model.TopUp
	dbErr := model.DB.Where("trade_no = ? AND user_id = ?", tradeNo, user.Id).First(&order).Error
	if dbErr != nil {
		if errors.Is(dbErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
			return
		}
		log.Printf("beeftv topup status 查询订单失败: trade_no=%s user_id=%d err=%v", tradeNo, user.Id, dbErr)
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "查询订单状态暂不可用，请稍后重试"})
		return
	}
	if order.WalletMarket() != model.WalletMarketEnterprise {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
		return
	}
	payload := gin.H{
		"trade_no": order.TradeNo,
		"status":   order.Status,
		"settled":  order.Status == common.TopUpStatusSuccess,
	}
	appendBeefTVWalletFields(payload, user.Id)
	common.ApiSuccess(c, payload)
}

func ReconcileBeefTVTopUp(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, _, user, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	var req struct {
		TradeNo string `json:"trade_no"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TradeNo) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "充值订单号不能为空"})
		return
	}
	tradeNo := strings.TrimSpace(req.TradeNo)
	loadOrder := func() (model.TopUp, bool) {
		var item model.TopUp
		if err := model.DB.Where("trade_no = ? AND user_id = ?", tradeNo, user.Id).First(&item).Error; err != nil || item.WalletMarket() != model.WalletMarketEnterprise {
			return model.TopUp{}, false
		}
		return item, true
	}
	order, exists := loadOrder()
	if !exists {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
		return
	}
	if serveDesktopTopUpReconcileCacheIfPending(c, user.Id, order) {
		return
	}
	if order.Status == common.TopUpStatusPending {
		release, waited, ctxErr := acquireDesktopTopUpReconcileFlight(c.Request.Context(), order)
		if ctxErr != nil {
			return
		}
		defer release()
		if waited {
			order, exists = loadOrder()
			if !exists {
				c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
				return
			}
			if serveDesktopTopUpReconcileCacheIfPending(c, user.Id, order) {
				return
			}
		}
	}
	if order.PaymentMethod == "anyway" {
		reconcileBeefTVCardOrder(c, user.Id, tradeNo)
		return
	}
	if order.PaymentMethod == PaymentMethodWeChatNative {
		reconcileBeefTVWeChatNativeOrder(c, user.Id, &order)
		return
	}
	if order.PaymentMethod == PaymentMethodAlipayDirect {
		reconcileBeefTVAlipayDirectOrder(c, user.Id, &order)
		return
	}
	reconcileBeefTVEpayOrder(c, user.Id, &order)
}

func reconcileBeefTVAlipayDirectOrder(c *gin.Context, userID int, order *model.TopUp) {
	outcome, errStatus, errMsg := reconcileAlipayDirectOrder(c.Request.Context(), order)
	if errStatus != 0 {
		if errStatus != http.StatusBadRequest && errStatus != http.StatusNotFound {
			storeDesktopTopUpReconcileTransientErrorCache(*order, errStatus, errMsg)
		}
		if errStatus == http.StatusOK {
			common.ApiErrorMsg(c, errMsg)
		} else {
			c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		}
		return
	}
	payload := outcome.toPayload(true)
	storeDesktopTopUpReconcilePendingCache(*order, payload)
	appendBeefTVWalletFields(payload, userID)
	common.ApiSuccess(c, payload)
}

func reconcileBeefTVWeChatNativeOrder(c *gin.Context, userID int, order *model.TopUp) {
	outcome, errStatus, errMsg := reconcileWeChatNativeOrder(c.Request.Context(), order)
	if errStatus != 0 {
		if errStatus != http.StatusBadRequest && errStatus != http.StatusNotFound {
			storeDesktopTopUpReconcileTransientErrorCache(*order, errStatus, errMsg)
		}
		if errStatus == http.StatusOK {
			common.ApiErrorMsg(c, errMsg)
		} else {
			c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		}
		return
	}
	payload := outcome.toPayload(true)
	storeDesktopTopUpReconcilePendingCache(*order, payload)
	appendBeefTVWalletFields(payload, userID)
	common.ApiSuccess(c, payload)
}

func reconcileBeefTVCardOrder(c *gin.Context, userID int, tradeNo string) {
	payment, order := ownedEnterpriseCardOrder(c, tradeNo)
	if order == nil || order.UserId != userID {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
		return
	}
	respond := func(payload gin.H) {
		storeDesktopTopUpReconcilePendingCache(*order, payload)
		appendBeefTVWalletFields(payload, userID)
		common.ApiSuccess(c, payload)
	}
	if order.Status != common.TopUpStatusPending {
		respond(gin.H{
			"status":   order.Status,
			"credited": false,
			"settled":  order.Status == common.TopUpStatusSuccess,
		})
		return
	}
	if payment.ProviderCheckoutID == "" {
		respond(gin.H{"status": common.TopUpStatusPending, "credited": false, "settled": false, "retry_after": 20, "message": "付款页尚未确认，可从原订单继续付款；如已扣款，请勿重复支付。"})
		return
	}
	config := setting.GetGlobalAnywayConfiguration()
	session, err := enterpriseCardSession(c, payment, order, config)
	if err != nil {
		msg := "暂时无法确认付款，请勿重复支付，稍后可重试查询"
		storeDesktopTopUpReconcileTransientErrorCache(*order, http.StatusOK, msg)
		common.ApiErrorMsg(c, msg)
		return
	}
	if session.OrderID == "" {
		status := common.TopUpStatusPending
		if session.Status == "EXPIRED" || session.Status == "FAILED" {
			if _, err = model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{
				EventID:       "session_terminal_" + session.ID,
				EventType:     "checkout." + strings.ToLower(session.Status),
				ReferenceID:   order.TradeNo,
				PayloadDigest: common.Sha256([]byte(session.ID + session.Status)),
			}); err != nil {
				common.ApiError(c, err)
				return
			}
			status = common.TopUpStatusExpired
		}
		respond(gin.H{"status": status, "credited": false, "settled": false, "retry_after": 20, "message": "等待银行卡支付确认。如已扣款，请勿重复付款，可凭订单号联系支持。"})
		return
	}
	verified, err := getAnywayOrder(session.OrderID, config)
	if err != nil {
		msg := "暂时无法确认付款，请稍后重试"
		storeDesktopTopUpReconcileTransientErrorCache(*order, http.StatusOK, msg)
		common.ApiErrorMsg(c, msg)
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
		if _, err := model.ApplyAnywayPaymentFailureEvent(model.AnywayPaymentEventInput{
			EventID:         "reconcile_failed_" + verified.OrderID,
			EventType:       "order.failed",
			ReferenceID:     order.TradeNo,
			ProviderOrderID: verified.OrderID,
			PayloadDigest:   common.Sha256([]byte(verified.OrderID + verified.Status)),
		}); err != nil {
			common.ApiError(c, err)
			return
		}
		respond(gin.H{"status": common.TopUpStatusExpired, "credited": false, "settled": false})
		return
	}
	if !strings.EqualFold(verified.Status, "PAID") {
		respond(gin.H{"status": common.TopUpStatusPending, "credited": false, "settled": false, "retry_after": 20, "message": "等待银行卡支付确认。如已扣款，请勿重复付款。"})
		return
	}
	digest, _ := common.Marshal(verified)
	credited, _, err := applyVerifiedAnywayOrder(verified, config, "reconcile_"+verified.OrderID, "order.paid", common.Sha256(digest))
	if err != nil {
		common.ApiErrorMsg(c, "付款尚未确认，请勿重复付款，可联系支持核查")
		return
	}
	queueGlobalTopUpReceipt(credited, order.TradeNo)
	respond(gin.H{"status": common.TopUpStatusSuccess, "credited": credited, "settled": true})
}

func reconcileBeefTVEpayOrder(c *gin.Context, userID int, order *model.TopUp) {
	respond := func(payload gin.H) {
		storeDesktopTopUpReconcilePendingCache(*order, payload)
		appendBeefTVWalletFields(payload, userID)
		common.ApiSuccess(c, payload)
	}
	if order.Status == common.TopUpStatusSuccess {
		respond(gin.H{"status": common.TopUpStatusSuccess, "credited": false, "settled": true})
		return
	}
	if order.Status != common.TopUpStatusPending || !isReconciliableEpayMethod(order.PaymentMethod) {
		common.ApiErrorMsg(c, "当前订单不支持查询支付结果")
		return
	}
	queryContext, cancel := context.WithTimeout(c.Request.Context(), epayOrderQueryTimeout)
	defer cancel()
	result, err := queryEpayOrder(queryContext, order.TradeNo)
	if err != nil {
		log.Printf("beeftv epay 查单失败: trade_no=%s user_id=%d err=%v", order.TradeNo, userID, err)
		msg := "查询支付结果失败，请稍后重试"
		storeDesktopTopUpReconcileTransientErrorCache(*order, http.StatusOK, msg)
		common.ApiErrorMsg(c, msg)
		return
	}
	if result.Code != 1 || result.Status != 1 {
		respond(gin.H{
			"status":      common.TopUpStatusPending,
			"credited":    false,
			"settled":     false,
			"retry_after": 20,
		})
		return
	}
	if err := validateQueriedEpayOrder(result, order); err != nil {
		log.Printf("beeftv epay 查单校验失败: trade_no=%s user_id=%d err=%v", order.TradeNo, userID, err)
		common.SecurityAlert("epay_reconcile_mismatch", fmt.Sprintf("user_id=%d", userID))
		common.ApiErrorMsg(c, "支付结果校验失败，请联系管理员")
		return
	}
	LockOrder(order.TradeNo)
	defer UnlockOrder(order.TradeNo)
	_, transitioned, err := completeEpayTopUp(order.TradeNo, result.Type, result.Money, userID)
	if err != nil {
		log.Printf("beeftv epay 查单入账失败: trade_no=%s user_id=%d err=%v", order.TradeNo, userID, err)
		common.ApiErrorMsg(c, "确认支付后入账失败，请联系管理员")
		return
	}
	respond(gin.H{"status": common.TopUpStatusSuccess, "credited": transitioned, "settled": true})
}
