package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stretchr/testify/require"
)

func setupGlobalAnywayMembershipTest(t *testing.T) setting.GlobalAnywayConfiguration {
	t.Helper()
	prevCfg := setting.GetGlobalAnywayConfiguration()
	prevCreate := createAnywayCheckoutSession
	prevGetSession := getAnywayCheckoutSession
	prevGetOrder := getAnywayOrder
	prevVerify := verifyAnywayWebhook

	cfg := setting.GlobalAnywayConfiguration{
		Enabled:        true,
		CardEnabled:    true,
		FlexibleAmount: true,
		MerchantAPIKey: "aw_test_key_123",
		ProductID:      "PRD26OKVZEFSAQWVD",
		PaymentLinkID:  "PL26GP2RWSS641EZ",
		PaymentLink:    "https://app.anyway.sh/pay/PL26GP2RWSS641EZ",
	}
	setting.ApplyGlobalAnywayConfiguration(cfg)
	verifyAnywayWebhook = func(http.Header, []byte, time.Time) error { return nil }

	t.Cleanup(func() {
		setting.ApplyGlobalAnywayConfiguration(prevCfg)
		createAnywayCheckoutSession = prevCreate
		getAnywayCheckoutSession = prevGetSession
		getAnywayOrder = prevGetOrder
		verifyAnywayWebhook = prevVerify
	})
	return cfg
}

func TestBeefTVGlobalMembershipAnywayCheckoutWebhookReconcileAndIsolation(t *testing.T) {
	r, owner, _, _ := setupBeefTVMembershipControllerTest(t)
	r.POST("/api/payments/anyway/webhook", AnywayWebhook)
	cfg := setupGlobalAnywayMembershipTest(t)

	// Enable dedicated mode so beeftv.ai resolves to Brand="beeftv", Market="global".
	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")

	// Seed a distinct global wallet balance to verify membership orders never deduct compute credits.
	require.NoError(t, model.IncreaseUserQuotaForMarket(owner.Id, model.WalletMarketGlobal, 50*500000))
	globalWalletBefore, err := model.GetUserWalletForMarket(owner.Id, model.WalletMarketGlobal)
	require.NoError(t, err)

	doJSON := func(host, method, path, body string, uid int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		if uid > 0 {
			req.Header.Set("X-Test-User-ID", "1")
			req.Header.Set("X-Test-User-Role", "100")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Standalone global.beefapi.com MUST be rejected (421 in dedicated mode, 404 otherwise).
	wBeefAPI := doJSON("global.beefapi.com", http.MethodGet, "/api/beeftv/membership", "", owner.Id)
	require.Contains(t, []int{http.StatusNotFound, http.StatusMisdirectedRequest}, wBeefAPI.Code)

	// 2. beeftv.ai returns USD currency, anyway_card payment method, and USD plan prices.
	wInfo := doJSON("beeftv.ai", http.MethodGet, "/api/beeftv/membership", "", owner.Id)
	require.Equal(t, http.StatusOK, wInfo.Code, wInfo.Body.String())
	var infoResp struct {
		Success bool `json:"success"`
		Data    struct {
			Currency       string `json:"currency"`
			WalletQuota    int64  `json:"wallet_quota"`
			PaymentMethods []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"payment_methods"`
			Plans []struct {
				Code                  string `json:"code"`
				MonthlyPriceUSDCents  int64  `json:"monthly_price_usd_cents"`
				YearlyPriceUSDCents   int64  `json:"yearly_price_usd_cents"`
				ExtraSeatMonthlyCents int64  `json:"extra_seat_monthly_usd_cents"`
				ExtraSeatYearlyCents  int64  `json:"extra_seat_yearly_usd_cents"`
			} `json:"plans"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wInfo.Body.Bytes(), &infoResp))
	require.True(t, infoResp.Success)
	require.Equal(t, "USD", infoResp.Data.Currency)
	require.Equal(t, int64(50*500000), infoResp.Data.WalletQuota)
	require.Len(t, infoResp.Data.PaymentMethods, 1)
	require.Equal(t, PaymentMethodAnywayCard, infoResp.Data.PaymentMethods[0].Type)

	// 3. Reject domestic payment methods on beeftv.ai and anyway_card on beeftv.cn.
	wRejectWX := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/checkout",
		`{"action":"subscribe","plan_code":"pro","billing_cycle":"monthly","payment_method":"wechat_native"}`, owner.Id)
	require.Equal(t, http.StatusBadRequest, wRejectWX.Code)
	wRejectCardCN := doJSON("beeftv.cn", http.MethodPost, "/api/beeftv/membership/orders/checkout",
		`{"action":"subscribe","plan_code":"pro","billing_cycle":"monthly","payment_method":"anyway_card"}`, owner.Id)
	require.Equal(t, http.StatusBadRequest, wRejectCardCN.Code)

	// 4. Create USD Pro monthly checkout session on beeftv.ai.
	var capturedInput service.AnywayCheckoutSessionInput
	createAnywayCheckoutSession = func(_ context.Context, input service.AnywayCheckoutSessionInput, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		capturedInput = input
		var out service.AnywayCheckoutSession
		out.ID = "CS_pro_monthly_001"
		out.Status = "CREATED"
		out.URL = "https://app.anyway.sh/checkout/cs_test_pro_001"
		out.Amount = input.AmountMinor
		out.Currency = "USD"
		out.Provider = "STRIPE"
		out.MerchantReference = input.TradeNo
		out.Product.ProductID = input.ProductID
		return out, nil
	}

	wPro := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/checkout",
		`{"action":"subscribe","plan_code":"pro","billing_cycle":"monthly","payment_method":"anyway_card"}`, owner.Id)
	require.Equal(t, http.StatusOK, wPro.Code, wPro.Body.String())
	var proResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo       string `json:"trade_no"`
			PaymentMethod string `json:"payment_method"`
			Currency      string `json:"currency"`
			AmountMinor   int64  `json:"amount_minor"`
			AmountUSD     string `json:"amount_usd"`
			CheckoutURL   string `json:"checkout_url"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPro.Body.Bytes(), &proResp))
	require.True(t, proResp.Success)
	require.True(t, strings.HasPrefix(proResp.Data.TradeNo, "AWM"))
	require.True(t, isAnywayMembershipTradeNo(proResp.Data.TradeNo))
	require.Equal(t, PaymentMethodAnywayCard, proResp.Data.PaymentMethod)
	require.Equal(t, "USD", proResp.Data.Currency)
	require.Equal(t, int64(900), proResp.Data.AmountMinor)
	require.Equal(t, "9.00", proResp.Data.AmountUSD)
	require.Equal(t, int64(900), capturedInput.AmountMinor)
	require.Equal(t, cfg.ProductID, capturedInput.ProductID)
	require.Contains(t, capturedInput.SuccessURL, "https://app.beeftv.ai/console/cloud-space?tab=plans&payment_return=1&order_id="+proResp.Data.TradeNo)

	// 5. Webhook rejects mismatched facts (amount, currency, session, product, refunded, disputed).
	badOrderBase := service.AnywayOrder{
		CheckoutSessionID: "CS_pro_monthly_001",
		OrderID:           "ORD_PRO_001",
		Status:            "PAID",
		MerchantReference: proResp.Data.TradeNo,
		AmountCents:       900,
		Currency:          "USD",
		ProductID:         cfg.ProductID,
	}
	for name, mutate := range map[string]func(*service.AnywayOrder){
		"amount":   func(o *service.AnywayOrder) { o.AmountCents = 899 },
		"currency": func(o *service.AnywayOrder) { o.Currency = "CNY" },
		"session":  func(o *service.AnywayOrder) { o.CheckoutSessionID = "CS_other" },
		"product":  func(o *service.AnywayOrder) { o.ProductID = "PRD_OTHER" },
		"refunded": func(o *service.AnywayOrder) { o.Refunded = true },
		"disputed": func(o *service.AnywayOrder) { o.Disputed = true },
	} {
		bad := badOrderBase
		mutate(&bad)
		getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
			return bad, nil
		}
		whBody := `{"type":"order.paid","data":{"order":{"orderId":"ORD_PRO_001","merchantReference":"` + proResp.Data.TradeNo + `"}}}`
		wBad := doJSON("beeftv.ai", http.MethodPost, "/api/payments/anyway/webhook", whBody, 0)
		require.Equal(t, http.StatusBadRequest, wBad.Code, "case=%s body=%s", name, wBad.Body.String())
	}

	// 6. Valid webhook settles Pro membership atomically, leaves global wallet untouched, and separates USD revenue.
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return badOrderBase, nil
	}
	whBody := `{"type":"order.paid","data":{"order":{"orderId":"ORD_PRO_001","merchantReference":"` + proResp.Data.TradeNo + `"}}}`
	reqPaid := httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewBufferString(whBody))
	reqPaid.Host = "beeftv.ai"
	reqPaid.Header.Set("Content-Type", "application/json")
	reqPaid.Header.Set("webhook-id", "wh_pro_001")
	wPaid := httptest.NewRecorder()
	r.ServeHTTP(wPaid, reqPaid)
	require.Equal(t, http.StatusOK, wPaid.Code, wPaid.Body.String())
	require.Contains(t, wPaid.Body.String(), `"replayed":false`)

	// Replay is idempotent.
	reqReplay := httptest.NewRequest(http.MethodPost, "/api/payments/anyway/webhook", bytes.NewBufferString(whBody))
	reqReplay.Host = "beeftv.ai"
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.Header.Set("webhook-id", "wh_pro_002")
	wReplay := httptest.NewRecorder()
	r.ServeHTTP(wReplay, reqReplay)
	require.Equal(t, http.StatusOK, wReplay.Code, wReplay.Body.String())
	require.Contains(t, wReplay.Body.String(), `"replayed":true`)

	globalWalletAfter, err := model.GetUserWalletForMarket(owner.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, globalWalletBefore.Quota, globalWalletAfter.Quota)

	eff, err := model.ResolveEffectiveUserMembership(owner.Id, time.Now().Unix())
	require.NoError(t, err)
	require.Equal(t, model.BeefTVPlanPro, eff.PlanCode)

	summary, err := model.SumSuccessfulBeefTVMembershipOrdersBetween(0, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), summary.Count)
	require.InDelta(t, 9.0, summary.MoneyUSD, 1e-6)
	require.InDelta(t, 0.0, summary.MoneyCNY, 1e-6)

	// 7. Studio monthly + 2 extra seats ($59 + 2*$10 = $79 = 7900 cents), settled via reconcile.
	createAnywayCheckoutSession = func(_ context.Context, input service.AnywayCheckoutSessionInput, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		var out service.AnywayCheckoutSession
		out.ID = "CS_studio_001"
		out.Status = "CREATED"
		out.URL = "https://app.anyway.sh/checkout/cs_test_studio_001"
		out.Amount = input.AmountMinor
		out.Currency = "USD"
		out.Provider = "STRIPE"
		out.MerchantReference = input.TradeNo
		out.Product.ProductID = input.ProductID
		return out, nil
	}
	wStudio := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/checkout",
		`{"action":"subscribe","plan_code":"studio","billing_cycle":"monthly","team_name":"Global Studio","extra_seats":2,"payment_method":"anyway_card"}`, owner.Id)
	require.Equal(t, http.StatusOK, wStudio.Code, wStudio.Body.String())
	var studioResp struct {
		Data struct {
			TradeNo     string `json:"trade_no"`
			AmountMinor int64  `json:"amount_minor"`
			AmountUSD   string `json:"amount_usd"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wStudio.Body.Bytes(), &studioResp))
	require.Equal(t, int64(7900), studioResp.Data.AmountMinor)
	require.Equal(t, "79.00", studioResp.Data.AmountUSD)

	getAnywayCheckoutSession = func(_ context.Context, id string, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		var out service.AnywayCheckoutSession
		out.ID = id
		out.Status = "COMPLETED"
		out.Amount = 7900
		out.Currency = "USD"
		out.MerchantReference = studioResp.Data.TradeNo
		out.OrderID = "ORD_STUDIO_001"
		return out, nil
	}
	getAnywayOrder = func(id string, _ setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			CheckoutSessionID: "CS_studio_001",
			OrderID:           id,
			Status:            "PAID",
			MerchantReference: studioResp.Data.TradeNo,
			AmountCents:       7900,
			Currency:          "USD",
			ProductID:         cfg.ProductID,
		}, nil
	}
	wRec := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/reconcile",
		`{"trade_no":"`+studioResp.Data.TradeNo+`"}`, owner.Id)
	require.Equal(t, http.StatusOK, wRec.Code, wRec.Body.String())
	require.Contains(t, wRec.Body.String(), `"settled":true`)
	require.Contains(t, wRec.Body.String(), `"Global Studio"`)

	var recResp struct {
		Data struct {
			Team struct {
				ID string `json:"id"`
			} `json:"team"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wRec.Body.Bytes(), &recResp))
	require.NotEmpty(t, recResp.Data.Team.ID)

	// 8. Studio add_seats USD quote ($10 = 1000 cents for 1 seat, 1 remaining month) & order.failed webhook.
	createAnywayCheckoutSession = func(_ context.Context, input service.AnywayCheckoutSessionInput, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		var out service.AnywayCheckoutSession
		out.ID = "CS_seats_fail_001"
		out.Status = "CREATED"
		out.URL = "https://app.anyway.sh/checkout/cs_test_seats_001"
		out.Amount = input.AmountMinor
		out.Currency = "USD"
		out.Provider = "STRIPE"
		out.MerchantReference = input.TradeNo
		out.Product.ProductID = input.ProductID
		return out, nil
	}
	wSeat := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/checkout",
		`{"action":"add_seats","team_public_id":"`+recResp.Data.Team.ID+`","add_seats":1,"payment_method":"anyway_card"}`, owner.Id)
	require.Equal(t, http.StatusOK, wSeat.Code, wSeat.Body.String())
	var seatResp struct {
		Data struct {
			TradeNo     string `json:"trade_no"`
			AmountMinor int64  `json:"amount_minor"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wSeat.Body.Bytes(), &seatResp))
	require.Equal(t, int64(1000), seatResp.Data.AmountMinor)

	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			CheckoutSessionID: "CS_seats_fail_001",
			OrderID:           "ORD_SEAT_FAIL_001",
			Status:            "FAILED",
			MerchantReference: seatResp.Data.TradeNo,
			AmountCents:       1000,
			Currency:          "USD",
			ProductID:         cfg.ProductID,
		}, nil
	}
	wFail := doJSON("beeftv.ai", http.MethodPost, "/api/payments/anyway/webhook",
		`{"type":"order.failed","data":{"order":{"orderId":"ORD_SEAT_FAIL_001","merchantReference":"`+seatResp.Data.TradeNo+`"}}}`, 0)
	require.Equal(t, http.StatusOK, wFail.Code, wFail.Body.String())
	require.Contains(t, wFail.Body.String(), `"ignored":true`)
	pendingOrder, err := model.FindBeefTVMembershipOrderByTradeNo(seatResp.Data.TradeNo)
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusPending, pendingOrder.Status)

	// A retry payment on the same open checkout session can still settle the order and add the seat.
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			CheckoutSessionID: "CS_seats_fail_001",
			OrderID:           "ORD_SEAT_RETRY_001",
			Status:            "PAID",
			MerchantReference: seatResp.Data.TradeNo,
			AmountCents:       1000,
			Currency:          "USD",
			ProductID:         cfg.ProductID,
		}, nil
	}
	wRetryPaid := doJSON("beeftv.ai", http.MethodPost, "/api/payments/anyway/webhook",
		`{"type":"order.paid","data":{"order":{"orderId":"ORD_SEAT_RETRY_001","merchantReference":"`+seatResp.Data.TradeNo+`"}}}`, 0)
	require.Equal(t, http.StatusOK, wRetryPaid.Code, wRetryPaid.Body.String())
	settledSeatOrder, err := model.FindBeefTVMembershipOrderByTradeNo(seatResp.Data.TradeNo)
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusSuccess, settledSeatOrder.Status)

	// Wallet transfer (CNY-coupled) MUST stay strictly enterprise-only (404 on beeftv.ai).
	wTransferGlobal := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/teams/"+recResp.Data.Team.ID+"/wallet/transfer",
		`{"direction":"to_team","amount_cny":"10"}`, owner.Id)
	require.Equal(t, http.StatusNotFound, wTransferGlobal.Code)

	// 9. Reconcile marks pending order expired when Anyway session expires.
	createAnywayCheckoutSession = func(_ context.Context, input service.AnywayCheckoutSessionInput, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		var out service.AnywayCheckoutSession
		out.ID = "CS_exp_001"
		out.Status = "CREATED"
		out.URL = "https://app.anyway.sh/checkout/cs_test_exp_001"
		out.Amount = input.AmountMinor
		out.Currency = "USD"
		out.Provider = "STRIPE"
		out.MerchantReference = input.TradeNo
		out.Product.ProductID = input.ProductID
		return out, nil
	}
	wExpOut := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/checkout",
		`{"action":"subscribe","plan_code":"pro","billing_cycle":"yearly","payment_method":"anyway_card"}`, owner.Id)
	require.Equal(t, http.StatusOK, wExpOut.Code, wExpOut.Body.String())
	var expResp struct {
		Data struct {
			TradeNo     string `json:"trade_no"`
			AmountMinor int64  `json:"amount_minor"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wExpOut.Body.Bytes(), &expResp))
	require.Equal(t, int64(8900), expResp.Data.AmountMinor)
	getAnywayCheckoutSession = func(_ context.Context, id string, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		var out service.AnywayCheckoutSession
		out.ID = id
		out.Status = "EXPIRED"
		out.Amount = 8900
		out.Currency = "USD"
		out.MerchantReference = expResp.Data.TradeNo
		return out, nil
	}
	wExpRec := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/reconcile",
		`{"trade_no":"`+expResp.Data.TradeNo+`"}`, owner.Id)
	require.Equal(t, http.StatusOK, wExpRec.Code, wExpRec.Body.String())
	require.Contains(t, wExpRec.Body.String(), `"status":"expired"`)

	// Verify USD total ($9 + $79 + $10 = $98) never leaked into CNY and admin/currency queries stay separated.
	summaryAll, err := model.SumSuccessfulBeefTVMembershipOrdersBetween(0, 0)
	require.NoError(t, err)
	require.Equal(t, int64(3), summaryAll.Count)
	require.InDelta(t, 98.0, summaryAll.MoneyUSD, 1e-6)
	require.InDelta(t, 0.0, summaryAll.MoneyCNY, 1e-6)

	usdOnly, err := model.SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween(0, 0, "USD")
	require.NoError(t, err)
	require.Equal(t, int64(3), usdOnly.Count)
	require.InDelta(t, 98.0, usdOnly.MoneyUSD, 1e-6)
	cnyOnly, err := model.SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween(0, 0, "CNY")
	require.NoError(t, err)
	require.Equal(t, int64(0), cnyOnly.Count)

	adminUSD, adminUSDTotal, err := model.ListAdminPaymentOrders("", model.WalletMarketGlobal, model.AdminPaymentOrderTypeMembership, &common.PageInfo{Page: 1, PageSize: 20})
	require.NoError(t, err)
	// Includes 3 settled USD orders + 1 expired USD order from step 9.
	require.Equal(t, int64(4), adminUSDTotal)
	require.Len(t, adminUSD, 4)
	for _, item := range adminUSD {
		require.Equal(t, "USD", item.PaymentCurrency)
	}
	adminCNY, adminCNYTotal, err := model.ListAdminPaymentOrders("", model.WalletMarketEnterprise, model.AdminPaymentOrderTypeMembership, &common.PageInfo{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, int64(0), adminCNYTotal)
	require.Empty(t, adminCNY)

	// Cross-market order history isolation: beeftv.cn must not see USD orders.
	wOrdersCN := doJSON("beeftv.cn", http.MethodGet, "/api/beeftv/membership/orders", "", owner.Id)
	require.Equal(t, http.StatusOK, wOrdersCN.Code, wOrdersCN.Body.String())
	require.NotContains(t, wOrdersCN.Body.String(), "anyway_card")
	wOrdersGlobal := doJSON("beeftv.ai", http.MethodGet, "/api/beeftv/membership/orders", "", owner.Id)
	require.Equal(t, http.StatusOK, wOrdersGlobal.Code, wOrdersGlobal.Body.String())
	require.Contains(t, wOrdersGlobal.Body.String(), "anyway_card")

	// Global membership/team errors return English; domestic stays Chinese.
	wBadJSONEn := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/checkout", `{bad`, owner.Id)
	require.Equal(t, http.StatusBadRequest, wBadJSONEn.Code)
	require.Contains(t, wBadJSONEn.Body.String(), "Invalid request parameters")
	wBadJSONZh := doJSON("beeftv.cn", http.MethodPost, "/api/beeftv/membership/orders/checkout", `{bad`, owner.Id)
	require.Equal(t, http.StatusBadRequest, wBadJSONZh.Code)
	require.Contains(t, wBadJSONZh.Body.String(), "请求参数格式错误")

	wMissingOrderEn := doJSON("beeftv.ai", http.MethodPost, "/api/beeftv/membership/orders/reconcile", `{"trade_no":"AWM_NOT_EXIST_00001"}`, owner.Id)
	require.Equal(t, http.StatusNotFound, wMissingOrderEn.Code)
	require.Contains(t, wMissingOrderEn.Body.String(), "Membership order not found")
	wMissingOrderZh := doJSON("beeftv.cn", http.MethodPost, "/api/beeftv/membership/orders/reconcile", `{"trade_no":"WXM_NOT_EXIST_00001"}`, owner.Id)
	require.Equal(t, http.StatusNotFound, wMissingOrderZh.Code)
	require.Contains(t, wMissingOrderZh.Body.String(), "会员订单不存在")
}
