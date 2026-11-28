package controller

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func withZpayAlipay(t *testing.T, mode string) {
	t.Helper()
	old := operation_setting.GetZpaySettingSnapshot()
	apply := func(s operation_setting.ZpaySetting) {
		values, err := config.ConfigToMap(&s)
		require.NoError(t, err)
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get(operation_setting.ZpayConfigName), values))
		operation_setting.RefreshZpaySettingSnapshot()
	}
	next := old
	next.AlipayCID, next.AlipayTopupMode, next.AlipaySubscriptionMode = "26107", mode, mode
	next.AlipayAllowlistUserIDs = []int{1}
	apply(next)
	t.Cleanup(func() { apply(old) })
}

func zpayMethodCallback(t *testing.T, trade, method, money, key string) string {
	t.Helper()
	params := epay.GenerateParams(map[string]string{"pid": "newmerchant", "type": method, "out_trade_no": trade, "trade_no": "upstream" + trade, "money": money, "trade_status": "TRADE_SUCCESS"}, key)
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	return "/api/user/epay/notify?" + q.Encode()
}

func TestZpayAlipayCanaryIsIndependentAndUsesSignedChannel(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerEpayPayMethods(t, nil)
	withControllerEpayWxpayRollout(t, operation_setting.EpayWxpayRolloutSetting{TopupMode: "off", SubscriptionMode: "off"})
	withZpay(t, "on")
	withZpayAlipay(t, "canary")
	for _, tc := range []struct {
		id                   int
		host                 string
		alipay, subscription bool
	}{
		{1, "beefapi.com", true, true}, {2, "beefapi.com", false, false},
		{1, "enterprise.beefapi.com", true, false}, {2, "enterprise.beefapi.com", false, false},
		{1, "global.beefapi.com", false, false},
	} {
		c, w := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, tc.id)
		c.Request.Host = tc.host
		GetTopUpInfo(c)
		var raw struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &raw))
		has := func(key, method string) bool {
			methods, _ := raw.Data[key].([]any)
			for _, m := range methods {
				if m.(map[string]any)["type"] == method {
					return true
				}
			}
			return false
		}
		require.Equal(t, tc.alipay, has("pay_methods", "alipay"), tc.host)
		require.Equal(t, tc.subscription, has("subscription_pay_methods", "alipay"), tc.host)
		require.Equal(t, tc.host != "global.beefapi.com", has("pay_methods", "wxpay"))
		c, w = newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{"amount": 10, "payment_method": "alipay"}, tc.id)
		c.Request.Host = tc.host
		RequestEpay(c)
		if !tc.alipay {
			require.Contains(t, w.Body.String(), "支付方式不存在")
			continue
		}
		var r struct {
			Message, URL string
			Data         map[string]string
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &r))
		require.Equal(t, "success", r.Message, w.Body.String())
		require.Equal(t, "https://zpayz.cn/submit.php", r.URL)
		require.Equal(t, "26107", r.Data["cid"])
		require.Equal(t, "alipay", r.Data["type"])
		require.Equal(t, epay.GenerateParams(r.Data, "newsecret")["sign"], r.Data["sign"])
		require.True(t, operation_setting.IsZpayTradeNo(r.Data["out_trade_no"]))
		var saved model.TopUp
		require.NoError(t, db.Where("trade_no = ?", r.Data["out_trade_no"]).First(&saved).Error)
		require.Equal(t, "alipay", saved.PaymentMethod)
		if tc.host == "enterprise.beefapi.com" {
			require.Equal(t, model.WalletMarketEnterprise, saved.WalletMarket())
		}
	}
}

func TestZpayAlipaySettlesOnceAfterDisableAndQueriesItsProvider(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withZpay(t, "off")
	withZpayAlipay(t, "off")
	// ZPAY settlement must also work without a legacy Epay account configured.
	operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = "", "", ""
	trade := newZpayTradeNo(false)
	order := model.TopUp{UserId: 1, Amount: 10, Money: 73, TradeNo: trade, PaymentMethod: "alipay", Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order).Error)
	for _, callback := range []string{
		zpayMethodCallback(t, trade, "alipay", "73.00", "wrong"),
		zpayMethodCallback(t, trade, "alipay", "72.00", "newsecret"),
		zpayMethodCallback(t, trade, "wxpay", "73.00", "newsecret"),
		zpayMethodCallback(t, trade, "alipay2", "73.00", "newsecret"),
	} {
		require.Equal(t, "fail", performEpayNotify(callback).Body.String())
	}
	callback := zpayMethodCallback(t, trade, "alipay", "73.00", "newsecret")
	require.Equal(t, "success", performEpayNotify(callback).Body.String())
	require.Equal(t, "success", performEpayNotify(callback).Body.String())
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, int(10*common.QuotaPerUnit), user.Quota)
	oldClient := epayOrderQueryHTTPClient
	t.Cleanup(func() { epayOrderQueryHTTPClient = oldClient })
	epayOrderQueryHTTPClient = &http.Client{Transport: zpayRoundTripper(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "newmerchant", r.URL.Query().Get("pid"))
		require.Equal(t, "newsecret", r.URL.Query().Get("key"))
		require.Equal(t, trade, r.URL.Query().Get("out_trade_no"))
		body, err := common.Marshal(map[string]any{"code": 1, "status": 1, "pid": "newmerchant", "type": "alipay", "trade_no": "upstream" + trade, "out_trade_no": trade, "money": "73.00"})
		require.NoError(t, err)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	result, err := queryEpayOrder(context.Background(), trade)
	require.NoError(t, err)
	require.NoError(t, validateQueriedEpayOrder(result, &order))
	c, w := newAuthenticatedContext(t, http.MethodGet, strings.Replace(callback, "/notify?", "/return?", 1), nil, 0)
	EpayTopUpReturn(c)
	require.Equal(t, http.StatusFound, w.Code)
	require.Contains(t, w.Header().Get("Location"), "order_id="+trade)
}

func TestZpayAlipayConfigCanBeAddedWhileWechatRemainsOn(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
	})
	db := setupTopupSupplyPackControllerTestDB(t)
	withZpay(t, "on")
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, TradeNo: newZpayTradeNo(false), PaymentMethod: "wxpay", Status: common.TopUpStatusPending}).Error)
	require.Error(t, model.UpdateOption("zpay_setting.alipay_topup_mode", "canary"))
	require.NoError(t, model.UpdateOption("zpay_setting.alipay_cid", "26107"))
	require.Error(t, model.UpdateOption("zpay_setting.alipay_cid", "26107,24064"))
	require.Error(t, model.UpdateOption("zpay_setting.alipay_topup_mode", "other"))
	require.Error(t, model.UpdateOption("zpay_setting.alipay_allowlist_user_ids", "[1,1]"))
	require.NoError(t, model.UpdateOption("zpay_setting.alipay_allowlist_user_ids", "[1]"))
	require.NoError(t, model.UpdateOption("zpay_setting.alipay_topup_mode", "canary"))
	require.True(t, operation_setting.GetZpaySettingSnapshot().AllowsMethod(1, false, "alipay"))
	require.False(t, operation_setting.GetZpaySettingSnapshot().AllowsMethod(2, false, "alipay"))
	require.Error(t, model.UpdateOption("zpay_setting.alipay_cid", "26108"))
	require.Error(t, model.UpdateOption("zpay_setting.api_key", "replacement"))
	require.NoError(t, model.UpdateOption("zpay_setting.alipay_topup_mode", "off"))
	require.NoError(t, db.Create(&model.TopUp{UserId: 1, TradeNo: newZpayTradeNo(false), PaymentMethod: "alipay", Status: common.TopUpStatusPending}).Error)
	require.Error(t, model.UpdateOption("zpay_setting.alipay_cid", "26108"))
}
