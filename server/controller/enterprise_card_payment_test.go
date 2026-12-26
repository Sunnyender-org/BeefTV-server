package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupEnterpriseCardTest(t *testing.T) *model.User {
	user := setupGlobalPaymentControllerTest(t)
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	oldFX, oldEnabled := operation_setting.USDExchangeRate, setting.EnterpriseAnywayEnabled.Load()
	oldCreate, oldGet := createAnywayCheckoutSession, getAnywayCheckoutSession
	operation_setting.USDExchangeRate = 6.7814
	setting.GlobalAnywayFlexibleAmount = true
	setting.EnterpriseAnywayEnabled.Store(true)
	createAnywayCheckoutSession = func(_ context.Context, input service.AnywayCheckoutSessionInput, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session := service.AnywayCheckoutSession{ID: "CS" + input.TradeNo, Status: "CREATED", URL: "https://app.anyway.sh/checkout/CS" + input.TradeNo, Amount: input.AmountMinor, Currency: "USD", Provider: "STRIPE", MerchantReference: input.TradeNo}
		session.Product.ProductID = input.ProductID
		return session, nil
	}
	getAnywayCheckoutSession = func(_ context.Context, id string, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		var p model.PaymentTransaction
		require.NoError(t, model.DB.Where("provider_checkout_id = ?", id).First(&p).Error)
		order := model.GetTopUpById(p.TopUpID)
		session := service.AnywayCheckoutSession{ID: id, Status: "CREATED", URL: "https://app.anyway.sh/checkout/" + id, Amount: p.PaymentAmountMinor, Currency: "USD", Provider: "STRIPE", MerchantReference: order.TradeNo}
		session.Product.ProductID = p.ProviderProductID
		return session, nil
	}
	t.Cleanup(func() {
		common.RedisEnabled = oldRedis
		operation_setting.USDExchangeRate = oldFX
		setting.EnterpriseAnywayEnabled.Store(oldEnabled)
		createAnywayCheckoutSession, getAnywayCheckoutSession = oldCreate, oldGet
	})
	return user
}

func postEnterpriseCard(t *testing.T, userID int, host, path, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://"+host+path, bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", userID)
	handler(c)
	return w
}

func createEnterpriseCardFixture(t *testing.T, userID int) (*model.PaymentTransaction, *model.TopUp) {
	t.Helper()
	w := postEnterpriseCard(t, userID, "beeftv.app", "/api/payments/enterprise/checkout", `{"amount_usd":"10.00"}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w.Code, w.Body.String())
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.Order("id DESC").First(&payment).Error)
	order := model.GetTopUpById(payment.TopUpID)
	require.NotNil(t, order)
	return &payment, order
}

func TestEnterpriseCardCheckoutFreezesFXAndNeverInheritsGlobalDiscount(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	require.NoError(t, model.DB.Model(user).Update("group", "global").Error)
	_, err := model.GrantUserRechargeDiscounts([]int{user.Id}, 1, common.RoleRootUser)
	require.NoError(t, err)
	for _, host := range []string{"beeftv.app", "enterprise.beefapi.com"} {
		w := postEnterpriseCard(t, user.Id, host, "/api/payments/enterprise/checkout", `{"amount_usd":"10.00","fx_rate":"999","market":"global","quota":999999999}`, CreateEnterpriseCardCheckout)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"value":"67.814"`)
		require.Contains(t, w.Body.String(), `"value":"10.00"`)
		require.Contains(t, w.Body.String(), "https://app.anyway.sh/checkout/CS")
		require.NotContains(t, w.Body.String(), "PL_FIXTURE")
	}
	var orders []model.PaymentTransaction
	require.NoError(t, model.DB.Find(&orders).Error)
	require.Len(t, orders, 2)
	for _, p := range orders {
		require.Equal(t, model.WalletMarketEnterprise, p.Market)
		require.Equal(t, "6.7814", p.FXRateSnapshot)
		require.Equal(t, model.RechargePayRateFullBps, p.RechargePayRateBps)
		require.EqualValues(t, 33907000, p.QuotaGranted)
		require.EqualValues(t, 1000, p.PaymentAmountMinor)
		require.NotEmpty(t, p.ProviderCheckoutID)
	}
	for _, host := range []string{"beefapi.com", "global.beefapi.com"} {
		w := postEnterpriseCard(t, user.Id, host, "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
		require.Equal(t, 403, w.Code)
	}
	for _, body := range []string{`{"amount_usd":4.99}`, `{"amount_usd":10000.01}`, `{"amount_usd":10.001}`, `{"amount_usd":-1}`, `{"amount_usd":10,"currency":"EUR"}`, `{"amount_usd":10,"payment_method":"crypto"}`} {
		w := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/checkout", body, CreateEnterpriseCardCheckout)
		require.Equal(t, 400, w.Code, body)
	}
	operation_setting.USDExchangeRate = math.NaN()
	w := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 503, w.Code)
}

func TestEnterpriseCardSignedSettlementUsesActualUSDAndFrozenFXOnce(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	payment, order := createEnterpriseCardFixture(t, user.Id)
	sign := localAnywayWebhookSigner(t)
	operation_setting.USDExchangeRate = 99 // Settlement cannot use today's FX.
	// A later disabled/rotated link must not strand already-created orders.
	setting.EnterpriseAnywayEnabled.Store(false)
	authoritative := service.AnywayOrder{OrderID: "ORD_ENTERPRISE", Status: "PAID", MerchantReference: order.TradeNo,
		AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", CheckoutSessionID: payment.ProviderCheckoutID}
	useLocalAnywayMerchantHTTP(t, func(id string, _ setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		require.Equal(t, "ORD_ENTERPRISE", id)
		return authoritative, nil
	})
	// Webhook payload amount/reference are deliberately forged: merchant lookup owns facts.
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_ENTERPRISE","merchantReference":"global_fake","amountCents":1,"currency":"EUR"}}}`)
	bad := sign("evt_bad_card", payload)
	bad.Set("webhook-signature", "v1a,invalid")
	_, denied := postAnywayWebhook(t, payload, bad)
	require.Equal(t, 401, denied.Writer.Status())
	for i, eventID := range []string{"evt_card_paid", "evt_card_paid", "evt_card_duplicate"} {
		w, _ := postAnywayWebhook(t, payload, sign(eventID, payload))
		require.Equal(t, 200, w.Code, fmt.Sprint(i)+w.Body.String())
	}
	wantQuota := int64(33_907_000) // 10 * 6.7814 * 500000
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.EqualValues(t, wantQuota, quota)
	for _, market := range []string{model.WalletMarketDomestic, model.WalletMarketGlobal} {
		q, err := model.GetUserQuotaForMarket(user.Id, market, true)
		require.NoError(t, err)
		require.Zero(t, q)
	}
	var fresh model.PaymentTransaction
	require.NoError(t, model.DB.First(&fresh, payment.Id).Error)
	require.Equal(t, "6.7814", fresh.FXRateSnapshot)
	require.EqualValues(t, 1000, fresh.PaymentAmountMinor)
	require.EqualValues(t, wantQuota, fresh.QuotaGranted)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("request_id = ?", order.TradeNo).Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, "CNY", logs[0].BillingCurrency)
	require.Equal(t, "enterprise", logs[0].Market)
	items, total, err := model.GetUserTopUps(user.Id, &common.PageInfo{Page: 1, PageSize: 20}, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	model.PopulateEnterpriseCardTopUpDetails(items)
	require.Equal(t, "USD", items[0].PaymentCurrency)
	require.Equal(t, "CNY", items[0].CreditCurrency)
	require.Equal(t, "67.814", items[0].CreditAmount)
	stats, err := model.SumAllTopUpsBetween(0, 0, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, wantQuota, stats.TotalQuota)
	require.EqualValues(t, 10, stats.MoneyUSD)
	require.Zero(t, stats.MoneyCNY)

	_, globalTotal, err := model.GetUserTopUps(user.Id, &common.PageInfo{Page: 1, PageSize: 20}, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, globalTotal)
	// Existing refund-fact processing is external; a paid replay after it cannot mint again.
	require.NoError(t, model.DB.Model(&model.PaymentTransaction{}).Where("id = ?", payment.Id).Update("status", model.PaymentStatusRefunded).Error)
	w, _ := postAnywayWebhook(t, payload, sign("evt_card_after_refund", payload))
	require.Equal(t, 200, w.Code, w.Body.String())
	q, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.EqualValues(t, wantQuota, q)
}

func TestEnterpriseCardRejectsWrongMerchantFacts(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	payment, order := createEnterpriseCardFixture(t, user.Id)
	sign := localAnywayWebhookSigner(t)
	base := service.AnywayOrder{OrderID: "ORD_CARD_REJECT", Status: "PAID", MerchantReference: order.TradeNo, AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", CheckoutSessionID: payment.ProviderCheckoutID}
	cases := []struct {
		name   string
		mutate func(*service.AnywayOrder)
	}{
		{"currency", func(o *service.AnywayOrder) { o.Currency = "EUR" }},
		{"usdc", func(o *service.AnywayOrder) { o.Currency = "USDC" }},
		{"global_link", func(o *service.AnywayOrder) { o.CheckoutSessionID = ""; o.PaymentLinkID = "PL_FIXTURE" }},
		{"wrong_session", func(o *service.AnywayOrder) { o.CheckoutSessionID = "CS_OTHER" }},
		{"wrong_amount", func(o *service.AnywayOrder) { o.AmountCents = 999 }},
		{"product", func(o *service.AnywayOrder) { o.ProductID = "PRD_WRONG" }},
		{"order_id", func(o *service.AnywayOrder) { o.OrderID = "ORD_WRONG" }},
		{"negative", func(o *service.AnywayOrder) { o.AmountCents = -1 }},
		{"refunded", func(o *service.AnywayOrder) { o.Refunded = true }},
		{"partial_refund", func(o *service.AnywayOrder) { o.AmountRefunded = 100 }},
		{"disputed", func(o *service.AnywayOrder) { o.Disputed = true }},
	}
	payload := []byte(`{"type":"order.paid","data":{"order":{"orderId":"ORD_CARD_REJECT"}}}`)
	for _, tc := range cases {
		orderFact := base
		tc.mutate(&orderFact)
		getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) { return orderFact, nil }
		w, c := postAnywayWebhook(t, payload, sign("evt_reject_"+tc.name, payload))
		require.Equal(t, 400, c.Writer.Status(), tc.name+w.Body.String())
	}
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, quota)
}

func TestEnterpriseCardPendingReconcileIsOwnedAndReplaysSafely(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	payment, order := createEnterpriseCardFixture(t, user.Id)
	body := fmt.Sprintf(`{"trade_no":%q}`, order.TradeNo)
	call := func(id int, host string) *httptest.ResponseRecorder {
		return postEnterpriseCard(t, id, host, "/api/payments/enterprise/reconcile", body, ReconcileEnterpriseCardTopUp)
	}
	require.Equal(t, 404, call(user.Id+1, "beeftv.app").Code)
	require.Equal(t, 404, call(user.Id, "global.beefapi.com").Code)
	pending := call(user.Id, "beeftv.app")
	require.Contains(t, pending.Body.String(), "pending")
	require.Contains(t, pending.Body.String(), "请勿重复付款")
	fact := service.AnywayOrder{OrderID: "ORD_PENDING", Status: "PENDING", MerchantReference: order.TradeNo, AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", CheckoutSessionID: payment.ProviderCheckoutID}
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) { return fact, nil }
	oldGet := getAnywayCheckoutSession
	getAnywayCheckoutSession = func(ctx context.Context, id string, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session, err := oldGet(ctx, id, config)
		session.Status = "COMPLETE"
		session.OrderID = fact.OrderID
		return session, err
	}
	fact.Status = "PAID"
	for i := 0; i < 2; i++ {
		w := call(user.Id, "beeftv.app")
		require.Contains(t, w.Body.String(), `"status":"success"`)
	}
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 33_907_000, quota)
	epay := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/user/topup/reconcile", body, ReconcileEpayTopUp)
	require.Contains(t, epay.Body.String(), `"credited":false`)
}

func TestEnterpriseCardCreationTimeoutResumesSameFrozenOrder(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	originalCreate := createAnywayCheckoutSession
	var inputs []service.AnywayCheckoutSessionInput
	createAnywayCheckoutSession = func(ctx context.Context, input service.AnywayCheckoutSessionInput, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		inputs = append(inputs, input)
		if len(inputs) == 1 {
			return service.AnywayCheckoutSession{}, errors.New("timeout after provider accepted request")
		}
		return originalCreate(ctx, input, config)
	}
	w := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 503, w.Code)
	require.Contains(t, w.Body.String(), `"recoverable":true`)
	var order model.TopUp
	require.NoError(t, model.DB.First(&order).Error)
	require.Contains(t, w.Body.String(), order.TradeNo)
	require.Error(t, model.ManualCompleteTopUp(order.TradeNo), "manual settlement must never multiply stored quota or bypass provider")
	operation_setting.USDExchangeRate = 99
	w = postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/checkout", fmt.Sprintf(`{"trade_no":%q,"amount_usd":100}`, order.TradeNo), CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Len(t, inputs, 2)
	require.Equal(t, inputs[0], inputs[1])
	require.Contains(t, inputs[0].SuccessURL, "https://beeftv.app/console/topup?")
	require.Contains(t, inputs[0].SuccessURL, "order_id="+order.TradeNo)
	require.Contains(t, w.Body.String(), `"value":"67.814"`)
	var count int64
	require.NoError(t, model.DB.Model(&model.TopUp{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestEnterpriseCardCommissionUsesCNYCreditAndReconcileRejectsWrongSession(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	oldRate := common.QuotaForInviterRateEnterprise
	common.QuotaForInviterRateEnterprise = 0.1
	t.Cleanup(func() { common.QuotaForInviterRateEnterprise = oldRate })
	inviter := &model.User{Username: "card-inviter", Password: "x", AffCode: "card-test"}
	require.NoError(t, model.DB.Create(inviter).Error)
	require.NoError(t, model.DB.Model(user).Update("inviter_id", inviter.Id).Error)
	payment, order := createEnterpriseCardFixture(t, user.Id)
	fact := service.AnywayOrder{OrderID: "ORD_COMMISSION", Status: "PAID", MerchantReference: order.TradeNo, AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", CheckoutSessionID: payment.ProviderCheckoutID}
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) { return fact, nil }
	getSession := getAnywayCheckoutSession
	wrong := true
	getAnywayCheckoutSession = func(ctx context.Context, id string, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session, err := getSession(ctx, id, config)
		session.OrderID = fact.OrderID
		if wrong {
			session.MerchantReference = "enterprise_other"
		}
		return session, err
	}
	call := func() *httptest.ResponseRecorder {
		return postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/reconcile", fmt.Sprintf(`{"trade_no":%q}`, order.TradeNo), ReconcileEnterpriseCardTopUp)
	}
	require.Contains(t, call().Body.String(), `"success":false`)
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, quota)
	wrong = false
	require.Contains(t, call().Body.String(), `"status":"success"`)
	require.Contains(t, call().Body.String(), `"status":"success"`)
	balance, err := model.GetAffiliateBalance(inviter.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 3390700, balance.AffQuota)
	global, err := model.GetAffiliateBalance(inviter.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, global.AffQuota)
}

func TestEnterpriseCardExposureTracksSwitchAndFXWithoutSecrets(t *testing.T) {
	setupEnterpriseCardTest(t)
	data := gin.H{}
	applyEnterpriseCardTopUpInfo(data)
	require.Equal(t, true, data["enable_anyway_topup"])
	encoded, err := common.Marshal(data)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"usd_cny_rate":"6.7814"`)
	require.NotContains(t, string(encoded), "ak_fixture")
	setting.EnterpriseAnywayEnabled.Store(false)
	data = gin.H{}
	applyEnterpriseCardTopUpInfo(data)
	require.Equal(t, false, data["enable_anyway_topup"])
	require.NotContains(t, data, "anyway_card")
}

func TestEnterpriseCardFailedWebhookRequiresMatchingSessionAndExpiryIsTerminal(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	payment, order := createEnterpriseCardFixture(t, user.Id)
	sign := localAnywayWebhookSigner(t)
	fact := service.AnywayOrder{OrderID: "ORD_FAILED", Status: "FAILED", MerchantReference: order.TradeNo, AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE", CheckoutSessionID: "CS_WRONG"}
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) { return fact, nil }
	payload := []byte(fmt.Sprintf(`{"type":"order.failed","data":{"order":{"orderId":"ORD_FAILED","merchantReference":%q}}}`, order.TradeNo))
	w, c := postAnywayWebhook(t, payload, sign("evt_wrong_failure", payload))
	require.Equal(t, 400, c.Writer.Status(), w.Body.String())
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpById(order.Id).Status)
	fact.CheckoutSessionID = payment.ProviderCheckoutID
	w, _ = postAnywayWebhook(t, payload, sign("evt_valid_failure", payload))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, common.TopUpStatusExpired, model.GetTopUpById(order.Id).Status)
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, quota)
}

func TestEnterpriseCardExpiredSessionDoesNotRemainPending(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	_, order := createEnterpriseCardFixture(t, user.Id)
	originalGet := getAnywayCheckoutSession
	getAnywayCheckoutSession = func(ctx context.Context, id string, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session, err := originalGet(ctx, id, config)
		session.Status = "EXPIRED"
		session.URL = ""
		return session, err
	}
	body := fmt.Sprintf(`{"trade_no":%q}`, order.TradeNo)
	w := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/reconcile", body, ReconcileEnterpriseCardTopUp)
	require.Contains(t, w.Body.String(), `"status":"expired"`)
	require.Equal(t, common.TopUpStatusExpired, model.GetTopUpById(order.Id).Status)
}

func TestEnterpriseCardCompletionAppliesTopupBonusAndFirstTopupReferral(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AffiliateFirstTopupReward{}))

	prevBonus := *operation_setting.GetTopupBonusSetting()
	curBonus := operation_setting.GetTopupBonusSetting()
	curBonus.Enabled = true
	curBonus.Tiers = operation_setting.DefaultTopupBonusTiers()
	t.Cleanup(func() {
		*operation_setting.GetTopupBonusSetting() = prevBonus
	})

	inviter := &model.User{Username: "card-bonus-inviter", Password: "x", AffCode: "CBINV", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(inviter).Error)
	require.NoError(t, model.DB.Model(user).Update("inviter_id", inviter.Id).Error)

	// USD 20 at FX 6.7814 -> ¥135.628 -> 67,814,000 quota (>= 100 CNY tier -> +10 CNY = 5,000,000 bonus)
	w := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/checkout", `{"amount_usd":20}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, w.Code, w.Body.String())

	var order model.TopUp
	require.NoError(t, model.DB.First(&order).Error)
	var payment model.PaymentTransaction
	require.NoError(t, model.DB.First(&payment).Error)
	require.EqualValues(t, 67_814_000, payment.QuotaGranted)

	fact := service.AnywayOrder{
		OrderID:           "ORD_CARD_BONUS_20",
		Status:            "PAID",
		MerchantReference: order.TradeNo,
		AmountCents:       2000,
		Currency:          "USD",
		ProductID:         "PRD_FIXTURE",
		CheckoutSessionID: payment.ProviderCheckoutID,
	}
	getAnywayOrder = func(string, setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) { return fact, nil }
	getSession := getAnywayCheckoutSession
	getAnywayCheckoutSession = func(ctx context.Context, id string, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session, err := getSession(ctx, id, config)
		session.OrderID = fact.OrderID
		return session, err
	}

	rec := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/reconcile", fmt.Sprintf(`{"trade_no":%q}`, order.TradeNo), ReconcileEnterpriseCardTopUp)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"status":"success"`)

	// Base 67,814,000 + Tier-1 Bonus 5,000,000 = 72,814,000
	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 72_814_000, quota)

	// First-topup referral reward should also be recorded in pending status
	var refReward model.AffiliateFirstTopupReward
	require.NoError(t, model.DB.Where("invitee_user_id = ?", user.Id).First(&refReward).Error)
	require.Equal(t, model.FirstTopupRewardStatusPending, refReward.Status)
	require.EqualValues(t, 2_500_000, refReward.InviterRewardQuota)
	require.EqualValues(t, 2_500_000, refReward.InviteeRewardQuota)
}

func TestEnterpriseCardReturnURLFollowsEntryHost(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	originalCreate := createAnywayCheckoutSession
	var inputs []service.AnywayCheckoutSessionInput
	createAnywayCheckoutSession = func(ctx context.Context, input service.AnywayCheckoutSessionInput, config setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		inputs = append(inputs, input)
		return originalCreate(ctx, input, config)
	}

	wCN := postEnterpriseCard(t, user.Id, "beeftv.cn", "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, wCN.Code, wCN.Body.String())
	wApp := postEnterpriseCard(t, user.Id, "beeftv.app", "/api/payments/enterprise/checkout", `{"amount_usd":10}`, CreateEnterpriseCardCheckout)
	require.Equal(t, 200, wApp.Code, wApp.Body.String())

	require.Len(t, inputs, 2)
	require.Contains(t, inputs[0].SuccessURL, "https://beeftv.cn/console/topup?")
	require.Equal(t, "https://beeftv.cn/console/topup", inputs[0].CancelURL)
	require.Contains(t, inputs[1].SuccessURL, "https://beeftv.app/console/topup?")
	require.Equal(t, "https://beeftv.app/console/topup", inputs[1].CancelURL)
}

func TestAdminReconcileEnterpriseCardTopUpVerifiesWithoutUserFilter(t *testing.T) {
	user := setupEnterpriseCardTest(t)
	payment, order := createEnterpriseCardFixture(t, user.Id)

	// Non-card orders must not be matched by AdminReconcileEnterpriseCardTopUp.
	other := &model.TopUp{UserId: user.Id, TradeNo: "WX_NOT_CARD_123", PaymentMethod: "wxpay", Status: common.TopUpStatusPending, Amount: 50, Money: 50}
	require.NoError(t, model.DB.Create(other).Error)
	wNotCard := postEnterpriseCard(t, user.Id+999, "beeftv.cn", "/api/user/topup/reconcile-anyway", `{"trade_no":"WX_NOT_CARD_123"}`, AdminReconcileEnterpriseCardTopUp)
	require.Equal(t, 404, wNotCard.Code)

	getAnywayCheckoutSession = func(_ context.Context, id string, _ setting.GlobalAnywayConfiguration) (service.AnywayCheckoutSession, error) {
		session := service.AnywayCheckoutSession{
			ID: id, Status: "COMPLETE", OrderID: "ORD_ADMIN_VERIFIED",
			Amount: payment.PaymentAmountMinor, Currency: "USD", Provider: "STRIPE",
			MerchantReference: order.TradeNo,
		}
		session.Product.ProductID = payment.ProviderProductID
		return session, nil
	}
	getAnywayOrder = func(orderID string, _ setting.GlobalAnywayConfiguration) (service.AnywayOrder, error) {
		return service.AnywayOrder{
			OrderID: orderID, Status: "PAID", MerchantReference: order.TradeNo,
			AmountCents: 1000, Currency: "USD", ProductID: "PRD_FIXTURE",
			CheckoutSessionID: payment.ProviderCheckoutID,
		}, nil
	}

	// Admin ID differs from order owner and still succeeds after authoritative verification.
	w := postEnterpriseCard(t, user.Id+999, "beeftv.cn", "/api/user/topup/reconcile-anyway", fmt.Sprintf(`{"trade_no":%q}`, order.TradeNo), AdminReconcileEnterpriseCardTopUp)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"status":"success"`)
	require.Contains(t, w.Body.String(), `"credited":true`)
	require.Contains(t, w.Body.String(), `"settled":true`)

	quota, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, 33_907_000, quota)

	// Re-running is idempotent.
	w2 := postEnterpriseCard(t, user.Id+999, "beeftv.cn", "/api/user/topup/reconcile-anyway", fmt.Sprintf(`{"trade_no":%q}`, order.TradeNo), AdminReconcileEnterpriseCardTopUp)
	require.Equal(t, 200, w2.Code, w2.Body.String())
	require.Contains(t, w2.Body.String(), `"credited":false`)
}
