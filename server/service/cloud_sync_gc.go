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

// CloudSyncCleanupResult summarizes a background GC pass across spaces.
type CloudSyncCleanupResult struct {
	ExpiredPendingClaimed int   `json:"expired_pending_claimed"`
	PurgedTrashCanvases   int   `json:"purged_trash_canvases"`
	PrunedRevisions       int   `json:"pruned_revisions"`
	MarkedDeletingBlobs   int   `json:"marked_deleting_blobs"`
	DeletedCOSBlobs       int   `json:"deleted_cos_blobs"`
	FreedBytes            int64 `json:"freed_bytes"`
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
	if syncGC.ExpiredPendingClaimed > 0 || syncGC.PurgedTrashCanvases > 0 || syncGC.PrunedRevisions > 0 || syncGC.MarkedDeletingBlobs > 0 || syncGC.DeletedCOSBlobs > 0 {
		logger.LogInfo(ctx, fmt.Sprintf(
			"cloud sync cleanup: expired_pending=%d purged_trash_canvases=%d pruned_revisions=%d marked_deleting=%d deleted_cos_blobs=%d freed_bytes=%d",
			syncGC.ExpiredPendingClaimed,
			syncGC.PurgedTrashCanvases,
			syncGC.PrunedRevisions,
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

// collectSpaceReferencedCloudSyncSHAs streams the union of all SHA-256 digests
// referenced by every remaining canvas row and every revision row in one space.
// Fails closed on corrupt manifest JSON so GC never deletes a referenced blob.
func collectSpaceReferencedCloudSyncSHAs(tx *gorm.DB, teamID, ownerUserID int) (map[string]struct{}, error) {
	referenced := make(map[string]struct{})

	scanManifestColumn := func(tableModel any, label string) error {
		rows, err := tx.Model(tableModel).
			Select("resource_manifest_json").
			Where("team_id = ? AND user_id = ?", teamID, ownerUserID).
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
				return fmt.Errorf("corrupt %s resource manifest for team=%d user=%d: %w", label, teamID, ownerUserID, err)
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

func claimExpiredCloudSyncPendingBlobsForSpace(ctx context.Context, teamID, ownerUserID int, cutoff int64, limit int) (int, error) {
	return claimExpiredCloudSyncPendingBlobsInternal(ctx, true, teamID, ownerUserID, cutoff, limit)
}

func claimExpiredCloudSyncPendingBlobsAll(ctx context.Context, cutoff int64, limit int) (int, error) {
	return claimExpiredCloudSyncPendingBlobsInternal(ctx, false, 0, 0, cutoff, limit)
}

func claimExpiredCloudSyncPendingBlobsInternal(ctx context.Context, scoped bool, teamID, ownerUserID int, cutoff int64, limit int) (int, error) {
	if model.DB == nil {
		return 0, nil
	}
	q := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
		Select("id").
		Where("status = ? AND created_at < ?", model.CloudSyncBlobStatusPending, cutoff).
		Order("created_at ASC, id ASC")
	if scoped {
		q = q.Where("team_id = ? AND user_id = ?", teamID, ownerUserID)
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
		if scoped {
			upd = upd.Where("team_id = ? AND user_id = ?", teamID, ownerUserID)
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

func tryDrainDeletingCloudSyncBlob(ctx context.Context, store CloudSyncBlobStore, row model.CloudSyncBlob, nowUnix int64) (deleted bool, failed bool) {
	targetStore := cloudSyncStoreForBackend(row.StorageBackend, store)
	if targetStore == nil || model.DB == nil {
		return false, targetStore == nil && model.DB != nil
	}
	if freshNow := cloudSyncNow().Unix(); freshNow > nowUnix {
		nowUnix = freshNow
	}
	expectedPrefix := expectedCloudSyncObjectPrefix(row.TeamID, row.UserID)
	if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync skip deleting blob with mismatched key prefix (blob_id=%d team_id=%d user_id=%d)", row.ID, row.TeamID, row.UserID))
		return false, true
	}

	leaseUntil := nowUnix + cloudSyncDeletingLeaseSeconds
	claimRes := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
		Where("id = ? AND team_id = ? AND user_id = ? AND status = ? AND created_at <= ?",
			row.ID, row.TeamID, row.UserID, model.CloudSyncBlobStatusDeleting, nowUnix).
		Update("created_at", leaseUntil)
	if claimRes.Error != nil {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync deleting lease claim failed (blob_id=%d team_id=%d user_id=%d): %v", row.ID, row.TeamID, row.UserID, claimRes.Error))
		return false, true
	}
	if claimRes.RowsAffected != 1 {
		return false, false
	}

	delCtx, cancel := context.WithTimeout(ctx, cloudSyncDeletingCOSDeleteTimeout)
	delErr := targetStore.DeleteObject(delCtx, row.ObjectKey)
	cancel()
	if delErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync COS delete failed, will retry after lease (blob_id=%d team_id=%d user_id=%d key=%s): %v", row.ID, row.TeamID, row.UserID, row.ObjectKey, delErr))
		return false, true
	}

	delRes := model.DB.WithContext(ctx).
		Where("id = ? AND team_id = ? AND user_id = ? AND status = ? AND created_at = ?",
			row.ID, row.TeamID, row.UserID, model.CloudSyncBlobStatusDeleting, leaseUntil).
		Delete(&model.CloudSyncBlob{})
	if delRes.Error != nil {
		logger.LogWarn(ctx, fmt.Sprintf("cloud sync deleting row removal failed (blob_id=%d team_id=%d user_id=%d): %v", row.ID, row.TeamID, row.UserID, delRes.Error))
		return false, true
	}
	return delRes.RowsAffected == 1, false
}

func drainDeletingCloudSyncBlobsForSpace(ctx context.Context, store CloudSyncBlobStore, teamID, ownerUserID int, nowUnix int64, limit int) (int, int64) {
	return drainDeletingCloudSyncBlobsInternal(ctx, store, true, teamID, ownerUserID, nowUnix, limit)
}

func drainDeletingCloudSyncBlobsAll(ctx context.Context, store CloudSyncBlobStore, nowUnix int64, limit int) (int, int64) {
	return drainDeletingCloudSyncBlobsInternal(ctx, store, false, 0, 0, nowUnix, limit)
}

func drainDeletingCloudSyncBlobsInternal(ctx context.Context, store CloudSyncBlobStore, scoped bool, teamID, ownerUserID int, nowUnix int64, limit int) (int, int64) {
	if (store == nil && GetGlobalCloudSyncCOSStore() == nil && GetGlobalCloudSyncR2Store() == nil) || model.DB == nil {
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
		if scoped {
			q = q.Where("team_id = ? AND user_id = ?", teamID, ownerUserID)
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

func deleteSpaceCloudSyncCanvasBatches(tx *gorm.DB, teamID, ownerUserID int, canvasIDs []string, cutoff int64) error {
	hasSessionsTable := tx.Migrator().HasTable(&model.CloudSyncCanvasSession{})
	for start := 0; start < len(canvasIDs); start += cloudSyncBlobQueryChunkSize {
		end := min(start+cloudSyncBlobQueryChunkSize, len(canvasIDs))
		chunk := canvasIDs[start:end]
		if err := tx.Where("team_id = ? AND user_id = ? AND canvas_id IN ?", teamID, ownerUserID, chunk).
			Delete(&model.CloudSyncCanvasRevision{}).Error; err != nil {
			return err
		}
		if hasSessionsTable {
			var sessDel *gorm.DB
			if teamID > 0 {
				// Team canvas purge cleans up every team member's private assistant
				// sessions attached to the permanently removed team canvas.
				sessDel = tx.Where("team_id = ? AND canvas_id IN ?", teamID, chunk).Delete(&model.CloudSyncCanvasSession{})
			} else {
				sessDel = tx.Where("team_id = 0 AND user_id = ? AND canvas_id IN ?", ownerUserID, chunk).Delete(&model.CloudSyncCanvasSession{})
			}
			if sessDel.Error != nil {
				return sessDel.Error
			}
		}
		delCanvas := tx.Where("team_id = ? AND user_id = ? AND canvas_id IN ? AND deleted = ?", teamID, ownerUserID, chunk, true)
		if cutoff > 0 {
			delCanvas = delCanvas.Where("updated_at <= ?", cutoff)
		}
		if err := delCanvas.Delete(&model.CloudSyncCanvas{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func markSpaceReadyBlobsDeleting(tx *gorm.DB, teamID, ownerUserID int, blobIDs []int64) (int, error) {
	marked := 0
	for start := 0; start < len(blobIDs); start += cloudSyncBlobQueryChunkSize {
		end := min(start+cloudSyncBlobQueryChunkSize, len(blobIDs))
		res := tx.Model(&model.CloudSyncBlob{}).
			Where("id IN ? AND team_id = ? AND user_id = ? AND status = ?", blobIDs[start:end], teamID, ownerUserID, model.CloudSyncBlobStatusReady).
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

func PurgeCloudSyncTrash(ctx context.Context, userID int) (*CloudSyncTrashPurgeResponse, error) {
	return PurgeCloudSyncTrashForSpace(ctx, userID, "")
}

// PurgeCloudSyncTrashForSpace immediately hard-deletes all soft-deleted canvases
// in the target space's trash, marks newly unreferenced ready blobs as deleting,
// runs a bounded fast COS drain, and leaves overflow to periodic background GC.
func PurgeCloudSyncTrashForSpace(ctx context.Context, userID int, teamPublicID string) (*CloudSyncTrashPurgeResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpaceForStatus(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if space.TeamID > 0 && space.PlanStatus == model.BeefTVMembershipStatusNone {
		return nil, newCloudSyncError(http.StatusForbidden, "sync_team_cloud_not_activated", "该团队暂未开通团队云空间")
	}
	if !space.CanPurgeTrash {
		return nil, newCloudSyncError(http.StatusForbidden, "sync_team_permission_denied", "仅团队所有者或管理员可清理团队回收站")
	}
	now := cloudSyncNow().Unix()
	orphanGraceCutoff := now - cloudSyncManualPurgeGraceSeconds

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	var purgedCanvases int

	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}

		purgedSHAs := make(map[string]struct{})
		afterCanvasID := ""
		for {
			var trashed []struct {
				CanvasID             string `gorm:"column:canvas_id"`
				ResourceManifestJSON string `gorm:"column:resource_manifest_json"`
			}
			if err := tx.Model(&model.CloudSyncCanvas{}).
				Select("canvas_id, resource_manifest_json").
				Where("team_id = ? AND user_id = ? AND deleted = ? AND canvas_id > ?", space.TeamID, space.OwnerUserID, true, afterCanvasID).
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
				Where("team_id = ? AND user_id = ? AND canvas_id IN ?", space.TeamID, space.OwnerUserID, trashedIDs).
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

			if err := deleteSpaceCloudSyncCanvasBatches(tx, space.TeamID, space.OwnerUserID, trashedIDs, 0); err != nil {
				return err
			}
			purgedCanvases += len(trashedIDs)
			if len(trashed) < cloudSyncBlobQueryChunkSize {
				break
			}
		}

		referenced, err := collectSpaceReferencedCloudSyncSHAs(tx, space.TeamID, space.OwnerUserID)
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
			Where("team_id = ? AND user_id = ? AND status = ?", space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusReady).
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
			if _, err := markSpaceReadyBlobsDeleting(tx, space.TeamID, space.OwnerUserID, toDeleteIDs); err != nil {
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

	drainCtx, cancel := context.WithTimeout(ctx, cloudSyncManualPurgeInlineTimeout)
	freedBlobs, freedBytes := drainDeletingCloudSyncBlobsForSpace(drainCtx, store, space.TeamID, space.OwnerUserID, now, cloudSyncManualPurgeInlineDrainLimit)
	cancel()

	usedBytes, _, err := sumCloudSyncSpaceReadyBytes(model.DB.WithContext(ctx), space.TeamID, space.OwnerUserID)
	if err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步已用空间失败")
	}

	return &CloudSyncTrashPurgeResponse{
		PurgedCanvases: purgedCanvases,
		FreedBlobs:     freedBlobs,
		FreedBytes:     freedBytes,
		UsedBytes:      usedBytes,
		QuotaBytes:     space.StorageLimitBytes,
	}, nil
}

// CleanupCloudSyncStorage runs one background GC pass across all personal and team spaces.
func CleanupCloudSyncStorage(ctx context.Context, now time.Time) (CloudSyncCleanupResult, error) {
	var result CloudSyncCleanupResult
	store := GetCloudSyncBlobStore()
	if (store == nil && GetGlobalCloudSyncCOSStore() == nil && GetGlobalCloudSyncR2Store() == nil) || model.DB == nil {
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
		claimed, err := claimExpiredCloudSyncPendingBlobsAll(ctx, pendingCutoff, cloudSyncGCExpiredPendingBatch)
		if err != nil {
			return result, err
		}
		result.ExpiredPendingClaimed += claimed
		if claimed < cloudSyncGCExpiredPendingBatch {
			break
		}
	}

	// 2. Keyset-paginate candidate (team_id, user_id) spaces lexicographically so
	// both personal (0, uid) and team (tid, 0) spaces are cleaned fairly.
	afterTeamID := -1
	afterUserID := -1
	for {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		var trashSpaces []cloudSyncSpaceKey
		if err := model.DB.WithContext(ctx).Model(&model.CloudSyncCanvas{}).
			Select("DISTINCT team_id, user_id AS owner_user_id").
			Where("deleted = ? AND updated_at <= ? AND ((team_id > ?) OR (team_id = ? AND user_id > ?))",
				true, trashCutoff, afterTeamID, afterTeamID, afterUserID).
			Order("team_id ASC, user_id ASC").
			Limit(cloudSyncGCUsersPageSize).
			Scan(&trashSpaces).Error; err != nil {
			return result, err
		}
		var blobSpaces []cloudSyncSpaceKey
		if err := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
			Select("DISTINCT team_id, user_id AS owner_user_id").
			Where("status = ? AND COALESCE(NULLIF(confirmed_at, 0), created_at) <= ? AND ((team_id > ?) OR (team_id = ? AND user_id > ?))",
				model.CloudSyncBlobStatusReady, trashCutoff, afterTeamID, afterTeamID, afterUserID).
			Order("team_id ASC, user_id ASC").
			Limit(cloudSyncGCUsersPageSize).
			Scan(&blobSpaces).Error; err != nil {
			return result, err
		}
		var revSpaces []cloudSyncSpaceKey
		minRevCutoff := nowUnix - 86400
		if minRevCutoff > 0 {
			if err := model.DB.WithContext(ctx).Model(&model.CloudSyncCanvasRevision{}).
				Select("DISTINCT team_id, user_id AS owner_user_id").
				Where("created_at < ? AND ((team_id > ?) OR (team_id = ? AND user_id > ?))",
					minRevCutoff, afterTeamID, afterTeamID, afterUserID).
				Order("team_id ASC, user_id ASC").
				Limit(cloudSyncGCUsersPageSize).
				Scan(&revSpaces).Error; err != nil {
				return result, err
			}
		}

		mergedSet := make(map[cloudSyncSpaceKey]struct{}, len(trashSpaces)+len(blobSpaces)+len(revSpaces))
		for _, k := range trashSpaces {
			mergedSet[k] = struct{}{}
		}
		for _, k := range blobSpaces {
			mergedSet[k] = struct{}{}
		}
		for _, k := range revSpaces {
			mergedSet[k] = struct{}{}
		}
		if len(mergedSet) == 0 {
			break
		}
		pageSpaces := make([]cloudSyncSpaceKey, 0, len(mergedSet))
		for k := range mergedSet {
			pageSpaces = append(pageSpaces, k)
		}
		sort.Slice(pageSpaces, func(i, j int) bool {
			if pageSpaces[i].TeamID != pageSpaces[j].TeamID {
				return pageSpaces[i].TeamID < pageSpaces[j].TeamID
			}
			return pageSpaces[i].OwnerUserID < pageSpaces[j].OwnerUserID
		})
		if len(pageSpaces) > cloudSyncGCUsersPageSize {
			pageSpaces = pageSpaces[:cloudSyncGCUsersPageSize]
		}

		for _, sp := range pageSpaces {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			afterTeamID = sp.TeamID
			afterUserID = sp.OwnerUserID
			purged, prunedRevs, marked, err := gcCloudSyncSpaceTx(ctx, sp, trashCutoff, nowUnix)
			if err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("cloud sync GC skipped team_id=%d user_id=%d due to error: %v", sp.TeamID, sp.OwnerUserID, err))
				continue
			}
			result.PurgedTrashCanvases += purged
			result.PrunedRevisions += prunedRevs
			result.MarkedDeletingBlobs += marked
		}
	}

	// 3. Keyset-drain all currently claimable deleting blobs across all spaces.
	drainNow := nowUnix + int64(time.Since(startedAt)/time.Second)
	deletedCOS, freedBytes := drainDeletingCloudSyncBlobsAll(ctx, store, drainNow, 0)
	result.DeletedCOSBlobs = deletedCOS
	result.FreedBytes = freedBytes
	return result, nil
}

func resolveSpaceRevisionHistoryDaysForGC(tx *gorm.DB, sp cloudSyncSpaceKey, nowUnix int64) int {
	if !tx.Migrator().HasTable(&model.BeefTVMembershipPlan{}) {
		if sp.TeamID > 0 {
			return 90
		}
		return 7
	}
	if sp.TeamID > 0 {
		if eff, err := model.ResolveEffectiveTeamMembershipWithDB(tx, sp.TeamID, nowUnix); err == nil && eff != nil && eff.VersionHistoryDays > 0 {
			return eff.VersionHistoryDays
		}
		return 90
	}
	if sp.OwnerUserID > 0 {
		if eff, err := model.ResolveEffectiveUserMembershipWithDB(tx, sp.OwnerUserID, nowUnix); err == nil && eff != nil && eff.VersionHistoryDays > 0 {
			return eff.VersionHistoryDays
		}
	}
	return 7
}

func gcCloudSyncSpaceTx(ctx context.Context, sp cloudSyncSpaceKey, cutoff int64, nowUnix int64) (purgedCanvases int, prunedRevisions int, markedDeleting int, err error) {
	spaceCtx := cloudSyncSpaceContext{TeamID: sp.TeamID, OwnerUserID: sp.OwnerUserID}
	unlock := acquireCloudSyncSpaceSQLiteLock(spaceCtx)
	defer unlock()

	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if lockErr := lockCloudSyncSpaceQuota(tx, spaceCtx); lockErr != nil {
			return lockErr
		}

		var expiredCanvasIDs []string
		if qErr := tx.Model(&model.CloudSyncCanvas{}).
			Where("team_id = ? AND user_id = ? AND deleted = ? AND updated_at <= ?", sp.TeamID, sp.OwnerUserID, true, cutoff).
			Pluck("canvas_id", &expiredCanvasIDs).Error; qErr != nil {
			return qErr
		}
		if len(expiredCanvasIDs) > 0 {
			if dErr := deleteSpaceCloudSyncCanvasBatches(tx, sp.TeamID, sp.OwnerUserID, expiredCanvasIDs, cutoff); dErr != nil {
				return dErr
			}
			purgedCanvases = len(expiredCanvasIDs)
		}

		// Prune historical canvas revisions beyond the space's plan retention window,
		// always preserving each canvas's latest revision snapshot. Only target canvases
		// that actually have expired revisions to avoid O(canvases) no-op DELETEs.
		historyDays := resolveSpaceRevisionHistoryDaysForGC(tx, sp, nowUnix)
		revCutoff := cloudSyncRevisionRetentionCutoff(historyDays, nowUnix)
		if revCutoff > 0 {
			var expiredRevCanvasIDs []string
			if qErr := tx.Model(&model.CloudSyncCanvasRevision{}).
				Distinct("canvas_id").
				Where("team_id = ? AND user_id = ? AND created_at < ?", sp.TeamID, sp.OwnerUserID, revCutoff).
				Pluck("canvas_id", &expiredRevCanvasIDs).Error; qErr != nil {
				return qErr
			}
			if len(expiredRevCanvasIDs) > 0 {
				var canvases []struct {
					CanvasID      string `gorm:"column:canvas_id"`
					CloudRevision int64  `gorm:"column:cloud_revision"`
				}
				if qErr := tx.Model(&model.CloudSyncCanvas{}).
					Select("canvas_id, cloud_revision").
					Where("team_id = ? AND user_id = ? AND canvas_id IN ?", sp.TeamID, sp.OwnerUserID, expiredRevCanvasIDs).
					Scan(&canvases).Error; qErr != nil {
					return qErr
				}
				latestByCanvas := make(map[string]int64, len(canvases))
				for _, cv := range canvases {
					latestByCanvas[cv.CanvasID] = cv.CloudRevision
				}
				for _, cid := range expiredRevCanvasIDs {
					latestRev, exists := latestByCanvas[cid]
					var res *gorm.DB
					if exists {
						res = tx.Where(
							"team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision < ? AND created_at < ?",
							sp.TeamID, sp.OwnerUserID, cid, latestRev, revCutoff,
						).Delete(&model.CloudSyncCanvasRevision{})
					} else {
						// Orphan revisions whose parent canvas row no longer exists.
						res = tx.Where(
							"team_id = ? AND user_id = ? AND canvas_id = ? AND created_at < ?",
							sp.TeamID, sp.OwnerUserID, cid, revCutoff,
						).Delete(&model.CloudSyncCanvasRevision{})
					}
					if res.Error != nil {
						return res.Error
					}
					prunedRevisions += int(res.RowsAffected)
				}
			}
		}

		referenced, refErr := collectSpaceReferencedCloudSyncSHAs(tx, sp.TeamID, sp.OwnerUserID)
		if refErr != nil {
			return refErr
		}

		var agedReady []struct {
			ID     int64  `gorm:"column:id"`
			SHA256 string `gorm:"column:sha256"`
		}
		if qErr := tx.Model(&model.CloudSyncBlob{}).
			Select("id, sha256").
			Where("team_id = ? AND user_id = ? AND status = ? AND COALESCE(NULLIF(confirmed_at, 0), created_at) <= ?",
				sp.TeamID, sp.OwnerUserID, model.CloudSyncBlobStatusReady, cutoff).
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
			marked, mErr := markSpaceReadyBlobsDeleting(tx, sp.TeamID, sp.OwnerUserID, orphanIDs)
			if mErr != nil {
				return mErr
			}
			markedDeleting = marked
		}
		return nil
	})
	return purgedCanvases, prunedRevisions, markedDeleting, err
}
