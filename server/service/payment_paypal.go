package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
)

const paypalCurrencyUSD = "USD"

var paypalHTTPClient = &http.Client{Timeout: 30 * time.Second}
var paypalBaseURLOverride string

type paypalConfig struct {
	Enabled      bool
	ClientID     string
	ClientSecret string
	WebhookID    string
	Sandbox      bool
}

type PayPalLink struct {
	Href string `json:"href"`
	Rel  string `json:"rel"`
}

type PayPalAmount struct {
	CurrencyCode string `json:"currency_code"`
	Value        string `json:"value"`
}

type PayPalCapture struct {
	ID                        string                          `json:"id"`
	Status                    string                          `json:"status"`
	Amount                    PayPalAmount                    `json:"amount"`
	SellerReceivableBreakdown PayPalSellerReceivableBreakdown `json:"seller_receivable_breakdown"`
}

type PayPalSellerReceivableBreakdown struct {
	GrossAmount PayPalAmount `json:"gross_amount"`
	PayPalFee   PayPalAmount `json:"paypal_fee"`
	NetAmount   PayPalAmount `json:"net_amount"`
}

type PayPalPurchaseUnit struct {
	ReferenceID string       `json:"reference_id"`
	CustomID    string       `json:"custom_id"`
	InvoiceID   string       `json:"invoice_id"`
	Amount      PayPalAmount `json:"amount"`
	Payments    struct {
		Captures []PayPalCapture `json:"captures"`
	} `json:"payments"`
}

type PayPalOrder struct {
	ID            string               `json:"id"`
	Status        string               `json:"status"`
	PurchaseUnits []PayPalPurchaseUnit `json:"purchase_units"`
	Links         []PayPalLink         `json:"links"`
}

type paypalAccessTokenResponse struct {
	AccessToken string `json:"access_token"`
}

type paypalVerifyWebhookRequest struct {
	TransmissionID   string          `json:"transmission_id"`
	TransmissionTime string          `json:"transmission_time"`
	CertURL          string          `json:"cert_url"`
	AuthAlgo         string          `json:"auth_algo"`
	TransmissionSig  string          `json:"transmission_sig"`
	WebhookID        string          `json:"webhook_id"`
	WebhookEvent     json.RawMessage `json:"webhook_event"`
}

func IsPayPalConfigured() bool {
	return paypalConfigured(domesticPayPalConfig())
}

func IsGlobalPayPalConfigured() bool {
	return paypalConfigured(globalPayPalConfig())
}

func domesticPayPalConfig() paypalConfig {
	return paypalConfig{
		Enabled: setting.PayPalEnabled, ClientID: setting.PayPalClientID,
		ClientSecret: setting.PayPalClientSecret, WebhookID: setting.PayPalWebhookID,
		Sandbox: setting.PayPalSandbox,
	}
}

func globalPayPalConfig() paypalConfig {
	return paypalConfig{
		Enabled: setting.GlobalPayPalEnabled, ClientID: setting.GlobalPayPalClientID,
		ClientSecret: setting.GlobalPayPalClientSecret, WebhookID: setting.GlobalPayPalWebhookID,
		Sandbox: setting.GlobalPayPalSandbox,
	}
}

func paypalConfigured(config paypalConfig) bool {
	return config.Enabled && strings.TrimSpace(config.ClientID) != "" &&
		strings.TrimSpace(config.ClientSecret) != "" && strings.TrimSpace(config.WebhookID) != ""
}

func PayPalCurrency() string {
	return paypalCurrencyUSD
}

func paypalBaseURL(config paypalConfig) string {
	if paypalBaseURLOverride != "" {
		return paypalBaseURLOverride
	}
	if config.Sandbox {
		return "https://api-m.sandbox.paypal.com"
	}
	return "https://api-m.paypal.com"
}

func paypalAccessToken(config paypalConfig) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	req, err := http.NewRequest(http.MethodPost, paypalBaseURL(config)+"/v1/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(config.ClientID, config.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := paypalHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("PayPal OAuth 返回 HTTP %d", resp.StatusCode)
	}
	var token paypalAccessTokenResponse
	if err := common.DecodeJson(resp.Body, &token); err != nil {
		return "", err
	}
	if token.AccessToken == "" {
		return "", errors.New("PayPal OAuth 未返回 access token")
	}
	return token.AccessToken, nil
}

func paypalJSONRequest(config paypalConfig, method string, path string, requestID string, body any, response any) error {
	token, err := paypalAccessToken(config)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		payload, err := common.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, paypalBaseURL(config)+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if requestID != "" {
		req.Header.Set("PayPal-Request-Id", requestID)
	}
	resp, err := paypalHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("PayPal API %s 返回 HTTP %d", path, resp.StatusCode)
	}
	if response == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return common.DecodeJson(resp.Body, response)
}

func CreatePayPalOrder(referenceID string, amount string, description string, returnURL string, cancelURL string) (*PayPalOrder, error) {
	return createPayPalOrder(domesticPayPalConfig(), referenceID, amount, description, returnURL, cancelURL)
}

func CreateGlobalPayPalOrder(referenceID string, amount string, description string, returnURL string, cancelURL string) (*PayPalOrder, error) {
	return createPayPalOrder(globalPayPalConfig(), referenceID, amount, description, returnURL, cancelURL)
}

func createPayPalOrder(config paypalConfig, referenceID string, amount string, description string, returnURL string, cancelURL string) (*PayPalOrder, error) {
	request := struct {
		Intent        string `json:"intent"`
		PurchaseUnits []struct {
			ReferenceID string       `json:"reference_id"`
			CustomID    string       `json:"custom_id"`
			InvoiceID   string       `json:"invoice_id"`
			Description string       `json:"description,omitempty"`
			Amount      PayPalAmount `json:"amount"`
		} `json:"purchase_units"`
		PaymentSource struct {
			PayPal struct {
				ExperienceContext struct {
					ReturnURL          string `json:"return_url"`
					CancelURL          string `json:"cancel_url"`
					UserAction         string `json:"user_action"`
					ShippingPreference string `json:"shipping_preference"`
				} `json:"experience_context"`
			} `json:"paypal"`
		} `json:"payment_source"`
	}{Intent: "CAPTURE"}
	unit := struct {
		ReferenceID string       `json:"reference_id"`
		CustomID    string       `json:"custom_id"`
		InvoiceID   string       `json:"invoice_id"`
		Description string       `json:"description,omitempty"`
		Amount      PayPalAmount `json:"amount"`
	}{
		ReferenceID: "beefapi-topup",
		CustomID:    referenceID,
		InvoiceID:   referenceID,
		Description: description,
		Amount:      PayPalAmount{CurrencyCode: paypalCurrencyUSD, Value: amount},
	}
	request.PurchaseUnits = append(request.PurchaseUnits, unit)
	request.PaymentSource.PayPal.ExperienceContext.ReturnURL = returnURL
	request.PaymentSource.PayPal.ExperienceContext.CancelURL = cancelURL
	request.PaymentSource.PayPal.ExperienceContext.UserAction = "PAY_NOW"
	request.PaymentSource.PayPal.ExperienceContext.ShippingPreference = "NO_SHIPPING"

	var order PayPalOrder
	if err := paypalJSONRequest(config, http.MethodPost, "/v2/checkout/orders", referenceID, request, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func CapturePayPalOrder(orderID string) (*PayPalOrder, error) {
	return capturePayPalOrder(domesticPayPalConfig(), orderID)
}

func CaptureGlobalPayPalOrder(orderID string) (*PayPalOrder, error) {
	return capturePayPalOrder(globalPayPalConfig(), orderID)
}

func capturePayPalOrder(config paypalConfig, orderID string) (*PayPalOrder, error) {
	var order PayPalOrder
	if err := paypalJSONRequest(config, http.MethodPost, "/v2/checkout/orders/"+url.PathEscape(orderID)+"/capture", "capture-"+orderID, struct{}{}, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func GetPayPalOrder(orderID string) (*PayPalOrder, error) {
	return getPayPalOrder(domesticPayPalConfig(), orderID)
}

func GetGlobalPayPalOrder(orderID string) (*PayPalOrder, error) {
	return getPayPalOrder(globalPayPalConfig(), orderID)
}

func getPayPalOrder(config paypalConfig, orderID string) (*PayPalOrder, error) {
	var order PayPalOrder
	if err := paypalJSONRequest(config, http.MethodGet, "/v2/checkout/orders/"+url.PathEscape(orderID), "", nil, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func VerifyPayPalWebhook(headers http.Header, rawBody []byte) error {
	return verifyPayPalWebhook(domesticPayPalConfig(), headers, rawBody)
}

func VerifyGlobalPayPalWebhook(headers http.Header, rawBody []byte) error {
	return verifyPayPalWebhook(globalPayPalConfig(), headers, rawBody)
}

func verifyPayPalWebhook(config paypalConfig, headers http.Header, rawBody []byte) error {
	if strings.TrimSpace(config.WebhookID) == "" {
		return errors.New("PayPal Webhook ID 未配置")
	}
	request := paypalVerifyWebhookRequest{
		TransmissionID:   headers.Get("PayPal-Transmission-Id"),
		TransmissionTime: headers.Get("PayPal-Transmission-Time"),
		CertURL:          headers.Get("PayPal-Cert-Url"),
		AuthAlgo:         headers.Get("PayPal-Auth-Algo"),
		TransmissionSig:  headers.Get("PayPal-Transmission-Sig"),
		WebhookID:        config.WebhookID,
		WebhookEvent:     json.RawMessage(rawBody),
	}
	if request.TransmissionID == "" || request.TransmissionTime == "" || request.CertURL == "" ||
		request.AuthAlgo == "" || request.TransmissionSig == "" {
		return errors.New("PayPal Webhook 验签头不完整")
	}
	var result struct {
		VerificationStatus string `json:"verification_status"`
	}
	if err := paypalJSONRequest(config, http.MethodPost, "/v1/notifications/verify-webhook-signature", "", request, &result); err != nil {
		return err
	}
	if result.VerificationStatus != "SUCCESS" {
		return errors.New("PayPal Webhook 签名无效")
	}
	return nil
}

func PayPalApprovalURL(order *PayPalOrder) string {
	if order == nil {
		return ""
	}
	for _, link := range order.Links {
		if link.Rel == "payer-action" || link.Rel == "approve" {
			return link.Href
		}
	}
	return ""
}
