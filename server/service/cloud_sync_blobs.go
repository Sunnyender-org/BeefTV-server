package service

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type CloudSyncBlobPresignUploadItemRequest struct {
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	MimeType  string `json:"mime_type"`
}

type CloudSyncBlobPresignUploadRequest struct {
	Items []CloudSyncBlobPresignUploadItemRequest `json:"items"`
}

type CloudSyncBlobPresignUploadItemResponse struct {
	SHA256    string            `json:"sha256"`
	Exists    bool              `json:"exists"`
	ObjectKey string            `json:"object_key"`
	SizeBytes int64             `json:"size_bytes"`
	MimeType  string            `json:"mime_type"`
	UploadURL string            `json:"upload_url,omitempty"`
	Method    string            `json:"method,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	ExpiresAt int64             `json:"expires_at,omitempty"`
}

type CloudSyncBlobPresignUploadResponse struct {
	Items        []CloudSyncBlobPresignUploadItemResponse `json:"items"`
	QuotaBytes   int64                                    `json:"quota_bytes"`
	UsedBytes    int64                                    `json:"used_bytes"`
	PendingBytes int64                                    `json:"pending_bytes"`
}

type CloudSyncBlobConfirmRequest struct {
	SHA256s []string `json:"sha256s"`
}

type CloudSyncBlobConfirmResponse struct {
	Confirmed  []string `json:"confirmed"`
	UsedBytes  int64    `json:"used_bytes"`
	QuotaBytes int64    `json:"quota_bytes"`
}

type CloudSyncBlobPresignDownloadRequest struct {
	SHA256s []string `json:"sha256s"`
	Mode    string   `json:"mode,omitempty"`
}

type CloudSyncBlobPresignDownloadItemResponse struct {
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	MimeType    string `json:"mime_type"`
	DownloadURL string `json:"download_url"`
	ExpiresAt   int64  `json:"expires_at"`
}

type CloudSyncBlobPresignDownloadResponse struct {
	URLs                      map[string]string                          `json:"urls"`
	Missing                   []string                                   `json:"missing"`
	ExpiresInSeconds          int                                        `json:"expires_in_seconds"`
	Items                     []CloudSyncBlobPresignDownloadItemResponse `json:"items"`
	MonthlyDownloadUsedBytes  int64                                      `json:"monthly_download_used_bytes"`
	MonthlyDownloadLimitBytes int64                                      `json:"monthly_download_limit_bytes"`
	UsageMonth                string                                     `json:"usage_month"`
}

// sweepExpiredCloudSyncPendingBlobsForSpace atomically claims up to 50 expired
// pending upload rows for one space into terminal deleting state and drains
// their COS objects via the unified lease-protected drainer.
func sweepExpiredCloudSyncPendingBlobsForSpace(ctx context.Context, store CloudSyncBlobStore, teamID, ownerUserID int, nowUnix, cutoff int64) int {
	claimed, err := claimExpiredCloudSyncPendingBlobsForSpace(ctx, teamID, ownerUserID, cutoff, cloudSyncMaxSweepPendingRows)
	if err != nil || claimed == 0 {
		return 0
	}
	deleted, _ := drainDeletingCloudSyncBlobsForSpace(ctx, store, teamID, ownerUserID, nowUnix, cloudSyncMaxSweepPendingRows)
	return deleted
}

func PresignCloudSyncBlobUpload(ctx context.Context, userID int, req CloudSyncBlobPresignUploadRequest) (*CloudSyncBlobPresignUploadResponse, error) {
	return PresignCloudSyncBlobUploadForSpace(ctx, userID, "", req)
}

func PresignCloudSyncBlobUploadForSpace(ctx context.Context, userID int, teamPublicID string, req CloudSyncBlobPresignUploadRequest) (*CloudSyncBlobPresignUploadResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	uploadStore, uploadBackend := selectCloudSyncUploadStore(ctx, store)
	if uploadStore == nil {
		return nil, newCloudSyncError(http.StatusServiceUnavailable, "sync_disabled", "云同步服务尚未启用")
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}
	if len(req.Items) == 0 || len(req.Items) > cloudSyncMaxBatchBlobs {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", fmt.Sprintf("items 数量须在 1 到 %d 之间", cloudSyncMaxBatchBlobs))
	}

	type normalizedUploadItem struct {
		SHA256    string
		SizeBytes int64
		MimeType  string
	}
	deduped := make([]normalizedUploadItem, 0, len(req.Items))
	indexBySHA := make(map[string]int, len(req.Items))
	allSHAs := make([]string, 0, len(req.Items))
	for _, raw := range req.Items {
		sha := strings.ToLower(strings.TrimSpace(raw.SHA256))
		if !cloudSyncSHA256Regex.MatchString(sha) {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "无效的 sha256 摘要格式")
		}
		if raw.SizeBytes <= 0 {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "size_bytes 必须大于 0")
		}
		if raw.SizeBytes > cfg.MaxBlobBytes {
			return nil, newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_blob_too_large", fmt.Sprintf("单个素材大小超过上限（%d 字节）", cfg.MaxBlobBytes))
		}
		mimeType, mimeErr := normalizeCloudSyncMimeType(raw.MimeType)
		if mimeErr != nil {
			return nil, mimeErr
		}
		if idx, exists := indexBySHA[sha]; exists {
			if deduped[idx].SizeBytes != raw.SizeBytes {
				return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "同一请求中重复 sha256 的 size_bytes 不一致")
			}
			continue
		}
		indexBySHA[sha] = len(deduped)
		deduped = append(deduped, normalizedUploadItem{SHA256: sha, SizeBytes: raw.SizeBytes, MimeType: mimeType})
		allSHAs = append(allSHAs, sha)
	}

	nowTime := cloudSyncNow()
	now := nowTime.Unix()
	cutoff := now - cloudSyncPendingWindowSeconds
	presignTTLSeconds := int64(cloudSyncDefaultPresignTTL.Seconds())
	expiresAt := nowTime.Add(cloudSyncDefaultPresignTTL).Unix()
	expectedPrefix := space.objectPrefix()

	_ = sweepExpiredCloudSyncPendingBlobsForSpace(ctx, store, space.TeamID, space.OwnerUserID, now, cutoff)

	var preReconcileRows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND status IN ? AND sha256 IN ?",
			space.TeamID, space.OwnerUserID,
			[]string{model.CloudSyncBlobStatusPending, model.CloudSyncBlobStatusDeleting},
			allSHAs).
		Find(&preReconcileRows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询待确认素材失败")
	}
	promotedSizes := make([]int64, len(preReconcileRows))
	promotedMask := make([]bool, len(preReconcileRows))
	if err := runBoundedParallel(ctx, len(preReconcileRows), cloudSyncCOSParallelLimit, func(runCtx context.Context, i int) error {
		existing := preReconcileRows[i]
		item := deduped[indexBySHA[existing.SHA256]]
		if !strings.HasPrefix(existing.ObjectKey, expectedPrefix) {
			return newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		if existing.Status == model.CloudSyncBlobStatusDeleting {
			deleted, _ := tryDrainDeletingCloudSyncBlob(runCtx, store, existing, now)
			if !deleted {
				return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "该素材正在后台清理中，请稍后重试")
			}
			return nil
		}
		unexpired := existing.CreatedAt+presignTTLSeconds >= now
		if unexpired && existing.SizeBytes != item.SizeBytes {
			return &CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "sync_blob_size_mismatch",
				Message:    "待上传素材在有效期内不允许变更大小",
				Data: map[string]any{
					"sha256":         item.SHA256,
					"expected_bytes": existing.SizeBytes,
					"actual_bytes":   item.SizeBytes,
				},
			}
		}
		rowStore := cloudSyncStoreForBackend(existing.StorageBackend, store)
		if rowStore == nil {
			return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端待确认素材失败，请稍后重试")
		}
		exists, actualSize, headErr := rowStore.HeadObject(runCtx, existing.ObjectKey)
		if headErr != nil {
			return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端待确认素材失败，请稍后重试")
		}
		if !exists {
			return nil
		}
		if actualSize == item.SizeBytes && actualSize == existing.SizeBytes {
			promotedSizes[i] = actualSize
			promotedMask[i] = true
			return nil
		}
		if delErr := rowStore.DeleteObject(runCtx, existing.ObjectKey); delErr != nil {
			return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "清理异常待确认素材失败，请稍后重试")
		}
		return nil
	}); err != nil {
		var syncErr *CloudSyncError
		if errors.As(err, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端待确认素材失败，请稍后重试")
	}
	promotableSizes := make(map[string]int64, len(preReconcileRows))
	for i, ok := range promotedMask {
		if ok {
			promotableSizes[preReconcileRows[i].SHA256] = promotedSizes[i]
		}
	}

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	var resp *CloudSyncBlobPresignUploadResponse
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}

		var existingRows []model.CloudSyncBlob
		if err := tx.Where("team_id = ? AND user_id = ? AND sha256 IN ?", space.TeamID, space.OwnerUserID, allSHAs).Find(&existingRows).Error; err != nil {
			return err
		}
		existingBySHA := make(map[string]model.CloudSyncBlob, len(existingRows))
		for _, row := range existingRows {
			existingBySHA[row.SHA256] = row
		}

		toPromote := make([]model.CloudSyncBlob, 0, len(promotableSizes))
		toUpload := make([]normalizedUploadItem, 0, len(deduped))
		excludeFromOtherPending := make([]string, 0, len(deduped))
		var promoteBytes int64
		var memberPromoteBytes int64
		var uploadBatchBytes int64

		for _, item := range deduped {
			existing, ok := existingBySHA[item.SHA256]
			if ok && existing.Status == model.CloudSyncBlobStatusReady {
				if existing.SizeBytes != item.SizeBytes {
					return &CloudSyncError{
						HTTPStatus: http.StatusBadRequest,
						Code:       "sync_blob_size_mismatch",
						Message:    "素材大小与已存记录不一致",
						Data: map[string]any{
							"sha256":         item.SHA256,
							"expected_bytes": existing.SizeBytes,
							"actual_bytes":   item.SizeBytes,
						},
					}
				}
				continue
			}
			if ok && existing.Status == model.CloudSyncBlobStatusPending {
				if existing.CreatedAt+presignTTLSeconds >= now && existing.SizeBytes != item.SizeBytes {
					return &CloudSyncError{
						HTTPStatus: http.StatusBadRequest,
						Code:       "sync_blob_size_mismatch",
						Message:    "待上传素材在有效期内不允许变更大小",
						Data: map[string]any{
							"sha256":         item.SHA256,
							"expected_bytes": existing.SizeBytes,
							"actual_bytes":   item.SizeBytes,
						},
					}
				}
				if verifiedSize, canPromote := promotableSizes[item.SHA256]; canPromote && existing.SizeBytes == verifiedSize && existing.SizeBytes == item.SizeBytes {
					toPromote = append(toPromote, existing)
					excludeFromOtherPending = append(excludeFromOtherPending, item.SHA256)
					promoteBytes += existing.SizeBytes
					if existing.UploaderUserID == userID {
						memberPromoteBytes += existing.SizeBytes
					}
					continue
				}
			}
			if ok && existing.Status == model.CloudSyncBlobStatusDeleting {
				return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "该素材正在后台清理中，请稍后重试")
			}
			toUpload = append(toUpload, item)
			excludeFromOtherPending = append(excludeFromOtherPending, item.SHA256)
			uploadBatchBytes += item.SizeBytes
		}

		readyBytes, _, err := sumCloudSyncSpaceReadyBytes(tx, space.TeamID, space.OwnerUserID)
		if err != nil {
			return err
		}
		otherPendingBytes, err := sumCloudSyncSpaceActivePendingBytes(tx, space.TeamID, space.OwnerUserID, cutoff, excludeFromOtherPending)
		if err != nil {
			return err
		}
		if promoteBytes+uploadBatchBytes > 0 && readyBytes+otherPendingBytes+promoteBytes+uploadBatchBytes > space.StorageLimitBytes {
			return newCloudSyncQuotaExceededError(space.StorageLimitBytes, readyBytes, otherPendingBytes, promoteBytes+uploadBatchBytes)
		}

		// Enforce optional per-member storage cap inside team shared pool.
		if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 && memberPromoteBytes+uploadBatchBytes > 0 {
			memberReadyBytes, mErr := sumCloudSyncMemberTeamReadyBytes(tx, space.TeamID, userID)
			if mErr != nil {
				return mErr
			}
			memberOtherPendingBytes, mErr := sumCloudSyncMemberTeamActivePendingBytes(tx, space.TeamID, userID, cutoff, excludeFromOtherPending)
			if mErr != nil {
				return mErr
			}
			if memberReadyBytes+memberOtherPendingBytes+memberPromoteBytes+uploadBatchBytes > space.MemberStorageLimitBytes {
				return newCloudSyncMemberStorageExceededError(space.MemberStorageLimitBytes, memberReadyBytes, memberOtherPendingBytes, memberPromoteBytes+uploadBatchBytes)
			}
		}

		for _, row := range toPromote {
			res := tx.Model(&model.CloudSyncBlob{}).
				Where("id = ? AND team_id = ? AND user_id = ? AND status = ?", row.ID, space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusPending).
				Updates(map[string]any{
					"status":       model.CloudSyncBlobStatusReady,
					"confirmed_at": now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "素材状态已变更，请重试")
			}
			readyBytes += row.SizeBytes
			row.Status = model.CloudSyncBlobStatusReady
			row.ConfirmedAt = now
			existingBySHA[row.SHA256] = row
		}

		signedBySHA := make(map[string]CloudSyncBlobPresignUploadItemResponse, len(toUpload))
		for _, item := range toUpload {
			objectKey, keyErr := space.buildObjectKey(item.SHA256)
			if keyErr != nil {
				return newCloudSyncError(http.StatusBadRequest, "invalid_request", "素材键生成失败")
			}
			uploadURL, headers, signErr := uploadStore.PresignPut(ctx, objectKey, item.MimeType, item.SizeBytes, cloudSyncDefaultPresignTTL)
			if signErr != nil {
				return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "生成云端上传凭证失败，请稍后重试")
			}

			if existing, ok := existingBySHA[item.SHA256]; ok {
				unchangedUnexpired := existing.Status == model.CloudSyncBlobStatusPending &&
					existing.ObjectKey == objectKey &&
					existing.SizeBytes == item.SizeBytes &&
					existing.MimeType == item.MimeType &&
					existing.UploaderUserID == userID &&
					normalizeCloudSyncStorageBackend(existing.StorageBackend) == uploadBackend &&
					existing.CreatedAt == now &&
					existing.ConfirmedAt == 0
				if !unchangedUnexpired {
					res := tx.Model(&model.CloudSyncBlob{}).
						Where("id = ? AND team_id = ? AND user_id = ? AND status = ?", existing.ID, space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusPending).
						Updates(map[string]any{
							"uploader_user_id": userID,
							"object_key":       objectKey,
							"size_bytes":       item.SizeBytes,
							"mime_type":        item.MimeType,
							"storage_backend":  uploadBackend,
							"created_at":       now,
							"confirmed_at":     0,
						})
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected == 0 {
						return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "素材状态已变更，请重试")
					}
				}
			} else {
				row := model.CloudSyncBlob{
					TeamID:         space.TeamID,
					UserID:         space.OwnerUserID,
					UploaderUserID: userID,
					SHA256:         item.SHA256,
					ObjectKey:      objectKey,
					SizeBytes:      item.SizeBytes,
					MimeType:       item.MimeType,
					Status:         model.CloudSyncBlobStatusPending,
					StorageBackend: uploadBackend,
					CreatedAt:      now,
					ConfirmedAt:    0,
				}
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
			}

			signedBySHA[item.SHA256] = CloudSyncBlobPresignUploadItemResponse{
				SHA256:    item.SHA256,
				Exists:    false,
				ObjectKey: objectKey,
				SizeBytes: item.SizeBytes,
				MimeType:  item.MimeType,
				UploadURL: uploadURL,
				Method:    http.MethodPut,
				Headers:   headers,
				ExpiresAt: expiresAt,
			}
		}

		itemsResp := make([]CloudSyncBlobPresignUploadItemResponse, 0, len(deduped))
		for _, item := range deduped {
			if signed, ok := signedBySHA[item.SHA256]; ok {
				itemsResp = append(itemsResp, signed)
				continue
			}
			existing := existingBySHA[item.SHA256]
			itemsResp = append(itemsResp, CloudSyncBlobPresignUploadItemResponse{
				SHA256:    existing.SHA256,
				Exists:    true,
				ObjectKey: existing.ObjectKey,
				SizeBytes: existing.SizeBytes,
				MimeType:  existing.MimeType,
			})
		}

		resp = &CloudSyncBlobPresignUploadResponse{
			Items:        itemsResp,
			QuotaBytes:   space.StorageLimitBytes,
			UsedBytes:    readyBytes,
			PendingBytes: otherPendingBytes + uploadBatchBytes,
		}
		return nil
	})
	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "创建上传凭证失败")
	}
	return resp, nil
}

func ConfirmCloudSyncBlobs(ctx context.Context, userID int, req CloudSyncBlobConfirmRequest) (*CloudSyncBlobConfirmResponse, error) {
	return ConfirmCloudSyncBlobsForSpace(ctx, userID, "", req)
}

func ConfirmCloudSyncBlobsForSpace(ctx context.Context, userID int, teamPublicID string, req CloudSyncBlobConfirmRequest) (*CloudSyncBlobConfirmResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}
	shas, err := normalizeCloudSyncSHA256List(req.SHA256s)
	if err != nil {
		return nil, err
	}

	var rows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND sha256 IN ?", space.TeamID, space.OwnerUserID, shas).
		Find(&rows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询素材记录失败")
	}
	rowBySHA := make(map[string]model.CloudSyncBlob, len(rows))
	for _, row := range rows {
		rowBySHA[row.SHA256] = row
	}
	var missing []string
	for _, sha := range shas {
		if _, ok := rowBySHA[sha]; !ok {
			missing = append(missing, sha)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, &CloudSyncError{
			HTTPStatus:    http.StatusNotFound,
			Code:          "sync_blob_not_found",
			Message:       "部分素材记录不存在，请先申请上传凭证",
			MissingSHA256: missing,
			Data:          map[string]any{"missing_sha256s": missing},
		}
	}

	expectedPrefix := space.objectPrefix()
	pendingToCheck := make([]model.CloudSyncBlob, 0, len(shas))
	for _, sha := range shas {
		row := rowBySHA[sha]
		if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
			return nil, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		if row.Status == model.CloudSyncBlobStatusReady {
			continue
		}
		if row.Status != model.CloudSyncBlobStatusPending {
			return nil, &CloudSyncError{
				HTTPStatus:    http.StatusNotFound,
				Code:          "sync_blob_not_found",
				Message:       "部分素材记录已失效，请重新申请上传凭证",
				MissingSHA256: []string{sha},
				Data:          map[string]any{"missing_sha256s": []string{sha}},
			}
		}
		pendingToCheck = append(pendingToCheck, row)
	}
	checkedSizes := make([]int64, len(pendingToCheck))
	if err := runBoundedParallel(ctx, len(pendingToCheck), cloudSyncCOSParallelLimit, func(runCtx context.Context, i int) error {
		row := pendingToCheck[i]
		rowStore := cloudSyncStoreForBackend(row.StorageBackend, store)
		if rowStore == nil {
			return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端素材失败，请稍后重试")
		}
		exists, actualSize, headErr := rowStore.HeadObject(runCtx, row.ObjectKey)
		if headErr != nil {
			return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端素材失败，请稍后重试")
		}
		if !exists {
			return &CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "sync_blob_not_uploaded",
				Message:    "云端尚未检测到已上传的素材对象",
				Data:       map[string]any{"sha256": row.SHA256},
			}
		}
		if actualSize != row.SizeBytes {
			return &CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "sync_blob_size_mismatch",
				Message:    "云端素材字节数与声明不一致",
				Data: map[string]any{
					"sha256":         row.SHA256,
					"expected_bytes": row.SizeBytes,
					"actual_bytes":   actualSize,
				},
			}
		}
		checkedSizes[i] = actualSize
		return nil
	}); err != nil {
		var syncErr *CloudSyncError
		if errors.As(err, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端素材失败，请稍后重试")
	}
	verifiedSizes := make(map[string]int64, len(pendingToCheck))
	for i, row := range pendingToCheck {
		verifiedSizes[row.SHA256] = checkedSizes[i]
	}

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	now := cloudSyncNow().Unix()
	var resp *CloudSyncBlobConfirmResponse
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}

		var currentRows []model.CloudSyncBlob
		if err := tx.Where("team_id = ? AND user_id = ? AND sha256 IN ?", space.TeamID, space.OwnerUserID, shas).Find(&currentRows).Error; err != nil {
			return err
		}
		currentBySHA := make(map[string]model.CloudSyncBlob, len(currentRows))
		for _, row := range currentRows {
			currentBySHA[row.SHA256] = row
		}

		var toFlip []model.CloudSyncBlob
		var newlyReadyBytes int64
		var newlyReadyMemberBytes int64
		for _, sha := range shas {
			row, ok := currentBySHA[sha]
			if !ok {
				return newCloudSyncError(http.StatusNotFound, "sync_blob_not_found", "素材记录不存在")
			}
			if row.Status == model.CloudSyncBlobStatusReady {
				continue
			}
			if row.Status != model.CloudSyncBlobStatusPending {
				return &CloudSyncError{
					HTTPStatus:    http.StatusNotFound,
					Code:          "sync_blob_not_found",
					Message:       "部分素材记录已失效，请重新申请上传凭证",
					MissingSHA256: []string{sha},
					Data:          map[string]any{"missing_sha256s": []string{sha}},
				}
			}
			verifiedSize, hasVerified := verifiedSizes[sha]
			if !hasVerified || verifiedSize != row.SizeBytes {
				return &CloudSyncError{
					HTTPStatus: http.StatusBadRequest,
					Code:       "sync_blob_size_mismatch",
					Message:    "素材声明大小已变化，请重新确认",
					Data: map[string]any{
						"sha256":         sha,
						"expected_bytes": row.SizeBytes,
						"actual_bytes":   verifiedSize,
					},
				}
			}
			toFlip = append(toFlip, row)
			newlyReadyBytes += row.SizeBytes
			if row.UploaderUserID == userID {
				newlyReadyMemberBytes += row.SizeBytes
			}
		}

		readyBytes, _, err := sumCloudSyncSpaceReadyBytes(tx, space.TeamID, space.OwnerUserID)
		if err != nil {
			return err
		}
		if newlyReadyBytes > 0 && readyBytes+newlyReadyBytes > space.StorageLimitBytes {
			return newCloudSyncQuotaExceededError(space.StorageLimitBytes, readyBytes, 0, newlyReadyBytes)
		}
		if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 && newlyReadyMemberBytes > 0 {
			memberReadyBytes, mErr := sumCloudSyncMemberTeamReadyBytes(tx, space.TeamID, userID)
			if mErr != nil {
				return mErr
			}
			if memberReadyBytes+newlyReadyMemberBytes > space.MemberStorageLimitBytes {
				return newCloudSyncMemberStorageExceededError(space.MemberStorageLimitBytes, memberReadyBytes, 0, newlyReadyMemberBytes)
			}
		}

		for _, row := range toFlip {
			res := tx.Model(&model.CloudSyncBlob{}).
				Where("id = ? AND team_id = ? AND user_id = ? AND status = ?", row.ID, space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusPending).
				Updates(map[string]any{
					"status":       model.CloudSyncBlobStatusReady,
					"confirmed_at": now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return &CloudSyncError{
					HTTPStatus:    http.StatusNotFound,
					Code:          "sync_blob_not_found",
					Message:       "部分素材记录已失效，请重新申请上传凭证",
					MissingSHA256: []string{row.SHA256},
					Data:          map[string]any{"missing_sha256s": []string{row.SHA256}},
				}
			}
		}

		resp = &CloudSyncBlobConfirmResponse{
			Confirmed:  shas,
			UsedBytes:  readyBytes + newlyReadyBytes,
			QuotaBytes: space.StorageLimitBytes,
		}
		return nil
	})
	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "确认素材上传失败")
	}
	return resp, nil
}

const cloudSyncPreviewImageProcess = "imageMogr2/thumbnail/1280x>/format/webp/quality/82"
const cloudSyncVideoPosterProcess = "ci-process=snapshot&format=jpg&time=0.1&width=720"

func isCloudSyncPreviewRasterMimeType(raw string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(raw))
	if parsed, _, err := mime.ParseMediaType(mediaType); err == nil && parsed != "" {
		mediaType = strings.ToLower(strings.TrimSpace(parsed))
	}
	switch mediaType {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp":
		return true
	default:
		return false
	}
}

func PresignCloudSyncBlobDownload(ctx context.Context, userID int, req CloudSyncBlobPresignDownloadRequest) (*CloudSyncBlobPresignDownloadResponse, error) {
	return PresignCloudSyncBlobDownloadForSpace(ctx, userID, "", req)
}

func PresignCloudSyncBlobDownloadForSpace(ctx context.Context, userID int, teamPublicID string, req CloudSyncBlobPresignDownloadRequest) (*CloudSyncBlobPresignDownloadResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "", "attachment", "inline", "preview", "poster":
	default:
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "mode 仅支持 attachment、inline、preview 或 poster")
	}
	globalCOS := GetGlobalCloudSyncCOSStore()
	if mode == "preview" && (store == nil || !store.CIEnabled()) && (globalCOS == nil || !globalCOS.CIEnabled()) && GetGlobalCloudSyncR2Store() == nil {
		return nil, newCloudSyncError(http.StatusBadRequest, "preview_not_supported", "当前存储未开启图片预览缩放服务，请使用 inline 或 attachment 模式")
	}
	if mode == "poster" && (store == nil || !store.CIEnabled()) && (globalCOS == nil || !globalCOS.CIEnabled()) {
		return nil, newCloudSyncError(http.StatusBadRequest, "poster_not_supported", "当前存储未开启视频封面截帧服务")
	}
	shas, err := normalizeCloudSyncSHA256List(req.SHA256s)
	if err != nil {
		return nil, err
	}

	var rows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND status = ? AND sha256 IN ?", space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusReady, shas).
		Find(&rows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询素材记录失败")
	}
	rowBySHA := make(map[string]model.CloudSyncBlob, len(rows))
	for _, row := range rows {
		rowBySHA[row.SHA256] = row
	}

	expectedPrefix := space.objectPrefix()
	nowTime := cloudSyncNow()
	expiresInSeconds := int(cloudSyncDefaultPresignTTL.Seconds())
	expiresAt := nowTime.Add(cloudSyncDefaultPresignTTL).Unix()
	urls := make(map[string]string, len(rows))
	missing := make([]string, 0)
	items := make([]CloudSyncBlobPresignDownloadItemResponse, 0, len(rows))
	var batchBytes int64
	countQuota := mode != "preview" && mode != "poster"

	readyRows := make([]model.CloudSyncBlob, 0, len(shas))
	for _, sha := range shas {
		row, ok := rowBySHA[sha]
		if !ok {
			missing = append(missing, sha)
			continue
		}
		if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
			return nil, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		if mode == "preview" && !isCloudSyncPreviewRasterMimeType(row.MimeType) {
			return nil, newCloudSyncError(http.StatusBadRequest, "preview_not_supported", "仅支持常见光栅图片使用 preview 预览模式")
		}
		if mode == "poster" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(row.MimeType)), "video/") {
			return nil, newCloudSyncError(http.StatusBadRequest, "poster_not_supported", "仅支持视频素材使用 poster 封面模式")
		}
		readyRows = append(readyRows, row)
	}

	for _, row := range readyRows {
		rowStore := cloudSyncStoreForBackend(row.StorageBackend, store)
		if rowStore == nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "生成云端下载凭证失败，请稍后重试")
		}
		if mode == "preview" && !rowStore.CIEnabled() {
			return nil, newCloudSyncError(http.StatusBadRequest, "preview_not_supported", "当前存储未开启图片预览缩放服务，请使用 inline 或 attachment 模式")
		}
		if mode == "poster" && !rowStore.CIEnabled() {
			return nil, newCloudSyncError(http.StatusBadRequest, "poster_not_supported", "当前存储未开启视频封面截帧服务")
		}
		opts := CloudSyncPresignGetOptions{
			Disposition: "attachment",
		}
		if mode == "inline" {
			opts.Disposition = "inline"
		} else if mode == "preview" {
			opts.Disposition = "inline"
			opts.ImageProcess = cloudSyncPreviewImageProcess
		} else if mode == "poster" {
			opts.Disposition = "inline"
			opts.VideoPoster = true
		}
		downloadURL, signErr := rowStore.PresignGetWithOptions(ctx, row.ObjectKey, cloudSyncDefaultPresignTTL, opts)
		if signErr != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "生成云端下载凭证失败，请稍后重试")
		}
		urls[row.SHA256] = downloadURL
		items = append(items, CloudSyncBlobPresignDownloadItemResponse{
			SHA256:      row.SHA256,
			SizeBytes:   row.SizeBytes,
			MimeType:    row.MimeType,
			DownloadURL: downloadURL,
			ExpiresAt:   expiresAt,
		})
		if countQuota {
			batchBytes += row.SizeBytes
		}
	}

	var dlUsedAfter int64
	if countQuota && batchBytes > 0 {
		dlUsedAfter, err = reserveCloudSyncDownloadBytesTx(ctx, space, batchBytes, int64(len(items)), nowTime.Unix())
		if err != nil {
			var syncErr *CloudSyncError
			if errors.As(err, &syncErr) {
				return nil, syncErr
			}
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "记录云端下载流量失败")
		}
	} else {
		dlUsedAfter, _, _ = getCloudSyncMonthlyDownloadUsage(model.DB.WithContext(ctx), space.ScopeType, space.ScopeID, space.UsageMonth)
	}

	sort.Strings(missing)
	return &CloudSyncBlobPresignDownloadResponse{
		URLs:                      urls,
		Missing:                   missing,
		ExpiresInSeconds:          expiresInSeconds,
		Items:                     items,
		MonthlyDownloadUsedBytes:  dlUsedAfter,
		MonthlyDownloadLimitBytes: space.MonthlyDownloadLimitBytes,
		UsageMonth:                space.UsageMonth,
	}, nil
}
