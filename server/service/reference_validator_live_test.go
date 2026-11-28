package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type referenceLiveNoSDKRead struct {
	r2S3API
	attempts int
}

func (s *referenceLiveNoSDKRead) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	s.attempts++
	return nil, fmt.Errorf("API media GET is forbidden in offload probe")
}

// Owned synthetic media only. The SQLite lease DB is local and disposable;
// this process cannot create a model task or charge a production wallet.
func TestReferenceValidatorLiveProbe(t *testing.T) {
	if os.Getenv("REFERENCE_VALIDATOR_LIVE_PROBE") != "1" {
		t.Skip("opt-in isolated validator/COS probe")
	}
	if os.Getenv("REFERENCE_VALIDATOR_URL") == "" {
		t.Fatal("validator endpoint missing")
	}
	setupCOSObjectFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err := initCOSObjectStore(ctx); err != nil || cosObjectStore == nil {
		t.Fatal("COS probe configuration invalid")
	}
	secret, err := common.ReadRestrictedSecretFile("R2_DELIVERY_SIGNING_KEY", "R2_DELIVERY_SIGNING_KEY_FILE")
	if err != nil {
		t.Fatal("probe keyring unavailable")
	}
	keyring, err := parseDeliveryKeyring(secret)
	if err != nil {
		t.Fatal("probe keyring invalid")
	}
	delivery := newLegacyImageDelivery()
	delivery.keyring = keyring
	t.Cleanup(SetImageDeliveryForTest(delivery))
	previousStore := transientObjectStore
	transientObjectStore = nil
	t.Cleanup(func() { transientObjectStore = previousStore })
	guard := &referenceLiveNoSDKRead{r2S3API: cosObjectStore.api}
	cosObjectStore.api = guard
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		var leases []model.COSObjectLease
		if err := model.DB.Find(&leases).Error; err != nil {
			t.Error("owned cleanup list unavailable")
			return
		}
		for _, lease := range leases {
			if err := cosObjectStore.Delete(cleanup, lease.ObjectKey); err != nil {
				t.Errorf("cleanup code=%s", storageDiagnosticCode(err))
				continue
			}
			if _, err := cosObjectStore.Head(cleanup, lease.ObjectKey); !isObjectNotFound(err) {
				t.Errorf("owned absence not verified code=%s", storageDiagnosticCode(err))
			}
		}
		t.Logf("cleanup_verified_objects=%d api_sdk_get_attempts=%d", len(leases), guard.attempts)
	})
	pixels := image.NewNRGBA(image.Rect(0, 0, 1024, 768))
	if _, err = rand.Read(pixels.Pix); err != nil {
		t.Fatal("synthetic pixels unavailable")
	}
	var encoded bytes.Buffer
	if err = png.Encode(&encoded, pixels); err != nil {
		t.Fatal("synthetic PNG unavailable")
	}
	video, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	if err != nil {
		t.Fatal("synthetic video fixture unavailable")
	}
	padding := make([]byte, 200000)
	binary.BigEndian.PutUint32(padding, uint32(len(padding)))
	copy(padding[4:], "free")
	// A trailing free atom keeps the original MP4 valid and its ftyp first,
	// while making the object large enough to exercise actual COS ranges.
	video = append(video, padding...)
	for _, fixture := range []struct {
		kind, mime string
		data       []byte
	}{
		{"image", "image/png", encoded.Bytes()}, {"audio", "audio/wav", referenceWAV(2)}, {"video", "video/mp4", video},
	} {
		started := time.Now()
		digest := sha256.Sum256(fixture.data)
		session, err := CreateVideoReferenceUpload(ctx, 2100000001, 2100000002, VideoReferenceUploadRequest{Kind: fixture.kind, Mime: fixture.mime, Bytes: int64(len(fixture.data)), SHA256: hex.EncodeToString(digest[:])})
		if err != nil {
			t.Fatalf("create kind=%s code=%s", fixture.kind, storageDiagnosticCode(err))
		}
		put, err := http.NewRequestWithContext(ctx, session.UploadMethod, session.UploadURL, bytes.NewReader(fixture.data))
		if err != nil {
			t.Fatal("PUT request invalid")
		}
		for name, value := range session.RequiredHeaders {
			put.Header.Set(name, value)
		}
		response, err := referenceValidatorClient().Do(put)
		if err != nil {
			t.Fatalf("PUT kind=%s code=%s", fixture.kind, storageDiagnosticCode(err))
		}
		_ = response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			t.Fatalf("PUT kind=%s status=%d", fixture.kind, response.StatusCode)
		}
		result, err := CompleteVideoReferenceUpload(ctx, 2100000001, 2100000002, session.Ticket)
		if err != nil {
			t.Fatalf("complete kind=%s code=%s error=%s", fixture.kind, storageDiagnosticCode(err), err)
		}
		if result.SHA256 != hex.EncodeToString(digest[:]) || result.Mime != fixture.mime {
			t.Fatal("completion receipt mismatch")
		}
		replay, err := CompleteVideoReferenceUpload(ctx, 2100000001, 2100000002, session.Ticket)
		if err != nil || replay.SHA256 != result.SHA256 {
			t.Fatal("completion replay failed")
		}
		get, err := http.NewRequestWithContext(ctx, http.MethodGet, result.URL, nil)
		if err != nil {
			t.Fatal("readback request invalid")
		}
		response, err = referenceValidatorClient().Do(get)
		if err != nil {
			t.Fatalf("readback code=%s", storageDiagnosticCode(err))
		}
		data, readErr := io.ReadAll(io.LimitReader(response.Body, int64(len(fixture.data))+1))
		response.Body.Close()
		if readErr != nil || response.StatusCode != 200 || !bytes.Equal(data, fixture.data) {
			t.Fatal("owned readback differs")
		}
		if guard.attempts != 0 {
			t.Fatal("API SDK tried to download media")
		}
		t.Logf("owned kind=%s bytes=%d complete_replay_readback_ms=%d api_sdk_gets=0", fixture.kind, len(fixture.data), time.Since(started).Milliseconds())
	}
}
