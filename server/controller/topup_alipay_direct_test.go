package controller

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type alipayDirectTestFixture struct {
	user         *model.User
	otherUser    *model.User
	appPriv      *rsa.PrivateKey
	alipayPriv   *rsa.PrivateKey
	cfg          operation_setting.AlipayDirectConfig
	receiptCalls atomic.Int32
}

func (f *alipayDirectTestFixture) signAlipayRaw(t *testing.T, payload []byte) string {
	t.Helper()
	digest := sha256.Sum256(payload)
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.alipayPriv, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

func (f *alipayDirectTestFixture) signAlipayCallback(t *testing.T, params map[string]string) url.Values {
	t.Helper()
	vals := url.Values{}
	keys := make([]string, 0, len(params))
	for k, v := range params {
		vals.Set(k, v)
		if k == "sign" || k == "sign_type" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(params[k])
	}
	vals.Set("sign_type", "RSA2")
	vals.Set("sign", f.signAlipayRaw(t, []byte(b.String())))
	return vals
}

func setupAlipayDirectControllerTest(t *testing.T, gatewayHandler func(fix *alipayDirectTestFixture, w http.ResponseWriter, r *http.Request)) (*alipayDirectTestFixture, *httptest.Server) {
	t.Helper()
	user := setupGlobalPaymentControllerTest(t)
	otherUser := &model.User{Username: "alipay-other-user", Password: "x", AffCode: "alipayother", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(otherUser).Error)

	oldRedis := common.RedisEnabled
	oldPrice := operation_setting.Price
	oldMinTopUp := operation_setting.MinTopUp
	oldPayAddress, oldEpayID, oldEpayKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	oldPayMethods := operation_setting.PayMethods
	oldClientFactory := newAlipayDirectClient
	oldReceiptSender := sendTopUpReceiptForOrder

	common.RedisEnabled = false
	operation_setting.Price = 1
	operation_setting.MinTopUp = 20
	operation_setting.PayAddress = ""
	operation_setting.EpayId = ""
	operation_setting.EpayKey = ""
	operation_setting.PayMethods = nil

	appPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	alipayPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cfg := operation_setting.AlipayDirectConfig{
		AppID:            "2021007129684094",
		SellerID:         "2088123456789012",
		PrivateKey:       appPriv,
		PublicKey:        &alipayPriv.PublicKey,
		NotifyURL:        "https://beeftv.cn/api/payments/alipay/notify",
		ReturnURL:        "https://beeftv.cn/api/payments/alipay/return",
		Mode:             operation_setting.AlipayDirectModeCanary,
		AllowlistUserIDs: []int{user.Id},
		MinTopUp:         1,
	}
	restoreCfg := operation_setting.SetAlipayDirectConfigForTest(cfg)

	fix := &alipayDirectTestFixture{
		user:       user,
		otherUser:  otherUser,
		appPriv:    appPriv,
		alipayPriv: alipayPriv,
		cfg:        cfg,
	}

	var srv *httptest.Server
	if gatewayHandler != nil {
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gatewayHandler(fix, w, r)
		}))
		newAlipayDirectClient = func(c operation_setting.AlipayDirectConfig) (*service.AlipayDirectClient, error) {
			return service.NewAlipayDirectClientWithGatewayURL(c, srv.URL)
		}
	}

	sendTopUpReceiptForOrder = func(int, float64, int64, string) {
		fix.receiptCalls.Add(1)
	}

	t.Cleanup(func() {
		if srv != nil {
			srv.Close()
		}
		restoreCfg()
		common.RedisEnabled = oldRedis
		operation_setting.Price = oldPrice
		operation_setting.MinTopUp = oldMinTopUp
		operation_setting.PayAddress = oldPayAddress
		operation_setting.EpayId = oldEpayID
		operation_setting.EpayKey = oldEpayKey
		operation_setting.PayMethods = oldPayMethods
		newAlipayDirectClient = oldClientFactory
		sendTopUpReceiptForOrder = oldReceiptSender
	})

	return fix, srv
}

func enterpriseContextForAlipay(method, path string, body []byte, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, "https://beeftv.cn"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, "https://beeftv.cn"+path, nil)
	}
	req.Host = "beeftv.cn"
	c.Request = req
	if userID > 0 {
		c.Set("id", userID)
	}
	middleware.SiteContext()(c)
	return c, w
}

func TestEnterpriseTopUpInfoReplacesAlipayInPlaceAndQuotesMinTopUp(t *testing.T) {
	fix, _ := setupAlipayDirectControllerTest(t, nil)

	// Enable ZPay Alipay alongside Alipay Direct canary to prove in-place
	// replacement for allowlisted users and ZPay fallback for others.
	prevZpay := operation_setting.GetZpaySettingSnapshot()
	applyZpay := func(s operation_setting.ZpaySetting) {
		vals, err := config.ConfigToMap(&s)
		require.NoError(t, err)
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get(operation_setting.ZpayConfigName), vals))
		operation_setting.RefreshZpaySettingSnapshot()
	}
	applyZpay(operation_setting.ZpaySetting{
		Gateway:                "https://zpayz.cn",
		PID:                    "2026041410245110",
		APIKey:                 "zpay-test-key",
		AlipayCID:              "26107",
		AlipayTopupMode:        "on",
		AlipaySubscriptionMode: "off",
		TopupMode:              "off",
		SubscriptionMode:       "off",
	})
	t.Cleanup(func() { applyZpay(prevZpay) })

	// Allowlisted user gets alipay_direct replacing ZPay alipay in-place under plain "支付宝"
	c, w := enterpriseContextForAlipay(http.MethodGet, "/api/user/topup/info", nil, fix.user.Id)
	GetTopUpInfo(c)
	require.Equal(t, http.StatusOK, w.Code)
	var infoResp struct {
		Success bool `json:"success"`
		Data    struct {
			EnableOnlineTopup bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &infoResp))
	require.True(t, infoResp.Success)
	require.True(t, infoResp.Data.EnableOnlineTopup)
	require.Len(t, infoResp.Data.PayMethods, 1)
	require.Equal(t, PaymentMethodAlipayDirect, infoResp.Data.PayMethods[0]["type"])
	require.Equal(t, "支付宝", infoResp.Data.PayMethods[0]["name"])
	require.Equal(t, "1", infoResp.Data.PayMethods[0]["min_topup"])

	// Non-allowlisted user falls back cleanly to ZPay alipay
	cOther, wOther := enterpriseContextForAlipay(http.MethodGet, "/api/user/topup/info", nil, fix.otherUser.Id)
	GetTopUpInfo(cOther)
	require.Equal(t, http.StatusOK, wOther.Code)
	var otherResp struct {
		Data struct {
			PayMethods []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOther.Body.Bytes(), &otherResp))
	require.Len(t, otherResp.Data.PayMethods, 1)
	require.Equal(t, "alipay", otherResp.Data.PayMethods[0]["type"])

	// Desktop method builder mirrors the exact same allowlist & fallback
	cDeskAllow, _ := enterpriseContextForAlipay(http.MethodGet, "/v1/beeftv/topup/info", nil, fix.user.Id)
	deskAllowMethods := desktopAvailableCNYPayMethods(cDeskAllow, fix.user.Id)
	require.Len(t, deskAllowMethods, 1)
	require.Equal(t, "alipay", deskAllowMethods[0]["type"])
	require.Equal(t, "支付宝", deskAllowMethods[0]["name"])
	require.Equal(t, "true", deskAllowMethods[0]["inline_qr"])
	require.Equal(t, "1", deskAllowMethods[0]["min_topup"])

	cDeskOther, _ := enterpriseContextForAlipay(http.MethodGet, "/v1/beeftv/topup/info", nil, fix.otherUser.Id)
	deskOtherMethods := desktopAvailableCNYPayMethods(cDeskOther, fix.otherUser.Id)
	require.Len(t, deskOtherMethods, 1)
	require.Equal(t, "alipay", deskOtherMethods[0]["type"])
	require.Empty(t, deskOtherMethods[0]["min_topup"])

	// RequestAmount allows 1 CNY for allowlisted alipay_direct
	cQuote, wQuote := enterpriseContextForAlipay(http.MethodPost, "/api/user/amount", []byte(`{"amount":1,"payment_method":"alipay_direct"}`), fix.user.Id)
	RequestAmount(cQuote)
	require.Equal(t, http.StatusOK, wQuote.Code)
	var quoteResp map[string]any
	require.NoError(t, json.Unmarshal(wQuote.Body.Bytes(), &quoteResp))
	require.Equal(t, "success", quoteResp["message"])
	require.Equal(t, "1.00", quoteResp["data"])
}

func TestAlipayDirectCheckoutNotifyReturnAndIdempotency(t *testing.T) {
	fix, _ := setupAlipayDirectControllerTest(t, nil)

	// Non-allowlisted user rejected
	cForbid, wForbid := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/checkout", []byte(`{"amount":1}`), fix.otherUser.Id)
	CreateEnterpriseAlipayDirectTopUp(cForbid)
	require.Equal(t, http.StatusForbidden, wForbid.Code)

	// Allowlisted user creates 1 CNY checkout
	cCreate, wCreate := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/checkout", []byte(`{"amount":1}`), fix.user.Id)
	CreateEnterpriseAlipayDirectTopUp(cCreate)
	require.Equal(t, http.StatusOK, wCreate.Code, wCreate.Body.String())

	var createResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo       string            `json:"trade_no"`
			URL           string            `json:"url"`
			Fields        map[string]string `json:"data"`
			AmountCNY     string            `json:"amount_cny"`
			PaymentMethod string            `json:"payment_method"`
			QREmbed       *struct {
				ActionURL string            `json:"action_url"`
				Fields    map[string]string `json:"fields"`
			} `json:"qr_embed"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCreate.Body.Bytes(), &createResp))
	require.True(t, createResp.Success)
	require.True(t, operation_setting.IsAlipayDirectTradeNo(createResp.Data.TradeNo))
	require.Equal(t, "https://openapi.alipay.com/gateway.do?charset=utf-8", createResp.Data.URL)
	require.Equal(t, "1.00", createResp.Data.AmountCNY)
	require.Equal(t, PaymentMethodAlipayDirect, createResp.Data.PaymentMethod)
	require.Equal(t, "alipay.trade.page.pay", createResp.Data.Fields["method"])
	require.NotEmpty(t, createResp.Data.Fields["sign"])
	require.NotNil(t, createResp.Data.QREmbed)
	require.Equal(t, "https://openapi.alipay.com/gateway.do?charset=utf-8", createResp.Data.QREmbed.ActionURL)
	require.Equal(t, "https://beeftv.cn/api/payments/alipay/return/embed", createResp.Data.QREmbed.Fields["return_url"])
	require.Contains(t, createResp.Data.QREmbed.Fields["biz_content"], `"qr_pay_mode":"4"`)
	require.Contains(t, createResp.Data.QREmbed.Fields["biz_content"], `"qrcode_width":"192"`)

	tradeNo := createResp.Data.TradeNo

	// Sync return with valid signature redirects to /console/topup WITHOUT crediting
	retParams := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": tradeNo,
		"trade_no":     "20261204220014000010",
		"total_amount": "1.00",
		"method":       "alipay.trade.page.pay.return",
		"charset":      "utf-8",
		"version":      "1.0",
		"timestamp":    "2026-12-04 21:05:00",
	})
	wRet := httptest.NewRecorder()
	cRet, _ := gin.CreateTestContext(wRet)
	cRet.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/payments/alipay/return?"+retParams.Encode(), nil)
	AlipayDirectReturn(cRet)
	require.Equal(t, http.StatusFound, wRet.Code)
	loc, err := url.Parse(wRet.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "/console/topup", loc.Path)
	require.Equal(t, tradeNo, loc.Query().Get("order_id"))

	// Balance must still be 0 after return redirect
	walletBefore, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 0, walletBefore.Quota)

	// Tampered notify signature -> 401 failure
	badNotify := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": tradeNo,
		"trade_no":     "20261204220014000010",
		"trade_status": "TRADE_SUCCESS",
		"total_amount": "1.00",
	})
	badNotify.Set("total_amount", "999.00")
	wBad := httptest.NewRecorder()
	cBad, _ := gin.CreateTestContext(wBad)
	cBad.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", strings.NewReader(badNotify.Encode()))
	cBad.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	AlipayDirectNotify(cBad)
	require.Equal(t, http.StatusUnauthorized, wBad.Code)
	require.Equal(t, "failure", wBad.Body.String())

	// Turn rollout mode OFF before callback arrives: in-flight paid order MUST still settle!
	offCfg := fix.cfg
	offCfg.Mode = operation_setting.AlipayDirectModeOff
	restoreOff := operation_setting.SetAlipayDirectConfigForTest(offCfg)
	defer restoreOff()

	// Valid WAIT_BUYER_PAY callback acks 200 success without crediting
	waitNotify := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": tradeNo,
		"trade_no":     "20261204220014000010",
		"trade_status": "WAIT_BUYER_PAY",
		"total_amount": "1.00",
	})
	wWait := httptest.NewRecorder()
	cWait, _ := gin.CreateTestContext(wWait)
	cWait.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", strings.NewReader(waitNotify.Encode()))
	AlipayDirectNotify(cWait)
	require.Equal(t, http.StatusOK, wWait.Code)
	require.Equal(t, "success", wWait.Body.String())

	// Valid TRADE_SUCCESS callback carrying refund_fee=0.00 (standard Alipay
	// async notify payload on non-refunded payment) MUST still settle once.
	paidNotify := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": tradeNo,
		"trade_no":     "20261204220014000010",
		"trade_status": "TRADE_SUCCESS",
		"total_amount": "1.00",
		"refund_fee":   "0.00",
	})
	for i := 0; i < 2; i++ {
		wPaid := httptest.NewRecorder()
		cPaid, _ := gin.CreateTestContext(wPaid)
		cPaid.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", strings.NewReader(paidNotify.Encode()))
		AlipayDirectNotify(cPaid)
		require.Equal(t, http.StatusOK, wPaid.Code)
		require.Equal(t, "success", wPaid.Body.String())
	}

	walletAfter, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, int(common.QuotaPerUnit), walletAfter.Quota)
	require.Equal(t, int32(1), fix.receiptCalls.Load())

	// Positive refund_fee on a fresh pending order MUST NOT credit balance
	restoreCanary := operation_setting.SetAlipayDirectConfigForTest(fix.cfg)
	defer restoreCanary()
	createdRefund, errStatus, errMsg := createAlipayDirectOrder(service.SiteContext{
		Market:    service.SiteMarketEnterprise,
		Brand:     "beeftv",
		EntryHost: "beeftv.cn",
		AppOrigin: "https://beeftv.cn",
	}, fix.user.Id, 1, alipayWebInlineQRWidth)
	require.Equal(t, 0, errStatus, errMsg)

	refundNotify := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": createdRefund.TopUp.TradeNo,
		"trade_no":     "20261204220014000011",
		"trade_status": "TRADE_SUCCESS",
		"total_amount": "1.00",
		"refund_fee":   "0.50",
		"gmt_refund":   "2026-12-04 21:10:00",
	})
	wRef := httptest.NewRecorder()
	cRef, _ := gin.CreateTestContext(wRef)
	cRef.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", strings.NewReader(refundNotify.Encode()))
	AlipayDirectNotify(cRef)
	require.Equal(t, http.StatusOK, wRef.Code)
	require.Equal(t, "success", wRef.Body.String())

	walletStill, err := model.GetUserWalletForMarket(fix.user.Id, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, int(common.QuotaPerUnit), walletStill.Quota)

	// TRADE_CLOSED with refund_fee=0.00 MUST expire the pending order
	closedNotify := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"seller_id":    fix.cfg.SellerID,
		"out_trade_no": createdRefund.TopUp.TradeNo,
		"trade_no":     "20261204220014000011",
		"trade_status": "TRADE_CLOSED",
		"total_amount": "1.00",
		"refund_fee":   "0.00",
	})
	wClose := httptest.NewRecorder()
	cClose, _ := gin.CreateTestContext(wClose)
	cClose.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", strings.NewReader(closedNotify.Encode()))
	AlipayDirectNotify(cClose)
	require.Equal(t, http.StatusOK, wClose.Code)
	require.Equal(t, "success", wClose.Body.String())
	var closedOrder model.TopUp
	require.NoError(t, model.DB.Where("trade_no = ?", createdRefund.TopUp.TradeNo).First(&closedOrder).Error)
	require.Equal(t, common.TopUpStatusExpired, closedOrder.Status)
}

func TestAlipayDirectNotifyFailsClosedWhenUnconfigured(t *testing.T) {
	restore := operation_setting.SetAlipayDirectConfigForTest(operation_setting.AlipayDirectConfig{})
	defer restore()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/alipay/notify", strings.NewReader("out_trade_no=ALT1234567890"))
	AlipayDirectNotify(c)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "failure", w.Body.String())
}

func TestAlipayDirectReconcileStatesAndDesktopLinkage(t *testing.T) {
	var queryMode string
	var targetTradeNo string
	fix, _ := setupAlipayDirectControllerTest(t, func(f *alipayDirectTestFixture, w http.ResponseWriter, r *http.Request) {
		var node string
		switch queryMode {
		case "not_exist":
			node = `{"code":"40004","msg":"Business Failed","sub_code":"ACQ.TRADE_NOT_EXIST","sub_msg":"交易不存在"}`
		case "paid":
			// Standard alipay.trade.query omits seller_id even when ALIPAY_SELLER_ID is configured!
			node = fmt.Sprintf(`{"code":"10000","msg":"Success","out_trade_no":%q,"trade_no":"20261204220014000099","trade_status":"TRADE_SUCCESS","total_amount":"1.00"}`, targetTradeNo)
		case "refunded":
			node = fmt.Sprintf(`{"code":"10000","msg":"Success","out_trade_no":%q,"trade_no":"20261204220014000097","trade_status":"TRADE_SUCCESS","total_amount":"1.00","refund_fee":"0.50"}`, targetTradeNo)
		case "closed":
			node = fmt.Sprintf(`{"code":"10000","msg":"Success","out_trade_no":%q,"trade_no":"20261204220014000098","trade_status":"TRADE_CLOSED","total_amount":"1.00"}`, targetTradeNo)
		}
		sig := f.signAlipayRaw(t, []byte(node))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"alipay_trade_query_response":%s,"sign":%q}`, node, sig)
	})

	// Create order via shared desktop flow
	cDesktop, wDesktop := enterpriseContextForAlipay(http.MethodPost, "/v1/beeftv/topup/checkout", []byte(`{"payment_method":"alipay","amount":1}`), fix.user.Id)
	createBeefTVAlipayDirectCheckout(cDesktop, fix.user.Id, "https://beeftv.cn", beefTVTopUpCheckoutRequest{
		PaymentMethod: "alipay",
		Amount:        1,
	})
	require.Equal(t, http.StatusOK, wDesktop.Code, wDesktop.Body.String())
	var deskResp struct {
		Success bool `json:"success"`
		Data    struct {
			CheckoutURL   string `json:"checkout_url"`
			TradeNo       string `json:"trade_no"`
			PaymentMethod string `json:"payment_method"`
			QRExpiresAt   string `json:"qr_expires_at"`
			QREmbed       *struct {
				ActionURL string            `json:"action_url"`
				Fields    map[string]string `json:"fields"`
			} `json:"qr_embed"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDesktop.Body.Bytes(), &deskResp))
	require.True(t, deskResp.Success)
	require.Equal(t, "alipay", deskResp.Data.PaymentMethod)
	require.True(t, operation_setting.IsAlipayDirectTradeNo(deskResp.Data.TradeNo))
	require.Contains(t, deskResp.Data.CheckoutURL, "/api/payments/enterprise/topup-launch?")
	require.NotEmpty(t, deskResp.Data.QRExpiresAt)
	require.NotNil(t, deskResp.Data.QREmbed)
	require.Contains(t, deskResp.Data.QREmbed.ActionURL, "charset=utf-8")
	require.Contains(t, deskResp.Data.QREmbed.Fields["biz_content"], `"qr_pay_mode":"4"`)
	require.Contains(t, deskResp.Data.QREmbed.Fields["biz_content"], `"qrcode_width":"184"`)
	targetTradeNo = deskResp.Data.TradeNo

	// Turn rollout mode OFF before launch/resume/reconcile: already-created
	// pending desktop order MUST still be resumable, launchable, and settle!
	offCfg := fix.cfg
	offCfg.Mode = operation_setting.AlipayDirectModeOff
	restoreOff := operation_setting.SetAlipayDirectConfigForTest(offCfg)
	defer restoreOff()

	var persistedOrder model.TopUp
	require.NoError(t, model.DB.Where("trade_no = ?", targetTradeNo).First(&persistedOrder).Error)
	cResume, wResume := enterpriseContextForAlipay(http.MethodPost, "/v1/beeftv/topup/checkout", nil, fix.user.Id)
	resumeBeefTVAlipayDirectCheckout(cResume, "https://beeftv.cn", &persistedOrder)
	require.Equal(t, http.StatusOK, wResume.Code, wResume.Body.String())
	require.Contains(t, wResume.Body.String(), `"qr_embed"`)
	require.Contains(t, wResume.Body.String(), `\"qr_pay_mode\":\"4\"`)

	// Opening the signed launch URL after mode=off STILL renders auto-submit POST form
	parsedLaunch, err := url.Parse(deskResp.Data.CheckoutURL)
	require.NoError(t, err)
	cLaunch, wLaunch := enterpriseContextForAlipay(http.MethodGet, parsedLaunch.RequestURI(), nil, 0)
	LaunchEnterpriseTopUp(cLaunch)
	require.Equal(t, http.StatusOK, wLaunch.Code)
	require.Contains(t, wLaunch.Body.String(), `action="`)
	require.Contains(t, wLaunch.Body.String(), `name="biz_content"`)
	require.Contains(t, wLaunch.Body.String(), `name="sign"`)

	// Tampered launch sig rejected 403
	tamperedQ := parsedLaunch.Query()
	tamperedQ.Set("sig", strings.Repeat("a", 64))
	parsedLaunch.RawQuery = tamperedQ.Encode()
	cTamper, wTamper := enterpriseContextForAlipay(http.MethodGet, parsedLaunch.RequestURI(), nil, 0)
	LaunchEnterpriseTopUp(cTamper)
	require.Equal(t, http.StatusForbidden, wTamper.Code)

	// Reconcile on ACQ.TRADE_NOT_EXIST keeps order pending
	queryMode = "not_exist"
	cRec1, wRec1 := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/reconcile", []byte(fmt.Sprintf(`{"trade_no":%q}`, targetTradeNo)), fix.user.Id)
	ReconcileEnterpriseAlipayDirectTopUp(cRec1)
	require.Equal(t, http.StatusOK, wRec1.Code)
	require.Contains(t, wRec1.Body.String(), `"status":"pending"`)

	// Cross-user reconcile returns 404
	cCross, wCross := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/reconcile", []byte(fmt.Sprintf(`{"trade_no":%q}`, targetTradeNo)), fix.otherUser.Id)
	ReconcileEnterpriseAlipayDirectTopUp(cCross)
	require.Equal(t, http.StatusNotFound, wCross.Code)

	// Reconcile on refunded query response returns support message without crediting
	queryMode = "refunded"
	cRecRef, wRecRef := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/reconcile", []byte(fmt.Sprintf(`{"trade_no":%q}`, targetTradeNo)), fix.user.Id)
	ReconcileEnterpriseAlipayDirectTopUp(cRecRef)
	require.Equal(t, http.StatusOK, wRecRef.Code)
	require.Contains(t, wRecRef.Body.String(), "涉及退款")

	// Reconcile on TRADE_SUCCESS (even without seller_id in query response & with mode=off) settles atomically
	queryMode = "paid"
	cRec2, wRec2 := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/reconcile", []byte(fmt.Sprintf(`{"trade_no":%q}`, targetTradeNo)), fix.user.Id)
	ReconcileEnterpriseAlipayDirectTopUp(cRec2)
	require.Equal(t, http.StatusOK, wRec2.Code)
	require.Contains(t, wRec2.Body.String(), `"status":"success"`)
	require.Contains(t, wRec2.Body.String(), `"credited":true`)

	// Second reconcile is idempotent (credited=false)
	cRec3, wRec3 := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/reconcile", []byte(fmt.Sprintf(`{"trade_no":%q}`, targetTradeNo)), fix.user.Id)
	ReconcileEnterpriseAlipayDirectTopUp(cRec3)
	require.Equal(t, http.StatusOK, wRec3.Code)
	require.Contains(t, wRec3.Body.String(), `"credited":false`)

	// Create a second order and verify TRADE_CLOSED marks it expired
	restoreOn := operation_setting.SetAlipayDirectConfigForTest(fix.cfg)
	defer restoreOn()
	created2, errStatus, errMsg := createAlipayDirectOrder(service.SiteContext{
		Market:    service.SiteMarketEnterprise,
		Brand:     "beeftv",
		EntryHost: "beeftv.cn",
		AppOrigin: "https://beeftv.cn",
	}, fix.user.Id, 1, alipayDesktopInlineQRWidth)
	require.Equal(t, 0, errStatus, errMsg)
	require.NotNil(t, created2.QRForm)
	targetTradeNo = created2.TopUp.TradeNo
	queryMode = "closed"

	cClosed, wClosed := enterpriseContextForAlipay(http.MethodPost, "/api/payments/enterprise/alipay/reconcile", []byte(fmt.Sprintf(`{"trade_no":%q}`, targetTradeNo)), fix.user.Id)
	ReconcileEnterpriseAlipayDirectTopUp(cClosed)
	require.Equal(t, http.StatusOK, wClosed.Code)
	require.Contains(t, wClosed.Body.String(), `"status":"expired"`)

	var refreshed model.TopUp
	require.NoError(t, model.DB.Where("trade_no = ?", targetTradeNo).First(&refreshed).Error)
	require.Equal(t, common.TopUpStatusExpired, refreshed.Status)
	require.Greater(t, refreshed.PaymentCodeExpiresAt, time.Now().Unix()-60)

	// Dedicated /return/embed route works without Sec-Fetch-Dest header: expired order renders neutral card with strict CSP.
	expiredReturnVals := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"out_trade_no": targetTradeNo,
		"trade_no":     "2026120522001499999999999999",
		"total_amount": "1.00",
		"seller_id":    fix.cfg.SellerID,
	})
	cIframeExp, wIframeExp := enterpriseContextForAlipay(http.MethodGet, "/api/payments/alipay/return/embed?"+expiredReturnVals.Encode(), nil, 0)
	AlipayDirectReturn(cIframeExp)
	require.Equal(t, http.StatusOK, wIframeExp.Code)
	require.Equal(t, "nosniff", wIframeExp.Header().Get("X-Content-Type-Options"))
	require.Contains(t, wIframeExp.Header().Get("Content-Security-Policy"), "form-action 'none'")
	require.Contains(t, wIframeExp.Body.String(), "订单状态已更新")
	require.NotContains(t, wIframeExp.Body.String(), "付款成功")

	// Dedicated /return/embed route on a paid/pending order renders compact success card without Sec-Fetch-Dest header.
	paidReturnVals := fix.signAlipayCallback(t, map[string]string{
		"app_id":       fix.cfg.AppID,
		"out_trade_no": deskResp.Data.TradeNo,
		"trade_no":     "2026120522001488888888888888",
		"total_amount": "1.00",
		"seller_id":    fix.cfg.SellerID,
	})
	cIframePaid, wIframePaid := enterpriseContextForAlipay(http.MethodGet, "/api/payments/alipay/return/embed?"+paidReturnVals.Encode(), nil, 0)
	AlipayDirectReturn(cIframePaid)
	require.Equal(t, http.StatusOK, wIframePaid.Code)
	require.Contains(t, wIframePaid.Body.String(), "付款成功")
	require.NotContains(t, wIframePaid.Body.String(), "/console/topup")

	// Tampered signature on /return/embed must still fail closed with 400.
	badIframeVals := url.Values{}
	for k, vs := range paidReturnVals {
		badIframeVals[k] = append([]string(nil), vs...)
	}
	badIframeVals.Set("total_amount", "999.00")
	cIframeBad, wIframeBad := enterpriseContextForAlipay(http.MethodGet, "/api/payments/alipay/return/embed?"+badIframeVals.Encode(), nil, 0)
	cIframeBad.Request.Header.Set("Sec-Fetch-Dest", "iframe")
	AlipayDirectReturn(cIframeBad)
	require.Equal(t, http.StatusBadRequest, wIframeBad.Code)
	require.Equal(t, "nosniff", wIframeBad.Header().Get("X-Content-Type-Options"))
	require.NotContains(t, wIframeBad.Body.String(), "付款成功")
}
