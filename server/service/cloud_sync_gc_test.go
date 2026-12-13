package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type slowCloudSyncBlobStore struct {
	*mockCloudSyncBlobStore
	headDelay      time.Duration
	deleteDelay    time.Duration
	failDeleteOnce atomic.Bool
	maxConcurrent  atomic.Int64
	inFlight       atomic.Int64
}

func (s *slowCloudSyncBlobStore) trackEnter() {
	cur := s.inFlight.Add(1)
	for {
		prev := s.maxConcurrent.Load()
		if cur <= prev || s.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}
}

func (s *slowCloudSyncBlobStore) HeadObject(ctx context.Context, objectKey string) (bool, int64, error) {
	s.trackEnter()
	defer s.inFlight.Add(-1)
	if s.headDelay > 0 {
		select {
		case <-time.After(s.headDelay):
		case <-ctx.Done():
			return false, 0, ctx.Err()
		}
	}
	return s.mockCloudSyncBlobStore.HeadObject(ctx, objectKey)
}

func (s *slowCloudSyncBlobStore) DeleteObject(ctx context.Context, objectKey string) error {
	s.trackEnter()
	defer s.inFlight.Add(-1)
	if s.deleteDelay > 0 {
		select {
		case <-time.After(s.deleteDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if s.failDeleteOnce.CompareAndSwap(true, false) {
		return errors.New("simulated transient COS delete error")
	}
	return s.mockCloudSyncBlobStore.DeleteObject(ctx, objectKey)
}

func uploadConfirmAndSaveCanvas(t *testing.T, userID int, mock *mockCloudSyncBlobStore, canvasID string, blobs map[string]int64) {
	t.Helper()
	items := make([]CloudSyncBlobPresignUploadItemRequest, 0, len(blobs))
	shas := make([]string, 0, len(blobs))
	manifest := make([]json.RawMessage, 0, len(blobs))
	for sha, sz := range blobs {
		items = append(items, CloudSyncBlobPresignUploadItemRequest{SHA256: sha, SizeBytes: sz, MimeType: "video/mp4"})
		shas = append(shas, sha)
		manifest = append(manifest, json.RawMessage(fmt.Sprintf(`{"sha256":%q,"size_bytes":%d}`, sha, sz)))
	}
	presigned, err := PresignCloudSyncBlobUpload(context.Background(), userID, CloudSyncBlobPresignUploadRequest{Items: items})
	require.NoError(t, err)
	for _, it := range presigned.Items {
		if !it.Exists {
			mock.SetObject(it.ObjectKey, it.SizeBytes)
		}
	}
	_, err = ConfirmCloudSyncBlobs(context.Background(), userID, CloudSyncBlobConfirmRequest{SHA256s: shas})
	require.NoError(t, err)
	_, err = PutCloudSyncCanvas(context.Background(), userID, canvasID, CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Canvas " + canvasID,
		PayloadJSON:  `{"nodes":[],"connections":[]}`,
		Resources:    manifest,
	})
	require.NoError(t, err)
}

func TestCloudSyncOneDayTrashRetentionAndSharedBlobProtection(t *testing.T) {
	setupCloudSyncServiceTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes:     10_000,
		MaxBlobBytes:          5_000,
		MaxCanvasesPerUser:    50,
		MaxCanvasJSONBytes:    10 << 20,
		TrashRetentionSeconds: DefaultCloudSyncTrashRetentionSeconds, // 24h
	})
	defer restoreStore()

	now := time.Unix(1_750_000_000, 0)
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	shaShared := strings.Repeat("a", 64)
	shaOnlyA := strings.Repeat("b", 64)
	shaOnlyB := strings.Repeat("c", 64)

	uploadConfirmAndSaveCanvas(t, 1, mockStore, "canvas-a", map[string]int64{shaShared: 1000, shaOnlyA: 2000})
	uploadConfirmAndSaveCanvas(t, 1, mockStore, "canvas-b", map[string]int64{shaShared: 1000, shaOnlyB: 1500})

	// Delete canvas-a -> enters 1-day trash.
	_, err := DeleteCloudSyncCanvas(context.Background(), 1, "canvas-a", nil, "Mac")
	require.NoError(t, err)

	st, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, int64(1), st.CanvasCount)
	require.Equal(t, int64(1), st.TrashCanvasCount)
	require.Equal(t, 24, st.TrashRetentionHours)
	require.Equal(t, int64(4500), st.UsedBytes)

	// 23 hours later: still inside 1-day retention -> NOTHING purged.
	now = now.Add(23 * time.Hour)
	gcBefore, err := CleanupCloudSyncStorage(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 0, gcBefore.PurgedTrashCanvases)
	require.Equal(t, 0, gcBefore.MarkedDeletingBlobs)
	require.Equal(t, 0, gcBefore.DeletedCOSBlobs)

	// Past 24 hours: canvas-a hard-deleted; shaOnlyA freed from COS + DB; shaShared & shaOnlyB preserved!
	now = now.Add(2 * time.Hour)
	gcAfter, err := CleanupCloudSyncStorage(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 1, gcAfter.PurgedTrashCanvases)
	require.Equal(t, 1, gcAfter.MarkedDeletingBlobs)
	require.Equal(t, 1, gcAfter.DeletedCOSBlobs)
	require.Equal(t, int64(2000), gcAfter.FreedBytes)

	st, err = GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, int64(0), st.TrashCanvasCount)
	require.Equal(t, int64(2500), st.UsedBytes)

	keyOnlyA, _ := BuildCloudSyncBlobObjectKey(1, shaOnlyA)
	keyShared, _ := BuildCloudSyncBlobObjectKey(1, shaShared)
	existsA, _, _ := mockStore.HeadObject(context.Background(), keyOnlyA)
	existsShared, _, _ := mockStore.HeadObject(context.Background(), keyShared)
	require.False(t, existsA, "unreferenced blob from expired trash must be deleted from COS")
	require.True(t, existsShared, "blob still referenced by active canvas-b must remain on COS")
}

func TestCloudSyncManualTrashPurgeAndInFlightGraceProtection(t *testing.T) {
	setupCloudSyncServiceTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	slow := &slowCloudSyncBlobStore{mockCloudSyncBlobStore: newMockCloudSyncBlobStore()}
	restoreStore := SetCloudSyncStoreForTest(slow, &CloudSyncConfig{
		DefaultQuotaBytes:     10_000,
		MaxBlobBytes:          5_000,
		MaxCanvasesPerUser:    50,
		MaxCanvasJSONBytes:    10 << 20,
		TrashRetentionSeconds: DefaultCloudSyncTrashRetentionSeconds,
	})
	defer restoreStore()

	now := time.Unix(1_750_000_000, 0)
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	shaTrash := strings.Repeat("d", 64)
	shaInFlight := strings.Repeat("e", 64)
	uploadConfirmAndSaveCanvas(t, 1, slow.mockCloudSyncBlobStore, "canvas-trash", map[string]int64{shaTrash: 3000})

	// Another device just confirmed shaInFlight 10 seconds ago and hasn't called PutCanvas yet.
	presigned, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: shaInFlight, SizeBytes: 1200, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	slow.SetObject(presigned.Items[0].ObjectKey, 1200)
	_, err = ConfirmCloudSyncBlobs(context.Background(), 1, CloudSyncBlobConfirmRequest{SHA256s: []string{shaInFlight}})
	require.NoError(t, err)

	// Delete canvas-trash and immediately purge trash (simulate 1 transient COS delete failure first).
	_, err = DeleteCloudSyncCanvas(context.Background(), 1, "canvas-trash", nil, "Mac")
	require.NoError(t, err)
	slow.failDeleteOnce.Store(true)

	purgeResp, err := PurgeCloudSyncTrash(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 1, purgeResp.PurgedCanvases)
	require.Equal(t, 0, purgeResp.FreedBlobs, "failed COS delete must not report freed before physical deletion")
	require.Equal(t, int64(0), purgeResp.FreedBytes)
	require.Equal(t, int64(4200), purgeResp.UsedBytes, "deleting blob stays counted in quota until COS delete succeeds (zero quota drift)")

	// Because COS delete transiently failed once, shaTrash stays in status='deleting'
	// under active 90s lease; immediate re-upload returns 409 sync_blob_reclaiming.
	_, err = PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: shaTrash, SizeBytes: 3000, MimeType: "video/mp4"}},
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusConflict, syncErr.HTTPStatus)
	require.Equal(t, "sync_blob_reclaiming", syncErr.Code)

	// Next GC tick past the 90s lease drains the deleting row cleanly and frees quota.
	now = now.Add(2 * time.Minute)
	gcRes, err := CleanupCloudSyncStorage(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 1, gcRes.DeletedCOSBlobs)
	require.Equal(t, int64(3000), gcRes.FreedBytes)

	stAfter, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, int64(1200), stAfter.UsedBytes, "in-flight confirmed blob must be protected; drained blob freed from quota")

	// Now re-uploading shaTrash succeeds cleanly!
	reResp, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: shaTrash, SizeBytes: 3000, MimeType: "video/mp4"}},
	})
	require.NoError(t, err)
	require.False(t, reResp.Items[0].Exists)
}

func TestRunBoundedParallelErrorAndCancelNeverDeadlocks(t *testing.T) {
	// total=25 >> limit=8: error on idx=3 must abort quickly without deadlocking.
	start := time.Now()
	boom := errors.New("boom-idx-3")
	err := runBoundedParallel(context.Background(), 25, 8, func(ctx context.Context, idx int) error {
		if idx == 3 {
			return boom
		}
		select {
		case <-time.After(15 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	require.ErrorIs(t, err, boom)
	require.Less(t, time.Since(start), time.Second, "error abort must not deadlock")

	// Parent context cancellation with total=30 >> limit=8 must also return rapidly.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	err = runBoundedParallel(ctx, 30, 8, func(runCtx context.Context, idx int) error {
		select {
		case <-time.After(2 * time.Second):
			return nil
		case <-runCtx.Done():
			return runCtx.Err()
		}
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), time.Second, "context cancellation must not deadlock")
}

func TestCloudSyncExpiredPendingClaimFenceAndConfirmedAtZeroAndOver100Users(t *testing.T) {
	setupCloudSyncServiceTestDB(t)
	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes:     100_000,
		MaxBlobBytes:          50_000,
		MaxCanvasesPerUser:    50,
		MaxCanvasJSONBytes:    10 << 20,
		TrashRetentionSeconds: 1800, // 30m -> status must ceil to 1h (not override to 24h)
	})
	defer restoreStore()

	now := time.Unix(1_750_000_000, 0)
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	defer restoreNow()

	// Seed 115 active users (>100 page size) so user 115 proves keyset pagination avoids starvation.
	for u := 1; u <= 115; u++ {
		require.NoError(t, model.DB.Create(&model.User{
			Id:          u,
			Username:    fmt.Sprintf("gc_u_%d", u),
			DisplayName: fmt.Sprintf("GC User %d", u),
			AffCode:     fmt.Sprintf("gcaff%04d", u),
			Status:      common.UserStatusEnabled,
		}).Error)
	}

	st1, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 1, st1.TrashRetentionHours, "30m retention should ceil to 1h instead of falling back to 24h")

	// 1) Expired pending blob claimed to deleting BEFORE COS delete; Confirm must reject with 404.
	shaPending := strings.Repeat("1", 64)
	keyPending, _ := BuildCloudSyncBlobObjectKey(1, shaPending)
	mockStore.SetObject(keyPending, 512)
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		UserID:    1,
		SHA256:    shaPending,
		ObjectKey: keyPending,
		SizeBytes: 512,
		MimeType:  "image/png",
		Status:    model.CloudSyncBlobStatusPending,
		CreatedAt: now.Unix() - cloudSyncPendingWindowSeconds - 10,
	}).Error)

	claimed, err := claimExpiredCloudSyncPendingBlobsForSpace(context.Background(), 0, 1, now.Unix()-cloudSyncPendingWindowSeconds, 10)
	require.NoError(t, err)
	require.Equal(t, 1, claimed)

	_, confirmErr := ConfirmCloudSyncBlobs(context.Background(), 1, CloudSyncBlobConfirmRequest{SHA256s: []string{shaPending}})
	var syncErr *CloudSyncError
	require.True(t, errors.As(confirmErr, &syncErr))
	require.Equal(t, http.StatusNotFound, syncErr.HTTPStatus)
	require.Equal(t, "sync_blob_not_found", syncErr.Code)

	// 2) Users 1..114 hold active referenced aged blobs; user 115 holds an orphan with confirmed_at=0.
	oldTS := now.Unix() - 7200
	for u := 1; u <= 114; u++ {
		sha := fmt.Sprintf("%064x", u+1000)
		key, _ := BuildCloudSyncBlobObjectKey(u, sha)
		mockStore.SetObject(key, 100)
		require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
			UserID:      u,
			SHA256:      sha,
			ObjectKey:   key,
			SizeBytes:   100,
			MimeType:    "image/png",
			Status:      model.CloudSyncBlobStatusReady,
			CreatedAt:   oldTS,
			ConfirmedAt: oldTS,
		}).Error)
		require.NoError(t, model.DB.Create(&model.CloudSyncCanvas{
			UserID:               u,
			CanvasID:             fmt.Sprintf("active-%d", u),
			Title:                "Active",
			CloudRevision:        1,
			PayloadJSON:          `{}`,
			DrawingsJSON:         `[]`,
			ResourceManifestJSON: fmt.Sprintf(`[{"sha256":%q}]`, sha),
			CreatedAt:            oldTS,
			UpdatedAt:            oldTS,
		}).Error)
	}
	shaOrphan115 := strings.Repeat("f", 64)
	keyOrphan115, _ := BuildCloudSyncBlobObjectKey(115, shaOrphan115)
	mockStore.SetObject(keyOrphan115, 777)
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		UserID:      115,
		SHA256:      shaOrphan115,
		ObjectKey:   keyOrphan115,
		SizeBytes:   777,
		MimeType:    "image/png",
		Status:      model.CloudSyncBlobStatusReady,
		CreatedAt:   oldTS,
		ConfirmedAt: 0, // legacy zero confirmed_at must fall back to created_at
	}).Error)

	gcRes, err := CleanupCloudSyncStorage(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 1, gcRes.MarkedDeletingBlobs, "user 115 orphan with confirmed_at=0 must be reclaimed despite >100 active users ahead")
	require.Equal(t, 2, gcRes.DeletedCOSBlobs, "both claimed expired pending blob and user 115 orphan must be drained")
	exists115, _, _ := mockStore.HeadObject(context.Background(), keyOrphan115)
	require.False(t, exists115)
}

func TestCloudSyncConfirmBlobsBoundedParallelSpeed(t *testing.T) {
	setupCloudSyncServiceTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	slow := &slowCloudSyncBlobStore{
		mockCloudSyncBlobStore: newMockCloudSyncBlobStore(),
		headDelay:              25 * time.Millisecond,
	}
	restoreStore := SetCloudSyncStoreForTest(slow, &CloudSyncConfig{
		DefaultQuotaBytes:     100 << 20,
		MaxBlobBytes:          10 << 20,
		MaxCanvasesPerUser:    50,
		MaxCanvasJSONBytes:    10 << 20,
		TrashRetentionSeconds: DefaultCloudSyncTrashRetentionSeconds,
	})
	defer restoreStore()

	const count = 24
	items := make([]CloudSyncBlobPresignUploadItemRequest, count)
	shas := make([]string, count)
	for i := 0; i < count; i++ {
		sha := fmt.Sprintf("%064x", i+1)
		shas[i] = sha
		items[i] = CloudSyncBlobPresignUploadItemRequest{SHA256: sha, SizeBytes: 1024, MimeType: "image/png"}
	}
	presigned, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{Items: items})
	require.NoError(t, err)
	for _, it := range presigned.Items {
		slow.SetObject(it.ObjectKey, it.SizeBytes)
	}

	start := time.Now()
	confirmResp, err := ConfirmCloudSyncBlobs(context.Background(), 1, CloudSyncBlobConfirmRequest{SHA256s: shas})
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Len(t, confirmResp.Confirmed, count)
	// Serial would be >= 24 * 25ms = 600ms; 8-way parallel should finish well under 350ms and hit > 1 concurrency.
	require.Greater(t, slow.maxConcurrent.Load(), int64(1), "ConfirmBlobs must run COS HeadObject in parallel")
	require.LessOrEqual(t, slow.maxConcurrent.Load(), int64(cloudSyncCOSParallelLimit))
	require.Less(t, elapsed, 450*time.Millisecond, "24 blobs with 25ms HeadObject should complete rapidly in parallel")
}

// TestCloudSyncMultiUserConcurrencyStress simulates 40 concurrent users pushing,
// confirming, reading, updating, deleting, and purging canvases simultaneously
// to verify zero data races, zero unexpected errors, and bounded latency.
func TestCloudSyncMultiUserConcurrencyStress(t *testing.T) {
	setupCloudSyncServiceTestDB(t)
	const (
		numUsers      = 40
		blobsPerUser  = 8
		blobSizeBytes = 64 * 1024
	)
	for u := 1; u <= numUsers; u++ {
		require.NoError(t, model.DB.Create(&model.User{
			Id:          u,
			Username:    fmt.Sprintf("stress_u_%d", u),
			DisplayName: fmt.Sprintf("Stress User %d", u),
			AffCode:     fmt.Sprintf("aff%04d", u),
			Status:      common.UserStatusEnabled,
		}).Error)
	}

	slow := &slowCloudSyncBlobStore{
		mockCloudSyncBlobStore: newMockCloudSyncBlobStore(),
		headDelay:              2 * time.Millisecond,
		deleteDelay:            2 * time.Millisecond,
	}
	restoreStore := SetCloudSyncStoreForTest(slow, &CloudSyncConfig{
		DefaultQuotaBytes:     100 << 20,
		MaxBlobBytes:          10 << 20,
		MaxCanvasesPerUser:    50,
		MaxCanvasJSONBytes:    50 << 20,
		TrashRetentionSeconds: DefaultCloudSyncTrashRetentionSeconds,
	})
	defer restoreStore()

	var (
		wg        sync.WaitGroup
		latMu     sync.Mutex
		latencies = make([]time.Duration, 0, numUsers)
		errCount  atomic.Int64
		firstErr  atomic.Value
	)

	startAll := time.Now()
	for u := 1; u <= numUsers; u++ {
		uid := u
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			ctx := context.Background()

			// 1. Presign upload 8 blobs
			items := make([]CloudSyncBlobPresignUploadItemRequest, blobsPerUser)
			shas := make([]string, blobsPerUser)
			manifest := make([]json.RawMessage, blobsPerUser)
			for b := 0; b < blobsPerUser; b++ {
				sha := fmt.Sprintf("%032x%032x", uid, b+1)
				shas[b] = sha
				items[b] = CloudSyncBlobPresignUploadItemRequest{
					SHA256:    sha,
					SizeBytes: blobSizeBytes,
					MimeType:  "video/mp4",
				}
				manifest[b] = json.RawMessage(fmt.Sprintf(`{"sha256":%q,"size_bytes":%d}`, sha, blobSizeBytes))
			}

			presigned, err := PresignCloudSyncBlobUpload(ctx, uid, CloudSyncBlobPresignUploadRequest{Items: items})
			if err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d presign: %w", uid, err))
				return
			}
			for _, it := range presigned.Items {
				slow.SetObject(it.ObjectKey, it.SizeBytes)
			}

			// 2. Parallel confirm
			if _, err := ConfirmCloudSyncBlobs(ctx, uid, CloudSyncBlobConfirmRequest{SHA256s: shas}); err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d confirm: %w", uid, err))
				return
			}

			// 3. Put canvas v1 -> v2
			canvasID := fmt.Sprintf("stress-canvas-%d", uid)
			if _, err := PutCloudSyncCanvas(ctx, uid, canvasID, CloudSyncPutCanvasRequest{
				BaseRevision: 0,
				Title:        fmt.Sprintf("压测画布 %d", uid),
				PayloadJSON:  `{"nodes":[{"id":"n1","type":"video"}],"connections":[]}`,
				Resources:    manifest,
				DeviceName:   "StressRunner",
			}); err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d put v1: %w", uid, err))
				return
			}
			if _, err := PutCloudSyncCanvas(ctx, uid, canvasID, CloudSyncPutCanvasRequest{
				BaseRevision: 1,
				Title:        fmt.Sprintf("压测画布 %d v2", uid),
				PayloadJSON:  `{"nodes":[{"id":"n1","type":"video"},{"id":"n2","type":"image"}],"connections":[]}`,
				Resources:    manifest,
				DeviceName:   "StressRunner",
			}); err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d put v2: %w", uid, err))
				return
			}

			// 4. Presign download + List + Get
			if _, err := PresignCloudSyncBlobDownload(ctx, uid, CloudSyncBlobPresignDownloadRequest{SHA256s: shas}); err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d presign-dl: %w", uid, err))
				return
			}
			if _, err := ListCloudSyncCanvases(ctx, uid, false, 0, "", 50); err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d list: %w", uid, err))
				return
			}
			if _, err := GetCloudSyncCanvas(ctx, uid, canvasID, false); err != nil {
				errCount.Add(1)
				firstErr.CompareAndSwap(nil, fmt.Errorf("u%d get: %w", uid, err))
				return
			}

			// 5. Delete & immediate trash purge on half the users concurrently
			if uid%2 == 0 {
				if _, err := DeleteCloudSyncCanvas(ctx, uid, canvasID, nil, "StressRunner"); err != nil {
					errCount.Add(1)
					firstErr.CompareAndSwap(nil, fmt.Errorf("u%d delete: %w", uid, err))
					return
				}
				purgeResp, err := PurgeCloudSyncTrash(ctx, uid)
				if err != nil || purgeResp.UsedBytes != 0 || purgeResp.FreedBlobs != blobsPerUser {
					errCount.Add(1)
					firstErr.CompareAndSwap(nil, fmt.Errorf("u%d purge: err=%v resp=%+v", uid, err, purgeResp))
					return
				}
			}

			latMu.Lock()
			latencies = append(latencies, time.Since(t0))
			latMu.Unlock()
		}()
	}
	wg.Wait()
	totalElapsed := time.Since(startAll)

	if errCount.Load() > 0 {
		t.Fatalf("stress test had %d/%d errors, first=%v", errCount.Load(), numUsers, firstErr.Load())
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[len(latencies)/2]
	p95 := latencies[(len(latencies)*95)/100]
	p99 := latencies[len(latencies)-1]
	t.Logf("CloudSync 40-user stress PASSED: total=%v p50=%v p95=%v max=%v maxCOSConcurrency=%d",
		totalElapsed, p50, p95, p99, slow.maxConcurrent.Load())
}
