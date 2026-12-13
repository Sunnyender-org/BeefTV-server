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
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	cloudSyncGCInterval                  = 15 * time.Minute
	cloudSyncGCTickTimeout               = 10 * time.Minute
	cloudSyncGCUsersPageSize             = 100
	cloudSyncGCExpiredPendingBatch       = 200
	cloudSyncGCDeletingDrainBatch        = 200
	cloudSyncDeletingLeaseSeconds        = int64(90)
	cloudSyncDeletingCOSDeleteTimeout    = 30 * time.Second // strictly < cloudSyncDeletingLeaseSeconds
	cloudSyncManualPurgeInlineDrainLimit = 64
	cloudSyncManualPurgeInlineTimeout    = 5 * time.Second
	cloudSyncManualPurgeGraceSeconds     = int64(600) // protect unrelated in-flight uploads (<10m)
)

var cloudSyncGCOnce sync.Once

// CloudSyncTrashPurgeResponse summarizes an explicit user trash purge.
type CloudSyncTrashPurgeResponse struct {
	PurgedCanvases int   `json:"purged_canvases"`
	FreedBlobs     int   `json:"freed_blobs"`
	FreedBytes     int64 `json:"freed_bytes"`
	UsedBytes      int64 `json:"used_bytes"`
	QuotaBytes     int64 `json:"quota_bytes"`
}

// CloudSyncCleanupResult summarizes a background GC pass across users.
type CloudSyncCleanupResult struct {
	ExpiredPendingClaimed int
	PurgedTrashCanvases   int
	MarkedDeletingBlobs   int
	DeletedCOSBlobs       int
	FreedBytes            int64
}

// StartCloudSyncGCTask launches the master-only periodic cloud sync garbage
// collector (independent from the 24h artifact cleanup ticker so 1-day trash
// retention and failed COS delete retries are processed promptly).
func StartCloudSyncGCTask() {
	cloudSyncGCOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			ticker := time.NewTicker(cloudSyncGCInterval)
			defer ticker.Stop()
			runCloudSyncGCOnce()
			for range ticker.C {
				runCloudSyncGCOnce()
			}
		})
	})
}

func runCloudSyncGCOnce() {
	ctx, cancel := context.WithTimeout(context.Background(), cloudSyncGCTickTimeout)
	defer cancel()
	syncGC, err := CleanupCloudSyncStorage(ctx, cloudSyncNow())
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("cloud sync cleanup failed: %v", err))
		return
	}
	if syncGC.ExpiredPendingClaimed > 0 || syncGC.PurgedTrashCanvases > 0 || syncGC.MarkedDeletingBlobs > 0 || syncGC.DeletedCOSBlobs > 0 {
		logger.LogInfo(ctx, fmt.Sprintf(
			"cloud sync cleanup: expired_pending=%d purged_trash_canvases=%d marked_deleting=%d deleted_cos_blobs=%d freed_bytes=%d",
			syncGC.ExpiredPendingClaimed,
			syncGC.PurgedTrashCanvases,
			syncGC.MarkedDeletingBlobs,
			syncGC.DeletedCOSBlobs,
			syncGC.FreedBytes,
		))
	}
}

func extractManifestSHA256s(manifestJSON string, dst map[string]struct{}) error {
	trimmed := strings.TrimSpace(manifestJSON)
	if trimmed == "" || trimmed == "[]" {
		return nil
	}
	var entries []struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		return err
	}
	for _, entry := range entries {
		sha := strings.ToLower(strings.TrimSpace(entry.SHA256))
		if cloudSyncSHA256Regex.MatchString(sha) {
			dst[sha] = struct{}{}
		}
	}
	return nil
}

// collectUserReferencedCloudSyncSHAs streams the union of all SHA-256 digests
// referenced by every remaining canvas row (active or <retention trash) and
// every revision row for userID. Fails closed on corrupt manifest JSON so GC
// never deletes a potentially referenced blob.
func collectUserReferencedCloudSyncSHAs(tx *gorm.DB, userID int) (map[string]struct{}, error) {
	referenced := make(map[string]struct{})

	scanManifestColumn := func(tableModel any, label string) error {
		rows, err := tx.Model(tableModel).
			Select("resource_manifest_json").
			Where("user_id = ?", userID).
			Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			if err := extractManifestSHA256s(raw, referenced); err != nil {
				return fmt.Errorf("corrupt %s resource manifest for user %d: %w", label, userID, err)
			}
		}
		return rows.Err()
	}

	if err := scanManifestColumn(&model.CloudSyncCanvas{}, "canvas"); err != nil {
		return nil, err
	}
	if err := scanManifestColumn(&model.CloudSyncCanvasRevision{}, "revision"); err != nil {
		return nil, err
	}
	return referenced, nil
}

// claimExpiredCloudSyncPendingBlobs atomically transitions expired pending
// upload rows to terminal status='deleting' (created_at=0, immediately
// claimable) BEFORE any COS object deletion so Confirm/Presign can never
// promote a blob whose COS object is about to be deleted.
func claimExpiredCloudSyncPendingBlobs(ctx context.Context, userID int, cutoff int64, limit int) (int, error) {
	if model.DB == nil {
		return 0, nil
	}
	q := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
		Select("id").
		Where("status = ? AND created_at < ?", model.CloudSyncBlobStatusPending, cutoff).
		Order("created_at ASC, id ASC")
	if userID > 0 {
		q = q.Where("user_id = ?", userID)
	}
	if limit > 0 {
		q = q.Limit(limit)
	}
	var ids []int64
	if err := q.Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return 0, err
	}
	totalClaimed := 0
	for start := 0; start < len(ids); start += cloudSyncBlobQueryChunkSize {
		end := min(start+cloudSyncBlobQueryChunkSize, len(ids))
		upd := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
			Where("id IN ? AND status = ? AND created_at < ?", ids[start:end], model.CloudSyncBlobStatusPending, cutoff)
		if userID > 0 {
			upd = upd.Where("user_id = ?", userID)
		}
		res := upd.Updates(map[string]any{
			"status":     model.CloudSyncBlobStatusDeleting,
			"created_at": int64(0),
		})
		if res.Error != nil {
			return totalClaimed, res.Error
		}
		totalClaimed += int(res.RowsAffected)
	}
	return totalClaimed, nil
}

// tryDrainDeletingCloudSyncBlob acquires an exclusive DB lease on one deleting
// row (stored in created_at = nowUnix + leaseSec), deletes the COS object with
// a timeout strictly shorter than the lease, and removes the DB row only if
// COS confirms deletion. On COS failure, the lease stays in created_at for
// automatic backoff and pushes the failing row behind unleased rows.
func tryDrainDeletingCloudSyncBlob(ctx context.Context, store CloudSyncBlobStore, row model.CloudSyncBlob, nowUnix int64) (deleted bool, failed bool) {
	if store == nil || model.DB == nil {
		return false, false
	}
	// Always mint the 90s exclusive lease against fresh wall-clock so slow
	// Presign pre-reconcile or Purge transactions can never mint an expired lease.
	if freshNow := cloudSyncNow().Unix(); freshNow > nowUnix {
		nowUnix = freshNow
	}
	expectedPrefix := fmt.Sprintf("sync/blobs/v1/u%d/", row.UserID)
	if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync skip deleting blob with mismatched key prefix (blob_id=%d user_id=%d)", row.ID, row.UserID))
		return false, true
	}

	leaseUntil := nowUnix + cloudSyncDeletingLeaseSeconds
	claimRes := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
		Where("id = ? AND user_id = ? AND status = ? AND created_at <= ?", row.ID, row.UserID, model.CloudSyncBlobStatusDeleting, nowUnix).
		Update("created_at", leaseUntil)
	if claimRes.Error != nil {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync deleting lease claim failed (blob_id=%d user_id=%d): %v", row.ID, row.UserID, claimRes.Error))
		return false, true
	}
	if claimRes.RowsAffected != 1 {
		return false, false
	}

	delCtx, cancel := context.WithTimeout(ctx, cloudSyncDeletingCOSDeleteTimeout)
	delErr := store.DeleteObject(delCtx, row.ObjectKey)
	cancel()
	if delErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync COS delete failed, will retry after lease (blob_id=%d user_id=%d key=%s): %v", row.ID, row.UserID, row.ObjectKey, delErr))
		return false, true
	}

	delRes := model.DB.WithContext(ctx).
		Where("id = ? AND user_id = ? AND status = ? AND created_at = ?", row.ID, row.UserID, model.CloudSyncBlobStatusDeleting, leaseUntil).
		Delete(&model.CloudSyncBlob{})
	if delRes.Error != nil {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync deleting row removal failed (blob_id=%d user_id=%d): %v", row.ID, row.UserID, delRes.Error))
		return false, true
	}
	return delRes.RowsAffected == 1, false
}

// drainDeletingCloudSyncBlobs drains claimable deleting rows using keyset
// pagination (ordered by id ASC so permanently failing rows never block
// subsequent rows) and exclusive per-row leases. limit <= 0 drains all
// currently claimable rows until ctx cancels.
func drainDeletingCloudSyncBlobs(ctx context.Context, store CloudSyncBlobStore, userID int, nowUnix int64, limit int) (int, int64) {
	if store == nil || model.DB == nil {
		return 0, 0
	}
	drainStarted := time.Now()
	var totalDeleted int64
	var totalFreedBytes int64
	var afterID int64
	remaining := limit

	for {
		if ctx.Err() != nil {
			break
		}
		claimNow := nowUnix + int64(time.Since(drainStarted)/time.Second)
		batchLimit := cloudSyncGCDeletingDrainBatch
		if limit > 0 {
			if remaining <= 0 {
				break
			}
			if remaining < batchLimit {
				batchLimit = remaining
			}
		}

		q := model.DB.WithContext(ctx).
			Where("status = ? AND created_at <= ? AND id > ?", model.CloudSyncBlobStatusDeleting, claimNow, afterID).
			Order("id ASC").
			Limit(batchLimit)
		if userID > 0 {
			q = q.Where("user_id = ?", userID)
		}
		var rows []model.CloudSyncBlob
		if err := q.Find(&rows).Error; err != nil || len(rows) == 0 {
			break
		}
		afterID = rows[len(rows)-1].ID
		if limit > 0 {
			remaining -= len(rows)
		}

		var batchDeleted atomic.Int64
		var batchFreed atomic.Int64
		_ = runBoundedParallel(ctx, len(rows), cloudSyncCOSParallelLimit, func(runCtx context.Context, i int) error {
			row := rows[i]
			if ok, _ := tryDrainDeletingCloudSyncBlob(runCtx, store, row, claimNow); ok {
				batchDeleted.Add(1)
				batchFreed.Add(row.SizeBytes)
			}
			return nil
		})
		totalDeleted += batchDeleted.Load()
		totalFreedBytes += batchFreed.Load()
		if len(rows) < batchLimit {
			break
		}
	}
	return int(totalDeleted), totalFreedBytes
}

func deleteUserCloudSyncCanvasBatches(tx *gorm.DB, userID int, canvasIDs []string, cutoff int64) error {
	for start := 0; start < len(canvasIDs); start += cloudSyncBlobQueryChunkSize {
		end := min(start+cloudSyncBlobQueryChunkSize, len(canvasIDs))
		chunk := canvasIDs[start:end]
		if err := tx.Where("user_id = ? AND canvas_id IN ?", userID, chunk).
			Delete(&model.CloudSyncCanvasRevision{}).Error; err != nil {
			return err
		}
		delCanvas := tx.Where("user_id = ? AND canvas_id IN ? AND deleted = ?", userID, chunk, true)
		if cutoff > 0 {
			delCanvas = delCanvas.Where("updated_at <= ?", cutoff)
		}
		if err := delCanvas.Delete(&model.CloudSyncCanvas{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func markUserReadyBlobsDeleting(tx *gorm.DB, userID int, blobIDs []int64) (int, error) {
	marked := 0
	for start := 0; start < len(blobIDs); start += cloudSyncBlobQueryChunkSize {
		end := min(start+cloudSyncBlobQueryChunkSize, len(blobIDs))
		res := tx.Model(&model.CloudSyncBlob{}).
			Where("id IN ? AND user_id = ? AND status = ?", blobIDs[start:end], userID, model.CloudSyncBlobStatusReady).
			Updates(map[string]any{
				"status":     model.CloudSyncBlobStatusDeleting,
				"created_at": int64(0),
			})
		if res.Error != nil {
			return marked, res.Error
		}
		marked += int(res.RowsAffected)
	}
	return marked, nil
}

// PurgeCloudSyncTrash immediately hard-deletes all soft-deleted canvases in the
// caller's 1-day trash, marks newly unreferenced ready blobs as deleting, runs
// a bounded fast COS drain so typical purges free quota immediately, and leaves
// any overflow/transient failures to the periodic background GC.
func PurgeCloudSyncTrash(ctx context.Context, userID int) (*CloudSyncTrashPurgeResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	now := cloudSyncNow().Unix()
	orphanGraceCutoff := now - cloudSyncManualPurgeGraceSeconds

	unlock := acquireCloudSyncSQLiteUserLock(userID)
	var purgedCanvases int

	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncUserQuota(tx, userID); err != nil {
			return err
		}

		// Keyset-paginate trashed canvases (200 per batch, canvas_id + manifest only)
		// so large trash never loads multi-MB payload/drawings or unbounded manifest slices.
		purgedSHAs := make(map[string]struct{})
		afterCanvasID := ""
		for {
			var trashed []struct {
				CanvasID             string `gorm:"column:canvas_id"`
				ResourceManifestJSON string `gorm:"column:resource_manifest_json"`
			}
			if err := tx.Model(&model.CloudSyncCanvas{}).
				Select("canvas_id, resource_manifest_json").
				Where("user_id = ? AND deleted = ? AND canvas_id > ?", userID, true, afterCanvasID).
				Order("canvas_id ASC").
				Limit(cloudSyncBlobQueryChunkSize).
				Scan(&trashed).Error; err != nil {
				return err
			}
			if len(trashed) == 0 {
				break
			}
			trashedIDs := make([]string, 0, len(trashed))
			for _, c := range trashed {
				trashedIDs = append(trashedIDs, c.CanvasID)
				_ = extractManifestSHA256s(c.ResourceManifestJSON, purgedSHAs)
			}
			afterCanvasID = trashed[len(trashed)-1].CanvasID

			rows, rErr := tx.Model(&model.CloudSyncCanvasRevision{}).
				Select("resource_manifest_json").
				Where("user_id = ? AND canvas_id IN ?", userID, trashedIDs).
				Rows()
			if rErr != nil {
				return rErr
			}
			for rows.Next() {
				var raw string
				if sErr := rows.Scan(&raw); sErr != nil {
					_ = rows.Close()
					return sErr
				}
				_ = extractManifestSHA256s(raw, purgedSHAs)
			}
			if sErr := rows.Err(); sErr != nil {
				_ = rows.Close()
				return sErr
			}
			_ = rows.Close()

			if err := deleteUserCloudSyncCanvasBatches(tx, userID, trashedIDs, 0); err != nil {
				return err
			}
			purgedCanvases += len(trashedIDs)
			if len(trashed) < cloudSyncBlobQueryChunkSize {
				break
			}
		}

		referenced, err := collectUserReferencedCloudSyncSHAs(tx, userID)
		if err != nil {
			return err
		}

		var readyBlobs []struct {
			ID          int64  `gorm:"column:id"`
			SHA256      string `gorm:"column:sha256"`
			ConfirmedAt int64  `gorm:"column:confirmed_at"`
			CreatedAt   int64  `gorm:"column:created_at"`
		}
		if err := tx.Model(&model.CloudSyncBlob{}).
			Select("id, sha256, confirmed_at, created_at").
			Where("user_id = ? AND status = ?", userID, model.CloudSyncBlobStatusReady).
			Scan(&readyBlobs).Error; err != nil {
			return err
		}
		toDeleteIDs := make([]int64, 0)
		for _, blob := range readyBlobs {
			if _, stillUsed := referenced[blob.SHA256]; stillUsed {
				continue
			}
			_, fromPurged := purgedSHAs[blob.SHA256]
			effectiveAgeAt := blob.ConfirmedAt
			if effectiveAgeAt <= 0 {
				effectiveAgeAt = blob.CreatedAt
			}
			if !fromPurged && effectiveAgeAt > orphanGraceCutoff {
				continue
			}
			toDeleteIDs = append(toDeleteIDs, blob.ID)
		}
		if len(toDeleteIDs) > 0 {
			if _, err := markUserReadyBlobsDeleting(tx, userID, toDeleteIDs); err != nil {
				return err
			}
		}
		return nil
	})
	unlock()

	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "清理回收站失败，请稍后重试")
	}

	// Bounded fast inline COS drain outside DB transaction so typical purges
	// physically free quota immediately without risking HTTP gateway timeouts.
	// Any remaining rows stay status='deleting' and are drained by periodic GC.
	drainCtx, cancel := context.WithTimeout(ctx, cloudSyncManualPurgeInlineTimeout)
	freedBlobs, freedBytes := drainDeletingCloudSyncBlobs(drainCtx, store, userID, now, cloudSyncManualPurgeInlineDrainLimit)
	cancel()

	usedBytes, _, err := sumCloudSyncReadyBytes(model.DB.WithContext(ctx), userID)
	if err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步已用空间失败")
	}

	return &CloudSyncTrashPurgeResponse{
		PurgedCanvases: purgedCanvases,
		FreedBlobs:     freedBlobs,
		FreedBytes:     freedBytes,
		UsedBytes:      usedBytes,
		QuotaBytes:     cfg.DefaultQuotaBytes,
	}, nil
}

// CleanupCloudSyncStorage runs one background GC pass:
//  1. Atomically claim expired pending upload blobs (>1h) into status='deleting'.
//  2. Keyset-paginate candidate users to hard-delete soft-deleted canvases past
//     TrashRetentionSeconds (default 1 day) and mark unreferenced ready blobs
//     (aged past cutoff) as deleting.
//  3. Keyset-drain claimable deleting blobs from COS and remove their DB rows.
func CleanupCloudSyncStorage(ctx context.Context, now time.Time) (CloudSyncCleanupResult, error) {
	var result CloudSyncCleanupResult
	store := GetCloudSyncBlobStore()
	if store == nil || model.DB == nil {
		return result, nil
	}
	cfg := GetCloudSyncConfig()
	startedAt := time.Now()
	nowUnix := now.Unix()
	pendingCutoff := nowUnix - cloudSyncPendingWindowSeconds
	trashCutoff := nowUnix - cfg.TrashRetentionSeconds

	// 1. Claim expired pending blobs into terminal deleting state before COS delete.
	for {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		claimed, err := claimExpiredCloudSyncPendingBlobs(ctx, 0, pendingCutoff, cloudSyncGCExpiredPendingBatch)
		if err != nil {
			return result, err
		}
		result.ExpiredPendingClaimed += claimed
		if claimed < cloudSyncGCExpiredPendingBatch {
			break
		}
	}

	// 2. Keyset-paginate candidate users (user_id > afterUserID ORDER BY user_id ASC)
	// so >100 active users or a single poison-pill user can never starve others.
	afterUserID := 0
	for {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		var trashUserIDs []int
		if err := model.DB.WithContext(ctx).Model(&model.CloudSyncCanvas{}).
			Distinct("user_id").
			Where("deleted = ? AND updated_at <= ? AND user_id > ?", true, trashCutoff, afterUserID).
			Order("user_id ASC").
			Limit(cloudSyncGCUsersPageSize).
			Pluck("user_id", &trashUserIDs).Error; err != nil {
			return result, err
		}
		var blobUserIDs []int
		if err := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
			Distinct("user_id").
			Where("status = ? AND COALESCE(NULLIF(confirmed_at, 0), created_at) <= ? AND user_id > ?", model.CloudSyncBlobStatusReady, trashCutoff, afterUserID).
			Order("user_id ASC").
			Limit(cloudSyncGCUsersPageSize).
			Pluck("user_id", &blobUserIDs).Error; err != nil {
			return result, err
		}

		mergedSet := make(map[int]struct{}, len(trashUserIDs)+len(blobUserIDs))
		for _, uid := range trashUserIDs {
			mergedSet[uid] = struct{}{}
		}
		for _, uid := range blobUserIDs {
			mergedSet[uid] = struct{}{}
		}
		if len(mergedSet) == 0 {
			break
		}
		pageUsers := make([]int, 0, len(mergedSet))
		for uid := range mergedSet {
			pageUsers = append(pageUsers, uid)
		}
		sort.Ints(pageUsers)
		if len(pageUsers) > cloudSyncGCUsersPageSize {
			pageUsers = pageUsers[:cloudSyncGCUsersPageSize]
		}

		for _, uid := range pageUsers {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			afterUserID = uid
			purged, marked, err := gcCloudSyncUserTx(ctx, uid, trashCutoff)
			if err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("cloud sync GC skipped user_id=%d due to error: %v", uid, err))
				continue
			}
			result.PurgedTrashCanvases += purged
			result.MarkedDeletingBlobs += marked
		}
	}

	// 3. Keyset-drain all currently claimable deleting blobs across users,
	// advancing lease wall-clock by elapsed GC time so long passes never mint
	// already-expired leases.
	drainNow := nowUnix + int64(time.Since(startedAt)/time.Second)
	deletedCOS, freedBytes := drainDeletingCloudSyncBlobs(ctx, store, 0, drainNow, 0)
	result.DeletedCOSBlobs = deletedCOS
	result.FreedBytes = freedBytes
	return result, nil
}

func gcCloudSyncUserTx(ctx context.Context, userID int, cutoff int64) (purgedCanvases int, markedDeleting int, err error) {
	unlock := acquireCloudSyncSQLiteUserLock(userID)
	defer unlock()

	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if lockErr := lockCloudSyncUserQuota(tx, userID); lockErr != nil {
			return lockErr
		}

		var expiredCanvasIDs []string
		if qErr := tx.Model(&model.CloudSyncCanvas{}).
			Where("user_id = ? AND deleted = ? AND updated_at <= ?", userID, true, cutoff).
			Pluck("canvas_id", &expiredCanvasIDs).Error; qErr != nil {
			return qErr
		}
		if len(expiredCanvasIDs) > 0 {
			if dErr := deleteUserCloudSyncCanvasBatches(tx, userID, expiredCanvasIDs, cutoff); dErr != nil {
				return dErr
			}
			purgedCanvases = len(expiredCanvasIDs)
		}

		referenced, refErr := collectUserReferencedCloudSyncSHAs(tx, userID)
		if refErr != nil {
			return refErr
		}

		var agedReady []struct {
			ID     int64  `gorm:"column:id"`
			SHA256 string `gorm:"column:sha256"`
		}
		if qErr := tx.Model(&model.CloudSyncBlob{}).
			Select("id, sha256").
			Where("user_id = ? AND status = ? AND COALESCE(NULLIF(confirmed_at, 0), created_at) <= ?", userID, model.CloudSyncBlobStatusReady, cutoff).
			Scan(&agedReady).Error; qErr != nil {
			return qErr
		}
		orphanIDs := make([]int64, 0)
		for _, blob := range agedReady {
			if _, stillUsed := referenced[blob.SHA256]; stillUsed {
				continue
			}
			orphanIDs = append(orphanIDs, blob.ID)
		}
		if len(orphanIDs) > 0 {
			marked, mErr := markUserReadyBlobsDeleting(tx, userID, orphanIDs)
			if mErr != nil {
				return mErr
			}
			markedDeleting = marked
		}
		return nil
	})
	return purgedCanvases, markedDeleting, err
}
