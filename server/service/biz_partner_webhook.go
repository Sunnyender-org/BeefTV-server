package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

type BizPartnerWebhookPayload struct {
	EventID       string  `json:"event_id"`
	Event         string  `json:"event"`
	Partner       string  `json:"partner"`
	UID           string  `json:"uid"`
	TradeNo       string  `json:"trade_no"`
	AmountCNY     float64 `json:"amount_cny"`
	Credits       int64   `json:"credits"`
	PaymentMethod string  `json:"payment_method"`
	ExpiresAt     int64   `json:"expires_at"`
	PaidAt        int64   `json:"paid_at"`
}

var (
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	thisNetV4   = netip.MustParsePrefix("0.0.0.0/8")
)

func isRestrictedWebhookIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() && (cgnatPrefix.Contains(addr) || thisNetV4.Contains(addr)) {
		return true
	}
	return false
}

func allowUnsafeTestWebhook() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_BIZ_ALLOW_UNSAFE_TEST_WEBHOOK")), "true")
}

// ValidateBizPartnerWebhookURL validates a partner webhook URL on save and before delivery.
func ValidateBizPartnerWebhookURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid webhook url")
	}
	unsafeTest := allowUnsafeTestWebhook()
	if parsed.Scheme != "https" && !(unsafeTest && parsed.Scheme == "http") {
		return nil, fmt.Errorf("webhook url must use https")
	}
	host := parsed.Hostname()
	if !unsafeTest {
		ips, err := net.LookupIP(host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("webhook host lookup failed")
		}
		for _, ip := range ips {
			if isRestrictedWebhookIP(ip) {
				return nil, fmt.Errorf("webhook host resolves to restricted IP")
			}
		}
	}
	return parsed, nil
}

func newHardenedWebhookClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("webhook dns lookup failed")
			}
			unsafeTest := allowUnsafeTestWebhook()
			var allowed net.IP
			for _, candidate := range ips {
				if !unsafeTest && isRestrictedWebhookIP(candidate.IP) {
					return nil, fmt.Errorf("webhook target resolves to restricted IP")
				}
				if allowed == nil {
					allowed = candidate.IP
				}
			}
			if allowed == nil {
				return nil, fmt.Errorf("no valid webhook ip")
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(allowed.String(), port))
		},
		MaxIdleConns:        16,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var bizPartnerWebhookClient = newHardenedWebhookClient()

// SignBizPartnerWebhook computes "sha256=" + hex(HMAC-SHA256(secret, timestamp + "." + body)).
func SignBizPartnerWebhook(secret string, timestamp int64, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// NotifyBizPartnerTopUpSucceeded asynchronously delivers a signed webhook
// notification to the partner's configured webhook_url when a partner user's
// top-up completes (epay, card, or manual).
func NotifyBizPartnerTopUpSucceeded(topUp *model.TopUp, quotaAdded int64) {
	if !common.IsBizEdition() || topUp == nil || topUp.UserId <= 0 || quotaAdded <= 0 {
		return
	}
	identity, err := model.GetBizPartnerIdentityByUserID(topUp.UserId)
	if err != nil || identity == nil {
		return
	}
	partner, err := model.GetBizPartnerByCode(identity.PartnerCode)
	if err != nil || partner == nil || strings.TrimSpace(partner.WebhookURL) == "" {
		return
	}
	paidAt := topUp.CompleteTime
	if paidAt <= 0 {
		paidAt = time.Now().Unix()
	}
	cnyVal := topUp.Money
	if common.QuotaPerUnit > 0 {
		cnyVal, _ = decimal.NewFromInt(quotaAdded).Div(decimal.NewFromFloat(common.QuotaPerUnit)).Round(2).Float64()
	}
	payload := BizPartnerWebhookPayload{
		EventID:       "topup:" + topUp.TradeNo,
		Event:         "topup.succeeded",
		Partner:       partner.Code,
		UID:           identity.ExternalUID,
		TradeNo:       topUp.TradeNo,
		AmountCNY:     cnyVal,
		Credits:       common.QuotaToBizCredits(quotaAdded),
		PaymentMethod: topUp.PaymentMethod,
		ExpiresAt:     common.NextMonthEndShanghai(time.Unix(paidAt, 0)),
		PaidAt:        paidAt,
	}
	go deliverBizPartnerWebhook(partner.WebhookURL, partner.SigningSecret, payload)
}

func deliverBizPartnerWebhook(targetURL, secret string, payload BizPartnerWebhookPayload) {
	if _, err := ValidateBizPartnerWebhookURL(targetURL); err != nil {
		common.SysError(fmt.Sprintf("biz partner webhook blocked partner=%s err=%v", payload.Partner, err))
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	backoffs := []time.Duration{0, 2 * time.Second, 8 * time.Second}
	for attempt, wait := range backoffs {
		if wait > 0 {
			time.Sleep(wait)
		}
		ts := time.Now().Unix()
		sig := SignBizPartnerWebhook(secret, ts, raw)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
		if reqErr != nil {
			cancel()
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-BeefTV-Event", payload.Event)
		req.Header.Set("X-BeefTV-Partner", payload.Partner)
		req.Header.Set("X-BeefTV-Timestamp", strconv.FormatInt(ts, 10))
		req.Header.Set("X-BeefTV-Signature", sig)
		resp, doErr := bizPartnerWebhookClient.Do(req)
		cancel()
		if doErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return
			}
			common.SysError(fmt.Sprintf("biz partner webhook non-2xx attempt=%d partner=%s status=%d", attempt+1, payload.Partner, resp.StatusCode))
		} else {
			common.SysError(fmt.Sprintf("biz partner webhook error attempt=%d partner=%s err=%v", attempt+1, payload.Partner, doErr))
		}
	}
}
