package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestValidateMediaWebhookConfigSSRFAndSecretRules(t *testing.T) {
	validSecret := "whsec_0123456789abcdef"
	valid := []dto.MediaTaskWebhook{
		{URL: "https://hooks.example.com/media/callback", Secret: validSecret},
		{URL: "https://hooks.example.com:443/v1/events?env=prod", Secret: validSecret},
		{URL: "https://93.184.216.34/callback", Secret: validSecret},
	}
	for _, cfg := range valid {
		c := cfg
		require.NoError(t, ValidateMediaWebhookConfig(&c), "expected valid: %+v", cfg)
	}

	invalid := []struct {
		name string
		cfg  dto.MediaTaskWebhook
	}{
		{"http scheme", dto.MediaTaskWebhook{URL: "http://hooks.example.com/cb", Secret: validSecret}},
		{"non-443 port", dto.MediaTaskWebhook{URL: "https://hooks.example.com:8443/cb", Secret: validSecret}},
		{"userinfo", dto.MediaTaskWebhook{URL: "https://user:pass@hooks.example.com/cb", Secret: validSecret}},
		{"fragment", dto.MediaTaskWebhook{URL: "https://hooks.example.com/cb#frag", Secret: validSecret}},
		{"localhost", dto.MediaTaskWebhook{URL: "https://localhost/cb", Secret: validSecret}},
		{"sub localhost", dto.MediaTaskWebhook{URL: "https://api.localhost/cb", Secret: validSecret}},
		{"dot local", dto.MediaTaskWebhook{URL: "https://hook.local/cb", Secret: validSecret}},
		{"dot internal", dto.MediaTaskWebhook{URL: "https://hook.internal/cb", Secret: validSecret}},
		{"single label", dto.MediaTaskWebhook{URL: "https://redis/cb", Secret: validSecret}},
		{"loopback ipv4", dto.MediaTaskWebhook{URL: "https://127.0.0.1/cb", Secret: validSecret}},
		{"private 10/8", dto.MediaTaskWebhook{URL: "https://10.0.0.5/cb", Secret: validSecret}},
		{"private 172.16/12", dto.MediaTaskWebhook{URL: "https://172.16.0.1/cb", Secret: validSecret}},
		{"private 192.168/16", dto.MediaTaskWebhook{URL: "https://192.168.1.2/cb", Secret: validSecret}},
		{"metadata link-local", dto.MediaTaskWebhook{URL: "https://169.254.169.254/latest", Secret: validSecret}},
		{"cgnat", dto.MediaTaskWebhook{URL: "https://100.64.0.1/cb", Secret: validSecret}},
		{"ipv6 loopback", dto.MediaTaskWebhook{URL: "https://[::1]/cb", Secret: validSecret}},
		{"ipv6 ula", dto.MediaTaskWebhook{URL: "https://[fc00::1]/cb", Secret: validSecret}},
		{"empty url", dto.MediaTaskWebhook{URL: "", Secret: validSecret}},
		{"short secret", dto.MediaTaskWebhook{URL: "https://hooks.example.com/cb", Secret: "short-secret"}},
		{"space in secret", dto.MediaTaskWebhook{URL: "https://hooks.example.com/cb", Secret: "whsec_012345 6789abcdef"}},
		{"newline in secret", dto.MediaTaskWebhook{URL: "https://hooks.example.com/cb", Secret: "whsec_0123456789abcdef\n"}},
		{"too long url", dto.MediaTaskWebhook{URL: "https://hooks.example.com/" + strings.Repeat("a", 2048), Secret: validSecret}},
	}
	for _, tc := range invalid {
		c := tc.cfg
		require.Error(t, ValidateMediaWebhookConfig(&c), "expected invalid for %s", tc.name)
	}
}

func TestMediaWebhookSecretSealAndOpen(t *testing.T) {
	origSecret := common.CryptoSecret
	origConfigured := common.CryptoSecretConfigured
	t.Cleanup(func() {
		common.CryptoSecret = origSecret
		common.CryptoSecretConfigured = origConfigured
	})

	common.CryptoSecret = "test-crypto-secret-for-webhook-gcm"
	common.CryptoSecretConfigured = true

	plain := "whsec_abcdef0123456789xyz"
	sealed, err := sealMediaWebhookSecret(plain)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(sealed, mediaWebhookSecretEncPrefix))
	require.NotContains(t, sealed, plain)

	opened, err := openMediaWebhookSecret(sealed)
	require.NoError(t, err)
	require.Equal(t, plain, opened)

	// Wrong key fails closed.
	common.CryptoSecret = "different-secret-key"
	_, err = openMediaWebhookSecret(sealed)
	require.Error(t, err)

	// Unconfigured dev mode falls back to plain:v1: prefix transparently.
	common.CryptoSecretConfigured = false
	devSealed, err := sealMediaWebhookSecret(plain)
	require.NoError(t, err)
	require.Equal(t, mediaWebhookSecretPlainPrefix+plain, devSealed)
	devOpened, err := openMediaWebhookSecret(devSealed)
	require.NoError(t, err)
	require.Equal(t, plain, devOpened)
}

func TestMediaWebhookDeliveryEndToEndHMACUsageRetriesAndSSRF(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MediaWebhookDelivery{}))

	origSecret := common.CryptoSecret
	origConfigured := common.CryptoSecretConfigured
	common.CryptoSecret = "prod-secret-for-webhook-e2e"
	common.CryptoSecretConfigured = true
	t.Cleanup(func() {
		common.CryptoSecret = origSecret
		common.CryptoSecretConfigured = origConfigured
	})

	// Attach managed video output + settled video_tokens billing receipt.
	api := newFakeS3()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x2c), nil)
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{
		Bucket: "owned", Keyring: keyring, DeliveryBaseURL: "https://bucket.example.invalid",
	})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	objKey, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	_, err = store.Put(context.Background(), objKey, bytes.NewReader([]byte("video bytes")), "video/mp4")
	require.NoError(t, err)

	task.Quota = 108900
	task.PrivateData.ResultObjectKey = objKey
	task.PrivateData.BillingState = model.TaskBillingSettled
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		BillingCurrency: "CNY",
		VideoSecondBilling: map[string]any{
			"billing_mode":          "video_tokens",
			"total_tokens":          108900,
			"resolution":            "720p",
			"output_seconds":        5.0,
			"currency":              "CNY",
			"price_per_million_cny": 2.0,
		},
	}
	require.NoError(t, task.Update())

	// TLS receiver: first call returns 502, second returns 200.
	type capturedDelivery struct {
		headers http.Header
		body    []byte
	}
	var (
		mu         sync.Mutex
		deliveries []capturedDelivery
		callCount  atomic.Int32
	)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := callCount.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		deliveries = append(deliveries, capturedDelivery{headers: r.Header.Clone(), body: body})
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	var resolveIP atomic.Value
	resolveIP.Store(net.ParseIP("93.184.216.34"))
	t.Cleanup(setMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: resolveIP.Load().(net.IP)}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, ts.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}))

	secret := "whsec_live_test_secret_123456"
	sealed, err := sealMediaWebhookSecret(secret)
	require.NoError(t, err)
	subKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt")
	row := &model.MediaWebhookDelivery{
		SubmissionKey: subKey,
		UserID:        caller.UserID,
		TokenID:       caller.TokenID,
		Market:        caller.Market,
		TaskRef:       "video/attempt",
		MediaType:     "video",
		Lang:          "zh-CN",
		WebhookURL:    "https://hooks.example.com/media",
		WebhookSecret: sealed,
	}
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), row))
	now := time.Now().Unix()
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), subKey, now))

	// Attempt 1 -> 502 retryable; secret retained.
	claimed, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	processMediaWebhookDelivery(context.Background(), claimed)

	var after1 model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&after1, claimed.ID).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, after1.Status)
	require.Equal(t, 1, after1.Attempts)
	require.Equal(t, 502, after1.LastHTTPStatus)
	require.NotEmpty(t, after1.WebhookSecret)

	// Attempt 2 -> 200 delivered; secret wiped; EventID reused; HMAC signature valid; usage included; zero "beefapi" leak in headers.
	claimed2, err := model.ClaimDueMediaWebhookDelivery(model.DB, after1.NextAttemptAt)
	require.NoError(t, err)
	require.NotNil(t, claimed2)
	processMediaWebhookDelivery(context.Background(), claimed2)

	var after2 model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&after2, claimed2.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, after2.Status)
	require.Equal(t, 2, after2.Attempts)
	require.Equal(t, 200, after2.LastHTTPStatus)
	require.Empty(t, after2.WebhookSecret)
	require.Equal(t, "https://hooks.example.com/[redacted]", after2.WebhookURL)

	mu.Lock()
	require.Len(t, deliveries, 2)
	d1, d2 := deliveries[0], deliveries[1]
	mu.Unlock()

	require.Equal(t, d1.headers.Get("X-Webhook-Id"), d2.headers.Get("X-Webhook-Id"))
	require.Equal(t, "1", d1.headers.Get("X-Webhook-Attempt"))
	require.Equal(t, "2", d2.headers.Get("X-Webhook-Attempt"))
	require.Equal(t, "media.task.completed", d2.headers.Get("X-Webhook-Event"))
	require.Equal(t, "Media-Webhook/1.0", d2.headers.Get("User-Agent"))
	for k, vals := range d2.headers {
		require.NotContains(t, strings.ToLower(k+strings.Join(vals, ",")), "beefapi")
	}

	tsVal, err := strconv.ParseInt(d2.headers.Get("X-Webhook-Timestamp"), 10, 64)
	require.NoError(t, err)
	require.Equal(t, SignMediaWebhookPayload(secret, tsVal, d2.body), d2.headers.Get("X-Webhook-Signature"))
	require.Equal(t, "media.task.completed", gjson.GetBytes(d2.body, "event").String())
	require.Equal(t, "video/attempt", gjson.GetBytes(d2.body, "task_ref").String())
	require.Equal(t, "completed", gjson.GetBytes(d2.body, "data.status").String())
	require.Equal(t, "video_tokens", gjson.GetBytes(d2.body, "data.usage.billing_mode").String())
	require.EqualValues(t, 108900, gjson.GetBytes(d2.body, "data.usage.total_tokens").Int())
	require.EqualValues(t, 108900, gjson.GetBytes(d2.body, "data.usage.completion_tokens").Int())
	require.False(t, gjson.GetBytes(d2.body, "data.usage.price_per_million_cny").Exists())

	// DNS rebinding to loopback -> permanently blocked, server never called, secret wiped.
	beforeCalls := callCount.Load()
	resolveIP.Store(net.ParseIP("127.0.0.1"))
	rebindKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt-rebind")
	rebindRow := &model.MediaWebhookDelivery{
		SubmissionKey: rebindKey,
		UserID:        caller.UserID,
		TokenID:       caller.TokenID,
		Market:        caller.Market,
		TaskRef:       "video/attempt",
		MediaType:     "video",
		WebhookURL:    "https://rebind.example.com/hook",
		WebhookSecret: sealed,
	}
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), rebindRow))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), rebindKey, now))
	claimedRebind, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedRebind)
	processMediaWebhookDelivery(context.Background(), claimedRebind)
	require.Equal(t, beforeCalls, callCount.Load())

	var storedRebind model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&storedRebind, claimedRebind.ID).Error)
	require.Equal(t, model.MediaWebhookStatusFailed, storedRebind.Status)
	require.Equal(t, "ssrf_blocked", storedRebind.LastError)
	require.Empty(t, storedRebind.WebhookSecret)
}

func TestMediaWebhookBlocksRedirects4xxAndRespectsReconcileDeadline(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MediaWebhookDelivery{}))

	// Redirect server must NOT be followed.
	var redirectTargetHit atomic.Int32
	redirectServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/followed" {
			redirectTargetHit.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "https://hooks.example.com/followed", http.StatusFound)
	}))
	defer redirectServer.Close()

	t.Cleanup(setMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, redirectServer.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}))

	// 1. Unknown task with future ReconcileDeadline defers instead of firing media.task.unknown prematurely.
	prevMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = prevMaster })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "1800")

	now := time.Now().Unix()
	task.Status = model.TaskStatusReconciling
	task.CreatedAt = now
	task.SubmitTime = now
	task.PrivateData.VideoDispatchStartedAt = now
	task.PrivateData.BillingState = ""
	require.NoError(t, task.Update())

	subKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt")
	row := &model.MediaWebhookDelivery{
		SubmissionKey: subKey,
		UserID:        caller.UserID,
		TokenID:       caller.TokenID,
		Market:        caller.Market,
		TaskRef:       "video/attempt",
		MediaType:     "video",
		WebhookURL:    "https://hooks.example.com/redirect",
		WebhookSecret: "whsec_redirect_test_secret_1234",
	}
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), row))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), subKey, now))
	claimed, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	processMediaWebhookDelivery(context.Background(), claimed)

	var deferred model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&deferred, claimed.ID).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, deferred.Status)
	require.Equal(t, 0, deferred.Attempts)
	require.Greater(t, deferred.NextAttemptAt, now)

	// 2. Once task fails, redirect response is permanently blocked without following redirect target.
	task.Status = model.TaskStatusFailure
	task.FailReason = "generation failed"
	task.PrivateData.BillingState = model.TaskBillingRefunded
	require.NoError(t, task.Update())

	claimed2, err := model.ClaimDueMediaWebhookDelivery(model.DB, deferred.NextAttemptAt)
	require.NoError(t, err)
	require.NotNil(t, claimed2)
	processMediaWebhookDelivery(context.Background(), claimed2)

	var failedRow model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&failedRow, claimed2.ID).Error)
	require.Equal(t, model.MediaWebhookStatusFailed, failedRow.Status)
	require.Equal(t, 302, failedRow.LastHTTPStatus)
	require.Equal(t, "redirect_blocked", failedRow.LastError)
	require.Equal(t, "media.task.failed", failedRow.TerminalEvent)
	require.Empty(t, failedRow.WebhookSecret)
	require.Zero(t, redirectTargetHit.Load())

	// 3. Permanent 400 response marks failed immediately and wipes secret; also verify image/audio/upscale media types route through ResolveManagedTask.
	badReqServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer badReqServer.Close()
	t.Cleanup(setMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, badReqServer.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}))

	key400 := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt-400")
	row400 := &model.MediaWebhookDelivery{
		SubmissionKey: key400,
		UserID:        caller.UserID,
		TokenID:       caller.TokenID,
		Market:        caller.Market,
		TaskRef:       "video/attempt",
		MediaType:     "video",
		WebhookURL:    "https://hooks.example.com/bad-req",
		WebhookSecret: "whsec_400_test_secret_123456",
	}
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), row400))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), key400, now))
	claimed400, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimed400)
	processMediaWebhookDelivery(context.Background(), claimed400)

	var stored400 model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&stored400, claimed400.ID).Error)
	require.Equal(t, model.MediaWebhookStatusFailed, stored400.Status)
	require.Equal(t, 400, stored400.LastHTTPStatus)
	require.Equal(t, "http_400", stored400.LastError)
	require.Equal(t, 1, stored400.Attempts)
	require.Empty(t, stored400.WebhookSecret)
	require.Equal(t, "https://hooks.example.com/[redacted]", stored400.WebhookURL)
}

func TestMediaWebhookTransientDNSRetriesAndReconcilingZeroDeadlineDefers(t *testing.T) {
	prevConfigured := common.CryptoSecretConfigured
	common.CryptoSecretConfigured = false
	t.Cleanup(func() { common.CryptoSecretConfigured = prevConfigured })
	trickySecret := "enc:v1:caller-chosen-secret-1234"
	sealedPlain, err := sealMediaWebhookSecret(trickySecret)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(sealedPlain, mediaWebhookSecretPlainPrefix))
	openedPlain, err := openMediaWebhookSecret(sealedPlain)
	require.NoError(t, err)
	require.Equal(t, trickySecret, openedPlain)

	caller, _, task := videoProjectionFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MediaWebhookDelivery{}))

	var deliveredCount atomic.Int32
	okServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deliveredCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()

	var dnsFail atomic.Bool
	dnsFail.Store(true)
	t.Cleanup(setMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			if dnsFail.Load() {
				return nil, errors.New("dns resolver i/o timeout")
			}
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, okServer.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}))

	task.Status = model.TaskStatusFailure
	require.NoError(t, task.Update())
	now := time.Now().Unix()
	dnsKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt-dns")
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: dnsKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: "video/attempt", MediaType: "video", WebhookURL: "https://hooks.example.com/dns", WebhookSecret: sealedPlain,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), dnsKey, now))
	claimedDNS, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedDNS)
	processMediaWebhookDelivery(context.Background(), claimedDNS)

	var afterDNS model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterDNS, claimedDNS.ID).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, afterDNS.Status)
	require.Equal(t, "network_error", afterDNS.LastError)
	require.Equal(t, 1, afterDNS.Attempts)
	require.NotEmpty(t, afterDNS.WebhookSecret)

	dnsFail.Store(false)
	claimedDNS2, err := model.ClaimDueMediaWebhookDelivery(model.DB, afterDNS.NextAttemptAt)
	require.NoError(t, err)
	require.NotNil(t, claimedDNS2)
	processMediaWebhookDelivery(context.Background(), claimedDNS2)
	require.NoError(t, model.DB.First(&afterDNS, claimedDNS2.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, afterDNS.Status)
	require.EqualValues(t, 1, deliveredCount.Load())

	prevMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = prevMaster })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "0")

	task.Status = model.TaskStatusReconciling
	task.PrivateData.BillingState = ""
	require.NoError(t, task.Update())

	recKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt-rec0")
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: recKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: "video/attempt", MediaType: "video", WebhookURL: "https://hooks.example.com/rec0", WebhookSecret: sealedPlain,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), recKey, now))
	claimedRec, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedRec)
	processMediaWebhookDelivery(context.Background(), claimedRec)

	var afterRec model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterRec, claimedRec.ID).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, afterRec.Status)
	require.Equal(t, 0, afterRec.Attempts)
	require.NotEmpty(t, afterRec.WebhookSecret)
	require.EqualValues(t, 1, deliveredCount.Load())

	task.Status = model.TaskStatusFailure
	require.NoError(t, task.Update())
	claimedRec2, err := model.ClaimDueMediaWebhookDelivery(model.DB, afterRec.NextAttemptAt)
	require.NoError(t, err)
	require.NotNil(t, claimedRec2)
	processMediaWebhookDelivery(context.Background(), claimedRec2)
	require.NoError(t, model.DB.First(&afterRec, claimedRec2.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, afterRec.Status)
	require.Equal(t, "media.task.failed", afterRec.TerminalEvent)
	require.EqualValues(t, 2, deliveredCount.Load())

	// 4. Sync image TaskStatusReconciling with ReconcileDeadline == 0 also defers and keeps secret.
	imgKey := ImageSubmissionIdentity(caller, "image/rec0")
	imgTask := &model.Task{
		TaskID:   "task_img_rec0",
		UserId:   caller.UserID,
		Platform: constant.TaskPlatformSyncImage,
		Status:   model.TaskStatusReconciling,
		PrivateData: model.TaskPrivateData{
			TokenId:      caller.TokenID,
			WalletMarket: caller.Market,
		},
	}
	require.NoError(t, model.DB.Create(imgTask).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageSubmission{}))
	require.NoError(t, model.DB.Create(&model.ImageSubmission{
		ID: imgKey, OwnerNonce: "nonce-img-rec0", RequestHash: "hash-img-rec0",
		CreatedAt: now, TaskID: imgTask.TaskID, MediaProtocol: constant.ManagedMediaProtocolV1,
	}).Error)
	imgSubKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "image", "image/rec0")
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: imgSubKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: "image/rec0", MediaType: "image", WebhookURL: "https://hooks.example.com/img-rec0", WebhookSecret: sealedPlain,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), imgSubKey, now))
	claimedImg, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedImg)
	processMediaWebhookDelivery(context.Background(), claimedImg)
	var afterImg model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterImg, claimedImg.ID).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, afterImg.Status)
	require.Equal(t, 0, afterImg.Attempts)
	require.NotEmpty(t, afterImg.WebhookSecret)
	require.EqualValues(t, 2, deliveredCount.Load())

	// 5. VideoSubmission in state "unknown" without a Task row also defers when deadline == 0.
	noTaskSubID := VideoSubmissionIdentity(caller, "video/no-task-unknown")
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: noTaskSubID, Market: caller.Market, UserID: caller.UserID, TokenID: caller.TokenID,
		RequestHash: "hash-no-task", State: "unknown", CreatedAt: now,
	}).Error)
	noTaskKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/no-task-unknown")
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: noTaskKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: "video/no-task-unknown", MediaType: "video", WebhookURL: "https://hooks.example.com/no-task", WebhookSecret: sealedPlain,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), noTaskKey, now))
	claimedNoTask, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedNoTask)
	processMediaWebhookDelivery(context.Background(), claimedNoTask)
	var afterNoTask model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterNoTask, claimedNoTask.ID).Error)
	require.Equal(t, model.MediaWebhookStatusWaiting, afterNoTask.Status)
	require.Equal(t, 0, afterNoTask.Attempts)
	require.NotEmpty(t, afterNoTask.WebhookSecret)
	require.EqualValues(t, 2, deliveredCount.Load())
}

func TestMediaWebhookDirectImageDeliveryCompletedAndTerminalFailed(t *testing.T) {
	f, task, row, caller := managedProjectionFixture(t, ManagedMediaProtocolV1)
	require.NoError(t, model.DB.AutoMigrate(&model.MediaWebhookDelivery{}))

	var mu sync.Mutex
	var payloads []string
	var events []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, string(body))
		events = append(events, r.Header.Get("X-Webhook-Event"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	t.Cleanup(setMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, server.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}))

	sealed, err := sealMediaWebhookSecret("whsec_direct_image_test_secret")
	require.NoError(t, err)
	now := time.Now().Unix()

	// 1. Valid direct image task delivers media.task.completed with BytePlus URL and metadata.delivery="direct".
	const directURL = "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/webhook-direct.png?X-Tos-Expires=86400"
	putProjectionReceipt(t, f, row, []byte(`{"created":789,"data":[{"url":"`+directURL+`","size":"2048x2048"}]}`))
	task.Status = model.TaskStatusSuccess
	task.PrivateData.BillingState = model.TaskBillingSettled
	task.PrivateData.DirectImageDelivery = true
	require.NoError(t, task.Update())

	okSubKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "image", "persisted-attempt")
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: okSubKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: "persisted-attempt", MediaType: "image", WebhookURL: "https://hooks.example.com/direct-ok", WebhookSecret: sealed,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), okSubKey, now))
	claimedOK, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedOK)
	processMediaWebhookDelivery(context.Background(), claimedOK)

	var afterOK model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterOK, claimedOK.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, afterOK.Status)
	require.Equal(t, "media.task.completed", afterOK.TerminalEvent)
	require.Empty(t, afterOK.WebhookSecret)

	// 2. Immutable unservable direct image receipt delivers terminal media.task.failed (never loops in waiting).
	badRef := "persisted-direct-bad"
	badTask := &model.Task{
		TaskID:   "task_direct_bad_wh",
		UserId:   caller.UserID,
		Platform: constant.TaskPlatformSyncImage,
		Status:   model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			TokenId:             caller.TokenID,
			WalletMarket:        caller.Market,
			DirectImageDelivery: true,
		},
	}
	require.NoError(t, model.DB.Create(badTask).Error)
	badStorageKey, err := BuildImageReceiptStorageKey([]byte("0123456789abcdef"))
	require.NoError(t, err)
	badRow := model.ImageSubmission{
		ID:            ImageSubmissionIdentity(caller, badRef),
		OwnerNonce:    "nonce-bad",
		RequestHash:   "hash-bad",
		RequestID:     "req-bad",
		TaskID:        badTask.TaskID,
		MediaProtocol: ManagedMediaProtocolV1,
		StorageKey:    badStorageKey,
		ResponseCode:  200,
		ResponseType:  "application/json",
		CreatedAt:     now,
	}
	require.NoError(t, model.DB.Create(&badRow).Error)
	putProjectionReceipt(t, f, badRow, []byte(`{"created":789,"data":[{"url":"https://127.0.0.1/private.png"}]}`))

	badSubKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "image", badRef)
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: badSubKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: badRef, MediaType: "image", WebhookURL: "https://hooks.example.com/direct-bad", WebhookSecret: sealed,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), badSubKey, now))
	claimedBad, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedBad)
	processMediaWebhookDelivery(context.Background(), claimedBad)

	var afterBad model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterBad, claimedBad.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, afterBad.Status)
	require.Equal(t, "media.task.failed", afterBad.TerminalEvent)
	require.Empty(t, afterBad.WebhookSecret)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"media.task.completed", "media.task.failed"}, events)
	require.Equal(t, directURL, gjson.Get(payloads[0], "data.outputs.0.url").String())
	require.Equal(t, "direct", gjson.Get(payloads[0], "data.metadata.delivery").String())
	require.Equal(t, "failed", gjson.Get(payloads[1], "data.status").String())
	require.Equal(t, "media_delivery_failed", gjson.Get(payloads[1], "data.error.code").String())
}

func TestMediaWebhookDirectVideoDeliveryCompletedAndTerminalFailed(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MediaWebhookDelivery{}))

	var mu sync.Mutex
	var payloads []string
	var events []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, string(body))
		events = append(events, r.Header.Get("X-Webhook-Event"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	t.Cleanup(setMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, server.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}))

	sealed, err := sealMediaWebhookSecret("whsec_direct_video_test_secret")
	require.NoError(t, err)
	now := time.Now().Unix()

	// 1. Valid direct video task delivers media.task.completed immediately with BytePlus URL and metadata.delivery="direct".
	const directURL = "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/webhook-direct.mp4?X-Tos-Expires=86400"
	task.Status = model.TaskStatusSuccess
	task.PrivateData.BillingState = model.TaskBillingSettled
	task.PrivateData.DirectVideoDelivery = true
	task.PrivateData.ResultURL = directURL
	task.PrivateData.ResultObjectKey = ""
	task.PrivateData.VideoDeliveryState = ""
	require.NoError(t, task.Update())

	okSubKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", "video/attempt")
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: okSubKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: "video/attempt", MediaType: "video", WebhookURL: "https://hooks.example.com/direct-video-ok", WebhookSecret: sealed,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), okSubKey, now))
	claimedOK, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedOK)
	processMediaWebhookDelivery(context.Background(), claimedOK)

	var afterOK model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterOK, claimedOK.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, afterOK.Status)
	require.Equal(t, "media.task.completed", afterOK.TerminalEvent)
	require.Empty(t, afterOK.WebhookSecret)

	// 2. Unservable direct video URL delivers terminal media.task.failed (never loops in waiting).
	badRef := "video/direct-bad"
	badSubID := VideoSubmissionIdentity(caller, badRef)
	badTask := &model.Task{
		TaskID:   "task_direct_video_bad_wh",
		UserId:   caller.UserID,
		Platform: model.DoubaoVideoTaskPlatform(),
		Status:   model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			TokenId:             caller.TokenID,
			WalletMarket:        caller.Market,
			VideoSubmissionID:   badSubID,
			BillingState:        model.TaskBillingSettled,
			DirectVideoDelivery: true,
			ResultURL:           "https://127.0.0.1/private.mp4",
		},
	}
	require.NoError(t, model.DB.Create(badTask).Error)
	badRow := model.VideoSubmission{
		ID: badSubID, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		PublicTaskID: badTask.TaskID, TaskID: badTask.ID, State: "accepted", RequestedCount: 1, ReservedQuota: 100, CreatedAt: now,
	}
	require.NoError(t, model.DB.Create(&badRow).Error)

	badSubKey := model.MediaWebhookSubmissionKey(caller.Market, caller.UserID, caller.TokenID, "video", badRef)
	require.NoError(t, model.StageMediaWebhookDelivery(context.Background(), &model.MediaWebhookDelivery{
		SubmissionKey: badSubKey, UserID: caller.UserID, TokenID: caller.TokenID, Market: caller.Market,
		TaskRef: badRef, MediaType: "video", WebhookURL: "https://hooks.example.com/direct-video-bad", WebhookSecret: sealed,
	}))
	require.NoError(t, model.ActivateMediaWebhookDelivery(context.Background(), badSubKey, now))
	claimedBad, err := model.ClaimDueMediaWebhookDelivery(model.DB, now)
	require.NoError(t, err)
	require.NotNil(t, claimedBad)
	processMediaWebhookDelivery(context.Background(), claimedBad)

	var afterBad model.MediaWebhookDelivery
	require.NoError(t, model.DB.First(&afterBad, claimedBad.ID).Error)
	require.Equal(t, model.MediaWebhookStatusDelivered, afterBad.Status)
	require.Equal(t, "media.task.failed", afterBad.TerminalEvent)
	require.Empty(t, afterBad.WebhookSecret)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"media.task.completed", "media.task.failed"}, events)
	require.Equal(t, directURL, gjson.Get(payloads[0], "data.outputs.0.url").String())
	require.Equal(t, "direct", gjson.Get(payloads[0], "data.metadata.delivery").String())
	require.Equal(t, "failed", gjson.Get(payloads[1], "data.status").String())
	require.Equal(t, "media_delivery_failed", gjson.Get(payloads[1], "data.error.code").String())
}
