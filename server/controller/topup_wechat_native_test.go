package controller

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type weChatNativeTestFixture struct {
	user         *model.User
	otherUser    *model.User
	merchantPriv *rsa.PrivateKey
	wxPriv       *rsa.PrivateKey
	cfg          operation_setting.WeChatPayNativeConfig
	receiptCalls atomic.Int32
}

func (f *weChatNativeTestFixture) writeSignedWeChatResponse(t *testing.T, w http.ResponseWriter, statusCode int, body []byte) {
	t.Helper()
	tsStr := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "resp_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	msg := fmt.Sprintf("%s\n%s\n%s\n", tsStr, nonce, string(body))
	digest := sha256.Sum256([]byte(msg))
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, f.wxPriv, crypto.SHA256, digest[:])
	require.NoError(t, err)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Wechatpay-Serial", f.cfg.PublicKeyID)
	w.Header().Set("Wechatpay-Timestamp", tsStr)
	w.Header().Set("Wechatpay-Nonce", nonce)
	w.Header().Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(sigBytes))
	w.WriteHeader(statusCode)
	if len(body) > 0 {
		_, _ = w.Write(body)
	}
}

func setupWeChatNativeControllerTest(t *testing.T, serverHandler func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request)) (*weChatNativeTestFixture, *httptest.Server) {
	t.Helper()
	user := setupGlobalPaymentControllerTest(t)
	otherUser := &model.User{Username: "wechat-other-user", Password: "x", AffCode: "wechatother", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(otherUser).Error)

	oldRedis := common.RedisEnabled
	oldPrice := operation_setting.Price
	oldMinTopUp := operation_setting.MinTopUp
	oldPayAddress, oldEpayID, oldEpayKey := operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey
	oldPayMethods := operation_setting.PayMethods
	oldClientFactory := newWeChatPayNativeClient
	oldReceiptSender := sendTopUpReceiptForOrder

	common.RedisEnabled = false
	operation_setting.Price = 1
	operation_setting.MinTopUp = 20
	operation_setting.PayAddress = ""
	operation_setting.EpayId = ""
	operation_setting.EpayKey = ""
	operation_setting.PayMethods = nil

	merchantPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	wxPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cfg := operation_setting.WeChatPayNativeConfig{
		MchID:            "1600000001",
		AppID:            "wx1234567890abcdef",
		MerchantSerialNo: "MCHSERIAL0123456789",
		PrivateKey:       merchantPriv,
		APIV3Key:         []byte("0123456789abcdef0123456789abcdef"),
		PublicKey:        &wxPriv.PublicKey,
		PublicKeyID:      "PUB_KEY_ID_01160000000120261202000001",
		NotifyURL:        "https://beeftv.cn/api/payments/wechat/notify",
		Mode:             operation_setting.WeChatPayNativeModeCanary,
		AllowlistUserIDs: []int{user.Id},
		MinTopUp:         1,
	}
	restoreCfg := operation_setting.SetWeChatPayNativeConfigForTest(cfg)

	fix := &weChatNativeTestFixture{
		user:         user,
		otherUser:    otherUser,
		merchantPriv: merchantPriv,
		wxPriv:       wxPriv,
		cfg:          cfg,
	}

	var srv *httptest.Server
	if serverHandler != nil {
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serverHandler(fix, w, r)
		}))
		newWeChatPayNativeClient = func(c operation_setting.WeChatPayNativeConfig) (*service.WeChatPayNativeClient, error) {
			return service.NewWeChatPayNativeClientWithBaseURL(c, srv.URL)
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
		newWeChatPayNativeClient = oldClientFactory
		sendTopUpReceiptForOrder = oldReceiptSender
		common.RedisEnabled = oldRedis
		operation_setting.Price = oldPrice
		operation_setting.MinTopUp = oldMinTopUp
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey = oldPayAddress, oldEpayID, oldEpayKey
		operation_setting.PayMethods = oldPayMethods
	})

	return fix, srv
}

func (f *weChatNativeTestFixture) buildSignedNotifyRequest(t *testing.T, eventType string, txPayload map[string]any, ts int64, serialOverride string, mutateBody func([]byte) []byte, mutateSig func(string) string) *http.Request {
	t.Helper()
	plainBytes, err := json.Marshal(txPayload)
	require.NoError(t, err)
	block, err := aes.NewCipher(f.cfg.APIV3Key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	nonce := "123456789012"
	aad := "transaction"
	ciphertext := gcm.Seal(nil, []byte(nonce), plainBytes, []byte(aad))

	envelope := map[string]any{
		"id":            "EV-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		"create_time":   time.Now().Format(time.RFC3339),
		"event_type":    eventType,
		"resource_type": "encrypt-resource",
		"summary":       "支付成功",
		"resource": map[string]any{
			"original_type":   "transaction",
			"algorithm":       "AEAD_AES_256_GCM",
			"ciphertext":      base64.StdEncoding.EncodeToString(ciphertext),
			"associated_data": aad,
			"nonce":           nonce,
		},
	}
	rawBody, err := json.Marshal(envelope)
	require.NoError(t, err)
	if mutateBody != nil {
		rawBody = mutateBody(rawBody)
	}

	tsStr := strconv.FormatInt(ts, 10)
	headerNonce := "wxnonce_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	msg := fmt.Sprintf("%s\n%s\n%s\n", tsStr, headerNonce, string(rawBody))
	digest := sha256.Sum256([]byte(msg))
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, f.wxPriv, crypto.SHA256, digest[:])
	require.NoError(t, err)
	sigStr := base64.StdEncoding.EncodeToString(sigBytes)
	if mutateSig != nil {
		sigStr = mutateSig(sigStr)
	}

	serial := f.cfg.PublicKeyID
	if serialOverride != "" {
		serial = serialOverride
	}

	req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/payments/wechat/notify", bytes.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Wechatpay-Serial", serial)
	req.Header.Set("Wechatpay-Timestamp", tsStr)
	req.Header.Set("Wechatpay-Nonce", headerNonce)
	req.Header.Set("Wechatpay-Signature", sigStr)
	return req
}

func callWeChatController(t *testing.T, method, host, path string, userID int, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, "https://"+host+path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if userID > 0 {
		c.Set("id", userID)
	}
	handler(c)
	return w
}

func TestWeChatNativeVisibilityAndAmountQuoteRespectMarketAndAllowlist(t *testing.T) {
	fix, _ := setupWeChatNativeControllerTest(t, nil)

	// Allowlisted enterprise user sees wechat_native with min_topup=1 and enable_online_topup=true.
	wAllowed := callWeChatController(t, http.MethodGet, "beeftv.app", "/api/user/topup/info", fix.user.Id, "", GetTopUpInfo)
	require.Equal(t, http.StatusOK, wAllowed.Code)
	var allowedResp struct {
		Success bool `json:"success"`
		Data    struct {
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wAllowed.Body.Bytes(), &allowedResp))
	require.True(t, allowedResp.Success)
	require.True(t, allowedResp.Data.EnableOnlineTopUp)
	require.Len(t, allowedResp.Data.PayMethods, 1)
	require.Equal(t, PaymentMethodWeChatNative, allowedResp.Data.PayMethods[0]["type"])
	require.Equal(t, "微信支付", allowedResp.Data.PayMethods[0]["name"])
	require.Equal(t, "1", allowedResp.Data.PayMethods[0]["min_topup"])
	require.NotContains(t, wAllowed.Body.String(), "自建")

	// When ZPay wxpay + alipay are also configured, allowlisted user sees wechat_native
	// replace wxpay in-place as plain "微信支付" (no duplicate button, no "自建" suffix),
	// while non-allowlisted user keeps wxpay + alipay unchanged.
	withZpay(t, "on")
	withZpayAlipay(t, "on")
	wReplaced := callWeChatController(t, http.MethodGet, "beeftv.app", "/api/user/topup/info", fix.user.Id, "", GetTopUpInfo)
	require.Equal(t, http.StatusOK, wReplaced.Code)
	var replacedResp struct {
		Success bool `json:"success"`
		Data    struct {
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wReplaced.Body.Bytes(), &replacedResp))
	require.True(t, replacedResp.Data.EnableOnlineTopUp)
	require.Len(t, replacedResp.Data.PayMethods, 2)
	require.Equal(t, PaymentMethodWeChatNative, replacedResp.Data.PayMethods[0]["type"])
	require.Equal(t, "微信支付", replacedResp.Data.PayMethods[0]["name"])
	require.Equal(t, "alipay", replacedResp.Data.PayMethods[1]["type"])
	require.NotContains(t, wReplaced.Body.String(), "自建")

	wUnreplaced := callWeChatController(t, http.MethodGet, "beeftv.app", "/api/user/topup/info", fix.otherUser.Id, "", GetTopUpInfo)
	require.Equal(t, http.StatusOK, wUnreplaced.Code)
	var unreplacedResp struct {
		Success bool `json:"success"`
		Data    struct {
			PayMethods []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wUnreplaced.Body.Bytes(), &unreplacedResp))
	require.Len(t, unreplacedResp.Data.PayMethods, 2)
	require.Equal(t, "wxpay", unreplacedResp.Data.PayMethods[0]["type"])
	require.Equal(t, "alipay", unreplacedResp.Data.PayMethods[1]["type"])

	// When only alipay is configured (wxpay off), wechat_native is still prepended first as "微信支付".
	withZpay(t, "off")
	withZpayAlipay(t, "on")
	wPrepended := callWeChatController(t, http.MethodGet, "beeftv.app", "/api/user/topup/info", fix.user.Id, "", GetTopUpInfo)
	require.Equal(t, http.StatusOK, wPrepended.Code)
	var prependedResp struct {
		Success bool `json:"success"`
		Data    struct {
			PayMethods []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wPrepended.Body.Bytes(), &prependedResp))
	require.Len(t, prependedResp.Data.PayMethods, 2)
	require.Equal(t, PaymentMethodWeChatNative, prependedResp.Data.PayMethods[0]["type"])
	require.Equal(t, "微信支付", prependedResp.Data.PayMethods[0]["name"])
	require.Equal(t, "alipay", prependedResp.Data.PayMethods[1]["type"])

	// Restore empty ZPay config for the remaining assertions in this test.
	withZpay(t, "off")
	withZpayAlipay(t, "off")

	// Non-allowlisted enterprise user does NOT see wechat_native.
	wDenied := callWeChatController(t, http.MethodGet, "beeftv.app", "/api/user/topup/info", fix.otherUser.Id, "", GetTopUpInfo)
	require.Equal(t, http.StatusOK, wDenied.Code)
	var deniedResp struct {
		Success bool `json:"success"`
		Data    struct {
			EnableOnlineTopUp bool                `json:"enable_online_topup"`
			PayMethods        []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDenied.Body.Bytes(), &deniedResp))
	require.False(t, deniedResp.Data.EnableOnlineTopUp)
	require.Empty(t, deniedResp.Data.PayMethods)

	// Domestic and Global hosts NEVER expose wechat_native even for allowlisted user.
	for _, host := range []string{"beefapi.com", "global.beefapi.com"} {
		wOtherSite := callWeChatController(t, http.MethodGet, host, "/api/user/topup/info", fix.user.Id, "", GetTopUpInfo)
		require.Equal(t, http.StatusOK, wOtherSite.Code)
		require.NotContains(t, wOtherSite.Body.String(), PaymentMethodWeChatNative, host)
	}

	// RequestAmount allows 1 CNY quote for allowlisted enterprise wechat_native, but rejects for non-allowlisted or other methods.
	wQuoteOK := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/user/amount", fix.user.Id, `{"amount":1,"payment_method":"wechat_native"}`, RequestAmount)
	require.Equal(t, http.StatusOK, wQuoteOK.Code)
	require.Contains(t, wQuoteOK.Body.String(), `"message":"success"`)
	require.Contains(t, wQuoteOK.Body.String(), `"data":"1.00"`)

	wQuoteNonAllowlisted := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/user/amount", fix.otherUser.Id, `{"amount":1,"payment_method":"wechat_native"}`, RequestAmount)
	require.Contains(t, wQuoteNonAllowlisted.Body.String(), `"message":"error"`)

	wQuoteAlipay := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/user/amount", fix.user.Id, `{"amount":1,"payment_method":"alipay"}`, RequestAmount)
	require.Contains(t, wQuoteAlipay.Body.String(), `"message":"error"`)
}

func TestCreateEnterpriseWeChatNativeTopUpLifecycleAndGuards(t *testing.T) {
	var upstreamMode atomic.Value
	upstreamMode.Store("ok")
	fix, _ := setupWeChatNativeControllerTest(t, func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v3/pay/transactions/native", r.URL.Path)
		switch upstreamMode.Load().(string) {
		case "400":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"INVALID_REQUEST","message":"invalid param detail"}`))
		case "429":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"FREQUENCY_LIMITED","message":"rate limited"}`))
		case "502":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"code":"SYSTEM_ERROR","message":"internal secret trace"}`))
		case "unsigned":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=unsigned"}`))
		default:
			fix.writeSignedWeChatResponse(t, w, http.StatusOK, []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=liveqr123"}`))
		}
	})

	// Non-enterprise host rejected with 403.
	wDomestic := callWeChatController(t, http.MethodPost, "beefapi.com", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":1}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wDomestic.Code)

	// Non-allowlisted user rejected with 403.
	wNonAllow := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.otherUser.Id, `{"amount":1}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusForbidden, wNonAllow.Code)

	// Invalid amounts rejected with 400.
	for _, badBody := range []string{`{"amount":0}`, `{"amount":-5}`, `{"amount":1.5}`, `{"amount":100001}`} {
		wBad := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, badBody, CreateEnterpriseWeChatNativeTopUp)
		require.Equal(t, http.StatusBadRequest, wBad.Code, badBody)
	}

	// Happy path creates pending enterprise order and returns QR code URL.
	wOK := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":1}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
	var okResp struct {
		Success bool `json:"success"`
		Data    struct {
			TradeNo       string `json:"trade_no"`
			CodeURL       string `json:"code_url"`
			AmountCNY     string `json:"amount_cny"`
			ExpiresAt     string `json:"expires_at"`
			PaymentMethod string `json:"payment_method"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOK.Body.Bytes(), &okResp))
	require.True(t, okResp.Success)
	require.True(t, operation_setting.IsWeChatNativeTradeNo(okResp.Data.TradeNo))
	require.Equal(t, "weixin://wxpay/bizpayurl?pr=liveqr123", okResp.Data.CodeURL)
	require.Equal(t, "1.00", okResp.Data.AmountCNY)
	require.Equal(t, PaymentMethodWeChatNative, okResp.Data.PaymentMethod)
	_, parseErr := time.Parse(time.RFC3339, okResp.Data.ExpiresAt)
	require.NoError(t, parseErr)

	order := model.GetTopUpByTradeNo(okResp.Data.TradeNo)
	require.NotNil(t, order)
	require.Equal(t, common.TopUpStatusPending, order.Status)
	require.Equal(t, model.TopUpProductTypeEnterpriseCredit, order.ProductType)
	require.Equal(t, PaymentMethodWeChatNative, order.PaymentMethod)
	require.EqualValues(t, 1, order.Amount)
	require.EqualValues(t, 1.0, order.Money)

	// Explicit 400 business rejection marks pre-persisted order as failed and hides internals.
	upstreamMode.Store("400")
	w400 := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":10}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusBadGateway, w400.Code)
	require.NotContains(t, w400.Body.String(), "invalid param detail")
	var latest400 model.TopUp
	require.NoError(t, model.DB.Order("id DESC").First(&latest400).Error)
	require.Equal(t, common.TopUpStatusFailed, latest400.Status)

	// Indeterminate failures (502, 429, unsigned 200) must KEEP local order pending so a later callback/reconcile is never stranded.
	for _, mode := range []string{"502", "429", "unsigned"} {
		upstreamMode.Store(mode)
		wIndet := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":20}`, CreateEnterpriseWeChatNativeTopUp)
		require.Equal(t, http.StatusBadGateway, wIndet.Code, mode)
		require.NotContains(t, wIndet.Body.String(), "internal secret trace", mode)
		var latestIndet model.TopUp
		require.NoError(t, model.DB.Order("id DESC").First(&latestIndet).Error)
		require.Equal(t, common.TopUpStatusPending, latestIndet.Status, mode)
	}

	// Unconfigured returns 503.
	restoreEmpty := operation_setting.SetWeChatPayNativeConfigForTest(operation_setting.WeChatPayNativeConfig{})
	defer restoreEmpty()
	wUnconf := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/native", fix.user.Id, `{"amount":1}`, CreateEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusServiceUnavailable, wUnconf.Code)
}

func TestWeChatPayNativeNotifyVerificationDecryptionAndIdempotentCredit(t *testing.T) {
	fix, _ := setupWeChatNativeControllerTest(t, nil)

	tradeNo, err := newWeChatNativeTradeNo()
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId:        fix.user.Id,
		Amount:        1,
		Money:         1.0,
		TradeNo:       tradeNo,
		PaymentMethod: PaymentMethodWeChatNative,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
		Status:        common.TopUpStatusPending,
		CreateTime:    time.Now().Unix(),
	}).Error)

	baseTx := func() map[string]any {
		return map[string]any{
			"appid":          fix.cfg.AppID,
			"mchid":          fix.cfg.MchID,
			"out_trade_no":   tradeNo,
			"transaction_id": "420000240000123456",
			"trade_type":     "NATIVE",
			"trade_state":    "SUCCESS",
			"amount": map[string]any{
				"total":    100,
				"currency": "CNY",
			},
		}
	}

	postNotify := func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		WeChatPayNativeNotify(c)
		return w
	}

	now := time.Now().Unix()

	// 1. Wrong serial -> 401
	w := postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", baseTx(), now, "PUB_KEY_ID_WRONG", nil, nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 2. Tampered signature -> 401
	w = postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", baseTx(), now, "", nil, func(s string) string {
		return base64.StdEncoding.EncodeToString([]byte("tampered"))
	}))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 3. Expired timestamp -> 401
	w = postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", baseTx(), now-301, "", nil, nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 4. Tampered AES-GCM ciphertext -> 400
	w = postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", baseTx(), now, "", func(raw []byte) []byte {
		var env map[string]any
		require.NoError(t, json.Unmarshal(raw, &env))
		res := env["resource"].(map[string]any)
		ctBytes, decErr := base64.StdEncoding.DecodeString(res["ciphertext"].(string))
		require.NoError(t, decErr)
		ctBytes[0] ^= 0xFF
		res["ciphertext"] = base64.StdEncoding.EncodeToString(ctBytes)
		out, encErr := json.Marshal(env)
		require.NoError(t, encErr)
		return out
	}, nil))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 5. Amount off by 1 cent (99 and 101) -> 400
	for _, badCents := range []int64{99, 101} {
		tx := baseTx()
		tx["amount"].(map[string]any)["total"] = badCents
		w = postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", tx, now, "", nil, nil))
		require.Equal(t, http.StatusBadRequest, w.Code)
	}

	// 6. Wrong currency / appid / mchid -> 400
	txUSD := baseTx()
	txUSD["amount"].(map[string]any)["currency"] = "USD"
	require.Equal(t, http.StatusBadRequest, postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", txUSD, now, "", nil, nil)).Code)

	txApp := baseTx()
	txApp["appid"] = "wx_other_app"
	require.Equal(t, http.StatusBadRequest, postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", txApp, now, "", nil, nil)).Code)

	// 7. Non-TRANSACTION.SUCCESS event with valid signature -> 200 SUCCESS without crediting
	wRefund := postNotify(fix.buildSignedNotifyRequest(t, "REFUND.SUCCESS", baseTx(), now, "", nil, nil))
	require.Equal(t, http.StatusOK, wRefund.Code)
	require.Contains(t, wRefund.Body.String(), `"code":"SUCCESS"`)
	qBefore, err := model.GetUserQuotaForMarket(fix.user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Zero(t, qBefore)

	// Flip mode to off before callback arrives — in-flight order must still settle.
	cfgOff := fix.cfg
	cfgOff.Mode = operation_setting.WeChatPayNativeModeOff
	operation_setting.SetWeChatPayNativeConfigForTest(cfgOff)

	// 8. Valid callback credits strictly once; replay is idempotent.
	for i := 0; i < 3; i++ {
		wOK := postNotify(fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", baseTx(), now, "", nil, nil))
		require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
		require.Contains(t, wOK.Body.String(), `"code":"SUCCESS"`)
	}

	entQuota, err := model.GetUserQuotaForMarket(fix.user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	require.Equal(t, int(common.QuotaPerUnit), entQuota)
	require.EqualValues(t, 1, fix.receiptCalls.Load())

	// Domestic and Global wallets must remain untouched.
	for _, m := range []string{model.WalletMarketDomestic, model.WalletMarketGlobal} {
		otherQ, qErr := model.GetUserQuotaForMarket(fix.user.Id, m, true)
		require.NoError(t, qErr)
		require.Zero(t, otherQ, m)
	}
}

func TestReconcileEnterpriseWeChatNativeStatesAndConcurrentNotifyRace(t *testing.T) {
	var stateMu sync.Mutex
	orderState := map[string]string{}
	orderCents := map[string]int64{}
	orderAppOverride := map[string]string{}
	orderTradeOverride := map[string]string{}
	var queryHits atomic.Int32

	fix, _ := setupWeChatNativeControllerTest(t, func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		queryHits.Add(1)
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"), "/")
		tradeNo := parts[0]
		stateMu.Lock()
		st := orderState[tradeNo]
		cents := orderCents[tradeNo]
		appID := orderAppOverride[tradeNo]
		respTradeNo := orderTradeOverride[tradeNo]
		stateMu.Unlock()
		if appID == "" {
			appID = fix.cfg.AppID
		}
		if respTradeNo == "" {
			respTradeNo = tradeNo
		}
		resp := map[string]any{
			"appid":          appID,
			"mchid":          fix.cfg.MchID,
			"out_trade_no":   respTradeNo,
			"transaction_id": "420000999" + tradeNo[len(tradeNo)-6:],
			"trade_type":     "NATIVE",
			"trade_state":    st,
			"amount": map[string]any{
				"total":    cents,
				"currency": "CNY",
			},
		}
		raw, _ := json.Marshal(resp)
		fix.writeSignedWeChatResponse(t, w, http.StatusOK, raw)
	})

	makePendingOrder := func(amount int64) string {
		tn, err := newWeChatNativeTradeNo()
		require.NoError(t, err)
		require.NoError(t, model.DB.Create(&model.TopUp{
			UserId:        fix.user.Id,
			Amount:        amount,
			Money:         float64(amount),
			TradeNo:       tn,
			PaymentMethod: PaymentMethodWeChatNative,
			ProductType:   model.TopUpProductTypeEnterpriseCredit,
			Status:        common.TopUpStatusPending,
			CreateTime:    time.Now().Unix(),
		}).Error)
		return tn
	}

	// Ownership & market guards
	tnGuard := makePendingOrder(5)
	require.Equal(t, http.StatusNotFound, callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.otherUser.Id, fmt.Sprintf(`{"trade_no":%q}`, tnGuard), ReconcileEnterpriseWeChatNativeTopUp).Code)
	require.Equal(t, http.StatusForbidden, callWeChatController(t, http.MethodPost, "beefapi.com", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnGuard), ReconcileEnterpriseWeChatNativeTopUp).Code)

	// NOTPAY stays pending with retry_after=20
	stateMu.Lock()
	orderState[tnGuard] = "NOTPAY"
	orderCents[tnGuard] = 500
	stateMu.Unlock()
	wNotPay := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnGuard), ReconcileEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wNotPay.Code)
	require.Contains(t, wNotPay.Body.String(), `"status":"pending"`)
	require.Contains(t, wNotPay.Body.String(), `"retry_after":20`)
	require.Contains(t, wNotPay.Body.String(), `"trade_state":"NOTPAY"`)

	// CLOSED with mismatched appid/out_trade_no must be rejected and NEVER mark order expired
	stateMu.Lock()
	orderState[tnGuard] = "CLOSED"
	orderAppOverride[tnGuard] = "wx_wrong_app"
	stateMu.Unlock()
	wWrongIdentity := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnGuard), ReconcileEnterpriseWeChatNativeTopUp)
	require.Contains(t, wWrongIdentity.Body.String(), `"success":false`)
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(tnGuard).Status)

	stateMu.Lock()
	orderAppOverride[tnGuard] = ""
	orderTradeOverride[tnGuard] = "WXTotherorder00000000000"
	stateMu.Unlock()
	wWrongOrder := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnGuard), ReconcileEnterpriseWeChatNativeTopUp)
	require.Contains(t, wWrongOrder.Body.String(), `"success":false`)
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(tnGuard).Status)

	// Valid CLOSED transitions pending -> expired
	stateMu.Lock()
	orderTradeOverride[tnGuard] = ""
	stateMu.Unlock()
	wClosed := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnGuard), ReconcileEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wClosed.Code)
	require.Contains(t, wClosed.Body.String(), `"status":"expired"`)
	require.Equal(t, common.TopUpStatusExpired, model.GetTopUpByTradeNo(tnGuard).Status)

	// PAYERROR keeps local order pending (retry_after=20) and later SUCCESS credits normally.
	tnPayErr := makePendingOrder(2)
	stateMu.Lock()
	orderState[tnPayErr] = "PAYERROR"
	orderCents[tnPayErr] = 200
	stateMu.Unlock()
	wPayErr := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnPayErr), ReconcileEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wPayErr.Code)
	require.Contains(t, wPayErr.Body.String(), `"status":"pending"`)
	require.Contains(t, wPayErr.Body.String(), `"trade_state":"PAYERROR"`)
	require.Contains(t, wPayErr.Body.String(), `"retry_after":20`)
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(tnPayErr).Status)

	stateMu.Lock()
	orderState[tnPayErr] = "SUCCESS"
	stateMu.Unlock()
	wPayErrRecovered := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnPayErr), ReconcileEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wPayErrRecovered.Code)
	require.Contains(t, wPayErrRecovered.Body.String(), `"status":"success"`)
	require.Contains(t, wPayErrRecovered.Body.String(), `"credited":true`)
	require.Equal(t, common.TopUpStatusSuccess, model.GetTopUpByTradeNo(tnPayErr).Status)

	// Amount mismatch (off by 1 cent) during reconcile rejects without crediting
	tnMismatch := makePendingOrder(10)
	stateMu.Lock()
	orderState[tnMismatch] = "SUCCESS"
	orderCents[tnMismatch] = 999 // 1 cent short
	stateMu.Unlock()
	wMismatch := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnMismatch), ReconcileEnterpriseWeChatNativeTopUp)
	require.Contains(t, wMismatch.Body.String(), `"success":false`)
	require.Equal(t, common.TopUpStatusPending, model.GetTopUpByTradeNo(tnMismatch).Status)

	// Concurrent Notify + Reconcile on the same order after rollout is turned OFF:
	// must credit strictly ONCE!
	cfgOff := fix.cfg
	cfgOff.Mode = operation_setting.WeChatPayNativeModeOff
	cfgOff.AllowlistUserIDs = []int{}
	operation_setting.SetWeChatPayNativeConfigForTest(cfgOff)

	tnRace := makePendingOrder(3)
	stateMu.Lock()
	orderState[tnRace] = "SUCCESS"
	orderCents[tnRace] = 300
	stateMu.Unlock()

	now := time.Now().Unix()
	txPayload := map[string]any{
		"appid":          fix.cfg.AppID,
		"mchid":          fix.cfg.MchID,
		"out_trade_no":   tnRace,
		"transaction_id": "420000RACE000001",
		"trade_type":     "NATIVE",
		"trade_state":    "SUCCESS",
		"amount": map[string]any{
			"total":    300,
			"currency": "CNY",
		},
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			req := fix.buildSignedNotifyRequest(t, "TRANSACTION.SUCCESS", txPayload, now, "", nil, nil)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = req
			WeChatPayNativeNotify(c)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		}()
		go func() {
			defer wg.Done()
			w := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnRace), ReconcileEnterpriseWeChatNativeTopUp)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"status":"success"`)
		}()
	}
	wg.Wait()

	finalQuota, err := model.GetUserQuotaForMarket(fix.user.Id, model.WalletMarketEnterprise, true)
	require.NoError(t, err)
	// 2 CNY (from PAYERROR recovery) + 3 CNY (from concurrent race) = 5 CNY total.
	require.Equal(t, int(5*common.QuotaPerUnit), finalQuota)
	require.Equal(t, common.TopUpStatusSuccess, model.GetTopUpByTradeNo(tnRace).Status)
	require.EqualValues(t, 2, fix.receiptCalls.Load())

	// Subsequent reconcile on already-settled order does NOT hit upstream WeChat again.
	beforeHits := queryHits.Load()
	wAlready := callWeChatController(t, http.MethodPost, "beeftv.app", "/api/payments/enterprise/wechat/reconcile", fix.user.Id, fmt.Sprintf(`{"trade_no":%q}`, tnRace), ReconcileEnterpriseWeChatNativeTopUp)
	require.Equal(t, http.StatusOK, wAlready.Code)
	require.Contains(t, wAlready.Body.String(), `"status":"success"`)
	require.Contains(t, wAlready.Body.String(), `"credited":false`)
	require.Equal(t, beforeHits, queryHits.Load())
}

func TestReconcileEnterpriseWeChatNativeEnforcesEpayReconcileRateLimit(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")

	_, _ = setupWeChatNativeControllerTest(t, func(fix *weChatNativeTestFixture, w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"), "/")
		tradeNo := parts[0]
		raw, _ := json.Marshal(map[string]any{
			"appid":        fix.cfg.AppID,
			"mchid":        fix.cfg.MchID,
			"out_trade_no": tradeNo,
			"trade_type":   "NATIVE",
			"trade_state":  "NOTPAY",
			"amount":       map[string]any{"total": 100, "currency": "CNY"},
		})
		fix.writeSignedWeChatResponse(t, w, http.StatusOK, raw)
	})

	// Use an isolated user ID so in-memory rate-limit state never collides with other tests.
	rlUser := &model.User{Id: 90123, Username: "wechat-rl-user", Password: "x", AffCode: "wechatrl90123", Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(rlUser).Error)

	tradeNo, err := newWeChatNativeTradeNo()
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId:        rlUser.Id,
		Amount:        1,
		Money:         1.0,
		TradeNo:       tradeNo,
		PaymentMethod: PaymentMethodWeChatNative,
		ProductType:   model.TopUpProductTypeEnterpriseCredit,
		Status:        common.TopUpStatusPending,
		CreateTime:    time.Now().Unix(),
	}).Error)

	engine := gin.New()
	engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	engine.POST("/api/payments/enterprise/wechat/reconcile", func(c *gin.Context) {
		c.Set("id", rlUser.Id)
		c.Next()
	}, middleware.EpayReconcileRateLimit(), ReconcileEnterpriseWeChatNativeTopUp)

	body := fmt.Sprintf(`{"trade_no":%q}`, tradeNo)

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "https://beeftv.app/api/payments/enterprise/wechat/reconcile", strings.NewReader(body))
	req1.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())
	require.Contains(t, w1.Body.String(), `"retry_after":20`)

	// Immediate second request inside the 20s window is rejected with HTTP 429.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "https://beeftv.app/api/payments/enterprise/wechat/reconcile", strings.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusTooManyRequests, w2.Code, w2.Body.String())
}
