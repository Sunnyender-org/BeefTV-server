package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func migrateBeefTVMembershipOrderTestTables(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVMembershipOrder{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncCanvasRevision{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
	))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())
}

func TestBeefTVMembershipDirectWeChatCheckoutNotifyReconcileAndWalletIsolation(t *testing.T) {
	var createdOutTradeNo string
	var createdTotal int64
	var queryState = "NOTPAY"

	fix, _ := setupWeChatNativeControllerTest(t, func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
			var body struct {
				OutTradeNo  string `json:"out_trade_no"`
				Description string `json:"description"`
				Amount      struct {
					Total int64 `json:"total"`
				} `json:"amount"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			createdOutTradeNo = body.OutTradeNo
			createdTotal = body.Amount.Total
			f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=beeftvpro01"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"):
			outTradeNo := strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/")
			resp := map[string]any{
				"appid":          f.cfg.AppID,
				"mchid":          f.cfg.MchID,
				"out_trade_no":   outTradeNo,
				"transaction_id": "4200002499202612130001",
				"trade_state":    queryState,
				"amount": map[string]any{
					"total":    createdTotal,
					"currency": "CNY",
				},
			}
			raw, _ := json.Marshal(resp)
			f.writeSignedWeChatResponse(t, w, http.StatusOK, raw)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	migrateBeefTVMembershipOrderTestTables(t)

	// Give user compute wallet balance and assert it is NEVER deducted by membership payment.
	require.NoError(t, model.IncreaseUserQuotaForMarket(fix.user.Id, model.WalletMarketEnterprise, 1000*500000))
	walletBefore, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)

	// 1. Create Pro monthly checkout via WeChat Native.
	wCheckout := callWeChatController(t, http.MethodPost, "beeftv.cn", "/api/beeftv/membership/orders/checkout", fix.user.Id,
		`{"action":"subscribe","plan_code":"pro","billing_cycle":"monthly","payment_method":"wechat_native"}`,
		CreateBeefTVMembershipCheckout)
	require.Equal(t, http.StatusOK, wCheckout.Code, wCheckout.Body.String())
	var checkoutResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo       string `json:"trade_no"`
			CodeURL       string `json:"code_url"`
			AmountFen     int64  `json:"amount_fen"`
			AmountCNY     string `json:"amount_cny"`
			PaymentMethod string `json:"payment_method"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCheckout.Body.Bytes(), &checkoutResp))
	require.True(t, checkoutResp.Success)
	require.True(t, strings.HasPrefix(checkoutResp.Data.TradeNo, "WXM"))
	require.Equal(t, "weixin://wxpay/bizpayurl?pr=beeftvpro01", checkoutResp.Data.CodeURL)
	require.Equal(t, int64(2900), checkoutResp.Data.AmountFen)
	require.Equal(t, "29.00", checkoutResp.Data.AmountCNY)
	require.Equal(t, createdOutTradeNo, checkoutResp.Data.TradeNo)
	require.Equal(t, int64(2900), createdTotal)

	// 2. Amount mismatch callback must be rejected without activating membership.
	badReq := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   checkoutResp.Data.TradeNo,
		"transaction_id": "4200002499202612139999",
		"trade_state":    "SUCCESS",
		"amount":         map[string]any{"total": 100, "currency": "CNY"},
	}, time.Now().Unix(), "", nil, nil)
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.POST("/api/payments/wechat/notify", WeChatPayNativeNotify)
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, badReq)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// 3. Valid signed WeChat callback activates Pro membership atomically.
	okReq := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   checkoutResp.Data.TradeNo,
		"transaction_id": "4200002499202612130001",
		"trade_state":    "SUCCESS",
		"amount":         map[string]any{"total": 2900, "currency": "CNY"},
	}, time.Now().Unix(), "", nil, nil)
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, okReq)
	require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())

	eff, err := model.ResolveEffectiveUserMembership(fix.user.Id, time.Now().Unix())
	require.NoError(t, err)
	require.Equal(t, model.BeefTVPlanPro, eff.PlanCode)
	require.Equal(t, model.BeefTVMembershipStatusActive, eff.Status)
	firstPeriodEnd := eff.CurrentPeriodEnd

	// 4. Replay callback + active reconcile are strictly idempotent (period NOT doubled).
	okReplay := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   checkoutResp.Data.TradeNo,
		"transaction_id": "4200002499202612130001",
		"trade_state":    "SUCCESS",
		"amount":         map[string]any{"total": 2900, "currency": "CNY"},
	}, time.Now().Unix(), "", nil, nil)
	wReplay := httptest.NewRecorder()
	r.ServeHTTP(wReplay, okReplay)
	require.Equal(t, http.StatusOK, wReplay.Code)

	queryState = "SUCCESS"
	wRec := callWeChatController(t, http.MethodPost, "beeftv.cn", "/api/beeftv/membership/orders/reconcile", fix.user.Id,
		fmt.Sprintf(`{"trade_no":%q}`, checkoutResp.Data.TradeNo),
		ReconcileBeefTVMembershipOrder)
	require.Equal(t, http.StatusOK, wRec.Code, wRec.Body.String())
	require.Contains(t, wRec.Body.String(), `"settled":true`)

	effAfter, err := model.ResolveEffectiveUserMembership(fix.user.Id, time.Now().Unix())
	require.NoError(t, err)
	require.Equal(t, firstPeriodEnd, effAfter.CurrentPeriodEnd, "replay must not stack period twice")

	// 5. Compute wallet balance must remain 100% untouched.
	walletAfter, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, walletBefore.Quota, walletAfter.Quota)
}

func TestBeefTVMembershipDirectAlipayStudioSeatsNotifyReturnAndReconcile(t *testing.T) {
	var queryTradeNo string
	var queryAmount string
	var queryStatus = "TRADE_SUCCESS"

	fix, _ := setupAlipayDirectControllerTest(t, func(f *alipayDirectTestFixture, w http.ResponseWriter, r *http.Request) {
		var respObj map[string]any
		if queryStatus == "NOT_EXIST" {
			respObj = map[string]any{
				"code":     "40004",
				"msg":      "Business Failed",
				"sub_code": "ACQ.TRADE_NOT_EXIST",
				"sub_msg":  "交易不存在",
			}
		} else {
			respObj = map[string]any{
				"code":         "10000",
				"msg":          "Success",
				"out_trade_no": queryTradeNo,
				"trade_no":     "2026121322001400001122",
				"seller_id":    f.cfg.SellerID,
				"trade_status": queryStatus,
				"total_amount": queryAmount,
			}
		}
		respBytes, _ := json.Marshal(respObj)
		sig := f.signAlipayRaw(t, respBytes)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"alipay_trade_query_response":%s,"sign":%q}`, string(respBytes), sig)
	})
	migrateBeefTVMembershipOrderTestTables(t)

	require.NoError(t, model.IncreaseUserQuotaForMarket(fix.user.Id, model.WalletMarketEnterprise, 500*500000))
	walletBefore, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)

	// 1. Checkout Studio monthly creating a new team via Alipay Direct (embedded QR mode).
	cCheckout, wCheckout := enterpriseContextForAlipay(http.MethodPost, "/api/beeftv/membership/orders/checkout",
		[]byte(`{"action":"subscribe","plan_code":"studio","billing_cycle":"monthly","team_name":"铝厂制片组","payment_method":"alipay_direct"}`),
		fix.user.Id)
	CreateBeefTVMembershipCheckout(cCheckout)
	require.Equal(t, http.StatusOK, wCheckout.Code, wCheckout.Body.String())

	var checkoutResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo   string `json:"trade_no"`
			AmountFen int64  `json:"amount_fen"`
			AmountCNY string `json:"amount_cny"`
			QREmbed   struct {
				ActionURL string            `json:"action_url"`
				Fields    map[string]string `json:"fields"`
				Width     int               `json:"width"`
			} `json:"qr_embed"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCheckout.Body.Bytes(), &checkoutResp))
	require.True(t, checkoutResp.Success)
	require.True(t, strings.HasPrefix(checkoutResp.Data.TradeNo, "ALM"))
	require.Equal(t, int64(29900), checkoutResp.Data.AmountFen)
	require.Equal(t, "299.00", checkoutResp.Data.AmountCNY)
	require.Equal(t, "alipay.trade.page.pay", checkoutResp.Data.QREmbed.Fields["method"])
	require.Contains(t, checkoutResp.Data.QREmbed.Fields["biz_content"], `"qr_pay_mode":"4"`)
	require.Contains(t, checkoutResp.Data.QREmbed.Fields["return_url"], "/return/embed")

	// 2. Signed Alipay embed return renders compact confirmation HTML (without crediting).
	embedQuery := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": checkoutResp.Data.TradeNo,
		"trade_no":     "2026121322001400001122",
		"total_amount": "299.00",
	})
	r := gin.New()
	r.Use(middleware.SiteContext())
	r.POST("/api/payments/alipay/notify", AlipayDirectNotify)
	r.GET("/api/payments/alipay/return", AlipayDirectReturn)
	r.GET("/api/payments/alipay/return/embed", AlipayDirectReturn)

	wEmbed := httptest.NewRecorder()
	reqEmbed := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/payments/alipay/return/embed?"+embedQuery.Encode(), nil)
	r.ServeHTTP(wEmbed, reqEmbed)
	require.Equal(t, http.StatusOK, wEmbed.Code)
	require.Contains(t, wEmbed.Body.String(), "会员状态正在自动同步")

	// Full return redirects to /console/cloud-space?order_id=...
	wFullRet := httptest.NewRecorder()
	reqFullRet := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/payments/alipay/return?"+embedQuery.Encode(), nil)
	r.ServeHTTP(wFullRet, reqFullRet)
	require.Equal(t, http.StatusFound, wFullRet.Code)
	require.Contains(t, wFullRet.Header().Get("Location"), "/console/cloud-space?")
	require.Contains(t, wFullRet.Header().Get("Location"), checkoutResp.Data.TradeNo)

	// 3. Alipay async notify settles the Studio team creation.
	notifyVals := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": checkoutResp.Data.TradeNo,
		"trade_no":     "2026121322001400001122",
		"trade_status": "TRADE_SUCCESS",
		"total_amount": "299.00",
	})
	wNotify := httptest.NewRecorder()
	reqNotify := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", bytes.NewBufferString(notifyVals.Encode()))
	reqNotify.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(wNotify, reqNotify)
	require.Equal(t, http.StatusOK, wNotify.Code)
	require.Equal(t, "success", wNotify.Body.String())

	teams, err := model.ListUserBeefTVTeams(fix.user.Id, time.Now())
	require.NoError(t, err)
	require.Len(t, teams, 1)
	teamID := teams[0].Team.PublicID
	require.Equal(t, "铝厂制片组", teams[0].Team.Name)
	require.Equal(t, 5, teams[0].Membership.SeatLimit)

	// 4. Add 2 extra seats via standalone Alipay Direct checkout + active reconcile.
	cSeat, wSeat := enterpriseContextForAlipay(http.MethodPost, "/api/beeftv/membership/orders/checkout",
		[]byte(fmt.Sprintf(`{"action":"add_seats","team_public_id":%q,"add_seats":2,"payment_method":"alipay_direct"}`, teamID)),
		fix.user.Id)
	CreateBeefTVMembershipCheckout(cSeat)
	require.Equal(t, http.StatusOK, wSeat.Code, wSeat.Body.String())

	var seatResp struct {
		Data struct {
			TradeNo   string `json:"trade_no"`
			AmountFen int64  `json:"amount_fen"`
			AmountCNY string `json:"amount_cny"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wSeat.Body.Bytes(), &seatResp))
	require.True(t, strings.HasPrefix(seatResp.Data.TradeNo, "ALM"))
	require.Greater(t, seatResp.Data.AmountFen, int64(0))

	queryTradeNo = seatResp.Data.TradeNo
	queryAmount = seatResp.Data.AmountCNY
	queryStatus = "TRADE_SUCCESS"

	cRec, wRec := enterpriseContextForAlipay(http.MethodPost, "/api/beeftv/membership/orders/reconcile",
		[]byte(fmt.Sprintf(`{"trade_no":%q}`, seatResp.Data.TradeNo)),
		fix.user.Id)
	ReconcileBeefTVMembershipOrder(cRec)
	require.Equal(t, http.StatusOK, wRec.Code, wRec.Body.String())
	require.Contains(t, wRec.Body.String(), `"settled":true`)

	teamsAfter, err := model.ListUserBeefTVTeams(fix.user.Id, time.Now())
	require.NoError(t, err)
	require.Len(t, teamsAfter, 1)
	require.Equal(t, 7, teamsAfter[0].Membership.SeatLimit)

	// 5. Compute wallet balance must remain completely untouched across both Studio subscribe + seat expansion.
	walletAfter, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, walletBefore.Quota, walletAfter.Quota)

	// 6. Cross-user reconcile MUST return 404 (strict ownership isolation).
	cCross, wCross := enterpriseContextForAlipay(http.MethodPost, "/api/beeftv/membership/orders/reconcile",
		[]byte(fmt.Sprintf(`{"trade_no":%q}`, seatResp.Data.TradeNo)),
		fix.user.Id+999)
	ReconcileBeefTVMembershipOrder(cCross)
	require.Equal(t, http.StatusNotFound, wCross.Code)

	// 7. Abandoned Alipay order past expires_at+60 with ACQ.TRADE_NOT_EXIST transitions cleanly to expired.
	abandonedTradeNo := "ALMABANDONED0000001"
	expiredAt := time.Now().Add(-5 * time.Minute).Unix()
	require.NoError(t, model.CreateBeefTVMembershipOrder(&model.BeefTVMembershipOrder{
		TradeNo:       abandonedTradeNo,
		UserID:        fix.user.Id,
		Action:        model.BeefTVMembershipOrderActionSubscribe,
		PlanCode:      model.BeefTVPlanPro,
		PlanName:      "Pro 个人版",
		BillingCycle:  model.BeefTVBillingCycleMonthly,
		AmountFen:     2900,
		Money:         29,
		PaymentMethod: PaymentMethodAlipayDirect,
		Status:        common.TopUpStatusPending,
		ExpiresAt:     expiredAt,
		CreateTime:    expiredAt - 180,
		UpdatedAt:     expiredAt - 180,
	}))
	queryTradeNo = abandonedTradeNo
	queryStatus = "NOT_EXIST" // causes fake server to return ACQ.TRADE_NOT_EXIST below
	cExp, wExp := enterpriseContextForAlipay(http.MethodPost, "/api/beeftv/membership/orders/reconcile",
		[]byte(fmt.Sprintf(`{"trade_no":%q}`, abandonedTradeNo)),
		fix.user.Id)
	ReconcileBeefTVMembershipOrder(cExp)
	require.Equal(t, http.StatusOK, wExp.Code, wExp.Body.String())
	require.Contains(t, wExp.Body.String(), `"status":"expired"`)
	reloadedExp, err := model.FindBeefTVMembershipOrderByTradeNo(abandonedTradeNo)
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusExpired, reloadedExp.Status)
}

func TestBeefTVDesktopMembershipCheckoutStatusReconcileAndAuthBoundary(t *testing.T) {
	var createdTradeNo string
	var queryTradeState = "NOTPAY"
	var upstreamQueryCalls int

	user, token, _ := setupBeefTVDesktopWeChatNativeFixture(t, "on", func(f *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native" {
			var req struct {
				OutTradeNo string `json:"out_trade_no"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			createdTradeNo = req.OutTradeNo
			f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=desktopmem001"}`))
			return
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/v3/pay/transactions/out-trade-no/") {
			upstreamQueryCalls++
			payload := fmt.Sprintf(`{"appid":%q,"mchid":%q,"out_trade_no":%q,"transaction_id":"4200009999202612130088","trade_state":%q,"amount":{"total":2900,"currency":"CNY"}}`,
				f.cfg.AppID, f.cfg.MchID, createdTradeNo, queryTradeState)
			f.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(payload))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	migrateBeefTVMembershipOrderTestTables(t)

	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 500*500000))
	walletBefore, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)

	// 1. Raw non-desktop API token MUST be rejected with 403 desktop_token_required.
	rawToken := &model.Token{
		UserId:         user.Id,
		Key:            "raw_non_desktop_mem_key_01",
		Status:         common.TokenStatusEnabled,
		Name:           "raw-key",
		UnlimitedQuota: true,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(rawToken).Error)
	for _, tc := range []struct {
		method, path, body string
		handler            gin.HandlerFunc
	}{
		{http.MethodGet, "/v1/beeftv/membership", "", GetDesktopBeefTVMembership},
		{http.MethodPost, "/v1/beeftv/membership/orders/checkout", `{"action":"subscribe","plan_code":"pro","billing_cycle":"monthly","payment_method":"wechat_native"}`, CreateDesktopBeefTVMembershipCheckout},
		{http.MethodGet, "/v1/beeftv/membership/orders/status?trade_no=WXM1234567890", "", GetDesktopBeefTVMembershipOrderStatus},
		{http.MethodPost, "/v1/beeftv/membership/orders/reconcile", `{"trade_no":"WXM1234567890"}`, ReconcileDesktopBeefTVMembershipOrder},
	} {
		w := callBeefTVDesktopHandler(t, tc.method, "beeftv.cn", tc.path, tc.body, user.Id, rawToken.Id, tc.handler)
		require.Equal(t, http.StatusForbidden, w.Code, tc.path+": "+w.Body.String())
		require.Contains(t, w.Body.String(), "desktop_token_required")
	}

	// 2. Desktop token reads membership info with plans & payment_methods.
	wInfo := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.cn", "/v1/beeftv/membership", "", user.Id, token.Id, GetDesktopBeefTVMembership)
	require.Equal(t, http.StatusOK, wInfo.Code, wInfo.Body.String())
	require.Equal(t, "no-store", wInfo.Header().Get("Cache-Control"))
	require.Contains(t, wInfo.Body.String(), `"wechat_native"`)
	require.Contains(t, wInfo.Body.String(), `"pro"`)

	// 3. Desktop token starts standalone Pro checkout via WeChat Native.
	wOut := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.cn", "/v1/beeftv/membership/orders/checkout",
		`{"action":"subscribe","plan_code":"pro","billing_cycle":"monthly","payment_method":"wechat_native"}`,
		user.Id, token.Id, CreateDesktopBeefTVMembershipCheckout)
	require.Equal(t, http.StatusOK, wOut.Code, wOut.Body.String())
	require.True(t, strings.HasPrefix(createdTradeNo, "WXM"))
	require.Contains(t, wOut.Body.String(), "weixin://wxpay/bizpayurl?pr=desktopmem001")

	// 4. Desktop read-only status poll returns pending without hitting upstream, and blocks cross-user reads/reconcile.
	wStatus1 := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.cn", "/v1/beeftv/membership/orders/status?trade_no="+createdTradeNo, "", user.Id, token.Id, GetDesktopBeefTVMembershipOrderStatus)
	require.Equal(t, http.StatusOK, wStatus1.Code, wStatus1.Body.String())
	require.Contains(t, wStatus1.Body.String(), `"settled":false`)
	require.Equal(t, 0, upstreamQueryCalls, "status poll must be DB-only and make zero upstream payment queries")

	otherUser := &model.User{
		Username: "other_desktop_u",
		Email:    "other_desktop_u@beeftv.local",
		AffCode:  "aff_other_dt",
		Status:   common.UserStatusEnabled,
		Password: "password",
	}
	require.NoError(t, model.DB.Create(otherUser).Error)
	otherToken := &model.Token{
		UserId:         otherUser.Id,
		Key:            "other_desktop_token_01",
		Status:         common.TokenStatusEnabled,
		Name:           "other-dt",
		UnlimitedQuota: true,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(otherToken).Error)
	require.NoError(t, model.DB.Create(&model.DesktopAuthDevice{
		TokenId:        otherToken.Id,
		UserId:         otherUser.Id,
		DeviceCodeHash: "other_dt_hash_01",
		UserCode:       "OTHR-0001",
		ClientId:       model.DesktopAuthBeefTVClientID,
		Market:         "enterprise",
		Status:         model.DesktopAuthStatusConsumed,
		ExpiresTime:    common.GetTimestamp() + 600,
	}).Error)
	wForeign := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.cn", "/v1/beeftv/membership/orders/status?trade_no="+createdTradeNo, "", otherUser.Id, otherToken.Id, GetDesktopBeefTVMembershipOrderStatus)
	require.Equal(t, http.StatusNotFound, wForeign.Code)
	wForeignRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.cn", "/v1/beeftv/membership/orders/reconcile",
		fmt.Sprintf(`{"trade_no":%q}`, createdTradeNo), otherUser.Id, otherToken.Id, ReconcileDesktopBeefTVMembershipOrder)
	require.Equal(t, http.StatusNotFound, wForeignRec.Code)
	require.Equal(t, 0, upstreamQueryCalls, "cross-user reconcile must reject before querying upstream")

	// 5. Reconcile settles the Pro membership atomically, and subsequent status reports settled=true.
	queryTradeState = "SUCCESS"
	wRec := callBeefTVDesktopHandler(t, http.MethodPost, "beeftv.cn", "/v1/beeftv/membership/orders/reconcile",
		fmt.Sprintf(`{"trade_no":%q}`, createdTradeNo), user.Id, token.Id, ReconcileDesktopBeefTVMembershipOrder)
	require.Equal(t, http.StatusOK, wRec.Code, wRec.Body.String())
	require.Contains(t, wRec.Body.String(), `"settled":true`)
	require.Equal(t, 1, upstreamQueryCalls)

	wStatus2 := callBeefTVDesktopHandler(t, http.MethodGet, "beeftv.cn", "/v1/beeftv/membership/orders/status?trade_no="+createdTradeNo, "", user.Id, token.Id, GetDesktopBeefTVMembershipOrderStatus)
	require.Equal(t, http.StatusOK, wStatus2.Code, wStatus2.Body.String())
	require.Contains(t, wStatus2.Body.String(), `"settled":true`)
	require.Equal(t, 1, upstreamQueryCalls, "post-settlement status poll must remain DB-only")

	// 6. Compute wallet balance must stay 100% untouched.
	walletAfter, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, walletBefore.Quota, walletAfter.Quota)
}
