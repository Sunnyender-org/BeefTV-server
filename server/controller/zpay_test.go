package controller

import (
	"context"
	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func withZpay(t *testing.T, mode string) operation_setting.ZpaySetting {
	t.Helper()
	old := operation_setting.GetZpaySettingSnapshot()
	apply := func(s operation_setting.ZpaySetting) {
		v, e := config.ConfigToMap(&s)
		require.NoError(t, e)
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get(operation_setting.ZpayConfigName), v))
		operation_setting.RefreshZpaySettingSnapshot()
	}
	next := operation_setting.ZpaySetting{Gateway: "https://zpayz.cn", PID: "newmerchant", APIKey: "newsecret", CID: "24064", TopupMode: mode, SubscriptionMode: mode, AllowlistUserIDs: []int{1}}
	apply(next)
	t.Cleanup(func() { apply(old) })
	return next
}
func zpayCallback(t *testing.T, trade, money, key string) string {
	t.Helper()
	p := epay.GenerateParams(map[string]string{"pid": "newmerchant", "type": "wxpay", "out_trade_no": trade, "trade_no": "upstream" + trade, "money": money, "trade_status": "TRADE_SUCCESS"}, key)
	q := url.Values{}
	for k, v := range p {
		q.Set(k, v)
	}
	return "/api/user/epay/notify?" + q.Encode()
}
func TestZpayCheckoutUsesIndependentCredentialsAndSignedCID(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, nil)
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{TopupMode: "off", SubscriptionMode: "off"})
	z := withZpay(t, "canary")
	ctx, rec := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{"amount": 10, "payment_method": "wxpay"}, 1)
	RequestEpay(ctx)
	var response struct {
		Message string            `json:"message"`
		URL     string            `json:"url"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	require.Equal(t, "success", response.Message, rec.Body.String())
	require.Equal(t, "https://zpayz.cn/submit.php", response.URL)
	require.Equal(t, z.PID, response.Data["pid"])
	require.Equal(t, z.CID, response.Data["cid"])
	require.Equal(t, "wxpay", response.Data["type"])
	require.Contains(t, response.Data["name"], "API服务")
	expected := epay.GenerateParams(response.Data, z.APIKey)
	require.Equal(t, expected["sign"], response.Data["sign"])
	require.LessOrEqual(t, len(response.Data["out_trade_no"]), 32)
	require.True(t, strings.HasPrefix(response.Data["out_trade_no"], "ZPT"))
	ret, err := url.Parse(response.Data["return_url"])
	require.NoError(t, err)
	require.Empty(t, ret.RawQuery)
	require.Equal(t, "/api/user/epay/return", ret.Path)
	var order model.TopUp
	require.NoError(t, db.First(&order).Error)
	require.Equal(t, response.Data["out_trade_no"], order.TradeNo)
	require.Equal(t, "wxpay", order.PaymentMethod)
	ent, entRec := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{"amount": 10, "payment_method": "wxpay"}, 1)
	ent.Request.Host = "enterprise.beefapi.com"
	RequestEpay(ent)
	var enterpriseCheckout struct {
		Message string            `json:"message"`
		URL     string            `json:"url"`
		Data    map[string]string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(entRec.Body.Bytes(), &enterpriseCheckout))
	require.Equal(t, "success", enterpriseCheckout.Message, entRec.Body.String())
	require.Equal(t, "https://zpayz.cn/submit.php", enterpriseCheckout.URL)
	require.True(t, strings.HasPrefix(enterpriseCheckout.Data["out_trade_no"], "ZPT"))
	var enterpriseOrder model.TopUp
	require.NoError(t, db.Where("trade_no = ?", enterpriseCheckout.Data["out_trade_no"]).First(&enterpriseOrder).Error)
	require.Equal(t, model.WalletMarketEnterprise, enterpriseOrder.WalletMarket())
	enterpriseReturn, err := url.Parse(enterpriseCheckout.Data["return_url"])
	require.NoError(t, err)
	require.Empty(t, enterpriseReturn.RawQuery)
	require.Equal(t, "/api/user/epay/return", enterpriseReturn.Path)
	for _, tc := range []struct {
		id     int
		host   string
		method string
	}{{2, "beefapi.com", "wxpay"}, {2, "enterprise.beefapi.com", "wxpay"}, {1, "global.beefapi.com", "wxpay"}, {1, "beefapi.com", "alipay"}, {1, "enterprise.beefapi.com", "alipay"}} {
		c, w := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{"amount": 10, "payment_method": tc.method}, tc.id)
		c.Request.Host = tc.host
		RequestEpay(c)
		require.Contains(t, w.Body.String(), "支付方式不存在")
	}
}
func TestZpayCallbackCompletesOnceWhileOffAndRejectsLegacyCredentials(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withZpay(t, "off")
	trade := newZpayTradeNo(false)
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, Amount: 10, Money: 73, TradeNo: trade, PaymentMethod: "wxpay", Status: common.TopUpStatusPending}).Error)
	require.Equal(t, "fail", performEpayNotify(zpayCallback(t, trade, "73.00", operation_setting.EpayKey)).Body.String())
	require.Equal(t, "fail", performEpayNotify(zpayCallback(t, trade, "72.00", "newsecret")).Body.String())
	require.Equal(t, "success", performEpayNotify(zpayCallback(t, trade, "73.00", "newsecret")).Body.String())
	require.Equal(t, "success", performEpayNotify(zpayCallback(t, trade, "73.00", "newsecret")).Body.String())
	var u model.User
	require.NoError(t, db.First(&u, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), u.Quota)
	oldTrade := "USR1NOold" + common.GetRandomString(6)
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, Amount: 10, Money: 73, TradeNo: oldTrade, PaymentMethod: "wxpay", Status: common.TopUpStatusPending}).Error)
	require.Equal(t, "fail", performEpayNotify(zpayCallback(t, oldTrade, "73.00", "newsecret")).Body.String())
	require.Equal(t, "success", performEpayNotify(signedEpayNotifyURL(epayCallbackFields("wxpay", oldTrade, "legacyprovider", "73.00"), nil)).Body.String())
}

type zpayRoundTripper func(*http.Request) (*http.Response, error)

func (f zpayRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestZpayQueryRoutesByOrderAfterDisable(t *testing.T) {
	withControllerTopupPaymentSetting(t)
	z := withZpay(t, "off")
	oldClient := epayOrderQueryHTTPClient
	t.Cleanup(func() { epayOrderQueryHTTPClient = oldClient })
	for _, trade := range []string{newZpayTradeNo(false), "USR1NOoldquery"} {
		p := epayProviderForOrder(trade)
		epayOrderQueryHTTPClient = &http.Client{Transport: zpayRoundTripper(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			require.Equal(t, p.PID, q.Get("pid"))
			require.Equal(t, p.Key, q.Get("key"))
			require.Equal(t, trade, q.Get("out_trade_no"))
			body, _ := common.Marshal(map[string]any{"code": 1, "status": 1, "pid": p.PID, "type": "wxpay", "trade_no": "providertrade", "out_trade_no": trade, "money": "73.00"})
			if p.Zpay {
				body = []byte(strings.Replace(string(body), `"type":"wxpay"`, `"type":"wxpay2"`, 1))
				body, _ = common.Marshal(string(body))
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
		result, err := queryEpayOrder(context.Background(), trade)
		require.NoError(t, err)
		order := &model.TopUp{TradeNo: trade, PaymentMethod: "wxpay", Money: 73}
		require.NoError(t, validateQueriedEpayOrder(result, order))
		result.PartnerID = "wrong"
		require.Error(t, validateQueriedEpayOrder(result, order))
	}
	require.NotEqual(t, z.PID, operation_setting.EpayId)
}
func TestZpayReturnUsesPersistedOrderMarketWithoutCrediting(t *testing.T) {
	for _, tc := range []struct {
		name, product, entryHost, requestHost, targetHost string
	}{
		{"enterprise", model.TopUpProductTypeEnterpriseCredit, "", "beefapi.com", "enterprise.beefapi.com"},
		{"beeftv.app", model.TopUpProductTypeEnterpriseCredit, "beeftv.app", "beefapi.com", "beeftv.app"},
		{"beeftv.cn", model.TopUpProductTypeEnterpriseCredit, "beeftv.cn", "beefapi.com", "beeftv.cn"},
		{"www.beeftv.cn", model.TopUpProductTypeEnterpriseCredit, "www.beeftv.cn", "beeftv.cn", "beeftv.cn"},
		{"domestic", "", "", "enterprise.beefapi.com", "beefapi.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTopupSupplyPackControllerTestDB(t)
			withZpay(t, "off")
			trade := newZpayTradeNo(false)
			order := model.TopUp{UserId: 1, Amount: 10, Money: 73, TradeNo: trade, PaymentMethod: "wxpay", Status: common.TopUpStatusPending, ProductType: tc.product, EntryHost: tc.entryHost}
			require.NoError(t, db.Create(&order).Error)
			// The browser return is anonymous and may arrive on the shared callback host.
			c, w := newAuthenticatedContext(t, http.MethodGet, strings.Replace(zpayCallback(t, trade, "73.00", "newsecret"), "/notify?", "/return?", 1), nil, 0)
			c.Request.Host = tc.requestHost
			EpayTopUpReturn(c)
			require.Equal(t, http.StatusFound, w.Code)
			ret, err := url.Parse(w.Header().Get("Location"))
			require.NoError(t, err)
			require.Equal(t, "https", ret.Scheme)
			require.Equal(t, tc.targetHost, ret.Host)
			require.Equal(t, "/console/topup", ret.Path)
			require.Equal(t, trade, ret.Query().Get("order_id"))
			require.Equal(t, "1", ret.Query().Get("payment_return"))
			require.Equal(t, "true", ret.Query().Get("show_history"))
			var saved model.TopUp
			require.NoError(t, db.First(&saved, order.Id).Error)
			require.Equal(t, order, saved)
			var u model.User
			require.NoError(t, db.First(&u, 1).Error)
			require.Zero(t, u.Quota)
			var wallets int64
			require.NoError(t, db.Model(&model.UserWallet{}).Count(&wallets).Error)
			require.Zero(t, wallets)
		})
	}
}

func TestZpayReturnRejectsUnverifiedOrMissingOrderWithoutRedirect(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withZpay(t, "off")
	trade := newZpayTradeNo(false)
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, Amount: 10, Money: 73, TradeNo: trade, PaymentMethod: "wxpay", Status: common.TopUpStatusPending, ProductType: model.TopUpProductTypeEnterpriseCredit}).Error)
	for _, target := range []string{
		"/api/user/epay/return",
		zpayCallback(t, trade, "73.00", "wrong-key"),
		zpayCallback(t, newZpayTradeNo(false), "73.00", "newsecret"),
	} {
		c, w := newAuthenticatedContext(t, http.MethodGet, target, nil, 0)
		EpayTopUpReturn(c)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Empty(t, w.Header().Get("Location"))
		require.Contains(t, w.Body.String(), "无法确认充值订单")
	}
}

func TestZpaySubscriptionCreateAndCompleteAfterDisable(t *testing.T) {
	for _, method := range []string{"wxpay", "alipay"} {
		t.Run(method, func(t *testing.T) {

			db := setupTopupSupplyPackControllerTestDB(t)
			withControllerTopupPaymentSetting(t)
			withControllerEpayPayMethods(t, nil)
			withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{TopupMode: "off", SubscriptionMode: "off"})
			withZpay(t, "canary")
			if method == "alipay" {
				withZpayAlipay(t, "canary")
			}
			discount := operation_setting.GetSubscriptionNewUserDiscountSetting()
			oldDiscount := *discount
			discount.Enabled = false
			t.Cleanup(func() { *discount = oldDiscount })
			require.NoError(t, model.EnsureSQLiteSubscriptionTables())
			require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionRenewalCycle{}, &model.AnalyticsEvent{}, &model.AnalyticsUserAttribution{}))
			oldHook := model.SubscriptionActivatedHook
			model.SubscriptionActivatedHook = nil
			t.Cleanup(func() { model.SubscriptionActivatedHook = oldHook })
			plan := &model.SubscriptionPlan{Id: 1, Title: "BeefAPI会员", PriceAmount: 29.9, Currency: "CNY", DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1, Enabled: true, TotalAmount: 1000, QuotaResetPeriod: model.SubscriptionResetNever}
			require.NoError(t, db.Create(plan).Error)
			model.InvalidateSubscriptionPlanCache(1)
			t.Cleanup(func() { model.InvalidateSubscriptionPlanCache(1) })
			c, w := newAuthenticatedContext(t, http.MethodPost, "/api/subscription/epay/pay", map[string]any{"plan_id": 1, "payment_method": method, "billing_cycle": "monthly"}, 1)
			SubscriptionRequestEpay(c)
			var r struct {
				Message string            `json:"message"`
				Data    map[string]string `json:"data"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &r))
			require.Equal(t, "success", r.Message, w.Body.String())
			cid := "24064"
			if method == "alipay" {
				cid = "26107"
			}
			require.Equal(t, cid, r.Data["cid"])
			trade := r.Data["out_trade_no"]
			require.True(t, strings.HasPrefix(trade, "ZPS"))
			require.LessOrEqual(t, len(trade), 32)
			withZpay(t, "off")
			callback := zpayMethodCallback(t, trade, method, "29.90", "newsecret")
			require.Equal(t, "success", performSubscriptionEpayNotify(callback).Body.String())
			require.Equal(t, "success", performSubscriptionEpayNotify(callback).Body.String())
			var count int64
			require.NoError(t, db.Model(&model.UserSubscription{}).Where("order_trade_no = ?", trade).Count(&count).Error)
			require.EqualValues(t, 1, count)

		})
	}
}
func TestZpayConfigGuardsAndSecretMasking(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withZpay(t, "off")
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	common.OptionMapRWMutex.Lock()
	prev := common.OptionMap
	common.OptionMap = map[string]string{"zpay_setting.api_key": "newsecret"}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() { common.OptionMapRWMutex.Lock(); common.OptionMap = prev; common.OptionMapRWMutex.Unlock() })
	c, w := newAuthenticatedContext(t, http.MethodGet, "/api/option/", nil, 1)
	GetOptions(c)
	require.NotContains(t, w.Body.String(), "newsecret")
	require.Contains(t, w.Body.String(), "zpay_setting.api_key")
	require.Error(t, model.UpdateOption("zpay_setting.gateway", "http://127.0.0.1"))
	require.Error(t, model.UpdateOption("zpay_setting.topup_mode", "invalid"))
	require.Error(t, model.UpdateOption("zpay_setting.allowlist_user_ids", "[1,1]"))
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, TradeNo: newZpayTradeNo(false), PaymentMethod: "wxpay", Status: common.TopUpStatusPending}).Error)
	require.ErrorContains(t, model.UpdateOption("zpay_setting.api_key", "replacement"), "pending ZPAY")
	require.Equal(t, "newsecret", operation_setting.GetZpaySettingSnapshot().APIKey)
}
func TestZpayInfoDoesNotExposeCanaryToOtherUsersOrMarkets(t *testing.T) {
	setupTopupSupplyPackControllerTestDB(t)
	withControllerEpayPayMethods(t, nil)
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{TopupMode: "off", SubscriptionMode: "off"})
	withZpay(t, "canary")
	for _, tc := range []struct {
		id                int
		host              string
		pay, subscription bool
	}{
		{id: 1, host: "beefapi.com", pay: true, subscription: true},
		{id: 2, host: "beefapi.com", pay: false, subscription: false},
		{id: 1, host: "global.beefapi.com", pay: false, subscription: false},
		{id: 1, host: "enterprise.beefapi.com", pay: true, subscription: false},
		{id: 2, host: "enterprise.beefapi.com", pay: false, subscription: false},
	} {
		c, w := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, tc.id)
		c.Request.Host = tc.host
		GetTopUpInfo(c)
		var r struct {
			Data struct {
				PayMethods             []map[string]string `json:"pay_methods"`
				SubscriptionPayMethods []map[string]string `json:"subscription_pay_methods"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &r))
		for _, check := range []struct {
			methods []map[string]string
			want    bool
			name    string
		}{
			{r.Data.PayMethods, tc.pay, "pay"},
			{r.Data.SubscriptionPayMethods, tc.subscription, "subscription"},
		} {
			found := false
			for _, m := range check.methods {
				if m["type"] == "wxpay" {
					found = true
				}
			}
			require.Equal(t, check.want, found, tc.host+" "+check.name)
		}
	}
}

func TestZpayWxpay2VerifiedAliasCreditsAndRejectsTampering(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withZpay(t, "off")
	trade := newZpayTradeNo(false)
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, Amount: 10, Money: 73, TradeNo: trade, PaymentMethod: "wxpay", Status: common.TopUpStatusPending}).Error)
	fields := map[string]string{"pid": "newmerchant", "type": "wxpay2", "out_trade_no": trade, "trade_no": "wx2" + trade, "money": "73.00", "trade_status": "TRADE_SUCCESS"}
	signed := epay.GenerateParams(fields, "newsecret")
	toURL := func(p map[string]string) string {
		q := url.Values{}
		for k, v := range p {
			q.Set(k, v)
		}
		return "/api/user/epay/notify?" + q.Encode()
	}
	signed["type"] = "wxpay"
	require.Equal(t, "fail", performEpayNotify(toURL(signed)).Body.String())
	signed["type"] = "wxpay2"
	require.Equal(t, "success", performEpayNotify(toURL(signed)).Body.String())
	require.Equal(t, "success", performEpayNotify(toURL(signed)).Body.String())
	var u model.User
	require.NoError(t, db.First(&u, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), u.Quota)
	require.Equal(t, "wxpay2", epayOrderMethod("USR1NOold", "wxpay2"))
	require.Equal(t, "alipay", epayOrderMethod(trade, "alipay"))
	require.Equal(t, "wxpay3", epayOrderMethod(trade, "wxpay3"))
}
