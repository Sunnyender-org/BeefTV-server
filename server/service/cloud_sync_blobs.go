package service

import (
	"context"
	"errors"
	"fmt"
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
}

type CloudSyncBlobPresignDownloadItemResponse struct {
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	MimeType    string `json:"mime_type"`
	DownloadURL string `json:"download_url"`
	ExpiresAt   int64  `json:"expires_at"`
}

type CloudSyncBlobPresignDownloadResponse struct {
	URLs             map[string]string                          `json:"urls"`
	Missing          []string                                   `json:"missing"`
	ExpiresInSeconds int                                        `json:"expires_in_seconds"`
	Items            []CloudSyncBlobPresignDownloadItemResponse `json:"items"`
}

// sweepExpiredCloudSyncPendingBlobs removes up to 50 expired pending upload
// rows and their orphaned COS objects (best-effort) outside any DB transaction
// so abandoned uploads cannot silently leak storage past the user's quota.
func sweepExpiredCloudSyncPendingBlobs(ctx context.Context, store CloudSyncBlobStore, userID int, cutoff int64) {
	expectedPrefix := fmt.Sprintf("sync/blobs/v1/u%d/", userID)
	var expired []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("user_id = ? AND status = ? AND created_at < ?", userID, model.CloudSyncBlobStatusPending, cutoff).
		Order("created_at ASC").
		Limit(cloudSyncMaxSweepPendingRows).
		Find(&expired).Error; err != nil || len(expired) == 0 {
		return
	}
	for _, row := range expired {
		if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
			continue
		}
		if err := store.DeleteObject(ctx, row.ObjectKey); err != nil {
			continue
		}
		_ = model.DB.WithContext(ctx).
			Where("id = ? AND user_id = ? AND status = ? AND created_at < ?", row.ID, userID, model.CloudSyncBlobStatusPending, cutoff).
			Delete(&model.CloudSyncBlob{}).Error
	}
}

func PresignCloudSyncBlobUpload(ctx context.Context, userID int, req CloudSyncBlobPresignUploadRequest) (*CloudSyncBlobPresignUploadResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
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
	expectedPrefix := fmt.Sprintf("sync/blobs/v1/u%d/", userID)

	// Step 1 (outside DB tx): sweep expired pending blobs & reconcile any
	// existing pending rows for the requested SHAs against COS so that:
	// - abandoned uploads are cleaned from COS + DB
	// - crash-before-confirm objects with exact matching size auto-promote
	//   instead of deadlocking under x-cos-forbid-overwrite
	// - mismatched/stale COS objects are deleted before re-signing.
	sweepExpiredCloudSyncPendingBlobs(ctx, store, userID, cutoff)

	var prePendingRows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("user_id = ? AND status = ? AND sha256 IN ?", userID, model.CloudSyncBlobStatusPending, allSHAs).
		Find(&prePendingRows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询待确认素材失败")
	}
	promotableSizes := make(map[string]int64, len(prePendingRows))
	for _, existing := range prePendingRows {
		item := deduped[indexBySHA[existing.SHA256]]
		unexpired := existing.CreatedAt+presignTTLSeconds >= now
		if unexpired && existing.SizeBytes != item.SizeBytes {
			return nil, &CloudSyncError{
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
		if !strings.HasPrefix(existing.ObjectKey, expectedPrefix) {
			return nil, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		exists, actualSize, headErr := store.HeadObject(ctx, existing.ObjectKey)
		if headErr != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端待确认素材失败，请稍后重试")
		}
		if !exists {
			continue
		}
		if actualSize == item.SizeBytes && actualSize == existing.SizeBytes {
			promotableSizes[existing.SHA256] = actualSize
			continue
		}
		if delErr := store.DeleteObject(ctx, existing.ObjectKey); delErr != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "清理异常待确认素材失败，请稍后重试")
		}
	}

	unlock := acquireCloudSyncSQLiteUserLock(userID)
	defer unlock()

	var resp *CloudSyncBlobPresignUploadResponse
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncUserQuota(tx, userID); err != nil {
			return err
		}

		var existingRows []model.CloudSyncBlob
		if err := tx.Where("user_id = ? AND sha256 IN ?", userID, allSHAs).Find(&existingRows).Error; err != nil {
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
					continue
				}
			}
			toUpload = append(toUpload, item)
			excludeFromOtherPending = append(excludeFromOtherPending, item.SHA256)
			uploadBatchBytes += item.SizeBytes
		}

		readyBytes, _, err := sumCloudSyncReadyBytes(tx, userID)
		if err != nil {
			return err
		}
		otherPendingBytes, err := sumCloudSyncActivePendingBytes(tx, userID, cutoff, excludeFromOtherPending)
		if err != nil {
			return err
		}
		if promoteBytes+uploadBatchBytes > 0 && readyBytes+otherPendingBytes+promoteBytes+uploadBatchBytes > cfg.DefaultQuotaBytes {
			return newCloudSyncQuotaExceededError(cfg.DefaultQuotaBytes, readyBytes, otherPendingBytes, promoteBytes+uploadBatchBytes)
		}

		for _, row := range toPromote {
			res := tx.Model(&model.CloudSyncBlob{}).
				Where("id = ? AND user_id = ? AND status = ?", row.ID, userID, model.CloudSyncBlobStatusPending).
				Updates(map[string]any{
					"status":       model.CloudSyncBlobStatusReady,
					"confirmed_at": now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 {
				readyBytes += row.SizeBytes
			}
			row.Status = model.CloudSyncBlobStatusReady
			row.ConfirmedAt = now
			existingBySHA[row.SHA256] = row
		}

		signedBySHA := make(map[string]CloudSyncBlobPresignUploadItemResponse, len(toUpload))
		for _, item := range toUpload {
			objectKey, keyErr := BuildCloudSyncBlobObjectKey(userID, item.SHA256)
			if keyErr != nil {
				return newCloudSyncError(http.StatusBadRequest, "invalid_request", "素材键生成失败")
			}
			uploadURL, headers, signErr := store.PresignPut(ctx, objectKey, item.MimeType, item.SizeBytes, cloudSyncDefaultPresignTTL)
			if signErr != nil {
				return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "生成云端上传凭证失败，请稍后重试")
			}

			if existing, ok := existingBySHA[item.SHA256]; ok {
				res := tx.Model(&model.CloudSyncBlob{}).
					Where("id = ? AND user_id = ? AND status = ?", existing.ID, userID, model.CloudSyncBlobStatusPending).
					Updates(map[string]any{
						"object_key": objectKey,
						"size_bytes": item.SizeBytes,
						"mime_type":  item.MimeType,
						"created_at": now,
					})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					var latest model.CloudSyncBlob
					if err := tx.Where("user_id = ? AND sha256 = ?", userID, item.SHA256).First(&latest).Error; err != nil {
						return err
					}
					if latest.Status == model.CloudSyncBlobStatusReady {
						if latest.SizeBytes != item.SizeBytes {
							return newCloudSyncError(http.StatusBadRequest, "sync_blob_size_mismatch", "素材大小与已存记录不一致")
						}
						existingBySHA[item.SHA256] = latest
						uploadBatchBytes -= item.SizeBytes
						continue
					}
				}
			} else {
				row := model.CloudSyncBlob{
					UserID:      userID,
					SHA256:      item.SHA256,
					ObjectKey:   objectKey,
					SizeBytes:   item.SizeBytes,
					MimeType:    item.MimeType,
					Status:      model.CloudSyncBlobStatusPending,
					CreatedAt:   now,
					ConfirmedAt: 0,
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
			QuotaBytes:   cfg.DefaultQuotaBytes,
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
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	shas, err := normalizeCloudSyncSHA256List(req.SHA256s)
	if err != nil {
		return nil, err
	}

	var rows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).Where("user_id = ? AND sha256 IN ?", userID, shas).Find(&rows).Error; err != nil {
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

	// Verify all pending objects on COS outside any DB transaction.
	expectedPrefix := fmt.Sprintf("sync/blobs/v1/u%d/", userID)
	verifiedSizes := make(map[string]int64, len(shas))
	for _, sha := range shas {
		row := rowBySHA[sha]
		if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
			return nil, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		if row.Status == model.CloudSyncBlobStatusReady {
			continue
		}
		exists, actualSize, headErr := store.HeadObject(ctx, row.ObjectKey)
		if headErr != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验云端素材失败，请稍后重试")
		}
		if !exists {
			return nil, &CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "sync_blob_not_uploaded",
				Message:    "云端尚未检测到已上传的素材对象",
				Data:       map[string]any{"sha256": sha},
			}
		}
		if actualSize != row.SizeBytes {
			return nil, &CloudSyncError{
				HTTPStatus: http.StatusBadRequest,
				Code:       "sync_blob_size_mismatch",
				Message:    "云端素材字节数与声明不一致",
				Data: map[string]any{
					"sha256":         sha,
					"expected_bytes": row.SizeBytes,
					"actual_bytes":   actualSize,
				},
			}
		}
		verifiedSizes[sha] = actualSize
	}

	unlock := acquireCloudSyncSQLiteUserLock(userID)
	defer unlock()

	now := cloudSyncNow().Unix()
	var resp *CloudSyncBlobConfirmResponse
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncUserQuota(tx, userID); err != nil {
			return err
		}

		var currentRows []model.CloudSyncBlob
		if err := tx.Where("user_id = ? AND sha256 IN ?", userID, shas).Find(&currentRows).Error; err != nil {
			return err
		}
		currentBySHA := make(map[string]model.CloudSyncBlob, len(currentRows))
		for _, row := range currentRows {
			currentBySHA[row.SHA256] = row
		}

		var toFlip []model.CloudSyncBlob
		var newlyReadyBytes int64
		for _, sha := range shas {
			row, ok := currentBySHA[sha]
			if !ok {
				return newCloudSyncError(http.StatusNotFound, "sync_blob_not_found", "素材记录不存在")
			}
			if row.Status == model.CloudSyncBlobStatusReady {
				continue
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
		}

		readyBytes, _, err := sumCloudSyncReadyBytes(tx, userID)
		if err != nil {
			return err
		}
		if newlyReadyBytes > 0 && readyBytes+newlyReadyBytes > cfg.DefaultQuotaBytes {
			return newCloudSyncQuotaExceededError(cfg.DefaultQuotaBytes, readyBytes, 0, newlyReadyBytes)
		}

		for _, row := range toFlip {
			if err := tx.Model(&model.CloudSyncBlob{}).
				Where("id = ? AND user_id = ? AND status = ?", row.ID, userID, model.CloudSyncBlobStatusPending).
				Updates(map[string]any{
					"status":       model.CloudSyncBlobStatusReady,
					"confirmed_at": now,
				}).Error; err != nil {
				return err
			}
		}

		resp = &CloudSyncBlobConfirmResponse{
			Confirmed:  shas,
			UsedBytes:  readyBytes + newlyReadyBytes,
			QuotaBytes: cfg.DefaultQuotaBytes,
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

func PresignCloudSyncBlobDownload(ctx context.Context, userID int, req CloudSyncBlobPresignDownloadRequest) (*CloudSyncBlobPresignDownloadResponse, error) {
	store, _, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	shas, err := normalizeCloudSyncSHA256List(req.SHA256s)
	if err != nil {
		return nil, err
	}

	var rows []model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("user_id = ? AND status = ? AND sha256 IN ?", userID, model.CloudSyncBlobStatusReady, shas).
		Find(&rows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询素材记录失败")
	}
	rowBySHA := make(map[string]model.CloudSyncBlob, len(rows))
	for _, row := range rows {
		rowBySHA[row.SHA256] = row
	}

	expectedPrefix := fmt.Sprintf("sync/blobs/v1/u%d/", userID)
	expiresInSeconds := int(cloudSyncDefaultPresignTTL.Seconds())
	expiresAt := cloudSyncNow().Add(cloudSyncDefaultPresignTTL).Unix()
	urls := make(map[string]string, len(rows))
	missing := make([]string, 0)
	items := make([]CloudSyncBlobPresignDownloadItemResponse, 0, len(rows))

	for _, sha := range shas {
		row, ok := rowBySHA[sha]
		if !ok {
			missing = append(missing, sha)
			continue
		}
		if !strings.HasPrefix(row.ObjectKey, expectedPrefix) {
			return nil, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
		}
		downloadURL, signErr := store.PresignGet(ctx, row.ObjectKey, cloudSyncDefaultPresignTTL)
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
	}
	sort.Strings(missing)
	return &CloudSyncBlobPresignDownloadResponse{
		URLs:             urls,
		Missing:          missing,
		ExpiresInSeconds: expiresInSeconds,
		Items:            items,
	}, nil
}
