package controller

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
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
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	PaymentMethodAlipayDirect          = "alipay_direct"
	alipayDirectRequestTimeout         = 10 * time.Second
	alipayDirectNotifyMaxBytes         = 1 << 20
	alipayDirectTradeNoMaxLength       = 32
	alipayDirectReconcileRetryAfterSec = 20
	enterpriseAlipayLaunchDomain       = "beeftv-enterprise-alipay-launch-v1"
	alipayWebInlineQRWidth             = 192
	alipayDesktopInlineQRWidth         = 184
)

const alipayIframeReturnSuccessHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>付款成功</title>
<style>
html,body{margin:0;height:100%;background:#ffffff;color:#111827;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif}
main{height:100%;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:8px;padding:12px;box-sizing:border-box;text-align:center}
.check{width:40px;height:40px;border-radius:999px;background:#e8f7ef;color:#07a85a;display:flex;align-items:center;justify-content:center;font-size:22px;font-weight:700;line-height:1}
strong{font-size:15px;font-weight:600}
p{margin:0;font-size:12px;line-height:1.45;color:#4b5563}
</style>
</head>
<body>
<main>
<div class="check" aria-hidden="true">&#10003;</div>
<strong>付款成功</strong>
<p>余额正在自动同步</p>
</main>
</body>
</html>`

const alipayIframeReturnUpdatedHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>订单状态已更新</title>
<style>
html,body{margin:0;height:100%;background:#ffffff;color:#111827;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif}
main{height:100%;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:8px;padding:12px;box-sizing:border-box;text-align:center}
strong{font-size:15px;font-weight:600}
p{margin:0;font-size:12px;line-height:1.45;color:#4b5563}
</style>
</head>
<body>
<main>
<strong>订单状态已更新</strong>
<p>请返回账户中心查看最新状态</p>
</main>
</body>
</html>`

func appendAlipayReturnEmbedMarker(rawReturnURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawReturnURL))
	if err != nil {
		return "", err
	}
	trimmedPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(trimmedPath, "/embed") {
		u.Path = trimmedPath + "/embed"
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

var newAlipayDirectClient = service.NewAlipayDirectClient

func alipayDirectOrderSubject(brand string) string {
	if brand == "beeftv" {
		return "BeefTV 创作额度充值"
	}
	return "BeefAPI API服务额度充值"
}

type alipayDirectCreatedOrder struct {
	TopUp     *model.TopUp
	Form      *service.AlipayPagePayForm
	QRForm    *service.AlipayPagePayForm
	AmountCNY string
}

func buildAlipayDirectQREmbedForm(cfg operation_setting.AlipayDirectConfig, brand string, order *model.TopUp, expiresAt time.Time, qrWidth int) (*service.AlipayPagePayForm, error) {
	if order == nil {
		return nil, errors.New("missing alipay order")
	}
	totalCents, err := wechatOrderMoneyToCents(order.Money)
	if err != nil || totalCents <= 0 {
		return nil, errors.New("invalid alipay order amount")
	}
	baseReturnURL, err := cfg.ResolveReturnURL(service.GetCallbackAddress())
	if err != nil {
		return nil, err
	}
	embedReturnURL, err := appendAlipayReturnEmbedMarker(baseReturnURL)
	if err != nil {
		return nil, err
	}
	client, err := newAlipayDirectClient(cfg)
	if err != nil {
		return nil, err
	}
	return client.BuildPagePayForm(service.AlipayPagePayRequest{
		OutTradeNo:  order.TradeNo,
		Subject:     alipayDirectOrderSubject(brand),
		TotalCents:  totalCents,
		ReturnURL:   embedReturnURL,
		TimeExpire:  expiresAt,
		QRPayMode:   service.AlipayQRPayModeCustom,
		QRCodeWidth: qrWidth,
	})
}

func newAlipayDirectTradeNo() (string, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 36)
	randLen := 18
	if maxRand := alipayDirectTradeNoMaxLength - len("ALT") - len(ts); randLen > maxRand {
		randLen = maxRand
	}
	if randLen < 10 {
		return "", errors.New("insufficient alipay trade number length")
	}
	randomPart, err := cryptoRandomAlphanumeric(randLen)
	if err != nil {
		return "", err
	}
	tradeNo := "ALT" + randomPart + ts
	if !operation_setting.IsAlipayDirectTradeNo(tradeNo) {
		return "", errors.New("generated invalid alipay trade number")
	}
	return tradeNo, nil
}

func enterpriseAlipayOrderExpiry(order *model.TopUp) time.Time {
	if order == nil {
		return time.Time{}
	}
	if order.PaymentCodeExpiresAt > 0 {
		return time.Unix(order.PaymentCodeExpiresAt, 0)
	}
	if order.CreateTime > 0 {
		return time.Unix(order.CreateTime, 0).Add(service.AlipayDefaultOrderExpiry)
	}
	return time.Time{}
}

func enterpriseAlipayLaunchExp(order *model.TopUp, now int64) (int64, error) {
	expiry := enterpriseAlipayOrderExpiry(order)
	if expiry.IsZero() {
		return 0, errors.New("alipay order expiry missing")
	}
	exp := expiry.Unix()
	if maxExp := now + enterpriseTopUpLaunchMaxSkew; exp > maxExp {
		exp = maxExp
	}
	if exp <= now {
		return 0, errors.New("alipay order already expired")
	}
	return exp, nil
}

func signEnterpriseAlipayLaunch(order *model.TopUp, exp int64) (string, error) {
	if order == nil || !operation_setting.IsAlipayDirectTradeNo(order.TradeNo) {
		return "", errors.New("invalid alipay direct order")
	}
	cfg := operation_setting.GetAlipayDirectConfig()
	if !cfg.Configured() {
		return "", errors.New("alipay direct launch secret not configured")
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(cfg.PrivateKey)
	if err != nil {
		return "", errors.New("marshal alipay launch key failed")
	}
	privDigest := sha256.Sum256(privDER)
	key, err := deriveLaunchKey(enterpriseAlipayLaunchDomain, hex.EncodeToString(privDigest[:]))
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s|%d|%d|%d|%s|%.2f", order.TradeNo, order.UserId, order.CreateTime, exp, order.PaymentMethod, order.Money)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func buildEnterpriseAlipayLaunchURL(origin string, order *model.TopUp, now int64) (string, error) {
	exp, err := enterpriseAlipayLaunchExp(order, now)
	if err != nil {
		return "", err
	}
	sig, err := signEnterpriseAlipayLaunch(order, exp)
	if err != nil {
		return "", err
	}
	return formatEnterpriseTopUpLaunchURL(origin, order.TradeNo, exp, sig), nil
}

// createAlipayDirectOrder validates eligibility and amount, signs an Alipay PC
// web checkout form (alipay.trade.page.pay) and its embedded QR variant
// (qr_pay_mode="4"), and persists a pending enterprise credit TopUp order.
// Shared by web and desktop checkout handlers.
func createAlipayDirectOrder(site service.SiteContext, userID int, amount int64, qrWidth int) (*alipayDirectCreatedOrder, int, string) {
	cfg := operation_setting.GetAlipayDirectConfig()
	if !cfg.Configured() {
		return nil, http.StatusServiceUnavailable, "支付宝支付暂不可用，请稍后重试"
	}
	if !cfg.AllowsUser(userID) {
		return nil, http.StatusForbidden, "当前账号暂未开通该支付方式"
	}
	notifyURL, err := cfg.ResolveNotifyURL(service.GetCallbackAddress())
	if err != nil {
		log.Printf("alipay direct 回调地址配置无效: user_id=%d err=%v", userID, err)
		return nil, http.StatusServiceUnavailable, "支付宝回调配置异常，请联系管理员"
	}
	returnURL, err := cfg.ResolveReturnURL(service.GetCallbackAddress())
	if err != nil {
		log.Printf("alipay direct 返回地址配置无效: user_id=%d err=%v", userID, err)
		return nil, http.StatusServiceUnavailable, "支付宝返回地址配置异常，请联系管理员"
	}

	minTopUp := int64(cfg.EffectiveMinTopUp())
	if amount < minTopUp {
		return nil, http.StatusBadRequest, fmt.Sprintf("充值金额不能小于 %d 元", minTopUp)
	}
	if amount > MaxSingleTopupAmount {
		return nil, http.StatusBadRequest, fmt.Sprintf("单次充值不能超过 %d 元", MaxSingleTopupAmount)
	}
	if msg := validateDirectPaymentTopUpAmount(PaymentMethodAlipayDirect, amount, minTopUp); msg != "" {
		return nil, http.StatusBadRequest, msg
	}
	if math.IsNaN(operation_setting.Price) || math.IsInf(operation_setting.Price, 0) || operation_setting.Price <= 0 {
		return nil, http.StatusServiceUnavailable, "充值价格配置异常，请联系管理员"
	}

	payMoneyDecimal := decimal.NewFromInt(amount).Mul(decimal.NewFromFloat(operation_setting.Price)).Round(2)
	payMoney := payMoneyDecimal.InexactFloat64()
	if payMoney < 0.01 {
		return nil, http.StatusBadRequest, "充值金额过低"
	}
	if payMoney > 1_000_000 {
		return nil, http.StatusBadRequest, "充值金额异常，请联系管理员"
	}
	totalCents := payMoneyDecimal.Mul(decimal.NewFromInt(100)).IntPart()
	if totalCents <= 0 {
		return nil, http.StatusBadRequest, "充值金额过低"
	}
	amountCNY := payMoneyDecimal.StringFixed(2)

	client, err := newAlipayDirectClient(cfg)
	if err != nil {
		return nil, http.StatusServiceUnavailable, "支付宝支付暂不可用，请稍后重试"
	}
	tradeNo, err := newAlipayDirectTradeNo()
	if err != nil {
		log.Printf("alipay direct 生成订单号失败: user_id=%d err=%v", userID, err)
		return nil, http.StatusInternalServerError, "创建充值订单失败，请稍后重试"
	}

	now := time.Now()
	createdAt := time.Unix(now.Unix(), 0)
	expiresAt := createdAt.Add(service.AlipayDefaultOrderExpiry)
	topUp := &model.TopUp{
		UserId:               userID,
		Amount:               amount,
		Money:                payMoney,
		TradeNo:              tradeNo,
		PaymentMethod:        PaymentMethodAlipayDirect,
		CreateTime:           createdAt.Unix(),
		Status:               common.TopUpStatusPending,
		ProductType:          model.TopUpProductTypeEnterpriseCredit,
		EntryHost:            site.EntryHost,
		PaymentCodeExpiresAt: expiresAt.Unix(),
	}
	if riskStatus, riskMsg, createErr := createDirectPaymentPendingTopUp(topUp, false, now); createErr != nil {
		log.Printf("alipay direct 创建本地订单失败: trade_no=%s user_id=%d err=%v", tradeNo, userID, createErr)
		return nil, http.StatusInternalServerError, "创建充值订单失败，请稍后重试"
	} else if riskStatus != 0 {
		return nil, riskStatus, riskMsg
	}

	markFailedOnSignErr := func() {
		if markErr := model.DB.Model(&model.TopUp{}).
			Where("trade_no = ? AND status = ?", tradeNo, common.TopUpStatusPending).
			Update("status", common.TopUpStatusFailed).Error; markErr != nil {
			log.Printf("alipay direct 标记签名失败订单失败: trade_no=%s err=%v", tradeNo, markErr)
		}
	}

	form, err := client.BuildPagePayForm(service.AlipayPagePayRequest{
		OutTradeNo: tradeNo,
		Subject:    alipayDirectOrderSubject(site.Brand),
		TotalCents: totalCents,
		NotifyURL:  notifyURL,
		ReturnURL:  returnURL,
		TimeExpire: expiresAt,
	})
	if err != nil {
		markFailedOnSignErr()
		log.Printf("alipay direct 签名下单表单失败: trade_no=%s user_id=%d err=%v", tradeNo, userID, err)
		return nil, http.StatusInternalServerError, "创建支付宝支付链接失败，请稍后重试"
	}
	var qrForm *service.AlipayPagePayForm
	if qrWidth > 0 {
		embedReturnURL, embedErr := appendAlipayReturnEmbedMarker(returnURL)
		if embedErr != nil {
			markFailedOnSignErr()
			log.Printf("alipay direct 构建内嵌返回地址失败: trade_no=%s user_id=%d err=%v", tradeNo, userID, embedErr)
			return nil, http.StatusInternalServerError, "创建支付宝支付链接失败，请稍后重试"
		}
		qrForm, err = client.BuildPagePayForm(service.AlipayPagePayRequest{
			OutTradeNo:  tradeNo,
			Subject:     alipayDirectOrderSubject(site.Brand),
			TotalCents:  totalCents,
			NotifyURL:   notifyURL,
			ReturnURL:   embedReturnURL,
			TimeExpire:  expiresAt,
			QRPayMode:   service.AlipayQRPayModeCustom,
			QRCodeWidth: qrWidth,
		})
		if err != nil {
			markFailedOnSignErr()
			log.Printf("alipay direct 签名内嵌二维码表单失败: trade_no=%s user_id=%d err=%v", tradeNo, userID, err)
			return nil, http.StatusInternalServerError, "创建支付宝支付链接失败，请稍后重试"
		}
	}

	return &alipayDirectCreatedOrder{
		TopUp:     topUp,
		Form:      form,
		QRForm:    qrForm,
		AmountCNY: amountCNY,
	}, 0, ""
}

// CreateEnterpriseAlipayDirectTopUp creates a persisted pending enterprise
// credit order and returns a signed Alipay PC checkout form payload.
// Route: POST /api/payments/enterprise/alipay/checkout (UserAuth + CriticalRateLimit)
func CreateEnterpriseAlipayDirectTopUp(c *gin.Context) {
	site := middleware.GetSiteContext(c)
	if site.Market != service.SiteMarketEnterprise {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "请在 BeefTV 账户中心充值"})
		return
	}
	userID := c.GetInt("id")
	cfg := operation_setting.GetAlipayDirectConfig()
	if !cfg.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝支付暂不可用，请稍后重试"})
		return
	}
	if !cfg.AllowsUser(userID) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "当前账号暂未开通该支付方式"})
		return
	}

	var req struct {
		Amount int64 `json:"amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "充值金额须为整数"})
		return
	}

	created, errStatus, errMsg := createAlipayDirectOrder(site, userID, req.Amount, alipayWebInlineQRWidth)
	if errStatus != 0 {
		c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		return
	}

	resp := gin.H{
		"trade_no":       created.TopUp.TradeNo,
		"url":            created.Form.ActionURL,
		"data":           created.Form.Fields,
		"amount_cny":     created.AmountCNY,
		"expires_at":     created.Form.ExpiresAt.Format(time.RFC3339),
		"payment_method": PaymentMethodAlipayDirect,
	}
	if created.QRForm != nil {
		resp["qr_embed"] = gin.H{
			"action_url": created.QRForm.ActionURL,
			"fields":     created.QRForm.Fields,
		}
	}
	common.ApiSuccess(c, resp)
}

func isAlipayPositiveFee(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	val, err := decimal.NewFromString(trimmed)
	if err != nil {
		// Fail closed on unparseable refund_fee: treat as refund rather than
		// blindly crediting or expiring.
		return true
	}
	return val.GreaterThan(decimal.Zero)
}

func isAlipayRefundNotify(values url.Values) bool {
	if strings.TrimSpace(values.Get("gmt_refund")) != "" || strings.TrimSpace(values.Get("out_biz_no")) != "" {
		return true
	}
	return isAlipayPositiveFee(values.Get("refund_fee"))
}

func validateAlipayDirectPaidTrade(
	outTradeNo, alipayTradeNo, appID, sellerID, tradeStatus, totalAmount string,
	requireAppID, requireSellerID bool,
	cfg operation_setting.AlipayDirectConfig,
	order *model.TopUp,
) (string, error) {
	if order == nil {
		return "", errors.New("missing alipay order")
	}
	if !operation_setting.IsAlipayDirectTradeNo(outTradeNo) {
		return "", errors.New("invalid alipay out_trade_no")
	}
	if outTradeNo != order.TradeNo {
		return "", errors.New("alipay out_trade_no mismatch")
	}
	if requireAppID || strings.TrimSpace(appID) != "" {
		if appID != cfg.AppID {
			return "", errors.New("alipay app_id mismatch")
		}
	}
	if expectedSeller := strings.TrimSpace(cfg.SellerID); expectedSeller != "" {
		if requireSellerID || strings.TrimSpace(sellerID) != "" {
			if sellerID != expectedSeller {
				return "", errors.New("alipay seller_id mismatch")
			}
		}
	}
	if tradeStatus != "TRADE_SUCCESS" && tradeStatus != "TRADE_FINISHED" {
		return "", fmt.Errorf("unexpected alipay trade_status: %s", tradeStatus)
	}
	if strings.TrimSpace(alipayTradeNo) == "" {
		return "", errors.New("missing alipay trade_no")
	}
	paidCents, err := epayMoneyToCents(totalAmount)
	if err != nil || paidCents <= 0 {
		return "", fmt.Errorf("invalid alipay total_amount: %q", totalAmount)
	}
	orderCents, err := wechatOrderMoneyToCents(order.Money)
	if err != nil {
		return "", err
	}
	if paidCents != orderCents {
		return "", fmt.Errorf("alipay amount mismatch: paid=%d local=%d cents", paidCents, orderCents)
	}
	return formatWeChatCentsToCNY(paidCents), nil
}

// reconcileAlipayDirectOrder actively queries Alipay for an owned enterprise
// alipay_direct order and atomically settles or expires it through the shared
// single-source settlement engine. Intentionally does NOT gate on rollout/
// allowlist so in-flight orders drain cleanly.
func reconcileAlipayDirectOrder(ctx context.Context, order *model.TopUp) (weChatNativeReconcileOutcome, int, string) {
	if order == nil || !operation_setting.IsAlipayDirectTradeNo(order.TradeNo) {
		return weChatNativeReconcileOutcome{}, http.StatusNotFound, "充值订单不存在"
	}
	if order.Status == common.TopUpStatusSuccess {
		return weChatNativeReconcileOutcome{Status: common.TopUpStatusSuccess, Credited: false, Settled: true}, 0, ""
	}
	if order.Status != common.TopUpStatusPending {
		return weChatNativeReconcileOutcome{Status: order.Status, Credited: false, Settled: false}, 0, ""
	}

	cfg := operation_setting.GetAlipayDirectConfig()
	if !cfg.Configured() {
		return weChatNativeReconcileOutcome{}, http.StatusServiceUnavailable, "支付宝支付暂不可用，请稍后重试"
	}
	client, err := newAlipayDirectClient(cfg)
	if err != nil {
		return weChatNativeReconcileOutcome{}, http.StatusServiceUnavailable, "支付宝支付暂不可用，请稍后重试"
	}

	queryCtx, cancel := context.WithTimeout(ctx, alipayDirectRequestTimeout)
	defer cancel()

	res, err := client.QueryOrder(queryCtx, order.TradeNo)
	if err != nil {
		log.Printf("alipay direct 用户查单失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, err)
		return weChatNativeReconcileOutcome{}, http.StatusOK, "查询支付结果失败，请稍后重试"
	}
	if res.NotExist {
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusPending,
			Credited:   false,
			Settled:    false,
			TradeState: "ACQ.TRADE_NOT_EXIST",
			RetryAfter: alipayDirectReconcileRetryAfterSec,
		}, 0, ""
	}
	if res.OutTradeNo != order.TradeNo {
		log.Printf("alipay direct 查单订单号不匹配: trade_no=%s got=%s user_id=%d", order.TradeNo, res.OutTradeNo, order.UserId)
		common.SecurityAlert("alipay_reconcile_mismatch", fmt.Sprintf("user_id=%d", order.UserId))
		return weChatNativeReconcileOutcome{}, http.StatusOK, "支付结果校验失败，请联系管理员"
	}
	if expectedSeller := strings.TrimSpace(cfg.SellerID); expectedSeller != "" && res.SellerID != "" && res.SellerID != expectedSeller {
		log.Printf("alipay direct 查单卖家不匹配: trade_no=%s user_id=%d", order.TradeNo, order.UserId)
		common.SecurityAlert("alipay_reconcile_mismatch", fmt.Sprintf("user_id=%d", order.UserId))
		return weChatNativeReconcileOutcome{}, http.StatusOK, "支付结果校验失败，请联系管理员"
	}

	if isAlipayPositiveFee(res.RefundFee) || strings.TrimSpace(res.GmtRefund) != "" {
		return weChatNativeReconcileOutcome{}, http.StatusOK, "此付款涉及退款，请凭订单号联系支持核查"
	}

	switch res.TradeStatus {
	case "TRADE_SUCCESS", "TRADE_FINISHED":
		exactPaidMoney, valErr := validateAlipayDirectPaidTrade(
			res.OutTradeNo, res.TradeNo, "", res.SellerID, res.TradeStatus, res.TotalAmount, false, false, cfg, order,
		)
		if valErr != nil {
			log.Printf("alipay direct 查单校验失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, valErr)
			common.SecurityAlert("alipay_reconcile_mismatch", fmt.Sprintf("user_id=%d", order.UserId))
			return weChatNativeReconcileOutcome{}, http.StatusOK, "支付结果校验失败，请联系管理员"
		}
		LockOrder(order.TradeNo)
		defer UnlockOrder(order.TradeNo)
		_, transitioned, completeErr := settleAlipayDirectTopUp(order.TradeNo, res.TradeNo, res.PayerID(), res.PrimaryFundChannel(), exactPaidMoney, order.UserId)
		if completeErr != nil {
			log.Printf("alipay direct 查单入账失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, completeErr)
			return weChatNativeReconcileOutcome{}, http.StatusOK, "确认支付后入账失败，请联系管理员"
		}
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusSuccess,
			Credited:   transitioned,
			Settled:    true,
			TradeState: res.TradeStatus,
		}, 0, ""
	case "TRADE_CLOSED":
		LockOrder(order.TradeNo)
		defer UnlockOrder(order.TradeNo)
		var latest model.TopUp
		if err := model.DB.Where("trade_no = ? AND user_id = ?", order.TradeNo, order.UserId).First(&latest).Error; err == nil {
			if latest.Status == common.TopUpStatusSuccess {
				return weChatNativeReconcileOutcome{Status: common.TopUpStatusSuccess, Credited: false, Settled: true}, 0, ""
			}
			if latest.Status == common.TopUpStatusPending {
				if updateErr := model.DB.Model(&model.TopUp{}).
					Where("trade_no = ? AND user_id = ? AND status = ?", order.TradeNo, order.UserId, common.TopUpStatusPending).
					Update("status", common.TopUpStatusExpired).Error; updateErr != nil {
					log.Printf("alipay direct 查单标记过期失败: trade_no=%s err=%v", order.TradeNo, updateErr)
				}
			}
		}
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusExpired,
			Credited:   false,
			Settled:    false,
			TradeState: res.TradeStatus,
		}, 0, ""
	case "WAIT_BUYER_PAY":
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusPending,
			Credited:   false,
			Settled:    false,
			TradeState: res.TradeStatus,
			RetryAfter: alipayDirectReconcileRetryAfterSec,
		}, 0, ""
	default:
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusPending,
			Credited:   false,
			Settled:    false,
			TradeState: res.TradeStatus,
			RetryAfter: alipayDirectReconcileRetryAfterSec,
		}, 0, ""
	}
}

// ReconcileEnterpriseAlipayDirectTopUp actively queries Alipay for an owned
// enterprise alipay_direct order and settles it through completeEpayTopUp.
// Route: POST /api/payments/enterprise/alipay/reconcile (UserAuth + EpayReconcileRateLimit)
func ReconcileEnterpriseAlipayDirectTopUp(c *gin.Context) {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "请在 BeefTV 账户中心查询订单"})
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
	userID := c.GetInt("id")

	var order model.TopUp
	if err := model.DB.Where(
		"trade_no = ? AND user_id = ? AND payment_method = ? AND product_type = ?",
		tradeNo, userID, PaymentMethodAlipayDirect, model.TopUpProductTypeEnterpriseCredit,
	).First(&order).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
		return
	}
	outcome, errStatus, errMsg := reconcileAlipayDirectOrder(c.Request.Context(), &order)
	if errStatus != 0 {
		if errStatus == http.StatusOK {
			common.ApiErrorMsg(c, errMsg)
		} else {
			c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		}
		return
	}
	common.ApiSuccess(c, outcome.toPayload(false))
}

// AlipayDirectNotify handles Alipay Open Platform RSA2 asynchronous payment
// notifications (application/x-www-form-urlencoded POST).
// Route: POST /api/payments/alipay/notify
func AlipayDirectNotify(c *gin.Context) {
	cfg := operation_setting.GetAlipayDirectConfig()
	if !cfg.Configured() {
		log.Printf("alipay notify 未配置渠道，拒绝请求 ip=%s", c.ClientIP())
		c.String(http.StatusServiceUnavailable, "failure")
		return
	}
	if c.Request == nil || c.Request.Body == nil {
		c.String(http.StatusBadRequest, "failure")
		return
	}
	maxBytes := int64(alipayDirectNotifyMaxBytes)
	if anonLimit := common.GetAnonymousRequestBodyLimitBytes(); anonLimit > 0 && anonLimit < maxBytes {
		maxBytes = anonLimit
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBytes+1))
	if err != nil {
		c.String(http.StatusBadRequest, "failure")
		return
	}
	if int64(len(rawBody)) > maxBytes {
		c.String(http.StatusRequestEntityTooLarge, "failure")
		return
	}

	values, err := url.ParseQuery(string(rawBody))
	if err != nil {
		c.String(http.StatusBadRequest, "failure")
		return
	}
	client, err := newAlipayDirectClient(cfg)
	if err != nil {
		c.String(http.StatusServiceUnavailable, "failure")
		return
	}
	if err := client.VerifyCallbackParams(values); err != nil {
		common.SecurityAlert("alipay_sig_fail", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.String(http.StatusUnauthorized, "failure")
		return
	}

	appID := values.Get("app_id")
	sellerID := values.Get("seller_id")
	outTradeNo := values.Get("out_trade_no")
	alipayTradeNo := values.Get("trade_no")
	tradeStatus := values.Get("trade_status")
	totalAmount := values.Get("total_amount")

	isTopUpOrder := operation_setting.IsAlipayDirectTradeNo(outTradeNo)
	isMembershipOrder := operation_setting.IsAlipayDirectMembershipTradeNo(outTradeNo)
	if appID != cfg.AppID || (!isTopUpOrder && !isMembershipOrder) {
		common.SecurityAlert("alipay_notify_invalid", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.String(http.StatusBadRequest, "failure")
		return
	}
	if expectedSeller := strings.TrimSpace(cfg.SellerID); expectedSeller != "" && sellerID != expectedSeller {
		common.SecurityAlert("alipay_notify_invalid", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.String(http.StatusBadRequest, "failure")
		return
	}

	switch tradeStatus {
	case "WAIT_BUYER_PAY":
		c.String(http.StatusOK, "success")
		return
	case "TRADE_CLOSED":
		// Full refund triggers TRADE_CLOSED with refund_fee > 0 / gmt_refund;
		// normal unpaid timeout closure may carry refund_fee=0.00 or omit it.
		if isAlipayRefundNotify(values) {
			common.SecurityAlert("alipay_refund_notify", fmt.Sprintf("trade_no=%s status=TRADE_CLOSED", outTradeNo))
			log.Printf("alipay notify 收到退款关单通知，转人工核查: trade_no=%s refund_fee=%s", outTradeNo, values.Get("refund_fee"))
		} else {
			LockOrder(outTradeNo)
			if isMembershipOrder {
				if err := model.ExpireBeefTVMembershipOrder(outTradeNo, time.Now().Unix()); err != nil {
					log.Printf("alipay membership notify 标记过期失败: trade_no=%s err=%v", outTradeNo, err)
				}
			} else if order, findErr := model.FindTopUpByTradeNo(outTradeNo); findErr == nil && order != nil &&
				order.WalletMarket() == model.WalletMarketEnterprise &&
				order.PaymentMethod == PaymentMethodAlipayDirect &&
				order.Status == common.TopUpStatusPending {
				if updateErr := model.DB.Model(&model.TopUp{}).
					Where("trade_no = ? AND status = ?", outTradeNo, common.TopUpStatusPending).
					Update("status", common.TopUpStatusExpired).Error; updateErr != nil {
					log.Printf("alipay notify 标记过期失败: trade_no=%s err=%v", outTradeNo, updateErr)
				}
			}
			UnlockOrder(outTradeNo)
		}
		c.String(http.StatusOK, "success")
		return
	case "TRADE_SUCCESS", "TRADE_FINISHED":
		// Partial refund notifications also carry TRADE_SUCCESS with
		// refund_fee > 0 or gmt_refund/out_biz_no; ordinary paid notifications
		// may carry refund_fee=0.00 and must proceed to settlement.
		if isAlipayRefundNotify(values) {
			common.SecurityAlert("alipay_refund_notify", fmt.Sprintf("trade_no=%s status=%s", outTradeNo, tradeStatus))
			log.Printf("alipay notify 收到部分退款通知，跳过入账并转人工核查: trade_no=%s refund_fee=%s", outTradeNo, values.Get("refund_fee"))
			c.String(http.StatusOK, "success")
			return
		}
		// Continue to atomic settlement below.
	default:
		c.String(http.StatusOK, "success")
		return
	}

	if strings.TrimSpace(alipayTradeNo) == "" {
		common.SecurityAlert("alipay_notify_invalid", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.String(http.StatusBadRequest, "failure")
		return
	}

	dedupKey := fmt.Sprintf("alipay:%s:%s", alipayTradeNo, outTradeNo)
	if common.IsWebhookEventProcessed(dedupKey) {
		c.String(http.StatusOK, "success")
		return
	}

	if isMembershipOrder {
		handleAlipayMembershipNotify(c, outTradeNo, alipayTradeNo, totalAmount, dedupKey)
		return
	}

	LockOrder(outTradeNo)
	defer UnlockOrder(outTradeNo)

	order, err := model.FindTopUpByTradeNo(outTradeNo)
	if err != nil {
		log.Printf("alipay notify 查询订单失败: trade_no=%s err=%v", outTradeNo, err)
		c.String(http.StatusInternalServerError, "failure")
		return
	}
	if order == nil {
		c.String(http.StatusBadRequest, "failure")
		return
	}
	if order.WalletMarket() != model.WalletMarketEnterprise || order.PaymentMethod != PaymentMethodAlipayDirect {
		common.SecurityAlert("alipay_order_mismatch", fmt.Sprintf("trade_no=%s", outTradeNo))
		c.String(http.StatusBadRequest, "failure")
		return
	}

	exactPaidMoney, err := validateAlipayDirectPaidTrade(
		outTradeNo, alipayTradeNo, appID, sellerID, tradeStatus, totalAmount, true, true, cfg, order,
	)
	if err != nil {
		log.Printf("alipay notify 交易校验失败: trade_no=%s err=%v", outTradeNo, err)
		common.SecurityAlert("alipay_amount_mismatch", fmt.Sprintf("trade_no=%s", outTradeNo))
		c.String(http.StatusBadRequest, "failure")
		return
	}
	if order.Status != common.TopUpStatusPending && order.Status != common.TopUpStatusSuccess {
		common.SecurityAlert("alipay_status_mismatch", fmt.Sprintf("trade_no=%s status=%s", outTradeNo, order.Status))
		c.String(http.StatusBadRequest, "failure")
		return
	}

	payerID := service.ExtractAlipayNotifyPayerID(values)
	fundChannel := service.ExtractAlipayNotifyFundChannel(values)
	topUp, transitioned, err := settleAlipayDirectTopUp(outTradeNo, alipayTradeNo, payerID, fundChannel, exactPaidMoney, 0)
	if err != nil {
		log.Printf("alipay notify 入账失败: trade_no=%s err=%v", outTradeNo, err)
		c.String(http.StatusInternalServerError, "failure")
		return
	}
	if transitioned {
		log.Printf("alipay notify 入账成功: trade_no=%s alipay_tx=%s user_id=%d money=%.2f fund_channel=%s", topUp.TradeNo, strings.TrimSpace(alipayTradeNo), topUp.UserId, topUp.Money, fundChannel)
	}
	common.MarkWebhookEventProcessed(dedupKey)
	c.String(http.StatusOK, "success")
}

// AlipayDirectReturn handles the browser redirect back from Alipay checkout.
// It verifies Alipay's RSA2 sync return signature and redirects to the order's
// console top-up page without ever crediting balance.
// Route: GET /api/payments/alipay/return
func AlipayDirectReturn(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")

	cfg := operation_setting.GetAlipayDirectConfig()
	if !cfg.Configured() {
		c.String(http.StatusServiceUnavailable, "支付渠道暂不可用，请返回原付款页面查看支付结果。")
		return
	}
	client, err := newAlipayDirectClient(cfg)
	if err != nil {
		c.String(http.StatusServiceUnavailable, "支付渠道暂不可用，请返回原付款页面查看支付结果。")
		return
	}
	queryValues, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	if err := client.VerifyCallbackParams(queryValues); err != nil {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	outTradeNo := strings.TrimSpace(queryValues.Get("out_trade_no"))
	isTopUpOrder := operation_setting.IsAlipayDirectTradeNo(outTradeNo)
	isMembershipOrder := operation_setting.IsAlipayDirectMembershipTradeNo(outTradeNo)
	if queryValues.Get("app_id") != cfg.AppID || (!isTopUpOrder && !isMembershipOrder) {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	if expectedSeller := strings.TrimSpace(cfg.SellerID); expectedSeller != "" && queryValues.Get("seller_id") != "" && queryValues.Get("seller_id") != expectedSeller {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	if isMembershipOrder {
		handleAlipayMembershipReturn(c, outTradeNo, queryValues)
		return
	}
	order := model.GetTopUpByTradeNo(outTradeNo)
	if order == nil || order.WalletMarket() != model.WalletMarketEnterprise || order.PaymentMethod != PaymentMethodAlipayDirect {
		c.String(http.StatusBadRequest, "无法确认充值订单，请返回原付款页面查看支付结果。")
		return
	}
	// When Alipay's qr_pay_mode="4" iframe finishes payment and navigates to
	// the signed /return/embed return_url (or Sec-Fetch-Dest=iframe fallback),
	// render a compact confirmation card instead of loading the full console
	// wallet inside a 184px/192px QR container.
	cleanPath := strings.TrimRight(c.Request.URL.Path, "/")
	isEmbedReturn := strings.HasSuffix(cleanPath, "/return/embed") ||
		strings.EqualFold(strings.TrimSpace(c.GetHeader("Sec-Fetch-Dest")), "iframe")
	if isEmbedReturn {
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'")
		tradeStatus := strings.TrimSpace(queryValues.Get("trade_status"))
		showSuccess := (order.Status == common.TopUpStatusPending || order.Status == common.TopUpStatusSuccess) &&
			(tradeStatus == "" || tradeStatus == "TRADE_SUCCESS" || tradeStatus == "TRADE_FINISHED")
		if showSuccess {
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(alipayIframeReturnSuccessHTML))
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(alipayIframeReturnUpdatedHTML))
		return
	}
	origin := service.SiteContextForTopUp(order).AppOrigin
	target, err := url.Parse(strings.TrimRight(origin, "/") + "/console/topup")
	if err != nil {
		c.String(http.StatusInternalServerError, "无法打开订单页面，请返回原付款页面查看支付结果。")
		return
	}
	q := target.Query()
	q.Set("show_history", "true")
	q.Set("payment_return", "1")
	q.Set("order_id", order.TradeNo)
	target.RawQuery = q.Encode()
	c.Redirect(http.StatusFound, target.String())
}

func handleEnterpriseAlipayLaunch(c *gin.Context, site, orderSite service.SiteContext, returnOrigin string, order *model.TopUp, exp int64, suppliedBytes []byte) {
	if !operation_setting.IsAlipayDirectTradeNo(order.TradeNo) {
		rejectInvalidTopUpLaunch(c, "invalid_alipay_trade_no")
		return
	}
	expectedHex, signErr := signEnterpriseAlipayLaunch(order, exp)
	if signErr != nil {
		c.String(http.StatusServiceUnavailable, "支付渠道暂不可用，请稍后重试。")
		return
	}
	expectedBytes, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(suppliedBytes, expectedBytes) {
		rejectInvalidTopUpLaunch(c, "alipay_sig_mismatch")
		return
	}
	if order.Status != common.TopUpStatusPending {
		c.Redirect(http.StatusSeeOther, returnOrigin+"/console/topup?order_id="+url.QueryEscape(order.TradeNo))
		return
	}
	cfg := operation_setting.GetAlipayDirectConfig()
	// Intentionally check Configured() only (not rollout mode/allowlist) so
	// pending unexpired HMAC-bound orders created before a rollback to off can
	// still complete launch without stranding the user.
	if !cfg.Configured() {
		c.String(http.StatusServiceUnavailable, "当前支付方式暂不可用，请返回应用重新选择。")
		return
	}
	expiresAt := enterpriseAlipayOrderExpiry(order)
	if expiresAt.IsZero() || expiresAt.Unix() <= time.Now().Unix() {
		c.String(http.StatusBadRequest, "支付链接已过期，请返回应用重新发起充值。")
		return
	}
	totalCents, err := wechatOrderMoneyToCents(order.Money)
	if err != nil || totalCents <= 0 {
		c.String(http.StatusBadRequest, "充值订单金额异常，请返回应用重试。")
		return
	}
	client, err := newAlipayDirectClient(cfg)
	if err != nil {
		c.String(http.StatusServiceUnavailable, "支付宝支付暂不可用，请稍后重试。")
		return
	}
	brand := orderSite.Brand
	if brand == "" {
		brand = site.Brand
	}
	form, err := client.BuildPagePayForm(service.AlipayPagePayRequest{
		OutTradeNo: order.TradeNo,
		Subject:    alipayDirectOrderSubject(brand),
		TotalCents: totalCents,
		TimeExpire: expiresAt,
	})
	if err != nil {
		log.Printf("beeftv alipay launch 构建支付表单失败: trade_no=%s err=%v", order.TradeNo, err)
		c.String(http.StatusBadGateway, "拉起支付宝收银台失败，请稍后重试。")
		return
	}
	parsedURI, parseErr := url.Parse(form.ActionURL)
	if parseErr != nil || (parsedURI.Scheme != "https" && parsedURI.Scheme != "http") || parsedURI.Host == "" {
		c.String(http.StatusBadGateway, "支付网关地址无效。")
		return
	}
	keys := make([]string, 0, len(form.Fields))
	for k := range form.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := make([]epayLaunchField, 0, len(keys))
	for _, k := range keys {
		fields = append(fields, epayLaunchField{Name: k, Value: form.Fields[k]})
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
