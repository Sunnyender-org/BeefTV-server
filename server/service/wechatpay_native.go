package service

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	weChatPayDefaultBaseURL     = "https://api.mch.weixin.qq.com"
	weChatPayHTTPTimeout        = 10 * time.Second
	weChatPayMaxResponseBytes   = 1 << 20
	weChatPayMaxTimestampSkew   = 300
	WeChatPayDefaultOrderExpiry = 3 * time.Minute
	weChatPayGCMNonceBytes      = 12
)

var weChatPayBeijingZone = time.FixedZone("CST", 8*3600)

// WeChatPayNativeClient is a zero-external-dependency WeChat Pay API v3 client
// supporting Native order creation, active order query, order close, RSA-2048
// request signing, public-key signature verification, and AES-256-GCM callback
// decryption.
type WeChatPayNativeClient struct {
	cfg        operation_setting.WeChatPayNativeConfig
	baseURL    string
	httpClient *http.Client
	now        func() time.Time
}

type WeChatNativeOrderRequest struct {
	OutTradeNo  string
	Description string
	TotalCents  int64
	NotifyURL   string
	TimeExpire  time.Time
}

type WeChatNativeOrderResponse struct {
	CodeURL   string
	ExpiresAt time.Time
}

type WeChatPayAmount struct {
	Total         int64  `json:"total"`
	PayerTotal    int64  `json:"payer_total"`
	Currency      string `json:"currency"`
	PayerCurrency string `json:"payer_currency"`
}

type WeChatPayPayer struct {
	OpenID string `json:"openid"`
}

type WeChatPayTransaction struct {
	AppID          string          `json:"appid"`
	MchID          string          `json:"mchid"`
	OutTradeNo     string          `json:"out_trade_no"`
	TransactionID  string          `json:"transaction_id"`
	TradeType      string          `json:"trade_type"`
	TradeState     string          `json:"trade_state"`
	TradeStateDesc string          `json:"trade_state_desc"`
	BankType       string          `json:"bank_type,omitempty"`
	SuccessTime    string          `json:"success_time"`
	Payer          *WeChatPayPayer `json:"payer,omitempty"`
	Amount         WeChatPayAmount `json:"amount"`
}

func (t *WeChatPayTransaction) PayerOpenID() string {
	if t == nil || t.Payer == nil {
		return ""
	}
	return strings.TrimSpace(t.Payer.OpenID)
}

func (t *WeChatPayTransaction) NormalizedBankType() string {
	if t == nil {
		return ""
	}
	return strings.TrimSpace(t.BankType)
}

type WeChatPayComplaintOrderInfo struct {
	TransactionID string `json:"transaction_id"`
	OutTradeNo    string `json:"out_trade_no"`
	Amount        int64  `json:"amount"`
}

type WeChatPayComplaint struct {
	ComplaintID        string                        `json:"complaint_id"`
	ComplaintTime      string                        `json:"complaint_time"`
	ComplaintDetail    string                        `json:"complaint_detail"`
	ComplaintState     string                        `json:"complaint_state"`
	PayerOpenID        string                        `json:"payer_openid"`
	ComplaintedMchID   string                        `json:"complainted_mchid"`
	ComplaintOrderInfo []WeChatPayComplaintOrderInfo `json:"complaint_order_info"`
}

type WeChatPayComplaintList struct {
	Limit      int                  `json:"limit"`
	Offset     int                  `json:"offset"`
	TotalCount int                  `json:"total_count"`
	Data       []WeChatPayComplaint `json:"data"`
}

type WeChatPayCallbackResource struct {
	OriginalType   string `json:"original_type"`
	Algorithm      string `json:"algorithm"`
	Ciphertext     string `json:"ciphertext"`
	AssociatedData string `json:"associated_data"`
	Nonce          string `json:"nonce"`
}

type WeChatPayCallbackEnvelope struct {
	ID           string                    `json:"id"`
	CreateTime   string                    `json:"create_time"`
	EventType    string                    `json:"event_type"`
	ResourceType string                    `json:"resource_type"`
	Resource     WeChatPayCallbackResource `json:"resource"`
	Summary      string                    `json:"summary"`
}

type WeChatPayAPIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *WeChatPayAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("wechat pay api error (HTTP %d, code=%s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("wechat pay api error (HTTP %d)", e.StatusCode)
}

func NewWeChatPayNativeClient(cfg operation_setting.WeChatPayNativeConfig) (*WeChatPayNativeClient, error) {
	return NewWeChatPayNativeClientWithBaseURL(cfg, weChatPayDefaultBaseURL)
}

func NewWeChatPayNativeClientWithBaseURL(cfg operation_setting.WeChatPayNativeConfig, baseURL string) (*WeChatPayNativeClient, error) {
	if !cfg.Configured() {
		return nil, errors.New("wechat pay native is not configured")
	}
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmedBase == "" {
		trimmedBase = weChatPayDefaultBaseURL
	}
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("invalid wechat pay base URL")
	}
	return &WeChatPayNativeClient{
		cfg:     cfg,
		baseURL: trimmedBase,
		httpClient: &http.Client{
			Timeout: weChatPayHTTPTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}, nil
}

func (c *WeChatPayNativeClient) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

// CreateNativeOrder invokes POST /v3/pay/transactions/native and verifies the
// returned code_url and optional Wechatpay-Signature response header.
func (c *WeChatPayNativeClient) CreateNativeOrder(ctx context.Context, req WeChatNativeOrderRequest) (*WeChatNativeOrderResponse, error) {
	if !operation_setting.IsWeChatNativeTradeNo(req.OutTradeNo) && !operation_setting.IsWeChatNativeMembershipTradeNo(req.OutTradeNo) {
		return nil, errors.New("invalid wechat out_trade_no format")
	}
	if req.TotalCents <= 0 {
		return nil, errors.New("wechat order total cents must be positive")
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = "BeefTV 创作额度充值"
	}
	notifyURL := strings.TrimSpace(req.NotifyURL)
	if notifyURL == "" {
		resolved, err := c.cfg.ResolveNotifyURL(GetCallbackAddress())
		if err != nil {
			return nil, err
		}
		notifyURL = resolved
	} else if err := operation_setting.ValidateWeChatPayNotifyURL(notifyURL); err != nil {
		return nil, err
	}

	expiresAt := req.TimeExpire
	if expiresAt.IsZero() {
		expiresAt = c.currentTime().Add(WeChatPayDefaultOrderExpiry)
	}
	expiresAt = expiresAt.In(weChatPayBeijingZone)

	payload := map[string]any{
		"appid":        c.cfg.AppID,
		"mchid":        c.cfg.MchID,
		"description":  description,
		"out_trade_no": req.OutTradeNo,
		"time_expire":  expiresAt.Format(time.RFC3339),
		"notify_url":   notifyURL,
		"amount": map[string]any{
			"total":    req.TotalCents,
			"currency": "CNY",
		},
	}

	rawResp, err := c.doJSON(ctx, http.MethodPost, "/v3/pay/transactions/native", payload)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		CodeURL string `json:"code_url"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return nil, fmt.Errorf("decode wechat native order response: %w", err)
	}
	if !isValidWeChatNativeCodeURL(parsed.CodeURL) {
		return nil, errors.New("invalid wechat native code_url")
	}

	return &WeChatNativeOrderResponse{
		CodeURL:   parsed.CodeURL,
		ExpiresAt: expiresAt,
	}, nil
}

// QueryOrderByOutTradeNo invokes GET /v3/pay/transactions/out-trade-no/{out_trade_no}?mchid={mchid}.
func (c *WeChatPayNativeClient) QueryOrderByOutTradeNo(ctx context.Context, outTradeNo string) (*WeChatPayTransaction, error) {
	if !operation_setting.IsWeChatNativeTradeNo(outTradeNo) && !operation_setting.IsWeChatNativeMembershipTradeNo(outTradeNo) {
		return nil, errors.New("invalid wechat out_trade_no format")
	}
	query := url.Values{}
	query.Set("mchid", c.cfg.MchID)
	requestPath := "/v3/pay/transactions/out-trade-no/" + outTradeNo + "?" + query.Encode()

	rawResp, err := c.doJSON(ctx, http.MethodGet, requestPath, nil)
	if err != nil {
		return nil, err
	}

	var tx WeChatPayTransaction
	if err := json.Unmarshal(rawResp, &tx); err != nil {
		return nil, fmt.Errorf("decode wechat query order response: %w", err)
	}
	return &tx, nil
}

// CloseOrder invokes POST /v3/pay/transactions/out-trade-no/{out_trade_no}/close.
func (c *WeChatPayNativeClient) CloseOrder(ctx context.Context, outTradeNo string) error {
	if !operation_setting.IsWeChatNativeTradeNo(outTradeNo) && !operation_setting.IsWeChatNativeMembershipTradeNo(outTradeNo) {
		return errors.New("invalid wechat out_trade_no format")
	}
	requestPath := "/v3/pay/transactions/out-trade-no/" + outTradeNo + "/close"
	_, err := c.doJSON(ctx, http.MethodPost, requestPath, map[string]string{
		"mchid": c.cfg.MchID,
	})
	return err
}

// ListComplaints invokes GET /v3/merchant-service/complaints-v2 to retrieve
// consumer complaints filed against this merchant within [beginDate, endDate]
// (YYYY-MM-DD in CST).
func (c *WeChatPayNativeClient) ListComplaints(ctx context.Context, beginDate, endDate string, limit, offset int) (*WeChatPayComplaintList, error) {
	beginDate = strings.TrimSpace(beginDate)
	endDate = strings.TrimSpace(endDate)
	if _, err := time.Parse("2006-01-02", beginDate); err != nil {
		return nil, errors.New("invalid wechat complaints begin_date")
	}
	if _, err := time.Parse("2006-01-02", endDate); err != nil {
		return nil, errors.New("invalid wechat complaints end_date")
	}
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	query := url.Values{}
	query.Set("limit", strconv.Itoa(limit))
	query.Set("offset", strconv.Itoa(offset))
	query.Set("begin_date", beginDate)
	query.Set("end_date", endDate)
	requestPath := "/v3/merchant-service/complaints-v2?" + query.Encode()

	rawResp, err := c.doJSON(ctx, http.MethodGet, requestPath, nil)
	if err != nil {
		return nil, err
	}

	var list WeChatPayComplaintList
	if err := common.Unmarshal(rawResp, &list); err != nil {
		return nil, fmt.Errorf("decode wechat complaints response: %w", err)
	}
	return &list, nil
}

func singleWeChatHeader(headers http.Header, key string) (string, bool) {
	values := headers.Values(key)
	if len(values) != 1 {
		return "", false
	}
	v := strings.TrimSpace(values[0])
	if v == "" {
		return "", false
	}
	return v, true
}

// VerifySignature validates WeChat Pay API v3 callback or response headers
// against the configured WeChat Pay Public Key ID, ±300s timestamp window, and
// RSA-2048 SHA-256 signature.
func (c *WeChatPayNativeClient) VerifySignature(headers http.Header, rawBody []byte) error {
	if c == nil || c.cfg.PublicKey == nil || strings.TrimSpace(c.cfg.PublicKeyID) == "" {
		return errors.New("wechat pay public key is not configured")
	}
	serial, okSerial := singleWeChatHeader(headers, "Wechatpay-Serial")
	timestamp, okTS := singleWeChatHeader(headers, "Wechatpay-Timestamp")
	nonce, okNonce := singleWeChatHeader(headers, "Wechatpay-Nonce")
	signature, okSig := singleWeChatHeader(headers, "Wechatpay-Signature")

	if !okSerial || !okTS || !okNonce || !okSig {
		return errors.New("missing required wechatpay signature headers")
	}
	if subtle.ConstantTimeCompare([]byte(serial), []byte(c.cfg.PublicKeyID)) != 1 {
		return errors.New("unexpected wechatpay serial")
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return errors.New("invalid wechatpay timestamp")
	}
	skew := c.currentTime().Unix() - ts
	if skew < -weChatPayMaxTimestampSkew || skew > weChatPayMaxTimestampSkew {
		return errors.New("wechatpay timestamp outside replay window")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || len(sigBytes) == 0 {
		return errors.New("invalid wechatpay signature encoding")
	}

	var msg bytes.Buffer
	msg.Grow(len(timestamp) + len(nonce) + len(rawBody) + 3)
	msg.WriteString(timestamp)
	msg.WriteByte('\n')
	msg.WriteString(nonce)
	msg.WriteByte('\n')
	msg.Write(rawBody)
	msg.WriteByte('\n')

	digest := sha256.Sum256(msg.Bytes())
	if err := rsa.VerifyPKCS1v15(c.cfg.PublicKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return errors.New("wechatpay signature verification failed")
	}
	return nil
}

// DecryptResource decrypts a WeChat Pay v3 AEAD_AES_256_GCM callback resource.
func (c *WeChatPayNativeClient) DecryptResource(resource WeChatPayCallbackResource) ([]byte, error) {
	if c == nil || len(c.cfg.APIV3Key) != operation_setting.WeChatPayNativeAPIV3KeyLength {
		return nil, errors.New("wechat pay APIv3 key is not configured")
	}
	if resource.Algorithm != "AEAD_AES_256_GCM" {
		return nil, errors.New("unsupported wechat pay encryption algorithm")
	}
	if len(resource.Nonce) != weChatPayGCMNonceBytes {
		return nil, errors.New("invalid wechat pay GCM nonce length")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(resource.Ciphertext)
	if err != nil {
		return nil, errors.New("invalid wechat pay ciphertext base64")
	}
	block, err := aes.NewCipher(c.cfg.APIV3Key)
	if err != nil {
		return nil, errors.New("failed to initialize AES cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("failed to initialize AES-GCM")
	}
	if len(ciphertext) < gcm.Overhead() {
		return nil, errors.New("wechat pay ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, []byte(resource.Nonce), ciphertext, []byte(resource.AssociatedData))
	if err != nil {
		return nil, errors.New("wechat pay AES-GCM decryption failed")
	}
	return plaintext, nil
}

// DecryptTransactionResource decrypts and decodes a transaction callback resource.
func (c *WeChatPayNativeClient) DecryptTransactionResource(resource WeChatPayCallbackResource) (*WeChatPayTransaction, error) {
	plaintext, err := c.DecryptResource(resource)
	if err != nil {
		return nil, err
	}
	var tx WeChatPayTransaction
	if err := json.Unmarshal(plaintext, &tx); err != nil {
		return nil, fmt.Errorf("decode decrypted wechat transaction: %w", err)
	}
	return &tx, nil
}

func (c *WeChatPayNativeClient) buildAuthorizationHeader(method, pathWithQuery string, body []byte) (string, error) {
	nonceBytes := make([]byte, 16)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", errors.New("generate request nonce failed")
	}
	nonce := hex.EncodeToString(nonceBytes)
	timestamp := strconv.FormatInt(c.currentTime().Unix(), 10)

	var msg bytes.Buffer
	msg.Grow(len(method) + len(pathWithQuery) + len(timestamp) + len(nonce) + len(body) + 5)
	msg.WriteString(method)
	msg.WriteByte('\n')
	msg.WriteString(pathWithQuery)
	msg.WriteByte('\n')
	msg.WriteString(timestamp)
	msg.WriteByte('\n')
	msg.WriteString(nonce)
	msg.WriteByte('\n')
	msg.Write(body)
	msg.WriteByte('\n')

	digest := sha256.Sum256(msg.Bytes())
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.cfg.PrivateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("sign wechat pay request failed")
	}
	return fmt.Sprintf(
		`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",signature="%s",timestamp="%s",serial_no="%s"`,
		c.cfg.MchID,
		nonce,
		base64.StdEncoding.EncodeToString(sig),
		timestamp,
		c.cfg.MerchantSerialNo,
	), nil
}

func (c *WeChatPayNativeClient) doJSON(ctx context.Context, method, pathWithQuery string, payload any) ([]byte, error) {
	var bodyBytes []byte
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal wechat pay request: %w", err)
		}
		bodyBytes = encoded
		bodyReader = bytes.NewReader(bodyBytes)
	}

	authHeader, err := c.buildAuthorizationHeader(method, pathWithQuery, bodyBytes)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+pathWithQuery, bodyReader)
	if err != nil {
		return nil, errors.New("build wechat pay request failed")
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "beeftv-wechatpay-v3/1.0")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("wechat pay request timed out")
		}
		return nil, errors.New("wechat pay request failed")
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, weChatPayMaxResponseBytes+1))
	if err != nil {
		return nil, errors.New("read wechat pay response failed")
	}
	if len(rawResp) > weChatPayMaxResponseBytes {
		return nil, errors.New("wechat pay response body too large")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(rawResp, &errBody)
		return nil, &WeChatPayAPIError{
			StatusCode: resp.StatusCode,
			Code:       strings.TrimSpace(errBody.Code),
			Message:    strings.TrimSpace(errBody.Message),
		}
	}

	if err := c.VerifySignature(resp.Header, rawResp); err != nil {
		return nil, fmt.Errorf("verify wechat pay response signature: %w", err)
	}

	return rawResp, nil
}

func isValidWeChatNativeCodeURL(raw string) bool {
	if !strings.HasPrefix(raw, "weixin://wxpay/") {
		return false
	}
	if len(raw) <= len("weixin://wxpay/") || len(raw) > 512 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f {
			return false
		}
	}
	return true
}
