package controller

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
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
)

const (
	PaymentMethodAnywayCard                = "anyway_card"
	beefTVMembershipPendingWindowSec       = 10 * 60
	beefTVMembershipMaxPendingPerWindow    = 6
	beefTVMembershipReconcileRetryAfterSec = 20
	beefTVMembershipAlipayQRWidth          = 192
	beefTVAnywayMembershipOrderExpirySec   = 3600
)

type beefTVMembershipPaymentMethodView struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

func isAnywayMembershipTradeNo(tradeNo string) bool {
	trimmed := strings.TrimSpace(tradeNo)
	if len(trimmed) < 18 || len(trimmed) > 32 || !strings.HasPrefix(trimmed, "AWM") {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		isAlphaNum := (ch >= '0' && ch <= '9') || (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
		if !isAlphaNum {
			return false
		}
	}
	return true
}

func anywayMembershipCardConfig() (setting.GlobalAnywayConfiguration, bool) {
	cfg := setting.GetGlobalAnywayConfiguration()
	ready := cfg.Enabled && cfg.CardEnabled && cfg.FlexibleAmount &&
		strings.TrimSpace(cfg.MerchantAPIKey) != "" &&
		strings.TrimSpace(cfg.ProductID) != ""
	return cfg, ready
}

func availableBeefTVMembershipPaymentMethodsForSite(userID int, site service.SiteContext) []beefTVMembershipPaymentMethodView {
	if site.Market == service.SiteMarketGlobal {
		if _, ok := anywayMembershipCardConfig(); !ok {
			return []beefTVMembershipPaymentMethodView{}
		}
		return []beefTVMembershipPaymentMethodView{{
			Type: PaymentMethodAnywayCard,
			Name: "Card (Visa / Mastercard)",
		}}
	}
	return availableBeefTVMembershipPaymentMethods(userID)
}

func availableBeefTVMembershipPaymentMethods(userID int) []beefTVMembershipPaymentMethodView {
	out := make([]beefTVMembershipPaymentMethodView, 0, 2)
	if wxCfg := operation_setting.GetWeChatPayNativeConfig(); wxCfg.Configured() && wxCfg.AllowsUser(userID) {
		out = append(out, beefTVMembershipPaymentMethodView{
			Type: PaymentMethodWeChatNative,
			Name: "微信支付",
		})
	}
	if aliCfg := operation_setting.GetAlipayDirectConfig(); aliCfg.Configured() && aliCfg.AllowsUser(userID) {
		out = append(out, beefTVMembershipPaymentMethodView{
			Type: PaymentMethodAlipayDirect,
			Name: "支付宝",
		})
	}
	return out
}

func newBeefTVMembershipTradeNo(prefix string) (string, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 36)
	randLen := 18
	if maxRand := weChatNativeTradeNoMaxLength - len(prefix) - len(ts); randLen > maxRand {
		randLen = maxRand
	}
	if randLen < 10 {
		return "", errors.New("insufficient membership trade number length")
	}
	randomPart, err := cryptoRandomAlphanumeric(randLen)
	if err != nil {
		return "", err
	}
	tradeNo := prefix + randomPart + ts
	switch prefix {
	case "WXM":
		if !operation_setting.IsWeChatNativeMembershipTradeNo(tradeNo) {
			return "", errors.New("generated invalid wechat membership trade number")
		}
	case "ALM":
		if !operation_setting.IsAlipayDirectMembershipTradeNo(tradeNo) {
			return "", errors.New("generated invalid alipay membership trade number")
		}
	case "AWM":
		if !isAnywayMembershipTradeNo(tradeNo) {
			return "", errors.New("generated invalid anyway membership trade number")
		}
	default:
		return "", errors.New("unknown membership trade number prefix")
	}
	return tradeNo, nil
}

type beefTVMembershipCheckoutRequest struct {
	Action        string `json:"action"`
	PlanCode      string `json:"plan_code"`
	BillingCycle  string `json:"billing_cycle"`
	TeamPublicID  string `json:"team_public_id"`
	TeamName      string `json:"team_name"`
	ExtraSeats    *int   `json:"extra_seats"`
	AddSeats      int    `json:"add_seats"`
	PaymentMethod string `json:"payment_method"`
}

func projectBeefTVMembershipOrder(o model.BeefTVMembershipOrder) gin.H {
	return projectBeefTVMembershipOrderForMarket(o, "")
}

func projectBeefTVMembershipOrderForMarket(o model.BeefTVMembershipOrder, market string) gin.H {
	currency := strings.ToUpper(strings.TrimSpace(o.Currency))
	if currency == "" {
		currency = "CNY"
	}
	planName := o.PlanName
	if market != "" {
		planName = service.LocalizePlanNameForMarket(market, o.PlanCode, o.PlanName)
	}
	amountStr := decimal.New(o.AmountFen, -2).StringFixed(2)
	view := gin.H{
		"trade_no":               o.TradeNo,
		"action":                 o.Action,
		"plan_code":              o.PlanCode,
		"plan_name":              planName,
		"billing_cycle":          o.BillingCycle,
		"team_public_id":         o.TeamPublicID,
		"created_team_public_id": o.CreatedTeamPublicID,
		"team_name":              o.TeamName,
		"extra_seats":            o.ExtraSeats,
		"add_seats":              o.AddSeats,
		"currency":               currency,
		"amount_minor":           o.AmountFen,
		"amount_fen":             o.AmountFen,
		"payment_method":         o.PaymentMethod,
		"status":                 o.Status,
		"expires_at":             o.ExpiresAt,
		"create_time":            o.CreateTime,
		"complete_time":          o.CompleteTime,
	}
	if currency == "USD" {
		view["amount_usd"] = amountStr
		view["amount_cny"] = ""
	} else {
		view["amount_cny"] = amountStr
	}
	return view
}

func projectBeefTVMembershipOrders(orders []model.BeefTVMembershipOrder) []gin.H {
	return projectBeefTVMembershipOrdersForMarket(orders, "")
}

func projectBeefTVMembershipOrdersForMarket(orders []model.BeefTVMembershipOrder, market string) []gin.H {
	out := make([]gin.H, 0, len(orders))
	for _, o := range orders {
		out = append(out, projectBeefTVMembershipOrderForMarket(o, market))
	}
	return out
}

// ListBeefTVMembershipOrders returns the authenticated user's recent standalone
// membership & seat payment orders (separate from compute wallet top-ups).
// Route: GET /api/beeftv/membership/orders
func ListBeefTVMembershipOrders(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	site := middleware.GetSiteContext(c)
	orderCurrency := "CNY"
	if site.Market == service.SiteMarketGlobal {
		orderCurrency = "USD"
	}
	orders, err := model.ListUserBeefTVMembershipOrdersForCurrency(userID, 20, orderCurrency)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"orders": projectBeefTVMembershipOrdersForMarket(orders, site.Market),
	})
}

// CreateBeefTVMembershipCheckout creates a standalone cash checkout order via
// WeChat Pay Native or Alipay Direct (with embedded QR support). It never touches
// compute wallet balance and never sets up balance auto-deduction.
// Route: POST /api/beeftv/membership/orders/checkout
func CreateBeefTVMembershipCheckout(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	var req beefTVMembershipCheckoutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "请求参数格式错误", "Invalid request parameters.")})
		return
	}
	site := middleware.GetSiteContext(c)
	isGlobal := site.Market == service.SiteMarketGlobal
	method := strings.TrimSpace(req.PaymentMethod)
	if isGlobal {
		if method != PaymentMethodAnywayCard {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Please choose card checkout"})
			return
		}
	} else if method != PaymentMethodWeChatNative && method != PaymentMethodAlipayDirect {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请选择微信支付或支付宝"})
		return
	}

	now := time.Now()
	nowUnix := now.Unix()
	pendingCount, err := model.CountRecentPendingBeefTVMembershipOrders(userID, nowUnix-beefTVMembershipPendingWindowSec)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if pendingCount >= beefTVMembershipMaxPendingPerWindow {
		msg := "未支付会员订单过多，请先完成现有订单或稍后再试"
		if isGlobal {
			msg = "Too many pending membership orders. Please complete or wait for an existing order to expire."
		}
		c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "message": msg})
		return
	}

	orderCurrency := "CNY"
	if isGlobal {
		orderCurrency = "USD"
	}
	quote, err := model.PrepareBeefTVMembershipOrderQuote(model.BeefTVMembershipOrderQuoteParams{
		UserID:       userID,
		Action:       req.Action,
		PlanCode:     req.PlanCode,
		BillingCycle: req.BillingCycle,
		TeamPublicID: req.TeamPublicID,
		TeamName:     req.TeamName,
		ExtraSeats:   req.ExtraSeats,
		AddSeats:     req.AddSeats,
		Currency:     orderCurrency,
	}, now)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}

	amountFormatted := decimal.New(quote.AmountFen, -2).StringFixed(2)
	moneyFloat := decimal.New(quote.AmountFen, -2).InexactFloat64()

	switch method {
	case PaymentMethodAnywayCard:
		cfg, ready := anywayMembershipCardConfig()
		if !ready {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Card checkout is temporarily unavailable"})
			return
		}
		tradeNo, tErr := newBeefTVMembershipTradeNo("AWM")
		if tErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to create membership order"})
			return
		}
		expiresAt := time.Unix(nowUnix, 0).Add(beefTVAnywayMembershipOrderExpirySec * time.Second)
		order := &model.BeefTVMembershipOrder{
			TradeNo:       tradeNo,
			UserID:        userID,
			Action:        quote.Action,
			PlanCode:      quote.PlanCode,
			PlanName:      quote.PlanName,
			BillingCycle:  quote.BillingCycle,
			TeamPublicID:  quote.TeamPublicID,
			TeamName:      quote.TeamName,
			ExtraSeats:    quote.ExtraSeats,
			AddSeats:      quote.AddSeats,
			AmountFen:     quote.AmountFen,
			Currency:      "USD",
			Money:         moneyFloat,
			PaymentMethod: PaymentMethodAnywayCard,
			Status:        common.TopUpStatusPending,
			EntryHost:     site.EntryHost,
			ExpiresAt:     expiresAt.Unix(),
			CreateTime:    nowUnix,
			UpdatedAt:     nowUnix,
		}
		if err := model.CreateBeefTVMembershipOrder(order); err != nil {
			if errors.Is(err, model.ErrBeefTVMembershipOrderConflict) || errors.Is(err, model.ErrBeefTVTeamNotFound) {
				writeBeefTVDomainError(c, err)
				return
			}
			log.Printf("membership anyway create order failed: trade_no=%s user_id=%d err=%v", tradeNo, userID, err)
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to create membership order"})
			return
		}
		origin := strings.TrimRight(strings.TrimSpace(site.AppOrigin), "/")
		if origin == "" {
			origin = "https://beeftv.ai"
		}
		successURL := origin + "/console/cloud-space?tab=plans&payment_return=1&order_id=" + url.QueryEscape(tradeNo)
		cancelURL := origin + "/console/cloud-space?tab=plans"
		callCtx, cancel := context.WithTimeout(c.Request.Context(), weChatNativeRequestTimeout)
		defer cancel()
		session, sErr := createAnywayCheckoutSession(callCtx, service.AnywayCheckoutSessionInput{
			ProductID:   cfg.ProductID,
			AmountMinor: quote.AmountFen,
			TradeNo:     tradeNo,
			UserID:      userID,
			SuccessURL:  successURL,
			CancelURL:   cancelURL,
		}, cfg)
		if sErr != nil {
			log.Printf("membership anyway CreateAnywayCheckoutSession failed: trade_no=%s user_id=%d err=%v", tradeNo, userID, sErr)
			var httpErr *service.AnywaySessionHTTPError
			if errors.As(sErr, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500 {
				_ = model.MarkBeefTVMembershipOrderFailed(tradeNo, time.Now().Unix())
			}
			c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "Unable to start card checkout. Please try again."})
			return
		}
		if session.ID == "" || session.URL == "" || session.MerchantReference != tradeNo ||
			!strings.EqualFold(session.Status, "CREATED") ||
			!strings.EqualFold(session.Provider, "STRIPE") ||
			session.Amount != quote.AmountFen || !strings.EqualFold(session.Currency, "USD") ||
			session.Product.ProductID != cfg.ProductID {
			log.Printf("membership anyway session mismatch: trade_no=%s session_id=%s status=%s provider=%s", tradeNo, session.ID, session.Status, session.Provider)
			_ = model.MarkBeefTVMembershipOrderFailed(tradeNo, time.Now().Unix())
			c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "Card checkout verification failed. Please try again."})
			return
		}
		if bErr := model.SetBeefTVMembershipOrderProviderCheckoutID(tradeNo, session.ID); bErr != nil {
			log.Printf("membership anyway bind session failed: trade_no=%s session_id=%s err=%v", tradeNo, session.ID, bErr)
			_ = model.MarkBeefTVMembershipOrderFailed(tradeNo, time.Now().Unix())
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Unable to save card checkout session"})
			return
		}
		order.ProviderCheckoutID = session.ID
		common.ApiSuccess(c, gin.H{
			"trade_no":       tradeNo,
			"payment_method": PaymentMethodAnywayCard,
			"currency":       "USD",
			"amount_minor":   quote.AmountFen,
			"amount_usd":     amountFormatted,
			"description":    quote.Description,
			"checkout_url":   session.URL,
			"expires_at":     expiresAt.Format(time.RFC3339),
			"order":          projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
		})
		return

	case PaymentMethodWeChatNative:
		cfg := operation_setting.GetWeChatPayNativeConfig()
		if !cfg.Configured() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "微信支付暂不可用，请稍后重试"})
			return
		}
		if !cfg.AllowsUser(userID) {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "当前账号暂未开通微信支付"})
			return
		}
		notifyURL, nErr := cfg.ResolveNotifyURL(service.GetCallbackAddress())
		if nErr != nil {
			log.Printf("membership wechat notify URL invalid: user_id=%d err=%v", userID, nErr)
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "微信支付回调配置异常，请联系管理员"})
			return
		}
		client, cErr := newWeChatPayNativeClient(cfg)
		if cErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "微信支付暂不可用，请稍后重试"})
			return
		}
		tradeNo, tErr := newBeefTVMembershipTradeNo("WXM")
		if tErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建会员订单失败，请稍后重试"})
			return
		}
		createdAt := time.Unix(nowUnix, 0)
		expiresAt := createdAt.Add(service.WeChatPayDefaultOrderExpiry)
		order := &model.BeefTVMembershipOrder{
			TradeNo:       tradeNo,
			UserID:        userID,
			Action:        quote.Action,
			PlanCode:      quote.PlanCode,
			PlanName:      quote.PlanName,
			BillingCycle:  quote.BillingCycle,
			TeamPublicID:  quote.TeamPublicID,
			TeamName:      quote.TeamName,
			ExtraSeats:    quote.ExtraSeats,
			AddSeats:      quote.AddSeats,
			AmountFen:     quote.AmountFen,
			Money:         moneyFloat,
			PaymentMethod: PaymentMethodWeChatNative,
			Status:        common.TopUpStatusPending,
			EntryHost:     site.EntryHost,
			ExpiresAt:     expiresAt.Unix(),
			CreateTime:    nowUnix,
			UpdatedAt:     nowUnix,
		}
		if err := model.CreateBeefTVMembershipOrder(order); err != nil {
			if errors.Is(err, model.ErrBeefTVMembershipOrderConflict) || errors.Is(err, model.ErrBeefTVTeamNotFound) {
				writeBeefTVDomainError(c, err)
				return
			}
			log.Printf("membership wechat create order failed: trade_no=%s user_id=%d err=%v", tradeNo, userID, err)
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建会员订单失败，请稍后重试"})
			return
		}

		callCtx, cancel := context.WithTimeout(c.Request.Context(), weChatNativeRequestTimeout)
		defer cancel()
		orderResp, oErr := client.CreateNativeOrder(callCtx, service.WeChatNativeOrderRequest{
			OutTradeNo:  tradeNo,
			Description: quote.Description,
			TotalCents:  quote.AmountFen,
			NotifyURL:   notifyURL,
			TimeExpire:  expiresAt,
		})
		if oErr != nil {
			log.Printf("membership wechat CreateNativeOrder failed: trade_no=%s user_id=%d err=%v", tradeNo, userID, oErr)
			if isWeChatDefiniteOrderRejection(oErr) {
				_ = model.MarkBeefTVMembershipOrderFailed(tradeNo, time.Now().Unix())
			}
			c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "创建微信支付二维码失败，请稍后重试"})
			return
		}

		common.ApiSuccess(c, gin.H{
			"trade_no":       tradeNo,
			"payment_method": PaymentMethodWeChatNative,
			"amount_fen":     quote.AmountFen,
			"amount_cny":     amountFormatted,
			"description":    quote.Description,
			"code_url":       orderResp.CodeURL,
			"expires_at":     orderResp.ExpiresAt.Format(time.RFC3339),
			"order":          projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
		})

	case PaymentMethodAlipayDirect:
		cfg := operation_setting.GetAlipayDirectConfig()
		if !cfg.Configured() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝支付暂不可用，请稍后重试"})
			return
		}
		if !cfg.AllowsUser(userID) {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "当前账号暂未开通支付宝支付"})
			return
		}
		notifyURL, nErr := cfg.ResolveNotifyURL(service.GetCallbackAddress())
		if nErr != nil {
			log.Printf("membership alipay notify URL invalid: user_id=%d err=%v", userID, nErr)
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝回调配置异常，请联系管理员"})
			return
		}
		returnURL, rErr := cfg.ResolveReturnURL(service.GetCallbackAddress())
		if rErr != nil {
			log.Printf("membership alipay return URL invalid: user_id=%d err=%v", userID, rErr)
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝返回地址配置异常，请联系管理员"})
			return
		}
		embedReturnURL, eErr := appendAlipayReturnEmbedMarker(returnURL)
		if eErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝返回地址配置异常，请联系管理员"})
			return
		}
		client, cErr := newAlipayDirectClient(cfg)
		if cErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝支付暂不可用，请稍后重试"})
			return
		}
		tradeNo, tErr := newBeefTVMembershipTradeNo("ALM")
		if tErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建会员订单失败，请稍后重试"})
			return
		}
		createdAt := time.Unix(nowUnix, 0)
		expiresAt := createdAt.Add(service.AlipayDefaultOrderExpiry)
		order := &model.BeefTVMembershipOrder{
			TradeNo:       tradeNo,
			UserID:        userID,
			Action:        quote.Action,
			PlanCode:      quote.PlanCode,
			PlanName:      quote.PlanName,
			BillingCycle:  quote.BillingCycle,
			TeamPublicID:  quote.TeamPublicID,
			TeamName:      quote.TeamName,
			ExtraSeats:    quote.ExtraSeats,
			AddSeats:      quote.AddSeats,
			AmountFen:     quote.AmountFen,
			Money:         moneyFloat,
			PaymentMethod: PaymentMethodAlipayDirect,
			Status:        common.TopUpStatusPending,
			EntryHost:     site.EntryHost,
			ExpiresAt:     expiresAt.Unix(),
			CreateTime:    nowUnix,
			UpdatedAt:     nowUnix,
		}
		if err := model.CreateBeefTVMembershipOrder(order); err != nil {
			if errors.Is(err, model.ErrBeefTVMembershipOrderConflict) || errors.Is(err, model.ErrBeefTVTeamNotFound) {
				writeBeefTVDomainError(c, err)
				return
			}
			log.Printf("membership alipay create order failed: trade_no=%s user_id=%d err=%v", tradeNo, userID, err)
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建会员订单失败，请稍后重试"})
			return
		}

		form, fErr := client.BuildPagePayForm(service.AlipayPagePayRequest{
			OutTradeNo: tradeNo,
			Subject:    quote.Description,
			TotalCents: quote.AmountFen,
			NotifyURL:  notifyURL,
			ReturnURL:  returnURL,
			TimeExpire: expiresAt,
		})
		if fErr != nil {
			_ = model.MarkBeefTVMembershipOrderFailed(tradeNo, time.Now().Unix())
			log.Printf("membership alipay BuildPagePayForm failed: trade_no=%s err=%v", tradeNo, fErr)
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建支付宝支付链接失败，请稍后重试"})
			return
		}
		qrForm, qErr := client.BuildPagePayForm(service.AlipayPagePayRequest{
			OutTradeNo:  tradeNo,
			Subject:     quote.Description,
			TotalCents:  quote.AmountFen,
			NotifyURL:   notifyURL,
			ReturnURL:   embedReturnURL,
			TimeExpire:  expiresAt,
			QRPayMode:   service.AlipayQRPayModeCustom,
			QRCodeWidth: beefTVMembershipAlipayQRWidth,
		})
		if qErr != nil {
			_ = model.MarkBeefTVMembershipOrderFailed(tradeNo, time.Now().Unix())
			log.Printf("membership alipay BuildPagePayForm(QR) failed: trade_no=%s err=%v", tradeNo, qErr)
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "创建支付宝二维码失败，请稍后重试"})
			return
		}

		common.ApiSuccess(c, gin.H{
			"trade_no":       tradeNo,
			"payment_method": PaymentMethodAlipayDirect,
			"amount_fen":     quote.AmountFen,
			"amount_cny":     amountFormatted,
			"description":    quote.Description,
			"action_url":     form.ActionURL,
			"fields":         form.Fields,
			"qr_embed": gin.H{
				"action_url": qrForm.ActionURL,
				"fields":     qrForm.Fields,
				"width":      beefTVMembershipAlipayQRWidth,
			},
			"expires_at": expiresAt.Format(time.RFC3339),
			"order":      projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
		})
	}
}

// ReconcileBeefTVMembershipOrder actively queries WeChat Pay or Alipay for an
// owned membership order and atomically activates the membership/seats once paid.
// Route: POST /api/beeftv/membership/orders/reconcile
func ReconcileBeefTVMembershipOrder(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	var req struct {
		TradeNo string `json:"trade_no"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TradeNo) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "会员订单号不能为空", "Order ID is required.")})
		return
	}
	tradeNo := strings.TrimSpace(req.TradeNo)
	order, err := model.FindBeefTVMembershipOrderByTradeNo(tradeNo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if order == nil || order.UserID != userID {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": beefTVSiteMsg(c, "会员订单不存在", "Membership order not found.")})
		return
	}
	site := middleware.GetSiteContext(c)
	orderCurrency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if orderCurrency == "" {
		orderCurrency = "CNY"
	}
	if (site.Market == service.SiteMarketGlobal && orderCurrency != "USD") ||
		(site.Market == service.SiteMarketEnterprise && orderCurrency == "USD") {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": beefTVSiteMsg(c, "会员订单不存在", "Membership order not found.")})
		return
	}
	if order.Status == common.TopUpStatusSuccess {
		common.ApiSuccess(c, gin.H{
			"status":  common.TopUpStatusSuccess,
			"settled": true,
			"order":   projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
		})
		return
	}
	if order.Status != common.TopUpStatusPending {
		common.ApiSuccess(c, gin.H{
			"status":  order.Status,
			"settled": false,
			"order":   projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
		})
		return
	}

	switch order.PaymentMethod {
	case PaymentMethodAnywayCard:
		cfg := setting.GetGlobalAnywayConfiguration()
		if strings.TrimSpace(cfg.MerchantAPIKey) == "" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Card checkout is temporarily unavailable"})
			return
		}
		if strings.TrimSpace(order.ProviderCheckoutID) == "" {
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"message":     "Checkout session is not confirmed yet. Please check again shortly.",
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}
		qCtx, cancel := context.WithTimeout(c.Request.Context(), weChatNativeRequestTimeout)
		defer cancel()
		session, qErr := getAnywayCheckoutSession(qCtx, order.ProviderCheckoutID, cfg)
		if qErr != nil {
			log.Printf("membership anyway reconcile session failed: trade_no=%s err=%v", order.TradeNo, qErr)
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"message":     "Unable to verify payment status right now. Please try again shortly.",
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}
		if session.ID != order.ProviderCheckoutID || session.MerchantReference != order.TradeNo ||
			session.Amount != order.AmountFen || !strings.EqualFold(session.Currency, "USD") ||
			(session.Provider != "" && !strings.EqualFold(session.Provider, "STRIPE")) ||
			(session.Product.ProductID != "" && !cfg.AcceptsSettlementProduct(session.Product.ProductID)) {
			common.SecurityAlert("anyway_membership_reconcile_mismatch", fmt.Sprintf("trade_no=%s user_id=%d", order.TradeNo, userID))
			common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "Payment verification mismatch. Please contact support."})
			return
		}
		if strings.TrimSpace(session.OrderID) != "" {
			authoritative, oErr := getAnywayOrder(session.OrderID, cfg)
			if oErr != nil {
				log.Printf("membership anyway reconcile order failed: trade_no=%s order_id=%s err=%v", order.TradeNo, session.OrderID, oErr)
				common.ApiSuccess(c, gin.H{
					"status":      common.TopUpStatusPending,
					"settled":     false,
					"retry_after": beefTVMembershipReconcileRetryAfterSec,
					"message":     "Unable to verify payment status right now. Please try again shortly.",
					"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
				})
				return
			}
			if authoritative.OrderID == session.OrderID && strings.EqualFold(authoritative.Status, "PAID") {
				LockOrder(order.TradeNo)
				completedOrder, res, _, compErr := settleVerifiedAnywayMembershipOrder(order, authoritative, cfg, "Anyway Card")
				UnlockOrder(order.TradeNo)
				if compErr != nil {
					log.Printf("membership anyway reconcile complete failed: trade_no=%s err=%v", order.TradeNo, compErr)
					common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "Payment received but activation failed. Please contact support."})
					return
				}
				payload := gin.H{
					"status":      common.TopUpStatusSuccess,
					"settled":     true,
					"trade_state": authoritative.Status,
					"order":       projectBeefTVMembershipOrderForMarket(*completedOrder, middleware.GetSiteContext(c).Market),
				}
				if res != nil {
					payload["membership"] = res.Membership
					if res.Team != nil {
						payload["team"] = gin.H{"id": res.Team.PublicID, "name": res.Team.Name}
					}
				}
				common.ApiSuccess(c, payload)
				return
			}
			if authoritative.OrderID == session.OrderID && authoritative.MerchantReference == order.TradeNo && strings.EqualFold(authoritative.Status, "FAILED") {
				if strings.EqualFold(session.Status, "EXPIRED") || strings.EqualFold(session.Status, "CANCELED") || strings.EqualFold(session.Status, "CANCELLED") {
					expireOrReturnSettledMembershipOrder(c, order, session.Status)
					return
				}
				common.ApiSuccess(c, gin.H{
					"status":      common.TopUpStatusPending,
					"settled":     false,
					"trade_state": authoritative.Status,
					"retry_after": beefTVMembershipReconcileRetryAfterSec,
					"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
				})
				return
			}
		}
		if strings.EqualFold(session.Status, "EXPIRED") || strings.EqualFold(session.Status, "CANCELED") || strings.EqualFold(session.Status, "CANCELLED") {
			expireOrReturnSettledMembershipOrder(c, order, session.Status)
			return
		}
		common.ApiSuccess(c, gin.H{
			"status":      common.TopUpStatusPending,
			"settled":     false,
			"trade_state": session.Status,
			"retry_after": beefTVMembershipReconcileRetryAfterSec,
			"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
		})
		return

	case PaymentMethodWeChatNative:
		cfg := operation_setting.GetWeChatPayNativeConfig()
		if !cfg.Configured() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "微信支付暂不可用，请稍后重试"})
			return
		}
		client, cErr := newWeChatPayNativeClient(cfg)
		if cErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "微信支付暂不可用，请稍后重试"})
			return
		}
		qCtx, cancel := context.WithTimeout(c.Request.Context(), weChatNativeRequestTimeout)
		defer cancel()
		tx, qErr := client.QueryOrderByOutTradeNo(qCtx, order.TradeNo)
		if qErr != nil {
			log.Printf("membership wechat reconcile query failed: trade_no=%s err=%v", order.TradeNo, qErr)
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"message":     "查询支付结果失败，请稍后重试",
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}
		if tx.OutTradeNo != order.TradeNo || tx.AppID != cfg.AppID || tx.MchID != cfg.MchID {
			common.SecurityAlert("wechatpay_membership_reconcile_mismatch", fmt.Sprintf("trade_no=%s user_id=%d", order.TradeNo, userID))
			common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "支付结果校验失败，请联系管理员"})
			return
		}
		switch tx.TradeState {
		case "SUCCESS":
			if tx.Amount.Currency != "CNY" || tx.Amount.Total != order.AmountFen || strings.TrimSpace(tx.TransactionID) == "" {
				common.SecurityAlert("wechatpay_membership_amount_mismatch", fmt.Sprintf("trade_no=%s paid=%d expected=%d", order.TradeNo, tx.Amount.Total, order.AmountFen))
				common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "支付金额校验失败，请联系管理员"})
				return
			}
			LockOrder(order.TradeNo)
			completedOrder, res, transitioned, compErr := model.CompleteBeefTVMembershipOrder(order.TradeNo, tx.TransactionID, tx.Amount.Total, time.Now())
			UnlockOrder(order.TradeNo)
			if compErr != nil {
				log.Printf("membership wechat reconcile complete failed: trade_no=%s err=%v", order.TradeNo, compErr)
				common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "支付已确认但开通失败，请联系管理员处理"})
				return
			}
			if transitioned {
				_ = model.InvalidateUserCache(order.UserID)
				recordBeefTVMembershipPurchaseLog(completedOrder, res, "微信支付")
			}
			payload := gin.H{
				"status":      common.TopUpStatusSuccess,
				"settled":     true,
				"trade_state": tx.TradeState,
				"order":       projectBeefTVMembershipOrderForMarket(*completedOrder, middleware.GetSiteContext(c).Market),
			}
			if res != nil {
				payload["membership"] = res.Membership
				if res.Team != nil {
					payload["team"] = gin.H{"id": res.Team.PublicID, "name": res.Team.Name}
				}
			}
			common.ApiSuccess(c, payload)
			return
		case "CLOSED", "REVOKED":
			expireOrReturnSettledMembershipOrder(c, order, tx.TradeState)
			return
		case "REFUND":
			common.ApiSuccess(c, gin.H{"status": order.Status, "settled": false, "trade_state": tx.TradeState, "message": "此付款涉及退款，请凭订单号联系支持核查"})
			return
		default:
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"trade_state": tx.TradeState,
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}

	case PaymentMethodAlipayDirect:
		cfg := operation_setting.GetAlipayDirectConfig()
		if !cfg.Configured() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝支付暂不可用，请稍后重试"})
			return
		}
		client, cErr := newAlipayDirectClient(cfg)
		if cErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "支付宝支付暂不可用，请稍后重试"})
			return
		}
		qCtx, cancel := context.WithTimeout(c.Request.Context(), alipayDirectRequestTimeout)
		defer cancel()
		res, qErr := client.QueryOrder(qCtx, order.TradeNo)
		if qErr != nil {
			log.Printf("membership alipay reconcile query failed: trade_no=%s err=%v", order.TradeNo, qErr)
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"message":     "查询支付结果失败，请稍后重试",
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}
		if res.NotExist {
			if order.ExpiresAt > 0 && time.Now().Unix() > order.ExpiresAt+60 {
				expireOrReturnSettledMembershipOrder(c, order, "ACQ.TRADE_NOT_EXIST")
				return
			}
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"trade_state": "ACQ.TRADE_NOT_EXIST",
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}
		if res.OutTradeNo != order.TradeNo ||
			(strings.TrimSpace(cfg.SellerID) != "" && res.SellerID != "" && res.SellerID != strings.TrimSpace(cfg.SellerID)) {
			common.SecurityAlert("alipay_membership_reconcile_mismatch", fmt.Sprintf("trade_no=%s user_id=%d", order.TradeNo, userID))
			common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "支付结果校验失败，请联系管理员"})
			return
		}
		if isAlipayPositiveFee(res.RefundFee) || strings.TrimSpace(res.GmtRefund) != "" {
			common.ApiSuccess(c, gin.H{"status": order.Status, "settled": false, "message": "此付款涉及退款，请凭订单号联系支持核查"})
			return
		}
		switch res.TradeStatus {
		case "TRADE_SUCCESS", "TRADE_FINISHED":
			paidFen, pErr := epayMoneyToCents(res.TotalAmount)
			if pErr != nil || paidFen != order.AmountFen || strings.TrimSpace(res.TradeNo) == "" {
				common.SecurityAlert("alipay_membership_amount_mismatch", fmt.Sprintf("trade_no=%s total=%s expected=%d", order.TradeNo, res.TotalAmount, order.AmountFen))
				common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "支付金额校验失败，请联系管理员"})
				return
			}
			LockOrder(order.TradeNo)
			completedOrder, subRes, transitioned, compErr := model.CompleteBeefTVMembershipOrder(order.TradeNo, res.TradeNo, paidFen, time.Now())
			UnlockOrder(order.TradeNo)
			if compErr != nil {
				log.Printf("membership alipay reconcile complete failed: trade_no=%s err=%v", order.TradeNo, compErr)
				common.ApiSuccess(c, gin.H{"status": common.TopUpStatusPending, "settled": false, "message": "支付已确认但开通失败，请联系管理员处理"})
				return
			}
			if transitioned {
				_ = model.InvalidateUserCache(order.UserID)
				recordBeefTVMembershipPurchaseLog(completedOrder, subRes, "支付宝")
			}
			payload := gin.H{
				"status":      common.TopUpStatusSuccess,
				"settled":     true,
				"trade_state": res.TradeStatus,
				"order":       projectBeefTVMembershipOrderForMarket(*completedOrder, middleware.GetSiteContext(c).Market),
			}
			if subRes != nil {
				payload["membership"] = subRes.Membership
				if subRes.Team != nil {
					payload["team"] = gin.H{"id": subRes.Team.PublicID, "name": subRes.Team.Name}
				}
			}
			common.ApiSuccess(c, payload)
			return
		case "TRADE_CLOSED":
			expireOrReturnSettledMembershipOrder(c, order, res.TradeStatus)
			return
		default:
			common.ApiSuccess(c, gin.H{
				"status":      common.TopUpStatusPending,
				"settled":     false,
				"trade_state": res.TradeStatus,
				"retry_after": beefTVMembershipReconcileRetryAfterSec,
				"order":       projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
			})
			return
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "不支持的支付方式", "Unsupported payment method.")})
	}
}

// expireOrReturnSettledMembershipOrder re-reads the order under LockOrder before
// expiring so a concurrent webhook settlement is never misreported as expired.
func expireOrReturnSettledMembershipOrder(c *gin.Context, order *model.BeefTVMembershipOrder, tradeState string) {
	LockOrder(order.TradeNo)
	latest, rErr := model.FindBeefTVMembershipOrderByTradeNo(order.TradeNo)
	if rErr == nil && latest != nil && latest.Status == common.TopUpStatusSuccess {
		UnlockOrder(order.TradeNo)
		common.ApiSuccess(c, gin.H{
			"status":      common.TopUpStatusSuccess,
			"settled":     true,
			"trade_state": tradeState,
			"order":       projectBeefTVMembershipOrderForMarket(*latest, middleware.GetSiteContext(c).Market),
		})
		return
	}
	nowUnix := time.Now().Unix()
	_ = model.ExpireBeefTVMembershipOrder(order.TradeNo, nowUnix)
	latest, _ = model.FindBeefTVMembershipOrderByTradeNo(order.TradeNo)
	UnlockOrder(order.TradeNo)
	view := *order
	if latest != nil {
		view = *latest
	} else {
		view.Status = common.TopUpStatusExpired
	}
	common.ApiSuccess(c, gin.H{
		"status":      view.Status,
		"settled":     view.Status == common.TopUpStatusSuccess,
		"trade_state": tradeState,
		"order":       projectBeefTVMembershipOrderForMarket(view, middleware.GetSiteContext(c).Market),
	})
}

// settleVerifiedAnywayMembershipOrder validates every authoritative Anyway order
// fact against the stored USD membership order and completes activation atomically.
// Caller must hold LockOrder(order.TradeNo).
func settleVerifiedAnywayMembershipOrder(order *model.BeefTVMembershipOrder, authoritative service.AnywayOrder, config setting.GlobalAnywayConfiguration, channelLabel string) (*model.BeefTVMembershipOrder, *model.BeefTVSubscribeResult, bool, error) {
	if order == nil || order.PaymentMethod != PaymentMethodAnywayCard || !strings.EqualFold(strings.TrimSpace(order.Currency), "USD") {
		return nil, nil, false, errors.New("membership order channel or currency mismatch")
	}
	if !strings.EqualFold(authoritative.Status, "PAID") {
		return nil, nil, false, errors.New("Anyway order is not paid")
	}
	if authoritative.Refunded || authoritative.AmountRefunded > 0 || authoritative.Disputed {
		return nil, nil, false, errors.New("Anyway order requires refund or dispute reconciliation")
	}
	if !strings.EqualFold(strings.TrimSpace(authoritative.Currency), "USD") ||
		authoritative.MerchantReference != order.TradeNo ||
		!config.AcceptsSettlementProduct(authoritative.ProductID) ||
		strings.TrimSpace(order.ProviderCheckoutID) == "" ||
		authoritative.CheckoutSessionID != order.ProviderCheckoutID ||
		authoritative.AmountCents != order.AmountFen ||
		strings.TrimSpace(authoritative.OrderID) == "" {
		return nil, nil, false, errors.New("Anyway membership order facts mismatch")
	}
	completed, subRes, transitioned, compErr := model.CompleteBeefTVMembershipOrder(order.TradeNo, authoritative.OrderID, authoritative.AmountCents, time.Now())
	if compErr != nil {
		return nil, nil, false, compErr
	}
	if transitioned {
		_ = model.InvalidateUserCache(completed.UserID)
		recordBeefTVMembershipPurchaseLog(completed, subRes, channelLabel)
	}
	return completed, subRes, transitioned, nil
}

// handleAnywayMembershipNotify settles verified Anyway webhooks for AWM...
// standalone BeefTV Global USD membership orders without touching compute wallets.
func handleAnywayMembershipNotify(c *gin.Context, authoritative service.AnywayOrder, config setting.GlobalAnywayConfiguration, webhookID string) {
	LockOrder(authoritative.MerchantReference)
	defer UnlockOrder(authoritative.MerchantReference)

	if webhookID != "" && common.IsWebhookEventProcessed("anyway:"+webhookID) {
		c.JSON(http.StatusOK, gin.H{"success": true, "replayed": true})
		return
	}

	order, err := model.FindBeefTVMembershipOrderByTradeNo(authoritative.MerchantReference)
	if err != nil {
		log.Printf("anyway membership notify query failed: trade_no=%s err=%v", authoritative.MerchantReference, err)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if order == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "membership order not found"})
		return
	}
	if order.Status != common.TopUpStatusPending && order.Status != common.TopUpStatusSuccess {
		common.SecurityAlert("anyway_membership_status_mismatch", fmt.Sprintf("trade_no=%s status=%s", order.TradeNo, order.Status))
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid membership order status"})
		return
	}
	_, _, transitioned, compErr := settleVerifiedAnywayMembershipOrder(order, authoritative, config, "Anyway Card webhook")
	if compErr != nil {
		log.Printf("anyway membership notify settle failed: trade_no=%s err=%v", order.TradeNo, compErr)
		if errors.Is(compErr, model.ErrDatabase) {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": compErr.Error()})
		return
	}
	if webhookID != "" {
		common.MarkWebhookEventProcessed("anyway:" + webhookID)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "replayed": !transitioned})
}

// handleWeChatMembershipNotify settles verified WeChat Pay Native callbacks for
// WXM... standalone BeefTV membership orders.
func handleWeChatMembershipNotify(c *gin.Context, tx *service.WeChatPayTransaction, dedupKey string) {
	LockOrder(tx.OutTradeNo)
	defer UnlockOrder(tx.OutTradeNo)

	order, err := model.FindBeefTVMembershipOrderByTradeNo(tx.OutTradeNo)
	if err != nil {
		log.Printf("wechat membership notify query failed: trade_no=%s err=%v", tx.OutTradeNo, err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": "FAIL", "message": "database error"})
		return
	}
	if order == nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "order not found"})
		return
	}
	if order.PaymentMethod != PaymentMethodWeChatNative {
		common.SecurityAlert("wechatpay_membership_order_mismatch", fmt.Sprintf("trade_no=%s", tx.OutTradeNo))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "order channel mismatch"})
		return
	}
	if tx.Amount.Total != order.AmountFen {
		common.SecurityAlert("wechatpay_membership_amount_mismatch", fmt.Sprintf("trade_no=%s paid=%d expected=%d", tx.OutTradeNo, tx.Amount.Total, order.AmountFen))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "amount mismatch"})
		return
	}
	if order.Status != common.TopUpStatusPending && order.Status != common.TopUpStatusSuccess {
		common.SecurityAlert("wechatpay_membership_status_mismatch", fmt.Sprintf("trade_no=%s status=%s", tx.OutTradeNo, order.Status))
		c.JSON(http.StatusBadRequest, gin.H{"code": "FAIL", "message": "invalid order status"})
		return
	}

	completed, subRes, transitioned, compErr := model.CompleteBeefTVMembershipOrder(tx.OutTradeNo, tx.TransactionID, tx.Amount.Total, time.Now())
	if compErr != nil {
		log.Printf("wechat membership notify complete failed: trade_no=%s err=%v", tx.OutTradeNo, compErr)
		c.JSON(http.StatusInternalServerError, gin.H{"code": "FAIL", "message": "settlement failed"})
		return
	}
	if transitioned {
		_ = model.InvalidateUserCache(completed.UserID)
		recordBeefTVMembershipPurchaseLog(completed, subRes, "微信支付回调")
	}
	common.MarkWebhookEventProcessed(dedupKey)
	c.JSON(http.StatusOK, gin.H{"code": "SUCCESS", "message": "成功"})
}

// handleAlipayMembershipNotify settles verified Alipay Direct callbacks for
// ALM... standalone BeefTV membership orders.
func handleAlipayMembershipNotify(c *gin.Context, outTradeNo, alipayTradeNo, totalAmount, dedupKey string) {
	LockOrder(outTradeNo)
	defer UnlockOrder(outTradeNo)

	order, err := model.FindBeefTVMembershipOrderByTradeNo(outTradeNo)
	if err != nil {
		log.Printf("alipay membership notify query failed: trade_no=%s err=%v", outTradeNo, err)
		c.String(http.StatusInternalServerError, "failure")
		return
	}
	if order == nil {
		c.String(http.StatusBadRequest, "failure")
		return
	}
	if order.PaymentMethod != PaymentMethodAlipayDirect {
		common.SecurityAlert("alipay_membership_order_mismatch", fmt.Sprintf("trade_no=%s", outTradeNo))
		c.String(http.StatusBadRequest, "failure")
		return
	}
	paidFen, pErr := epayMoneyToCents(totalAmount)
	if pErr != nil || paidFen != order.AmountFen {
		common.SecurityAlert("alipay_membership_amount_mismatch", fmt.Sprintf("trade_no=%s total=%s expected=%d", outTradeNo, totalAmount, order.AmountFen))
		c.String(http.StatusBadRequest, "failure")
		return
	}
	if order.Status != common.TopUpStatusPending && order.Status != common.TopUpStatusSuccess {
		common.SecurityAlert("alipay_membership_status_mismatch", fmt.Sprintf("trade_no=%s status=%s", outTradeNo, order.Status))
		c.String(http.StatusBadRequest, "failure")
		return
	}

	completed, subRes, transitioned, compErr := model.CompleteBeefTVMembershipOrder(outTradeNo, alipayTradeNo, paidFen, time.Now())
	if compErr != nil {
		log.Printf("alipay membership notify complete failed: trade_no=%s err=%v", outTradeNo, compErr)
		c.String(http.StatusInternalServerError, "failure")
		return
	}
	if transitioned {
		_ = model.InvalidateUserCache(completed.UserID)
		recordBeefTVMembershipPurchaseLog(completed, subRes, "支付宝回调")
	}
	common.MarkWebhookEventProcessed(dedupKey)
	c.String(http.StatusOK, "success")
}

const alipayMembershipIframeReturnSuccessHTML = `<!doctype html>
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
<p>会员状态正在自动同步</p>
</main>
</body>
</html>`

// handleAlipayMembershipReturn handles Alipay sync browser return & embedded QR iframe return
// for ALM... standalone membership orders without crediting anything.
func handleAlipayMembershipReturn(c *gin.Context, outTradeNo string, queryValues url.Values) {
	order, err := model.FindBeefTVMembershipOrderByTradeNo(outTradeNo)
	if err != nil || order == nil || order.PaymentMethod != PaymentMethodAlipayDirect {
		c.String(http.StatusBadRequest, "无法确认会员订单，请返回原付款页面查看支付结果。")
		return
	}
	cleanPath := strings.TrimRight(c.Request.URL.Path, "/")
	isEmbedReturn := strings.HasSuffix(cleanPath, "/return/embed") ||
		strings.EqualFold(strings.TrimSpace(c.GetHeader("Sec-Fetch-Dest")), "iframe")
	if isEmbedReturn {
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'")
		tradeStatus := strings.TrimSpace(queryValues.Get("trade_status"))
		showSuccess := (order.Status == common.TopUpStatusPending || order.Status == common.TopUpStatusSuccess) &&
			(tradeStatus == "" || tradeStatus == "TRADE_SUCCESS" || tradeStatus == "TRADE_FINISHED")
		if showSuccess {
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(alipayMembershipIframeReturnSuccessHTML))
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(alipayIframeReturnUpdatedHTML))
		return
	}
	origin := service.SiteContextForTopUp(&model.TopUp{
		ProductType: model.TopUpProductTypeEnterpriseCredit,
		EntryHost:   order.EntryHost,
	}).AppOrigin
	if strings.TrimSpace(origin) == "" {
		origin = "https://beeftv.cn"
	}
	target, pErr := url.Parse(strings.TrimRight(origin, "/") + "/console/cloud-space")
	if pErr != nil {
		c.String(http.StatusInternalServerError, "无法打开会员页面，请返回原付款页面查看支付结果。")
		return
	}
	q := target.Query()
	q.Set("tab", "plans")
	q.Set("payment_return", "1")
	q.Set("order_id", order.TradeNo)
	target.RawQuery = q.Encode()
	c.Redirect(http.StatusFound, target.String())
}

// GetDesktopBeefTVMembership exposes standalone membership plans, spaces, payment
// methods, and recent membership orders to an authenticated BeefTV Desktop client.
// Route: GET /v1/beeftv/membership (TokenAuth + loadBeefTVConnection)
func GetDesktopBeefTVMembership(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	if _, _, _, ok := loadBeefTVMembershipConnection(c); !ok {
		return
	}
	GetBeefTVMembership(c)
}

// CreateDesktopBeefTVMembershipCheckout creates a standalone WeChat Native or
// Alipay Direct (embedded QR) membership/seat order for a connected Desktop client.
// It never touches compute wallet balances or creates auto-deduct agreements.
// Route: POST /v1/beeftv/membership/orders/checkout (TokenAuth + loadBeefTVMembershipConnection)
func CreateDesktopBeefTVMembershipCheckout(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	if _, _, _, ok := loadBeefTVMembershipConnection(c); !ok {
		return
	}
	CreateBeefTVMembershipCheckout(c)
}

// GetDesktopBeefTVMembershipOrderStatus returns read-only order status for an owned
// membership order without querying upstream payment gateways or consuming reconcile limits.
// Route: GET /v1/beeftv/membership/orders/status (TokenAuth + DesktopTopUpStatusRateLimit)
func GetDesktopBeefTVMembershipOrderStatus(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, _, user, ok := loadBeefTVMembershipConnection(c)
	if !ok {
		return
	}
	tradeNo := strings.TrimSpace(c.Query("trade_no"))
	if tradeNo == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "会员订单号不能为空", "Order ID is required.")})
		return
	}
	order, err := model.FindBeefTVMembershipOrderByTradeNo(tradeNo)
	if err != nil {
		log.Printf("beeftv desktop membership status query failed: trade_no=%s user_id=%d err=%v", tradeNo, user.Id, err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": beefTVSiteMsg(c, "查询会员订单状态暂不可用，请稍后重试", "Unable to check order status right now. Please try again shortly.")})
		return
	}
	if order == nil || order.UserID != user.Id {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": beefTVSiteMsg(c, "会员订单不存在", "Membership order not found.")})
		return
	}
	site := middleware.GetSiteContext(c)
	orderCurrency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if orderCurrency == "" {
		orderCurrency = "CNY"
	}
	if (site.Market == service.SiteMarketGlobal && orderCurrency != "USD") ||
		(site.Market == service.SiteMarketEnterprise && orderCurrency == "USD") {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": beefTVSiteMsg(c, "会员订单不存在", "Membership order not found.")})
		return
	}
	common.ApiSuccess(c, gin.H{
		"trade_no": order.TradeNo,
		"status":   order.Status,
		"settled":  order.Status == common.TopUpStatusSuccess,
		"order":    projectBeefTVMembershipOrderForMarket(*order, middleware.GetSiteContext(c).Market),
	})
}

// ReconcileDesktopBeefTVMembershipOrder actively queries WeChat Pay or Alipay
// for an owned desktop membership order and settles it atomically.
// Route: POST /v1/beeftv/membership/orders/reconcile (TokenAuth + EpayReconcileRateLimit)
func ReconcileDesktopBeefTVMembershipOrder(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	if _, _, _, ok := loadBeefTVMembershipConnection(c); !ok {
		return
	}
	ReconcileBeefTVMembershipOrder(c)
}
