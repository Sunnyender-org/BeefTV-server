package controller

import (
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/thanhpk/randstr"
)

const PaymentMethodInfini = "infini"

type InfiniPayRequest struct {
	Amount      int64 `json:"amount"`
	SupplyPack  bool  `json:"supply_pack"`
	NewUserPack bool  `json:"new_user_pack"`
}

func RequestInfiniAmount(c *gin.Context) {
	var req InfiniPayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	userID := c.GetInt("id")
	chargeAmount := req.Amount
	if req.SupplyPack || req.NewUserPack {
		order, msg := resolveRequestedTopUpPackOrder(userID, req.SupplyPack, req.NewUserPack)
		if msg != "" {
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": msg})
			return
		}
		chargeAmount = order.PayAmount
	} else if req.Amount < getInfiniMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", getInfiniMinTopup())})
		return
	}
	group, err := model.GetUserGroup(userID, true)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "获取用户分组失败"})
		return
	}
	payMoney := getInfiniPayMoney(float64(chargeAmount), group)
	if payMoney < 0.01 {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": strconv.FormatFloat(payMoney, 'f', 2, 64)})
}

type infiniWebhookPayload struct {
	Event           string `json:"event"`
	Type            string `json:"type"`
	EventID         string `json:"event_id"`
	RequestID       string `json:"request_id"`
	OrderID         string `json:"order_id"`
	Status          string `json:"status"`
	Amount          string `json:"amount"`
	Currency        string `json:"currency"`
	ClientReference string `json:"client_reference"`
	Data            struct {
		Order struct {
			OrderID         string `json:"order_id"`
			Status          string `json:"status"`
			Amount          string `json:"amount"`
			Currency        string `json:"currency"`
			ClientReference string `json:"client_reference"`
		} `json:"order"`
	} `json:"data"`
}

func RequestInfiniPay(c *gin.Context) {
	if !service.IsInfiniConfigured() {
		common.ApiErrorMsg(c, "Infini 未启用或配置不完整")
		return
	}

	var req InfiniPayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}

	userID := c.GetInt("id")
	var supplyOrder *supplyPackOrder
	chargeAmount := req.Amount
	creditAmount := req.Amount
	if req.SupplyPack || req.NewUserPack {
		var msg string
		supplyOrder, msg = resolveRequestedTopUpPackOrder(userID, req.SupplyPack, req.NewUserPack)
		if msg != "" {
			common.ApiErrorMsg(c, msg)
			return
		}
		chargeAmount = supplyOrder.PayAmount
		creditAmount = supplyOrder.GrantAmount
	} else {
		if req.Amount < getInfiniMinTopup() {
			common.ApiErrorMsg(c, fmt.Sprintf("充值数量不能小于 %d", getInfiniMinTopup()))
			return
		}
		if req.Amount > MaxSingleTopupAmount {
			common.ApiErrorMsg(c, fmt.Sprintf("单次充值不能超过 %d", MaxSingleTopupAmount))
			return
		}
	}
	user, err := model.GetUserById(userID, false)
	if err != nil || user == nil {
		common.ApiErrorMsg(c, "用户不存在")
		return
	}

	group, err := model.GetUserGroup(userID, true)
	if err != nil {
		common.ApiErrorMsg(c, "获取用户分组失败")
		return
	}

	payMoney := getInfiniPayMoney(float64(chargeAmount), group)
	if payMoney < 0.01 {
		common.ApiErrorMsg(c, "充值金额过低")
		return
	}
	if payMoney > 1_000_000 {
		common.ApiErrorMsg(c, "充值金额异常，请联系管理员")
		return
	}

	reference := fmt.Sprintf("new-api-infini-ref-%d-%d-%s", userID, time.Now().UnixMilli(), randstr.String(4))
	referenceID := "infini_ref_" + common.Sha256([]byte(reference))
	requestID := uuid.New().String()

	topup := &model.TopUp{
		UserId:        userID,
		Amount:        normalizeTopupStorageAmount(creditAmount),
		Money:         payMoney,
		TradeNo:       referenceID,
		PaymentMethod: PaymentMethodInfini,
		CreateTime:    time.Now().Unix(),
		Status:        common.TopUpStatusPending,
	}
	if supplyOrder != nil {
		applySupplyPackTopUpFields(topup, supplyOrder)
	}
	if err := model.CreateTopUpWithSupplyPackLimit(topup); err != nil {
		common.ApiErrorMsg(c, "创建订单失败")
		return
	}

	checkoutReq := &service.InfiniCreateCheckoutRequest{
		RequestID: requestID,
		Amount:    strconv.FormatFloat(payMoney, 'f', 2, 64),
		Currency:  "USD",
		OrderDesc: func() string {
			if supplyOrder != nil {
				return supplyOrder.Setting.Name
			}
			return fmt.Sprintf("new-api topup %d", req.Amount)
		}(),
		ClientReference: referenceID,
		SuccessURL:      getInfiniReturnURL("/console/topup?show_history=true"),
		FailureURL:      getInfiniReturnURL("/console/topup?show_history=true"),
		CanceledURL:     getInfiniReturnURL("/console/topup?show_history=true"),
	}
	resp, err := service.CreateInfiniCheckout(checkoutReq)
	if err != nil {
		log.Printf("create infini checkout failed: %v", err)
		topup.Status = common.TopUpStatusFailed
		_ = topup.Update()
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

func InfiniWebhook(c *gin.Context) {
	if !isInfiniWebhookConfigured() {
		log.Printf("infini webhook 未启用或未配置，拒绝请求 remote=%s", c.ClientIP())
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	rawBody, ok := readAnonymousWebhookBody(c)
	if !ok {
		return
	}

	verification, err := service.VerifyInfiniWebhook(c.Request.Header, rawBody)
	if err != nil {
		log.Printf("infini webhook verify failed: %v", err)
		common.SecurityAlert("infini_sig_fail", fmt.Sprintf("ip=%s err=%v", c.ClientIP(), err))
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}

	dedupKey := "infini:" + verification.EventID
	if common.IsWebhookEventProcessed(dedupKey) {
		c.Status(http.StatusOK)
		return
	}

	var payload infiniWebhookPayload
	if err := common.Unmarshal(rawBody, &payload); err != nil {
		log.Printf("infini webhook unmarshal failed: %v", err)
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	orderInfo := payload.Data.Order
	referenceID := firstNonEmpty(
		strings.TrimSpace(payload.ClientReference),
		strings.TrimSpace(orderInfo.ClientReference),
	)
	if referenceID == "" {
		referenceID = firstNonEmpty(
			strings.TrimSpace(payload.OrderID),
			strings.TrimSpace(orderInfo.OrderID),
		)
	}
	if referenceID == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	LockOrder(referenceID)
	// Idempotent release: the BFShop handover below unlocks before its outbound
	// call, since an order BeefAPI does not own has no shared state to serialize.
	locked := true
	unlockOrder := func() {
		if locked {
			locked = false
			UnlockOrder(referenceID)
		}
	}
	defer unlockOrder()

	status := strings.ToLower(strings.TrimSpace(firstNonEmpty(orderInfo.Status, payload.Status, payload.Event, payload.Type)))
	amount := firstNonEmpty(orderInfo.Amount, payload.Amount)
	currency := firstNonEmpty(orderInfo.Currency, payload.Currency)

	// Same webhook URL handles both topup orders ("infini_ref_*") and subscription orders
	// ("sub_infini_ref_*"). Differentiate by which table the reference lives in.
	//
	// Both lookups are error-aware on purpose: "this order is not ours" is what
	// forwards the callback to BFShop, so a database error must never be read as
	// absence. A failed lookup answers 5xx and leaves the dedup record unwritten,
	// so Infini's retry reaches the order once the database is back.
	topUp, lookupErr := model.FindTopUpByTradeNo(referenceID)
	if lookupErr != nil {
		log.Printf("infini webhook topup lookup failed: trade_no=%s err=%v", referenceID, lookupErr)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if topUp != nil {
		if topUp.PaymentMethod != PaymentMethodInfini {
			log.Printf("infini webhook payment method mismatch: trade_no=%s method=%s", referenceID, topUp.PaymentMethod)
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		switch status {
		case "paid", "success", "order.paid", "order.completed", "completed":
			if err := model.RechargeInfini(referenceID, amount, currency); err != nil {
				log.Printf("infini recharge failed: trade_no=%s err=%v", referenceID, err)
				c.AbortWithStatus(http.StatusInternalServerError)
				return
			}
			common.MarkWebhookEventProcessed(dedupKey)
		case "expired", "order.expired":
			if topUp.Status == common.TopUpStatusPending {
				topUp.Status = common.TopUpStatusExpired
				_ = topUp.Update()
			}
			common.MarkWebhookEventProcessed(dedupKey)
		case "failed", "order.failed", "cancelled", "canceled", "order.canceled", "order.cancelled":
			if topUp.Status == common.TopUpStatusPending {
				topUp.Status = common.TopUpStatusFailed
				_ = topUp.Update()
			}
			common.MarkWebhookEventProcessed(dedupKey)
		default:
			log.Printf("infini webhook ignored event: trade_no=%s status=%s", referenceID, status)
		}
		c.Status(http.StatusOK)
		return
	}

	subOrder, lookupErr := model.FindSubscriptionOrderByTradeNo(referenceID)
	if lookupErr != nil {
		log.Printf("infini webhook subscription lookup failed: trade_no=%s err=%v", referenceID, lookupErr)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if subOrder == nil {
		// The merchant account also collects for BFShop, so a callback that matches
		// neither table may be BFShop's order. Forward it untouched and answer Infini
		// according to whether BFShop took it: 2xx -> done, 4xx -> nobody owns it,
		// anything else -> 502 so Infini retries (the dedup record stays unwritten).
		unlockOrder()
		switch forwardUnknownInfiniOrder(c.Request.Header, rawBody) {
		case infiniForwardDelivered:
			common.MarkWebhookEventProcessed(dedupKey)
			c.Status(http.StatusOK)
		case infiniForwardFailed:
			c.AbortWithStatus(http.StatusBadGateway)
		default:
			log.Printf("infini webhook order not found in either topup or subscription: reference=%s order_id=%s", referenceID, firstNonEmpty(payload.OrderID, orderInfo.OrderID))
			c.AbortWithStatus(http.StatusNotFound)
		}
		return
	}
	if subOrder.PaymentMethod != PaymentMethodInfini {
		log.Printf("infini webhook subscription payment method mismatch: trade_no=%s method=%s", referenceID, subOrder.PaymentMethod)
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	switch status {
	case "paid", "success", "order.paid", "order.completed", "completed":
		// Amount sanity: must match the USD amount we created the checkout with at cent level
		// (Infini is created with a 2-decimal USD amount, so there's no rounding-window justification
		// for any tolerance beyond MaxCallbackMoneyDelta). On parse failure REJECT — never trust an
		// unparseable amount as "close enough".
		paid, perr := strconv.ParseFloat(amount, 64)
		if perr != nil {
			log.Printf("infini subscription webhook amount unparseable: amount=%q trade_no=%s", amount, referenceID)
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if subOrder.Money > 0 && math.Abs(paid-subOrder.Money) > MaxCallbackMoneyDelta {
			log.Printf("infini subscription webhook amount mismatch: callback=%f local=%f trade_no=%s", paid, subOrder.Money, referenceID)
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if err := model.CompleteSubscriptionOrder(referenceID, string(rawBody)); err != nil {
			log.Printf("infini subscription complete failed: trade_no=%s err=%v", referenceID, err)
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		common.MarkWebhookEventProcessed(dedupKey)
	case "expired", "order.expired", "failed", "order.failed", "cancelled", "canceled", "order.canceled", "order.cancelled":
		if subOrder.Status == common.TopUpStatusPending {
			_ = model.ExpireSubscriptionOrder(referenceID)
		}
		common.MarkWebhookEventProcessed(dedupKey)
	default:
		log.Printf("infini webhook ignored subscription event: trade_no=%s status=%s", referenceID, status)
	}

	c.Status(http.StatusOK)
}

func getInfiniPayMoney(amount float64, group string) float64 {
	// Infini 以美元计价。默认策略：先算出等价的 CNY 价（沿用 Alipay 那条 operation_setting.Price 的公式），
	// 再按 USDExchangeRate 换算成 USD，最后乘以 InfiniUnitPrice 当作“调价倍率”（默认 1.0 表示贴合 CNY 价）。
	// 这样 admin 只要配一个 Price + USDExchangeRate，两种支付通道就会自动等价。
	//
	// 汇率优先级：InfiniUSDExchangeRate（渠道级 override，>0 时生效） > USDExchangeRate（全局，
	// 由 service/fx_sync_task.go 每日自动同步） > 7.3 兜底（理论上不会到这里，cron 跑通后全局值不会为 0）。
	cnyAmount := getPayMoney(int64(amount), group)
	usdRate := setting.InfiniUSDExchangeRate
	if usdRate <= 0 {
		usdRate = operation_setting.USDExchangeRate
	}
	if usdRate <= 0 {
		usdRate = 7.3
	}
	usdAmount := cnyAmount / usdRate
	multiplier := setting.InfiniUnitPrice
	if multiplier <= 0 {
		multiplier = 1
	}
	// Infini 通道折扣：0~1，1.0 表示原价。例如 0.98 = 9.8 折。
	// 校验放在 SetOption 里，但运行时再兜底一次。
	discount := setting.InfiniDiscount
	if discount <= 0 || discount > 1 {
		discount = 1
	}
	return usdAmount * multiplier * discount
}

func getInfiniMinTopup() int64 {
	minTopup := setting.InfiniMinTopUp
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		minTopup = minTopup * int(common.QuotaPerUnit)
	}
	return int64(minTopup)
}

func normalizeInfiniTopupAmount(amount int64) int64 {
	if operation_setting.GetQuotaDisplayType() != operation_setting.QuotaDisplayTypeTokens {
		return amount
	}
	normalized := int64(float64(amount) / common.QuotaPerUnit)
	if normalized < 1 {
		return 1
	}
	return normalized
}

func getInfiniReturnURL(defaultPath string) string {
	if strings.TrimSpace(setting.InfiniReturnURL) != "" {
		return setting.InfiniReturnURL
	}
	if strings.TrimSpace(system_setting.ServerAddress) == "" {
		return defaultPath
	}
	return strings.TrimRight(system_setting.ServerAddress, "/") + defaultPath
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
