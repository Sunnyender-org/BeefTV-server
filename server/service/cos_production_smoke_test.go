package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"
)

// Uses the real COS client with synthetic immutable source bytes. No generation,
// customer credentials, or customer media are needed to verify the protocol.
func TestCOSIntegrationSmoke(t *testing.T) {
	if os.Getenv("COS_INTEGRATION_SMOKE") != "1" {
		t.Skip("COS integration smoke is opt-in")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	source := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "smoke-source"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(source))
	t.Cleanup(SetCOSVideoStoreForTest(nil))
	if err := initCOSVideoStore(ctx); err != nil || cosVideoStore == nil {
		t.Fatal("COS configuration unavailable")
	}
	store := cosVideoStore
	id, payload := make([]byte, 16), make([]byte, 65536)
	if _, err := rand.Read(id); err != nil {
		t.Fatal("smoke identity unavailable")
	}
	if _, err := rand.Read(payload); err != nil {
		t.Fatal("smoke payload unavailable")
	}
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, id)
	if err != nil {
		t.Fatal("smoke key unavailable")
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := store.Delete(cleanupCtx, key); err != nil {
			t.Error("COS smoke object cleanup failed")
		}
	})
	if _, err := source.Put(ctx, key, bytes.NewReader(payload), "video/mp4"); err != nil {
		t.Fatal("synthetic source unavailable")
	}
	if _, err := store.Put(ctx, key, bytes.NewReader(payload), "video/mp4"); err != nil {
		t.Fatal("real COS copy failed")
	}
	signed, err := store.SignedURL(ctx, key, managedVideoReadTTL)
	if err != nil {
		t.Fatal("real COS signing failed")
	}
	u, err := url.Parse(signed)
	if err != nil || u.Scheme != "https" || u.Query().Get("X-Amz-Expires") != "300" {
		t.Fatal("COS URL contract mismatch")
	}
	anonymous := *u
	anonymous.RawQuery = ""
	tampered := *u
	query := tampered.Query()
	query.Set("X-Amz-Signature", "invalid")
	tampered.RawQuery = query.Encode()
	client := &http.Client{Timeout: 30 * time.Second}
	for _, tc := range []struct {
		name, target, rangeHeader string
		status                    int
		body                      []byte
	}{
		{name: "full", target: signed, status: http.StatusOK, body: payload},
		{name: "range", target: signed, rangeHeader: "bytes=10-99", status: http.StatusPartialContent, body: payload[10:100]},
		{name: "anonymous", target: anonymous.String(), status: http.StatusForbidden},
		{name: "tampered", target: tampered.String(), status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, tc.target, nil)
			if err != nil {
				t.Fatal("smoke request unavailable")
			}
			if tc.rangeHeader != "" {
				req.Header.Set("Range", tc.rangeHeader)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal("COS smoke request failed")
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(payload)+1)))
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode != tc.status {
				t.Fatalf("COS response mismatch: status=%d", resp.StatusCode)
			}
			if tc.body != nil && !bytes.Equal(body, tc.body) {
				t.Fatal("COS response bytes mismatch")
			}
		})
	}
	t.Logf("COS default host=%s bytes=%d sha256=%x", u.Host, len(payload), sha256.Sum256(payload))
}
