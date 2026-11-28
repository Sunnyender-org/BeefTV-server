package service

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
)

const anywayWebhookTolerance = 5 * time.Minute

var anywayHTTPClient = &http.Client{Timeout: 10 * time.Second}
var anywayMerchantAPIBaseURL = "https://merchant-api-prod.anyway.sh"
var anywaySigningKeyURL = "https://api.anyway.sh/v1/webhooks/signing-key"

var anywayKeyCache = struct {
	sync.Mutex
	keys      []ed25519.PublicKey
	expiresAt time.Time
}{}

type AnywayOrder struct {
	CheckoutSessionID  string            `json:"checkoutSessionId"`
	OrderID            string            `json:"orderId"`
	Status             string            `json:"status"`
	MerchantReference  string            `json:"merchantReference"`
	MerchantMetadata   map[string]string `json:"merchantMetadata"`
	AmountCents        int64             `json:"amountCents"`
	Currency           string            `json:"currency"`
	ProductID          string            `json:"productId"`
	PaymentLinkID      string            `json:"paymentLinkId"`
	AmountRefunded     int64             `json:"amountRefunded"`
	Refunded           bool              `json:"refunded"`
	Disputed           bool              `json:"disputed"`
	FundsSettled       *bool             `json:"fundsSettled"`
	SettledAvailableOn string            `json:"settledAvailableOn"`
	Chain              string            `json:"chain"`
	FromAddress        string            `json:"fromAddress"`
	TransactionHash    string            `json:"txHash"`
}

type anywayOrderResponse struct {
	Success bool        `json:"success"`
	Message string      `json:"message"`
	Data    AnywayOrder `json:"data"`
}

type anywaySigningKeyResponse struct {
	Keys []struct {
		KTY string `json:"kty"`
		CRV string `json:"crv"`
		Alg string `json:"alg"`
		X   string `json:"x"`
	} `json:"keys"`
}

type anywayProductPaymentLink struct {
	Amount         *float64 `json:"amount"`
	Currency       string   `json:"currency"`
	FlexibleAmount bool     `json:"flexibleAmount"`
	IsActive       bool     `json:"isActive"`
	LinkID         string   `json:"linkId"`
	PaymentLinkURL string   `json:"paymentLinkUrl"`
	PricingID      string   `json:"pricingId"`
	PricingType    string   `json:"pricingType"`
	Provider       string   `json:"provider"`
}

type anywayProductResponse struct {
	Success bool `json:"success"`
	Data    struct {
		ProductID    string                     `json:"productId"`
		Status       string                     `json:"status"`
		PaymentLinks []anywayProductPaymentLink `json:"paymentLinks"`
	} `json:"data"`
}

var probeAnywayPaymentLink = func(ctx context.Context, paymentLink string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, paymentLink, nil)
	if err != nil {
		return err
	}
	response, err := anywayHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("Anyway payment link returned %d", response.StatusCode)
	}
	return nil
}

func ValidateAnywayConfiguration(ctx context.Context, config setting.GlobalAnywayConfiguration) error {
	config.MerchantAPIKey = strings.TrimSpace(config.MerchantAPIKey)
	config.ProductID = strings.TrimSpace(config.ProductID)
	config.PaymentLinkID = strings.TrimSpace(config.PaymentLinkID)
	config.PaymentLink = strings.TrimSpace(config.PaymentLink)
	if config.MerchantAPIKey == "" || config.ProductID == "" || config.PaymentLinkID == "" || config.PaymentLink == "" {
		return errors.New("Anyway configuration is incomplete")
	}
	parsedLink, err := url.Parse(config.PaymentLink)
	if err != nil || !isAllowedAnywayPaymentLink(parsedLink) {
		return errors.New("Anyway payment link does not match its link id")
	}
	if strings.EqualFold(parsedLink.Hostname(), "app.anyway.sh") &&
		strings.TrimSuffix(parsedLink.Path, "/") != "/pay/"+config.PaymentLinkID {
		return errors.New("Anyway payment link does not match its link id")
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(anywayMerchantAPIBaseURL, "/")+"/v1/product/"+url.PathEscape(config.ProductID), nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-API-Key", config.MerchantAPIKey)
	response, err := anywayHTTPClient.Do(request)
	if err != nil {
		return fmt.Errorf("Anyway product readback failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Anyway product readback returned %d", response.StatusCode)
	}
	var payload anywayProductResponse
	if err := common.Unmarshal(body, &payload); err != nil {
		return err
	}
	if !payload.Success || payload.Data.ProductID != config.ProductID || !strings.EqualFold(payload.Data.Status, "PUBLISHED") {
		return errors.New("Anyway product is not the configured published product")
	}
	seenIDs := map[string]struct{}{}
	card, cardEnabled := config.PaymentLinkForMethod(setting.AnywayPaymentMethodCard)
	if cardEnabled {
		if err := validateAnywayPaymentLink(ctx, payload.Data.PaymentLinks, card); err != nil {
			return err
		}
		if err := rememberAnywayLinkID(seenIDs, card.PaymentLinkID); err != nil {
			return err
		}
		for _, preset := range config.CardPresets {
			if _, exists := seenIDs[strings.TrimSpace(preset.PaymentLinkID)]; exists {
				continue
			}
			if err := validateAnywayPaymentLink(ctx, payload.Data.PaymentLinks, preset); err != nil {
				return err
			}
			if err := rememberAnywayLinkID(seenIDs, preset.PaymentLinkID); err != nil {
				return err
			}
		}
	}
	if config.CryptoEnabled {
		crypto, _ := config.PaymentLinkForMethod(setting.AnywayPaymentMethodCrypto)
		if cardEnabled && (crypto.PaymentLinkID == card.PaymentLinkID || crypto.PaymentLink == card.PaymentLink) {
			return errors.New("Anyway card and crypto payment links must be distinct")
		}
		if strings.TrimSpace(crypto.Provider) == "" || strings.EqualFold(crypto.Provider, "STRIPE") {
			return errors.New("Anyway crypto provider must identify a non-card payment provider")
		}
		if err := validateAnywayPaymentLink(ctx, payload.Data.PaymentLinks, crypto); err != nil {
			return err
		}
		if err := rememberAnywayLinkID(seenIDs, crypto.PaymentLinkID); err != nil {
			return err
		}
		for _, preset := range config.CryptoPresets {
			if _, exists := seenIDs[strings.TrimSpace(preset.PaymentLinkID)]; exists {
				continue
			}
			if err := validateAnywayPaymentLink(ctx, payload.Data.PaymentLinks, preset); err != nil {
				return err
			}
			if err := rememberAnywayLinkID(seenIDs, preset.PaymentLinkID); err != nil {
				return err
			}
		}
	}
	return nil
}

func rememberAnywayLinkID(seen map[string]struct{}, linkID string) error {
	linkID = strings.TrimSpace(linkID)
	if linkID == "" {
		return nil
	}
	if _, exists := seen[linkID]; exists {
		return errors.New("Anyway payment links must be distinct")
	}
	seen[linkID] = struct{}{}
	return nil
}

func validateAnywayPaymentLink(ctx context.Context, links []anywayProductPaymentLink, configured setting.AnywayPaymentLinkConfiguration) error {
	if strings.TrimSpace(configured.PaymentLinkID) == "" || strings.TrimSpace(configured.PaymentLink) == "" {
		return fmt.Errorf("Anyway %s payment link is incomplete", configured.Method)
	}
	parsedLink, err := url.Parse(configured.PaymentLink)
	if err != nil || !isAllowedAnywayPaymentLink(parsedLink) {
		return fmt.Errorf("Anyway %s payment link is invalid", configured.Method)
	}
	if strings.EqualFold(parsedLink.Hostname(), "app.anyway.sh") &&
		strings.TrimSuffix(parsedLink.Path, "/") != "/pay/"+configured.PaymentLinkID {
		return fmt.Errorf("Anyway %s payment link does not match its link id", configured.Method)
	}
	matchingLinks := 0
	for _, link := range links {
		if !anywayPaymentLinkCurrencyAllowed(configured.Method, link.Currency) || !link.IsActive ||
			!strings.EqualFold(link.PricingType, "ONE_TIME") || link.FlexibleAmount != configured.FlexibleAmount {
			continue
		}
		if configured.FlexibleAmount {
			if link.Amount != nil && *link.Amount != 0 {
				continue
			}
		} else if link.Amount == nil || !anywayAmountMatches(link.Amount, anywayExpectedAmountUSD(configured)) {
			continue
		}
		if anywayPaymentLinkID(link) != configured.PaymentLinkID {
			continue
		}
		if link.PaymentLinkURL != "" && link.PaymentLinkURL != configured.PaymentLink {
			return fmt.Errorf("Anyway %s payment link does not match the configured URL", configured.Method)
		}
		if link.Provider != "" && !strings.EqualFold(link.Provider, configured.Provider) {
			return fmt.Errorf("Anyway %s payment link provider mismatch", configured.Method)
		}
		if configured.Method == setting.AnywayPaymentMethodCrypto && link.Provider == "" {
			return errors.New("Anyway crypto payment link did not expose its provider")
		}
		matchingLinks++
	}
	if matchingLinks != 1 {
		mode := anywayLinkModeLabel(configured)
		if configured.Method == setting.AnywayPaymentMethodCard {
			return fmt.Errorf("Anyway product must expose exactly one active %s payment link, got %d", mode, matchingLinks)
		}
		return fmt.Errorf("Anyway product must expose exactly one active %s %s payment link, got %d", configured.Method, mode, matchingLinks)
	}
	if err := probeAnywayPaymentLink(ctx, configured.PaymentLink); err != nil {
		return fmt.Errorf("Anyway %s payment link probe failed: %w", configured.Method, err)
	}
	return nil
}

func anywayPaymentLinkID(link anywayProductPaymentLink) string {
	if id := strings.TrimSpace(link.LinkID); id != "" {
		return id
	}
	return strings.TrimSpace(link.PricingID)
}

func anywayExpectedAmountUSD(configured setting.AnywayPaymentLinkConfiguration) float64 {
	if configured.AmountUSD > 0 {
		return configured.AmountUSD
	}
	return 10
}

func anywayAmountMatches(amount *float64, expected float64) bool {
	if amount == nil {
		return false
	}
	return math.Abs(*amount-expected) < 0.001
}

func anywayLinkModeLabel(configured setting.AnywayPaymentLinkConfiguration) string {
	if configured.FlexibleAmount {
		if configured.Method == setting.AnywayPaymentMethodCrypto {
			return "flexible USDC"
		}
		return "flexible USD"
	}
	amount := anywayExpectedAmountUSD(configured)
	unit := "USD"
	if configured.Method == setting.AnywayPaymentMethodCrypto {
		unit = "USDC"
	}
	return fmt.Sprintf("fixed %.0f %s", amount, unit)
}

func anywayPaymentLinkCurrencyAllowed(method, currency string) bool {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if method == setting.AnywayPaymentMethodCrypto {
		return currency == "USDC" || currency == "USD"
	}
	return currency == "USD"
}

// AnywayWalletCurrency maps a verified Anyway order currency onto the global
// USD wallet. USDC is accepted 1:1 for crypto only; other assets stay distinct.
func AnywayWalletCurrency(method, orderCurrency string) string {
	currency := strings.ToUpper(strings.TrimSpace(orderCurrency))
	if method == setting.AnywayPaymentMethodCrypto && currency == "USDC" {
		return "USD"
	}
	return currency
}

func IsGlobalAnywayConfigured() bool {
	return IsGlobalAnywayConfigurationReady(setting.GetGlobalAnywayConfiguration())
}

func IsGlobalAnywayConfigurationReady(config setting.GlobalAnywayConfiguration) bool {
	if !config.Enabled || strings.TrimSpace(config.MerchantAPIKey) == "" ||
		strings.TrimSpace(config.ProductID) == "" {
		return false
	}
	if !config.CardEnabled && !config.CryptoEnabled {
		return false
	}
	if config.CardEnabled && (strings.TrimSpace(config.PaymentLinkID) == "" ||
		strings.TrimSpace(config.PaymentLink) == "") {
		return false
	}
	return !config.CryptoEnabled || config.CryptoConfigurationComplete()
}

func AnywayCheckoutURL(paymentLink string, referenceID string, userID int, source string, intendedAmount string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(paymentLink))
	if err != nil || !isAllowedAnywayPaymentLink(parsed) {
		return "", errors.New("invalid Anyway payment link")
	}
	if strings.TrimSpace(referenceID) == "" || userID <= 0 {
		return "", errors.New("invalid Anyway checkout reference")
	}
	query := parsed.Query()
	query.Set("merchant_reference", referenceID)
	query.Set("user_id", strconv.Itoa(userID))
	if source = strings.TrimSpace(source); source != "" {
		query.Set("source", source)
	}
	// Correlation metadata only: the hosted checkout still owns the amount
	// the buyer confirms, and settlement stays authoritative.
	if intendedAmount = strings.TrimSpace(intendedAmount); intendedAmount != "" {
		query.Set("intended_amount", intendedAmount)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func isAllowedAnywayPaymentLink(parsed *url.URL) bool {
	if parsed == nil || parsed.Scheme != "https" || parsed.User != nil || strings.TrimSpace(parsed.Path) == "" || parsed.Path == "/" {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "app.anyway.sh", "pay.anyway.sh", "checkout.anyway.sh":
		return true
	default:
		return false
	}
}

func GetAnywayOrder(orderID string) (AnywayOrder, error) {
	return GetAnywayOrderWithConfiguration(orderID, setting.GetGlobalAnywayConfiguration())
}

func GetAnywayOrderWithConfiguration(orderID string, config setting.GlobalAnywayConfiguration) (AnywayOrder, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" || strings.TrimSpace(config.MerchantAPIKey) == "" {
		return AnywayOrder{}, errors.New("Anyway order lookup is not configured")
	}
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(anywayMerchantAPIBaseURL, "/")+"/v1/orders/"+url.PathEscape(orderID), nil)
	if err != nil {
		return AnywayOrder{}, err
	}
	request.Header.Set("X-API-Key", config.MerchantAPIKey)
	response, err := anywayHTTPClient.Do(request)
	if err != nil {
		return AnywayOrder{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return AnywayOrder{}, err
	}
	if response.StatusCode != http.StatusOK {
		return AnywayOrder{}, fmt.Errorf("Anyway order lookup returned %d", response.StatusCode)
	}
	var payload anywayOrderResponse
	if err := common.Unmarshal(body, &payload); err != nil {
		return AnywayOrder{}, err
	}
	if !payload.Success || payload.Data.OrderID == "" {
		return AnywayOrder{}, errors.New("Anyway order lookup returned an invalid response")
	}
	return payload.Data, nil
}

func VerifyAnywayWebhook(headers http.Header, rawBody []byte, now time.Time) error {
	webhookID := strings.TrimSpace(headers.Get("webhook-id"))
	timestamp := strings.TrimSpace(headers.Get("webhook-timestamp"))
	signatureHeader := strings.TrimSpace(headers.Get("webhook-signature"))
	if webhookID == "" || timestamp == "" || signatureHeader == "" {
		return errors.New("missing Anyway webhook headers")
	}
	timestampSeconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || absDuration(now.Sub(time.Unix(timestampSeconds, 0))) > anywayWebhookTolerance {
		return errors.New("stale Anyway webhook timestamp")
	}
	keys, err := loadAnywaySigningKeys(now)
	if err != nil {
		return err
	}
	signedContent := append([]byte(webhookID+"."+timestamp+"."), rawBody...)
	for _, item := range strings.Fields(signatureHeader) {
		version, encoded, ok := strings.Cut(item, ",")
		if !ok || version != "v1a" || encoded == "" {
			continue
		}
		signature, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if decodeErr != nil {
			continue
		}
		for _, key := range keys {
			if ed25519.Verify(key, signedContent, signature) {
				return nil
			}
		}
	}
	return errors.New("invalid Anyway webhook signature")
}

func loadAnywaySigningKeys(now time.Time) ([]ed25519.PublicKey, error) {
	anywayKeyCache.Lock()
	defer anywayKeyCache.Unlock()
	if len(anywayKeyCache.keys) > 0 && now.Before(anywayKeyCache.expiresAt) {
		return append([]ed25519.PublicKey(nil), anywayKeyCache.keys...), nil
	}
	request, err := http.NewRequest(http.MethodGet, anywaySigningKeyURL, nil)
	if err != nil {
		return nil, err
	}
	response, err := anywayHTTPClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Anyway signing key endpoint returned %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var payload anywaySigningKeyResponse
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	keys := make([]ed25519.PublicKey, 0, len(payload.Keys))
	for _, jwk := range payload.Keys {
		if jwk.KTY != "OKP" || jwk.CRV != "Ed25519" || jwk.Alg != "EdDSA" {
			continue
		}
		decoded, decodeErr := base64.RawURLEncoding.DecodeString(jwk.X)
		if decodeErr == nil && len(decoded) == ed25519.PublicKeySize {
			keys = append(keys, ed25519.PublicKey(decoded))
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("Anyway signing key response contains no supported key")
	}
	anywayKeyCache.keys = keys
	anywayKeyCache.expiresAt = now.Add(time.Hour)
	return append([]ed25519.PublicKey(nil), keys...), nil
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}
