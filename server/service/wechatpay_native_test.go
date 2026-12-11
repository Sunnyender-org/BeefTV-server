package service

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

type weChatTestKeyPair struct {
	merchantPriv *rsa.PrivateKey
	wxPriv       *rsa.PrivateKey
	cfg          operation_setting.WeChatPayNativeConfig
}

func newWeChatTestKeyPair(t *testing.T) weChatTestKeyPair {
	t.Helper()
	merchantPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	wxPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cfg := operation_setting.WeChatPayNativeConfig{
		MchID:            "1600000001",
		AppID:            "wx1234567890abcdef",
		MerchantSerialNo: "SERIAL1234567890ABCDEF",
		PrivateKey:       merchantPriv,
		APIV3Key:         []byte("0123456789abcdef0123456789abcdef"),
		PublicKey:        &wxPriv.PublicKey,
		PublicKeyID:      "PUB_KEY_ID_01160000000120261202000001",
		NotifyURL:        "https://beeftv.cn/api/payments/wechat/notify",
		Mode:             operation_setting.WeChatPayNativeModeCanary,
		AllowlistUserIDs: []int{1},
		MinTopUp:         1,
	}
	return weChatTestKeyPair{merchantPriv: merchantPriv, wxPriv: wxPriv, cfg: cfg}
}

var weChatAuthHeaderPattern = regexp.MustCompile(`^WECHATPAY2-SHA256-RSA2048 mchid="([^"]+)",nonce_str="([^"]+)",signature="([^"]+)",timestamp="([^"]+)",serial_no="([^"]+)"$`)

func verifyIncomingWeChatRequestAuth(t *testing.T, r *http.Request, body []byte, merchantPub *rsa.PublicKey, wantMchID, wantSerial string) {
	t.Helper()
	matches := weChatAuthHeaderPattern.FindStringSubmatch(r.Header.Get("Authorization"))
	require.Len(t, matches, 6, "unexpected Authorization header: %s", r.Header.Get("Authorization"))
	require.Equal(t, wantMchID, matches[1])
	nonce := matches[2]
	sigB64 := matches[3]
	timestamp := matches[4]
	require.Equal(t, wantSerial, matches[5])

	msg := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n", r.Method, r.URL.RequestURI(), timestamp, nonce, string(body))
	digest := sha256.Sum256([]byte(msg))
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	require.NoError(t, err)
	require.NoError(t, rsa.VerifyPKCS1v15(merchantPub, crypto.SHA256, digest[:], sig))
}

func signWeChatResponseHeaders(t *testing.T, wxPriv *rsa.PrivateKey, serial string, ts int64, nonce string, body []byte) http.Header {
	t.Helper()
	tsStr := strconv.FormatInt(ts, 10)
	msg := fmt.Sprintf("%s\n%s\n%s\n", tsStr, nonce, string(body))
	digest := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, wxPriv, crypto.SHA256, digest[:])
	require.NoError(t, err)
	h := make(http.Header)
	h.Set("Wechatpay-Serial", serial)
	h.Set("Wechatpay-Timestamp", tsStr)
	h.Set("Wechatpay-Nonce", nonce)
	h.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(sig))
	return h
}

func encryptWeChatAESGCM(t *testing.T, key []byte, aad, nonce string, plaintext []byte) WeChatPayCallbackResource {
	t.Helper()
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	ct := gcm.Seal(nil, []byte(nonce), plaintext, []byte(aad))
	return WeChatPayCallbackResource{
		OriginalType:   "transaction",
		Algorithm:      "AEAD_AES_256_GCM",
		Ciphertext:     base64.StdEncoding.EncodeToString(ct),
		AssociatedData: aad,
		Nonce:          nonce,
	}
}

func TestWeChatPayNativeClientCreateQueryCloseWithRealRSA2048(t *testing.T) {
	kp := newWeChatTestKeyPair(t)
	fixedNow := time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC)
	tradeNo := "WXTAbCdEf0123456789tpf1q0"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		verifyIncomingWeChatRequestAuth(t, r, body, &kp.merchantPriv.PublicKey, kp.cfg.MchID, kp.cfg.MerchantSerialNo)

		var respBody []byte
		statusCode := http.StatusOK
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
			var reqPayload map[string]any
			require.NoError(t, json.Unmarshal(body, &reqPayload))
			require.Equal(t, kp.cfg.AppID, reqPayload["appid"])
			require.Equal(t, kp.cfg.MchID, reqPayload["mchid"])
			require.Equal(t, tradeNo, reqPayload["out_trade_no"])
			require.Equal(t, "https://beeftv.cn/api/payments/wechat/notify", reqPayload["notify_url"])
			require.Equal(t, "2026-12-02T14:33:00+08:00", reqPayload["time_expire"])
			amt := reqPayload["amount"].(map[string]any)
			require.EqualValues(t, 100, amt["total"])
			require.Equal(t, "CNY", amt["currency"])
			respBody = []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=testcode123"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v3/pay/transactions/out-trade-no/"+tradeNo:
			require.Equal(t, kp.cfg.MchID, r.URL.Query().Get("mchid"))
			respBody = []byte(fmt.Sprintf(`{"appid":%q,"mchid":%q,"out_trade_no":%q,"transaction_id":"4200002400001","trade_type":"NATIVE","trade_state":"SUCCESS","amount":{"total":100,"currency":"CNY"}}`, kp.cfg.AppID, kp.cfg.MchID, tradeNo))
		case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/out-trade-no/"+tradeNo+"/close":
			var closePayload map[string]string
			require.NoError(t, json.Unmarshal(body, &closePayload))
			require.Equal(t, kp.cfg.MchID, closePayload["mchid"])
			statusCode = http.StatusNoContent
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
		}

		headers := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix(), "respnonce123", respBody)
		for k, vals := range headers {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(statusCode)
		if len(respBody) > 0 {
			_, _ = w.Write(respBody)
		}
	}))
	defer server.Close()

	client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, server.URL)
	require.NoError(t, err)
	client.now = func() time.Time { return fixedNow }

	orderResp, err := client.CreateNativeOrder(context.Background(), WeChatNativeOrderRequest{
		OutTradeNo:  tradeNo,
		Description: "BeefTV 创作额度充值",
		TotalCents:  100,
	})
	require.NoError(t, err)
	require.Equal(t, "weixin://wxpay/bizpayurl?pr=testcode123", orderResp.CodeURL)
	require.Equal(t, "2026-12-02T14:33:00+08:00", orderResp.ExpiresAt.Format(time.RFC3339))

	tx, err := client.QueryOrderByOutTradeNo(context.Background(), tradeNo)
	require.NoError(t, err)
	require.Equal(t, "SUCCESS", tx.TradeState)
	require.EqualValues(t, 100, tx.Amount.Total)
	require.Equal(t, "CNY", tx.Amount.Currency)
	require.Equal(t, "4200002400001", tx.TransactionID)

	require.NoError(t, client.CloseOrder(context.Background(), tradeNo))
}

func TestWeChatPayNativeClientRejectsBadCodeURLRedirectsPathInjectionAndBadResponseSig(t *testing.T) {
	kp := newWeChatTestKeyPair(t)
	fixedNow := time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC)

	t.Run("rejects non-weixin code_url", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			body := []byte(`{"code_url":"https://evil.example/pay"}`)
			headers := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix(), "nonce_bad_url", body)
			for k, v := range headers {
				w.Header()[k] = v
			}
			_, _ = w.Write(body)
		}))
		defer srv.Close()
		client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, srv.URL)
		require.NoError(t, err)
		client.now = func() time.Time { return fixedNow }
		_, err = client.CreateNativeOrder(context.Background(), WeChatNativeOrderRequest{
			OutTradeNo: "WXTAbCdEf0123456789tpf1q0",
			TotalCents: 100,
		})
		require.ErrorContains(t, err, "invalid wechat native code_url")
	})

	t.Run("rejects missing Wechatpay-Signature on 200 and 204 responses", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v3/pay/transactions/native" {
				_, _ = w.Write([]byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=unsigned"}`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, srv.URL)
		require.NoError(t, err)
		client.now = func() time.Time { return fixedNow }

		_, err = client.CreateNativeOrder(context.Background(), WeChatNativeOrderRequest{
			OutTradeNo: "WXTAbCdEf0123456789tpf1q0",
			TotalCents: 100,
		})
		require.ErrorContains(t, err, "missing required wechatpay signature headers")

		err = client.CloseOrder(context.Background(), "WXTAbCdEf0123456789tpf1q0")
		require.ErrorContains(t, err, "missing required wechatpay signature headers")
	})

	t.Run("rejects duplicate Wechatpay-Signature header with empty first value", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			body := []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=dupheader"}`)
			headers := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix(), "nonce_dup", body)
			for k, v := range headers {
				if k == "Wechatpay-Signature" {
					w.Header().Add(k, "")
					w.Header().Add(k, v[0])
					continue
				}
				w.Header()[k] = v
			}
			_, _ = w.Write(body)
		}))
		defer srv.Close()
		client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, srv.URL)
		require.NoError(t, err)
		client.now = func() time.Time { return fixedNow }

		_, err = client.CreateNativeOrder(context.Background(), WeChatNativeOrderRequest{
			OutTradeNo: "WXTAbCdEf0123456789tpf1q0",
			TotalCents: 100,
		})
		require.ErrorContains(t, err, "missing required wechatpay signature headers")
	})

	t.Run("rejects tampered response signature", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			body := []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=ok"}`)
			headers := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix(), "nonce1", []byte(`{"code_url":"weixin://wxpay/bizpayurl?pr=other"}`))
			for k, v := range headers {
				w.Header()[k] = v
			}
			_, _ = w.Write(body)
		}))
		defer srv.Close()
		client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, srv.URL)
		require.NoError(t, err)
		client.now = func() time.Time { return fixedNow }
		_, err = client.CreateNativeOrder(context.Background(), WeChatNativeOrderRequest{
			OutTradeNo: "WXTAbCdEf0123456789tpf1q0",
			TotalCents: 100,
		})
		require.ErrorContains(t, err, "signature verification failed")
	})

	t.Run("does not follow HTTP redirects", func(t *testing.T) {
		redirectTargetHit := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			redirectTargetHit = true
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer srv.Close()

		client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, srv.URL)
		require.NoError(t, err)
		_, err = client.QueryOrderByOutTradeNo(context.Background(), "WXTAbCdEf0123456789tpf1q0")
		require.Error(t, err)
		require.False(t, redirectTargetHit, "client must never follow redirects")
	})

	t.Run("blocks path injection before making HTTP call", func(t *testing.T) {
		httpCalled := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httpCalled = true
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		client, err := NewWeChatPayNativeClientWithBaseURL(kp.cfg, srv.URL)
		require.NoError(t, err)
		for _, badTradeNo := range []string{"../other", "WXT1234567890/../../x", "WXT1234567890?mchid=evil", "ZPT12345678901234"} {
			_, err = client.QueryOrderByOutTradeNo(context.Background(), badTradeNo)
			require.Error(t, err)
			err = client.CloseOrder(context.Background(), badTradeNo)
			require.Error(t, err)
		}
		require.False(t, httpCalled)
	})
}

func TestWeChatPayNativeClientVerifySignatureAndDecryptAESGCM(t *testing.T) {
	kp := newWeChatTestKeyPair(t)
	fixedNow := time.Date(2026, 12, 2, 6, 30, 0, 0, time.UTC)
	client, err := NewWeChatPayNativeClient(kp.cfg)
	require.NoError(t, err)
	client.now = func() time.Time { return fixedNow }

	body := []byte(`{"id":"evt_1","event_type":"TRANSACTION.SUCCESS"}`)
	validHeaders := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix(), "nonce_ok", body)
	require.NoError(t, client.VerifySignature(validHeaders, body))

	// Wrong serial rejected
	wrongSerial := signWeChatResponseHeaders(t, kp.wxPriv, "PUB_KEY_ID_UNKNOWN", fixedNow.Unix(), "nonce_ok", body)
	require.ErrorContains(t, client.VerifySignature(wrongSerial, body), "serial")

	// Expired timestamp (> 300s past and > 300s future) rejected
	oldHeaders := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix()-301, "nonce_old", body)
	require.ErrorContains(t, client.VerifySignature(oldHeaders, body), "replay window")
	futureHeaders := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix()+301, "nonce_future", body)
	require.ErrorContains(t, client.VerifySignature(futureHeaders, body), "replay window")

	// Exact boundary (300s) accepted
	edgeHeaders := signWeChatResponseHeaders(t, kp.wxPriv, kp.cfg.PublicKeyID, fixedNow.Unix()-300, "nonce_edge", body)
	require.NoError(t, client.VerifySignature(edgeHeaders, body))

	// Tampered body rejected
	require.ErrorContains(t, client.VerifySignature(validHeaders, []byte(`{"id":"evt_2","event_type":"TRANSACTION.SUCCESS"}`)), "verification failed")

	// Duplicate Wechatpay-* headers with empty first value must be rejected.
	for _, key := range []string{"Wechatpay-Serial", "Wechatpay-Timestamp", "Wechatpay-Nonce", "Wechatpay-Signature"} {
		dup := validHeaders.Clone()
		originalVal := dup.Get(key)
		dup.Del(key)
		dup.Add(key, "")
		dup.Add(key, originalVal)
		require.ErrorContains(t, client.VerifySignature(dup, body), "missing required wechatpay signature headers", key)
	}

	// AES-256-GCM decryption round-trip & tamper rejection
	plain := []byte(`{"appid":"wx1234567890abcdef","mchid":"1600000001","out_trade_no":"WXTAbCdEf0123456789tpf1q0","transaction_id":"4200001","trade_state":"SUCCESS","amount":{"total":100,"currency":"CNY"}}`)
	resource := encryptWeChatAESGCM(t, kp.cfg.APIV3Key, "transaction", "123456789012", plain)

	tx, err := client.DecryptTransactionResource(resource)
	require.NoError(t, err)
	require.Equal(t, "WXTAbCdEf0123456789tpf1q0", tx.OutTradeNo)
	require.EqualValues(t, 100, tx.Amount.Total)

	// Wrong algorithm
	badAlgo := resource
	badAlgo.Algorithm = "AEAD_AES_128_GCM"
	_, err = client.DecryptResource(badAlgo)
	require.Error(t, err)

	// Wrong nonce length
	badNonce := resource
	badNonce.Nonce = "short"
	_, err = client.DecryptResource(badNonce)
	require.Error(t, err)

	// Wrong AAD
	badAAD := resource
	badAAD.AssociatedData = "other"
	_, err = client.DecryptResource(badAAD)
	require.Error(t, err)

	// Tampered ciphertext
	rawCT, err := base64.StdEncoding.DecodeString(resource.Ciphertext)
	require.NoError(t, err)
	rawCT[0] ^= 0xFF
	badCT := resource
	badCT.Ciphertext = base64.StdEncoding.EncodeToString(rawCT)
	_, err = client.DecryptResource(badCT)
	require.Error(t, err)
}
