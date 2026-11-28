package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	ArtifactDeletedObjectRetention = 30 * 24 * time.Hour
	ArtifactMaxVersionsPerParent   = 5
	artifactCleanupInterval        = 24 * time.Hour
	// SyncImageArtifactRetention bounds the audit copies kept for synchronous
	// API image requests. They are exempt from the workspace cap, so this clock
	// is the only thing that keeps them from accumulating.
	SyncImageArtifactRetention = 7 * 24 * time.Hour
)

var (
	artifactCleanupOnce           sync.Once
	sqliteArtifactStorageLimitMu  sync.Mutex
	syncImageCleanupBatchSize     = 200
	syncImageCleanupTimeout       = 10 * time.Minute
	ErrArtifactStorageCapExceeded = errors.New("artifact storage cap exceeded")
)

type ArtifactCleanupResult struct {
	DeletedObjects      int
	SoftDeletedVersions int
	SkippedReferenced   int
	ExpiredAuditImages  int
}

func ArtifactStorageLimitBytes() int64 {
	limit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	// The approved first release has no unlimited or paid storage tier. Keep
	// stricter operator limits, but do not let old persisted defaults bypass 100 MB.
	if limit <= 0 || limit > operation_setting.DefaultArtifactStorageLimitBytes {
		return operation_setting.DefaultArtifactStorageLimitBytes
	}
	return limit
}

func withArtifactStorageMutation(fn func() error) error {
	if common.UsingSQLite {
		sqliteArtifactStorageLimitMu.Lock()
		defer sqliteArtifactStorageLimitMu.Unlock()
	}
	return fn()
}

// GeneratedArtifactReservationBytes is the per-object ceiling used to hold
// headroom before provider/worker execution. Image outputs are already bounded
// by MaxArtifactUploadFileSize (20 MiB). PPT worker output is bounded by
// MaxPresentationPPTXOutputBytes (50 MiB). Online workspace video archives are
// bounded by artifactFileObjectCeiling() (100 MiB, matching ObjectKindArtifactFile
// and the /internal/video-archive Worker cap), so ReserveGeneratedArtifactBytes
// clamps to remaining headroom cleanly while managed transient video delivery
// (outside online workspace archival) supports up to MaxManagedVideoBytes (2 GiB).
func GeneratedArtifactReservationBytes(artifactType string) int64 {
	switch strings.TrimSpace(artifactType) {
	case model.ArtifactTypeVideo:
		return artifactFileObjectCeiling()
	case model.ArtifactTypePPTX:
		return MaxPresentationPPTXOutputBytes
	default:
		return MaxArtifactUploadFileSize
	}
}

type OnlineArtifactStorageUsage struct {
	LimitBytes     int64 `json:"limit_bytes"`
	UsedBytes      int64 `json:"used_bytes"`
	ReservedBytes  int64 `json:"reserved_bytes"`
	AvailableBytes int64 `json:"available_bytes"`
}

func GetOnlineArtifactStorageUsage(userId int) (OnlineArtifactStorageUsage, error) {
	used, reserved, err := model.ArtifactStorageUsage(userId)
	if err != nil {
		return OnlineArtifactStorageUsage{}, err
	}
	limit := ArtifactStorageLimitBytes()
	available := int64(0)
	if limit > 0 {
		charged := used + reserved
		if charged < limit {
			available = limit - charged
		}
	}
	return OnlineArtifactStorageUsage{
		LimitBytes:     limit,
		UsedBytes:      used,
		ReservedBytes:  reserved,
		AvailableBytes: available,
	}, nil
}

// ReserveGeneratedArtifactBytes holds headroom for an uploading placeholder.
// It must run inside a user-locked transaction. Returns ErrArtifactStorageCapExceeded
// when no capacity remains. Reservation is min(objectMaxBytes, remaining).
// A positive remaining amount smaller than objectMaxBytes still admits the
// generation; finalize may then record a larger actual size.
func ReserveGeneratedArtifactBytes(tx *gorm.DB, userId int, objectMaxBytes int64) (int64, error) {
	if err := lockArtifactStorageUser(tx, userId); err != nil {
		return 0, err
	}
	if objectMaxBytes < 0 {
		objectMaxBytes = 0
	}
	limit := ArtifactStorageLimitBytes()
	if limit == 0 {
		return objectMaxBytes, nil
	}
	used, reserved, err := model.ArtifactStorageUsageWithDB(tx, userId)
	if err != nil {
		return 0, err
	}
	available := limit - used - reserved
	if available <= 0 {
		return 0, ErrArtifactStorageCapExceeded
	}
	if objectMaxBytes == 0 || objectMaxBytes > available {
		return available, nil
	}
	return objectMaxBytes, nil
}

func CreateArtifactWithStorageLimit(artifact *model.Artifact) (*model.Artifact, error) {
	limit := ArtifactStorageLimitBytes()
	if limit == 0 || artifact.SizeBytes <= 0 {
		return model.CreateArtifact(artifact)
	}
	var created *model.Artifact
	err := withArtifactStorageMutation(func() error {
		return model.DB.Transaction(func(tx *gorm.DB) error {
			if err := lockArtifactStorageUser(tx, artifact.UserId); err != nil {
				return err
			}
			current, err := model.SumArtifactStorageBytesWithDB(tx, artifact.UserId)
			if err != nil {
				return err
			}
			if current+artifact.SizeBytes > limit {
				return ErrArtifactStorageCapExceeded
			}
			created, err = model.CreateArtifactWithDB(tx, artifact)
			return err
		})
	})
	return created, err
}

// CreateArtifactAccountingActualBytes records an already-accepted generation
// result. It never rejects because the caller is past the expensive provider
// boundary; overshoot is accounted and later submissions are blocked.
func CreateArtifactAccountingActualBytes(artifact *model.Artifact) (*model.Artifact, error) {
	if artifact == nil {
		return nil, errors.New("artifact is nil")
	}
	var created *model.Artifact
	err := withArtifactStorageMutation(func() error {
		return model.DB.Transaction(func(tx *gorm.DB) error {
			if err := lockArtifactStorageUser(tx, artifact.UserId); err != nil {
				return err
			}
			var err error
			created, err = model.CreateArtifactWithDB(tx, artifact)
			return err
		})
	})
	return created, err
}

// CreateGeneratedArtifactReservation creates an uploading placeholder whose
// SizeBytes hold storage headroom until finalize or failure.
func CreateGeneratedArtifactReservation(artifact *model.Artifact, objectMaxBytes int64) (*model.Artifact, error) {
	if artifact == nil {
		return nil, errors.New("artifact is nil")
	}
	artifact.Status = model.ArtifactStatusUploading
	var created *model.Artifact
	err := withArtifactStorageMutation(func() error {
		return model.DB.Transaction(func(tx *gorm.DB) error {
			reserved, err := ReserveGeneratedArtifactBytes(tx, artifact.UserId, objectMaxBytes)
			if err != nil {
				return err
			}
			artifact.SizeBytes = reserved
			created, err = model.CreateArtifactWithDB(tx, artifact)
			return err
		})
	})
	return created, err
}

func lockArtifactStorageUser(tx *gorm.DB, userId int) error {
	// A no-op UPDATE is used intentionally so SQLite, MySQL 5.7, and
	// PostgreSQL all serialize storage-cap decisions inside the surrounding
	// transaction. MySQL reports changed rows (not matched rows) unless
	// clientFoundRows is enabled, so RowsAffected==0 does not by itself mean
	// the user is missing.
	result := tx.Model(&model.User{}).
		Where("id = ?", userId).
		UpdateColumn("quota", gorm.Expr("quota"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var count int64
	if err := tx.Model(&model.User{}).Where("id = ?", userId).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func DeleteArtifactObjectBestEffort(ctx context.Context, storageKey string, reason string) {
	if err := GetArtifactObjectStore().Delete(ctx, storageKey); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("artifact object delete failed reason=%s key=%s: %v", reason, storageKey, err))
	}
}

func CleanupArtifactLifecycle(ctx context.Context, now time.Time) (ArtifactCleanupResult, error) {
	var result ArtifactCleanupResult
	deletedObjects, err := cleanupDeletedArtifactObjects(ctx, now.Add(-ArtifactDeletedObjectRetention).Unix())
	if err != nil {
		return result, err
	}
	result.DeletedObjects = deletedObjects

	softDeletedVersions, skippedReferenced, err := cleanupOldArtifactVersions()
	if err != nil {
		return result, err
	}
	result.SoftDeletedVersions = softDeletedVersions
	result.SkippedReferenced = skippedReferenced

	expiredAuditImages, syncErr := cleanupSyncImageArtifacts(ctx, now.Add(-SyncImageArtifactRetention).Unix())
	result.ExpiredAuditImages = expiredAuditImages
	receiptErr := CleanupImageReceipts(ctx, now)
	return result, errors.Join(syncErr, receiptErr)
}

// cleanupSyncImageArtifacts expires the audit copies kept for synchronous API
// image requests. The row is soft-deleted first, then its object is deleted; a
// failed delete leaves a soft-deleted row with a key, which
// ListTransientImageArtifactsBeforeAfter keeps handing back on subsequent runs
// until the object is gone. Keyset pagination drains the full backlog in one
// pass without spinning on rows whose object delete fails, bounded by its own
// timeout so large backlogs never starve sibling cleanup phases.
func cleanupSyncImageArtifacts(ctx context.Context, cutoff int64) (int, error) {
	timeout := syncImageCleanupTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	batchSize := syncImageCleanupBatchSize
	if batchSize <= 0 {
		batchSize = 200
	}
	expired := 0
	var afterCreatedAt int64
	var afterID int64
	for {
		if err := ctx.Err(); err != nil {
			return expired, err
		}
		artifacts, err := model.ListTransientImageArtifactsBeforeAfter(cutoff, afterCreatedAt, afterID, batchSize)
		if err != nil {
			return expired, err
		}
		if len(artifacts) == 0 {
			return expired, nil
		}
		for _, artifact := range artifacts {
			if artifact == nil {
				continue
			}
			afterCreatedAt = artifact.CreatedAt
			afterID = artifact.ID
			if err := ctx.Err(); err != nil {
				return expired, err
			}
			if err := model.DeleteArtifact(artifact.UserId, artifact.PublicID); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.LogWarn(ctx, fmt.Sprintf("sync image retention soft delete failed artifact=%s: %v", artifact.PublicID, err))
				continue
			}
			if artifact.StorageKey != "" {
				if err := GetArtifactObjectStore().Delete(ctx, artifact.StorageKey); err != nil {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return expired, ctxErr
					}
					logger.LogWarn(ctx, fmt.Sprintf("sync image retention delete object failed artifact=%s: %v", artifact.PublicID, err))
					continue
				}
				if err := model.MarkArtifactObjectDeleted(artifact.UserId, artifact.PublicID); err != nil {
					logger.LogWarn(ctx, fmt.Sprintf("sync image retention mark object deleted failed artifact=%s: %v", artifact.PublicID, err))
					continue
				}
			}
			expired++
		}
		if len(artifacts) < batchSize {
			if err := ctx.Err(); err != nil {
				return expired, err
			}
			return expired, nil
		}
	}
}

func cleanupDeletedArtifactObjects(ctx context.Context, cutoff int64) (int, error) {
	artifacts, err := model.ListDeletedArtifactsBefore(cutoff, 100)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, artifact := range artifacts {
		if artifact == nil || artifact.StorageKey == "" {
			continue
		}
		// External rows are lifecycle tombstones for bytes owned by another
		// service. Clear the local locator after retention without ever resolving
		// it against BeefAPI's local/R2 object store.
		if artifact.Type == model.ArtifactTypeExternal {
			if err := model.MarkArtifactObjectDeleted(artifact.UserId, artifact.PublicID); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("artifact cleanup mark external locator deleted failed artifact=%s: %v", artifact.PublicID, err))
				continue
			}
			deleted++
			continue
		}
		if err := GetArtifactObjectStore().Delete(ctx, artifact.StorageKey); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("artifact cleanup delete object failed key=%s artifact=%s: %v", artifact.StorageKey, artifact.PublicID, err))
			continue
		}
		if err := model.MarkArtifactObjectDeleted(artifact.UserId, artifact.PublicID); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("artifact cleanup mark object deleted failed artifact=%s: %v", artifact.PublicID, err))
			continue
		}
		deleted++
	}
	return deleted, nil
}

func cleanupOldArtifactVersions() (int, int, error) {
	refs, err := model.ListArtifactParentsWithVersions(100)
	if err != nil {
		return 0, 0, err
	}
	softDeleted := 0
	skippedReferenced := 0
	for _, ref := range refs {
		versions, err := model.ListArtifactVersionsByParent(ref.UserId, ref.ParentPublicID)
		if err != nil {
			return softDeleted, skippedReferenced, err
		}
		if len(versions) <= ArtifactMaxVersionsPerParent {
			continue
		}
		candidates := versions[ArtifactMaxVersionsPerParent:]
		ids := make([]string, 0, len(candidates))
		for _, artifact := range candidates {
			if artifact != nil {
				ids = append(ids, artifact.PublicID)
			}
		}
		referenced, err := model.ReferencedArtifactIDsByMessages(ref.UserId, ids)
		if err != nil {
			return softDeleted, skippedReferenced, err
		}
		for _, artifact := range candidates {
			if artifact == nil {
				continue
			}
			// An online image placeholder can be older than five sibling
			// versions while provider work is still running. Soft-deleting it
			// would strand the worker's terminal CAS and its billing reservation.
			// Uploading rows are lifecycle-owned by their task, never by version
			// retention.
			if artifact.Status == model.ArtifactStatusUploading {
				continue
			}
			if referenced[artifact.PublicID] {
				skippedReferenced++
				continue
			}
			if err := model.DeleteArtifact(artifact.UserId, artifact.PublicID); err != nil {
				return softDeleted, skippedReferenced, err
			}
			softDeleted++
		}
	}
	return softDeleted, skippedReferenced, nil
}

func StartArtifactCleanupTask() {
	artifactCleanupOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			ticker := time.NewTicker(artifactCleanupInterval)
			defer ticker.Stop()
			runArtifactCleanupOnce()
			for range ticker.C {
				runArtifactCleanupOnce()
			}
		})
	})
}

func runArtifactCleanupOnce() {
	if err := CleanupCOSObjects(context.Background(), time.Now()); err != nil {
		common.SysLog("COS object cleanup failed: " + err.Error())
	}
	if err := CleanupCOSImageReferences(context.Background(), time.Now()); err != nil {
		common.SysLog("COS image reference cleanup failed")
	}
	result, err := CleanupArtifactLifecycle(context.Background(), time.Now())
	if err != nil {
		logger.LogError(context.Background(), fmt.Sprintf("artifact cleanup failed: %v", err))
	}
	if result.DeletedObjects > 0 || result.SoftDeletedVersions > 0 || result.SkippedReferenced > 0 || result.ExpiredAuditImages > 0 {
		logger.LogInfo(context.Background(), fmt.Sprintf(
			"artifact cleanup: deleted_objects=%d soft_deleted_versions=%d skipped_referenced=%d expired_audit_images=%d",
			result.DeletedObjects,
			result.SoftDeletedVersions,
			result.SkippedReferenced,
			result.ExpiredAuditImages,
		))
	}
}
