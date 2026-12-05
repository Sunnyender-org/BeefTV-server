package service

import (
	"context"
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
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func testAlipayClientAndKeys(t *testing.T) (*AlipayDirectClient, *rsa.PrivateKey, *rsa.PrivateKey) {
	t.Helper()
	appKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	alipayKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	cfg := operation_setting.AlipayDirectConfig{
		AppID:      "2021007129684094",
		PrivateKey: appKey,
		PublicKey:  &alipayKey.PublicKey,
		NotifyURL:  "https://beeftv.cn/api/payments/alipay/notify",
		ReturnURL:  "https://beeftv.cn/api/payments/alipay/return",
		Mode:       operation_setting.AlipayDirectModeCanary,
	}
	client, err := NewAlipayDirectClient(cfg)
	require.NoError(t, err)
	return client, appKey, alipayKey
}

func signAlipayTestRaw(t *testing.T, priv *rsa.PrivateKey, payload []byte) string {
	t.Helper()
	digest := sha256.Sum256(payload)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

func signAlipayTestCallback(t *testing.T, priv *rsa.PrivateKey, params map[string]string) url.Values {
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
	vals.Set("sign", signAlipayTestRaw(t, priv, []byte(b.String())))
	return vals
}

func TestAlipayBuildPagePayFormSignsCorrectly(t *testing.T) {
	client, appKey, _ := testAlipayClientAndKeys(t)
	fixedNow := time.Date(2026, 12, 4, 21, 0, 0, 0, alipayBeijingZone)
	client.now = func() time.Time { return fixedNow }

	form, err := client.BuildPagePayForm(AlipayPagePayRequest{
		OutTradeNo: "ALT1234567890abcd",
		Subject:    "BeefTV 创作额度充值",
		TotalCents: 100,
	})
	require.NoError(t, err)
	require.Equal(t, "https://openapi.alipay.com/gateway.do?charset=utf-8", form.ActionURL)
	require.NotContains(t, form.Fields, "charset", "charset must live only in ActionURL query to avoid duplicate params")
	require.Equal(t, "2021007129684094", form.Fields["app_id"])
	require.Equal(t, "alipay.trade.page.pay", form.Fields["method"])
	require.Equal(t, "RSA2", form.Fields["sign_type"])
	require.Equal(t, "2026-12-04 21:00:00", form.Fields["timestamp"])
	require.Equal(t, "https://beeftv.cn/api/payments/alipay/notify", form.Fields["notify_url"])
	require.Equal(t, "https://beeftv.cn/api/payments/alipay/return", form.Fields["return_url"])

	var biz map[string]string
	require.NoError(t, json.Unmarshal([]byte(form.Fields["biz_content"]), &biz))
	require.Equal(t, "ALT1234567890abcd", biz["out_trade_no"])
	require.Equal(t, "FAST_INSTANT_TRADE_PAY", biz["product_code"])
	require.Equal(t, "1.00", biz["total_amount"])
	require.Equal(t, "BeefTV 创作额度充值", biz["subject"])
	require.Equal(t, "2026-12-04 21:30:00", biz["time_expire"])

	// Verify outgoing merchant RSA2 signature by merging query charset + form fields
	merged := make(map[string]string, len(form.Fields)+1)
	merged["charset"] = "utf-8"
	for k, v := range form.Fields {
		if k == "sign" {
			continue
		}
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var canonical strings.Builder
	for i, k := range keys {
		if i > 0 {
			canonical.WriteByte('&')
		}
		canonical.WriteString(k)
		canonical.WriteByte('=')
		canonical.WriteString(merged[k])
	}
	sigBytes, err := base64.StdEncoding.DecodeString(form.Fields["sign"])
	require.NoError(t, err)
	digest := sha256.Sum256([]byte(canonical.String()))
	require.NoError(t, rsa.VerifyPKCS1v15(&appKey.PublicKey, crypto.SHA256, digest[:], sigBytes))
}

func TestAlipayQueryOrderVerifiesSyncResponseSignatureAndHandlesNotExist(t *testing.T) {
	_, appKey, alipayKey := testAlipayClientAndKeys(t)
	cfg := operation_setting.AlipayDirectConfig{
		AppID:      "2021007129684094",
		PrivateKey: appKey,
		PublicKey:  &alipayKey.PublicKey,
		NotifyURL:  "https://beeftv.cn/api/payments/alipay/notify",
		ReturnURL:  "https://beeftv.cn/api/payments/alipay/return",
		Mode:       operation_setting.AlipayDirectModeOn,
	}

	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "utf-8", r.URL.Query().Get("charset"))
		require.NoError(t, r.ParseForm())
		require.Equal(t, "alipay.trade.query", r.PostForm.Get("method"))

		// Verify merchant request signature (including charset from query)
		merged := url.Values{}
		merged.Set("charset", r.URL.Query().Get("charset"))
		for k, vs := range r.PostForm {
			merged[k] = vs
		}
		keys := make([]string, 0, len(merged))
		for k := range merged {
			if k == "sign" {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var canonical strings.Builder
		for i, k := range keys {
			if i > 0 {
				canonical.WriteByte('&')
			}
			canonical.WriteString(k)
			canonical.WriteByte('=')
			canonical.WriteString(merged.Get(k))
		}
		sigBytes, err := base64.StdEncoding.DecodeString(merged.Get("sign"))
		require.NoError(t, err)
		digest := sha256.Sum256([]byte(canonical.String()))
		require.NoError(t, rsa.VerifyPKCS1v15(&appKey.PublicKey, crypto.SHA256, digest[:], sigBytes))

		var node string
		var sign string
		switch mode {
		case "paid":
			// Include nested object + brace inside string + slash to stress JSON scanner
			node = `{"code":"10000","msg":"Success","out_trade_no":"ALT1234567890abcd","trade_no":"20261204220014000001","trade_status":"TRADE_SUCCESS","total_amount":"1.00","seller_id":"2088123456789012","memo":"a/{b}\""}`
			sign = signAlipayTestRaw(t, alipayKey, []byte(node))
		case "slash_escaped":
			// Alipay signs unescaped "/" while wire JSON may carry "\/"
			plainNode := `{"code":"10000","msg":"Success","out_trade_no":"ALT1234567890abcd","trade_no":"20261204220014000002","trade_status":"TRADE_SUCCESS","total_amount":"1.00","receipt_url":"https://alipay.example/r"}`
			node = strings.ReplaceAll(plainNode, "/", `\/`)
			sign = signAlipayTestRaw(t, alipayKey, []byte(plainNode))
		case "dup_empty_sign":
			node = `{"code":"10000","msg":"Success","out_trade_no":"ALT1234567890abcd","trade_no":"20261204220014000004","trade_status":"TRADE_SUCCESS","total_amount":"1.00"}`
			sign = signAlipayTestRaw(t, alipayKey, []byte(node))
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"alipay_trade_query_response":%s,"sign":"","sign":%q}`, node, sign)
			return
		case "not_exist":
			node = `{"code":"40004","msg":"Business Failed","sub_code":"ACQ.TRADE_NOT_EXIST","sub_msg":"交易不存在"}`
			sign = signAlipayTestRaw(t, alipayKey, []byte(node))
		case "bad_sig":
			node = `{"code":"10000","msg":"Success","out_trade_no":"ALT1234567890abcd","trade_no":"20261204220014000003","trade_status":"TRADE_SUCCESS","total_amount":"1.00"}`
			sign = signAlipayTestRaw(t, appKey, []byte(node)) // wrong signing key!
		case "error_response":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error_response":{"code":"40002","msg":"Invalid Arguments","sub_code":"isv.invalid-app-id","sub_msg":"无效的AppID参数"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"alipay_trade_query_response":%s,"sign":%q}`, node, sign)
	}))
	defer srv.Close()

	client, err := NewAlipayDirectClientWithGatewayURL(cfg, srv.URL)
	require.NoError(t, err)

	mode = "paid"
	res, err := client.QueryOrder(context.Background(), "ALT1234567890abcd")
	require.NoError(t, err)
	require.False(t, res.NotExist)
	require.Equal(t, "TRADE_SUCCESS", res.TradeStatus)
	require.Equal(t, "1.00", res.TotalAmount)

	mode = "slash_escaped"
	res, err = client.QueryOrder(context.Background(), "ALT1234567890abcd")
	require.NoError(t, err)
	require.Equal(t, "TRADE_SUCCESS", res.TradeStatus)

	mode = "not_exist"
	res, err = client.QueryOrder(context.Background(), "ALT1234567890abcd")
	require.NoError(t, err)
	require.True(t, res.NotExist)

	mode = "bad_sig"
	_, err = client.QueryOrder(context.Background(), "ALT1234567890abcd")
	require.Error(t, err)
	require.Contains(t, err.Error(), "signature verification failed")

	mode = "dup_empty_sign"
	_, err = client.QueryOrder(context.Background(), "ALT1234567890abcd")
	require.Error(t, err)
	require.Contains(t, err.Error(), "duplicate sign")

	mode = "error_response"
	_, err = client.QueryOrder(context.Background(), "ALT1234567890abcd")
	var apiErr *AlipayAPIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "isv.invalid-app-id", apiErr.SubCode)
}

func TestAlipayVerifyCallbackParams(t *testing.T) {
	client, _, alipayKey := testAlipayClientAndKeys(t)

	vals := signAlipayTestCallback(t, alipayKey, map[string]string{
		"app_id":       "2021007129684094",
		"out_trade_no": "ALT1234567890abcd",
		"trade_no":     "20261204220014000001",
		"trade_status": "TRADE_SUCCESS",
		"total_amount": "1.00",
		"empty_field":  "",
	})
	require.NoError(t, client.VerifyCallbackParams(vals))

	// Tampered amount must fail
	tampered := url.Values{}
	for k, vs := range vals {
		tampered[k] = append([]string(nil), vs...)
	}
	tampered.Set("total_amount", "100.00")
	require.Error(t, client.VerifyCallbackParams(tampered))

	// Duplicate parameter must fail (parameter pollution guard)
	dup := url.Values{}
	for k, vs := range vals {
		dup[k] = append([]string(nil), vs...)
	}
	dup.Add("total_amount", "100.00")
	require.Error(t, client.VerifyCallbackParams(dup))

	// Non-RSA2 sign_type must fail
	wrongType := url.Values{}
	for k, vs := range vals {
		wrongType[k] = append([]string(nil), vs...)
	}
	wrongType.Set("sign_type", "RSA")
	require.Error(t, client.VerifyCallbackParams(wrongType))
}

func TestAlipayDirectBuildPagePayFormCustomQRMode(t *testing.T) {
	client, merchantPriv, _ := testAlipayClientAndKeys(t)
	expires := time.Now().Add(20 * time.Minute)

	form, err := client.BuildPagePayForm(AlipayPagePayRequest{
		OutTradeNo:  "ALT1234567890ABCDEF",
		Subject:     "BeefTV 创作额度充值",
		TotalCents:  100,
		NotifyURL:   "https://beeftv.cn/api/payments/alipay/notify",
		ReturnURL:   "https://beeftv.cn/api/payments/alipay/return",
		TimeExpire:  expires,
		QRPayMode:   AlipayQRPayModeCustom,
		QRCodeWidth: 184,
	})
	require.NoError(t, err)
	require.Contains(t, form.Fields["biz_content"], `"qr_pay_mode":"4"`)
	require.Contains(t, form.Fields["biz_content"], `"qrcode_width":"184"`)

	// Verify RSA2 signature covers biz_content including qr_pay_mode & qrcode_width
	verifyParams := make(map[string]string, len(form.Fields)+1)
	for k, v := range form.Fields {
		verifyParams[k] = v
	}
	verifyParams["charset"] = "utf-8"
	keys := make([]string, 0, len(verifyParams))
	for k, v := range verifyParams {
		if k == "sign" || v == "" {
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
		b.WriteString(verifyParams[k])
	}
	sigBytes, err := base64.StdEncoding.DecodeString(form.Fields["sign"])
	require.NoError(t, err)
	digest := sha256.Sum256([]byte(b.String()))
	require.NoError(t, rsa.VerifyPKCS1v15(&merchantPriv.PublicKey, crypto.SHA256, digest[:], sigBytes))

	// Unsupported qr_pay_mode and out-of-range qrcode_width must fail closed
	_, err = client.BuildPagePayForm(AlipayPagePayRequest{
		OutTradeNo:  "ALT1234567890ABCDEF",
		TotalCents:  100,
		TimeExpire:  expires,
		QRPayMode:   "9",
		QRCodeWidth: 184,
	})
	require.Error(t, err)

	_, err = client.BuildPagePayForm(AlipayPagePayRequest{
		OutTradeNo:  "ALT1234567890ABCDEF",
		TotalCents:  100,
		TimeExpire:  expires,
		QRPayMode:   AlipayQRPayModeCustom,
		QRCodeWidth: 80,
	})
	require.Error(t, err)
}
