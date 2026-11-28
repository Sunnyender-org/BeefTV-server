package service

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This is a local admission check, before accepting another paid operation.
func FalUpscaleStorageReady(media string) bool {
	if media == "image" {
		return ManagedMediaImageStorageReady()
	}
	if media != "video" || !common.GetEnvOrDefaultBool("SEEDANCE_MANAGED_DELIVERY", false) {
		return false
	}
	key := "transient/video/v1/admission"
	if common.COSPrimaryVideoEnabled() {
		key = common.COSPrimaryVideoPrefix + "admission"
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return false
	}
	switch s := store.(type) {
	case *COSVideoStore:
		d := getImageDelivery()
		return s.presigner != nil && d.keyring != nil && d.hasCOSTransferEndpoint()
	case *R2ObjectStore:
		return s.keyring != nil && s.deliveryBaseURL != ""
	default:
		return false
	}
}

// Preparation has no network or database side effects. Publication owns the
// transaction, identity and fixed lifetime even when the invoice arrives later.
func prepareFalUpscaleImageTransfer(task *model.Task) (*model.ImageTransfer, error) {
	if !IsFalUpscaleImage(task) {
		return nil, nil
	}
	if task.ID <= 0 || task.TaskID == "" || !safeFalUpscaleTransferSource(task, task.PrivateData.ResultURL) {
		return nil, model.ErrImageTransferUnavailable
	}
	created := task.FinishTime
	if created <= 0 {
		created = task.SubmitTime
	}
	if created <= 0 {
		return nil, model.ErrImageTransferUnavailable
	}
	requestID, sha := "fal-upscale:"+task.TaskID, imageTransferSourceSHA(task.PrivateData.ResultURL)
	id, key, err := imageTransferIdentity(requestID, sha)
	if err != nil {
		return nil, err
	}
	row := &model.ImageTransfer{ID: id, TaskID: task.ID, RequestID: requestID, SourceSHA: sha, SourceURL: task.PrivateData.ResultURL, ObjectKey: key, CreatedAt: created, ExpiresAt: created + int64(ImageReceiptRetention/time.Second), State: "pending", NextAttempt: created}
	if !validImageTransferIdentity(row) {
		return nil, model.ErrImageTransferUnavailable
	}
	return row, nil
}

// Explicit POST recovery can add a historical missing outbox. Never submit to the
// provider here. Image identity/expiry are unchanged by repeated recovery.
func RecoverFalUpscaleDelivery(ctx context.Context, task *model.Task) error {
	row, err := prepareFalUpscaleImageTransfer(task)
	if err != nil {
		return err
	}
	if row != nil && row.ExpiresAt <= time.Now().Unix() {
		return model.ErrImageTransferUnavailable
	}
	if err := model.EnsureFalUpscaleDelivery(model.DB.WithContext(ctx), task, row); err != nil {
		return err
	}
	if !IsFalUpscaleImage(task) && task.PrivateData.VideoDeliveryState == "failed" {
		state, err := model.RetryFailedVideoDelivery(model.DB.WithContext(ctx), task.TaskID)
		if err != nil {
			return err
		}
		task.PrivateData.VideoDeliveryState = state
	}
	return nil
}

// Upgrade discovery fills only missing outboxes for results completed within
// the last 24 hours. It never polls a supplier or retries an existing job;
// ordinary transfer workers own all subsequent work.
func reconcileHistoricalFalUpscaleDeliveries(ctx context.Context, after int64, limit int) (int64, error) {
	now := time.Now().Unix()
	cutoff := now - int64(ImageReceiptRetention/time.Second)
	var tasks []model.Task
	err := model.DB.WithContext(ctx).Select("id").Where("platform = ? AND status = ? AND id > ?", constant.TaskPlatformFalUpscale, model.TaskStatusSuccess, after).
		Where("finish_time > ? OR (finish_time <= 0 AND submit_time > ?)", cutoff, cutoff).
		Order("id").Limit(max(1, min(limit, 250))).Find(&tasks).Error
	if err != nil {
		return after, err
	}
	if len(tasks) == 0 {
		return 0, nil
	}
	for _, task := range tasks {
		if err := ensureHistoricalFalUpscaleDelivery(ctx, task.ID, now); err != nil {
			if ctx.Err() != nil {
				return after, ctx.Err()
			}
			// A malformed historical row must not starve later task IDs. Never
			// log its supplier URL, credentials, or database error arguments.
			common.SysLog("fal_upscale_delivery_discovery row_unavailable")
		}
		after = task.ID
	}
	return after, nil
}

func ensureHistoricalFalUpscaleDelivery(ctx context.Context, taskID, now int64) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Omit("data").First(&task, taskID).Error; err != nil {
			return err
		}
		now = max(now, time.Now().Unix())
		created := task.FinishTime
		if created <= 0 {
			created = task.SubmitTime
		}
		if task.Platform != constant.TaskPlatformFalUpscale || task.Status != model.TaskStatusSuccess || task.ResultHidden() || task.PrivateData.ExternalVideoOutput ||
			(task.Action != "upscale_image" && task.Action != "upscale_video") || created <= 0 || created > now || created+int64(ImageReceiptRetention/time.Second) <= now ||
			(task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) || task.PrivateData.VideoDeliveryState != "" || task.PrivateData.ResultObjectKey != "" {
			return nil
		}
		// Lock the Task before inspecting either outbox, matching publication.
		// Any existing state, including expired/failed/cleanup, remains untouched.
		for _, row := range []any{&model.ImageTransfer{}, &model.VideoDelivery{}} {
			var count int64
			if err := tx.Model(row).Where("task_id = ?", task.ID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return nil
			}
		}
		if !safeFalUpscaleTransferSource(&task, task.PrivateData.ResultURL) {
			return model.ErrImageTransferUnavailable
		}
		image, err := prepareFalUpscaleImageTransfer(&task)
		if err != nil {
			return err
		}
		// Images retain created+24h. A never-before-created video outbox uses
		// its ordinary one-hour execution budget, not a renewed result expiry.
		return model.EnsureFalUpscaleDelivery(tx, &task, image)
	})
}

// Task-bound jobs are checked both before the cloud copy and at publication.
func falUpscaleImageTransferTask(ctx context.Context, row *model.ImageTransfer) (*model.Task, error) {
	var task model.Task
	if model.DB == nil || row.TaskID <= 0 {
		return nil, model.ErrImageTransferUnavailable
	}
	if err := model.DB.WithContext(ctx).Omit("data").First(&task, row.TaskID).Error; err != nil {
		return nil, err
	}
	if !IsFalUpscaleImage(&task) || task.Status != model.TaskStatusSuccess || task.ResultHidden() || row.RequestID != "fal-upscale:"+task.TaskID || row.SourceURL != task.PrivateData.ResultURL || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) {
		return nil, model.ErrImageTransferUnavailable
	}
	return &task, nil
}

// Read-only projection: HEAD and short-lived signing, never provider calls,
// queue writes, lease extension, or media bytes through the API.
func FalUpscaleResultURL(ctx context.Context, task *model.Task) (string, error) {
	if task == nil || task.Platform != constant.TaskPlatformFalUpscale || task.Status != model.TaskStatusSuccess || task.ResultHidden() || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) {
		return "", model.ErrImageTransferUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !IsFalUpscaleImage(task) {
		if task.PrivateData.VideoDeliveryState != "ready" {
			return "", model.ErrVideoDeliveryUnavailable
		}
		return managedVideoTaskURL(ctx, task.PrivateData.ResultObjectKey)
	}
	expected, err := prepareFalUpscaleImageTransfer(task)
	if err != nil || model.DB == nil || cosObjectStore == nil {
		return "", model.ErrImageTransferUnavailable
	}
	var row model.ImageTransfer
	if err := model.DB.WithContext(ctx).First(&row, "id = ? AND task_id = ?", expected.ID, task.ID).Error; err != nil {
		return "", err
	}
	if !validImageTransferIdentity(&row) || row.RequestID != expected.RequestID || row.State != "ready" || row.CreatedAt != expected.CreatedAt || row.ExpiresAt <= time.Now().Unix() {
		return "", model.ErrImageTransferUnavailable
	}
	object := GeneratedImageObject{Key: row.ObjectKey, SizeBytes: row.Bytes, ContentType: row.ContentType, SHA256Hex: row.SHA256}
	if _, err := object.token(getImageDelivery(), deliveryNamespaceOpenAIImage); err != nil {
		return "", err
	}
	meta, err := cosObjectStore.Head(ctx, row.ObjectKey)
	if err != nil || meta.SizeBytes != row.Bytes || normalizeDeliveryContentType(meta.ContentType) != row.ContentType {
		return "", errors.New("image transfer object metadata mismatch")
	}
	var lease model.COSObjectLease
	if err := model.DB.WithContext(ctx).Where("object_key = ? AND state = ? AND expires_at > ?", row.ObjectKey, "active", time.Now().Unix()).First(&lease).Error; err != nil {
		return "", err
	}
	ttl := min(managedVideoReadTTL, time.Until(time.Unix(min(row.ExpiresAt, lease.ExpiresAt), 0)))
	if cosObjectStore.getPresigner == nil || ttl <= 0 {
		return "", model.ErrImageTransferUnavailable
	}
	signed, err := cosObjectStore.getPresigner.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(cosObjectStore.bucket), Key: aws.String(row.ObjectKey)}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil || signed == nil || !IsDirectImageHTTPS(signed.URL) {
		return "", model.ErrImageTransferUnavailable
	}
	return signed.URL, nil
}

// The cloud copier may receive public media capabilities, never the original
// inference credential or an API content-proxy URL.
func safeFalUpscaleTransferSource(task *model.Task, source string) bool {
	if task == nil || !safeImageTransferSource(source) {
		return false
	}
	u, err := url.Parse(source)
	return err == nil && !strings.HasPrefix(u.Path, "/v1/videos/") && !strings.HasPrefix(u.Path, "/v1/media-upscale/") && !videoLocationContainsCredential(u, task.PrivateData.Key) && !(task.PrivateData.Key != "" && strings.Contains(source, task.PrivateData.Key))
}
