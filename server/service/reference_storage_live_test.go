package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// This probe uses only an isolated temporary SQLite database and one synthetic
// image. It cannot create model tasks, charge a wallet, or read customer media.
func TestReferenceStorageLiveProbe(t *testing.T) {
	if os.Getenv("REFERENCE_STORAGE_LIVE_PROBE") != "1" {
		t.Skip("opt-in synthetic COS reference probe")
	}
	setupCOSObjectFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	if err := initCOSObjectStore(ctx); err != nil || cosObjectStore == nil {
		t.Fatal("COS probe configuration unavailable")
	}
	signing, err := common.ReadRestrictedSecretFile("R2_DELIVERY_SIGNING_KEY", "R2_DELIVERY_SIGNING_KEY_FILE")
	if err != nil {
		t.Fatal("upload bridge signing configuration unavailable")
	}
	keyring, err := parseDeliveryKeyring(signing)
	if err != nil {
		t.Fatal("upload bridge keyring unavailable")
	}
	previousDelivery := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring, imageDelivery.deliveryBaseURL = keyring, os.Getenv("R2_DELIVERY_BASE_URL")
	t.Cleanup(func() { imageDelivery = previousDelivery })
	pixels := image.NewNRGBA(image.Rect(0, 0, 1024, 768))
	if _, err := rand.Read(pixels.Pix); err != nil {
		t.Fatal("synthetic pixels unavailable")
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, pixels); err != nil {
		t.Fatal("synthetic PNG unavailable")
	}
	data := encoded.Bytes()
	key, err := newMediaObjectKey(ObjectKindTransientImage, videoReferenceContentObjectID(ObjectKindTransientImage, "image/png", data, videoReferenceNow()))
	if err != nil {
		t.Fatal("probe key unavailable")
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if err := cosObjectStore.R2ObjectStore.Delete(cleanup, key); err != nil {
			t.Errorf("probe cleanup: code=%s", storageDiagnosticCode(err))
		}
	})
	started := time.Now()
	readURL, err := hostVideoReferenceBytes(ctx, data, "image/png", ObjectKindTransientImage)
	if err != nil {
		t.Fatalf("synthetic_bytes=%d total_ms=%d %s", len(data), time.Since(started).Milliseconds(), err)
	}
	t.Logf("reference_storage bytes=%d total_ms=%d", len(data), time.Since(started).Milliseconds())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, readURL, nil)
	if err != nil {
		t.Fatal("read probe unavailable")
	}
	request.Header.Set("Range", "bytes=0-63")
	response, err := (&http.Client{Timeout: 15 * time.Second}).Do(request)
	if err != nil {
		t.Fatalf("read probe code=%s", storageDiagnosticCode(err))
	}
	defer response.Body.Close()
	got, err := io.ReadAll(io.LimitReader(response.Body, 65))
	if err != nil || response.StatusCode != 206 || !bytes.Equal(got, data[:64]) {
		t.Fatalf("read verification status=%d bytes=%d", response.StatusCode, len(got))
	}
	t.Log("range_read=verified cleanup=scheduled")
}
