package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
)

type AnywaySessionHTTPError struct{ StatusCode int }

func (err *AnywaySessionHTTPError) Error() string {
	return fmt.Sprintf("Anyway checkout returned %d", err.StatusCode)
}

type AnywayCheckoutSession struct {
	ID                string `json:"id"`
	Status            string `json:"status"`
	URL               string `json:"url"`
	Amount            int64  `json:"amount"`
	Currency          string `json:"currency"`
	Provider          string `json:"provider"`
	MerchantReference string `json:"merchantReference"`
	OrderID           string `json:"orderId"`
	Product           struct {
		ProductID string `json:"productId"`
	} `json:"product"`
}

type AnywayCheckoutSessionInput struct {
	ProductID   string
	AmountMinor int64
	TradeNo     string
	UserID      int
	SuccessURL  string
	CancelURL   string
}

func CreateAnywayCheckoutSession(ctx context.Context, input AnywayCheckoutSessionInput, config setting.GlobalAnywayConfiguration) (AnywayCheckoutSession, error) {
	if input.AmountMinor <= 0 || input.TradeNo == "" || input.ProductID == "" || input.UserID <= 0 {
		return AnywayCheckoutSession{}, errors.New("invalid Anyway checkout request")
	}
	payload, err := common.Marshal(map[string]any{
		"pricingData": map[string]any{"productId": input.ProductID, "amount": input.AmountMinor, "currency": "USD", "pricingType": "ONE_TIME"},
		"provider":    "STRIPE", "quantity": 1, "merchantReference": input.TradeNo,
		"metadata":   map[string]string{"user_id": fmt.Sprint(input.UserID)},
		"successUrl": input.SuccessURL, "cancelUrl": input.CancelURL, "expiresIn": 3600,
	})
	if err != nil {
		return AnywayCheckoutSession{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(anywayMerchantAPIBaseURL, "/")+"/v1/checkout-sessions", bytes.NewReader(payload))
	if err != nil {
		return AnywayCheckoutSession{}, err
	}
	request.Header.Set("Idempotency-Key", input.TradeNo)
	request.Header.Set("Content-Type", "application/json")
	return executeAnywaySessionRequest(request, config)
}

func GetAnywayCheckoutSession(ctx context.Context, id string, config setting.GlobalAnywayConfiguration) (AnywayCheckoutSession, error) {
	if !strings.HasPrefix(id, "CS") {
		return AnywayCheckoutSession{}, errors.New("invalid Anyway checkout session")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(anywayMerchantAPIBaseURL, "/")+"/v1/checkout-sessions/"+url.PathEscape(id), nil)
	if err != nil {
		return AnywayCheckoutSession{}, err
	}
	return executeAnywaySessionRequest(request, config)
}

func executeAnywaySessionRequest(request *http.Request, config setting.GlobalAnywayConfiguration) (AnywayCheckoutSession, error) {
	if strings.TrimSpace(config.MerchantAPIKey) == "" {
		return AnywayCheckoutSession{}, errors.New("Anyway merchant is not configured")
	}
	request.Header.Set("X-API-Key", config.MerchantAPIKey)
	client := *anywayHTTPClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return AnywayCheckoutSession{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		return AnywayCheckoutSession{}, &AnywaySessionHTTPError{StatusCode: response.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return AnywayCheckoutSession{}, err
	}
	var result struct {
		Success bool                  `json:"success"`
		Data    AnywayCheckoutSession `json:"data"`
	}
	if err := common.Unmarshal(body, &result); err != nil {
		return AnywayCheckoutSession{}, err
	}
	if !result.Success || !strings.HasPrefix(result.Data.ID, "CS") {
		return AnywayCheckoutSession{}, errors.New("Anyway checkout response is invalid")
	}
	if result.Data.URL != "" {
		parsed, err := url.Parse(result.Data.URL)
		if err != nil || !isAllowedAnywayPaymentLink(parsed) {
			return AnywayCheckoutSession{}, errors.New("Anyway checkout URL is invalid")
		}
	}
	return result.Data, nil
}
