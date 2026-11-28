package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestR2IntegrationSmoke(t *testing.T) {
	if os.Getenv("R2_INTEGRATION_SMOKE") != "1" {
		t.Skip("R2 integration smoke is opt-in")
	}

	settings, err := LoadObjectStorageSettings()
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewR2ObjectStore(context.Background(), settings)
	if err != nil {
		t.Fatal(err)
	}

	objectID := make([]byte, 16)
	if _, err := rand.Read(objectID); err != nil {
		t.Fatal(err)
	}
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, objectID)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("beefapi-r2-production-shadow-smoke")
	wantDigest := fmt.Sprintf("%x", sha256.Sum256(payload))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		_ = store.Delete(cleanupCtx, key)
	})

	stored, err := store.Put(ctx, key, bytes.NewReader(payload), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if stored.SizeBytes != int64(len(payload)) || stored.SHA256Hex != wantDigest {
		t.Fatalf("stored metadata mismatch")
	}

	reader, meta, err := store.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil {
		t.Fatalf("readback failed")
	}
	if !bytes.Equal(got, payload) || meta.ContentType != "image/png" || meta.SizeBytes != int64(len(payload)) {
		t.Fatalf("readback mismatch")
	}

	signedURL, err := store.SignedURL(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	for _, tc := range []struct {
		method      string
		rangeHeader string
		wantStatus  int
		wantBody    []byte
	}{
		{method: http.MethodGet, wantStatus: http.StatusOK, wantBody: payload},
		{method: http.MethodHead, wantStatus: http.StatusOK},
		{method: http.MethodGet, rangeHeader: "bytes=1-2", wantStatus: http.StatusPartialContent, wantBody: payload[1:3]},
	} {
		req, err := http.NewRequestWithContext(ctx, tc.method, signedURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.rangeHeader != "" {
			req.Header.Set("Range", tc.rangeHeader)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		if readErr != nil || closeErr != nil {
			t.Fatalf("worker response read failed")
		}
		if resp.StatusCode != tc.wantStatus || !bytes.Equal(body, tc.wantBody) {
			t.Fatalf("worker response mismatch for %s: status=%d body=%q", tc.method, resp.StatusCode, body)
		}
	}

	if err := store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signedURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted object returned status %d", resp.StatusCode)
	}
}
