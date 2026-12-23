package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"gorm.io/gorm/clause"
)

const mediaStorageBackendCOS = "cos"
const cosObjectRetention = 7*24*time.Hour + time.Hour
const cosGlobalAccelerateEndpoint = "https://cos.accelerate.myqcloud.com"
const overseasBridgeAccelerateGetTTL = 3 * time.Minute

var cosObjectStore *COSObjectStore
var mediaStorageBackend = ObjectStorageBackendR2

func parseCOSOverseasPutAccelerateEnv() (bool, error) {
	raw := strings.TrimSpace(os.Getenv("COS_OVERSEAS_PUT_ACCELERATE"))
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("COS_OVERSEAS_PUT_ACCELERATE must be a boolean")
	}
	return v, nil
}

func cosOverseasPutAccelerateEnabled() bool {
	v, err := parseCOSOverseasPutAccelerateEnv()
	return err == nil && v
}

func newCOSAcceleratePutPresigner(cfg aws.Config) *s3.PresignClient {
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(cosGlobalAccelerateEndpoint)
		o.UsePathStyle = false
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return s3.NewPresignClient(client)
}

func hasDistinctOverseasTransferEndpoint(d *ImageDelivery) bool {
	if d == nil {
		return false
	}
	overseas := strings.TrimRight(strings.TrimSpace(d.deliveryBaseURL), "/")
	domestic := strings.TrimRight(strings.TrimSpace(d.domesticTransferURL), "/")
	return overseas != "" && overseas != domestic
}

type cosObjectPresigner interface {
	r2S3PresignAPI
	PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

// The S3 byte operations are shared with R2. Signing and conditional publication
// remain provider-specific; COS never uses R2's Worker URL or CF copy header.
type COSObjectStore struct {
	*R2ObjectStore
	region                 string
	getPresigner           cosObjectPresigner
	acceleratePutPresigner r2S3PresignAPI
	accelerateGetPresigner cosObjectPresigner
	cdn                    *cosCDNSigner
}

func initCOSObjectStore(ctx context.Context) error {
	if _, err := parseCOSOverseasPutAccelerateEnv(); err != nil {
		return err
	}
	cdnSigner, err := loadCOSCDNSignerFromEnv()
	if err != nil {
		return err
	}
	backend := strings.ToLower(strings.TrimSpace(os.Getenv("MEDIA_STORAGE_BACKEND")))
	if backend == "" {
		backend = ObjectStorageBackendR2
	}
	if backend != ObjectStorageBackendR2 && backend != mediaStorageBackendCOS {
		return fmt.Errorf("MEDIA_STORAGE_BACKEND must be r2 or cos")
	}
	mediaStorageBackend = backend
	cosObjectStore = nil
	cosStaticCDNSigner = cdnSigner
	bucket, region := strings.TrimSpace(os.Getenv("COS_OBJECT_BUCKET")), strings.TrimSpace(os.Getenv("COS_OBJECT_REGION"))
	required := backend == mediaStorageBackendCOS || strings.EqualFold(strings.TrimSpace(os.Getenv("OBJECT_STORAGE_BACKEND")), mediaStorageBackendCOS) || strings.EqualFold(strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_MODE")), ImageDeliveryModeCOSRedirect) || strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_STORAGE")), mediaStorageBackendCOS)
	if !required && bucket == "" && region == "" {
		return nil
	}
	if !cosVideoBucket.MatchString(bucket) || !cosMainlandRegion.MatchString(region) {
		return fmt.Errorf("COS_OBJECT_BUCKET and COS_OBJECT_REGION require a valid private bucket and mainland region")
	}
	id, err := common.ReadRestrictedSingleLineSecretFile("COS_SECRET_ID", "COS_SECRET_ID_FILE")
	if err != nil {
		return err
	}
	secret, err := common.ReadRestrictedSingleLineSecretFile("COS_SECRET_KEY", "COS_SECRET_KEY_FILE")
	if err != nil {
		return err
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region), config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(id, secret, "")), config.WithHTTPClient(newObjectStoreHTTPClient()))
	if err != nil {
		return fmt.Errorf("COS object client configuration failed")
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos." + region + ".myqcloud.com")
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	store := newCOSObjectStore(client, s3.NewPresignClient(client), bucket)
	store.region = region
	accelPresigner := newCOSAcceleratePutPresigner(cfg)
	store.acceleratePutPresigner = accelPresigner
	store.accelerateGetPresigner = accelPresigner
	store.cdn = cdnSigner
	cosObjectStore = store
	if cdnSigner != nil {
		common.SysLog(fmt.Sprintf("COS CDN dual-track enabled host=%s valid_duration_seconds=%d prefixes=%d", cdnSigner.host, cdnSigner.validDurationSeconds, len(cdnSigner.keyPrefixes)))
	}
	return nil
}

func (s *COSObjectStore) presignOverseasTransferPut(ctx context.Context, d *ImageDelivery, key string) (string, error) {
	if s == nil || !cosOverseasPutAccelerateEnabled() || s.acceleratePutPresigner == nil || !hasDistinctOverseasTransferEndpoint(d) {
		return "", nil
	}
	return presignCOSPutWithSigner(ctx, s.acceleratePutPresigner, &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}, mediaTransferAudioPutTTL)
}

// presignOverseasBridgeAccelerateGet intentionally shares the bucket-level
// COS_OVERSEAS_PUT_ACCELERATE opt-in flag and is restricted strictly to
// internal R2 reference bridge fallback/oversized-video mirroring (never client downloads).
func (s *COSObjectStore) presignOverseasBridgeAccelerateGet(ctx context.Context, key string) (string, error) {
	if s == nil || !cosOverseasPutAccelerateEnabled() || s.accelerateGetPresigner == nil {
		return "", nil
	}
	out, err := s.accelerateGetPresigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}, func(o *s3.PresignOptions) { o.Expires = overseasBridgeAccelerateGetTTL })
	if err != nil {
		return "", err
	}
	if out == nil || strings.TrimSpace(out.URL) == "" {
		return "", fmt.Errorf("COS accelerate reference GET signing returned empty URL")
	}
	return out.URL, nil
}

func newCOSObjectStore(api r2S3API, signer cosObjectPresigner, bucket string) *COSObjectStore {
	return &COSObjectStore{R2ObjectStore: NewR2ObjectStoreWithClients(api, signer, ObjectStorageSettings{Bucket: bucket}), getPresigner: signer}
}

func SetCOSObjectStoreForTest(store *COSObjectStore) func() {
	previous := cosObjectStore
	cosObjectStore = store
	return func() { cosObjectStore = previous }
}

func cosExpiringKey(key string) bool {
	kind, _, err := ParseObjectKey(key)
	return err == nil && (kind == ObjectKindTransientImage || kind == ObjectKindTransientImageJob || kind == ObjectKindTransientVideo || kind == ObjectKindImageReceipt)
}

func (s *COSObjectStore) retain(ctx context.Context, key string, ttl time.Duration) error {
	if !isCOSObjectKey(key) {
		return fmt.Errorf("invalid COS object key")
	}
	if !cosExpiringKey(key) {
		return nil
	}
	if model.DB == nil {
		return fmt.Errorf("COS object retention is unavailable")
	}
	if ttl < cosObjectRetention {
		ttl = cosObjectRetention
	}
	until := time.Now().Add(ttl).Unix()
	db := model.DB.WithContext(ctx)
	row := model.COSObjectLease{ObjectKey: key, ExpiresAt: until, State: "active"}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return &objectStoreError{message: "COS object retention is unavailable", cause: err}
	}
	// A cleanup claim wins permanently. Never sign or re-upload while deleting.
	result := db.Model(&model.COSObjectLease{}).Where("object_key = ? AND state = ?", key, "active").Update("expires_at", clause.Expr{SQL: "CASE WHEN expires_at < ? THEN ? ELSE expires_at END", Vars: []any{until, until}})
	if result.Error != nil {
		return &objectStoreError{message: "COS object retention is unavailable", cause: result.Error}
	}
	var count int64
	if err := db.Model(&model.COSObjectLease{}).Where("object_key = ? AND state = ?", key, "active").Count(&count).Error; err != nil {
		return &objectStoreError{message: "COS object retention is unavailable", cause: err}
	}
	if count != 1 {
		return fmt.Errorf("COS object is being deleted")
	}
	return nil
}

func (s *COSObjectStore) Put(ctx context.Context, key string, body io.Reader, mime string) (StoredObject, error) {
	if err := s.retain(ctx, key, 0); err != nil {
		return StoredObject{}, err
	}
	return s.R2ObjectStore.Put(ctx, key, body, mime)
}

func (s *COSObjectStore) putReferenceImage(ctx context.Context, key string, data []byte, mime string) error {
	if err := s.retain(ctx, key, 0); err != nil {
		return err
	}
	return transferCOSReferenceImage(ctx, s.api, s.getPresigner, s.bucket, key, mime, data)
}

func (s *COSObjectStore) PresignConstrainedPut(ctx context.Context, key string, ttl time.Duration, mime string, size int64) (ConstrainedPresignedPut, error) {
	if err := s.retain(ctx, key, ttl+time.Hour); err != nil {
		return ConstrainedPresignedPut{}, err
	}
	return s.R2ObjectStore.PresignConstrainedPut(ctx, key, ttl, mime, size)
}

func (s *COSObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.signedObjectURLWithCDN(ctx, key, ttl, "", false)
}

func (s *COSObjectStore) SignedClientURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.signedObjectURLWithCDN(ctx, key, ttl, "", true)
}

func (s *COSObjectStore) SignedClientDownloadURL(ctx context.Context, key string, ttl time.Duration, disposition string) (string, error) {
	// Keep attachment downloads on direct COS SigV4 so response-content-disposition
	// is enforced by COS without conflicting with CDN query-param stripping.
	allowCDN := disposition == "" || disposition == "inline"
	return s.signedObjectURLWithCDN(ctx, key, ttl, disposition, allowCDN)
}

// RetainReference extends the COS cleanup lease once (e.g. when completing a
// reference upload) so subsequent per-request private-ref expansions can
// presign GET URLs without issuing Postgres writes on every compute call.
func (s *COSObjectStore) RetainReference(ctx context.Context, key string, ttl time.Duration) error {
	return s.retain(ctx, key, ttl)
}

// SignedURLWithoutRetain presigns a short-lived GET URL for an object whose
// retention lease was already recorded at publish time, avoiding per-request
// database writes on hot generation paths.
func (s *COSObjectStore) SignedURLWithoutRetain(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if ttl > 7*24*time.Hour {
		return "", fmt.Errorf("COS object signature exceeds seven days")
	}
	return s.presignGetObjectURL(ctx, key, ttl, "")
}

func (s *COSObjectStore) signedObjectURL(ctx context.Context, key string, ttl time.Duration, disposition string) (string, error) {
	return s.signedObjectURLWithCDN(ctx, key, ttl, disposition, false)
}

func (s *COSObjectStore) signedObjectURLWithCDN(ctx context.Context, key string, ttl time.Duration, disposition string, allowCDN bool) (string, error) {
	if s == nil {
		return "", fmt.Errorf("COS object storage unavailable")
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if ttl > 7*24*time.Hour {
		return "", fmt.Errorf("COS object signature exceeds seven days")
	}
	if err := s.retain(ctx, key, ttl+time.Hour); err != nil {
		return "", err
	}
	if allowCDN && s.cdn != nil {
		if cdnURL, matched, err := s.cdn.Sign(key, ttl); matched {
			if err != nil {
				return "", &objectStoreError{message: "COS CDN signing failed", cause: err}
			}
			return cdnURL, nil
		}
	}
	return s.presignGetObjectURL(ctx, key, ttl, disposition)
}

func (s *COSObjectStore) presignGetObjectURL(ctx context.Context, key string, ttl time.Duration, disposition string) (string, error) {
	if s.getPresigner == nil {
		return "", fmt.Errorf("COS object signing unavailable")
	}
	input := &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}
	if disposition != "" {
		input.ResponseContentDisposition = aws.String(disposition)
	}
	out, err := s.getPresigner.PresignGetObject(ctx, input, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil {
		return "", &objectStoreError{message: "COS object signing failed", cause: err}
	}
	if out == nil || out.URL == "" {
		return "", fmt.Errorf("COS object signing failed")
	}
	return out.URL, nil
}

// signedClientReadURLNoExtend signs a client-facing read URL without extending
// COSObjectLease retention. Callers must verify lease/expiry before invoking.
func (s *COSObjectStore) signedClientReadURLNoExtend(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("COS object storage unavailable")
	}
	if !isCOSObjectKey(key) {
		return "", fmt.Errorf("invalid COS object key")
	}
	if ttl <= 0 || ttl > 7*24*time.Hour {
		return "", fmt.Errorf("COS object signature TTL out of range")
	}
	if s.cdn != nil {
		if cdnURL, matched, err := s.cdn.Sign(key, ttl); matched {
			if err != nil {
				return "", &objectStoreError{message: "COS CDN signing failed", cause: err}
			}
			return cdnURL, nil
		}
	}
	return s.presignGetObjectURL(ctx, key, ttl, "")
}

// SignStaticReadURL signs a read URL for a permanent static catalog asset
// (such as pre-generated voice preview MP3s) without creating a COSObjectLease
// cleanup record. Only explicitly allowlisted static prefixes may be signed.
func (s *COSObjectStore) SignStaticReadURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("COS object storage unavailable")
	}
	if !isAllowedStaticVoicePreviewObjectKey(key) {
		return "", fmt.Errorf("invalid static COS object key")
	}
	if ttl <= 0 || ttl > 7*24*time.Hour {
		return "", fmt.Errorf("COS object signature TTL out of range")
	}
	if s.cdn != nil {
		if cdnURL, matched, err := s.cdn.Sign(key, ttl); matched {
			if err != nil {
				return "", &objectStoreError{message: "COS CDN signing failed", cause: err}
			}
			return cdnURL, nil
		}
	}
	return s.presignGetObjectURL(ctx, key, ttl, "")
}

func (s *COSObjectStore) Region() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.region)
}

func (s *COSObjectStore) Copy(ctx context.Context, source, target, mime string) error {
	_, err := s.copyCOSObject(ctx, source, target, mime, false)
	return err
}

func (s *COSObjectStore) CopyIfAbsent(ctx context.Context, source, target, mime string) (bool, error) {
	return s.copyCOSObject(ctx, source, target, mime, true)
}

func (s *COSObjectStore) CopyFromExternalBucket(ctx context.Context, sourceBucket, sourceKey, targetKey, mime string) error {
	if s == nil || s.R2ObjectStore == nil || s.api == nil {
		return errVideoReferenceUploadUnavailable
	}
	sourceBucket = strings.TrimSpace(sourceBucket)
	if !cosVideoBucket.MatchString(sourceBucket) || !IsValidCloudSyncObjectKey(sourceKey) || !isCOSObjectKey(targetKey) {
		return fmt.Errorf("invalid COS external copy request")
	}
	if err := s.retain(ctx, targetKey, 0); err != nil {
		return err
	}
	_, err := s.api.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:            aws.String(s.bucket),
		Key:               aws.String(targetKey),
		CopySource:        aws.String(sourceBucket + "/" + sourceKey),
		ContentType:       aws.String(mime),
		MetadataDirective: types.MetadataDirectiveReplace,
	})
	if err != nil {
		var nsk *types.NoSuchKey
		var apiErr smithy.APIError
		if errors.As(err, &nsk) || (errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchKey") {
			return errVideoReferenceSyncBlobNotFound
		}
		return classifyObjectStoreError(err)
	}
	return nil
}

func (s *COSObjectStore) copyCOSObject(ctx context.Context, source, target, mime string, absent bool) (bool, error) {
	if !isCOSObjectKey(source) {
		return false, fmt.Errorf("invalid COS copy source")
	}
	if err := s.retain(ctx, target, 0); err != nil {
		return false, err
	}
	var options []func(*s3.Options)
	if absent {
		options = append(options, func(o *s3.Options) {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue("x-cos-forbid-overwrite", "true"))
		})
	}
	_, err := s.api.CopyObject(ctx, &s3.CopyObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(target), CopySource: aws.String(s.bucket + "/" + source), ContentType: aws.String(mime), MetadataDirective: types.MetadataDirectiveReplace}, options...)
	var apiErr smithy.APIError
	if absent && errors.As(err, &apiErr) && (apiErr.ErrorCode() == "PreconditionFailed" || apiErr.ErrorCode() == "ObjectAlreadyExists" || apiErr.ErrorCode() == "FileAlreadyExists") {
		return false, nil
	}
	if err != nil {
		return false, classifyObjectStoreError(err)
	}
	return true, nil
}

func (s *COSObjectStore) Delete(ctx context.Context, key string) error {
	if !isCOSObjectKey(key) {
		return fmt.Errorf("invalid COS object key")
	}
	if err := s.R2ObjectStore.Delete(ctx, key); err != nil {
		return err
	}
	// An issued direct PUT can recreate staging. Keep its receipt; only the
	// fenced expiry worker may forget objects after all capabilities expire.
	return nil
}

func CleanupCOSObjects(ctx context.Context, now time.Time) error {
	if cosObjectStore == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	failedDeletes, failedReceipts := 0, 0
	finish := func(cause error) error {
		if failedDeletes == 0 && failedReceipts == 0 {
			return cause
		}
		return errors.Join(cause, fmt.Errorf("COS cleanup incomplete: deletes=%d receipt_updates=%d", failedDeletes, failedReceipts))
	}
	for {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		var rows []model.COSObjectLease
		if err := model.DB.WithContext(ctx).Where("expires_at < ?", now.Unix()).Order("expires_at ASC").Order("object_key ASC").Limit(100).Find(&rows).Error; err != nil {
			return finish(errors.Join(errors.New("COS cleanup receipt query failed"), ctx.Err()))
		}
		if len(rows) == 0 {
			return finish(nil)
		}
		for _, row := range rows {
			if !isCOSObjectKey(row.ObjectKey) || !cosExpiringKey(row.ObjectKey) {
				return finish(fmt.Errorf("invalid COS cleanup receipt"))
			}
			// The 10-minute delete lease exceeds this worker's two-minute deadline.
			// A second cleanup process cannot delete a freshly recreated same key.
			claimUntil := now.Add(10 * time.Minute).Unix()
			claim := model.DB.WithContext(ctx).Model(&model.COSObjectLease{}).Where("object_key = ? AND state = ? AND expires_at = ?", row.ObjectKey, row.State, row.ExpiresAt).Updates(map[string]any{"state": "deleting", "expires_at": claimUntil})
			if claim.Error != nil {
				return finish(errors.Join(errors.New("COS cleanup receipt claim failed"), ctx.Err()))
			}
			if claim.RowsAffected != 1 {
				continue
			}
			if err := cosObjectStore.R2ObjectStore.Delete(ctx, row.ObjectKey); err != nil {
				failedDeletes++
				continue
			}
			if err := model.DB.WithContext(ctx).Where("object_key = ? AND state = ? AND expires_at = ?", row.ObjectKey, "deleting", claimUntil).Delete(&model.COSObjectLease{}).Error; err != nil {
				failedReceipts++
			}
		}
	}
}

func mediaObjectStoreForKey(key string) ObjectStore {
	if isCOSObjectKey(key) {
		if cosObjectStore == nil {
			return nil
		}
		return cosObjectStore
	}
	return transientObjectStore
}

func BuildImageReceiptStorageKey(id []byte) (string, error) {
	return newMediaObjectKey(ObjectKindImageReceipt, id)
}

func (s *COSObjectStore) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	put, err := s.PresignConstrainedPut(ctx, key, ttl, "", 0)
	return put.URL, err
}

func newMediaObjectKey(kind ObjectKind, id []byte) (string, error) {
	if mediaStorageBackend == mediaStorageBackendCOS {
		return BuildCOSObjectKey(kind, id)
	}
	return BuildOpaqueObjectKey(kind, id)
}
