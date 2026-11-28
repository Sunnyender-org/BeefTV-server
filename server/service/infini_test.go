package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting"
)

func withInfiniCreds(t *testing.T, keyId, secretKey, webhookSecret string) {
	t.Helper()
	origKey := setting.InfiniKeyId
	origSecret := setting.InfiniSecretKey
	origWebhook := setting.InfiniWebhookSecret
	t.Cleanup(func() {
		setting.InfiniKeyId = origKey
		setting.InfiniSecretKey = origSecret
		setting.InfiniWebhookSecret = origWebhook
	})
	setting.InfiniKeyId = keyId
	setting.InfiniSecretKey = secretKey
	setting.InfiniWebhookSecret = webhookSecret
}

func TestBuildInfiniRequestSignature_MatchesDocsFormat(t *testing.T) {
	withInfiniCreds(t, "merchant-001", "test-secret", "")

	method := "POST"
	path := "/v1/acquiring/order"
	date := "Tue, 21 Jan 2025 12:00:00 GMT"

	signingString := fmt.Sprintf("%s\n%s %s\ndate: %s\n",
		"merchant-001", "POST", "/v1/acquiring/order", date)
	mac := hmac.New(sha256.New, []byte("test-secret"))
	mac.Write([]byte(signingString))
	wantSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	want := fmt.Sprintf(
		`Signature keyId="%s",algorithm="hmac-sha256",headers="@request-target date",signature="%s"`,
		"merchant-001", wantSig,
	)

	got := buildInfiniRequestSignature(method, path, date, "unused-digest")
	if got != want {
		t.Fatalf("signature header mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestBuildInfiniRequestSignature_NoLeadingSpaceBeforeDate(t *testing.T) {
	withInfiniCreds(t, "key-1", "secret-1", "")

	date := "Mon, 01 Jan 2024 00:00:00 GMT"
	got := buildInfiniRequestSignature("GET", "/v1/acquiring/order", date, "")

	badSigningString := fmt.Sprintf("%s\n%s %s\n date: %s\n",
		"key-1", "GET", "/v1/acquiring/order", date)
	mac := hmac.New(sha256.New, []byte("secret-1"))
	mac.Write([]byte(badSigningString))
	badSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	badHeader := fmt.Sprintf(
		`Signature keyId="%s",algorithm="hmac-sha256",headers="@request-target date",signature="%s"`,
		"key-1", badSig,
	)
	if got == badHeader {
		t.Fatal("regression: signing string contains leading space before 'date:' — would cause Infini 401")
	}
}

func TestBuildInfiniRequestSignature_MethodUppercased(t *testing.T) {
	withInfiniCreds(t, "k", "s", "")
	date := "Mon, 01 Jan 2024 00:00:00 GMT"
	lower := buildInfiniRequestSignature("post", "/v1/acquiring/order", date, "")
	upper := buildInfiniRequestSignature("POST", "/v1/acquiring/order", date, "")
	if lower != upper {
		t.Fatal("method should be uppercased before signing")
	}
}

func TestBuildInfiniRequestSignature_AuthHeaderShape(t *testing.T) {
	withInfiniCreds(t, "k", "s", "")
	got := buildInfiniRequestSignature("POST", "/v1/acquiring/order", "Mon, 01 Jan 2024 00:00:00 GMT", "")
	for _, want := range []string{
		`Signature keyId="k",`,
		`algorithm="hmac-sha256",`,
		`headers="@request-target date",`,
		`signature="`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("auth header missing %q\n got: %s", want, got)
		}
	}
}

func makeWebhookSignature(secret, ts, eid string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + eid + "." + string(body)))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyInfiniWebhook_Valid(t *testing.T) {
	withInfiniCreds(t, "", "", "wh-secret")

	ts := "1700000000"
	eid := "evt-123"
	body := []byte(`{"event":"order.completed","order_id":"o1","status":"paid"}`)
	sig := makeWebhookSignature("wh-secret", ts, eid, body)

	h := http.Header{}
	h.Set("X-Webhook-Timestamp", ts)
	h.Set("X-Webhook-Event-Id", eid)
	h.Set("X-Webhook-Signature", sig)

	got, err := VerifyInfiniWebhook(h, body)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Timestamp != ts || got.EventID != eid {
		t.Fatalf("unexpected verification result: %+v", got)
	}
}

func TestVerifyInfiniWebhook_InvalidSignature(t *testing.T) {
	withInfiniCreds(t, "", "", "wh-secret")

	h := http.Header{}
	h.Set("X-Webhook-Timestamp", "1700000000")
	h.Set("X-Webhook-Event-Id", "evt-123")
	h.Set("X-Webhook-Signature", "deadbeef")

	if _, err := VerifyInfiniWebhook(h, []byte("{}")); err == nil {
		t.Fatal("expected signature mismatch error, got nil")
	}
}

func TestVerifyInfiniWebhook_MissingHeaders(t *testing.T) {
	withInfiniCreds(t, "", "", "wh-secret")

	cases := map[string]http.Header{
		"no_sig": func() http.Header {
			h := http.Header{}
			h.Set("X-Webhook-Timestamp", "1700000000")
			h.Set("X-Webhook-Event-Id", "evt-1")
			return h
		}(),
		"no_ts": func() http.Header {
			h := http.Header{}
			h.Set("X-Webhook-Event-Id", "evt-1")
			h.Set("X-Webhook-Signature", "sig")
			return h
		}(),
		"no_eid": func() http.Header {
			h := http.Header{}
			h.Set("X-Webhook-Timestamp", "1700000000")
			h.Set("X-Webhook-Signature", "sig")
			return h
		}(),
		"empty": http.Header{},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := VerifyInfiniWebhook(h, []byte("{}")); err == nil {
				t.Fatal("expected error for missing headers")
			}
		})
	}
}

func TestVerifyInfiniWebhook_SecretFallbackToSecretKey(t *testing.T) {
	withInfiniCreds(t, "k", "fallback-secret", "")

	ts := "1700000000"
	eid := "evt-1"
	body := []byte(`{"event":"order.completed"}`)
	sig := makeWebhookSignature("fallback-secret", ts, eid, body)

	h := http.Header{}
	h.Set("X-Webhook-Timestamp", ts)
	h.Set("X-Webhook-Event-Id", eid)
	h.Set("X-Webhook-Signature", sig)

	if _, err := VerifyInfiniWebhook(h, body); err != nil {
		t.Fatalf("expected fallback to InfiniSecretKey, got error: %v", err)
	}
}

func TestVerifyInfiniWebhook_TamperedBodyFails(t *testing.T) {
	withInfiniCreds(t, "", "", "wh-secret")

	ts := "1700000000"
	eid := "evt-1"
	original := []byte(`{"amount":"1.00"}`)
	sig := makeWebhookSignature("wh-secret", ts, eid, original)

	h := http.Header{}
	h.Set("X-Webhook-Timestamp", ts)
	h.Set("X-Webhook-Event-Id", eid)
	h.Set("X-Webhook-Signature", sig)

	tampered := []byte(`{"amount":"9999.00"}`)
	if _, err := VerifyInfiniWebhook(h, tampered); err == nil {
		t.Fatal("expected signature failure on tampered body")
	}
}

func TestCallInfiniJSON_TrimsWhitespaceInBaseURL(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"checkout_url":"https://checkout.infini.money/pay/x","order_id":"o1","request_id":"r1","client_reference":"c1"}`))
	}))
	t.Cleanup(srv.Close)

	origBase := setting.InfiniBaseURL
	t.Cleanup(func() { setting.InfiniBaseURL = origBase })
	withInfiniCreds(t, "k", "s", "")

	if GetHttpClient() == nil {
		InitHttpClient()
	}

	for _, base := range []string{srv.URL, srv.URL + "/", "  " + srv.URL + "  ", srv.URL + "\n", "\t" + srv.URL + "\t"} {
		setting.InfiniBaseURL = base
		body, err := callInfiniJSON("POST", "/v1/acquiring/order", map[string]string{"amount": "1.00"})
		if err != nil {
			t.Fatalf("base=%q: unexpected error: %v", base, err)
		}
		if gotPath != "/v1/acquiring/order" {
			t.Fatalf("base=%q: wrong path received: %s", base, gotPath)
		}
		if !strings.Contains(string(body), "checkout_url") {
			t.Fatalf("base=%q: missing checkout_url in body", base)
		}
	}
}
