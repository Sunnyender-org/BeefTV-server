package service

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/gin-gonic/gin"
)

const (
	MediaTaskWebhookContextKey = "managed_media_webhook"

	mediaWebhookMaxURLLength      = 2048
	mediaWebhookMinSecretLength   = 16
	mediaWebhookMaxSecretLength   = 256
	mediaWebhookSecretEncPrefix   = "enc:v1:"
	mediaWebhookSecretPlainPrefix = "plain:v1:"
	mediaWebhookUserAgent         = "Media-Webhook/1.0"
	mediaWebhookHTTPTimeout       = 10 * time.Second
	mediaWebhookDrainLimit        = 4096
	mediaWebhookCleanupInterval   = int64(3600)
)

var (
	mediaWebhookWakeCh      = make(chan struct{}, 1)
	mediaWebhookNetworkMu   sync.RWMutex
	mediaWebhookNetwork     imagefetch.Network
	mediaWebhookNow         = time.Now
	mediaWebhookLastCleanup atomic.Int64
)

// SetMediaWebhookNetworkForTest overrides outbound webhook network dialing in tests.
func SetMediaWebhookNetworkForTest(network imagefetch.Network) func() {
	return setMediaWebhookNetworkForTest(network)
}

func setMediaWebhookNetworkForTest(network imagefetch.Network) func() {
	mediaWebhookNetworkMu.Lock()
	prev := mediaWebhookNetwork
	mediaWebhookNetwork = network
	mediaWebhookNetworkMu.Unlock()
	return func() {
		mediaWebhookNetworkMu.Lock()
		mediaWebhookNetwork = prev
		mediaWebhookNetworkMu.Unlock()
	}
}

func currentMediaWebhookNetwork() imagefetch.Network {
	mediaWebhookNetworkMu.RLock()
	netCfg := mediaWebhookNetwork
	mediaWebhookNetworkMu.RUnlock()
	return netCfg
}

// ValidateMediaWebhookConfig performs pre-auth syntactic and literal-IP SSRF
// validation without making any outbound network or DNS calls.
func ValidateMediaWebhookConfig(cfg *dto.MediaTaskWebhook) error {
	if cfg == nil {
		return nil
	}
	rawURL := strings.TrimSpace(cfg.URL)
	if rawURL == "" || len(rawURL) > mediaWebhookMaxURLLength {
		return errors.New("webhook url must be a valid HTTPS URL up to 2048 characters")
	}
	for _, b := range []byte(rawURL) {
		if b <= 0x20 || b >= 0x7f {
			return errors.New("webhook url contains invalid characters")
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return errors.New("webhook url must use https without userinfo or fragment")
	}
	if port := u.Port(); port != "" && port != "443" {
		return errors.New("webhook url must use default HTTPS port 443")
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" || host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".home.arpa") {
		return errors.New("webhook host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !imagefetch.IsPublicIP(ip) {
			return errors.New("webhook host must be a public IP or domain")
		}
	} else {
		if !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
			return errors.New("webhook host must be a public domain name")
		}
	}

	secret := cfg.Secret
	if len(secret) < mediaWebhookMinSecretLength || len(secret) > mediaWebhookMaxSecretLength {
		return errors.New("webhook secret must be 16-256 printable ASCII characters")
	}
	for _, b := range []byte(secret) {
		if b < 0x21 || b > 0x7e {
			return errors.New("webhook secret must be 16-256 printable ASCII characters")
		}
	}
	return nil
}

func MediaTaskWebhookFromContext(c *gin.Context) *dto.MediaTaskWebhook {
	if c == nil {
		return nil
	}
	raw, exists := c.Get(MediaTaskWebhookContextKey)
	if !exists || raw == nil {
		return nil
	}
	cfg, _ := raw.(*dto.MediaTaskWebhook)
	return cfg
}

func mediaWebhookCipherKey() []byte {
	sum := sha256.Sum256([]byte("media-webhook-secret-v1:" + common.CryptoSecret))
	return sum[:]
}

func sealMediaWebhookSecret(plain string) (string, error) {
	if plain == "" {
		return "", errors.New("empty webhook secret")
	}
	if !common.CryptoSecretConfigured {
		return mediaWebhookSecretPlainPrefix + plain, nil
	}
	block, err := aes.NewCipher(mediaWebhookCipherKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return mediaWebhookSecretEncPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func openMediaWebhookSecret(stored string) (string, error) {
	if stored == "" {
		return "", errors.New("missing webhook secret")
	}
	if strings.HasPrefix(stored, mediaWebhookSecretPlainPrefix) {
		plain := strings.TrimPrefix(stored, mediaWebhookSecretPlainPrefix)
		if plain == "" {
			return "", errors.New("missing webhook secret")
		}
		return plain, nil
	}
	if !strings.HasPrefix(stored, mediaWebhookSecretEncPrefix) {
		return stored, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, mediaWebhookSecretEncPrefix))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(mediaWebhookCipherKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonceSize := gcm.NonceSize()
	if len(raw) <= nonceSize {
		return "", errors.New("invalid encrypted webhook secret")
	}
	plain, err := gcm.Open(nil, raw[:nonceSize], raw[nonceSize:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// SignMediaWebhookPayload returns the v1 HMAC-SHA256 signature header value:
// "v1=" + hex(HMAC-SHA256(secret, "<timestamp>.<rawBody>")).
func SignMediaWebhookPayload(secret string, timestamp int64, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

func StageMediaWebhookFromContext(ctx context.Context, c *gin.Context, mediaType, taskRef string) (string, error) {
	cfg := MediaTaskWebhookFromContext(c)
	if cfg == nil {
		return "", nil
	}
	caller := MediaTaskCallerFromContext(c)
	if caller.UserID <= 0 || caller.TokenID <= 0 || strings.TrimSpace(taskRef) == "" {
		return "", errors.New("invalid media webhook caller")
	}
	sealed, err := sealMediaWebhookSecret(cfg.Secret)
	if err != nil {
		return "", err
	}
	subKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, mediaType, taskRef)
	row := &model.MediaWebhookDelivery{
		SubmissionKey: subKey,
		UserID:        caller.UserID,
		TokenID:       caller.TokenID,
		Market:        caller.Market,
		TaskRef:       taskRef,
		MediaType:     mediaType,
		Lang:          caller.Lang,
		WebhookURL:    strings.TrimSpace(cfg.URL),
		WebhookSecret: sealed,
	}
	if err := model.StageMediaWebhookDelivery(ctx, row); err != nil {
		return "", err
	}
	return subKey, nil
}

func ActivateMediaWebhook(ctx context.Context, submissionKey string) error {
	if submissionKey == "" {
		return nil
	}
	err := model.ActivateMediaWebhookDelivery(ctx, submissionKey, mediaWebhookNow().Unix())
	if err == nil {
		NotifyMediaWebhookWorker()
	}
	return err
}

// NotifyMediaWebhookWorker nudges the master webhook worker loop without blocking.
func NotifyMediaWebhookWorker() {
	select {
	case mediaWebhookWakeCh <- struct{}{}:
	default:
	}
}

func startMediaWebhookWorkers(ctx context.Context, wg *sync.WaitGroup) {
	if !common.CryptoSecretConfigured {
		common.SysLog("media webhook worker started without CRYPTO_SECRET; webhook signing secrets will not be encrypted at rest")
	}
	count := common.GetEnvOrDefault("MEDIA_WEBHOOK_CONCURRENCY", 4)
	if count < 1 {
		count = 1
	}
	if count > 8 {
		count = 8
	}
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mediaWebhookWorkerLoop(ctx)
		}()
	}
}

func StartMediaWebhookWorker() func() {
	if !common.IsMasterNode {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	startMediaWebhookWorkers(ctx, &wg)
	return func() {
		cancel()
		wg.Wait()
	}
}

func maybeCleanupTerminalMediaWebhooks(ctx context.Context, now int64) {
	if model.DB == nil {
		return
	}
	last := mediaWebhookLastCleanup.Load()
	if now-last < mediaWebhookCleanupInterval {
		return
	}
	if !mediaWebhookLastCleanup.CompareAndSwap(last, now) {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, _ = model.CleanupTerminalMediaWebhookDeliveries(model.DB.WithContext(cleanupCtx), now-model.MediaWebhookTerminalRetentionSec, 200)
}

func mediaWebhookWorkerLoop(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-mediaWebhookWakeCh:
		case <-ticker.C:
		}
		maybeCleanupTerminalMediaWebhooks(ctx, mediaWebhookNow().Unix())
		for i := 0; i < 16; i++ {
			if ctx.Err() != nil {
				return
			}
			job, err := model.ClaimDueMediaWebhookDelivery(model.DB.WithContext(ctx), mediaWebhookNow().Unix())
			if err != nil {
				common.SysLog("media webhook claim failed")
				break
			}
			if job == nil {
				break
			}
			processMediaWebhookDelivery(ctx, job)
		}
	}
}

func mediaWebhookDeferDelay(ageSeconds int64) int64 {
	switch {
	case ageSeconds < 120:
		return 3
	case ageSeconds < 900:
		return 5
	default:
		return 15
	}
}

func processMediaWebhookDelivery(ctx context.Context, row *model.MediaWebhookDelivery) {
	if row == nil || model.DB == nil {
		return
	}
	now := mediaWebhookNow().Unix()
	finish := func(fn func(context.Context) error) {
		finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := fn(finishCtx); err != nil {
			common.SysLog(fmt.Sprintf("media webhook persist failed id=%d", row.ID))
		}
	}

	desktopManaged, desktopErr := model.IsBeefTVManagedToken(row.TokenID, row.UserID)
	if desktopErr != nil {
		if now-row.CreatedAt >= model.MediaWebhookMaxLifetimeSeconds {
			finish(func(fctx context.Context) error {
				return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "delivery_expired", "", true, now)
			})
			return
		}
		finish(func(fctx context.Context) error {
			return model.DeferMediaWebhookDelivery(model.DB.WithContext(fctx), row, now+15, now)
		})
		return
	}
	caller := MediaTaskCaller{
		UserID:         row.UserID,
		TokenID:        row.TokenID,
		Market:         row.Market,
		DesktopManaged: desktopManaged,
		Lang:           row.Lang,
	}
	resolveCtx, resolveCancel := context.WithTimeout(ctx, 15*time.Second)
	projection, err := ResolveManagedTask(resolveCtx, caller, row.TaskRef, row.MediaType)
	resolveCancel()
	if err != nil {
		if errors.Is(err, ErrMediaTaskNotFound) {
			if now-row.CreatedAt < 60 {
				finish(func(fctx context.Context) error {
					return model.DeferMediaWebhookDelivery(model.DB.WithContext(fctx), row, now+10, now)
				})
				return
			}
			finish(func(fctx context.Context) error {
				return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "task_not_found", "", true, now)
			})
			return
		}
		if now-row.CreatedAt >= model.MediaWebhookMaxLifetimeSeconds {
			finish(func(fctx context.Context) error {
				return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "delivery_expired", "", true, now)
			})
			return
		}
		finish(func(fctx context.Context) error {
			return model.DeferMediaWebhookDelivery(model.DB.WithContext(fctx), row, now+15, now)
		})
		return
	}

	var event string
	switch projection.Status {
	case "completed":
		event = "media.task.completed"
	case "failed":
		event = "media.task.failed"
	case "unknown":
		stillReconciling := projection.ReconcileDeadline > now || (projection.ReconcilePending && projection.ReconcileDeadline == 0)
		if stillReconciling && now-row.CreatedAt < model.MediaWebhookMaxLifetimeSeconds {
			delay := int64(15)
			if projection.ReconcileDeadline > now {
				delay = min(int64(15), projection.ReconcileDeadline-now)
				if delay < 3 {
					delay = 3
				}
			}
			finish(func(fctx context.Context) error {
				return model.DeferMediaWebhookDelivery(model.DB.WithContext(fctx), row, now+delay, now)
			})
			return
		}
		event = "media.task.unknown"
	default:
		if now-row.CreatedAt >= model.MediaWebhookMaxLifetimeSeconds {
			finish(func(fctx context.Context) error {
				return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "task_timeout", "", true, now)
			})
			return
		}
		delay := mediaWebhookDeferDelay(now - row.CreatedAt)
		finish(func(fctx context.Context) error {
			return model.DeferMediaWebhookDelivery(model.DB.WithContext(fctx), row, now+delay, now)
		})
		return
	}

	secret, err := openMediaWebhookSecret(row.WebhookSecret)
	if err != nil {
		finish(func(fctx context.Context) error {
			return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "secret_unavailable", event, true, now)
		})
		return
	}
	if err := ValidateMediaWebhookConfig(&dto.MediaTaskWebhook{URL: row.WebhookURL, Secret: secret}); err != nil {
		finish(func(fctx context.Context) error {
			return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "webhook_url_blocked", event, true, now)
		})
		return
	}

	payload := dto.MediaTaskWebhookEvent{
		ID:        row.EventID,
		Event:     event,
		CreatedAt: now,
		TaskRef:   row.TaskRef,
		MediaType: projection.MediaType,
		Data:      projection,
	}
	body, err := common.Marshal(payload)
	if err != nil {
		finish(func(fctx context.Context) error {
			return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, 0, "marshal_error", event, true, now)
		})
		return
	}

	attemptCtx, attemptCancel := context.WithTimeout(ctx, mediaWebhookHTTPTimeout)
	httpStatus, errCode, permanent := deliverMediaWebhookHTTP(attemptCtx, row.WebhookURL, secret, row.EventID, event, now, row.Attempts+1, body)
	attemptCancel()

	doneNow := mediaWebhookNow().Unix()
	if errCode == "" {
		finish(func(fctx context.Context) error {
			return model.MarkMediaWebhookDelivered(model.DB.WithContext(fctx), row, httpStatus, event, doneNow)
		})
		return
	}
	finish(func(fctx context.Context) error {
		return model.RetryOrFailMediaWebhookDelivery(model.DB.WithContext(fctx), row, httpStatus, errCode, event, permanent, doneNow)
	})
}

func deliverMediaWebhookHTTP(ctx context.Context, rawURL, secret, eventID, event string, timestamp int64, attempt int, body []byte) (statusCode int, errCode string, permanent bool) {
	netCfg := currentMediaWebhookNetwork()
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(dialCtx context.Context, networkName, address string) (net.Conn, error) {
			return imagefetch.DialPublicHTTPS(dialCtx, networkName, address, netCfg)
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
	}
	if netCfg.TLSClientConfig != nil {
		transport.TLSClientConfig = netCfg.TLSClientConfig.Clone()
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   mediaWebhookHTTPTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return 0, "webhook_url_blocked", true
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", mediaWebhookUserAgent)
	req.Header.Set("X-Webhook-Id", eventID)
	req.Header.Set("X-Webhook-Event", event)
	req.Header.Set("X-Webhook-Timestamp", strconv.FormatInt(timestamp, 10))
	req.Header.Set("X-Webhook-Signature", SignMediaWebhookPayload(secret, timestamp, body))
	req.Header.Set("X-Webhook-Attempt", strconv.Itoa(attempt))

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, imagefetch.ErrURLBlocked) {
			return 0, "ssrf_blocked", true
		}
		return 0, "network_error", false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, mediaWebhookDrainLimit))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return resp.StatusCode, "", false
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return resp.StatusCode, "redirect_blocked", true
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return resp.StatusCode, fmt.Sprintf("http_%d", resp.StatusCode), false
	default:
		return resp.StatusCode, fmt.Sprintf("http_%d", resp.StatusCode), true
	}
}
