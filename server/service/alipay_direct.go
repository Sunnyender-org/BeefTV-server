package service

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

const (
	AlipayDefaultOrderExpiry = 3 * time.Minute

	alipayHTTPTimeout       = 10 * time.Second
	alipayMaxResponseBytes  = 1 << 20
	alipayCharsetUTF8       = "utf-8"
	alipaySignTypeRSA2      = "RSA2"
	alipayVersion           = "1.0"
	alipayFormatJSON        = "JSON"
	alipayProductCodePage   = "FAST_INSTANT_TRADE_PAY"
	alipayMethodPagePay     = "alipay.trade.page.pay"
	alipayMethodTradeQuery  = "alipay.trade.query"
	alipayMethodTradeClose  = "alipay.trade.close"
	alipayTimeLayout        = "2006-01-02 15:04:05"
	alipayResponseNodeQuery = "alipay_trade_query_response"
	alipayResponseNodeClose = "alipay_trade_close_response"

	// AlipayQRPayModeCustom requests Alipay's official iframe-embeddable QR
	// checkout view ("前置模式 - 订单码 - 自定义大小") for alipay.trade.page.pay.
	AlipayQRPayModeCustom = "4"
	alipayQRCodeWidthMin  = 120
	alipayQRCodeWidthMax  = 400
)

var alipayBeijingZone = time.FixedZone("CST", 8*3600)

// AlipayDirectClient is a zero-external-dependency Alipay Open Platform RSA2
// client supporting PC web checkout form signing (alipay.trade.page.pay),
// active order query with synchronous response verification (alipay.trade.query),
// and async notify / sync return RSA2 signature verification.
type AlipayDirectClient struct {
	cfg        operation_setting.AlipayDirectConfig
	gatewayURL string
	httpClient *http.Client
	now        func() time.Time
}

type AlipayPagePayRequest struct {
	OutTradeNo  string
	Subject     string
	TotalCents  int64
	NotifyURL   string
	ReturnURL   string
	TimeExpire  time.Time
	QRPayMode   string
	QRCodeWidth int
}

type AlipayPagePayForm struct {
	ActionURL string
	Fields    map[string]string
	ExpiresAt time.Time
}

type AlipayFundBill struct {
	FundChannel string `json:"fund_channel"`
	Amount      string `json:"amount"`
}

type AlipayTradeQueryResult struct {
	Code           string           `json:"code"`
	Msg            string           `json:"msg"`
	SubCode        string           `json:"sub_code"`
	SubMsg         string           `json:"sub_msg"`
	OutTradeNo     string           `json:"out_trade_no"`
	TradeNo        string           `json:"trade_no"`
	TradeStatus    string           `json:"trade_status"`
	TotalAmount    string           `json:"total_amount"`
	BuyerPayAmount string           `json:"buyer_pay_amount"`
	ReceiptAmount  string           `json:"receipt_amount"`
	RefundFee      string           `json:"refund_fee"`
	GmtRefund      string           `json:"gmt_refund"`
	SendPayDate    string           `json:"send_pay_date"`
	SellerID       string           `json:"seller_id"`
	BuyerOpenID    string           `json:"buyer_open_id"`
	BuyerUserID    string           `json:"buyer_user_id"`
	FundBillList   []AlipayFundBill `json:"fund_bill_list"`
	NotExist       bool             `json:"-"`
}

// PayerID returns the canonical Alipay buyer identifier, preferring
// buyer_open_id (OpenID mode) and falling back to buyer_user_id (legacy UID).
func (r *AlipayTradeQueryResult) PayerID() string {
	if r == nil {
		return ""
	}
	if v := strings.TrimSpace(r.BuyerOpenID); v != "" {
		return v
	}
	return strings.TrimSpace(r.BuyerUserID)
}

// PrimaryFundChannel returns the first non-empty funding channel reported by
// Alipay (e.g. ALIPAYACCOUNT, PCREDIT, DEBITCARD) for audit logging.
func (r *AlipayTradeQueryResult) PrimaryFundChannel() string {
	if r == nil {
		return ""
	}
	for _, bill := range r.FundBillList {
		if ch := strings.TrimSpace(bill.FundChannel); ch != "" {
			return ch
		}
	}
	return ""
}

// ExtractAlipayNotifyPayerID extracts the canonical Alipay buyer identifier
// from async notify form values, preferring buyer_open_id (OpenID mode) and
// falling back to buyer_id / buyer_user_id (legacy UID mode).
func ExtractAlipayNotifyPayerID(values url.Values) string {
	if v := strings.TrimSpace(values.Get("buyer_open_id")); v != "" {
		return v
	}
	if v := strings.TrimSpace(values.Get("buyer_id")); v != "" {
		return v
	}
	return strings.TrimSpace(values.Get("buyer_user_id"))
}

// ExtractAlipayNotifyFundChannel parses Alipay async notify's fund_bill_list
// JSON string (supporting both camelCase fundChannel and snake_case
// fund_channel) and returns the first non-empty funding channel.
func ExtractAlipayNotifyFundChannel(values url.Values) string {
	raw := strings.TrimSpace(values.Get("fund_bill_list"))
	if raw == "" {
		return ""
	}
	var bills []struct {
		FundChannelCamel string `json:"fundChannel"`
		FundChannelSnake string `json:"fund_channel"`
	}
	if err := common.Unmarshal([]byte(raw), &bills); err != nil {
		return ""
	}
	for _, b := range bills {
		if ch := strings.TrimSpace(b.FundChannelCamel); ch != "" {
			return ch
		}
		if ch := strings.TrimSpace(b.FundChannelSnake); ch != "" {
			return ch
		}
	}
	return ""
}

type AlipayTradeCloseResult struct {
	Code       string `json:"code"`
	Msg        string `json:"msg"`
	SubCode    string `json:"sub_code"`
	SubMsg     string `json:"sub_msg"`
	OutTradeNo string `json:"out_trade_no"`
	TradeNo    string `json:"trade_no"`
	Closed     bool   `json:"-"`
	NotExist   bool   `json:"-"`
}

type AlipayAPIError struct {
	StatusCode int
	Code       string
	Msg        string
	SubCode    string
	SubMsg     string
}

func (e *AlipayAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.SubCode != "" {
		return fmt.Sprintf("alipay api error (HTTP %d, code=%s, sub_code=%s): %s", e.StatusCode, e.Code, e.SubCode, e.SubMsg)
	}
	if e.Code != "" {
		return fmt.Sprintf("alipay api error (HTTP %d, code=%s): %s", e.StatusCode, e.Code, e.Msg)
	}
	return fmt.Sprintf("alipay api error (HTTP %d)", e.StatusCode)
}

func NewAlipayDirectClient(cfg operation_setting.AlipayDirectConfig) (*AlipayDirectClient, error) {
	return NewAlipayDirectClientWithGatewayURL(cfg, cfg.EffectiveGatewayURL())
}

func NewAlipayDirectClientWithGatewayURL(cfg operation_setting.AlipayDirectConfig, gatewayURL string) (*AlipayDirectClient, error) {
	if !cfg.Configured() {
		return nil, errors.New("alipay direct is not configured")
	}
	trimmed := strings.TrimSpace(gatewayURL)
	if trimmed == "" {
		trimmed = operation_setting.AlipayDefaultGatewayURL
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, errors.New("invalid alipay gateway URL")
	}
	return &AlipayDirectClient{
		cfg:        cfg,
		gatewayURL: trimmed,
		httpClient: &http.Client{
			Timeout: alipayHTTPTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}, nil
}

func (c *AlipayDirectClient) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *AlipayDirectClient) gatewayActionURLWithCharset() (string, error) {
	u, err := url.Parse(c.gatewayURL)
	if err != nil {
		return "", errors.New("invalid alipay gateway URL")
	}
	q := u.Query()
	q.Set("charset", alipayCharsetUTF8)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type alipayPagePayBizContent struct {
	OutTradeNo  string `json:"out_trade_no"`
	ProductCode string `json:"product_code"`
	TotalAmount string `json:"total_amount"`
	Subject     string `json:"subject"`
	TimeExpire  string `json:"time_expire"`
	QRPayMode   string `json:"qr_pay_mode,omitempty"`
	QRCodeWidth string `json:"qrcode_width,omitempty"`
}

// BuildPagePayForm constructs a signed POST form payload for Alipay PC web
// checkout (alipay.trade.page.pay). charset=utf-8 is placed in ActionURL's
// query string so the Alipay gateway decodes the UTF-8 POST body correctly
// without duplicating charset across query and form fields.
func (c *AlipayDirectClient) BuildPagePayForm(req AlipayPagePayRequest) (*AlipayPagePayForm, error) {
	if c == nil || !c.cfg.Configured() {
		return nil, errors.New("alipay direct is not configured")
	}
	if !operation_setting.IsAlipayDirectTradeNo(req.OutTradeNo) && !operation_setting.IsAlipayDirectMembershipTradeNo(req.OutTradeNo) {
		return nil, errors.New("invalid alipay out_trade_no format")
	}
	if req.TotalCents <= 0 {
		return nil, errors.New("alipay order total cents must be positive")
	}
	subject := strings.TrimSpace(req.Subject)
	if subject == "" {
		subject = "BeefTV 创作额度充值"
	}

	notifyURL := strings.TrimSpace(req.NotifyURL)
	if notifyURL == "" {
		resolved, err := c.cfg.ResolveNotifyURL(GetCallbackAddress())
		if err != nil {
			return nil, err
		}
		notifyURL = resolved
	} else if err := operation_setting.ValidateAlipayDirectHTTPSURL("notify URL", notifyURL); err != nil {
		return nil, err
	}

	returnURL := strings.TrimSpace(req.ReturnURL)
	if returnURL == "" {
		resolved, err := c.cfg.ResolveReturnURL(GetCallbackAddress())
		if err != nil {
			return nil, err
		}
		returnURL = resolved
	} else if err := operation_setting.ValidateAlipayDirectHTTPSURL("return URL", returnURL); err != nil {
		return nil, err
	}

	now := c.currentTime().In(alipayBeijingZone)
	expiresAt := req.TimeExpire
	if expiresAt.IsZero() {
		expiresAt = now.Add(AlipayDefaultOrderExpiry)
	}
	expiresAt = expiresAt.In(alipayBeijingZone)
	if !expiresAt.After(now) {
		return nil, errors.New("alipay order time_expire must be in the future")
	}

	qrPayMode := strings.TrimSpace(req.QRPayMode)
	qrCodeWidth := ""
	if qrPayMode != "" {
		if qrPayMode != AlipayQRPayModeCustom {
			return nil, errors.New("unsupported alipay qr_pay_mode")
		}
		if req.QRCodeWidth < alipayQRCodeWidthMin || req.QRCodeWidth > alipayQRCodeWidthMax {
			return nil, errors.New("alipay qrcode_width out of range")
		}
		qrCodeWidth = fmt.Sprintf("%d", req.QRCodeWidth)
	}

	totalAmount := decimal.New(req.TotalCents, -2).StringFixed(2)
	bizBytes, err := json.Marshal(alipayPagePayBizContent{
		OutTradeNo:  req.OutTradeNo,
		ProductCode: alipayProductCodePage,
		TotalAmount: totalAmount,
		Subject:     subject,
		TimeExpire:  expiresAt.Format(alipayTimeLayout),
		QRPayMode:   qrPayMode,
		QRCodeWidth: qrCodeWidth,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal alipay biz_content: %w", err)
	}

	params := map[string]string{
		"app_id":      c.cfg.AppID,
		"method":      alipayMethodPagePay,
		"format":      alipayFormatJSON,
		"charset":     alipayCharsetUTF8,
		"sign_type":   alipaySignTypeRSA2,
		"timestamp":   now.Format(alipayTimeLayout),
		"version":     alipayVersion,
		"notify_url":  notifyURL,
		"return_url":  returnURL,
		"biz_content": string(bizBytes),
	}
	sig, err := signAlipayParams(params, c.cfg.PrivateKey)
	if err != nil {
		return nil, err
	}
	params["sign"] = sig

	actionURL, err := c.gatewayActionURLWithCharset()
	if err != nil {
		return nil, err
	}

	// charset is sent in the action URL query string per Alipay gateway UTF-8
	// POST rules, so omit it from the POST body fields to avoid duplicate keys.
	fields := make(map[string]string, len(params)-1)
	for k, v := range params {
		if k == "charset" {
			continue
		}
		fields[k] = v
	}

	return &AlipayPagePayForm{
		ActionURL: actionURL,
		Fields:    fields,
		ExpiresAt: expiresAt,
	}, nil
}

// QueryOrder invokes alipay.trade.query and verifies the synchronous RSA2
// response signature against the configured Alipay Public Key.
func (c *AlipayDirectClient) QueryOrder(ctx context.Context, outTradeNo string) (*AlipayTradeQueryResult, error) {
	nodeBytes, statusCode, err := c.doSignedTradeRequest(ctx, alipayMethodTradeQuery, alipayResponseNodeQuery, outTradeNo)
	if err != nil {
		return nil, err
	}
	var result AlipayTradeQueryResult
	if err := common.Unmarshal(nodeBytes, &result); err != nil {
		return nil, fmt.Errorf("decode alipay query response: %w", err)
	}
	if result.Code == "40004" && result.SubCode == "ACQ.TRADE_NOT_EXIST" {
		result.NotExist = true
		return &result, nil
	}
	if result.Code != "10000" {
		return nil, &AlipayAPIError{
			StatusCode: statusCode,
			Code:       strings.TrimSpace(result.Code),
			Msg:        strings.TrimSpace(result.Msg),
			SubCode:    strings.TrimSpace(result.SubCode),
			SubMsg:     strings.TrimSpace(result.SubMsg),
		}
	}
	return &result, nil
}

// CloseOrder invokes alipay.trade.close and verifies the synchronous RSA2
// response signature. ACQ.TRADE_NOT_EXIST is returned with NotExist=true
// (Closed=false) because Alipay page-pay creates trades only after scan.
func (c *AlipayDirectClient) CloseOrder(ctx context.Context, outTradeNo string) (*AlipayTradeCloseResult, error) {
	nodeBytes, statusCode, err := c.doSignedTradeRequest(ctx, alipayMethodTradeClose, alipayResponseNodeClose, outTradeNo)
	if err != nil {
		return nil, err
	}
	var result AlipayTradeCloseResult
	if err := common.Unmarshal(nodeBytes, &result); err != nil {
		return nil, fmt.Errorf("decode alipay close response: %w", err)
	}
	if result.Code == "40004" && result.SubCode == "ACQ.TRADE_NOT_EXIST" {
		result.NotExist = true
		return &result, nil
	}
	if result.Code != "10000" {
		return nil, &AlipayAPIError{
			StatusCode: statusCode,
			Code:       strings.TrimSpace(result.Code),
			Msg:        strings.TrimSpace(result.Msg),
			SubCode:    strings.TrimSpace(result.SubCode),
			SubMsg:     strings.TrimSpace(result.SubMsg),
		}
	}
	result.Closed = true
	return &result, nil
}

func (c *AlipayDirectClient) doSignedTradeRequest(ctx context.Context, method, responseNode, outTradeNo string) ([]byte, int, error) {
	if c == nil || !c.cfg.Configured() {
		return nil, 0, errors.New("alipay direct is not configured")
	}
	if !operation_setting.IsAlipayDirectTradeNo(outTradeNo) && !operation_setting.IsAlipayDirectMembershipTradeNo(outTradeNo) {
		return nil, 0, errors.New("invalid alipay out_trade_no format")
	}

	bizBytes, err := common.Marshal(struct {
		OutTradeNo string `json:"out_trade_no"`
	}{
		OutTradeNo: outTradeNo,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("marshal alipay %s biz_content: %w", method, err)
	}

	now := c.currentTime().In(alipayBeijingZone)
	params := map[string]string{
		"app_id":      c.cfg.AppID,
		"method":      method,
		"format":      alipayFormatJSON,
		"charset":     alipayCharsetUTF8,
		"sign_type":   alipaySignTypeRSA2,
		"timestamp":   now.Format(alipayTimeLayout),
		"version":     alipayVersion,
		"biz_content": string(bizBytes),
	}
	sig, err := signAlipayParams(params, c.cfg.PrivateKey)
	if err != nil {
		return nil, 0, err
	}
	params["sign"] = sig

	form := url.Values{}
	for k, v := range params {
		if k == "charset" {
			continue
		}
		form.Set(k, v)
	}

	actionURL, err := c.gatewayActionURLWithCharset()
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, actionURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, errors.New("build alipay request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "beeftv-alipay-direct/1.0")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, errors.New("alipay request timed out")
		}
		return nil, 0, errors.New("alipay request failed")
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, alipayMaxResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, errors.New("read alipay response failed")
	}
	if len(rawResp) > alipayMaxResponseBytes {
		return nil, resp.StatusCode, errors.New("alipay response body too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, &AlipayAPIError{StatusCode: resp.StatusCode}
	}

	nodeBytes, signStr, foundNode, err := extractAlipaySignedNodeAndSign(rawResp, responseNode)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("parse alipay response: %w", err)
	}
	if !foundNode {
		var errEnv struct {
			ErrorResponse *struct {
				Code    string `json:"code"`
				Msg     string `json:"msg"`
				SubCode string `json:"sub_code"`
				SubMsg  string `json:"sub_msg"`
			} `json:"error_response"`
		}
		if common.Unmarshal(rawResp, &errEnv) == nil && errEnv.ErrorResponse != nil {
			return nil, resp.StatusCode, &AlipayAPIError{
				StatusCode: resp.StatusCode,
				Code:       strings.TrimSpace(errEnv.ErrorResponse.Code),
				Msg:        strings.TrimSpace(errEnv.ErrorResponse.Msg),
				SubCode:    strings.TrimSpace(errEnv.ErrorResponse.SubCode),
				SubMsg:     strings.TrimSpace(errEnv.ErrorResponse.SubMsg),
			}
		}
		return nil, resp.StatusCode, fmt.Errorf("missing %s node", responseNode)
	}

	if err := c.VerifySyncResponseSignature(nodeBytes, signStr); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("verify alipay response signature: %w", err)
	}

	return nodeBytes, resp.StatusCode, nil
}

// VerifySyncResponseSignature verifies Alipay's RSA2 signature over the exact
// raw JSON bytes of a synchronous response node (e.g. alipay_trade_query_response).
// Per Alipay's OpenAPI specification and official SDKs, Alipay signs unescaped
// "/" while wire JSON may escape "/" as "\/"; if direct verification over the
// verbatim bytes fails and rawNode contains "\/", retry with "\/" unescaped to
// "/".
func (c *AlipayDirectClient) VerifySyncResponseSignature(rawNode []byte, signBase64 string) error {
	if c == nil || c.cfg.PublicKey == nil {
		return errors.New("alipay public key is not configured")
	}
	if len(rawNode) == 0 || strings.TrimSpace(signBase64) == "" {
		return errors.New("missing alipay response signature")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signBase64))
	if err != nil || len(sigBytes) == 0 {
		return errors.New("invalid alipay signature encoding")
	}
	digest := sha256.Sum256(rawNode)
	if err := rsa.VerifyPKCS1v15(c.cfg.PublicKey, crypto.SHA256, digest[:], sigBytes); err == nil {
		return nil
	}
	rawStr := string(rawNode)
	if strings.Contains(rawStr, `\/`) {
		unescaped := strings.ReplaceAll(rawStr, `\/`, "/")
		unescapedDigest := sha256.Sum256([]byte(unescaped))
		if err := rsa.VerifyPKCS1v15(c.cfg.PublicKey, crypto.SHA256, unescapedDigest[:], sigBytes); err == nil {
			return nil
		}
	}
	return errors.New("alipay response signature verification failed")
}

// VerifyCallbackParams validates Alipay async notify POST form parameters or
// sync return query parameters using RSA2 (SHA256WithRSA) and the configured
// Alipay Public Key. Rejects duplicate parameter keys to prevent parameter
// pollution.
func (c *AlipayDirectClient) VerifyCallbackParams(values url.Values) error {
	if c == nil || c.cfg.PublicKey == nil {
		return errors.New("alipay public key is not configured")
	}
	if len(values) == 0 {
		return errors.New("empty alipay callback parameters")
	}

	single := make(map[string]string, len(values))
	for k, vs := range values {
		if len(vs) != 1 {
			return fmt.Errorf("duplicate alipay callback parameter: %s", k)
		}
		single[k] = vs[0]
	}

	if single["sign_type"] != alipaySignTypeRSA2 {
		return errors.New("unsupported alipay sign_type")
	}
	signStr := strings.TrimSpace(single["sign"])
	if signStr == "" {
		return errors.New("missing alipay signature")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(signStr)
	if err != nil || len(sigBytes) == 0 {
		return errors.New("invalid alipay signature encoding")
	}

	keys := make([]string, 0, len(single))
	for k, v := range single {
		if k == "sign" || k == "sign_type" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return errors.New("no signable alipay callback parameters")
	}
	sort.Strings(keys)

	var content strings.Builder
	for i, k := range keys {
		if i > 0 {
			content.WriteByte('&')
		}
		content.WriteString(k)
		content.WriteByte('=')
		content.WriteString(single[k])
	}

	digest := sha256.Sum256([]byte(content.String()))
	if err := rsa.VerifyPKCS1v15(c.cfg.PublicKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return errors.New("alipay callback signature verification failed")
	}
	return nil
}

func signAlipayParams(params map[string]string, privKey *rsa.PrivateKey) (string, error) {
	if privKey == nil {
		return "", errors.New("alipay private key is not configured")
	}
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "sign" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var content strings.Builder
	for i, k := range keys {
		if i > 0 {
			content.WriteByte('&')
		}
		content.WriteString(k)
		content.WriteByte('=')
		content.WriteString(params[k])
	}
	digest := sha256.Sum256([]byte(content.String()))
	sig, err := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("sign alipay request failed")
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// extractAlipaySignedNodeAndSign walks a top-level JSON object and extracts the
// exact verbatim byte slice of targetKey (an object) and top-level "sign" string
// without re-marshaling or re-ordering fields.
func extractAlipaySignedNodeAndSign(raw []byte, targetKey string) (node []byte, sign string, found bool, err error) {
	if !json.Valid(raw) {
		return nil, "", false, errors.New("invalid JSON payload")
	}
	i := skipJSONWhitespace(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return nil, "", false, errors.New("expected top-level JSON object")
	}
	i++
	seenSign := false

	for {
		i = skipJSONWhitespace(raw, i)
		if i >= len(raw) {
			return nil, "", false, errors.New("unexpected end of JSON object")
		}
		if raw[i] == '}' {
			i = skipJSONWhitespace(raw, i+1)
			if i != len(raw) {
				return nil, "", false, errors.New("trailing bytes after JSON object")
			}
			return node, sign, found, nil
		}
		if raw[i] != '"' {
			return nil, "", false, errors.New("expected JSON object key")
		}
		keyEnd, err := scanJSONStringEnd(raw, i)
		if err != nil {
			return nil, "", false, err
		}
		var key string
		if err := json.Unmarshal(raw[i:keyEnd], &key); err != nil {
			return nil, "", false, err
		}
		i = skipJSONWhitespace(raw, keyEnd)
		if i >= len(raw) || raw[i] != ':' {
			return nil, "", false, errors.New("expected ':' after JSON key")
		}
		valStart := skipJSONWhitespace(raw, i+1)
		valEnd, err := scanJSONValueEnd(raw, valStart)
		if err != nil {
			return nil, "", false, err
		}
		switch key {
		case targetKey:
			if found {
				return nil, "", false, errors.New("duplicate response node in JSON")
			}
			if valStart >= len(raw) || raw[valStart] != '{' {
				return nil, "", false, errors.New("response node must be a JSON object")
			}
			node = raw[valStart:valEnd]
			found = true
		case "sign":
			if seenSign {
				return nil, "", false, errors.New("duplicate sign field in JSON")
			}
			var decoded string
			if err := json.Unmarshal(raw[valStart:valEnd], &decoded); err != nil {
				return nil, "", false, errors.New("invalid sign field in JSON")
			}
			sign = decoded
			seenSign = true
		}

		i = skipJSONWhitespace(raw, valEnd)
		if i >= len(raw) {
			return nil, "", false, errors.New("unterminated JSON object")
		}
		if raw[i] == ',' {
			i++
			continue
		}
		if raw[i] == '}' {
			continue
		}
		return nil, "", false, errors.New("expected ',' or '}' in JSON object")
	}
}

func skipJSONWhitespace(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func scanJSONStringEnd(b []byte, start int) (int, error) {
	if start >= len(b) || b[start] != '"' {
		return 0, errors.New("expected JSON string")
	}
	escaped := false
	for i := start + 1; i < len(b); i++ {
		c := b[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			return i + 1, nil
		}
		if c < 0x20 {
			return 0, errors.New("unescaped control character in JSON string")
		}
	}
	return 0, errors.New("unterminated JSON string")
}

func scanJSONValueEnd(b []byte, start int) (int, error) {
	if start >= len(b) {
		return 0, errors.New("unexpected end of JSON value")
	}
	switch b[start] {
	case '"':
		return scanJSONStringEnd(b, start)
	case '{', '[':
		open := b[start]
		closeCh := byte('}')
		if open == '[' {
			closeCh = ']'
		}
		depth := 0
		for i := start; i < len(b); {
			switch b[i] {
			case '"':
				end, err := scanJSONStringEnd(b, i)
				if err != nil {
					return 0, err
				}
				i = end
			case open:
				depth++
				i++
			case closeCh:
				depth--
				i++
				if depth == 0 {
					return i, nil
				}
			default:
				i++
			}
		}
		return 0, errors.New("unterminated JSON composite value")
	default:
		i := start
		for i < len(b) {
			switch b[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				if i == start {
					return 0, errors.New("empty JSON primitive")
				}
				return i, nil
			default:
				i++
			}
		}
		return i, nil
	}
}
