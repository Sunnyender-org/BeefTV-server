package middleware

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func imageGuardFixture(t *testing.T, handler gin.HandlerFunc) *gin.Engine {
	t.Helper()
	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; sql.Close() })
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
	restore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
	t.Cleanup(restore)
	r := gin.New()
	r.Use(gin.Recovery(), BodyStorageCleanup())
	r.Use(func(c *gin.Context) {
		c.Set("id", 1)
		token := 2
		if c.GetHeader("X-Test-Token") == "other" {
			token = 3
		}
		common.SetContextKey(c, constant.ContextKeyTokenId, token)
		c.Set(common.RequestIdKey, "original-request")
	})
	r.Use(ImageSubmissionGuard())
	r.POST("/v1/images/generations", handler)
	r.POST("/v1/images/edits", handler)
	return r
}
func imageGuardRequest(body, key string) *http.Request {
	req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	return req
}
func imageGuardCall(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}
func TestImageSubmissionReplayConflictIsolationAndExpiry(t *testing.T) {
	var calls atomic.Int32
	r := imageGuardFixture(t, func(c *gin.Context) {
		calls.Add(1)
		c.Header("X-New-Api-Other-Ratios", `{"n":1}`)
		c.JSON(200, gin.H{"data": []string{"image"}})
	})
	first := imageGuardCall(r, imageGuardRequest(`{"model":"image","n":1}`, "one"))
	require.Equal(t, 200, first.Code)
	repeat := imageGuardCall(r, imageGuardRequest(`{ "n":1, "model":"image" }`, "one"))
	require.Equal(t, first.Body.String(), repeat.Body.String())
	require.Equal(t, "true", repeat.Header().Get("Idempotency-Replayed"))
	require.Equal(t, `{"n":1}`, repeat.Header().Get("X-New-Api-Other-Ratios"))
	require.EqualValues(t, 1, calls.Load())
	require.Equal(t, 409, imageGuardCall(r, imageGuardRequest(`{"n":2}`, "one")).Code)
	req := imageGuardRequest(`{"n":2}`, "one")
	req.Header.Set("X-Test-Token", "other")
	require.Equal(t, 200, imageGuardCall(r, req).Code)
	require.EqualValues(t, 2, calls.Load())
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("1=1").Update("created_at", time.Now().Add(-25*time.Hour).Unix()).Error)
	require.NoError(t, service.CleanupImageReceipts(context.Background(), time.Now()))
	expired := imageGuardCall(r, imageGuardRequest(`{"model":"image","n":1}`, "one"))
	require.Equal(t, 410, expired.Code)
	require.EqualValues(t, 2, calls.Load())
	var n int64
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Count(&n).Error)
	require.EqualValues(t, 2, n)
}
func TestImageSubmissionConcurrentRepeatDoesNotDispatch(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	r := imageGuardFixture(t, func(c *gin.Context) { calls.Add(1); close(entered); <-release; c.JSON(200, gin.H{"ok": true}) })
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- imageGuardCall(r, imageGuardRequest(`{}`, "parallel")) }()
	<-entered
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := imageGuardCall(r, imageGuardRequest(`{}`, "parallel"))
			if w.Code != 409 {
				t.Errorf("duplicate status %d", w.Code)
			}
		}()
	}
	wg.Wait()
	close(release)
	require.Equal(t, 200, (<-done).Code)
	require.EqualValues(t, 1, calls.Load())
	require.Equal(t, 200, imageGuardCall(r, imageGuardRequest(`{}`, "parallel")).Code)
}
func TestImageSubmissionCrashAndMissingReceiptNeverResubmit(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; panic("simulated crash after send") })
	require.Equal(t, 500, imageGuardCall(r, imageGuardRequest(`{}`, "crash")).Code)
	repeat := imageGuardCall(r, imageGuardRequest(`{}`, "crash"))
	require.Equal(t, 409, repeat.Code)
	require.Equal(t, "false", repeat.Header().Get("x-should-retry"))
	require.Equal(t, 1, calls)
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("1=1").Update("created_at", time.Now().Add(-11*time.Minute).Unix()).Error)
	require.Contains(t, imageGuardCall(r, imageGuardRequest(`{}`, "crash")).Body.String(), "image_result_unknown")
}
func TestImageSubmissionSurvivesClientCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) {
		calls++
		cancel()
		require.NoError(t, c.Request.Context().Err())
		c.JSON(200, gin.H{"ok": true})
	})
	req := imageGuardRequest(`{}`, "cancel").WithContext(ctx)
	require.Equal(t, 200, imageGuardCall(r, req).Code)
	require.Equal(t, 200, imageGuardCall(r, imageGuardRequest(`{}`, "cancel")).Code)
	require.Equal(t, 1, calls)
}
func TestImageSubmissionLostStoredResponseNeverResubmits(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; c.JSON(200, gin.H{"ok": true}) })
	require.Equal(t, 200, imageGuardCall(r, imageGuardRequest(`{}`, "lost")).Code)
	var row model.ImageSubmission
	require.NoError(t, model.DB.First(&row).Error)
	require.NoError(t, service.GetArtifactObjectStore().Delete(context.Background(), row.StorageKey))
	require.Equal(t, 503, imageGuardCall(r, imageGuardRequest(`{}`, "lost")).Code)
	require.Equal(t, 1, calls)
}
func TestImageSubmissionMultipartBoundaryAndImageChange(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) {
		calls++
		_, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		c.JSON(200, gin.H{"ok": true})
	})
	makeReq := func(boundary, image string) *http.Request {
		body := "--" + boundary + "\r\nContent-Disposition: form-data; name=\"image\"; filename=\"x.png\"\r\nContent-Type: image/png\r\n\r\n" + image + "\r\n--" + boundary + "--\r\n"
		req := httptest.NewRequest("POST", "/v1/images/edits", strings.NewReader(body))
		req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
		req.Header.Set("Idempotency-Key", "edit")
		return req
	}
	require.Equal(t, 200, imageGuardCall(r, makeReq("first", "same")).Code)
	require.Equal(t, 200, imageGuardCall(r, makeReq("second", "same")).Code)
	require.Equal(t, 409, imageGuardCall(r, makeReq("third", "changed")).Code)
	require.Equal(t, 1, calls)
}

type failingImageReceiptStore struct{ service.ObjectStore }

func (s failingImageReceiptStore) Put(context.Context, string, io.Reader, string) (service.StoredObject, error) {
	return service.StoredObject{}, fmt.Errorf("simulated disk failure")
}
func TestImageSubmissionStorageFailureDoesNotResubmit(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; c.JSON(200, gin.H{"ok": true}) })
	restore := service.SetArtifactObjectStoreForTest(failingImageReceiptStore{service.GetArtifactObjectStore()})
	defer restore()
	first := imageGuardCall(r, imageGuardRequest(`{}`, "disk-full"))
	require.Equal(t, 409, first.Code)
	require.Contains(t, first.Body.String(), "image_result_unknown")
	require.Equal(t, 503, imageGuardCall(r, imageGuardRequest(`{}`, "disk-full")).Code)
	require.Equal(t, 1, calls)
}

func TestImageReceiptCleanupDrainsMultiplePagesAndKeepsIdentities(t *testing.T) {
	imageGuardFixture(t, func(*gin.Context) {})
	rows := make([]model.ImageSubmission, 405)
	for i := range rows {
		rows[i] = model.ImageSubmission{ID: fmt.Sprintf("receipt-%04d", i), OwnerNonce: "fixture", RequestHash: "fixture", CreatedAt: time.Now().Add(-25 * time.Hour).Unix(), StorageKey: fmt.Sprintf("expired/%d.json", i)}
	}
	require.NoError(t, model.DB.CreateInBatches(rows, 50).Error)
	require.NoError(t, service.CleanupImageReceipts(context.Background(), time.Now()))
	var kept, uncleaned int64
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Count(&kept).Error)
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("storage_key <> ?", "").Count(&uncleaned).Error)
	require.EqualValues(t, 405, kept)
	require.Zero(t, uncleaned)
}

func TestImageSubmissionPreservesGinDeferredStatus(t *testing.T) {
	r := imageGuardFixture(t, func(c *gin.Context) {
		c.Status(202)
		require.False(t, c.Writer.Written())
		require.Equal(t, -1, c.Writer.Size())
		c.JSON(201, gin.H{"ok": true})
		require.True(t, c.Writer.Written())
		c.Status(500) // Once written, changing the status is too late.
	})
	first := imageGuardCall(r, imageGuardRequest(`{}`, "status"))
	require.Equal(t, 201, first.Code)
	require.Equal(t, 201, imageGuardCall(r, imageGuardRequest(`{}`, "status")).Code)
}

func TestImageSubmissionMetadataFailureNeverPublishesOrResubmits(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; c.JSON(200, gin.H{"ok": true}) })
	store := service.NewInMemoryObjectStore()
	restore := service.SetArtifactObjectStoreForTest(store)
	defer restore()
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register("test:receipt-db-failure", func(tx *gorm.DB) { tx.AddError(fmt.Errorf("receipt commit unavailable")) }))
	first := imageGuardCall(r, imageGuardRequest(`{}`, "db-failure"))
	require.Equal(t, 409, first.Code)
	require.Zero(t, store.PutCalls)
	require.NoError(t, model.DB.Callback().Update().Remove("test:receipt-db-failure"))
	require.Equal(t, 200, imageGuardCall(r, imageGuardRequest(`{}`, "db-failure")).Code)
	require.Equal(t, 1, calls)
}

func TestImageSubmissionPutFailureRecoversOriginalMultiImageJSON(t *testing.T) {
	calls := 0
	original := "{\n\"data\":[{\"b64_json\":\"Zmlyc3Q=\"},{\"url\":\"https://example.invalid/second\"}],\"usage\":{\"tokens\":7},\"extra\":true}\n"
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; c.Data(200, "application/json", []byte(original)) })
	restore := service.SetArtifactObjectStoreForTest(failingImageReceiptStore{service.GetArtifactObjectStore()})
	require.Equal(t, 409, imageGuardCall(r, imageGuardRequest(`{}`, "recover-original")).Code)
	restore()
	recovered := imageGuardCall(r, imageGuardRequest(`{}`, "recover-original"))
	require.Equal(t, 200, recovered.Code)
	require.Equal(t, original, recovered.Body.String())
	require.Equal(t, 1, calls)
}

func TestImageSubmissionPreflightFailureNeverDispatches(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; c.JSON(200, gin.H{"ok": true}) })
	root := t.TempDir() + "/not-a-directory"
	require.NoError(t, os.WriteFile(root, []byte("blocked"), 0600))
	restore := service.SetImageReceiptSpoolRootForTest(root)
	require.Equal(t, 503, imageGuardCall(r, imageGuardRequest(`{}`, "preflight")).Code)
	require.Zero(t, calls)
	var count int64
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Count(&count).Error)
	require.Zero(t, count)
	restore()
	require.Equal(t, 200, imageGuardCall(r, imageGuardRequest(`{}`, "preflight")).Code)
	require.Equal(t, 1, calls)
}

func TestImageSubmissionReloadRechecksFingerprint(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) { calls++; c.JSON(200, gin.H{"original": true}) })
	require.Equal(t, 200, imageGuardCall(r, imageGuardRequest(`{}`, "reload-race")).Code)
	queries := 0
	// Claim reads the old fingerprint; the next guard read sees a replaced claim.
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register("receipt:replace", func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*model.ImageSubmission); ok && row.ID != "" {
			queries++
			if queries == 2 {
				row.RequestHash = strings.Repeat("ef", 32)
			}
		}
	}))
	defer model.DB.Callback().Query().Remove("receipt:replace")
	replay := imageGuardCall(r, imageGuardRequest(`{}`, "reload-race"))
	require.Equal(t, 409, replay.Code)
	require.Contains(t, replay.Body.String(), "idempotency_conflict")
	require.Equal(t, 1, calls)
}

func TestImageSubmissionTaskIDCanBindDuringFirstResponse(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) {
		calls++
		require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("id = ?", c.GetString("image_submission_id")).Update("task_id", "durable-test").Error)
		c.Data(202, "application/json", []byte(`{"job":"durable-test"}`))
	})
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}))
	first := imageGuardCall(r, imageGuardRequest(`{}`, "durable-first"))
	require.Equal(t, 202, first.Code)
	// The durable reader owns replay. There is no task in this isolated fixture,
	// so its 404 proves that the newly saved generic receipt was not substituted.
	require.Equal(t, 404, imageGuardCall(r, imageGuardRequest(`{}`, "durable-first")).Code)
	require.Equal(t, 1, calls)
}

func TestImageMediaProtocolFingerprintConflictsWithinOriginalIdentity(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) {
		calls++
		c.Data(200, "application/json", []byte(`{"data":[{"b64_json":"legacy-frozen"}],"usage":{"total_tokens":7}}`))
	})
	body := `{"model":"opaque","prompt":"cat"}`
	original := imageGuardCall(r, imageGuardRequest(body, "same-original-key"))
	require.Equal(t, 200, original.Code)
	changed := imageGuardRequest(body, "same-original-key")
	changed.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	conflict := imageGuardCall(r, changed)
	require.Equal(t, 400, conflict.Code)
	require.Equal(t, 1, calls)
	var rows int64
	require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Count(&rows).Error)
	require.EqualValues(t, 1, rows)
	repeat := imageGuardCall(r, imageGuardRequest(body, "same-original-key"))
	require.Equal(t, original.Body.String(), repeat.Body.String())
	require.Equal(t, 1, calls)
	bad := imageGuardRequest(body, "new-key")
	bad.Header.Set(service.MediaProtocolHeader, "direct-media-v99")
	require.Equal(t, 400, imageGuardCall(r, bad).Code)
	require.Equal(t, 1, calls)
	fresh := imageGuardRequest(body, "new-key")
	fresh.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	require.Equal(t, 400, imageGuardCall(r, fresh).Code)
	require.Equal(t, 1, calls)
	changedBack := imageGuardRequest(body, "new-key")
	require.Equal(t, 200, imageGuardCall(r, changedBack).Code)
	require.Equal(t, 2, calls)
}

func TestImageDeliveryPreferenceFingerprintAndReplayHeaders(t *testing.T) {
	calls := 0
	r := imageGuardFixture(t, func(c *gin.Context) {
		calls++
		if service.DirectImageDeliveryRequested(c) {
			if strings.Contains(c.Request.Header.Get("X-Test-Mode"), "managed-fallback") {
				c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
				c.Data(200, "application/json", []byte(`{"data":[{"url":"https://beeftv.app/v1/images/proxy?t=v2.cos"}]}`))
				return
			}
			c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
			c.Data(200, "application/json", []byte(`{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/img.png?X-Tos-Expires=86400"}]}`))
			return
		}
		if pref, _ := service.ImageDeliveryPreference(c); pref != "" {
			c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
		}
		c.Data(200, "application/json", []byte(`{"data":[{"url":"https://beeftv.app/v1/images/proxy?t=v2.default"}]}`))
	})
	body := `{"model":"dola-seedream-5-5-261028","prompt":"cat"}`

	// Invalid value rejected pre-dispatch without consuming an attempt.
	bad := imageGuardRequest(body, "bad-delivery-key")
	bad.Header.Set(service.DirectImageDeliveryHeader, "origin")
	badRec := imageGuardCall(r, bad)
	require.Equal(t, 400, badRec.Code)
	require.Zero(t, calls)

	// Default (omitted) and explicit "managed" share the legacy fingerprint.
	firstDefault := imageGuardCall(r, imageGuardRequest(body, "managed-key"))
	require.Equal(t, 200, firstDefault.Code)
	require.Empty(t, firstDefault.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 1, calls)

	replayManaged := imageGuardRequest(body, "managed-key")
	replayManaged.Header.Set(service.DirectImageDeliveryHeader, "managed")
	replayManagedRec := imageGuardCall(r, replayManaged)
	require.Equal(t, 200, replayManagedRec.Code)
	require.Equal(t, "true", replayManagedRec.Header().Get("Idempotency-Replayed"))
	require.Equal(t, service.ImageDeliveryPreferenceManaged, replayManagedRec.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, firstDefault.Body.String(), replayManagedRec.Body.String())
	require.Equal(t, 1, calls)

	// Switching from managed to direct on the same key must return 409 conflict.
	conflictDirect := imageGuardRequest(body, "managed-key")
	conflictDirect.Header.Set(service.DirectImageDeliveryHeader, "direct")
	require.Equal(t, 409, imageGuardCall(r, conflictDirect).Code)
	require.Equal(t, 1, calls)

	// Direct Seedream request and its replay both emit X-Beeftv-Image-Delivery: direct.
	firstDirect := imageGuardRequest(body, "direct-key")
	firstDirect.Header.Set(service.DirectImageDeliveryHeader, "direct")
	firstDirectRec := imageGuardCall(r, firstDirect)
	require.Equal(t, 200, firstDirectRec.Code)
	require.Equal(t, service.ImageDeliveryPreferenceDirect, firstDirectRec.Header().Get(service.DirectImageDeliveryHeader))
	require.Contains(t, firstDirectRec.Body.String(), "tos-ap-southeast-1.volces.com")
	require.Equal(t, 2, calls)

	replayDirect := imageGuardRequest(body, "direct-key")
	replayDirect.Header.Set(service.DirectImageDeliveryHeader, "direct")
	replayDirectRec := imageGuardCall(r, replayDirect)
	require.Equal(t, 200, replayDirectRec.Code)
	require.Equal(t, "true", replayDirectRec.Header().Get("Idempotency-Replayed"))
	require.Equal(t, service.ImageDeliveryPreferenceDirect, replayDirectRec.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, firstDirectRec.Body.String(), replayDirectRec.Body.String())
	require.Equal(t, 2, calls)

	// Non-Seedream fallback saved proxy URLs replay with X-Beeftv-Image-Delivery: managed.
	fallbackReq := imageGuardRequest(body, "fallback-key")
	fallbackReq.Header.Set(service.DirectImageDeliveryHeader, "direct")
	fallbackReq.Header.Set("X-Test-Mode", "managed-fallback")
	fallbackFirst := imageGuardCall(r, fallbackReq)
	require.Equal(t, 200, fallbackFirst.Code)
	require.Equal(t, service.ImageDeliveryPreferenceManaged, fallbackFirst.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 3, calls)

	fallbackReplay := imageGuardRequest(body, "fallback-key")
	fallbackReplay.Header.Set(service.DirectImageDeliveryHeader, "direct")
	fallbackReplayRec := imageGuardCall(r, fallbackReplay)
	require.Equal(t, 200, fallbackReplayRec.Code)
	require.Equal(t, "true", fallbackReplayRec.Header().Get("Idempotency-Replayed"))
	require.Equal(t, service.ImageDeliveryPreferenceManaged, fallbackReplayRec.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 3, calls)

	// Non-Seedream COS-fallback receipt with a pending ImageTransfer row and
	// raw upstream HTTPS URL must still replay as managed (never flip to direct).
	require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}))
	pendingReq := imageGuardRequest(body, "pending-transfer-key")
	pendingReq.Header.Set(service.DirectImageDeliveryHeader, "direct")
	pendingFirst := imageGuardCall(r, pendingReq)
	require.Equal(t, 200, pendingFirst.Code)
	require.Equal(t, 4, calls)
	var savedRow model.ImageSubmission
	require.NoError(t, model.DB.Where("request_id = ?", pendingFirst.Header().Get("X-Image-Request-Id")).First(&savedRow).Error)
	require.NoError(t, model.DB.Create(&model.ImageTransfer{
		ID:        "pending-transfer-id",
		RequestID: savedRow.RequestID,
		SourceSHA: "deadbeef",
		SourceURL: "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/img.png?X-Tos-Expires=86400",
		ObjectKey: "transient/image/v1/cos-object/pending",
		CreatedAt: savedRow.CreatedAt,
		ExpiresAt: savedRow.CreatedAt + int64(service.ImageReceiptRetention/time.Second),
		State:     "pending",
	}).Error)
	pendingReplay := imageGuardRequest(body, "pending-transfer-key")
	pendingReplay.Header.Set(service.DirectImageDeliveryHeader, "direct")
	pendingReplayRec := imageGuardCall(r, pendingReplay)
	require.Equal(t, 200, pendingReplayRec.Code)
	require.Equal(t, "true", pendingReplayRec.Header().Get("Idempotency-Replayed"))
	require.Equal(t, service.ImageDeliveryPreferenceManaged, pendingReplayRec.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 4, calls)

	// Channel-configured direct response (first call had no request header) replays with X-Beeftv-Image-Delivery: direct
	// both without a header (in redirect mode) and if replayed with X-Beeftv-Image-Delivery: managed.
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeCOSRedirect})))
	channelDirectCalls := 0
	rDirect := imageGuardFixture(t, func(c *gin.Context) {
		channelDirectCalls++
		c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
		c.Data(200, "application/json", []byte(`{"data":[{"url":"https://store.vod-qcloud.com/direct-replay.png"}]}`))
	})
	firstChanDirect := imageGuardCall(rDirect, imageGuardRequest(body, "channel-direct-key"))
	require.Equal(t, 200, firstChanDirect.Code)
	require.Equal(t, service.ImageDeliveryPreferenceDirect, firstChanDirect.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 1, channelDirectCalls)

	replayNoHeader := imageGuardCall(rDirect, imageGuardRequest(body, "channel-direct-key"))
	require.Equal(t, 200, replayNoHeader.Code)
	require.Equal(t, "true", replayNoHeader.Header().Get("Idempotency-Replayed"))
	require.Equal(t, service.ImageDeliveryPreferenceDirect, replayNoHeader.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 1, channelDirectCalls)

	replayWithManaged := imageGuardRequest(body, "channel-direct-key")
	replayWithManaged.Header.Set(service.DirectImageDeliveryHeader, "managed")
	replayWithManagedRec := imageGuardCall(rDirect, replayWithManaged)
	require.Equal(t, 200, replayWithManagedRec.Code)
	require.Equal(t, "true", replayWithManagedRec.Header().Get("Idempotency-Replayed"))
	require.Equal(t, service.ImageDeliveryPreferenceDirect, replayWithManagedRec.Header().Get(service.DirectImageDeliveryHeader))
	require.Equal(t, 1, channelDirectCalls)
}

func TestManagedMediaDirectDeliveryDetachedWorkerAndIdempotencyConflict(t *testing.T) {
	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	t.Cleanup(service.SetManagedImageAsyncPoolForTest(4, nil))
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB; _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}, &model.Task{}))
	t.Cleanup(service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir())))

	const directURL = "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/async-direct-layer.png?X-Tos-Expires=86400"
	var workerCalls atomic.Int32
	var workerSawDirect atomic.Bool
	var workerSawDeliveryLeak atomic.Bool
	workerDone := make(chan struct{}, 2)

	dispatcher := service.NewManagedImageAsyncDispatcher(MediaTaskRelayInput(), func(c *gin.Context) {
		n := workerCalls.Add(1)
		workerSawDirect.Store(service.DirectImageDeliveryRequested(c))
		rawBody, _ := io.ReadAll(c.Request.Body)
		if strings.Contains(string(rawBody), `"delivery"`) {
			workerSawDeliveryLeak.Store(true)
		}
		taskID := fmt.Sprintf("task_async_direct_%d", n)
		task := &model.Task{
			TaskID:   taskID,
			UserId:   1,
			Platform: constant.TaskPlatformSyncImage,
			Status:   model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				TokenId:             2,
				WalletMarket:        "overseas",
				MediaProtocol:       service.ManagedMediaProtocolV1,
				DirectImageDelivery: service.DirectImageDeliveryRequested(c),
			},
		}
		require.NoError(t, model.DB.Create(task).Error)
		require.NoError(t, model.DB.Model(&model.ImageSubmission{}).
			Where("id = ?", c.GetString("image_submission_id")).
			Update("task_id", taskID).Error)
		c.Data(http.StatusOK, "application/json", []byte(fmt.Sprintf(`{"created":1796200001,"data":[{"url":%q,"size":"2048x2048"}]}`, directURL)))
		workerDone <- struct{}{}
	})

	r := gin.New()
	r.Use(gin.Recovery(), BodyStorageCleanup())
	r.POST("/v1/media/tasks",
		MediaTaskEnvelope(),
		func(c *gin.Context) {
			c.Set("id", 1)
			c.Set("token_id", 2)
			common.SetContextKey(c, constant.ContextKeyTokenId, 2)
			c.Set("token_site_scope", "overseas")
			c.Set(common.RequestIdKey, "req-async-direct")
			c.Next()
		},
		MediaTaskSubmissionGuard(dispatcher),
	)

	directPayload := `{"task_ref":"seedream-async-direct-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"sunlit cat"},"options":{"size":"2K","delivery":"direct"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(directPayload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	select {
	case <-workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for detached managed image worker")
	}
	require.NoError(t, service.WaitManagedImageAsyncDrain(context.Background()))
	require.Equal(t, int32(1), workerCalls.Load())
	require.True(t, workerSawDirect.Load(), "detached worker must preserve direct delivery preference and task_ref context")
	require.False(t, workerSawDeliveryLeak.Load(), "gateway-only delivery option must not leak to upstream payload")

	// Polling resolves direct BytePlus URL with metadata.delivery="direct".
	proj, err := service.ResolveManagedImageTask(context.Background(), service.MediaTaskCaller{UserID: 1, TokenID: 2, Market: "overseas"}, "seedream-async-direct-1")
	require.NoError(t, err)
	require.Equal(t, "completed", proj.Status)
	require.Len(t, proj.Outputs, 1)
	require.Equal(t, directURL, proj.Outputs[0].URL)
	require.Equal(t, `"direct"`, string(proj.Metadata["delivery"]))

	// Replaying identical payload returns 202 without re-running worker.
	replayReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(directPayload))
	replayReq.Header.Set("Content-Type", "application/json")
	replayRec := httptest.NewRecorder()
	r.ServeHTTP(replayRec, replayReq)
	require.Equal(t, http.StatusAccepted, replayRec.Code, replayRec.Body.String())
	require.Contains(t, replayRec.Body.String(), directURL)
	require.Equal(t, int32(1), workerCalls.Load())

	// Reusing the same task_ref with managed instead of direct must fail with 409 idempotency_conflict.
	conflictPayload := `{"task_ref":"seedream-async-direct-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"sunlit cat"},"options":{"size":"2K"}}`
	conflictReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(conflictPayload))
	conflictReq.Header.Set("Content-Type", "application/json")
	conflictRec := httptest.NewRecorder()
	r.ServeHTTP(conflictRec, conflictReq)
	require.Equal(t, http.StatusConflict, conflictRec.Code, conflictRec.Body.String())
	require.Contains(t, conflictRec.Body.String(), "idempotency_conflict")
	require.Equal(t, int32(1), workerCalls.Load())

	// Header-only direct vs omitted header on identical JSON body also triggers 409 idempotency_conflict.
	headerBody := `{"task_ref":"seedream-header-direct-2","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"moonlit cat"},"options":{"size":"2K"}}`
	h1 := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(headerBody))
	h1.Header.Set("Content-Type", "application/json")
	h1.Header.Set(service.DirectImageDeliveryHeader, "direct")
	h1Rec := httptest.NewRecorder()
	r.ServeHTTP(h1Rec, h1)
	require.Equal(t, http.StatusAccepted, h1Rec.Code, h1Rec.Body.String())
	select {
	case <-workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second detached worker")
	}
	require.NoError(t, service.WaitManagedImageAsyncDrain(context.Background()))

	h2 := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(headerBody))
	h2.Header.Set("Content-Type", "application/json")
	h2Rec := httptest.NewRecorder()
	r.ServeHTTP(h2Rec, h2)
	require.Equal(t, http.StatusConflict, h2Rec.Code, h2Rec.Body.String())
	require.Contains(t, h2Rec.Body.String(), "idempotency_conflict")
	require.Equal(t, int32(2), workerCalls.Load())
}

func TestImageSubmissionGuardInvalidatesMediaTaskNotFoundCache(t *testing.T) {
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)

	r := imageGuardFixture(t, func(c *gin.Context) {
		c.Data(200, "application/json", []byte(`{"data":[{"url":"https://example.invalid/ok.png"}]}`))
	})
	ref := "claim-clears-negative-cache"
	req := imageGuardRequest(`{"prompt":"cat"}`, ref)
	caller := service.MediaTaskCaller{UserID: 1, TokenID: 2, Market: service.ResolveSiteContext(req.Host).Market}

	// Populate cached 404 before submission claim arrives.
	_, _, _, gen := service.CheckMediaTaskNotFoundGuard(caller, ref, "image")
	service.RecordMediaTaskNotFound(caller, ref, "image", gen)
	cached, _, _, preClaimGen := service.CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.True(t, cached)

	// Claiming via ImageSubmissionGuard must invalidate the cached 404 and advance claimGen.
	res := imageGuardCall(r, req)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())

	// Even a stale concurrent pre-claim 404 record must be ignored after claim.
	service.RecordMediaTaskNotFound(caller, ref, "image", preClaimGen)
	cachedAfter, limitedAfter, _, _ := service.CheckMediaTaskNotFoundGuard(caller, ref, "image")
	require.False(t, cachedAfter)
	require.False(t, limitedAfter)
}
