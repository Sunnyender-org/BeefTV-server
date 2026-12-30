package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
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
)

type cosVideoAPI interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

type cosVideoPresigner interface {
	PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

type COSVideoStore struct {
	api                    cosVideoAPI
	presigner              cosVideoPresigner
	acceleratePutPresigner r2S3PresignAPI
	bucket                 string
	cdn                    *cosCDNSigner
}

var cosVideoStore *COSVideoStore

// ErrCOSVideoObjectMissing indicates a managed COS video object no longer exists
// (for example, expired by bucket lifecycle rules).
var ErrCOSVideoObjectMissing = errors.New("COS video object missing")
var errCOSVideoObjectMissing = ErrCOSVideoObjectMissing

// IsManagedVideoObjectMissing reports whether err indicates that a managed
// video object has expired or been removed from object storage.
func IsManagedVideoObjectMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCOSVideoObjectMissing) || isObjectNotFound(err) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "object not found")
}
var cosVideoBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}-[0-9]{5,20}$`)
var cosMainlandRegion = regexp.MustCompile(`^ap-(beijing|beijing-1|shanghai|guangzhou|chengdu|chongqing|nanjing)$`)
var cosGlobalRegion = regexp.MustCompile(`^(na-(siliconvalley|ashburn)|ap-(singapore|tokyo|seoul|bangkok|jakarta|mumbai|hongkong)|eu-frankfurt|sa-saopaulo)$`)

func isSupportedCOSRegion(region string) bool {
	return cosMainlandRegion.MatchString(region) || cosGlobalRegion.MatchString(region)
}

func initCOSVideoStore(ctx context.Context) error {
	cosVideoStore = nil
	if _, err := parseCOSOverseasPutAccelerateEnv(); err != nil {
		return err
	}
	cdnSigner, err := loadCOSCDNSignerFromEnv()
	if err != nil {
		return err
	}
	for _, name := range []string{"COS_SECRET_ID", "COS_SECRET_KEY"} {
		if os.Getenv(name) != "" {
			return fmt.Errorf("%s must use a restricted secret file", name)
		}
	}
	value := strings.TrimSpace(os.Getenv("COS_VIDEO_DELIVERY_ENABLED"))
	enabled := false
	if value != "" {
		enabled, err = strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("COS_VIDEO_DELIVERY_ENABLED must be a boolean")
		}
	}
	bucket, region := os.Getenv("COS_VIDEO_BUCKET"), os.Getenv("COS_VIDEO_REGION")
	// Keep the client available for cleanup after delivery is switched off.
	if !enabled && bucket == "" {
		return nil
	}

	if !cosVideoBucket.MatchString(bucket) || !cosMainlandRegion.MatchString(region) {
		return fmt.Errorf("COS video delivery requires a valid bucket and mainland region")
	}
	id, err := common.ReadRestrictedSingleLineSecretFile("COS_SECRET_ID", "COS_SECRET_ID_FILE")
	if err != nil {
		return err
	}
	key, err := common.ReadRestrictedSingleLineSecretFile("COS_SECRET_KEY", "COS_SECRET_KEY_FILE")
	if err != nil {
		return err
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(id, key, "")),
		config.WithHTTPClient(newObjectStoreHTTPClient()))
	if err != nil {
		return fmt.Errorf("COS video client configuration failed")
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos." + region + ".myqcloud.com")
		o.UsePathStyle = false
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	store := NewCOSVideoStoreWithClients(client, s3.NewPresignClient(client), bucket)
	store.acceleratePutPresigner = newCOSAcceleratePutPresigner(cfg)
	store.cdn = cdnSigner
	cosVideoStore = store
	return nil
}

func NewCOSVideoStoreWithClients(api cosVideoAPI, presigner cosVideoPresigner, bucket string) *COSVideoStore {
	return &COSVideoStore{api: api, presigner: presigner, bucket: bucket}
}

func SetCOSVideoStoreForTest(store *COSVideoStore) func() {
	previous := cosVideoStore
	cosVideoStore = store
	return func() { cosVideoStore = previous }
}

func (s *COSVideoStore) Head(ctx context.Context, key string) (ObjectMeta, error) {
	meta, _, err := s.headTransferMetadata(ctx, key)
	return meta, err
}

func (s *COSVideoStore) validatedVideoContentType(ctx context.Context, key string) (string, bool, error) {
	meta, err := s.Head(ctx, key)
	if err != nil {
		return "", false, err
	}
	contentType := strings.ToLower(strings.TrimSpace(meta.ContentType))
	if meta.SizeBytes <= 0 || meta.SizeBytes > MaxManagedVideoBytes || (contentType != "" && contentType != "application/octet-stream" && !strings.HasPrefix(contentType, "video/")) {
		return "", false, fmt.Errorf("COS video metadata is invalid")
	}
	if contentType == "" || contentType == "application/octet-stream" {
		return "video/mp4", false, nil
	}
	return contentType, true, nil
}

func (s *COSVideoStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.signedVideoURL(ctx, key, ttl, false)
}

// SignedClientURL returns a CDN Type D URL for client-facing video playback/downloads
// when CDN matches and the COS object already carries an explicit video/* Content-Type.
// Generic/application-octet-stream objects fall back to direct COS SigV4 so COS enforces
// response-content-type=video/mp4. Client CDN deliveries intentionally serve inline
// video/* on the dedicated media origin (matching COSObjectStore and delivery=proxy).
func (s *COSVideoStore) SignedClientURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.signedVideoURL(ctx, key, ttl, true)
}

func (s *COSVideoStore) signedVideoURL(ctx context.Context, key string, ttl time.Duration, allowCDN bool) (string, error) {
	if s == nil {
		return "", fmt.Errorf("COS video storage is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	contentType, explicitVideoMIME, err := s.validatedVideoContentType(ctx, key)
	if err != nil {
		return "", err
	}
	if allowCDN && explicitVideoMIME && s.cdn != nil {
		if cdnURL, matched, err := s.cdn.Sign(key, ttl); matched {
			if err != nil {
				return "", fmt.Errorf("COS video CDN signing failed")
			}
			return cdnURL, nil
		}
	}
	if s.presigner == nil {
		return "", fmt.Errorf("COS video signing failed")
	}
	result, err := s.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), ResponseContentDisposition: aws.String("attachment"), ResponseContentType: aws.String(contentType),
	}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil || result == nil {
		return "", fmt.Errorf("COS video signing failed")
	}
	return result.URL, nil
}

func (s *COSVideoStore) signedClientAudioURL(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("COS audio signing failed")
	}
	normalizedCT := strings.ToLower(strings.TrimSpace(contentType))
	if s.cdn != nil && strings.HasPrefix(normalizedCT, "audio/") {
		if cdnURL, matched, err := s.cdn.Sign(key, ttl); matched {
			if err != nil {
				return "", fmt.Errorf("COS audio CDN signing failed")
			}
			return cdnURL, nil
		}
	}
	if s.presigner == nil {
		return "", fmt.Errorf("COS audio signing failed")
	}
	result, err := s.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), ResponseContentType: aws.String(strings.TrimSpace(contentType)),
	}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil || result == nil {
		return "", fmt.Errorf("COS audio signing failed")
	}
	return result.URL, nil
}

func (s *COSVideoStore) Delete(ctx context.Context, key string) error {
	_, err := s.api.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if isObjectNotFound(err) {
		return nil
	}
	return classifyObjectStoreError(err)
}

// Legacy copies also move at Cloudflare. The API server only reads metadata
// and signs a short-lived source URL; it never downloads the R2 video body.
func (s *COSVideoStore) CopyFromManagedR2(ctx context.Context, key string) error {
	meta, err := ValidateManagedVideoObject(ctx, key)
	if err != nil {
		return err
	}
	source, err := transientObjectStore.SignedURL(ctx, key, managedVideoReadTTL)
	if err != nil {
		return err
	}
	size, err := s.TransferVideo(ctx, &model.VideoDelivery{ObjectKey: key, SourceURL: source})
	if err != nil {
		return err
	}
	if size != meta.SizeBytes {
		return fmt.Errorf("COS copy size mismatch")
	}
	return nil
}

// Put accepts the bounded private spool produced by the video transfer worker.
func (s *COSVideoStore) Put(ctx context.Context, key string, r io.Reader, mime string) (StoredObject, error) {
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindTransientVideo {
		return StoredObject{}, fmt.Errorf("invalid COS video key")
	}
	seeker, ok := r.(io.ReadSeeker)
	if !ok {
		return StoredObject{}, fmt.Errorf("COS upload requires a private seekable spool")
	}
	start, err := seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return StoredObject{}, err
	}
	hash := sha256.New()
	size, err := io.Copy(hash, &contextReader{ctx: ctx, r: io.LimitReader(seeker, MaxManagedVideoBytes+1)})
	if err != nil {
		return StoredObject{}, err
	}
	if size <= 0 || size > MaxManagedVideoBytes {
		return StoredObject{}, fmt.Errorf("invalid COS video size")
	}
	if _, err = seeker.Seek(start, io.SeekStart); err != nil {
		return StoredObject{}, err
	}
	_, err = s.api.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key), Body: seeker, ContentLength: aws.Int64(size), ContentType: aws.String(mime)})
	if err != nil {
		return StoredObject{}, classifyObjectStoreError(err)
	}
	return StoredObject{Key: key, SizeBytes: size, SHA256Hex: fmt.Sprintf("%x", hash.Sum(nil))}, nil
}

func (s *COSVideoStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	api, ok := s.api.(interface {
		GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	})
	if !ok {
		return nil, ObjectMeta{}, fmt.Errorf("COS video read unavailable")
	}
	out, err := api.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, ObjectMeta{}, classifyObjectStoreError(err)
	}
	return out.Body, ObjectMeta{SizeBytes: aws.ToInt64(out.ContentLength), ContentType: aws.ToString(out.ContentType)}, nil
}

func (s *COSVideoStore) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	signer, ok := s.presigner.(interface {
		PresignPutObject(context.Context, *s3.PutObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
	})
	if !ok {
		return "", fmt.Errorf("COS upload signing unavailable")
	}
	result, err := signer.PresignPutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}, func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil {
		return "", fmt.Errorf("COS upload signing failed")
	}
	return result.URL, nil
}
