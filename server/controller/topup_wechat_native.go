package controller

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	PaymentMethodWeChatNative          = "wechat_native"
	weChatNativeRequestTimeout         = 10 * time.Second
	weChatNativeNotifyMaxBytes         = 1 << 20
	weChatNativeTradeNoAlphabet        = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	weChatNativeTradeNoMaxLength       = 32
	weChatNativeReconcileRetryAfterSec = 20
)

var newWeChatPayNativeClient = service.NewWeChatPayNativeClient

func weChatNativeOrderDescription(brand string) string {
	if brand == "beeftv" {
		return "BeefTV 创作额度充值"
	}
	return "BeefAPI API服务额度充值"
}

type weChatNativeCreatedOrder struct {
	TopUp     *model.TopUp
	CodeURL   string
	ExpiresAt time.Time
	AmountCNY string
}

func newWeChatNativeTradeNo() (string, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 36)
	randLen := 18
	if maxRand := weChatNativeTradeNoMaxLength - len("WXT") - len(ts); randLen > maxRand {
		randLen = maxRand
	}
	if randLen < 10 {
		return "", errors.New("insufficient wechat trade number length")
	}
	randomPart, err := cryptoRandomAlphanumeric(randLen)
	if err != nil {
		return "", err
	}
	tradeNo := "WXT" + randomPart + ts
	if !operation_setting.IsWeChatNativeTradeNo(tradeNo) {
		return "", errors.New("generated invalid wechat trade number")
	}
	return tradeNo, nil
}

func cryptoRandomAlphanumeric(length int) (string, error) {
	if length <= 0 {
		return "", errors.New("random length must be positive")
	}
	const alphabetLen = len(weChatNativeTradeNoAlphabet)
	const maxUnbiasedByte = 256 - (256 % alphabetLen)

	out := make([]byte, 0, length)
	buf := make([]byte, length*2)
	for len(out) < length {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if int(b) >= maxUnbiasedByte {
				continue
			}
			out = append(out, weChatNativeTradeNoAlphabet[int(b)%alphabetLen])
			if len(out) == length {
				break
			}
		}
	}
	return string(out), nil
}

func wechatOrderMoneyToCents(money float64) (int64, error) {
	if math.IsNaN(money) || math.IsInf(money, 0) || money <= 0 {
		return 0, fmt.Errorf("invalid order money: %v", money)
	}
	return epayMoneyToCents(strconv.FormatFloat(money, 'f', 2, 64))
}

func formatWeChatCentsToCNY(cents int64) string {
	return decimal.New(cents, -2).StringFixed(2)
}

func isWeChatDefiniteOrderRejection(err error) bool {
	var apiErr *service.WeChatPayAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 &&
		apiErr.StatusCode != http.StatusRequestTimeout &&
		apiErr.StatusCode != http.StatusTooManyRequests
}

func validateWeChatPayTransactionIdentity(tx *service.WeChatPayTransaction, cfg operation_setting.WeChatPayNativeConfig, order *model.TopUp) error {
	if tx == nil || order == nil {
		return errors.New("missing wechat pay transaction or order")
	}
	if !operation_setting.IsWeChatNativeTradeNo(tx.OutTradeNo) {
		return errors.New("invalid wechat out_trade_no")
	}
	if tx.AppID != cfg.AppID {
		return errors.New("wechat appid mismatch")
	}
	if tx.MchID != cfg.MchID {
		return errors.New("wechat mchid mismatch")
	}
	if tx.OutTradeNo != order.TradeNo {
		return errors.New("wechat out_trade_no mismatch")
	}
	return nil
}

func validateWeChatPayPaidTransaction(tx *service.WeChatPayTransaction, cfg operation_setting.WeChatPayNativeConfig, order *model.TopUp) (string, error) {
	if err := validateWeChatPayTransactionIdentity(tx, cfg, order); err != nil {
		return "", err
	}
	if tx.TradeState != "SUCCESS" {
		return "", fmt.Errorf("unexpected wechat trade_state: %s", tx.TradeState)
	}
	if strings.TrimSpace(tx.TransactionID) == "" {
		return "", errors.New("missing wechat transaction_id")
	}
	if tx.Amount.Currency != "CNY" {
		return "", fmt.Errorf("unexpected wechat currency: %s", tx.Amount.Currency)
	}
	if tx.Amount.Total <= 0 {
		return "", errors.New("wechat total amount must be positive")
	}
	orderCents, err := wechatOrderMoneyToCents(order.Money)
	if err != nil {
		return "", err
	}
	if tx.Amount.Total != orderCents {
		return "", fmt.Errorf("wechat amount mismatch: paid=%d local=%d cents", tx.Amount.Total, orderCents)
	}
	return formatWeChatCentsToCNY(tx.Amount.Total), nil
}

// createWeChatNativeOrder validates eligibility and amount, persists a pending
// enterprise credit TopUp order, calls WeChat Pay Native API v3 once, and
// stores the returned QR code_url and expiry directly on the order row. Shared
// by both web and desktop checkout handlers so billing rules stay single-source.
func createWeChatNativeOrder(ctx context.Context, site service.SiteContext, userID int, amount int64) (*weChatNativeCreatedOrder, int, string) {
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() {
		return nil, http.StatusServiceUnavailable, "微信支付暂不可用，请稍后重试"
	}
	if !cfg.AllowsUser(userID) {
		return nil, http.StatusForbidden, "当前账号暂未开通该支付方式"
	}
	notifyURL, err := cfg.ResolveNotifyURL(service.GetCallbackAddress())
	if err != nil {
		log.Printf("wechat native 回调地址配置无效: user_id=%d err=%v", userID, err)
		return nil, http.StatusServiceUnavailable, "微信支付回调配置异常，请联系管理员"
	}
	minTopUp := int64(cfg.EffectiveMinTopUp())
	if amount < minTopUp {
		return nil, http.StatusBadRequest, fmt.Sprintf("充值金额不能小于 %d 元", minTopUp)
	}
	if amount > MaxSingleTopupAmount {
		return nil, http.StatusBadRequest, fmt.Sprintf("单次充值不能超过 %d 元", MaxSingleTopupAmount)
	}
	if msg := validateDirectPaymentTopUpAmount(PaymentMethodWeChatNative, amount, minTopUp); msg != "" {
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

	client, err := newWeChatPayNativeClient(cfg)
	if err != nil {
		return nil, http.StatusServiceUnavailable, "微信支付暂不可用，请稍后重试"
	}

	tradeNo, err := newWeChatNativeTradeNo()
	if err != nil {
		log.Printf("wechat native 生成订单号失败: user_id=%d err=%v", userID, err)
		return nil, http.StatusInternalServerError, "创建充值订单失败，请稍后重试"
	}

	now := time.Now()
	createdAt := time.Unix(now.Unix(), 0)
	// Atomically lock user scope, enforce anti-laundering & supply-pack caps,
	// and persist pending order BEFORE requesting upstream WeChat Pay.
	topUp := &model.TopUp{
		UserId:        userID,
		Amount:        amount,
		Money:         payMoney,
		TradeNo:       tradeNo,
		PaymentMethod: PaymentMethodWeChatNative,
		CreateTime:    createdAt.Unix(),
		Status:        common.TopUpStatusPending,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
		EntryHost:     site.EntryHost,
	}
	if riskStatus, riskMsg, createErr := createDirectPaymentPendingTopUp(topUp, false, now); createErr != nil {
		log.Printf("wechat native 创建本地订单失败: trade_no=%s user_id=%d err=%v", tradeNo, userID, createErr)
		return nil, http.StatusInternalServerError, "创建充值订单失败，请稍后重试"
	} else if riskStatus != 0 {
		return nil, riskStatus, riskMsg
	}

	callCtx, cancel := context.WithTimeout(ctx, weChatNativeRequestTimeout)
	defer cancel()

	orderResp, err := client.CreateNativeOrder(callCtx, service.WeChatNativeOrderRequest{
		OutTradeNo:  tradeNo,
		Description: weChatNativeOrderDescription(site.Brand),
		TotalCents:  totalCents,
		NotifyURL:   notifyURL,
		TimeExpire:  createdAt.Add(service.WeChatPayDefaultOrderExpiry),
	})
	if err != nil {
		log.Printf("wechat native 调起微信下单失败: trade_no=%s user_id=%d err=%v", tradeNo, userID, err)
		// Only transition to failed on an explicit non-retryable 4xx business
		// rejection from WeChat Pay. Keep pending on timeouts, 408/429, 5xx,
		// network errors, or signature failures where upstream state is unknown.
		if isWeChatDefiniteOrderRejection(err) {
			if markErr := model.DB.Model(&model.TopUp{}).
				Where("trade_no = ? AND status = ?", tradeNo, common.TopUpStatusPending).
				Update("status", common.TopUpStatusFailed).Error; markErr != nil {
				log.Printf("wechat native 标记失败订单失败: trade_no=%s err=%v", tradeNo, markErr)
			}
		}
		return nil, http.StatusBadGateway, "创建微信支付二维码失败，请稍后重试"
	}

	topUp.PaymentCodeURL = orderResp.CodeURL
	topUp.PaymentCodeExpiresAt = orderResp.ExpiresAt.Unix()
	if saveErr := model.DB.Model(&model.TopUp{}).
		Where("trade_no = ?", tradeNo).
		Updates(map[string]any{
			"payment_code_url":        topUp.PaymentCodeURL,
			"payment_code_expires_at": topUp.PaymentCodeExpiresAt,
		}).Error; saveErr != nil {
		log.Printf("wechat native 持久化二维码失败: trade_no=%s err=%v", tradeNo, saveErr)
	}

	return &weChatNativeCreatedOrder{
		TopUp:     topUp,
		CodeURL:   orderResp.CodeURL,
		ExpiresAt: orderResp.ExpiresAt,
		AmountCNY: amountCNY,
	}, 0, ""
}

// CreateEnterpriseWeChatNativeTopUp creates a persisted pending enterprise
// credit order and calls WeChat Pay Native API v3 to obtain a QR code_url.
// Route: POST /api/payments/enterprise/wechat/native (UserAuth + CriticalRateLimit)
func CreateEnterpriseWeChatNativeTopUp(c *gin.Context) {
	site := middleware.GetSiteContext(c)
	if site.Market != service.SiteMarketEnterprise {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "请在 BeefTV 账户中心充值"})
		return
	}
	userID := c.GetInt("id")
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "微信支付暂不可用，请稍后重试"})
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

	created, errStatus, errMsg := createWeChatNativeOrder(c.Request.Context(), site, userID, req.Amount)
	if errStatus != 0 {
		c.JSON(errStatus, gin.H{"success": false, "message": errMsg})
		return
	}

	common.ApiSuccess(c, gin.H{
		"trade_no":       created.TopUp.TradeNo,
		"code_url":       created.CodeURL,
		"amount_cny":     created.AmountCNY,
		"expires_at":     created.ExpiresAt.Format(time.RFC3339),
		"payment_method": PaymentMethodWeChatNative,
	})
}

type weChatNativeReconcileOutcome struct {
	Status     string
	Credited   bool
	Settled    bool
	TradeState string
	RetryAfter int
	Message    string
}

func (o weChatNativeReconcileOutcome) toPayload(includeSettled bool) gin.H {
	payload := gin.H{
		"status":   o.Status,
		"credited": o.Credited,
	}
	if includeSettled {
		payload["settled"] = o.Settled
	}
	if o.TradeState != "" {
		payload["trade_state"] = o.TradeState
	}
	if o.RetryAfter > 0 {
		payload["retry_after"] = o.RetryAfter
	}
	if o.Message != "" {
		payload["message"] = o.Message
	}
	return payload
}

// reconcileWeChatNativeOrder actively queries WeChat Pay for a persisted
// enterprise wechat_native order and atomically settles or expires it through
// the single-source settlement engine. Shared by web and desktop reconcile.
// Intentionally does NOT gate on rollout/allowlist so in-flight orders drain.
func reconcileWeChatNativeOrder(ctx context.Context, order *model.TopUp) (weChatNativeReconcileOutcome, int, string) {
	if order == nil || !operation_setting.IsWeChatNativeTradeNo(order.TradeNo) {
		return weChatNativeReconcileOutcome{}, http.StatusNotFound, "充值订单不存在"
	}
	if order.Status == common.TopUpStatusSuccess {
		return weChatNativeReconcileOutcome{Status: common.TopUpStatusSuccess, Credited: false, Settled: true}, 0, ""
	}
	if order.Status != common.TopUpStatusPending {
		return weChatNativeReconcileOutcome{Status: order.Status, Credited: false, Settled: false}, 0, ""
	}

	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() {
		return weChatNativeReconcileOutcome{}, http.StatusServiceUnavailable, "微信支付暂不可用，请稍后重试"
	}
	client, err := newWeChatPayNativeClient(cfg)
	if err != nil {
		return weChatNativeReconcileOutcome{}, http.StatusServiceUnavailable, "微信支付暂不可用，请稍后重试"
	}

	queryCtx, cancel := context.WithTimeout(ctx, weChatNativeRequestTimeout)
	defer cancel()

	tx, err := client.QueryOrderByOutTradeNo(queryCtx, order.TradeNo)
	if err != nil {
		log.Printf("wechat native 用户查单失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, err)
		return weChatNativeReconcileOutcome{}, http.StatusOK, "查询支付结果失败，请稍后重试"
	}
	if idErr := validateWeChatPayTransactionIdentity(tx, cfg, order); idErr != nil {
		log.Printf("wechat native 查单基础字段校验失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, idErr)
		common.SecurityAlert("wechatpay_reconcile_mismatch", fmt.Sprintf("user_id=%d", order.UserId))
		return weChatNativeReconcileOutcome{}, http.StatusOK, "支付结果校验失败，请联系管理员"
	}

	switch tx.TradeState {
	case "SUCCESS":
		exactPaidMoney, valErr := validateWeChatPayPaidTransaction(tx, cfg, order)
		if valErr != nil {
			log.Printf("wechat native 查单校验失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, valErr)
			common.SecurityAlert("wechatpay_reconcile_mismatch", fmt.Sprintf("user_id=%d", order.UserId))
			return weChatNativeReconcileOutcome{}, http.StatusOK, "支付结果校验失败，请联系管理员"
		}
		LockOrder(order.TradeNo)
		defer UnlockOrder(order.TradeNo)
		_, transitioned, completeErr := settleWeChatNativeTopUp(tx, exactPaidMoney, order.UserId)
		if completeErr != nil {
			log.Printf("wechat native 查单入账失败: trade_no=%s user_id=%d err=%v", order.TradeNo, order.UserId, completeErr)
			return weChatNativeReconcileOutcome{}, http.StatusOK, "确认支付后入账失败，请联系管理员"
		}
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusSuccess,
			Credited:   transitioned,
			Settled:    true,
			TradeState: tx.TradeState,
		}, 0, ""
	case "CLOSED", "REVOKED":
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
					log.Printf("wechat native 查单标记过期失败: trade_no=%s err=%v", order.TradeNo, updateErr)
				}
			}
		}
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusExpired,
			Credited:   false,
			Settled:    false,
			TradeState: tx.TradeState,
		}, 0, ""
	case "PAYERROR":
		// PAYERROR is not an irreversible closed state: the payer may switch cards
		// in WeChat and complete the same order, so keep local status pending.
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusPending,
			Credited:   false,
			Settled:    false,
			TradeState: tx.TradeState,
			RetryAfter: weChatNativeReconcileRetryAfterSec,
			Message:    "微信支付暂未扣款成功，可在微信内更换支付方式继续完成支付，或稍后再次查单。",
		}, 0, ""
	case "NOTPAY", "USERPAYING":
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusPending,
			Credited:   false,
			Settled:    false,
			TradeState: tx.TradeState,
			RetryAfter: weChatNativeReconcileRetryAfterSec,
		}, 0, ""
	case "REFUND":
		return weChatNativeReconcileOutcome{}, http.StatusOK, "此付款涉及退款，请凭订单号联系支持核查"
	default:
		return weChatNativeReconcileOutcome{
			Status:     common.TopUpStatusPending,
			Credited:   false,
			Settled:    false,
			TradeState: tx.TradeState,
			RetryAfter: weChatNativeReconcileRetryAfterSec,
		}, 0, ""
	}
}

// ReconcileEnterpriseWeChatNativeTopUp actively queries WeChat Pay for an owned
// enterprise wechat_native order and atomically settles it through the shared
// single-source settlement engine. Intentionally does NOT gate on rollout/allowlist
// so in-flight orders always drain cleanly after rollout changes.
// Route: POST /api/payments/enterprise/wechat/reconcile (UserAuth + EpayReconcileRateLimit)
func ReconcileEnterpriseWeChatNativeTopUp(c *gin.Context) {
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
		tradeNo, userID, PaymentMethodWeChatNative, model.TopUpProductTypeEnterpriseCredit,
	).First(&order).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "充值订单不存在"})
		return
	}
	outcome, errStatus, errMsg := reconcileWeChatNativeOrder(c.Request.Context(), &order)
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

// WeChatPayNativeNotify handles WeChat Pay API v3 asynchronous payment
// callbacks. Public endpoint protected by WebhookRateLimit, body limit, and
// WeChat Pay Public Key RSA-2048 signature verification + AES-256-GCM decryption.
// Route: POST /api/payments/wechat/notify
func WeChatPayNativeNotify(c *gin.Context) {
	cfg := operation_setting.GetWeChatPayNativeConfig()
	if !cfg.Configured() {
		log.Printf("wechat pay notify 未配置渠道，拒绝请求 ip=%s", c.ClientIP())
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "FAIL", "message": "wechat pay not configured"})
		return
	}

	if c.Request == nil || c.Request.Body == nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "empty request body"})
		return
	}
	maxBytes := int64(weChatNativeNotifyMaxBytes)
	if anonLimit := common.GetAnonymousRequestBodyLimitBytes(); anonLimit > 0 && anonLimit < maxBytes {
		maxBytes = anonLimit
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "read request body failed"})
		return
	}
	if int64(len(rawBody)) > maxBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"code": "FAIL", "message": "request body too large"})
		return
	}

	client, err := newWeChatPayNativeClient(cfg)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "FAIL", "message": "wechat pay not configured"})
		return
	}
	if err := client.VerifySignature(c.Request.Header, rawBody); err != nil {
		common.SecurityAlert("wechatpay_sig_fail", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.JSON(http.StatusUnauthorized, gin.H{"code": "FAIL", "message": "signature verification failed"})
		return
	}

	var envelope service.WeChatPayCallbackEnvelope
	if err := json.Unmarshal(rawBody, &envelope); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "invalid callback payload"})
		return
	}

	// Non-payment-success notifications with a verified WeChat Pay signature
	// are safely acknowledged without crediting.
	if envelope.EventType != "TRANSACTION.SUCCESS" {
		c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		return
	}

	tx, err := client.DecryptTransactionResource(envelope.Resource)
	if err != nil {
		log.Printf("wechat pay notify 解密失败: ip=%s err=%v", c.ClientIP(), err)
		common.SecurityAlert("wechatpay_decrypt_fail", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "decrypt failed"})
		return
	}

	isTopUpOrder := operation_setting.IsWeChatNativeTradeNo(tx.OutTradeNo)
	isMembershipOrder := operation_setting.IsWeChatNativeMembershipTradeNo(tx.OutTradeNo)
	if (!isTopUpOrder && !isMembershipOrder) ||
		tx.AppID != cfg.AppID ||
		tx.MchID != cfg.MchID ||
		tx.TradeState != "SUCCESS" ||
		tx.Amount.Currency != "CNY" ||
		strings.TrimSpace(tx.TransactionID) == "" ||
		tx.Amount.Total <= 0 {
		common.SecurityAlert("wechatpay_notify_invalid", fmt.Sprintf("ip=%s", c.ClientIP()))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "invalid transaction payload"})
		return
	}

	dedupKey := fmt.Sprintf("wechatpay:%s:%s", tx.TransactionID, tx.OutTradeNo)
	if common.IsWebhookEventProcessed(dedupKey) {
		c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
		return
	}

	if isMembershipOrder {
		handleWeChatMembershipNotify(c, tx, dedupKey)
		return
	}

	LockOrder(tx.OutTradeNo)
	defer UnlockOrder(tx.OutTradeNo)

	order, err := model.FindTopUpByTradeNo(tx.OutTradeNo)
	if err != nil {
		log.Printf("wechat pay notify 查询订单失败: trade_no=%s err=%v", tx.OutTradeNo, err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": "FAIL", "message": "database error"})
		return
	}
	if order == nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "order not found"})
		return
	}
	if order.WalletMarket() != model.WalletMarketEnterprise || order.PaymentMethod != PaymentMethodWeChatNative {
		common.SecurityAlert("wechatpay_order_mismatch", fmt.Sprintf("trade_no=%s", tx.OutTradeNo))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "order channel mismatch"})
		return
	}

	exactPaidMoney, err := validateWeChatPayPaidTransaction(tx, cfg, order)
	if err != nil {
		log.Printf("wechat pay notify 交易校验失败: trade_no=%s err=%v", tx.OutTradeNo, err)
		common.SecurityAlert("wechatpay_amount_mismatch", fmt.Sprintf("trade_no=%s", tx.OutTradeNo))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "transaction validation failed"})
		return
	}
	if order.Status != common.TopUpStatusPending && order.Status != common.TopUpStatusSuccess {
		common.SecurityAlert("wechatpay_status_mismatch", fmt.Sprintf("trade_no=%s status=%s", tx.OutTradeNo, order.Status))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "order status invalid"})
		return
	}

	topUp, transitioned, err := settleWeChatNativeTopUp(tx, exactPaidMoney, 0)
	if err != nil {
		log.Printf("wechat pay notify 入账失败: trade_no=%s err=%v", tx.OutTradeNo, err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": "FAIL", "message": "settlement failed"})
		return
	}
	if transitioned {
		log.Printf("wechat pay notify 入账成功: trade_no=%s wx_tx=%s user_id=%d money=%.2f bank_type=%s", topUp.TradeNo, strings.TrimSpace(tx.TransactionID), topUp.UserId, topUp.Money, tx.NormalizedBankType())
	}
	common.MarkWebhookEventProcessed(dedupKey)
	c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
}
