package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
)

type InfiniCreateCheckoutRequest struct {
	RequestID       string `json:"request_id"`
	Amount          string `json:"amount"`
	Currency        string `json:"currency"`
	OrderDesc       string `json:"order_desc"`
	ClientReference string `json:"client_reference,omitempty"`
	SuccessURL      string `json:"success_url,omitempty"`
	FailureURL      string `json:"failure_url,omitempty"`
	CanceledURL     string `json:"canceled_url,omitempty"`
}

type InfiniCreateCheckoutResponse struct {
	CheckoutURL string `json:"checkout_url"`
	OrderID     string `json:"order_id"`
	RequestID   string `json:"request_id"`
	ClientRef   string `json:"client_reference"`
}

type infiniEnvelope[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Msg     string `json:"msg"`
	Data    T      `json:"data"`
}

type InfiniWebhookVerification struct {
	Timestamp string
	EventID   string
}

func IsInfiniConfigured() bool {
	return setting.InfiniEnabled &&
		strings.TrimSpace(setting.InfiniBaseURL) != "" &&
		strings.TrimSpace(setting.InfiniKeyId) != "" &&
		strings.TrimSpace(setting.InfiniSecretKey) != ""
}

func CreateInfiniCheckout(req *InfiniCreateCheckoutRequest) (*InfiniCreateCheckoutResponse, error) {
	if !IsInfiniConfigured() {
		return nil, errors.New("infini is not configured")
	}
	if req == nil {
		return nil, errors.New("empty request")
	}

	resp, err := callInfiniJSON(http.MethodPost, "/v1/acquiring/order", req)
	if err != nil {
		return nil, err
	}

	checkoutResp, err := parseInfiniCreateCheckoutResponse(resp)
	if err != nil {
		return nil, err
	}
	return checkoutResp, nil
}

func callInfiniJSON(method, requestPath string, payload any) ([]byte, error) {
	body, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}

	baseURL := strings.TrimRight(strings.TrimSpace(setting.InfiniBaseURL), "/")
	req, err := http.NewRequest(method, baseURL+requestPath, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	date := time.Now().UTC().Format(http.TimeFormat)
	digest := "SHA-256=" + base64.StdEncoding.EncodeToString(hashSHA256(body))
	signature := buildInfiniRequestSignature(method, requestPath, date, digest)

	req.Header.Set("Date", date)
	req.Header.Set("Digest", digest)
	req.Header.Set("Authorization", signature)

	client := GetHttpClient()
	if client == nil {
		return nil, errors.New("http client is not initialized")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("infini request failed: status=%d body=%s", resp.StatusCode, string(respBody))
	}
	return respBody, nil
}

func buildInfiniRequestSignature(method, requestPath, date, digest string) string {
	_ = digest
	signingString := fmt.Sprintf("%s\n%s %s\ndate: %s\n",
		setting.InfiniKeyId,
		strings.ToUpper(method),
		requestPath,
		date,
	)
	mac := hmac.New(sha256.New, []byte(setting.InfiniSecretKey))
	_, _ = mac.Write([]byte(signingString))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf(
		`Signature keyId="%s",algorithm="hmac-sha256",headers="@request-target date",signature="%s"`,
		setting.InfiniKeyId,
		signature,
	)
}

func VerifyInfiniWebhook(headers http.Header, rawBody []byte) (*InfiniWebhookVerification, error) {
	timestamp := strings.TrimSpace(headers.Get("X-Webhook-Timestamp"))
	eventID := strings.TrimSpace(headers.Get("X-Webhook-Event-Id"))
	signature := strings.TrimSpace(headers.Get("X-Webhook-Signature"))
	if timestamp == "" || eventID == "" || signature == "" {
		return nil, errors.New("missing infini webhook signature headers")
	}

	secret := setting.InfiniWebhookSecret
	if strings.TrimSpace(secret) == "" {
		secret = setting.InfiniSecretKey
	}
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("infini webhook secret is not configured")
	}

	payload := fmt.Sprintf("%s.%s.%s", timestamp, eventID, string(rawBody))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	expectedSignature := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expectedSignature), []byte(signature)) {
		return nil, errors.New("invalid infini webhook signature")
	}

	return &InfiniWebhookVerification{
		Timestamp: timestamp,
		EventID:   eventID,
	}, nil
}

func hashSHA256(body []byte) []byte {
	sum := sha256.Sum256(body)
	return sum[:]
}

func parseInfiniCreateCheckoutResponse(body []byte) (*InfiniCreateCheckoutResponse, error) {
	var direct InfiniCreateCheckoutResponse
	if err := common.Unmarshal(body, &direct); err == nil && strings.TrimSpace(direct.CheckoutURL) != "" {
		return &direct, nil
	}

	var wrapped infiniEnvelope[InfiniCreateCheckoutResponse]
	if err := common.Unmarshal(body, &wrapped); err == nil && strings.TrimSpace(wrapped.Data.CheckoutURL) != "" {
		return &wrapped.Data, nil
	}

	return nil, fmt.Errorf("infini response missing checkout_url: %s", string(body))
}
