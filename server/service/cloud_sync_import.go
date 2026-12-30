package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"
)

const (
	CloudSyncImportSourceMPSOutput = "mps_output"
	CloudSyncImportSourceRemoteURL = "remote_url"
)

type CloudSyncBlobImportRequest struct {
	SourceType string `json:"source_type"`
	JobID      string `json:"job_id,omitempty"`
	ObjectKey  string `json:"object_key,omitempty"`
	SourceURL  string `json:"source_url,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	FileName   string `json:"file_name,omitempty"`
}

type CloudSyncBlobImportResponse struct {
	SHA256     string `json:"sha256"`
	ObjectKey  string `json:"object_key"`
	SizeBytes  int64  `json:"size_bytes"`
	MimeType   string `json:"mime_type"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Reused     bool   `json:"reused"`
}

func resolveCloudSyncValidatorEndpoint() string {
	if endpoint := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL")); endpoint != "" {
		return endpoint
	}
	if d := getImageDelivery(); d != nil {
		if domestic := strings.TrimSpace(d.domesticTransferURL); domestic != "" {
			return domestic
		}
	}
	return ""
}

func resolveCloudSyncValidatorEndpointForBackend(backend string) string {
	if normalizeCloudSyncStorageBackend(backend) == model.CloudSyncStorageBackendCOSGlobal {
		// Fail closed: never route overseas COS media through Guangzhou's 5Mbps validator.
		return strings.TrimSpace(os.Getenv("SYNC_GLOBAL_REFERENCE_VALIDATOR_URL"))
	}
	return resolveCloudSyncValidatorEndpoint()
}

func isDirectCOSBucketPresignedURL(rawURL, bucket, region string) bool {
	if bucket == "" || region == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Port() != "" && u.Port() != "443" {
		return false
	}
	expectedHost := strings.ToLower(bucket + ".cos." + region + ".myqcloud.com")
	if !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), expectedHost) {
		return false
	}
	q := u.Query()
	return q.Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && q.Get("X-Amz-Signature") != ""
}

func resolveTrustedRemoteImportURL(ctx context.Context, syncStore CloudSyncBlobStore, storageBackend, rawURL string) (string, bool, error) {
	clean := strings.TrimSpace(rawURL)
	if clean == "" {
		return "", false, newCloudSyncError(http.StatusBadRequest, "invalid_request", "source_url 不能为空")
	}
	isGlobal := normalizeCloudSyncStorageBackend(storageBackend) == model.CloudSyncStorageBackendCOSGlobal
	if isGlobal {
		if cosSync, ok := syncStore.(*COSCloudSyncStore); ok && cosSync != nil {
			if isDirectCOSBucketPresignedURL(clean, cosSync.Bucket(), cosSync.Region()) || isRegionalCOSHostURL(clean, cosSync.Region()) {
				return clean, true, nil
			}
		}
	}
	// Tier 1a: signed image/object CDN Type D URL -> internal COS SigV4 GET.
	if cosObjectStore != nil && cosObjectStore.cdn != nil {
		if key, ok := cosObjectStore.cdn.Verify(clean); ok && isCOSObjectKey(key) {
			signed, err := cosObjectStore.presignGetObjectURL(ctx, key, 10*time.Minute, "")
			if err != nil {
				return "", false, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名内部对象读取地址失败")
			}
			return signed, true, nil
		}
	}
	// Tier 1b: signed video/audio CDN Type D URL -> internal COS SigV4 GET.
	if cosVideoStore != nil && cosVideoStore.cdn != nil {
		if key, ok := cosVideoStore.cdn.Verify(clean); ok {
			if _, _, keyErr := ParseObjectKey(key); keyErr == nil && cosVideoStore.presigner != nil {
				out, err := cosVideoStore.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
					Bucket: aws.String(cosVideoStore.bucket),
					Key:    aws.String(key),
				}, func(o *s3.PresignOptions) { o.Expires = 10 * time.Minute })
				if err != nil || out == nil || strings.TrimSpace(out.URL) == "" {
					return "", false, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名内部视频读取地址失败")
				}
				return out.URL, true, nil
			}
		}
	}
	// Tier 1c: beeftv.cn /v1/images/proxy?t=<v2token> -> verify token & sign internal COS GET.
	if u, err := url.Parse(clean); err == nil && strings.EqualFold(u.Scheme, "https") && u.User == nil && u.Path == "/v1/images/proxy" && isOwnMediaHost(strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")) {
		tok := strings.TrimSpace(u.Query().Get("t"))
		delivery := getImageDelivery()
		if tok != "" && delivery != nil && delivery.keyring != nil && cosObjectStore != nil && LooksLikeV2ImageProxyToken(tok) {
			claims, decErr := DecodeProxyV2Token(delivery.keyring, tok)
			if decErr == nil && time.Now().Before(claims.Expiry) && claims.COS {
				if key, keyErr := BuildCOSObjectKey(claims.Kind, claims.ObjectID); keyErr == nil {
					signed, signErr := cosObjectStore.presignGetObjectURL(ctx, key, 10*time.Minute, "")
					if signErr != nil {
						return "", false, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名内部图片读取地址失败")
					}
					return signed, true, nil
				}
			}
		}
		return "", false, nil
	}
	// Tier 1d: already a direct presigned COS GET URL for our Guangzhou buckets.
	if cosObjectStore != nil && isDirectCOSBucketPresignedURL(clean, cosObjectStore.bucket, cosObjectStore.Region()) {
		return clean, true, nil
	}
	if cosVideoStore != nil {
		videoRegion := strings.TrimSpace(os.Getenv("COS_VIDEO_REGION"))
		if videoRegion == "" && cosObjectStore != nil {
			videoRegion = cosObjectStore.Region()
		}
		if isDirectCOSBucketPresignedURL(clean, cosVideoStore.bucket, videoRegion) {
			return clean, true, nil
		}
	}
	// Tier 1e: signed cloud-sync CDN Type D URL -> internal COS SigV4 GET.
	if cosSync, ok := syncStore.(*COSCloudSyncStore); ok && cosSync != nil && cosSync.cdn != nil {
		if key, verified := cosSync.cdn.Verify(clean); verified && IsValidCloudSyncObjectKey(key) {
			signed, err := cosSync.PresignGetWithOptions(ctx, key, 10*time.Minute, CloudSyncPresignGetOptions{Disposition: "inline"})
			if err != nil {
				return "", false, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名内部云同步对象读取地址失败")
			}
			// Ensure we returned a direct COS presigned URL (not the CDN URL again).
			if isRegionalCOSHostURL(signed, cosSync.Region()) {
				return signed, true, nil
			}
			if cosSync.presigner != nil && cosSync.bucket != "" {
				out, pErr := cosSync.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
					Bucket: aws.String(cosSync.bucket),
					Key:    aws.String(key),
				}, func(o *s3.PresignOptions) { o.Expires = 10 * time.Minute })
				if pErr == nil && out != nil && strings.TrimSpace(out.URL) != "" {
					return out.URL, true, nil
				}
			}
			return "", false, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名内部云同步对象读取地址失败")
		}
	}
	// Tier 2: guaranteed Guangzhou COS region presigned HTTPS URLs only (internal 169.254.0.47).
	// Arbitrary .cn hostnames are intentionally excluded so DNS pointing overseas
	// cannot silently pull external bytes across the Guangzhou 5Mbps public pipe.
	// Global COS spaces only admit official delivery buckets via Tier 1a-1d and same-region COS above.
	if !isGlobal && isGuangzhouCOSHostURL(clean) {
		return clean, true, nil
	}
	// Tier 3: unmanaged / overseas URL — explicitly decline server-side Guangzhou fetch.
	return "", false, nil
}

func mapValidatorImportError(err error) error {
	var control *videoTransferError
	if errors.As(err, &control) {
		switch control.Code {
		case "source_too_large":
			return newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_blob_too_large", "素材大小超过允许上限")
		case "source_invalid", "source_mime_invalid", "source_redirect_invalid", "source_size_mismatch", "source_length_required":
			return newCloudSyncError(http.StatusUnprocessableEntity, "sync_import_source_invalid", "素材来源校验失败，请确认文件格式与大小")
		}
	}
	return newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "云端导入素材失败，请稍后重试")
}

type importQuotaPreflight struct {
	availableBytes int64
	quotaErr       func(requiredBytes int64) error
}

func computeImportQuotaPreflight(ctx context.Context, space cloudSyncSpaceContext, userID int) (importQuotaPreflight, error) {
	if space.StorageLimitBytes <= 0 {
		return importQuotaPreflight{
			availableBytes: 0,
			quotaErr: func(requiredBytes int64) error {
				return newCloudSyncQuotaExceededError(0, 0, 0, requiredBytes)
			},
		}, nil
	}
	db := model.DB.WithContext(ctx)
	cutoff := cloudSyncNow().Unix() - cloudSyncPendingWindowSeconds
	readyBytes, _, err := sumCloudSyncSpaceReadyBytes(db, space.TeamID, space.OwnerUserID)
	if err != nil {
		return importQuotaPreflight{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询空间用量失败")
	}
	pendingBytes, err := sumCloudSyncSpaceActivePendingBytes(db, space.TeamID, space.OwnerUserID, cutoff, nil)
	if err != nil {
		return importQuotaPreflight{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询空间用量失败")
	}
	spaceRemaining := space.StorageLimitBytes - readyBytes - pendingBytes
	if spaceRemaining < 0 {
		spaceRemaining = 0
	}
	pf := importQuotaPreflight{
		availableBytes: spaceRemaining,
		quotaErr: func(requiredBytes int64) error {
			return newCloudSyncQuotaExceededError(space.StorageLimitBytes, readyBytes, pendingBytes, requiredBytes)
		},
	}
	if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 {
		memberReadyBytes, mErr := sumCloudSyncMemberTeamReadyBytes(db, space.TeamID, userID)
		if mErr != nil {
			return importQuotaPreflight{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询成员空间用量失败")
		}
		memberPendingBytes, mErr := sumCloudSyncMemberTeamActivePendingBytes(db, space.TeamID, userID, cutoff, nil)
		if mErr != nil {
			return importQuotaPreflight{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询成员空间用量失败")
		}
		memberRemaining := space.MemberStorageLimitBytes - memberReadyBytes - memberPendingBytes
		if memberRemaining < 0 {
			memberRemaining = 0
		}
		if memberRemaining < pf.availableBytes {
			pf.availableBytes = memberRemaining
			pf.quotaErr = func(requiredBytes int64) error {
				return newCloudSyncMemberStorageExceededError(space.MemberStorageLimitBytes, memberReadyBytes, memberPendingBytes, requiredBytes)
			}
		}
	}
	return pf, nil
}

func hasMatchingCloudSyncBlobForImport(ctx context.Context, space cloudSyncSpaceContext, sizeBytes int64) (bool, error) {
	cutoff := cloudSyncNow().Unix() - cloudSyncPendingWindowSeconds
	var count int64
	err := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
		Where("team_id = ? AND user_id = ? AND size_bytes = ? AND (status = ? OR (status = ? AND created_at >= ?))",
			space.TeamID, space.OwnerUserID, sizeBytes,
			model.CloudSyncBlobStatusReady, model.CloudSyncBlobStatusPending, cutoff).
		Count(&count).Error
	if err != nil {
		return false, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询空间记录失败")
	}
	return count > 0, nil
}

func maxExistingCloudSyncBlobSizeForImport(ctx context.Context, space cloudSyncSpaceContext) (int64, error) {
	cutoff := cloudSyncNow().Unix() - cloudSyncPendingWindowSeconds
	var maxSize int64
	err := model.DB.WithContext(ctx).Model(&model.CloudSyncBlob{}).
		Select("COALESCE(MAX(size_bytes), 0)").
		Where("team_id = ? AND user_id = ? AND (status = ? OR (status = ? AND created_at >= ?))",
			space.TeamID, space.OwnerUserID,
			model.CloudSyncBlobStatusReady, model.CloudSyncBlobStatusPending, cutoff).
		Scan(&maxSize).Error
	if err != nil {
		return 0, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询空间记录失败")
	}
	return maxSize, nil
}

// ImportCloudSyncBlobForSpace imports an owned MPS output or trusted Guangzhou
// COS/CDN artifact into the caller's content-addressed cloud-sync COS space via
// Guangzhou internal COS + reference-validator (zero bytes through Bandwagonhost
// or the Go API main process).
//
// Durability & concurrency protocol:
//  1. Pre-flight quota check before moving bytes.
//  2. Inspect (mps_output) or stream-stage into sync/import-tmp/v1/... (remote_url).
//  3. Reserve a durable CloudSyncBlob `pending` row under the space quota lock BEFORE CopyObject.
//  4. Execute same-bucket CopyObjectIfAbsent outside DB locks.
//  5. Promote `pending` -> `ready` under the space lock (never deleting a shared dstKey
//     that another concurrent import may already have committed).
//
// Note: Operators should also configure a 1-day COS lifecycle expiration rule on
// prefix `sync/import-tmp/v1/` to reap crashed/timed-out staging objects.
func ImportCloudSyncBlobForSpace(ctx context.Context, userID int, teamPublicID string, req CloudSyncBlobImportRequest) (*CloudSyncBlobImportResponse, error) {
	store, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	targetStore, targetBackend := selectCloudSyncUploadStore(ctx, store)
	if targetStore == nil || targetBackend == model.CloudSyncStorageBackendR2 {
		return nil, newCloudSyncError(http.StatusNotImplemented, "sync_import_unavailable", "服务端直导入服务暂未启用")
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}
	importStore, ok := targetStore.(cloudSyncBlobImportStore)
	validatorEndpoint := resolveCloudSyncValidatorEndpointForBackend(targetBackend)
	delivery := getImageDelivery()
	if !ok || validatorEndpoint == "" || delivery == nil || delivery.keyring == nil {
		return nil, newCloudSyncError(http.StatusNotImplemented, "sync_import_unavailable", "服务端直导入服务暂未启用")
	}

	sourceType := strings.ToLower(strings.TrimSpace(req.SourceType))
	var (
		copySrcKey string
		receipt    cloudSyncValidatorReceipt
		cleanupTmp func()
	)
	defer func() {
		if cleanupTmp != nil {
			cleanupTmp()
		}
	}()

	switch sourceType {
	case CloudSyncImportSourceMPSOutput:
		jobID := strings.TrimSpace(req.JobID)
		objKey := strings.TrimPrefix(strings.TrimSpace(req.ObjectKey), "/")
		if jobID == "" || !isValidBeefTVMediaOutputKey(objKey) {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "job_id 或 object_key 参数无效")
		}
		var job model.BeefTVMediaJob
		if err := model.DB.WithContext(ctx).
			Where("public_id = ? AND scope_type = ? AND scope_id = ?", jobID, mediaScopeType(space), mediaScopeID(space)).
			First(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务不存在")
			}
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询媒体任务失败")
		}
		if job.Status != model.BeefTVMediaStatusSucceeded {
			return nil, newCloudSyncError(http.StatusConflict, "media_job_not_ready", "媒体任务尚未完成")
		}
		var jobMeta beefTVMediaJobMeta
		if strings.TrimSpace(job.InputSummaryJSON) != "" {
			_ = json.Unmarshal([]byte(job.InputSummaryJSON), &jobMeta)
		}
		if jobMeta.effectiveStorageBackend() != targetBackend {
			return nil, newCloudSyncError(http.StatusConflict, "sync_region_mismatch", "媒体任务输出与当前存储地域不一致")
		}
		expectedPrefix := fmt.Sprintf("sync/mps-out/v1/%s/%s/", mediaScopeFolder(space), job.PublicID)
		if !strings.HasPrefix(objKey, expectedPrefix) {
			return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务输出对象不存在")
		}
		var outputs []BeefTVMediaOutputBlob
		if strings.TrimSpace(job.OutputBlobsJSON) != "" {
			_ = json.Unmarshal([]byte(job.OutputBlobsJSON), &outputs)
		}
		var matchedOut *BeefTVMediaOutputBlob
		for i := range outputs {
			if strings.TrimPrefix(strings.TrimSpace(outputs[i].ObjectKey), "/") == objKey {
				matchedOut = &outputs[i]
				break
			}
		}
		if matchedOut == nil {
			return nil, newCloudSyncError(http.StatusNotFound, "media_job_not_found", "任务输出对象不存在")
		}
		// Pre-flight quota check (idempotency-aware for matching existing ready/pending rows) before scanning bytes.
		pf, pfErr := computeImportQuotaPreflight(ctx, space, userID)
		if pfErr != nil {
			return nil, pfErr
		}
		if matchedOut.SizeBytes > pf.availableBytes {
			hasMatch, mErr := hasMatchingCloudSyncBlobForImport(ctx, space, matchedOut.SizeBytes)
			if mErr != nil {
				return nil, mErr
			}
			if !hasMatch {
				return nil, pf.quotaErr(matchedOut.SizeBytes)
			}
		}
		sourceGET, signErr := presignMediaOutputGet(ctx, targetStore, objKey, 10*time.Minute)
		if signErr != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名媒体输出读取地址失败")
		}
		fileName := strings.TrimSpace(req.FileName)
		if fileName == "" {
			fileName = filepath.Base(objKey)
		}
		var inspectErr error
		receipt, inspectErr = callCloudSyncValidator(ctx, validatorEndpoint, "/internal/cloud-sync-inspect", cloudSyncInspectRequestDomain, cloudSyncInspectReceiptDomain, cloudSyncValidatorJob{
			ObjectKey: objKey,
			SourceURL: sourceGET,
			MaxBytes:  cfg.MaxBlobBytes,
			MediaType: strings.TrimSpace(req.MediaType),
			FileName:  fileName,
			ExpiresAt: time.Now().Unix() + 300,
		})
		if inspectErr != nil {
			return nil, mapValidatorImportError(inspectErr)
		}
		copySrcKey = objKey

	case CloudSyncImportSourceRemoteURL:
		resolvedURL, supported, resolveErr := resolveTrustedRemoteImportURL(ctx, targetStore, targetBackend, req.SourceURL)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if !supported {
			return nil, newCloudSyncError(http.StatusUnprocessableEntity, "sync_import_source_unsupported", "该来源地址暂不支持服务端内网直导入")
		}
		// Pre-flight quota check caps validator MaxBytes to available headroom or largest existing ready/pending blob
		// (so idempotent re-imports and pending retries still work at full quota, while oversized new objects abort on headers).
		pf, pfErr := computeImportQuotaPreflight(ctx, space, userID)
		if pfErr != nil {
			return nil, pfErr
		}
		maxExisting, meErr := maxExistingCloudSyncBlobSizeForImport(ctx, space)
		if meErr != nil {
			return nil, meErr
		}
		maxImportBytes := max(pf.availableBytes, maxExisting)
		if maxImportBytes <= 0 {
			return nil, pf.quotaErr(1)
		}
		validatorMaxBytes := min(cfg.MaxBlobBytes, maxImportBytes)
		cappedByQuota := maxImportBytes < cfg.MaxBlobBytes
		tempKey, keyErr := BuildCloudSyncImportTempKey(space.TeamID, space.OwnerUserID)
		if keyErr != nil {
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "创建暂存键失败")
		}
		cleanupTmp = func() {
			cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if delErr := importStore.DeleteImportTempObject(cleanCtx, tempKey); delErr != nil {
				common.SysLog(fmt.Sprintf("cloud sync import temp cleanup failed key=%s err=%v", tempKey, delErr))
			}
		}
		tempPutURL, signErr := importStore.PresignImportTempPut(ctx, tempKey, 10*time.Minute)
		if signErr != nil {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "签名暂存写入地址失败")
		}
		var importErr error
		receipt, importErr = callCloudSyncValidator(ctx, validatorEndpoint, "/internal/cloud-sync-import", cloudSyncImportRequestDomain, cloudSyncImportReceiptDomain, cloudSyncValidatorJob{
			ObjectKey: tempKey,
			SourceURL: resolvedURL,
			TargetURL: tempPutURL,
			MaxBytes:  validatorMaxBytes,
			MediaType: strings.TrimSpace(req.MediaType),
			FileName:  strings.TrimSpace(req.FileName),
			ExpiresAt: time.Now().Unix() + 90,
		})
		if importErr != nil {
			var vtErr *videoTransferError
			if errors.As(importErr, &vtErr) && vtErr.Code == "source_too_large" && cappedByQuota {
				return nil, pf.quotaErr(0)
			}
			return nil, mapValidatorImportError(importErr)
		}
		exists, actualSize, _, headErr := importStore.HeadImportTempObject(ctx, tempKey)
		if headErr != nil || !exists || actualSize != receipt.SizeBytes {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验暂存素材对象失败")
		}
		copySrcKey = tempKey

	default:
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "source_type 仅支持 mps_output 或 remote_url")
	}

	shaHex := strings.ToLower(strings.TrimSpace(receipt.SHA256))
	if !cloudSyncSHA256Regex.MatchString(shaHex) || receipt.SizeBytes <= 0 {
		return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "服务端素材校验结果无效")
	}
	if receipt.SizeBytes > cfg.MaxBlobBytes {
		return nil, newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_blob_too_large", fmt.Sprintf("单个素材大小超过上限（%d 字节）", cfg.MaxBlobBytes))
	}
	mimeType, mimeErr := normalizeCloudSyncMimeType(receipt.MimeType)
	if mimeErr != nil {
		return nil, mimeErr
	}
	dstKey, keyErr := space.buildObjectKey(shaHex)
	if keyErr != nil {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "素材键生成失败")
	}

	// Step 3: Reserve quota via a durable `pending` CloudSyncBlob row BEFORE CopyObject.
	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	now := cloudSyncNow().Unix()
	cutoff := now - cloudSyncPendingWindowSeconds
	var (
		alreadyReady bool
		readyResp    *CloudSyncBlobImportResponse
	)
	reserveErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}
		var existing model.CloudSyncBlob
		findErr := tx.Where("team_id = ? AND user_id = ? AND sha256 = ?", space.TeamID, space.OwnerUserID, shaHex).First(&existing).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		if findErr == nil {
			if existing.Status == model.CloudSyncBlobStatusReady {
				if existing.SizeBytes != receipt.SizeBytes {
					return &CloudSyncError{
						HTTPStatus: http.StatusBadRequest,
						Code:       "sync_blob_size_mismatch",
						Message:    "素材大小与已存记录不一致",
					}
				}
				alreadyReady = true
				readyResp = &CloudSyncBlobImportResponse{
					SHA256:     shaHex,
					ObjectKey:  existing.ObjectKey,
					SizeBytes:  existing.SizeBytes,
					MimeType:   existing.MimeType,
					Width:      receipt.Width,
					Height:     receipt.Height,
					DurationMs: receipt.DurationMs,
					Reused:     true,
				}
				return nil
			}
			if existing.Status == model.CloudSyncBlobStatusDeleting {
				return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "该素材正在后台清理中，请稍后重试")
			}
		}

		readyBytes, _, err := sumCloudSyncSpaceReadyBytes(tx, space.TeamID, space.OwnerUserID)
		if err != nil {
			return err
		}
		otherPendingBytes, err := sumCloudSyncSpaceActivePendingBytes(tx, space.TeamID, space.OwnerUserID, cutoff, []string{shaHex})
		if err != nil {
			return err
		}
		if readyBytes+otherPendingBytes+receipt.SizeBytes > space.StorageLimitBytes {
			return newCloudSyncQuotaExceededError(space.StorageLimitBytes, readyBytes, otherPendingBytes, receipt.SizeBytes)
		}
		if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 {
			memberReadyBytes, mErr := sumCloudSyncMemberTeamReadyBytes(tx, space.TeamID, userID)
			if mErr != nil {
				return mErr
			}
			memberOtherPendingBytes, mErr := sumCloudSyncMemberTeamActivePendingBytes(tx, space.TeamID, userID, cutoff, []string{shaHex})
			if mErr != nil {
				return mErr
			}
			if memberReadyBytes+memberOtherPendingBytes+receipt.SizeBytes > space.MemberStorageLimitBytes {
				return newCloudSyncMemberStorageExceededError(space.MemberStorageLimitBytes, memberReadyBytes, memberOtherPendingBytes, receipt.SizeBytes)
			}
		}

		if findErr == nil && existing.Status == model.CloudSyncBlobStatusPending {
			res := tx.Model(&model.CloudSyncBlob{}).
				Where("id = ? AND team_id = ? AND user_id = ? AND status = ?", existing.ID, space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusPending).
				Updates(map[string]any{
					"uploader_user_id": userID,
					"object_key":       dstKey,
					"size_bytes":       receipt.SizeBytes,
					"mime_type":        mimeType,
					"storage_backend":  targetBackend,
					"created_at":       now,
					"confirmed_at":     0,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "素材状态已变更，请重试")
			}
			return nil
		}
		row := model.CloudSyncBlob{
			TeamID:         space.TeamID,
			UserID:         space.OwnerUserID,
			UploaderUserID: userID,
			SHA256:         shaHex,
			ObjectKey:      dstKey,
			SizeBytes:      receipt.SizeBytes,
			MimeType:       mimeType,
			Status:         model.CloudSyncBlobStatusPending,
			StorageBackend: targetBackend,
			CreatedAt:      now,
			ConfirmedAt:    0,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return nil
	})
	unlock()
	if reserveErr != nil {
		var syncErr *CloudSyncError
		if errors.As(reserveErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "预留素材空间失败")
	}
	if alreadyReady {
		return readyResp, nil
	}

	// Step 4: Copy object into content-addressed destination outside DB locks.
	// Note: Never blindly delete dstKey or the pending row on error; another
	// concurrent import may reference dstKey, and leaving the durable pending
	// row ensures cloud_sync_gc reaps any ambiguous dstKey object after the
	// pending window while letting an immediate retry take over the row cleanly.
	copiedCreated, copyErr := importStore.CopyObjectIfAbsent(ctx, copySrcKey, dstKey, mimeType)
	if copyErr != nil {
		return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "写入云端素材对象失败")
	}
	if !copiedCreated {
		exists, headSize, headErr := targetStore.HeadObject(ctx, dstKey)
		if headErr != nil || !exists || headSize != receipt.SizeBytes {
			return nil, newCloudSyncError(http.StatusBadGateway, "sync_storage_error", "校验已存在云端素材对象失败")
		}
	}

	// Step 5: Promote pending -> ready under space lock.
	unlockPromote := acquireCloudSyncSpaceSQLiteLock(space)
	reused := false
	promoteErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}
		var current model.CloudSyncBlob
		if err := tx.Where("team_id = ? AND user_id = ? AND sha256 = ?", space.TeamID, space.OwnerUserID, shaHex).First(&current).Error; err != nil {
			return err
		}
		if current.Status == model.CloudSyncBlobStatusReady {
			if current.SizeBytes != receipt.SizeBytes {
				return &CloudSyncError{
					HTTPStatus: http.StatusBadRequest,
					Code:       "sync_blob_size_mismatch",
					Message:    "素材大小与已存记录不一致",
				}
			}
			reused = true
			return nil
		}
		if current.Status != model.CloudSyncBlobStatusPending {
			return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "该素材正在后台清理中，请稍后重试")
		}
		res := tx.Model(&model.CloudSyncBlob{}).
			Where("id = ? AND team_id = ? AND user_id = ? AND status = ?", current.ID, space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusPending).
			Updates(map[string]any{
				"status":       model.CloudSyncBlobStatusReady,
				"confirmed_at": cloudSyncNow().Unix(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return newCloudSyncError(http.StatusConflict, "sync_blob_reclaiming", "素材状态已变更，请重试")
		}
		return nil
	})
	unlockPromote()
	if promoteErr != nil {
		var syncErr *CloudSyncError
		if errors.As(promoteErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "保存导入素材记录失败")
	}

	return &CloudSyncBlobImportResponse{
		SHA256:     shaHex,
		ObjectKey:  dstKey,
		SizeBytes:  receipt.SizeBytes,
		MimeType:   mimeType,
		Width:      receipt.Width,
		Height:     receipt.Height,
		DurationMs: receipt.DurationMs,
		Reused:     reused,
	}, nil
}
