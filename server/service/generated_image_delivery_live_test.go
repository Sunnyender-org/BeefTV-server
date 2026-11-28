package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type generatedImageLiveSDKGuard struct {
	r2S3API
	gets, puts, heads atomic.Int32
}

func (s *generatedImageLiveSDKGuard) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	s.gets.Add(1)
	return nil, errors.New("probe API media GET forbidden")
}

func (s *generatedImageLiveSDKGuard) PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	s.puts.Add(1)
	return nil, errors.New("probe API media PUT forbidden")
}

func (s *generatedImageLiveSDKGuard) HeadObject(ctx context.Context, in *s3.HeadObjectInput, opts ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	s.heads.Add(1)
	return s.r2S3API.HeadObject(ctx, in, opts...)
}

type generatedImageLiveWorkerCounter struct {
	http.RoundTripper
	host  string
	calls atomic.Int32
}

func (s *generatedImageLiveWorkerCounter) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == s.host && req.URL.Path == "/internal/cos-image-transfer" {
		s.calls.Add(1)
	}
	return s.RoundTripper.RoundTrip(req)
}

func generatedImageLiveCheck(t *testing.T, stage string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("stage=%s code=%s", stage, storageDiagnosticCode(err))
	}
}

// Run only after review with GENERATED_IMAGE_DELIVERY_LIVE_PROBE=1. Uses the
// existing COS/signing secret-file configuration and the existing validator and
// Worker URL variables. One owned PNG, a disposable local SQLite lease DB, and
// three random owned object keys; no model API, production DB or wallet access.
func TestGeneratedImageDeliveryLiveProbe(t *testing.T) {
	if os.Getenv("GENERATED_IMAGE_DELIVERY_LIVE_PROBE") != "1" {
		t.Skip("opt-in synthetic CF/COS generated-image probe")
	}
	validator := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL"))
	worker := strings.TrimRight(strings.TrimSpace(os.Getenv("R2_DELIVERY_BASE_URL")), "/")
	for _, endpoint := range []string{validator, worker} {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			t.Fatal("stage=config code=endpoint_invalid")
		}
	}
	secret, err := common.ReadRestrictedSecretFile("R2_DELIVERY_SIGNING_KEY", "R2_DELIVERY_SIGNING_KEY_FILE")
	generatedImageLiveCheck(t, "signing_config", err)
	keyring, err := parseDeliveryKeyring(secret)
	generatedImageLiveCheck(t, "signing_keyring", err)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "probe.sqlite")), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	generatedImageLiveCheck(t, "local_database", err)
	generatedImageLiveCheck(t, "local_schema", db.AutoMigrate(&model.COSObjectLease{}))
	oldDB, oldCOS, oldMedia := model.DB, cosObjectStore, mediaStorageBackend
	model.DB = db
	t.Cleanup(func() {
		model.DB, cosObjectStore, mediaStorageBackend = oldDB, oldCOS, oldMedia
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	generatedImageLiveCheck(t, "cos_config", initCOSObjectStore(ctx))
	store := cosObjectStore
	if store == nil || !validReferenceValidatorHost(store.bucket+".cos."+os.Getenv("COS_OBJECT_REGION")+".myqcloud.com") {
		t.Fatal("stage=config code=cos_host_invalid")
	}
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{Mode: ImageDeliveryModeCOSRedirect, Store: store, Keyring: keyring, DeliveryBaseURL: worker})
	t.Cleanup(SetImageDeliveryForTest(delivery))
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	workerURL, _ := url.Parse(worker)
	counter := &generatedImageLiveWorkerCounter{RoundTripper: http.DefaultTransport, host: workerURL.Host}
	oldTransport := http.DefaultTransport
	http.DefaultTransport = counter
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	var runID [16]byte
	_, err = rand.Read(runID[:])
	generatedImageLiveCheck(t, "identity", err)
	identity := "synthetic-probe:" + hex.EncodeToString(runID[:])
	sourceKey, err := generatedImageKey(identity + ":source")
	generatedImageLiveCheck(t, "source_identity", err)
	targetKey, err := generatedImageKey(identity)
	generatedImageLiveCheck(t, "target_identity", err)
	auditKey, err := BuildCOSObjectKey(ObjectKindArtifactImage, runID[:])
	generatedImageLiveCheck(t, "audit_identity", err)
	ownedKeys := []string{sourceKey, targetKey, auditKey}
	// Register before the first write, including ambiguous writes that return an
	// error after COS has committed. Never enumerate or remove unrelated objects.
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		removed := 0
		for _, key := range ownedKeys {
			if err := store.Delete(cleanup, key); err != nil {
				t.Errorf("stage=cleanup code=%s", storageDiagnosticCode(err))
				continue
			}
			if _, err := store.Head(cleanup, key); !isObjectNotFound(err) {
				t.Error("stage=cleanup code=absence_unverified")
				continue
			}
			removed++
		}
		t.Logf("cleanup_verified_objects=%d", removed)
	})
	large := os.Getenv("GENERATED_IMAGE_DELIVERY_LIVE_LARGE") == "1"
	width, height := 768, 512
	if large {
		width, height = 4096, 4096
	}
	pixels := image.NewNRGBA(image.Rect(0, 0, width, height))
	_, err = rand.Read(pixels.Pix)
	generatedImageLiveCheck(t, "synthetic_pixels", err)
	if large {
		for i := 3; i < len(pixels.Pix); i += 4 {
			pixels.Pix[i] = 255
		}
	}
	var encoded bytes.Buffer
	generatedImageLiveCheck(t, "synthetic_png", png.Encode(&encoded, pixels))
	data := encoded.Bytes()
	if (!large && (len(data) < 1<<20 || len(data) > 3<<20)) || (large && (len(data) <= 30<<20 || len(data) > 60<<20)) {
		t.Fatal("stage=synthetic_png code=size_invalid")
	}
	digest := sha256.Sum256(data)
	// Test setup is the only SDK media PUT. It uploads only locally-made bytes;
	// the production orchestration below runs under the deny guard.
	if large {
		// Setup also exercises the compatibility bridge, without depending on
		// the known slow API-to-COS direct route. These are synthetic bytes;
		// the production URL orchestration below still denies all SDK media I/O.
		err = store.putReferenceImage(ctx, sourceKey, data, "image/png")
	} else {
		_, err = store.Put(ctx, sourceKey, bytes.NewReader(data), "image/png")
	}
	generatedImageLiveCheck(t, "source_upload", err)
	sourceURL, err := store.signedObjectURL(ctx, sourceKey, 2*time.Minute, "")
	generatedImageLiveCheck(t, "source_capability", err)
	guard := &generatedImageLiveSDKGuard{r2S3API: store.api}
	store.api = guard
	started := time.Now()
	object, err := storeGeneratedImageURL(ctx, sourceURL, identity)
	generatedImageLiveCheck(t, "transfer_validate", err)
	if object.Key != targetKey || object.SizeBytes != int64(len(data)) || object.ContentType != "image/png" || object.SHA256Hex != hex.EncodeToString(digest[:]) {
		t.Fatal("stage=transfer_validate code=claims_mismatch")
	}
	if counter.calls.Load() != 1 {
		t.Fatal("stage=transfer_validate code=transfer_count_invalid")
	}
	// The original source disappears before retry, so recovery must use the
	// existing immutable destination. Count the control requests independently.
	generatedImageLiveCheck(t, "remove_source", store.Delete(ctx, sourceKey))
	replay, err := storeGeneratedImageURL(ctx, sourceURL, identity)
	generatedImageLiveCheck(t, "recovery", err)
	if replay != object || counter.calls.Load() != 1 {
		t.Fatal("stage=recovery code=object_or_transfer_changed")
	}
	_, err = InspectManagedImage(ctx, store, object.Key, object.SizeBytes, object.ContentType, strings.Repeat("00", sha256.Size), validator)
	if !errors.Is(err, errVideoReferenceUploadMismatch) {
		t.Fatal("stage=digest_negative code=mismatch_not_rejected")
	}
	if !large {
		copied, _, err := copyR2MediaArtifact(ctx, store, object.Key, auditKey, MaxArtifactUploadFileSize)
		generatedImageLiveCheck(t, "audit_copy", err)
		if copied.Key == object.Key || copied.SizeBytes != object.SizeBytes {
			t.Fatal("stage=audit_copy code=independent_copy_invalid")
		}
	} else {
		// The online-console artifact product has a separate 20MiB upload
		// contract. This probe owns generated delivery, not that product.
		t.Log("audit_copy=skipped_separate_artifact_contract")
	}
	generatedImageLiveCheck(t, "remove_audit", store.Delete(ctx, auditKey))
	_, err = store.Head(ctx, object.Key)
	generatedImageLiveCheck(t, "source_after_audit_delete", err)
	if guard.gets.Load() != 0 || guard.puts.Load() != 0 || guard.heads.Load() == 0 {
		t.Fatal("stage=orchestration code=api_media_operation_attempted")
	}

	// Acceptance reads are explicit HTTP requests, separately counted from API
	// orchestration. Never log a capability, response body or raw network error.
	httpCalls, httpBytes := 0, 0
	probe := func(method, location, byteRange string, limit int64) (int, []byte, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, location, nil)
		if method == http.MethodPost {
			req, err = http.NewRequestWithContext(ctx, method, location, strings.NewReader("{}"))
		}
		generatedImageLiveCheck(t, "acceptance_request", err)
		req.Header.Set("Accept-Encoding", "identity")
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		response, err := referenceValidatorClient().Do(req)
		generatedImageLiveCheck(t, "acceptance_transport", err)
		httpCalls++
		body, readErr := io.ReadAll(io.LimitReader(response.Body, limit+1))
		closeErr := response.Body.Close()
		generatedImageLiveCheck(t, "acceptance_body", readErr)
		generatedImageLiveCheck(t, "acceptance_close", closeErr)
		httpBytes += len(body)
		if int64(len(body)) > limit {
			t.Fatal("stage=acceptance_body code=body_limit")
		}
		return response.StatusCode, body, response.Header
	}
	readURL, err := store.signedObjectURL(ctx, object.Key, 2*time.Minute, "")
	generatedImageLiveCheck(t, "read_capability", err)
	status, full, _ := probe(http.MethodGet, readURL, "", object.SizeBytes)
	if status != http.StatusOK || !bytes.Equal(full, data) || sha256.Sum256(full) != digest {
		t.Fatalf("stage=signed_get code=readback_mismatch status=%d", status)
	}
	presigner, ok := store.getPresigner.(*s3.PresignClient)
	if !ok {
		t.Fatal("stage=signed_head code=signer_unavailable")
	}
	head, err := presigner.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(object.Key)}, func(o *s3.PresignOptions) { o.Expires = 2 * time.Minute })
	generatedImageLiveCheck(t, "head_capability", err)
	status, _, headers := probe(http.MethodHead, head.URL, "", 0)
	if status != http.StatusOK || headers.Get("Content-Length") != fmt.Sprint(object.SizeBytes) {
		t.Fatalf("stage=signed_head code=metadata_mismatch status=%d", status)
	}
	status, part, headers := probe(http.MethodGet, readURL, "bytes=0-63", 64)
	if status != http.StatusPartialContent || !bytes.Equal(part, data[:64]) || headers.Get("Content-Range") != fmt.Sprintf("bytes 0-63/%d", len(data)) {
		t.Fatalf("stage=signed_range code=range_mismatch status=%d", status)
	}
	public, err := url.Parse(readURL)
	generatedImageLiveCheck(t, "anonymous_url", err)
	public.RawQuery = ""
	status, _, _ = probe(http.MethodGet, public.String(), "", 4096)
	if status != http.StatusForbidden {
		t.Fatalf("stage=anonymous_get code=private_access_not_denied status=%d", status)
	}
	for _, endpoint := range []string{validator, worker + "/internal/cos-image-transfer"} {
		status, _, _ = probe(http.MethodPost, endpoint, "", 4096)
		if status != http.StatusForbidden {
			t.Fatalf("stage=unsigned_control code=authorization_not_denied status=%d", status)
		}
	}
	t.Logf("generated_image bytes=%d elapsed_ms=%d api_sdk_gets=%d api_sdk_puts=%d api_sdk_heads=%d worker_transfers=%d acceptance_http_calls=%d acceptance_http_bytes=%d recovery=verified digest_negative=verified anonymous=403 unsigned=403 cleanup=scheduled", len(data), time.Since(started).Milliseconds(), guard.gets.Load(), guard.puts.Load(), guard.heads.Load(), counter.calls.Load(), httpCalls, httpBytes)
}
