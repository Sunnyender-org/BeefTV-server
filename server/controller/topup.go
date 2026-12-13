package controller

import (
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/shopspring/decimal"
)

func GetTopUpInfo(c *gin.Context) {
	userId := c.GetInt("id")
	paymentRolloutAllowed := operation_setting.IsPaymentRolloutAllowed(userId)
	// Epay methods are scoped per payment surface so a top-up canary cannot
	// accidentally expose the same method for subscription purchases.
	payMethods := withZpayMethods(c, operation_setting.GetEpayTopupPayMethods(userId), false)
	subscriptionPayMethods := withZpayMethods(c, operation_setting.GetEpaySubscriptionPayMethods(userId), true)

	// 如果启用了 Stripe 支付，添加到支付方法列表
	if setting.StripeApiSecret != "" && setting.StripeWebhookSecret != "" && setting.StripePriceId != "" {
		// 检查是否已经包含 Stripe
		hasStripe := false
		for _, method := range payMethods {
			if method["type"] == "stripe" {
				hasStripe = true
				break
			}
		}

		if !hasStripe {
			stripeMethod := map[string]string{
				"name":      "Stripe",
				"type":      "stripe",
				"color":     "rgba(var(--semi-purple-5), 1)",
				"min_topup": strconv.Itoa(setting.StripeMinTopUp),
			}
			payMethods = append(payMethods, stripeMethod)
		}
	}

	if setting.InfiniEnabled && setting.InfiniBaseURL != "" && setting.InfiniKeyId != "" && setting.InfiniSecretKey != "" {
		hasInfini := false
		for _, method := range payMethods {
			if method["type"] == "infini" {
				hasInfini = true
				break
			}
		}

		if !hasInfini {
			infiniMethod := map[string]string{
				"name":      "Infini",
				"type":      "infini",
				"color":     "rgba(var(--semi-orange-5), 1)",
				"min_topup": strconv.Itoa(setting.InfiniMinTopUp),
			}
			payMethods = append(payMethods, infiniMethod)
		}
	}

	if paymentRolloutAllowed && service.IsPayPalConfigured() {
		hasPayPal := false
		for _, method := range payMethods {
			if method["type"] == PaymentMethodPayPal {
				hasPayPal = true
				break
			}
		}
		if !hasPayPal {
			payMethods = append(payMethods, map[string]string{
				"name": "PayPal", "type": PaymentMethodPayPal,
				"color":     "rgba(var(--semi-blue-5), 1)",
				"min_topup": strconv.Itoa(setting.PayPalMinTopUp),
			})
		}
	}

	// 如果启用了 Waffo 支付，添加到支付方法列表
	enableWaffo := setting.WaffoEnabled &&
		((!setting.WaffoSandbox &&
			setting.WaffoApiKey != "" &&
			setting.WaffoPrivateKey != "" &&
			setting.WaffoPublicCert != "") ||
			(setting.WaffoSandbox &&
				setting.WaffoSandboxApiKey != "" &&
				setting.WaffoSandboxPrivateKey != "" &&
				setting.WaffoSandboxPublicCert != ""))
	if enableWaffo {
		hasWaffo := false
		for _, method := range payMethods {
			if method["type"] == "waffo" {
				hasWaffo = true
				break
			}
		}

		if !hasWaffo {
			waffoMethod := map[string]string{
				"name":      "Waffo (Global Payment)",
				"type":      "waffo",
				"color":     "rgba(var(--semi-blue-5), 1)",
				"min_topup": strconv.Itoa(setting.WaffoMinTopUp),
			}
			payMethods = append(payMethods, waffoMethod)
		}
	}

	data := gin.H{
		"enable_online_topup":        (operation_setting.PayAddress != "" && operation_setting.EpayId != "" && operation_setting.EpayKey != "") || zpayCheckoutAllowed(c, false, "wxpay") || zpayCheckoutAllowed(c, true, "wxpay") || zpayCheckoutAllowed(c, false, "alipay") || zpayCheckoutAllowed(c, true, "alipay"),
		"enable_stripe_topup":        setting.StripeApiSecret != "" && setting.StripeWebhookSecret != "" && setting.StripePriceId != "",
		"enable_infini_topup":        setting.InfiniEnabled && setting.InfiniBaseURL != "" && setting.InfiniKeyId != "" && setting.InfiniSecretKey != "",
		"enable_creem_topup":         paymentRolloutAllowed && setting.CreemApiKey != "" && setting.CreemWebhookSecret != "" && setting.CreemProducts != "[]",
		"enable_paypal_topup":        paymentRolloutAllowed && service.IsPayPalConfigured(),
		"enable_paypal_subscription": paymentRolloutAllowed && service.IsPayPalConfigured(),
		"enable_waffo_topup":         enableWaffo,
		"waffo_pay_methods": func() interface{} {
			if enableWaffo {
				return setting.GetWaffoPayMethods()
			}
			return nil
		}(),
		"creem_products": func() string {
			if paymentRolloutAllowed {
				return setting.CreemProducts
			}
			return "[]"
		}(),
		"pay_methods":              payMethods,
		"subscription_pay_methods": subscriptionPayMethods,
		"min_topup":                operation_setting.MinTopUp,
		"stripe_min_topup":         setting.StripeMinTopUp,
		"infini_min_topup":         setting.InfiniMinTopUp,
		"paypal_min_topup":         setting.PayPalMinTopUp,
		"infini_discount":          setting.InfiniDiscount,
		"waffo_min_topup":          setting.WaffoMinTopUp,
		"amount_options":           operation_setting.GetPaymentSetting().AmountOptions,
		"discount":                 operation_setting.GetPaymentSetting().AmountDiscount,
		"topup_bonus":              buildTopupBonusInfo(),
		"supply_pack":              buildSupplyPackInfo(userId),
		"new_user_pack":            buildNewUserPackInfo(userId),
		"new_user_status":          buildNewUserStatusInfo(userId),
	}
	if middleware.GetSiteContext(c).Market == service.SiteMarketGlobal {
		applyGlobalTopUpBoundary(data)
	}
	if middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise {
		// Reuse domestic Epay methods, not unrelated USD processors or domestic promotions.
		// WeChat on this site is ZPAY when that checkout is open for the account; when
		// self-hosted WeChat Pay Native is allowed for this user, replace wxpay in place
		// under the plain "微信支付" label (never exposing internal channel labels to users).
		enterprisePayMethods := withZpayMethods(c, operation_setting.GetEpayTopupPayMethods(userId), false)
		if operation_setting.AllowsWeChatNative(userId) {
			enterprisePayMethods = replaceOrInsertPayMethod(enterprisePayMethods, []string{"wxpay", PaymentMethodWeChatNative}, map[string]string{
				"name":      "微信支付",
				"type":      PaymentMethodWeChatNative,
				"color":     "rgba(var(--semi-green-5), 1)",
				"min_topup": strconv.Itoa(operation_setting.GetWeChatPayNativeMinTopUp()),
			}, true)
			data["enable_online_topup"] = true
		}
		if operation_setting.AllowsAlipayDirect(userId) {
			enterprisePayMethods = replaceOrInsertPayMethod(enterprisePayMethods, []string{"alipay", PaymentMethodAlipayDirect}, map[string]string{
				"name":      "支付宝",
				"type":      PaymentMethodAlipayDirect,
				"color":     "rgba(var(--semi-blue-5), 1)",
				"min_topup": strconv.Itoa(operation_setting.GetAlipayDirectMinTopUp()),
				"inline_qr": "true",
			}, false)
			data["enable_online_topup"] = true
		}
		data["pay_methods"] = enterprisePayMethods
		for _, key := range []string{"enable_stripe_topup", "enable_infini_topup", "enable_creem_topup", "enable_paypal_topup", "enable_paypal_subscription", "enable_waffo_topup"} {
			data[key] = false
		}
		data["subscription_pay_methods"] = []any{}
		data["supply_pack"] = nil
		data["new_user_pack"] = nil
		data["currency"] = "CNY"
		data["discount"] = map[int]float64{}
		applyEnterpriseCardTopUpInfo(data)
	}
	common.ApiSuccess(c, data)
}

func applyGlobalTopUpBoundary(data gin.H) {
	globalPayPalEnabled := service.IsGlobalPayPalConfigured()
	data["enable_online_topup"] = false
	data["enable_stripe_topup"] = false
	data["enable_infini_topup"] = false
	data["enable_creem_topup"] = false
	data["enable_paypal_topup"] = globalPayPalEnabled
	data["paypal_sandbox"] = setting.GlobalPayPalSandbox
	data["enable_paypal_subscription"] = false
	data["enable_waffo_topup"] = false
	data["pay_methods"] = func() []map[string]string {
		if !globalPayPalEnabled {
			return []map[string]string{}
		}
		return []map[string]string{{
			"name": "PayPal", "type": PaymentMethodPayPal, "min_topup": "20",
		}}
	}()
	data["subscription_pay_methods"] = []map[string]string{}
	data["waffo_pay_methods"] = nil
	data["creem_products"] = "[]"
	data["amount_options"] = []int{20}
	data["discount"] = map[int]float64{}
	data["topup_bonus"] = gin.H{"enabled": false, "tiers": []gin.H{}}
	data["supply_pack"] = gin.H{"enabled": false, "active": false, "available": false}
	data["new_user_pack"] = gin.H{"enabled": false, "active": false, "available": false}
}

func buildNewUserStatusInfo(userId int) gin.H {
	successfulTopUps, topupErr := model.CountSuccessfulTopUpsByUser(userId)
	successfulSubscriptions, subscriptionErr := model.CountSuccessfulSubscriptionOrdersByUser(userId)
	checked := topupErr == nil && subscriptionErr == nil
	hasSuccessfulTopup := checked && successfulTopUps > 0
	hasSuccessfulSubscription := checked && successfulSubscriptions > 0

	return gin.H{
		"checked":                     checked,
		"unpaid":                      checked && !hasSuccessfulTopup && !hasSuccessfulSubscription,
		"has_successful_topup":        hasSuccessfulTopup,
		"has_successful_subscription": hasSuccessfulSubscription,
		"has_successful_payment":      hasSuccessfulTopup || hasSuccessfulSubscription,
	}
}

// buildTopupBonusInfo 把 TopupBonusSetting 转成前端友好格式：
// threshold / bonus 都从 quota 单位（×500000 ≈ $1）换成 USD float，便于 UI
// 直接和 preset.value（USD 单位）比较显示 "+送 $X" 标签 + 顶部 banner。
func buildTopupBonusInfo() gin.H {
	s := operation_setting.GetTopupBonusSetting()
	tiers := s.SortedTiers()
	result := make([]gin.H, 0, len(tiers))
	for _, t := range tiers {
		// 单档非正赠送跳过：banner 不展示，preset 也不命中
		if t.Bonus <= 0 {
			continue
		}
		result = append(result, gin.H{
			"threshold": float64(t.Threshold) / float64(common.QuotaPerUnit),
			"bonus":     float64(t.Bonus) / float64(common.QuotaPerUnit),
		})
	}
	return gin.H{
		"enabled": s.Enabled,
		"tiers":   result,
	}
}

type EpayRequest struct {
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
	SupplyPack    bool   `json:"supply_pack"`
	NewUserPack   bool   `json:"new_user_pack"`
}

type AmountRequest struct {
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
	SupplyPack    bool   `json:"supply_pack"`
	NewUserPack   bool   `json:"new_user_pack"`
}

func GetEpayClient() *epay.Client {
	if operation_setting.PayAddress == "" || operation_setting.EpayId == "" || operation_setting.EpayKey == "" {
		return nil
	}
	withUrl, err := epay.NewClient(&epay.Config{
		PartnerID: operation_setting.EpayId,
		Key:       operation_setting.EpayKey,
	}, operation_setting.PayAddress)
	if err != nil {
		return nil
	}
	return withUrl
}

func getPayMoney(amount int64, group string) float64 {
	dAmount := decimal.NewFromInt(amount)
	// 充值金额以“展示类型”为准：
	// - USD/CNY: 前端传 amount 为金额单位；TOKENS: 前端传 tokens，需要换成 USD 金额
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		dAmount = dAmount.Div(dQuotaPerUnit)
	}

	topupGroupRatio := common.GetTopupGroupRatio(group)
	if topupGroupRatio == 0 {
		topupGroupRatio = 1
	}

	dTopupGroupRatio := decimal.NewFromFloat(topupGroupRatio)
	dPrice := decimal.NewFromFloat(operation_setting.Price)
	// apply optional preset discount by the original request amount (if configured), default 1.0
	discount := 1.0
	if ds, ok := operation_setting.GetPaymentSetting().AmountDiscount[int(amount)]; ok {
		if ds > 0 {
			discount = ds
		}
	}
	dDiscount := decimal.NewFromFloat(discount)

	payMoney := dAmount.Mul(dPrice).Mul(dTopupGroupRatio).Mul(dDiscount)

	return payMoney.InexactFloat64()
}

func getMinTopup() int64 {
	minTopup := operation_setting.MinTopUp
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dMinTopup := decimal.NewFromInt(int64(minTopup))
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		minTopup = int(dMinTopup.Mul(dQuotaPerUnit).IntPart())
	}
	return int64(minTopup)
}

// MaxSingleTopupAmount 单次充值上限（以前端 amount 单位，USD / CNY / tokens 随 QuotaDisplayType）
// 防整数溢出 + 防攻击者创建天价订单；个人站点正常单笔绝不会超过这个值
const MaxSingleTopupAmount int64 = 100000

// MaxCallbackMoneyDelta is retained for integrations whose callback contract
// still uses floating-point amounts. Epay callbacks use exact integer cents via
// validateEpayCallbackMoney instead.
const MaxCallbackMoneyDelta = 0.01

var epayRequiredCallbackFields = []string{
	"pid",
	"type",
	"trade_no",
	"out_trade_no",
	"money",
	"trade_status",
	"sign",
}

func epayMoneyToCents(money string) (int64, error) {
	normalized := strings.TrimSpace(money)
	if normalized == "" || normalized != money {
		return 0, fmt.Errorf("invalid money format: %q", money)
	}
	value, err := decimal.NewFromString(normalized)
	if err != nil {
		return 0, fmt.Errorf("invalid money format: %q", money)
	}
	if value.IsNegative() || value.Exponent() < -2 {
		return 0, fmt.Errorf("money must be non-negative with at most two decimal places: %q", money)
	}
	cents := value.Mul(decimal.NewFromInt(100))
	if !cents.Equal(cents.Truncate(0)) || cents.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, fmt.Errorf("money is outside integer-cent range: %q", money)
	}
	return cents.IntPart(), nil
}

// validateEpayCallbackMoney compares the callback against the exact two-decimal
// value sent to IKUN. The order column remains float64 for schema compatibility,
// so it is serialized with the same formatting used by Purchase before parsing
// both sides into integer cents.
func validateEpayCallbackMoney(callbackMoney string, orderMoney float64) error {
	if math.IsNaN(orderMoney) || math.IsInf(orderMoney, 0) || orderMoney < 0 {
		return fmt.Errorf("invalid local order money: %v", orderMoney)
	}
	callbackCents, err := epayMoneyToCents(callbackMoney)
	if err != nil {
		return err
	}
	localMoney := strconv.FormatFloat(orderMoney, 'f', 2, 64)
	localCents, err := epayMoneyToCents(localMoney)
	if err != nil {
		return fmt.Errorf("invalid local order money %q: %w", localMoney, err)
	}
	if callbackCents != localCents {
		return fmt.Errorf("callback money mismatch: callback=%d local=%d cents", callbackCents, localCents)
	}
	return nil
}

func getEpayCallbackParams(c *gin.Context, allowGet bool) (map[string]string, bool) {
	if c.Request.Method == "POST" {
		if err := c.Request.ParseForm(); err != nil {
			log.Println("易支付回调POST解析失败:", err)
			return nil, false
		}
		return lo.Reduce(lo.Keys(c.Request.PostForm), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.PostForm.Get(t)
			return r
		}, map[string]string{}), true
	}
	if allowGet && c.Request.Method == "GET" {
		return lo.Reduce(lo.Keys(c.Request.URL.Query()), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.URL.Query().Get(t)
			return r
		}, map[string]string{}), true
	}
	return nil, false
}

func verifyEpayCallback(params map[string]string) (*epay.VerifyRes, error) {
	provider := epayProviderForOrder(params["out_trade_no"])
	client := provider.client()
	if client == nil {
		return nil, fmt.Errorf("epay client not configured")
	}
	if method := epayOrderMethod(params["out_trade_no"], params["type"]); provider.Zpay && method != "wxpay" && method != "alipay" {
		return nil, fmt.Errorf("unexpected ZPAY payment type")
	}
	for _, field := range epayRequiredCallbackFields {
		if strings.TrimSpace(params[field]) == "" {
			return nil, fmt.Errorf("missing epay callback field: %s", field)
		}
	}
	if params["pid"] != provider.PID {
		return nil, fmt.Errorf("unexpected pid: %s", params["pid"])
	}
	// Do not gate callbacks on the current checkout methods. Both fulfillment
	// handlers compare the signed type with the persisted pending order, which
	// lets a disabled entry point safely drain in-flight payments.

	verifyInfo, err := client.Verify(params)
	if err != nil {
		return nil, err
	}
	if !verifyInfo.VerifyStatus {
		return nil, fmt.Errorf("epay verify failed")
	}
	if verifyInfo.ServiceTradeNo != params["out_trade_no"] ||
		verifyInfo.TradeStatus != params["trade_status"] ||
		verifyInfo.Money != params["money"] ||
		verifyInfo.TradeNo != params["trade_no"] ||
		verifyInfo.Type != params["type"] {
		return nil, fmt.Errorf("epay callback fields mismatch after verify")
	}

	normalized := make(map[string]string, len(params))
	for k, v := range params {
		normalized[k] = v
	}
	expectedSign := epay.GenerateParams(normalized, provider.Key)["sign"]
	if params["sign"] != expectedSign {
		return nil, fmt.Errorf("epay local sign mismatch")
	}
	verifyInfo.Type = epayOrderMethod(verifyInfo.ServiceTradeNo, verifyInfo.Type)
	return verifyInfo, nil
}

func RequestEpay(c *gin.Context) {
	var req EpayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(200, gin.H{"message": "error", "data": "参数错误"})
		return
	}

	enterprise := middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise
	if enterprise && (req.SupplyPack || req.NewUserPack) {
		c.JSON(200, gin.H{"message": "error", "data": "企业钱包不支持个人充值礼包"})
		return
	}
	minimum := getMinTopup()
	if enterprise {
		minimum = int64(operation_setting.MinTopUp)
	}
	id := c.GetInt("id")
	zpay := zpayCheckoutAllowed(c, false, req.PaymentMethod)
	if !zpay && !operation_setting.IsEpayTopupPaymentMethodAllowed(req.PaymentMethod, id) {
		c.JSON(200, gin.H{"message": "error", "data": "支付方式不存在"})
		return
	}
	var supplyOrder *supplyPackOrder
	chargeAmount := req.Amount
	creditAmount := req.Amount
	if req.SupplyPack || req.NewUserPack {
		var msg string
		supplyOrder, msg = resolveRequestedTopUpPackOrder(id, req.SupplyPack, req.NewUserPack)
		if msg != "" {
			c.JSON(200, gin.H{"message": "error", "data": msg})
			return
		}
		chargeAmount = supplyOrder.PayAmount
		creditAmount = supplyOrder.GrantAmount
	} else {
		if req.Amount < minimum {
			c.JSON(200, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", minimum)})
			return
		}
		// 🔒 单次充值上限 — 防整数溢出 + 防攻击者创建天价订单（事故 2026-04-17 之后加）
		if req.Amount > MaxSingleTopupAmount {
			c.JSON(200, gin.H{"message": "error", "data": fmt.Sprintf("单次充值不能超过 %d", MaxSingleTopupAmount)})
			return
		}
		if req.Amount <= 0 {
			c.JSON(200, gin.H{"message": "error", "data": "充值数量必须为正数"})
			return
		}
	}
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		c.JSON(200, gin.H{"message": "error", "data": "获取用户分组失败"})
		return
	}
	payMoney := getPayMoney(chargeAmount, group)
	if enterprise {
		payMoney = enterprisePayMoney(chargeAmount)
	}
	if payMoney < 0.01 {
		c.JSON(200, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}
	// 🔒 payMoney 也加上限（防 Price 配置异常导致 money 爆炸）
	if payMoney > 1_000_000 {
		c.JSON(200, gin.H{"message": "error", "data": "充值金额异常，请联系管理员"})
		return
	}

	tradeNo := fmt.Sprintf("USR%dNO%s%d", id, common.GetRandomString(6), time.Now().Unix())
	if zpay {
		tradeNo = newZpayTradeNo(false)
	}
	returnOrigin := system_setting.ServerAddress
	if enterprise {
		returnOrigin = middleware.GetSiteContext(c).AppOrigin
	}
	productName := fmt.Sprintf("TUC%d", req.Amount)
	if zpay {
		productName = "BeefAPI API服务额度充值"
	}
	if middleware.GetSiteContext(c).Brand == "beeftv" {
		productName = "BeefTV 创作额度充值"
	}
	if supplyOrder != nil {
		productName = supplyOrder.Setting.Name
	}
	uri, params, err := epayCheckout(tradeNo, req.PaymentMethod, productName, payMoney, returnOrigin)
	if err != nil {
		c.JSON(200, gin.H{"message": "error", "data": err.Error()})
		return
	}

	topUp := &model.TopUp{
		UserId:        id,
		Amount:        normalizeTopupStorageAmount(creditAmount),
		Money:         payMoney,
		TradeNo:       tradeNo,
		PaymentMethod: req.PaymentMethod,
		CreateTime:    time.Now().Unix(),
		Status:        "pending",
		EntryHost:     middleware.GetSiteContext(c).EntryHost,
	}
	if enterprise {
		topUp.ProductType = model.TopUpProductTypeEnterpriseCredit
		topUp.Amount = creditAmount
	}
	if supplyOrder != nil {
		applySupplyPackTopUpFields(topUp, supplyOrder)
	}
	err = model.CreateTopUpWithSupplyPackLimit(topUp)
	if err != nil {
		c.JSON(200, gin.H{"message": "error", "data": "创建订单失败"})
		return
	}
	c.JSON(200, gin.H{"message": "success", "data": params, "url": uri})
}

// tradeNo lock
var orderLocks sync.Map
var createLock sync.Mutex

// refCountedMutex 带引用计数的互斥锁，确保最后一个使用者才从 map 中删除
type refCountedMutex struct {
	mu       sync.Mutex
	refCount int
}

// LockOrder 尝试对给定订单号加锁
func LockOrder(tradeNo string) {
	createLock.Lock()
	var rcm *refCountedMutex
	if v, ok := orderLocks.Load(tradeNo); ok {
		rcm = v.(*refCountedMutex)
	} else {
		rcm = &refCountedMutex{}
		orderLocks.Store(tradeNo, rcm)
	}
	rcm.refCount++
	createLock.Unlock()
	rcm.mu.Lock()
}

// UnlockOrder 释放给定订单号的锁
func UnlockOrder(tradeNo string) {
	v, ok := orderLocks.Load(tradeNo)
	if !ok {
		return
	}
	rcm := v.(*refCountedMutex)
	rcm.mu.Unlock()

	createLock.Lock()
	rcm.refCount--
	if rcm.refCount == 0 {
		orderLocks.Delete(tradeNo)
	}
	createLock.Unlock()
}

func EpayNotify(c *gin.Context) {
	// 未配置任何易支付渠道时，回调没有可用的验签密钥，直接以未启用结束，
	// 不再解析调用方提供的参数（GHSA-v828-m3pf-vq9q）。
	if !isEpayWebhookConfigured() {
		log.Printf("易支付回调未配置渠道，拒绝请求 ip=%s", c.ClientIP())
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	params, ok := getEpayCallbackParams(c, true)
	if !ok {
		log.Printf("epay notify unsupported method: method=%s ip=%s", c.Request.Method, c.ClientIP())
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	if len(params) == 0 {
		log.Println("易支付回调参数为空")
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	client := epayProviderForOrder(params["out_trade_no"]).client()
	if client == nil {
		log.Println("易支付回调失败 未找到配置信息")
		_, err := c.Writer.Write([]byte("fail"))
		if err != nil {
			log.Println("易支付回调写入失败")
		}
		return
	}
	verifyInfo, err := verifyEpayCallback(params)
	if err == nil && verifyInfo.VerifyStatus {

		if err != nil {
			log.Println("易支付回调写入失败")
		}

	} else {
		_, err := c.Writer.Write([]byte("fail"))
		if err != nil {
			log.Println("易支付回调写入失败")
		}
		log.Println("易支付回调签名验证失败")
		common.SecurityAlert("epay_sig_fail", fmt.Sprintf("ip=%s", c.ClientIP()))
		return
	}

	if verifyInfo.TradeStatus == epay.StatusTradeSuccess {
		log.Println(verifyInfo)
		dedupKey := fmt.Sprintf("epay:%s:%s", verifyInfo.TradeNo, verifyInfo.ServiceTradeNo)
		if common.IsWebhookEventProcessed(dedupKey) {
			log.Printf("易支付回调重复事件，跳过: %s", dedupKey)
			_, _ = c.Writer.Write([]byte("success"))
			return
		}
		LockOrder(verifyInfo.ServiceTradeNo)
		defer UnlockOrder(verifyInfo.ServiceTradeNo)
		topUp, transitioned, err := completeEpayTopUp(
			verifyInfo.ServiceTradeNo,
			verifyInfo.Type,
			verifyInfo.Money,
			0,
		)
		if err != nil {
			log.Printf("易支付回调更新订单失败: trade_no=%s err=%v", verifyInfo.ServiceTradeNo, err)
			_, _ = c.Writer.Write([]byte("fail"))
			return
		}
		if transitioned {
			log.Printf("易支付回调更新用户成功 %v", topUp)
		}
		common.MarkWebhookEventProcessed(dedupKey)
		_, _ = c.Writer.Write([]byte("success"))
	} else {
		log.Printf("易支付异常回调: %v", verifyInfo)
		_, _ = c.Writer.Write([]byte("fail"))
	}
}

func RequestAmount(c *gin.Context) {
	var req AmountRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(200, gin.H{"message": "error", "data": "参数错误"})
		return
	}

	enterprise := middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise
	if enterprise && (req.SupplyPack || req.NewUserPack) {
		c.JSON(200, gin.H{"message": "error", "data": "企业钱包不支持个人充值礼包"})
		return
	}
	id := c.GetInt("id")
	minimum := getMinTopup()
	if enterprise {
		minimum = int64(operation_setting.MinTopUp)
		if req.PaymentMethod == PaymentMethodWeChatNative && operation_setting.AllowsWeChatNative(id) {
			minimum = int64(operation_setting.GetWeChatPayNativeMinTopUp())
		} else if req.PaymentMethod == PaymentMethodAlipayDirect && operation_setting.AllowsAlipayDirect(id) {
			minimum = int64(operation_setting.GetAlipayDirectMinTopUp())
		}
	}
	chargeAmount := req.Amount
	if req.SupplyPack || req.NewUserPack {
		order, msg := resolveRequestedTopUpPackOrder(id, req.SupplyPack, req.NewUserPack)
		if msg != "" {
			c.JSON(200, gin.H{"message": "error", "data": msg})
			return
		}
		chargeAmount = order.PayAmount
	} else if req.Amount < minimum {
		c.JSON(200, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", minimum)})
		return
	}
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		c.JSON(200, gin.H{"message": "error", "data": "获取用户分组失败"})
		return
	}
	payMoney := getPayMoney(chargeAmount, group)
	if enterprise {
		payMoney = enterprisePayMoney(chargeAmount)
	}
	if payMoney <= 0.01 {
		c.JSON(200, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}
	c.JSON(200, gin.H{"message": "success", "data": strconv.FormatFloat(payMoney, 'f', 2, 64)})
}

func GetUserTopUps(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")
	market := middleware.GetSiteContext(c).Market

	var (
		topups []*model.TopUp
		total  int64
		err    error
	)
	if keyword != "" {
		topups, total, err = model.SearchUserTopUps(userId, keyword, pageInfo, market)
	} else {
		topups, total, err = model.GetUserTopUps(userId, pageInfo, market)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}

	model.PopulateEnterpriseCardTopUpDetails(topups)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	common.ApiSuccess(c, pageInfo)
}

// GetAllTopUps 管理员获取全平台支付订单（含算力充值订单与 BeefTV 会员/云空间订单）
func GetAllTopUps(c *gin.Context) {
	market, valid := adminMarketQuery(c)
	if !valid {
		return
	}
	orderType, ok := model.NormalizeAdminPaymentOrderType(c.Query("order_type"))
	if !ok {
		common.ApiErrorMsg(c, "无效的订单类型筛选")
		return
	}
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")

	orders, total, err := model.ListAdminPaymentOrders(keyword, market, orderType, pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	topupOnly := make([]*model.TopUp, 0, len(orders))
	for _, item := range orders {
		if item != nil && item.ProductType != model.TopUpProductTypeBeefTVMembership {
			topupOnly = append(topupOnly, item)
		}
	}
	model.PopulateEnterpriseCardTopUpDetails(topupOnly)
	model.PopulateTopUpUsers(orders)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(orders)
	common.ApiSuccess(c, pageInfo)
}

type AdminCompleteTopupRequest struct {
	TradeNo string `json:"trade_no"`
}

// AdminCompleteTopUp 管理员补单接口
func AdminCompleteTopUp(c *gin.Context) {
	var req AdminCompleteTopupRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.TradeNo == "" {
		common.ApiErrorMsg(c, "参数错误")
		return
	}

	// 订单级互斥，防止并发补单
	LockOrder(req.TradeNo)
	defer UnlockOrder(req.TradeNo)

	if err := model.ManualCompleteTopUp(req.TradeNo); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

// Enterprise amounts are CNY regardless of the domestic token display preference.
func enterprisePayMoney(amount int64) float64 {
	return decimal.NewFromInt(amount).Mul(decimal.NewFromFloat(operation_setting.Price)).InexactFloat64()
}
