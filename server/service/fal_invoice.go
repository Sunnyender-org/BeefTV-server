package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var ErrFalInvoicePending = errors.New("fal invoice is not yet available")
var ErrFalInvoiceAccess = errors.New("fal billing key lacks invoice access")

// Billing keys are configured per channel so unrelated supplier accounts cannot
// accidentally be used for settlement. They are never sent to clients.
func FalBillingKey(channelID int) string {
	if channelID <= 0 {
		return ""
	}
	if key := os.Getenv("FAL_BILLING_KEY_" + strconv.Itoa(channelID)); key != "" {
		return key
	}
	dir := os.Getenv("FAL_BILLING_KEY_DIR")
	if dir == "" {
		dir = "/run/secrets/fal-billing"
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()
	name := strconv.Itoa(channelID) + ".key"
	stat, err := root.Lstat(name)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 {
		return ""
	}
	return readFalBillingSecret(root, name, stat)
}

func readFalBillingSecret(root *os.Root, name string, checked os.FileInfo) string {
	file, err := root.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(checked, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0077 != 0 {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil || len(data) > 8192 {
		return ""
	}
	key := strings.TrimSpace(string(data))
	if strings.ContainsAny(key, "\r\n\t ") {
		return ""
	}
	return key
}

func CheckFalInvoiceAccess(ctx context.Context, client *http.Client, key, inferenceKey string) error {
	if err := checkFalBillingWorkspace(ctx, client, "https://api.fal.ai/v1/keys", key, inferenceKey); err != nil {
		return err
	}
	_, err := ReadFalInvoice(ctx, client, key, "00000000-0000-0000-0000-000000000000", time.Now())
	if errors.Is(err, ErrFalInvoicePending) {
		return nil
	}
	return err
}

func checkFalBillingWorkspace(ctx context.Context, client *http.Client, endpoint, key, inferenceKey string) error {
	id, _, ok := strings.Cut(inferenceKey, ":")
	if key == "" || !ok || id == "" || client == nil {
		return ErrFalInvoiceAccess
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	copyClient := *client
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	query := url.Values{"limit": {"100"}}
	seen := map[string]bool{}
	for page := 0; page < 10; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
		if err != nil {
			return ErrFalInvoiceAccess
		}
		req.Header.Set("Authorization", "Key "+key)
		response, err := copyClient.Do(req)
		if err != nil {
			return ErrFalInvoiceAccess
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
		_ = response.Body.Close()
		if response.StatusCode != 200 || err != nil || len(data) > 2<<20 {
			return ErrFalInvoiceAccess
		}
		var result struct {
			Keys []struct {
				ID string `json:"key_id"`
			} `json:"keys"`
			HasMore    bool    `json:"has_more"`
			NextCursor *string `json:"next_cursor"`
		}
		if common.Unmarshal(data, &result) != nil {
			return ErrFalInvoiceAccess
		}
		for _, k := range result.Keys {
			if k.ID == id {
				return nil
			}
		}
		if !result.HasMore {
			return ErrFalInvoiceAccess
		}
		if result.NextCursor == nil || *result.NextCursor == "" || seen[*result.NextCursor] {
			return ErrFalInvoiceAccess
		}
		query.Set("cursor", *result.NextCursor)
		seen[*result.NextCursor] = true
	}
	return ErrFalInvoiceAccess
}

type FalInvoice struct {
	NanoUSD int64
	Rows    int
}

type falInvoiceEvent struct {
	RequestID   string   `json:"request_id"`
	CostNanoUSD *int64   `json:"cost_estimate_nano_usd"`
	CostUSD     *float64 `json:"cost_total"`
}

type falInvoicePage struct {
	Events     []falInvoiceEvent `json:"billing_events"`
	NextCursor *string           `json:"next_cursor"`
	HasMore    bool              `json:"has_more"`
}

// ReadFalInvoice reads provider money, never an inference timer or client usage.
// A missing invoice is pending, including when the generated file already exists.
func ReadFalInvoice(ctx context.Context, client *http.Client, key, requestID string, submittedAt time.Time) (FalInvoice, error) {
	return readFalInvoice(ctx, client, "https://api.fal.ai/v1/models/billing-events", key, requestID, submittedAt)
}

func readFalInvoice(ctx context.Context, client *http.Client, endpoint, key, requestID string, submittedAt time.Time) (FalInvoice, error) {
	if key == "" || requestID == "" || client == nil {
		return FalInvoice{}, ErrFalInvoiceAccess
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	boundedClient := *client
	boundedClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	query := url.Values{"request_id": {requestID}, "limit": {"100"}, "source": {"billed"}}
	if !submittedAt.IsZero() {
		query.Set("start", submittedAt.Add(-time.Minute).UTC().Format(time.RFC3339))
	}
	var total FalInvoice
	seenCursors := map[string]bool{}
	for page := 0; page < 10; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
		if err != nil {
			return FalInvoice{}, fmt.Errorf("invalid fal billing endpoint")
		}
		req.Header.Set("Authorization", "Key "+key)
		resp, err := boundedClient.Do(req)
		if err != nil {
			return FalInvoice{}, fmt.Errorf("fal invoice query failed")
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			return FalInvoice{}, ErrFalInvoiceAccess
		}
		if resp.StatusCode != http.StatusOK || readErr != nil || len(data) > 2<<20 {
			return FalInvoice{}, fmt.Errorf("fal invoice query unavailable")
		}
		var result falInvoicePage
		if common.Unmarshal(data, &result) != nil {
			return FalInvoice{}, fmt.Errorf("invalid fal invoice response")
		}
		for _, event := range result.Events {
			if event.RequestID != requestID {
				return FalInvoice{}, fmt.Errorf("fal invoice identity mismatch")
			}
			var amount int64
			if event.CostNanoUSD != nil {
				amount = *event.CostNanoUSD
			} else if event.CostUSD != nil && !math.IsNaN(*event.CostUSD) && !math.IsInf(*event.CostUSD, 0) && *event.CostUSD >= 0 && *event.CostUSD < 1e8 {
				amount = int64(math.Round(*event.CostUSD * 1e9))
			} else {
				return FalInvoice{}, fmt.Errorf("fal invoice has no monetary cost")
			}
			if amount < 0 || amount > 1e17 || total.NanoUSD > 1e17-amount {
				return FalInvoice{}, fmt.Errorf("fal invoice cost is outside supported limits")
			}
			if event.CostUSD != nil && (math.IsNaN(*event.CostUSD) || math.IsInf(*event.CostUSD, 0) || *event.CostUSD < 0 || math.Abs(float64(amount)/1e9-*event.CostUSD) > 1e-8) {
				return FalInvoice{}, fmt.Errorf("fal invoice monetary fields disagree")
			}
			total.NanoUSD += amount
			total.Rows++
		}
		if !result.HasMore {
			if total.Rows == 0 {
				return FalInvoice{}, ErrFalInvoicePending
			}
			return total, nil
		}
		if result.NextCursor == nil || *result.NextCursor == "" || seenCursors[*result.NextCursor] {
			return FalInvoice{}, fmt.Errorf("fal invoice pagination did not complete")
		}
		seenCursors[*result.NextCursor] = true
		query.Set("cursor", *result.NextCursor)
	}
	return FalInvoice{}, fmt.Errorf("fal invoice pagination exceeded its limit")
}

func (invoice FalInvoice) SellCNY(frozenUSDCNY, markup float64) (float64, error) {
	if invoice.Rows < 1 || invoice.NanoUSD < 0 || frozenUSDCNY < 5 || frozenUSDCNY > 10 || math.IsNaN(frozenUSDCNY) || math.IsInf(frozenUSDCNY, 0) || (markup != 1.5 && markup != 2) {
		return 0, fmt.Errorf("invalid fal invoice pricing snapshot")
	}
	return float64(invoice.NanoUSD) / 1e9 * frozenUSDCNY * markup, nil
}
