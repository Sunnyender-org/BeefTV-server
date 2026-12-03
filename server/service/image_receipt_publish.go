package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"gorm.io/gorm"
)

const imageReceiptStorageType = "application/octet-stream"

var errImageReceiptExpired = errors.New("image receipt expired")

func receiptIdentityQuery(db *gorm.DB, row model.ImageSubmission) *gorm.DB {
	return db.Model(&model.ImageSubmission{}).Where("id = ? AND owner_nonce = ? AND request_hash = ? AND storage_key = ? AND created_at = ?", row.ID, row.OwnerNonce, row.RequestHash, row.StorageKey, row.CreatedAt)
}

func (s *ImageReceiptSpool) current(ctx context.Context) (model.ImageSubmission, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row model.ImageSubmission
	if err := model.DB.WithContext(ctx).First(&row, "id = ?", s.manifest.Submission.ID).Error; err != nil {
		return row, errors.New("image receipt identity read failed")
	}
	expected := s.manifest.Submission
	if row.OwnerNonce != expected.OwnerNonce || row.RequestHash != expected.RequestHash || row.RequestID != expected.RequestID {
		return row, errors.New("image receipt identity mismatch")
	}
	if row.StorageKey == "" || time.Since(time.Unix(row.CreatedAt, 0)) >= ImageReceiptRetention {
		return row, errImageReceiptExpired
	}
	if row.ID != expected.ID || row.StorageKey != expected.StorageKey || row.CreatedAt != expected.CreatedAt {
		return row, errors.New("image receipt identity mismatch")
	}
	return row, nil
}

// Publish confirms the original canonical key before allowing a success. Local
// files remain on any uncertain outcome; only exact shared bytes clear staging.
func (s *ImageReceiptSpool) Publish() error { return s.publish(context.Background()) }
func (s *ImageReceiptSpool) publish(ctx context.Context) (resultErr error) {
	defer func() {
		if resultErr != nil {
			common.SysError(resultErr.Error())
		}
	}() // Errors below contain stages only, no customer data or SDK URLs.
	row, err := s.current(ctx)
	if err != nil {
		if errors.Is(err, errImageReceiptExpired) {
			s.cleanExpired()
		}
		return err
	}
	m := s.manifest
	// Revalidate even the in-process file before publication.
	size, sha, md, err := receiptDigests(s.file)
	if err != nil || size != m.Size || sha != m.SHA256 || md != m.MD5 {
		return errors.New("image receipt checksum mismatch")
	}
	if row.ResponseCode == 0 {
		started := time.Now()
		dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		result := receiptIdentityQuery(model.DB.WithContext(dbCtx), m.Submission).Where("response_code = ? AND created_at > ?", 0, time.Now().Add(-ImageReceiptRetention).Unix()).Updates(map[string]any{"response_code": m.Submission.ResponseCode, "response_type": m.Submission.ResponseType, "response_ratios": m.Submission.ResponseRatios})
		cancel()
		if result.Error != nil {
			return receiptPublicationFailure("metadata", started, m.Size, result.Error)
		}
		row, err = s.current(ctx)
		if err != nil {
			return err
		}
	}
	if row.ResponseCode != m.Submission.ResponseCode || row.ResponseType != m.Submission.ResponseType || row.ResponseRatios != m.Submission.ResponseRatios {
		return errors.New("image receipt metadata mismatch")
	}
	store := GetArtifactObjectStore()
	if hybrid, ok := store.(*HybridObjectStore); ok {
		store, err = hybrid.backendForKey(row.StorageKey)
		if err != nil {
			return errors.New("image receipt storage unavailable")
		}
	}
	if err = s.publishObject(ctx, store); err != nil {
		return err
	}
	// Cleanup may fence the identity while a PUT is in flight. Never return a
	// successful receipt or restore its key after that fence. COS leases collect
	// a late orphan if this final delete fails or the publisher crashes here.
	if _, err = s.current(context.WithoutCancel(ctx)); err != nil {
		if errors.Is(err, errImageReceiptExpired) {
			s.cleanExpired()
		}
		return err
	}
	s.discard = true // Close releases the descriptor before unlink, including on Windows.
	return nil
}

func (s *ImageReceiptSpool) publishObject(ctx context.Context, store ObjectStore) error {
	var remote *R2ObjectStore
	isCOS := false
	var cosStore *COSObjectStore
	switch typed := store.(type) {
	case *COSObjectStore:
		started := time.Now()
		retainCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := typed.retain(retainCtx, s.manifest.Submission.StorageKey, 0)
		cancel()
		if err != nil {
			return receiptPublicationFailure("retention", started, s.manifest.Size, err)
		}
		remote, isCOS, cosStore = typed.R2ObjectStore, true, typed
	case *R2ObjectStore:
		remote = typed
	}
	if remote == nil {
		return s.publishGeneric(ctx, store)
	}
	check := func(parent context.Context) (bool, error) {
		started := time.Now()
		headCtx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		head, err := remote.api.HeadObject(headCtx, &s3.HeadObjectInput{Bucket: aws.String(remote.bucket), Key: aws.String(s.manifest.Submission.StorageKey)})
		if err != nil {
			if isObjectNotFound(err) {
				return false, nil
			}
			return false, receiptPublicationFailure("head", started, s.manifest.Size, err)
		}
		if !cosReferenceHeadMatches(head, imageReceiptStorageType, s.manifest.Size, s.manifest.MD5) {
			return false, errors.New("image receipt shared checksum mismatch")
		}
		return true, nil
	}
	exists, err := check(ctx)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if _, err = s.current(ctx); err != nil {
		return err
	}
	checksum, _ := hex.DecodeString(s.manifest.MD5)
	input := &s3.PutObjectInput{Bucket: aws.String(remote.bucket), Key: aws.String(s.manifest.Submission.StorageKey), Body: s.file, ContentLength: aws.Int64(s.manifest.Size), ContentType: aws.String(imageReceiptStorageType), ContentMD5: aws.String(base64.StdEncoding.EncodeToString(checksum))}
	var options []func(*s3.Options)
	if isCOS {
		options = append(options, func(o *s3.Options) {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue("x-cos-forbid-overwrite", "true"))
		})
	} else {
		input.IfNoneMatch = aws.String("*")
	}
	started := time.Now()
	uploadCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	var putErr error
	delivery := getImageDelivery()
	if cosStore != nil && delivery.keyring != nil && cosInlineUploadBaseURL(delivery) != "" {
		// Once selected, the transfer endpoint is the only body upload in this publication.
		// Retry belongs to the existing spool recovery, never a direct COS fallback.
		putErr = uploadCOSReceipt(uploadCtx, cosStore, input)
	} else {
		_, putErr = remote.api.PutObject(uploadCtx, input, options...)
	}
	cancel()
	// A committed PUT may have lost its acknowledgement. Never reuse its expired
	// context for reconciliation, and never overwrite a conflicting object.
	exists, err = check(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if putErr != nil {
		return receiptPublicationFailure("upload", started, s.manifest.Size, putErr)
	}
	return errors.New("image receipt upload missing")
}

// Local mode and test adapters preserve their existing semantics; cloud modes
// above never fall back here or return local-only success.
func (s *ImageReceiptSpool) publishGeneric(ctx context.Context, store ObjectStore) error {
	check := func(parent context.Context) (bool, error) {
		readCtx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		body, _, err := store.Get(readCtx, s.manifest.Submission.StorageKey)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || isVideoReferenceObjectMissing(err) {
				return false, nil
			}
			return false, errors.New("image receipt readback failed")
		}
		defer body.Close()
		hash := sha256.New()
		size, err := io.Copy(hash, io.LimitReader(body, MaxImageReceiptBytes+1))
		if err != nil {
			return false, errors.New("image receipt readback failed")
		}
		if size != s.manifest.Size || fmt.Sprintf("%x", hash.Sum(nil)) != s.manifest.SHA256 {
			return false, errors.New("image receipt shared checksum mismatch")
		}
		return true, nil
	}
	exists, err := check(ctx)
	if err != nil || exists {
		return err
	}
	if _, err = s.current(ctx); err != nil {
		return err
	}
	started := time.Now()
	uploadCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	_, putErr := store.Put(uploadCtx, s.manifest.Submission.StorageKey, s.file, imageReceiptStorageType)
	cancel()
	exists, err = check(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if putErr != nil {
		return receiptPublicationFailure("upload", started, s.manifest.Size, putErr)
	}
	return errors.New("image receipt upload missing")
}

// Keep the manifest when deletion is uncertain so later sweeps retry it. COS
// leases also cover a crash after a late upload but before this compensation.
func (s *ImageReceiptSpool) cleanExpired() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := GetArtifactObjectStore().Delete(ctx, s.manifest.Submission.StorageKey); err == nil {
		s.discard = true
	}
}

func receiptPublicationFailure(stage string, started time.Time, size int64, cause error) error {
	status, requestID := 0, ""
	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(cause, &statusErr) {
		status = statusErr.HTTPStatusCode()
	}
	var requestErr interface{ ServiceRequestID() string }
	if errors.As(cause, &requestErr) {
		requestID = safeMediaStorageRequestID(requestErr.ServiceRequestID())
	}
	var transfer *videoTransferError
	if errors.As(cause, &transfer) {
		status = transfer.StorageStatus
		requestID = safeMediaStorageRequestID(transfer.StorageRequestID)
	}
	common.SysError(fmt.Sprintf("image receipt storage failed stage=%s code=%s http_status=%d storage_request_id=%s elapsed_ms=%d bytes=%d", stage, storageDiagnosticCode(cause), status, requestID, time.Since(started).Milliseconds(), size))
	return fmt.Errorf("image receipt %s failed", stage)
}
