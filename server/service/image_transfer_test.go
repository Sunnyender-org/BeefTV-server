package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func imageTransferFixture(t *testing.T) (*generatedDeliveryFixture, *model.Task, model.ImageSubmission) {
	t.Helper()
	task := seedRecoverableImage(t, model.WalletMarketDomestic)
	f := newGeneratedDeliveryFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}))
	require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.ImageTransfer{}).Error)
	key, err := BuildCOSObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{0x69}, 16))
	require.NoError(t, err)
	receipt := model.ImageSubmission{ID: strings.Repeat("ab", 32), OwnerNonce: strings.Repeat("cd", 16), RequestHash: strings.Repeat("ef", 32), RequestID: "original-request", CreatedAt: time.Now().Unix(), StorageKey: key, ResponseCode: 200, ResponseType: "application/json"}
	require.NoError(t, model.DB.Create(&receipt).Error)
	return f, task, receipt
}

func TestImageTransferLarge4KURLAndAlreadyDecodedBytes(t *testing.T) {
	pixels := image.NewNRGBA(image.Rect(0, 0, 4096, 4096))
	for i := 3; i < len(pixels.Pix); i += 4 {
		pixels.Pix[i] = 255
	}
	var encoded bytes.Buffer
	require.NoError(t, (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&encoded, pixels))
	require.Greater(t, encoded.Len(), 30<<20)
	for _, mode := range []string{"url", "decoded_bytes"} {
		t.Run(mode, func(t *testing.T) {
			f, task, receipt := imageTransferFixture(t)
			f.png = encoded.Bytes()
			ctx := WithImageTransferRequest(context.Background(), receipt.RequestID)
			if mode == "url" {
				source := "https://provider.example.invalid/large-4k.png"
				token, handled, err := StabilizeOpenAIImageURL(ctx, source)
				require.NoError(t, err)
				require.True(t, handled)
				require.NotEmpty(t, token)
				original := []byte(`{"data":[{"url":"` + source + `"}],"usage":{"images":1}}`)
				replayed := RewriteRecoveredImageURLs(ctx, receipt, original)
				require.Contains(t, gjson.GetBytes(replayed, "data.0.url").String(), "/v1/images/proxy?t=v2.")
				require.Less(t, len(replayed), 4096)
				var row model.ImageTransfer
				require.NoError(t, model.DB.First(&row, "request_id = ?", receipt.RequestID).Error)
				require.Equal(t, "ready", row.State)
				require.EqualValues(t, encoded.Len(), row.Bytes)
			} else {
				object, err := storeGeneratedImageBytes(ctx, f.png, "image/png", "large-compatibility", ObjectKindTransientImage)
				require.NoError(t, err)
				require.EqualValues(t, encoded.Len(), object.SizeBytes)
				require.EqualValues(t, 1, f.inlineUploads.Load())
			}
			require.EqualValues(t, 1, f.transfers.Load())
			require.EqualValues(t, 2, f.validatorReads.Load())
			require.Zero(t, f.api.mediaGets.Load())
			require.Zero(t, f.api.mediaPuts.Load())
			require.Equal(t, 7000, getUserQuota(t, task.UserId))
			require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
			t.Logf("image_bytes=%d api_media_get=0 api_media_put=0", encoded.Len())
		})
	}
}

func TestImageTransferFailedStorageRecoversOriginalReceiptProjection(t *testing.T) {
	f, task, receipt := imageTransferFixture(t)
	ctx := WithImageTransferRequest(context.Background(), receipt.RequestID)
	source := "https://provider.example.invalid/first.png?cap=private"
	original := []byte("{\n  \"data\":[{\"url\":\"" + source + "\",\"name\":\"first\",\"z_index\":2,\"bounding_box\":[1,2,3,4]},{\"url\":\"https://provider.example.invalid/unmatched.png\",\"extra\":true},{\"b64_json\":\"aW5saW5l\",\"url\":\"" + source + "\"}],\"usage\":{\"generated_images\":3},\"unknown\":{\"keep\":[1,2]}}\n")
	_, err := GetArtifactObjectStore().Put(context.Background(), receipt.StorageKey, bytes.NewReader(original), "application/json")
	require.NoError(t, err)
	f.failNextURLTransfer.Store(true)
	token, handled, err := StabilizeOpenAIImageURL(ctx, source)
	require.Error(t, err)
	require.True(t, handled)
	require.Empty(t, token)
	var row model.ImageTransfer
	require.NoError(t, model.DB.First(&row, "request_id = ?", receipt.RequestID).Error)
	require.Equal(t, "pending", row.State)
	require.Equal(t, receipt.CreatedAt, row.CreatedAt)
	require.Equal(t, receipt.CreatedAt+86400, row.ExpiresAt)
	require.Equal(t, original, RewriteRecoveredImageURLs(ctx, receipt, original))
	require.NoError(t, model.DB.Model(&row).Update("next_attempt", 0).Error)
	require.NoError(t, RecoverImageTransfers(context.Background()))
	require.NoError(t, model.DB.First(&row, "id = ?", row.ID).Error)
	require.Equal(t, "ready", row.State)
	require.EqualValues(t, 2, f.transfers.Load(), "one failed transfer and one storage-only recovery")
	result := RewriteRecoveredImageURLs(ctx, receipt, original)
	require.Contains(t, gjson.GetBytes(result, "data.0.url").String(), "/v1/images/proxy?t=v2.")
	require.Equal(t, "https://provider.example.invalid/unmatched.png", gjson.GetBytes(result, "data.1.url").String())
	require.Equal(t, source, gjson.GetBytes(result, "data.2.url").String(), "explicit Base64 output stays byte-compatible")
	for _, path := range []string{"data.0.name", "data.0.z_index", "data.0.bounding_box", "data.1.extra", "data.2.b64_json", "usage", "unknown"} {
		require.Equal(t, gjson.GetBytes(original, path).Raw, gjson.GetBytes(result, path).Raw, path)
	}
	reader, _, err := GetArtifactObjectStore().Get(context.Background(), receipt.StorageKey)
	require.NoError(t, err)
	saved, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, original, saved, "the original complete response object is never modified")
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.Equal(t, 7000, getUserQuota(t, task.UserId))
	require.Equal(t, 7000, getTokenRemainQuota(t, task.PrivateData.TokenId))
	require.Equal(t, task.PrivateData.BillingState, readTask(t, task.ID).PrivateData.BillingState)
	// Another request can return the same mutable URL, but cannot use this job.
	other := receipt
	other.RequestID = "other-request"
	require.Equal(t, original, RewriteRecoveredImageURLs(ctx, other, original))
	other = receipt
	other.CreatedAt--
	require.Equal(t, original, RewriteRecoveredImageURLs(ctx, other, original))
}

func TestImageTransferLostACKAndValidatorFailureReuseSameObject(t *testing.T) {
	for _, fault := range []string{"lost_ack", "validator_unavailable"} {
		t.Run(fault, func(t *testing.T) {
			f, _, receipt := imageTransferFixture(t)
			source := "https://provider.example.invalid/original.png"
			ctx := WithImageTransferRequest(context.Background(), receipt.RequestID)
			if fault == "lost_ack" {
				f.lostReceipt.Store(true)
				// A committed PUT plus failed immediate HEAD leaves the outbox
				// pending. Recovery checks the original key before any upload.
				f.api.failNextExistingHead.Store(true)
			} else {
				f.validatorFails.Store(true)
			}
			_, _, err := StabilizeOpenAIImageURL(ctx, source)
			require.Error(t, err)
			var row model.ImageTransfer
			require.NoError(t, model.DB.First(&row, "request_id = ?", receipt.RequestID).Error)
			key := row.ObjectKey
			f.validatorFails.Store(false)
			require.NoError(t, model.DB.Model(&row).Update("next_attempt", 0).Error)
			require.NoError(t, RecoverImageTransfers(context.Background()))
			require.NoError(t, model.DB.First(&row, "id = ?", row.ID).Error)
			require.Equal(t, "ready", row.State)
			require.Equal(t, key, row.ObjectKey)
			require.EqualValues(t, 1, f.transfers.Load(), "a committed object must not be fetched or uploaded twice")
			require.Zero(t, f.api.mediaGets.Load())
			require.Zero(t, f.api.mediaPuts.Load())
		})
	}
}

func TestImageTransferRestartRecoveryUsesPersistentIdentity(t *testing.T) {
	_, _, _ = setupCOSObjectFixture(t) // A real file-backed SQLite database.
	f := newGeneratedDeliveryFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ImageSubmission{}, &model.ImageTransfer{}))
	source := "https://provider.example.invalid/restart.png"
	ctx := WithImageTransferRequest(context.Background(), "restart-request")
	f.failNextURLTransfer.Store(true)
	_, _, err := StabilizeOpenAIImageURL(ctx, source)
	require.Error(t, err)
	var job model.ImageTransfer
	require.NoError(t, model.DB.First(&job, "request_id = ?", "restart-request").Error)
	require.NoError(t, model.DB.Model(&job).Update("next_attempt", 0).Error)
	// Close all database connections and reopen the same persisted file, as a
	// fresh API process would. No in-memory queue or source map participates.
	var databases []struct{ File string }
	require.NoError(t, model.DB.Raw("PRAGMA database_list").Scan(&databases).Error)
	require.NotEmpty(t, databases)
	old := model.DB
	sql, err := old.DB()
	require.NoError(t, err)
	require.NoError(t, sql.Close())
	reopened, err := gorm.Open(sqlite.Open(databases[0].File), &gorm.Config{})
	require.NoError(t, err)
	model.DB = reopened
	t.Cleanup(func() { s, _ := reopened.DB(); _ = s.Close(); model.DB = old })
	require.NoError(t, RecoverImageTransfers(context.Background()))
	var saved model.ImageTransfer
	require.NoError(t, model.DB.First(&saved, "id = ?", job.ID).Error)
	require.Equal(t, job.ObjectKey, saved.ObjectKey)
	require.Equal(t, job.ExpiresAt, saved.ExpiresAt)
	require.Equal(t, "ready", saved.State)
	require.EqualValues(t, 2, f.transfers.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestImageTransferRejectsUnsafeSourcesAndTamperedScope(t *testing.T) {
	f, _, receipt := imageTransferFixture(t)
	for _, source := range []string{"http://provider.example.invalid/x", "https://user:pass@provider.example.invalid/x", "https://127.0.0.1/x", "https://[::1]/x", "https://169.254.169.254/x", "https://foo.internal/x", "https://api.example.invalid/x", "https://beefapi.com/v1/images/proxy?t=x", "https://provider.example.invalid:8443/x"} {
		_, err := ensureImageTransfer(context.Background(), receipt.RequestID, source)
		require.Error(t, err, source)
	}
	source := "https://provider.example.invalid/a.png"
	row, err := ensureImageTransfer(context.Background(), receipt.RequestID, source)
	require.NoError(t, err)
	// Corrupting a source without updating its bound hash must never reach CF.
	require.NoError(t, model.DB.Model(row).Update("source_url", "https://provider.example.invalid/other.png").Error)
	require.Error(t, RecoverImageTransfers(context.Background()))
	require.Zero(t, f.transfers.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestImageTransferExpiryCannotExtendReceiptOrPublish(t *testing.T) {
	f, _, receipt := imageTransferFixture(t)
	source := "https://provider.example.invalid/expired.png"
	row, err := ensureImageTransfer(context.Background(), receipt.RequestID, source)
	require.NoError(t, err)
	old := time.Now().Add(-25 * time.Hour).Unix()
	require.NoError(t, model.DB.Model(row).Updates(map[string]any{"created_at": old, "expires_at": old + 86400}).Error)
	require.NoError(t, model.DB.Model(&receipt).Update("created_at", old).Error)
	receipt.CreatedAt = old
	require.NoError(t, RecoverImageTransfers(context.Background()))
	require.NoError(t, model.DB.First(row, "id = ?", row.ID).Error)
	require.Equal(t, "expired", row.State)
	require.Empty(t, row.SourceURL)
	_, err = ensureImageTransfer(context.Background(), receipt.RequestID, source)
	require.Error(t, err)
	require.Zero(t, f.transfers.Load())
}

func TestImageTransferReadyMetadataMismatchNeverOverwrites(t *testing.T) {
	f, _, receipt := imageTransferFixture(t)
	source := "https://provider.example.invalid/metadata.png"
	ctx := WithImageTransferRequest(context.Background(), receipt.RequestID)
	_, _, err := StabilizeOpenAIImageURL(ctx, source)
	require.NoError(t, err)
	var row model.ImageTransfer
	require.NoError(t, model.DB.First(&row, "request_id = ?", receipt.RequestID).Error)
	f.api.mu.Lock()
	f.api.objects[row.ObjectKey] = memoryStoredObject{Body: []byte("conflicting-body"), ContentType: "image/png"}
	f.api.mu.Unlock()
	body := []byte(`{"data":[{"url":"` + source + `"}],"usage":{"images":1}}`)
	require.Equal(t, body, RewriteRecoveredImageURLs(ctx, receipt, body))
	_, _, err = StabilizeOpenAIImageURL(ctx, source)
	require.Error(t, err)
	require.EqualValues(t, 1, f.transfers.Load())
	stored, err := f.api.fakeS3.GetObject(ctx, &s3.GetObjectInput{Key: aws.String(row.ObjectKey)})
	require.NoError(t, err)
	data, err := io.ReadAll(stored.Body)
	require.NoError(t, err)
	require.NoError(t, stored.Body.Close())
	require.Equal(t, "conflicting-body", string(data))
}

func TestImageTransferHeartbeatCancelsLostLeaseDuringSlowControlRequest(t *testing.T) {
	f, _, receipt := imageTransferFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release); server.Close() })
	previous := getImageDelivery().deliveryBaseURL
	getImageDelivery().deliveryBaseURL = server.URL
	t.Cleanup(func() { getImageDelivery().deliveryBaseURL = previous })
	ctx, cancel := context.WithTimeout(WithImageTransferRequest(context.Background(), receipt.RequestID), 25*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, _, err := StabilizeOpenAIImageURL(ctx, "https://provider.example.invalid/slow.png")
		finished <- err
	}()
	<-entered
	var row model.ImageTransfer
	require.NoError(t, model.DB.First(&row, "request_id = ?", receipt.RequestID).Error)
	require.NoError(t, model.DB.Model(&row).Update("lease_id", "another-node").Error)
	select {
	case err := <-finished:
		require.Error(t, err)
		require.NoError(t, ctx.Err(), "the independent heartbeat canceled before the caller deadline")
	case <-ctx.Done():
		t.Fatal("lost lease did not cancel the active control request")
	}
	require.NoError(t, model.DB.First(&row, "id = ?", row.ID).Error)
	require.Equal(t, "pending", row.State)
	require.Equal(t, "another-node", row.LeaseID, "the old worker cannot publish or requeue another owner's claim")
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}

func TestImageTransferCOSDeadlineBoundsSyncWait(t *testing.T) {
	_, _, _ = imageTransferFixture(t)
	orig := cosImageSyncTransferTimeout
	cosImageSyncTransferTimeout = 25 * time.Second
	t.Cleanup(func() { cosImageSyncTransferTimeout = orig })

	before := time.Now()
	ctx, cancel := StableOpenAIImageContext(context.Background())
	defer cancel()
	deadline, bounded := ctx.Deadline()
	require.True(t, bounded, "sync CF-to-COS image transfer must be bounded below edge proxy cutoffs")
	remaining := time.Until(deadline)
	require.Greater(t, remaining, 20*time.Second)
	require.LessOrEqual(t, deadline.Sub(before), 26*time.Second)

	// A shorter parent deadline must be preserved.
	shortParent, shortCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shortCancel()
	ctx, cancel = StableOpenAIImageContext(shortParent)
	defer cancel()
	wantShort, _ := shortParent.Deadline()
	gotShort, _ := ctx.Deadline()
	require.Equal(t, wantShort, gotShort)

	// A longer parent deadline must be capped to the sync transfer budget.
	longParent, longCancel := context.WithTimeout(context.Background(), time.Hour)
	defer longCancel()
	ctx, cancel = StableOpenAIImageContext(longParent)
	defer cancel()
	gotLong, _ := ctx.Deadline()
	require.Less(t, time.Until(gotLong), 26*time.Second)

	// Environment override is respected when positive.
	t.Setenv("COS_IMAGE_SYNC_TRANSFER_TIMEOUT_SECONDS", "12")
	ctx, cancel = StableOpenAIImageContext(context.Background())
	defer cancel()
	gotEnv, bounded := ctx.Deadline()
	require.True(t, bounded)
	require.Greater(t, time.Until(gotEnv), 9*time.Second)
	require.LessOrEqual(t, time.Until(gotEnv), 13*time.Second)
}

func TestImageTransferCFReceiptSizeMismatchCannotPublish(t *testing.T) {
	for _, delta := range []int64{1, -1, -83} {
		t.Run(fmt.Sprint("size_delta_", delta), func(t *testing.T) {
			f, _, receipt := imageTransferFixture(t)
			f.receiptSizeDelta.Store(delta)
			source := "https://provider.example.invalid/unknown-source-length.png"
			ctx := WithImageTransferRequest(context.Background(), receipt.RequestID)
			// The API receives no source Content-Length. The completed Worker
			// byte count must agree with our independent COS HEAD instead.
			token, handled, err := StabilizeOpenAIImageURL(ctx, source)
			require.True(t, handled)
			require.Error(t, err)
			require.Empty(t, token)
			var row model.ImageTransfer
			require.NoError(t, model.DB.First(&row, "request_id = ?", receipt.RequestID).Error)
			require.Equal(t, "pending", row.State)
			require.Empty(t, row.SHA256)
			body := []byte(`{"data":[{"url":"` + source + `"}],"unknown":true}`)
			require.Equal(t, body, RewriteRecoveredImageURLs(ctx, receipt, body))
			require.Zero(t, f.api.mediaGets.Load())
			require.Zero(t, f.api.mediaPuts.Load())
		})
	}
}

func TestImageTransferControlReceiptUsesCOSImageLimit(t *testing.T) {
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"size":%d}`, int64(1<<30))
	}))
	t.Cleanup(server.Close)
	for _, domain := range []string{"cos-image-transfer-v1", "cos-image-upload-v1", "cos-video-transfer-v1", "cos-receipt-upload-v1"} {
		req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(`{}`))
		require.NoError(t, err)
		size, err := sendMediaTransfer(req, ring, domain, []byte(`{}`))
		if domain == "cos-receipt-upload-v1" {
			require.Error(t, err, "receipt limit remains smaller than the image/video limit")
			var control *videoTransferError
			require.True(t, errors.As(err, &control))
			require.Equal(t, "worker_receipt_invalid", control.Code)
		} else {
			require.NoError(t, err)
			require.EqualValues(t, 1<<30, size)
		}
	}
	overVideo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"size":%d}`, int64(MaxManagedVideoBytes)+1)
	}))
	t.Cleanup(overVideo.Close)
	req, err := http.NewRequest(http.MethodPost, overVideo.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	_, err = sendMediaTransfer(req, ring, "cos-video-transfer-v1", []byte(`{}`))
	require.Error(t, err, "video transfer receipt over MaxManagedVideoBytes must fail")
}

func TestMediaTransferPreservesHTTPStatusWhenNon200BodyIsNotJSON(t *testing.T) {
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x56), nil)
	require.NoError(t, err)
	for _, tc := range []struct {
		status    int
		body      string
		retryable bool
	}{
		{http.StatusNotFound, "404 page not found\n", false},
		{http.StatusForbidden, "", false},
		{http.StatusBadGateway, strings.Repeat("x", 5000), true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(`{}`))
		require.NoError(t, err)
		_, err = sendMediaTransfer(req, ring, "cos-video-transfer-v1", []byte(`{}`))
		server.Close()
		require.Error(t, err)
		var control *videoTransferError
		require.True(t, errors.As(err, &control))
		require.Equal(t, fmt.Sprintf("worker_http_%d", tc.status), control.Code)
		require.Equal(t, tc.status, control.WorkerStatus)
		require.Equal(t, tc.retryable, retryableCOSReferenceTransfer(err))
	}
}

func TestTransferCOSImageControlPrimaryTimeoutFallsBackToDomestic(t *testing.T) {
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x57), nil)
	require.NoError(t, err)

	origTimeout := cosImageTransferPrimaryTimeout
	cosImageTransferPrimaryTimeout = 80 * time.Millisecond
	t.Cleanup(func() { cosImageTransferPrimaryTimeout = origTimeout })

	primaryCanceled := make(chan struct{}, 1)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			select {
			case primaryCanceled <- struct{}{}:
			default:
			}
		case <-time.After(3 * time.Second):
		}
	}))
	t.Cleanup(primary.Close)

	var fallbackHits atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackHits.Add(1)
		_, _ = w.Write([]byte(`{"size":43210}`))
	}))
	t.Cleanup(fallback.Close)

	d := &ImageDelivery{
		keyring:             ring,
		deliveryBaseURL:     primary.URL,
		domesticTransferURL: fallback.URL,
	}
	size, err := transferCOSMediaControl(context.Background(), d, "/internal/cos-image-transfer", "cos-image-transfer-v1", map[string]any{
		"source_url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/layer.png",
	})
	require.NoError(t, err)
	require.EqualValues(t, 43210, size)
	require.EqualValues(t, 1, fallbackHits.Load())
	select {
	case <-primaryCanceled:
	case <-time.After(time.Second):
		t.Fatal("expected primary image transfer request context to cancel on primary timeout")
	}

	// Parent context cancellation must abort without invoking fallback.
	parentCtx, parentCancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		parentCancel()
	}()
	_, err = transferCOSMediaControl(parentCtx, d, "/internal/cos-image-transfer", "cos-image-transfer-v1", map[string]any{
		"source_url": "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/layer.png",
	})
	require.Error(t, err)
	require.EqualValues(t, 1, fallbackHits.Load(), "parent cancellation must not invoke fallback")
}

func TestSendMediaTransferUsesOverseasControlProxyOnlyForLightweightOverseasDomains(t *testing.T) {
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x58), nil)
	require.NoError(t, err)

	var mu sync.Mutex
	var proxiedTargets []string
	snapshotProxied := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), proxiedTargets...)
	}
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proxiedTargets = append(proxiedTargets, r.Host+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"size":12345}`))
	}))
	t.Cleanup(proxyServer.Close)
	t.Setenv("OVERSEAS_CONTROL_PROXY", proxyServer.URL)

	// 1. Lightweight overseas JSON control request routes through OVERSEAS_CONTROL_PROXY.
	req, err := http.NewRequest(http.MethodPost, "http://media.example.invalid/internal/cos-image-transfer", strings.NewReader(`{}`))
	require.NoError(t, err)
	size, err := sendMediaTransfer(req, ring, "cos-image-transfer-v1", []byte(`{}`))
	require.NoError(t, err)
	require.EqualValues(t, 12345, size)
	require.Equal(t, []string{"media.example.invalid/internal/cos-image-transfer"}, snapshotProxied())

	// 2. Loopback domestic validator endpoint bypasses OVERSEAS_CONTROL_PROXY.
	var directHits atomic.Int32
	localValidator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		_, _ = w.Write([]byte(`{"size":6789}`))
	}))
	t.Cleanup(localValidator.Close)
	localReq, err := http.NewRequest(http.MethodPost, localValidator.URL+"/internal/cos-image-transfer", strings.NewReader(`{}`))
	require.NoError(t, err)
	size, err = sendMediaTransfer(localReq, ring, "cos-image-transfer-v1", []byte(`{}`))
	require.NoError(t, err)
	require.EqualValues(t, 6789, size)
	require.EqualValues(t, 1, directHits.Load())
	require.Len(t, snapshotProxied(), 1)

	// 3. Explicit domesticTransferURL with a non-.cn hostname never routes through OVERSEAS_CONTROL_PROXY.
	d := &ImageDelivery{
		keyring:             ring,
		domesticTransferURL: "http://gz-validator.example.invalid",
	}
	_, err = transferCOSMediaControl(context.Background(), d, "/internal/cos-image-transfer", "cos-image-transfer-v1", map[string]any{
		"source_url": "https://bucket-1250000000.cos.ap-guangzhou.myqcloud.com/a.png",
	})
	require.Error(t, err)
	require.Len(t, snapshotProxied(), 1, "domesticTransferURL must never dial OVERSEAS_CONTROL_PROXY even with non-.cn host")

	// 4. Policy matrix: binary uploads, IP literals, single-label/local hosts, and domestic domains never use overseas proxy.
	for _, tc := range []struct {
		rawURL string
		domain string
		want   bool
	}{
		{"https://media.beeftv.app/internal/cos-image-transfer", "cos-image-transfer-v1", true},
		{"https://media.beeftv.app/internal/cos-video-transfer", "cos-video-transfer-v1", true},
		{"https://media.beeftv.app/internal/video-transfer", "video-transfer-v1", true},
		{"https://media.beeftv.app/internal/r2-reference-bridge", "r2-reference-bridge-v1", true},
		{"https://media.beeftv.app/internal/video-archive", "video-archive-v1", true},
		{"https://media.beeftv.app/internal/cos-image-upload", "cos-image-upload-v1", false},
		{"https://media.beeftv.app/internal/cos-receipt-upload", "cos-receipt-upload-v1", false},
		{"https://media.beeftv.app/internal/mps-stage-transfer", "mps-stage-transfer-v1", false},
		{"https://127.0.0.1:9443/internal/cos-image-transfer", "cos-image-transfer-v1", false},
		{"https://203.0.113.10:9443/internal/cos-image-transfer", "cos-image-transfer-v1", false},
		{"https://localhost:9443/internal/cos-image-transfer", "cos-image-transfer-v1", false},
		{"https://validator:9443/internal/cos-image-transfer", "cos-image-transfer-v1", false},
		{"https://validator.internal:9443/internal/cos-image-transfer", "cos-image-transfer-v1", false},
		{"https://transfer.example.cn/internal/cos-image-transfer", "cos-image-transfer-v1", false},
	} {
		probe, err := http.NewRequest(http.MethodPost, tc.rawURL, nil)
		require.NoError(t, err)
		require.Equal(t, tc.want, shouldUseOverseasControlProxyForMediaTransfer(probe, tc.domain), "%s (%s)", tc.rawURL, tc.domain)
	}
}
