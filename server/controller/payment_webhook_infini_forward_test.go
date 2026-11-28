package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"

	"github.com/stretchr/testify/require"
)

// Infini registers exactly one notification URL for the merchant account that
// both BeefAPI and BFShop collect on, so BFShop's callbacks land on
// /api/infini/webhook. These tests pin the handover contract: BeefAPI forwards
// what it could not claim, byte for byte and with the signature headers intact,
// and answers Infini according to whether BFShop took it.

const infiniForwardTestSecret = "infini-webhook-secret"

type infiniForwardCapture struct {
	mu      sync.Mutex
	body    []byte
	headers http.Header
	calls   int
}

func (c *infiniForwardCapture) record(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.body = body
	c.headers = r.Header.Clone()
}

func (c *infiniForwardCapture) snapshot() (int, []byte, http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls, c.body, c.headers
}

func withInfiniForwardConfig(t *testing.T, targetURL string) {
	t.Helper()
	prevKeyID, prevSecret, prevWebhook := setting.InfiniKeyId, setting.InfiniSecretKey, setting.InfiniWebhookSecret
	prevForward := setting.InfiniBFShopWebhookURL
	t.Cleanup(func() {
		setting.InfiniKeyId, setting.InfiniSecretKey, setting.InfiniWebhookSecret = prevKeyID, prevSecret, prevWebhook
		setting.InfiniBFShopWebhookURL = prevForward
	})
	setting.InfiniKeyId, setting.InfiniSecretKey, setting.InfiniWebhookSecret = "infini-key-id", "infini-secret-key", infiniForwardTestSecret
	setting.InfiniBFShopWebhookURL = targetURL
}

// withInfiniForwardSchema adds the subscription-order table to the disposable
// SQLite schema. Without it the subscription lookup raises "no such table" — an
// error, not "no such order" — and every forward assertion below would be
// exercising the error path instead of the handover.
func withInfiniForwardSchema(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, model.EnsureSQLiteSubscriptionTables())
	return db
}

func signedInfiniWebhook(t *testing.T, eventID string, body []byte, extra map[string]string) map[string]string {
	t.Helper()
	const timestamp = "1755000000"
	mac := hmac.New(sha256.New, []byte(infiniForwardTestSecret))
	mac.Write([]byte(timestamp + "." + eventID + "." + string(body)))
	headers := map[string]string{
		"X-Webhook-Timestamp": timestamp,
		"X-Webhook-Event-Id":  eventID,
		"X-Webhook-Signature": hex.EncodeToString(mac.Sum(nil)),
	}
	for key, value := range extra {
		headers[key] = value
	}
	return headers
}

func bfshopOrderBody(reference string) []byte {
	return []byte(`{"event":"order.paid","data":{"order":{"order_id":"ord-bfshop-` + reference + `","status":"paid","amount":"20.56","currency":"USD","client_reference":"` + reference + `"}}}`)
}

func TestInfiniWebhookForwardsUnknownOrderToBFShop(t *testing.T) {
	withInfiniForwardSchema(t)
	capture := &infiniForwardCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()
	withInfiniForwardConfig(t, server.URL)

	body := bfshopOrderBody("DJP20261027001")
	headers := signedInfiniWebhook(t, "evt-forward-delivered", body, map[string]string{
		// Headers that belong to this request only must not travel to BFShop.
		"Authorization": "Bearer client-supplied-token",
		"Cookie":        "session=client-supplied",
	})
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusOK, recorder.Code,
		"a BFShop order accepted by BFShop must be acknowledged so Infini stops retrying")

	calls, forwardedBody, forwardedHeaders := capture.snapshot()
	require.Equal(t, 1, calls)
	require.Equal(t, body, forwardedBody, "the forwarded body must be the raw callback, byte for byte")
	require.Equal(t, infiniForwardTestSecret, setting.InfiniWebhookSecret)
	for _, name := range infiniBFShopForwardHeaders {
		require.Equal(t, headers[name], forwardedHeaders.Get(name),
			"BFShop verifies the HMAC itself, so %s must survive the handover unchanged", name)
	}
	require.Equal(t, "application/json", forwardedHeaders.Get("Content-Type"))
	require.Empty(t, forwardedHeaders.Get("Authorization"), "client headers must not leak to BFShop")
	require.Empty(t, forwardedHeaders.Get("Cookie"), "client headers must not leak to BFShop")

	// A redelivery of the same event is a no-op: BFShop already has it.
	replayCtx, replayRecorder := webhookContext(t, "/api/infini/webhook", body, headers)
	InfiniWebhook(replayCtx)
	require.Equal(t, http.StatusOK, replayRecorder.Code)
	calls, _, _ = capture.snapshot()
	require.Equal(t, 1, calls, "a delivered forward is deduplicated")
}

func TestInfiniWebhookKeeps404WhenBFShopDoesNotOwnOrder(t *testing.T) {
	withInfiniForwardSchema(t)
	capture := &infiniForwardCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"success":false}`))
	}))
	defer server.Close()
	withInfiniForwardConfig(t, server.URL)

	body := bfshopOrderBody("DJP-UNKNOWN-1")
	headers := signedInfiniWebhook(t, "evt-forward-rejected", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusNotFound, recorder.Code,
		"an order neither side owns keeps the pre-forwarding answer")
	calls, _, _ := capture.snapshot()
	require.Equal(t, 1, calls)
}

func TestInfiniWebhookReturns502WhenBFShopIsDown(t *testing.T) {
	withInfiniForwardSchema(t)
	capture := &infiniForwardCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	withInfiniForwardConfig(t, server.URL)

	body := bfshopOrderBody("DJP-UNREACHABLE-1")
	headers := signedInfiniWebhook(t, "evt-forward-failed", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusBadGateway, recorder.Code,
		"a callback BFShop never received must not be acknowledged")

	// Nothing was delivered, so the event must stay retryable: the redelivery is
	// forwarded again instead of being swallowed by the dedup record.
	retryCtx, retryRecorder := webhookContext(t, "/api/infini/webhook", body, headers)
	InfiniWebhook(retryCtx)
	require.Equal(t, http.StatusBadGateway, retryRecorder.Code)
	calls, _, _ := capture.snapshot()
	require.Equal(t, 2, calls, "a failed forward leaves the event unprocessed so Infini's retry re-forwards")
}

func TestInfiniWebhookDoesNotForwardOwnOrders(t *testing.T) {
	db := withInfiniForwardSchema(t)
	capture := &infiniForwardCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()
	withInfiniForwardConfig(t, server.URL)

	// A BeefAPI row that exists but is not an Infini payment: the forwarding path
	// must not be reachable for any order this service already owns.
	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        100,
		Money:         1.5,
		TradeNo:       "own-non-infini-order-1",
		PaymentMethod: "alipay",
		CreateTime:    1755000000,
		Status:        common.TopUpStatusPending,
	}).Error)

	body := []byte(`{"event":"order.paid","data":{"order":{"order_id":"ord-own-1","status":"paid","amount":"1.50","currency":"USD","client_reference":"own-non-infini-order-1"}}}`)
	headers := signedInfiniWebhook(t, "evt-own-order", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusBadRequest, recorder.Code,
		"a known order with a non-Infini payment method is rejected as before")
	calls, _, _ := capture.snapshot()
	require.Zero(t, calls, "orders BeefAPI owns never reach BFShop")
}

func TestInfiniWebhookDropsUnknownOrderWhenForwardingDisabled(t *testing.T) {
	withInfiniForwardSchema(t)
	withInfiniForwardConfig(t, "")

	capture := &infiniForwardCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	body := bfshopOrderBody("DJP-FORWARD-OFF")
	headers := signedInfiniWebhook(t, "evt-forward-off", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusNotFound, recorder.Code,
		"with no forward target configured the callback keeps the old 404")
	calls, _, _ := capture.snapshot()
	require.Zero(t, calls)
}

func TestInfiniWebhookRefusesToForwardToItself(t *testing.T) {
	withInfiniForwardSchema(t)
	// A misconfiguration that would otherwise make the handler call itself for every
	// unknown order. It must be refused before any request is attempted.
	withInfiniForwardConfig(t, "http://127.0.0.1:1/api/infini/webhook")

	body := bfshopOrderBody("DJP-SELF-LOOP")
	headers := signedInfiniWebhook(t, "evt-forward-self", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusNotFound, recorder.Code)
}

// A database that cannot answer must not be read as "this order is not ours":
// BFShop answers 200 for an order it does not know, so a forward there would
// mark the event processed and BeefAPI's own order would never be credited.
func TestInfiniWebhookDoesNotForwardWhenLookupFails(t *testing.T) {
	db := withInfiniForwardSchema(t)
	capture := &infiniForwardCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()
	withInfiniForwardConfig(t, server.URL)

	// Simulate the transient failure: the subscription table is gone, so the
	// lookup raises an error instead of reporting "no such order".
	require.NoError(t, db.Exec("ALTER TABLE subscription_orders RENAME TO subscription_orders_offline").Error)

	body := bfshopOrderBody("DJP-DB-OFFLINE")
	headers := signedInfiniWebhook(t, "evt-lookup-failed", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusInternalServerError, recorder.Code,
		"a lookup failure must answer 5xx instead of disowning the order")
	calls, _, _ := capture.snapshot()
	require.Zero(t, calls, "nothing may be forwarded while ownership is unknown")

	// Recovery: the table is back, the order is still absent, and Infini's retry
	// is forwarded — the failed attempt left no dedup record behind.
	require.NoError(t, db.Exec("ALTER TABLE subscription_orders_offline RENAME TO subscription_orders").Error)
	retryCtx, retryRecorder := webhookContext(t, "/api/infini/webhook", body, headers)
	InfiniWebhook(retryCtx)

	require.Equal(t, http.StatusOK, retryRecorder.Code)
	calls, _, _ = capture.snapshot()
	require.Equal(t, 1, calls, "the event stayed retryable, so the recovered lookup forwards it")
}

// A redirect is not a delivery: the default client would turn the POST into a
// body-less GET (301/302/303) or replay it at an address the self-loop guard
// never checked (307/308), and a 200 from the landing page would be recorded as
// success.
func TestInfiniWebhookTreatsRedirectAsForwardFailure(t *testing.T) {
	withInfiniForwardSchema(t)
	var posts, redirectedGets int
	var mu sync.Mutex
	landing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		redirectedGets++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer landing.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		posts++
		mu.Unlock()
		http.Redirect(w, r, landing.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	withInfiniForwardConfig(t, server.URL)

	body := bfshopOrderBody("DJP-REDIRECTED")
	headers := signedInfiniWebhook(t, "evt-forward-redirect", body, nil)
	ctx, recorder := webhookContext(t, "/api/infini/webhook", body, headers)

	InfiniWebhook(ctx)

	require.Equal(t, http.StatusBadGateway, recorder.Code,
		"an unfollowed redirect means BFShop never saw the callback")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 1, posts)
	require.Zero(t, redirectedGets, "the forward must not follow the redirect")
}
