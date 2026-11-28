package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Opt-in: copies a caller-supplied, already generated owned video to disposable
// COS objects. Never queries a provider, creates a generation, or changes a task.
func TestCOSPrimaryIntegration(t *testing.T) {
	if os.Getenv("COS_PRIMARY_INTEGRATION") != "1" {
		t.Skip("opt-in real COS test")
	}
	payload, err := os.ReadFile(os.Getenv("COS_PRIMARY_FIXTURE"))
	if err != nil || len(payload) < 100 || len(payload) > MaxManagedVideoBytes {
		t.Fatal("owned fixture unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	t.Cleanup(SetCOSVideoStoreForTest(nil))
	if err := initCOSVideoStore(ctx); err != nil || cosVideoStore == nil {
		t.Fatal("COS configuration unavailable")
	}
	client := &http.Client{Timeout: 60 * time.Second}
	for _, mode := range []string{"server-put", "presigned-put", "presigned-octet-stream", "presigned-no-type", "cloudflare-transfer"} {
		t.Run(mode, func(t *testing.T) {
			id := make([]byte, 16)
			if _, err := rand.Read(id); err != nil {
				t.Fatal("identity unavailable")
			}
			key := common.COSPrimaryVideoPrefix + hex.EncodeToString(id)
			t.Cleanup(func() {
				cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := DeleteManagedVideoObject(cleanup, key); err != nil {
					t.Error("COS cleanup failed")
				}
			})
			if mode == "cloudflare-transfer" {
				keyringBytes, err := os.ReadFile(os.Getenv("R2_DELIVERY_SIGNING_KEY_FILE"))
				if err != nil {
					t.Fatal("transfer keyring unavailable")
				}
				ring, err := parseDeliveryKeyring(string(keyringBytes))
				if err != nil {
					t.Fatal("transfer keyring invalid")
				}
				previous := imageDelivery
				imageDelivery = newLegacyImageDelivery()
				imageDelivery.keyring, imageDelivery.deliveryBaseURL = ring, os.Getenv("COS_TRANSFER_BASE_URL")
				t.Cleanup(func() { imageDelivery = previous })
				job := &model.VideoDelivery{ObjectKey: key, SourceURL: os.Getenv("COS_TRANSFER_SOURCE_URL")}
				began := time.Now()
				size, err := cosVideoStore.TransferVideo(ctx, job)
				if err != nil || size != int64(len(payload)) {
					t.Fatal("off-origin transfer failed or size mismatched")
				}
				t.Logf("off_origin_bytes=%d elapsed_ms=%d", size, time.Since(began).Milliseconds())
				if _, err := cosVideoStore.TransferVideo(ctx, job); err != nil {
					t.Fatal("completed transfer reuse failed")
				}
				signed, err := cosVideoStore.presignTransferPut(ctx, key)
				if err != nil {
					t.Fatal("conditional PUT signing failed")
				}
				req, _ := http.NewRequestWithContext(ctx, http.MethodPut, signed, bytes.NewReader([]byte("x")))
				req.Header.Set("x-cos-forbid-overwrite", "true")
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal("overwrite probe transport failed")
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusConflict {
					t.Fatalf("COS must refuse overwrite, status=%d", resp.StatusCode)
				}
			} else if mode == "server-put" {
				response := videoContentResponse(ctx, io.NopCloser(bytes.NewReader(payload)), int64(len(payload)), "video/mp4")
				if _, err := storeVideoTaskContent(ctx, key, response); err != nil {
					t.Fatal("COS direct upload failed")
				}
			} else {
				signed, err := cosVideoStore.PresignPut(ctx, key, managedVideoUploadTTL)
				if err != nil {
					t.Fatal("COS PUT signing failed")
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodPut, signed, bytes.NewReader(payload))
				if err != nil {
					t.Fatal("PUT request unavailable")
				}
				if mode == "presigned-put" {
					req.Header.Set("Content-Type", "video/mp4")
				} else if mode == "presigned-octet-stream" {
					req.Header.Set("Content-Type", "application/octet-stream")
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal("COS presigned PUT transport failed")
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Fatalf("COS presigned PUT status=%d", resp.StatusCode)
				}
			}
			signed, err := ManagedVideoDeliveryURL(ctx, key)
			if err != nil {
				t.Fatal("COS read signing failed")
			}
			u, err := url.Parse(signed)
			if err != nil {
				t.Fatal("invalid signed URL")
			}
			anonymous := *u
			anonymous.RawQuery = ""
			for _, tc := range []struct {
				name, target, rangeValue string
				status                   int
				want                     []byte
			}{
				{"full", signed, "", 200, payload}, {"range", signed, "bytes=10-99", 206, payload[10:100]}, {"private", anonymous.String(), "", 403, nil},
			} {
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, tc.target, nil)
				if tc.rangeValue != "" {
					req.Header.Set("Range", tc.rangeValue)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("%s transport failed", tc.name)
				}
				got, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(payload)+1)))
				resp.Body.Close()
				if err != nil || resp.StatusCode != tc.status || (tc.want != nil && !bytes.Equal(got, tc.want)) {
					t.Fatalf("%s mismatch status=%d", tc.name, resp.StatusCode)
				}
			}
			t.Logf("mode=%s bytes=%d sha256=%x", mode, len(payload), sha256.Sum256(payload))
		})
	}
}
