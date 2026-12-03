package service

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- COS transport integrity, not password/identity hashing.
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// The shared COS credential is restricted to the existing transient prefix.
// The dedicated subdirectory keeps reference cleanup separate from video tasks.
const cosImageReferencePrefix = "transient/video/v1/image-reference/"
const cosImageReferenceURLTTL = time.Hour
const cosImageReferenceRetention = 2 * time.Hour

// This type is created only while preparing references, before a model create.
// It must never classify a provider timeout or result-download error as unsent.
type ImageReferenceUploadError struct{ Cause error }

func (e *ImageReferenceUploadError) Error() string { return e.Cause.Error() }
func (e *ImageReferenceUploadError) Unwrap() error { return e.Cause }

const ImageReferenceUploadErrorCode types.ErrorCode = "image_reference_upload_failed"

func ImageReferencePreparationAPIError(cause error) *types.NewAPIError {
	err := types.WithOpenAIError(types.OpenAIError{Code: string(ImageReferenceUploadErrorCode), Type: "server_error", Message: "参考图片上传失败，本次尚未开始生成。请稍后重试。"}, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
	err.Err = cause
	err.OriginalErr = cause
	return err
}

func UploadCOSImageReference(ctx context.Context, data []byte) (resultURL string, resultErr error) {
	defer func() {
		if resultErr != nil {
			resultErr = &ImageReferenceUploadError{Cause: resultErr}
		}
	}()
	store := cosVideoStore
	if store == nil || store.presigner == nil || model.DB == nil {
		return "", fmt.Errorf("COS image reference storage is not configured")
	}
	delivery := getImageDelivery()
	if delivery.keyring == nil || cosInlineUploadBaseURL(delivery) == "" {
		return "", fmt.Errorf("COS image reference worker_unconfigured")
	}
	if len(data) == 0 || len(data) > 70_000_000 {
		return "", fmt.Errorf("invalid COS image reference size")
	}
	mime := http.DetectContentType(data)
	if !strings.HasPrefix(mime, "image/") {
		return "", fmt.Errorf("COS reference must contain an image")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("COS reference identity unavailable")
	}
	key := cosImageReferencePrefix + hex.EncodeToString(id[:])
	receipt := model.COSImageReference{ObjectKey: key, ExpiresAt: time.Now().Add(cosImageReferenceRetention).Unix()}
	if err := model.DB.WithContext(ctx).Create(&receipt).Error; err != nil {
		return "", fmt.Errorf("COS reference cleanup registration failed")
	}
	uploadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := transferCOSReferenceImage(uploadCtx, store.api, store.presigner, store.bucket, key, mime, data); err != nil {
		return "", err
	}
	signed, err := store.presigner.PresignGetObject(uploadCtx, &s3.GetObjectInput{Bucket: aws.String(store.bucket), Key: aws.String(key)}, func(o *s3.PresignOptions) { o.Expires = cosImageReferenceURLTTL })
	if err != nil || signed == nil || signed.URL == "" {
		return "", fmt.Errorf("COS image reference signing failed")
	}
	return signed.URL, nil
}

// Both VOD and URL-only video references share transport and reconciliation;
// callers retain ownership of object identity, retention and read URL lifetime.
func transferCOSReferenceImage(ctx context.Context, api cosVideoAPI, signer cosVideoPresigner, bucket, key, mime string, data []byte) error {
	delivery := getImageDelivery()
	baseURL := cosInlineUploadBaseURL(delivery)
	if delivery.keyring == nil || baseURL == "" {
		return fmt.Errorf("COS image reference worker_unconfigured")
	}
	overseas := strings.TrimRight(strings.TrimSpace(delivery.deliveryBaseURL), "/")
	// Inline clients already sent these bytes to the API. Send them once to the
	// selected transfer endpoint (co-located domestic validator when available,
	// else the overseas Worker). COS verifies MD5 and refuses overwrites; our
	// own HEAD must match before publishing a URL.
	digest := md5.Sum(data) // #nosec G401 -- required Content-MD5 storage checksum.
	checksum := base64.StdEncoding.EncodeToString(digest[:])
	target, err := presignCOSPut(ctx, signer, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), ContentLength: aws.Int64(int64(len(data))), ContentType: aws.String(mime), ContentMD5: aws.String(checksum)})
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		endpoint := baseURL
		if attempt > 0 && overseas != "" && overseas != baseURL {
			endpoint = overseas
		}
		metadata, err := common.Marshal(map[string]any{"object_key": key, "target_url": target, "size": len(data), "content_type": mime, "content_md5": checksum, "expires_at": time.Now().Unix() + 90})
		if err != nil {
			return fmt.Errorf("COS image reference metadata invalid")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/internal/cos-image-upload", bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("COS image reference endpoint invalid")
		}
		req.Header.Set("Content-Type", mime)
		req.Header.Set("X-Transfer-Metadata", base64.RawURLEncoding.EncodeToString(metadata))
		size, transferErr := sendMediaTransfer(req, delivery.keyring, "cos-image-upload-v1", metadata)
		if transferErr == nil {
			if size != int64(len(data)) {
				return fmt.Errorf("COS image reference receipt size mismatch")
			}
			break
		}
		// A lost receipt can follow a committed PUT. Reconcile the exact private
		// key and digest before retrying; never overwrite or create a new key.
		if uploadedCOSReference(ctx, api, bucket, key, mime, int64(len(data)), hex.EncodeToString(digest[:])) {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempt == 1 || !retryableCOSReferenceTransfer(transferErr) {
			return fmt.Errorf("COS image reference upload failed: %w", transferErr)
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
	head, err := api.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return fmt.Errorf("COS image reference verification failed: %w", classifyObjectStoreError(err))
	}
	if !cosReferenceHeadMatches(head, mime, int64(len(data)), hex.EncodeToString(digest[:])) {
		return fmt.Errorf("%w: COS image reference verification failed", errGeneratedImageStoredIntegrity)
	}
	return nil
}

func uploadedCOSReference(ctx context.Context, api cosVideoAPI, bucket, key, mime string, size int64, digest string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	head, err := api.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	return err == nil && cosReferenceHeadMatches(head, mime, size, digest)
}

func cosReferenceHeadMatches(head *s3.HeadObjectOutput, mime string, size int64, digest string) bool {
	return head != nil && aws.ToInt64(head.ContentLength) == size && aws.ToString(head.ContentType) == mime && strings.EqualFold(strings.Trim(aws.ToString(head.ETag), "\""), digest)
}

func retryableCOSReferenceTransfer(err error) bool {
	var control *videoTransferError
	if !errors.As(err, &control) {
		return false
	}
	switch control.Code {
	case "worker_transport", "worker_receipt_invalid", "image_stream_failed", "transfer_busy", "transfer_in_progress":
		return true
	case "cos_put_failed":
		if control.StorageStatus == 408 || control.StorageStatus == 429 || control.StorageStatus >= 500 {
			return true
		}
		switch control.StorageCode {
		case "RequestTimeout", "SlowDown", "InternalError", "ServiceUnavailable":
			return true
		}
	default:
		if strings.HasPrefix(control.Code, "worker_http_") &&
			(control.WorkerStatus == 408 || control.WorkerStatus == 429 || control.WorkerStatus >= 500) {
			return true
		}
	}
	return false
}

// Called by the existing daily cleanup job. Rows survive restarts and failed
// deletes; no object is removed while its one-hour provider URL is still valid.
func CleanupCOSImageReferences(ctx context.Context, now time.Time) error {
	if cosVideoStore == nil {
		return nil
	}
	for {
		var rows []model.COSImageReference
		if err := model.DB.WithContext(ctx).Where("expires_at <= ?", now.Unix()).Order("expires_at").Limit(100).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			suffix := strings.TrimPrefix(row.ObjectKey, cosImageReferencePrefix)
			id, err := hex.DecodeString(suffix)
			if !strings.HasPrefix(row.ObjectKey, cosImageReferencePrefix) || err != nil || len(id) != 16 {
				return fmt.Errorf("invalid COS reference cleanup key")
			}
			cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err = cosVideoStore.Delete(cleanupCtx, row.ObjectKey)
			cancel()
			if err != nil {
				return fmt.Errorf("COS reference cleanup failed")
			}
			if err = model.DB.WithContext(ctx).Delete(&row).Error; err != nil {
				return err
			}
		}
	}
}
