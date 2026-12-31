package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	awsmiddleware "github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

const (
	DefaultCloudSyncQuotaBytes            int64 = 1073741824     // 1 GiB
	DefaultCloudSyncMonthlyDownloadBytes  int64 = 5 * 1073741824 // 5 GiB
	DefaultCloudSyncMaxBlobBytes          int64 = 524288000      // 500 MiB
	CloudSyncHardMaxBlobBytes             int64 = 2048 << 20     // 2 GiB runtime ceiling
	DefaultCloudSyncMaxCanvasesPerUser    int64 = 200
	DefaultCloudSyncMaxCanvasJSONBytes    int64 = 256 << 20 // 256 MiB
	DefaultCloudSyncTrashRetentionSeconds int64 = 24 * 3600 // 1 day

	CloudSyncAccessModeOpen      = "open"
	CloudSyncAccessModeAllowlist = "allowlist"
	CloudSyncAccessModeDisabled  = "disabled"

	cloudSyncDefaultPresignTTL = 15 * time.Minute
	cloudSyncMaxPresignTTL     = 7 * 24 * time.Hour
)

var (
	cloudSyncSHA256Regex        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	cloudSyncObjectKeyRegex     = regexp.MustCompile(`^sync/blobs/v1/(?:u[1-9][0-9]*|t[1-9][0-9]*)/([0-9a-f]{2})/([0-9a-f]{64})$`)
	cloudSyncImportTempKeyRegex = regexp.MustCompile(`^sync/import-tmp/v1/(?:u[1-9][0-9]*|t[1-9][0-9]*)/[0-9a-f]{32}$`)
)

// CloudSyncConfig holds runtime limits for BeefTV cloud sync storage.
type CloudSyncConfig struct {
	AccessMode                  string
	DefaultQuotaBytes           int64
	DefaultMonthlyDownloadBytes int64
	MaxBlobBytes                int64
	MaxCanvasesPerUser          int64
	MaxCanvasJSONBytes          int64
	TrashRetentionSeconds       int64
	AllowedUserIDs              map[int]struct{}
}

// EffectiveAccessMode returns the normalized access mode ("open", "allowlist", or "disabled").
func (c CloudSyncConfig) EffectiveAccessMode() string {
	switch strings.ToLower(strings.TrimSpace(c.AccessMode)) {
	case CloudSyncAccessModeDisabled:
		return CloudSyncAccessModeDisabled
	case CloudSyncAccessModeAllowlist:
		return CloudSyncAccessModeAllowlist
	case CloudSyncAccessModeOpen:
		return CloudSyncAccessModeOpen
	default:
		if len(c.AllowedUserIDs) > 0 {
			return CloudSyncAccessModeAllowlist
		}
		return CloudSyncAccessModeOpen
	}
}

// IsUserAllowed reports whether userID may access cloud sync under the current access mode.
func (c CloudSyncConfig) IsUserAllowed(userID int) bool {
	switch c.EffectiveAccessMode() {
	case CloudSyncAccessModeDisabled:
		return false
	case CloudSyncAccessModeAllowlist:
		_, ok := c.AllowedUserIDs[userID]
		return ok
	default:
		return true
	}
}

func cloneUserIDSet(src map[int]struct{}) map[int]struct{} {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[int]struct{}, len(src))
	for id := range src {
		dst[id] = struct{}{}
	}
	return dst
}

func parseUserIDAllowlistEnv(envName string) (map[int]struct{}, error) {
	raw := strings.TrimSpace(os.Getenv(envName))
	if raw == "" {
		return nil, nil
	}
	allowed := make(map[int]struct{})
	for _, part := range strings.Split(raw, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			return nil, fmt.Errorf("%s contains an empty user id entry", envName)
		}
		id, err := strconv.Atoi(token)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("%s must contain comma-separated positive integer user ids", envName)
		}
		allowed[id] = struct{}{}
	}
	return allowed, nil
}

func defaultCloudSyncConfig() CloudSyncConfig {
	return CloudSyncConfig{
		AccessMode:                  CloudSyncAccessModeOpen,
		DefaultQuotaBytes:           DefaultCloudSyncQuotaBytes,
		DefaultMonthlyDownloadBytes: DefaultCloudSyncMonthlyDownloadBytes,
		MaxBlobBytes:                DefaultCloudSyncMaxBlobBytes,
		MaxCanvasesPerUser:          DefaultCloudSyncMaxCanvasesPerUser,
		MaxCanvasJSONBytes:          DefaultCloudSyncMaxCanvasJSONBytes,
		TrashRetentionSeconds:       DefaultCloudSyncTrashRetentionSeconds,
	}
}

func parseUserIDAllowlistCSV(raw string) (map[int]struct{}, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[int]struct{}{}, nil
	}
	allowed := make(map[int]struct{})
	for _, part := range strings.Split(trimmed, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			return nil, errors.New("allowlist contains an empty user id entry")
		}
		id, err := strconv.Atoi(token)
		if err != nil || id <= 0 {
			return nil, errors.New("allowlist must contain comma-separated positive integer user ids")
		}
		allowed[id] = struct{}{}
	}
	return allowed, nil
}

// CloudSyncPresignGetOptions controls client download disposition and optional
// Tencent Cloud Infinite (CI) image/video processing on presigned GET URLs.
type CloudSyncPresignGetOptions struct {
	Disposition  string
	ImageProcess string
	VideoPoster  bool
}

// CloudSyncBlobStore abstracts dedicated object storage operations for cloud
// sync blobs. Media bytes never traverse the Go API process: only presigned
// URLs and metadata checks are issued here.
type CloudSyncBlobStore interface {
	PresignPut(ctx context.Context, objectKey, mimeType string, sizeBytes int64, ttl time.Duration) (url string, headers map[string]string, err error)
	HeadObject(ctx context.Context, objectKey string) (exists bool, sizeBytes int64, err error)
	PresignGet(ctx context.Context, objectKey string, ttl time.Duration) (url string, err error)
	PresignGetWithOptions(ctx context.Context, objectKey string, ttl time.Duration, opts CloudSyncPresignGetOptions) (url string, err error)
	DeleteObject(ctx context.Context, objectKey string) error
	CIEnabled() bool
}

type cloudSyncBlobImportStore interface {
	PresignImportTempPut(ctx context.Context, tempKey string, ttl time.Duration) (string, error)
	HeadImportTempObject(ctx context.Context, tempKey string) (exists bool, sizeBytes int64, contentType string, err error)
	DeleteImportTempObject(ctx context.Context, tempKey string) error
	CopyObjectIfAbsent(ctx context.Context, srcKey, dstKey, mimeType string) (created bool, err error)
}

type cloudSyncS3API interface {
	HeadObject(ctx context.Context, params *s3.HeadObjectInput, optFns ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	DeleteObject(ctx context.Context, params *s3.DeleteObjectInput, optFns ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	CopyObject(ctx context.Context, params *s3.CopyObjectInput, optFns ...func(*s3.Options)) (*s3.CopyObjectOutput, error)
}

type cloudSyncS3Presigner interface {
	PresignPutObject(ctx context.Context, params *s3.PutObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
	PresignGetObject(ctx context.Context, params *s3.GetObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
}

// COSCloudSyncStore implements CloudSyncBlobStore on a dedicated S3-compatible
// bucket (Tencent COS or Cloudflare R2) using AWS SDK v2 S3 SigV4 signing.
type COSCloudSyncStore struct {
	api          cloudSyncS3API
	presigner    cloudSyncS3Presigner
	bucket       string
	region       string
	maxBlobBytes int64
	cdn          *cosCDNSigner
	ciEnabled    bool
	isGlobalCOS  bool
	isR2         bool
}

type cloudSyncMarketContextKey struct{}

// WithCloudSyncMarket records the resolved request site market on ctx so
// cloud-sync upload routing can select global R2 vs domestic COS without
// changing exported service function signatures.
func WithCloudSyncMarket(ctx context.Context, market string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, cloudSyncMarketContextKey{}, strings.TrimSpace(strings.ToLower(market)))
}

// CloudSyncMarketFromContext returns the normalized site market stored on ctx.
func CloudSyncMarketFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	market, _ := ctx.Value(cloudSyncMarketContextKey{}).(string)
	return strings.TrimSpace(strings.ToLower(market))
}

var (
	cloudSyncStoreMu        sync.RWMutex
	cloudSyncStore          CloudSyncBlobStore
	cloudSyncGlobalCOSStore CloudSyncBlobStore
	cloudSyncR2Store        CloudSyncBlobStore
	cloudSyncCfg            = defaultCloudSyncConfig()
)

func parsePositiveInt64Env(envName string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(envName))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", envName)
	}
	return v, nil
}

// InitCloudSyncStorage configures the optional dedicated COS bucket for BeefTV
// Phase B cloud sync. When SYNC_COS_BUCKET is empty, cloud sync stays disabled
// cleanly without blocking server startup, while still rejecting direct secret
// environment variables.
func InitCloudSyncStorage(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, name := range []string{"SYNC_COS_SECRET_ID", "SYNC_COS_SECRET_KEY"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return fmt.Errorf("%s must not be set; provide %s_FILE instead", name, name)
		}
	}
	quotaBytes, err := parsePositiveInt64Env("SYNC_DEFAULT_QUOTA_BYTES", DefaultCloudSyncQuotaBytes)
	if err != nil {
		return err
	}
	maxBlobBytes, err := parsePositiveInt64Env("SYNC_MAX_BLOB_BYTES", DefaultCloudSyncMaxBlobBytes)
	if err != nil {
		return err
	}
	maxCanvases, err := parsePositiveInt64Env("SYNC_MAX_CANVASES_PER_USER", DefaultCloudSyncMaxCanvasesPerUser)
	if err != nil {
		return err
	}
	maxCanvasJSONBytes, err := parsePositiveInt64Env("SYNC_MAX_CANVAS_JSON_BYTES", DefaultCloudSyncMaxCanvasJSONBytes)
	if err != nil {
		return err
	}
	trashRetentionSeconds, err := parsePositiveInt64Env("SYNC_TRASH_RETENTION_SECONDS", DefaultCloudSyncTrashRetentionSeconds)
	if err != nil {
		return err
	}
	allowedUserIDs, err := parseUserIDAllowlistEnv("SYNC_ALLOWED_USER_IDS")
	if err != nil {
		return err
	}
	accessMode := CloudSyncAccessModeOpen
	if len(allowedUserIDs) > 0 {
		accessMode = CloudSyncAccessModeAllowlist
	}
	cfg := CloudSyncConfig{
		AccessMode:                  accessMode,
		DefaultQuotaBytes:           quotaBytes,
		DefaultMonthlyDownloadBytes: DefaultCloudSyncMonthlyDownloadBytes,
		MaxBlobBytes:                maxBlobBytes,
		MaxCanvasesPerUser:          maxCanvases,
		MaxCanvasJSONBytes:          maxCanvasJSONBytes,
		TrashRetentionSeconds:       trashRetentionSeconds,
		AllowedUserIDs:              allowedUserIDs,
	}

	bucket := strings.TrimSpace(os.Getenv("SYNC_COS_BUCKET"))
	if bucket == "" {
		cloudSyncStoreMu.Lock()
		cloudSyncStore = nil
		cloudSyncCfg = cfg
		cloudSyncStoreMu.Unlock()
		if err := InitGlobalCloudSyncCOSStorage(ctx, maxBlobBytes); err != nil {
			return err
		}
		return InitGlobalCloudSyncR2Storage(ctx, maxBlobBytes)
	}

	ciEnabled := false
	if rawCI := strings.TrimSpace(os.Getenv("SYNC_COS_CI_ENABLED")); rawCI != "" {
		parsedCI, ciErr := strconv.ParseBool(rawCI)
		if ciErr != nil {
			return fmt.Errorf("SYNC_COS_CI_ENABLED must be a boolean")
		}
		ciEnabled = parsedCI
	}
	syncCDN, err := loadSyncCOSCDNSignerFromEnv()
	if err != nil {
		return err
	}

	region := strings.TrimSpace(os.Getenv("SYNC_COS_REGION"))
	if !cosVideoBucket.MatchString(bucket) || !cosMainlandRegion.MatchString(region) {
		return fmt.Errorf("SYNC_COS_BUCKET and SYNC_COS_REGION require a valid private bucket and mainland region")
	}

	secretID, err := common.ReadRestrictedSingleLineSecretFile("SYNC_COS_SECRET_ID", "SYNC_COS_SECRET_ID_FILE")
	if err != nil {
		return err
	}
	secretKey, err := common.ReadRestrictedSingleLineSecretFile("SYNC_COS_SECRET_KEY", "SYNC_COS_SECRET_KEY_FILE")
	if err != nil {
		return err
	}

	awsCfg, err := config.LoadDefaultConfig(
		ctx,
		config.WithRegion(region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(secretID, secretKey, "")),
		config.WithHTTPClient(newObjectStoreHTTPClient()),
	)
	if err != nil {
		return fmt.Errorf("cloud sync COS client configuration failed")
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos." + region + ".myqcloud.com")
		o.UsePathStyle = false
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})

	storeCeiling := maxBlobBytes
	if storeCeiling < CloudSyncHardMaxBlobBytes {
		storeCeiling = CloudSyncHardMaxBlobBytes
	}
	store := NewCOSCloudSyncStoreWithClients(client, s3.NewPresignClient(client), bucket, storeCeiling)
	store.region = region
	store.cdn = syncCDN
	store.ciEnabled = ciEnabled
	cloudSyncStoreMu.Lock()
	cloudSyncStore = store
	cloudSyncCfg = cfg
	cloudSyncStoreMu.Unlock()
	common.SysLog(fmt.Sprintf("cloud sync COS storage enabled region=%s default_quota_bytes=%d max_blob_bytes=%d allowlist_count=%d cdn_enabled=%t ci_enabled=%t", region, quotaBytes, maxBlobBytes, len(allowedUserIDs), syncCDN != nil, ciEnabled))
	if err := InitGlobalCloudSyncCOSStorage(ctx, maxBlobBytes); err != nil {
		return err
	}
	return InitGlobalCloudSyncR2Storage(ctx, maxBlobBytes)
}

// InitGlobalCloudSyncCOSStorage configures the optional overseas Tencent Cloud
// COS bucket (e.g. na-siliconvalley or ap-singapore) for global (beeftv.ai /
// api.beeftv.ai) cloud sync blobs and regional MPS/SCF media processing. Direct
// secret env vars are rejected in favor of *_FILE paths.
func InitGlobalCloudSyncCOSStorage(ctx context.Context, maxBlobBytes int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, name := range []string{"SYNC_GLOBAL_COS_SECRET_ID", "SYNC_GLOBAL_COS_SECRET_KEY"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return fmt.Errorf("%s must not be set; provide %s_FILE instead", name, name)
		}
	}
	bucket := strings.TrimSpace(os.Getenv("SYNC_GLOBAL_COS_BUCKET"))
	if bucket == "" {
		cloudSyncStoreMu.Lock()
		cloudSyncGlobalCOSStore = nil
		cloudSyncStoreMu.Unlock()
		return nil
	}
	ciEnabled := false
	if rawCI := strings.TrimSpace(os.Getenv("SYNC_GLOBAL_COS_CI_ENABLED")); rawCI != "" {
		parsedCI, ciErr := strconv.ParseBool(rawCI)
		if ciErr != nil {
			return fmt.Errorf("SYNC_GLOBAL_COS_CI_ENABLED must be a boolean")
		}
		ciEnabled = parsedCI
	}
	region := strings.TrimSpace(os.Getenv("SYNC_GLOBAL_COS_REGION"))
	if !cosVideoBucket.MatchString(bucket) || !cosGlobalRegion.MatchString(region) {
		return fmt.Errorf("SYNC_GLOBAL_COS_BUCKET and SYNC_GLOBAL_COS_REGION require a valid private bucket and overseas Tencent Cloud region")
	}
	secretID, err := common.ReadRestrictedSingleLineSecretFile("SYNC_GLOBAL_COS_SECRET_ID", "SYNC_GLOBAL_COS_SECRET_ID_FILE")
	if err != nil {
		return err
	}
	secretKey, err := common.ReadRestrictedSingleLineSecretFile("SYNC_GLOBAL_COS_SECRET_KEY", "SYNC_GLOBAL_COS_SECRET_KEY_FILE")
	if err != nil {
		return err
	}
	awsCfg, err := config.LoadDefaultConfig(
		ctx,
		config.WithRegion(region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(secretID, secretKey, "")),
		config.WithHTTPClient(newObjectStoreHTTPClient()),
	)
	if err != nil {
		return fmt.Errorf("cloud sync global COS client configuration failed")
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos." + region + ".myqcloud.com")
		o.UsePathStyle = false
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	storeCeiling := maxBlobBytes
	if storeCeiling <= 0 {
		storeCeiling = DefaultCloudSyncMaxBlobBytes
	}
	if storeCeiling < CloudSyncHardMaxBlobBytes {
		storeCeiling = CloudSyncHardMaxBlobBytes
	}
	store := NewCOSCloudSyncStoreWithClients(client, s3.NewPresignClient(client), bucket, storeCeiling)
	store.region = region
	store.isGlobalCOS = true
	store.ciEnabled = ciEnabled
	cloudSyncStoreMu.Lock()
	cloudSyncGlobalCOSStore = store
	cloudSyncStoreMu.Unlock()
	common.SysLog(fmt.Sprintf("cloud sync global COS storage enabled region=%s bucket=%s max_blob_bytes=%d ci_enabled=%t", region, bucket, storeCeiling, ciEnabled))
	return nil
}

// InitGlobalCloudSyncR2Storage configures the optional Cloudflare R2 bucket
// for global (beeftv.ai / api.beeftv.ai) cloud sync blobs. Direct secret env
// vars are rejected in favor of *_FILE paths.
func InitGlobalCloudSyncR2Storage(ctx context.Context, maxBlobBytes int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, name := range []string{"SYNC_GLOBAL_R2_ACCESS_KEY_ID", "SYNC_GLOBAL_R2_SECRET_ACCESS_KEY"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return fmt.Errorf("%s must not be set; provide %s_FILE instead", name, name)
		}
	}
	bucket := strings.TrimSpace(os.Getenv("SYNC_GLOBAL_R2_BUCKET"))
	if bucket == "" {
		cloudSyncStoreMu.Lock()
		cloudSyncR2Store = nil
		cloudSyncStoreMu.Unlock()
		return nil
	}
	accountID := strings.TrimSpace(os.Getenv("SYNC_GLOBAL_R2_ACCOUNT_ID"))
	if accountID == "" {
		return fmt.Errorf("SYNC_GLOBAL_R2_ACCOUNT_ID is required when SYNC_GLOBAL_R2_BUCKET is set")
	}
	if !validR2AccountID(accountID) {
		return fmt.Errorf("SYNC_GLOBAL_R2_ACCOUNT_ID is invalid")
	}
	if err := validateBucketName(bucket); err != nil {
		return fmt.Errorf("SYNC_GLOBAL_R2_BUCKET is invalid: %w", err)
	}
	endpoint, err := canonicalizeR2Endpoint(accountID, strings.TrimSpace(os.Getenv("SYNC_GLOBAL_R2_ENDPOINT")))
	if err != nil {
		return err
	}
	accessKeyID, err := common.ReadRestrictedSingleLineSecretFile("SYNC_GLOBAL_R2_ACCESS_KEY_ID", "SYNC_GLOBAL_R2_ACCESS_KEY_ID_FILE")
	if err != nil {
		return err
	}
	secretAccessKey, err := common.ReadRestrictedSingleLineSecretFile("SYNC_GLOBAL_R2_SECRET_ACCESS_KEY", "SYNC_GLOBAL_R2_SECRET_ACCESS_KEY_FILE")
	if err != nil {
		return err
	}
	awsCfg, err := config.LoadDefaultConfig(
		ctx,
		config.WithRegion("auto"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKeyID, secretAccessKey, "")),
		config.WithHTTPClient(newObjectStoreHTTPClient()),
	)
	if err != nil {
		return fmt.Errorf("cloud sync global R2 client configuration failed")
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
		o.AuthSchemePreference = []string{"sigv4"}
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	storeCeiling := maxBlobBytes
	if storeCeiling <= 0 {
		storeCeiling = DefaultCloudSyncMaxBlobBytes
	}
	if storeCeiling < CloudSyncHardMaxBlobBytes {
		storeCeiling = CloudSyncHardMaxBlobBytes
	}
	store := NewCOSCloudSyncStoreWithClients(client, s3.NewPresignClient(client), bucket, storeCeiling)
	store.region = "auto"
	store.isR2 = true
	cloudSyncStoreMu.Lock()
	cloudSyncR2Store = store
	cloudSyncStoreMu.Unlock()
	common.SysLog(fmt.Sprintf("cloud sync global R2 storage enabled bucket=%s max_blob_bytes=%d", bucket, storeCeiling))
	return nil
}

func NewCOSCloudSyncStoreWithClients(api cloudSyncS3API, presigner cloudSyncS3Presigner, bucket string, maxBlobBytes int64) *COSCloudSyncStore {
	if maxBlobBytes <= 0 {
		maxBlobBytes = DefaultCloudSyncMaxBlobBytes
	}
	return &COSCloudSyncStore{
		api:          api,
		presigner:    presigner,
		bucket:       strings.TrimSpace(bucket),
		maxBlobBytes: maxBlobBytes,
	}
}

func (s *COSCloudSyncStore) Bucket() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.bucket)
}

func (s *COSCloudSyncStore) Region() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.region)
}

func GetCloudSyncBlobStore() CloudSyncBlobStore {
	cloudSyncStoreMu.RLock()
	defer cloudSyncStoreMu.RUnlock()
	return cloudSyncStore
}

func GetGlobalCloudSyncCOSStore() CloudSyncBlobStore {
	cloudSyncStoreMu.RLock()
	defer cloudSyncStoreMu.RUnlock()
	return cloudSyncGlobalCOSStore
}

func SetGlobalCloudSyncCOSStoreForTest(store CloudSyncBlobStore) func() {
	cloudSyncStoreMu.Lock()
	prev := cloudSyncGlobalCOSStore
	cloudSyncGlobalCOSStore = store
	cloudSyncStoreMu.Unlock()
	return func() {
		cloudSyncStoreMu.Lock()
		cloudSyncGlobalCOSStore = prev
		cloudSyncStoreMu.Unlock()
	}
}

func GetGlobalCloudSyncR2Store() CloudSyncBlobStore {
	cloudSyncStoreMu.RLock()
	defer cloudSyncStoreMu.RUnlock()
	return cloudSyncR2Store
}

func SetGlobalCloudSyncR2StoreForTest(store CloudSyncBlobStore) func() {
	cloudSyncStoreMu.Lock()
	prev := cloudSyncR2Store
	cloudSyncR2Store = store
	cloudSyncStoreMu.Unlock()
	return func() {
		cloudSyncStoreMu.Lock()
		cloudSyncR2Store = prev
		cloudSyncStoreMu.Unlock()
	}
}

func normalizeCloudSyncStorageBackend(backend string) string {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case model.CloudSyncStorageBackendCOSGlobal:
		return model.CloudSyncStorageBackendCOSGlobal
	case model.CloudSyncStorageBackendR2:
		return model.CloudSyncStorageBackendR2
	default:
		return model.CloudSyncStorageBackendCOS
	}
}

func cloudSyncStorageBackendName(store CloudSyncBlobStore) string {
	if cs, ok := store.(*COSCloudSyncStore); ok && cs != nil {
		if cs.isGlobalCOS {
			return model.CloudSyncStorageBackendCOSGlobal
		}
		if cs.isR2 {
			return model.CloudSyncStorageBackendR2
		}
	}
	if globalCOS := GetGlobalCloudSyncCOSStore(); globalCOS != nil && store == globalCOS {
		return model.CloudSyncStorageBackendCOSGlobal
	}
	if r2 := GetGlobalCloudSyncR2Store(); r2 != nil && store == r2 {
		return model.CloudSyncStorageBackendR2
	}
	return model.CloudSyncStorageBackendCOS
}

func selectCloudSyncUploadStore(ctx context.Context, fallback CloudSyncBlobStore) (CloudSyncBlobStore, string) {
	if CloudSyncMarketFromContext(ctx) == SiteMarketGlobal {
		if globalCOS := GetGlobalCloudSyncCOSStore(); globalCOS != nil {
			return globalCOS, model.CloudSyncStorageBackendCOSGlobal
		}
		if r2 := GetGlobalCloudSyncR2Store(); r2 != nil {
			return r2, model.CloudSyncStorageBackendR2
		}
	}
	if fallback != nil {
		return fallback, cloudSyncStorageBackendName(fallback)
	}
	return nil, model.CloudSyncStorageBackendCOS
}

func cloudSyncStoreForBackend(backend string, fallback CloudSyncBlobStore) CloudSyncBlobStore {
	switch normalizeCloudSyncStorageBackend(backend) {
	case model.CloudSyncStorageBackendCOSGlobal:
		if globalCOS := GetGlobalCloudSyncCOSStore(); globalCOS != nil {
			return globalCOS
		}
		return nil
	case model.CloudSyncStorageBackendR2:
		if r2 := GetGlobalCloudSyncR2Store(); r2 != nil {
			return r2
		}
		return nil
	default:
		return fallback
	}
}

func GetCloudSyncConfig() CloudSyncConfig {
	cloudSyncStoreMu.RLock()
	cfg := cloudSyncCfg
	cloudSyncStoreMu.RUnlock()

	if cfg.DefaultQuotaBytes <= 0 {
		cfg.DefaultQuotaBytes = DefaultCloudSyncQuotaBytes
	}
	if cfg.DefaultMonthlyDownloadBytes <= 0 {
		cfg.DefaultMonthlyDownloadBytes = DefaultCloudSyncMonthlyDownloadBytes
	}
	if cfg.MaxBlobBytes <= 0 {
		cfg.MaxBlobBytes = DefaultCloudSyncMaxBlobBytes
	}
	if cfg.MaxCanvasesPerUser <= 0 {
		cfg.MaxCanvasesPerUser = DefaultCloudSyncMaxCanvasesPerUser
	}
	if cfg.MaxCanvasJSONBytes <= 0 {
		cfg.MaxCanvasJSONBytes = DefaultCloudSyncMaxCanvasJSONBytes
	}
	if cfg.TrashRetentionSeconds <= 0 {
		cfg.TrashRetentionSeconds = DefaultCloudSyncTrashRetentionSeconds
	}
	cfg.AllowedUserIDs = cloneUserIDSet(cfg.AllowedUserIDs)

	// Overlay live admin runtime options stored in options table (zero restart).
	common.OptionMapRWMutex.RLock()
	if common.OptionMap != nil {
		if rawMode, ok := common.OptionMap[model.CloudSyncAccessModeOptionKey]; ok {
			switch strings.ToLower(strings.TrimSpace(rawMode)) {
			case CloudSyncAccessModeOpen, CloudSyncAccessModeAllowlist, CloudSyncAccessModeDisabled:
				cfg.AccessMode = strings.ToLower(strings.TrimSpace(rawMode))
			}
		}
		if rawAllowlist, ok := common.OptionMap[model.CloudSyncAllowlistOptionKey]; ok {
			if parsed, err := parseUserIDAllowlistCSV(rawAllowlist); err == nil {
				cfg.AllowedUserIDs = parsed
			}
		}
		if rawDays, ok := common.OptionMap[model.CloudSyncTrashRetentionDaysOptionKey]; ok {
			if days, err := strconv.Atoi(strings.TrimSpace(rawDays)); err == nil && days >= 1 && days <= 30 {
				cfg.TrashRetentionSeconds = int64(days) * 86400
			}
		}
		if rawMB, ok := common.OptionMap[model.CloudSyncMaxBlobMBOptionKey]; ok {
			if mb, err := strconv.Atoi(strings.TrimSpace(rawMB)); err == nil && mb >= 10 && mb <= 2048 {
				cfg.MaxBlobBytes = int64(mb) << 20
			}
		}
		if rawCanvases, ok := common.OptionMap[model.CloudSyncMaxCanvasesOptionKey]; ok {
			if n, err := strconv.Atoi(strings.TrimSpace(rawCanvases)); err == nil && n >= 10 && n <= 5000 {
				cfg.MaxCanvasesPerUser = int64(n)
			}
		}
	}
	common.OptionMapRWMutex.RUnlock()

	cfg.AccessMode = cfg.EffectiveAccessMode()
	return cfg
}

func IsCloudSyncEnabled() bool {
	return GetCloudSyncBlobStore() != nil || GetGlobalCloudSyncCOSStore() != nil || GetGlobalCloudSyncR2Store() != nil
}

func SetCloudSyncStoreForTest(store CloudSyncBlobStore, cfg *CloudSyncConfig) func() {
	cloudSyncStoreMu.Lock()
	prevStore := cloudSyncStore
	prevCfg := cloudSyncCfg
	cloudSyncStore = store
	if cfg != nil {
		copied := *cfg
		copied.AllowedUserIDs = cloneUserIDSet(cfg.AllowedUserIDs)
		cloudSyncCfg = copied
	} else {
		cloudSyncCfg = defaultCloudSyncConfig()
	}
	cloudSyncStoreMu.Unlock()
	return func() {
		cloudSyncStoreMu.Lock()
		cloudSyncStore = prevStore
		cloudSyncCfg = prevCfg
		cloudSyncStoreMu.Unlock()
	}
}

func BuildCloudSyncBlobObjectKey(userID int, sha256Hex string) (string, error) {
	return BuildCloudSyncBlobObjectKeyForSpace(0, userID, sha256Hex)
}

func BuildCloudSyncBlobObjectKeyForSpace(teamID, ownerUserID int, sha256Hex string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(sha256Hex))
	if !cloudSyncSHA256Regex.MatchString(normalized) {
		return "", fmt.Errorf("invalid cloud sync sha256")
	}
	if teamID > 0 {
		return fmt.Sprintf("sync/blobs/v1/t%d/%s/%s", teamID, normalized[:2], normalized), nil
	}
	if ownerUserID <= 0 {
		return "", fmt.Errorf("invalid cloud sync user id")
	}
	return fmt.Sprintf("sync/blobs/v1/u%d/%s/%s", ownerUserID, normalized[:2], normalized), nil
}

func expectedCloudSyncObjectPrefix(teamID, ownerUserID int) string {
	if teamID > 0 {
		return fmt.Sprintf("sync/blobs/v1/t%d/", teamID)
	}
	return fmt.Sprintf("sync/blobs/v1/u%d/", ownerUserID)
}

func IsValidCloudSyncObjectKey(objectKey string) bool {
	matches := cloudSyncObjectKeyRegex.FindStringSubmatch(objectKey)
	if len(matches) != 3 {
		return false
	}
	return matches[1] == matches[2][:2]
}

// IsValidCloudSyncImportTempKey validates transient server-side import staging keys.
func IsValidCloudSyncImportTempKey(objectKey string) bool {
	return !strings.Contains(objectKey, "..") && cloudSyncImportTempKeyRegex.MatchString(objectKey)
}

// BuildCloudSyncImportTempKey allocates an opaque transient staging object key
// scoped to the caller's personal or team cloud-sync namespace.
func BuildCloudSyncImportTempKey(teamID, ownerUserID int) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate import temp key: %w", err)
	}
	id := hex.EncodeToString(raw[:])
	if teamID > 0 {
		return fmt.Sprintf("sync/import-tmp/v1/t%d/%s", teamID, id), nil
	}
	if ownerUserID <= 0 {
		return "", fmt.Errorf("invalid cloud sync user id")
	}
	return fmt.Sprintf("sync/import-tmp/v1/u%d/%s", ownerUserID, id), nil
}

func (s *COSCloudSyncStore) PresignImportTempPut(ctx context.Context, tempKey string, ttl time.Duration) (string, error) {
	if s == nil || s.presigner == nil || s.bucket == "" {
		return "", errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncImportTempKey(tempKey) {
		return "", fmt.Errorf("invalid cloud sync import temp key")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	if ttl > 10*time.Minute {
		return "", fmt.Errorf("cloud sync import temp presign ttl exceeds limit")
	}
	req, err := s.presigner.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(tempKey),
	}, func(o *s3.PresignOptions) {
		o.Expires = ttl
		if !s.isR2 {
			o.ClientOptions = append(o.ClientOptions, func(options *s3.Options) {
				options.APIOptions = append(options.APIOptions, func(stack *awsmiddleware.Stack) error {
					return stack.Build.Add(awsmiddleware.BuildMiddlewareFunc("COSForbidOverwrite", func(ctx context.Context, in awsmiddleware.BuildInput, next awsmiddleware.BuildHandler) (awsmiddleware.BuildOutput, awsmiddleware.Metadata, error) {
						in.Request.(*smithyhttp.Request).Header.Set("x-cos-forbid-overwrite", "true")
						return next.HandleBuild(ctx, in)
					}), awsmiddleware.After)
				})
			})
		}
	})
	if err != nil {
		return "", classifyObjectStoreError(err)
	}
	if req == nil || strings.TrimSpace(req.URL) == "" {
		return "", errors.New("cloud sync import temp presign returned empty url")
	}
	signedURL, parseErr := url.Parse(req.URL)
	if parseErr != nil || signedURL.Query().Get("X-Amz-Signature") == "" {
		return "", errors.New("cloud sync import temp presign missing required headers")
	}
	if !s.isR2 {
		forbidSigned := false
		for name, values := range req.SignedHeader {
			if strings.EqualFold(name, "x-cos-forbid-overwrite") && len(values) == 1 && values[0] == "true" {
				forbidSigned = true
			}
		}
		signedHeaders := ";" + strings.ToLower(signedURL.Query().Get("X-Amz-SignedHeaders")) + ";"
		if !forbidSigned || !strings.Contains(signedHeaders, ";x-cos-forbid-overwrite;") {
			return "", errors.New("cloud sync import temp presign missing required headers")
		}
	}
	return req.URL, nil
}

func (s *COSCloudSyncStore) HeadImportTempObject(ctx context.Context, tempKey string) (bool, int64, string, error) {
	if s == nil || s.api == nil || s.bucket == "" {
		return false, 0, "", errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncImportTempKey(tempKey) {
		return false, 0, "", fmt.Errorf("invalid cloud sync import temp key")
	}
	if err := ctx.Err(); err != nil {
		return false, 0, "", err
	}
	out, err := s.api.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(tempKey),
	})
	if err != nil {
		if isCloudSyncObjectNotFound(err) {
			return false, 0, "", nil
		}
		return false, 0, "", classifyObjectStoreError(err)
	}
	var size int64
	var contentType string
	if out != nil {
		size = aws.ToInt64(out.ContentLength)
		contentType = aws.ToString(out.ContentType)
	}
	return true, size, contentType, nil
}

func (s *COSCloudSyncStore) DeleteImportTempObject(ctx context.Context, tempKey string) error {
	if s == nil || s.api == nil || s.bucket == "" {
		return errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncImportTempKey(tempKey) {
		return fmt.Errorf("invalid cloud sync import temp key")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := s.api.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(tempKey),
	})
	if err != nil {
		if isCloudSyncObjectNotFound(err) {
			return nil
		}
		return classifyObjectStoreError(err)
	}
	return nil
}

func (s *COSCloudSyncStore) CopyObjectIfAbsent(ctx context.Context, srcKey, dstKey, mimeType string) (bool, error) {
	if s == nil || s.api == nil || s.bucket == "" {
		return false, errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncObjectKey(dstKey) {
		return false, fmt.Errorf("invalid cloud sync destination object key")
	}
	if !isValidBeefTVMediaOutputKey(srcKey) && !IsValidCloudSyncImportTempKey(srcKey) {
		return false, fmt.Errorf("invalid cloud sync copy source object key")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	cleanMime := strings.TrimSpace(mimeType)
	if cleanMime == "" {
		cleanMime = "application/octet-stream"
	}
	_, err := s.api.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:            aws.String(s.bucket),
		Key:               aws.String(dstKey),
		CopySource:        aws.String(s.bucket + "/" + srcKey),
		ContentType:       aws.String(cleanMime),
		MetadataDirective: types.MetadataDirectiveReplace,
	}, func(o *s3.Options) {
		if s.isR2 {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue("cf-copy-destination-if-none-match", "*"))
		} else {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue("x-cos-forbid-overwrite", "true"))
		}
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "PreconditionFailed" || apiErr.ErrorCode() == "ObjectAlreadyExists" || apiErr.ErrorCode() == "FileAlreadyExists") {
			return false, nil
		}
		var respErr *smithyhttp.ResponseError
		if errors.As(err, &respErr) && (respErr.HTTPStatusCode() == http.StatusConflict || respErr.HTTPStatusCode() == http.StatusPreconditionFailed) {
			return false, nil
		}
		return false, classifyObjectStoreError(err)
	}
	return true, nil
}

func (s *COSCloudSyncStore) PresignPut(ctx context.Context, objectKey, mimeType string, sizeBytes int64, ttl time.Duration) (string, map[string]string, error) {
	if s == nil || s.presigner == nil || s.bucket == "" {
		return "", nil, errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncObjectKey(objectKey) {
		return "", nil, fmt.Errorf("invalid cloud sync object key")
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if sizeBytes <= 0 || sizeBytes > s.maxBlobBytes {
		return "", nil, fmt.Errorf("cloud sync blob size out of range")
	}
	mimeType = strings.TrimSpace(mimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	if strings.ContainsAny(mimeType, "\r\n") || len(mimeType) > 120 {
		return "", nil, fmt.Errorf("invalid cloud sync mime type")
	}
	if ttl <= 0 {
		ttl = cloudSyncDefaultPresignTTL
	}
	if ttl > cloudSyncMaxPresignTTL {
		return "", nil, fmt.Errorf("cloud sync presign ttl exceeds limit")
	}

	input := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(objectKey),
		ContentType:   aws.String(mimeType),
		ContentLength: aws.Int64(sizeBytes),
	}
	req, err := s.presigner.PresignPutObject(ctx, input, func(o *s3.PresignOptions) {
		o.Expires = ttl
		if !s.isR2 {
			o.ClientOptions = append(o.ClientOptions, func(options *s3.Options) {
				options.APIOptions = append(options.APIOptions, func(stack *awsmiddleware.Stack) error {
					return stack.Build.Add(awsmiddleware.BuildMiddlewareFunc("COSForbidOverwrite", func(ctx context.Context, in awsmiddleware.BuildInput, next awsmiddleware.BuildHandler) (awsmiddleware.BuildOutput, awsmiddleware.Metadata, error) {
						in.Request.(*smithyhttp.Request).Header.Set("x-cos-forbid-overwrite", "true")
						return next.HandleBuild(ctx, in)
					}), awsmiddleware.After)
				})
			})
		}
	})
	if err != nil {
		return "", nil, classifyObjectStoreError(err)
	}
	if req == nil || strings.TrimSpace(req.URL) == "" {
		return "", nil, errors.New("cloud sync presigned upload returned empty url")
	}
	signedURL, parseErr := url.Parse(req.URL)
	signedHeaders := ""
	if parseErr == nil {
		signedHeaders = ";" + strings.ToLower(signedURL.Query().Get("X-Amz-SignedHeaders")) + ";"
	}
	if parseErr != nil || signedURL.Query().Get("X-Amz-Signature") == "" ||
		!strings.Contains(signedHeaders, ";content-length;") ||
		!strings.Contains(signedHeaders, ";content-type;") {
		return "", nil, errors.New("cloud sync presigned upload signature missing required headers")
	}
	headers := map[string]string{
		"Content-Type":   mimeType,
		"Content-Length": strconv.FormatInt(sizeBytes, 10),
	}
	if !s.isR2 {
		forbidSigned := false
		for name, values := range req.SignedHeader {
			if strings.EqualFold(name, "x-cos-forbid-overwrite") && len(values) == 1 && values[0] == "true" {
				forbidSigned = true
			}
		}
		if !forbidSigned || !strings.Contains(signedHeaders, ";x-cos-forbid-overwrite;") {
			return "", nil, errors.New("cloud sync presigned upload signature missing required headers")
		}
		headers["x-cos-forbid-overwrite"] = "true"
	}
	return req.URL, headers, nil
}

func (s *COSCloudSyncStore) HeadObject(ctx context.Context, objectKey string) (bool, int64, error) {
	if s == nil || s.api == nil || s.bucket == "" {
		return false, 0, errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncObjectKey(objectKey) {
		return false, 0, fmt.Errorf("invalid cloud sync object key")
	}
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	out, err := s.api.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	})
	if err != nil {
		if isCloudSyncObjectNotFound(err) {
			return false, 0, nil
		}
		return false, 0, classifyObjectStoreError(err)
	}
	var size int64
	if out != nil && out.ContentLength != nil {
		size = *out.ContentLength
	}
	return true, size, nil
}

func (s *COSCloudSyncStore) CIEnabled() bool {
	return s != nil && s.ciEnabled
}

func (s *COSCloudSyncStore) PresignGet(ctx context.Context, objectKey string, ttl time.Duration) (string, error) {
	return s.PresignGetWithOptions(ctx, objectKey, ttl, CloudSyncPresignGetOptions{Disposition: "attachment"})
}

func (s *COSCloudSyncStore) PresignGetWithOptions(ctx context.Context, objectKey string, ttl time.Duration, opts CloudSyncPresignGetOptions) (string, error) {
	if s == nil || s.presigner == nil || s.bucket == "" {
		return "", errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncObjectKey(objectKey) {
		return "", fmt.Errorf("invalid cloud sync object key")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = cloudSyncDefaultPresignTTL
	}
	if ttl > cloudSyncMaxPresignTTL {
		return "", fmt.Errorf("cloud sync presign ttl exceeds limit")
	}
	disposition := strings.ToLower(strings.TrimSpace(opts.Disposition))
	switch disposition {
	case "", "attachment", "inline":
	default:
		return "", fmt.Errorf("invalid cloud sync disposition")
	}
	imageProcess := strings.TrimSpace(opts.ImageProcess)
	if imageProcess != "" {
		if strings.ContainsAny(imageProcess, "\r\n?#&\x00 ") {
			return "", fmt.Errorf("invalid cloud sync image process")
		}
		if !s.ciEnabled {
			imageProcess = ""
		}
	}
	ciQuery := imageProcess
	if ciQuery == "" && opts.VideoPoster && s.ciEnabled {
		ciQuery = cloudSyncVideoPosterProcess
	}

	// Keep attachment downloads on direct COS SigV4 so response-content-disposition
	// is enforced by COS without conflicting with CDN query-param stripping.
	allowCDN := disposition == "" || disposition == "inline"
	if allowCDN && s.cdn != nil {
		if cdnURL, matched, err := s.cdn.Sign(objectKey, ttl); matched {
			if err != nil {
				return "", classifyObjectStoreError(err)
			}
			if ciQuery != "" {
				return cdnURL + "&" + ciQuery, nil
			}
			return cdnURL, nil
		}
	}

	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	}
	if disposition != "" {
		input.ResponseContentDisposition = aws.String(disposition)
	}
	req, err := s.presigner.PresignGetObject(ctx, input, func(o *s3.PresignOptions) {
		o.Expires = ttl
		if ciQuery != "" {
			o.ClientOptions = append(o.ClientOptions, func(options *s3.Options) {
				options.APIOptions = append(options.APIOptions, func(stack *awsmiddleware.Stack) error {
					return stack.Build.Add(awsmiddleware.BuildMiddlewareFunc("COSImageProcessQuery", func(ctx context.Context, in awsmiddleware.BuildInput, next awsmiddleware.BuildHandler) (awsmiddleware.BuildOutput, awsmiddleware.Metadata, error) {
						httpReq := in.Request.(*smithyhttp.Request)
						if httpReq.URL.RawQuery == "" {
							httpReq.URL.RawQuery = ciQuery
						} else {
							httpReq.URL.RawQuery = httpReq.URL.RawQuery + "&" + ciQuery
						}
						return next.HandleBuild(ctx, in)
					}), awsmiddleware.After)
				})
			})
		}
	})
	if err != nil {
		return "", classifyObjectStoreError(err)
	}
	if req == nil || strings.TrimSpace(req.URL) == "" {
		return "", errors.New("cloud sync presigned download returned empty url")
	}
	return req.URL, nil
}

func (s *COSCloudSyncStore) DeleteObject(ctx context.Context, objectKey string) error {
	if s == nil || s.api == nil || s.bucket == "" {
		return errors.New("cloud sync storage is not configured")
	}
	if !IsValidCloudSyncObjectKey(objectKey) {
		return fmt.Errorf("invalid cloud sync object key")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := s.api.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	})
	if err != nil {
		if isCloudSyncObjectNotFound(err) {
			return nil
		}
		return classifyObjectStoreError(err)
	}
	return nil
}

func isCloudSyncObjectNotFound(err error) bool {
	if isObjectNotFound(err) {
		return true
	}
	var respErr *smithyhttp.ResponseError
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound {
		return true
	}
	return false
}
