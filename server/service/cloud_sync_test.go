package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fakeCloudSyncS3API struct {
	mu      sync.Mutex
	objects map[string]int64
	deleted []string
	headErr error
}

func (f *fakeCloudSyncS3API) HeadObject(_ context.Context, in *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.headErr != nil {
		return nil, f.headErr
	}
	size, ok := f.objects[aws.ToString(in.Key)]
	if !ok {
		return nil, &types.NotFound{}
	}
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(size)}, nil
}

func (f *fakeCloudSyncS3API) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := aws.ToString(in.Key)
	delete(f.objects, key)
	f.deleted = append(f.deleted, key)
	return &s3.DeleteObjectOutput{}, nil
}

func (f *fakeCloudSyncS3API) CopyObject(_ context.Context, in *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := aws.ToString(in.CopySource)
	if idx := strings.IndexByte(src, '/'); idx >= 0 {
		src = src[idx+1:]
	}
	size, ok := f.objects[src]
	if !ok {
		return nil, &types.NoSuchKey{}
	}
	dst := aws.ToString(in.Key)
	if _, exists := f.objects[dst]; exists {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "object already exists"}
	}
	f.objects[dst] = size
	return &s3.CopyObjectOutput{}, nil
}

type fakeCloudSyncPresigner struct {
	mu            sync.Mutex
	lastPutInput  *s3.PutObjectInput
	lastPutTTL    time.Duration
	lastGetInput  *s3.GetObjectInput
	lastGetTTL    time.Duration
	putURL        string
	getURL        string
	presignPutErr error
	presignGetErr error
}

func (p *fakeCloudSyncPresigner) PresignPutObject(_ context.Context, in *s3.PutObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.presignPutErr != nil {
		return nil, p.presignPutErr
	}
	opts := &s3.PresignOptions{}
	for _, fn := range optFns {
		fn(opts)
	}
	p.lastPutInput = in
	p.lastPutTTL = opts.Expires
	rawURL := p.putURL
	if rawURL == "" {
		rawURL = "https://sync-bucket.cos.ap-guangzhou.myqcloud.com/" + aws.ToString(in.Key) + "?X-Amz-Signature=deadbeef&X-Amz-SignedHeaders=content-length%3Bcontent-type%3Bhost%3Bx-cos-forbid-overwrite"
	}
	return &v4.PresignedHTTPRequest{
		URL:    rawURL,
		Method: http.MethodPut,
		SignedHeader: http.Header{
			"Content-Length":         {fmt.Sprintf("%d", aws.ToInt64(in.ContentLength))},
			"Content-Type":           {aws.ToString(in.ContentType)},
			"x-cos-forbid-overwrite": {"true"},
		},
	}, nil
}

func (p *fakeCloudSyncPresigner) PresignGetObject(_ context.Context, in *s3.GetObjectInput, optFns ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.presignGetErr != nil {
		return nil, p.presignGetErr
	}
	opts := &s3.PresignOptions{}
	for _, fn := range optFns {
		fn(opts)
	}
	p.lastGetInput = in
	p.lastGetTTL = opts.Expires
	rawURL := p.getURL
	if rawURL == "" {
		rawURL = "https://sync-bucket.cos.ap-guangzhou.myqcloud.com/" + aws.ToString(in.Key) + "?sig=get"
	}
	return &v4.PresignedHTTPRequest{URL: rawURL, Method: http.MethodGet}, nil
}

type mockCloudSyncBlobStore struct {
	mu           sync.Mutex
	objects      map[string]int64
	deleted      []string
	presignCalls []CloudSyncPresignGetOptions
	ciEnabled    bool
}

func newMockCloudSyncBlobStore() *mockCloudSyncBlobStore {
	return &mockCloudSyncBlobStore{objects: map[string]int64{}}
}

func (m *mockCloudSyncBlobStore) SetCIEnabled(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ciEnabled = enabled
}

func (m *mockCloudSyncBlobStore) CIEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ciEnabled
}

func (m *mockCloudSyncBlobStore) SetObject(key string, size int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = size
}

func (m *mockCloudSyncBlobStore) HasObject(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.objects[key]
	return ok
}

func (m *mockCloudSyncBlobStore) DeletedKeys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.deleted))
	copy(out, m.deleted)
	return out
}

func (m *mockCloudSyncBlobStore) PresignCalls() []CloudSyncPresignGetOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]CloudSyncPresignGetOptions, len(m.presignCalls))
	copy(out, m.presignCalls)
	return out
}

func (m *mockCloudSyncBlobStore) PresignPut(_ context.Context, objectKey, mimeType string, sizeBytes int64, _ time.Duration) (string, map[string]string, error) {
	return "https://sync.example.invalid/put/" + objectKey, map[string]string{
		"Content-Type":           mimeType,
		"Content-Length":         fmt.Sprintf("%d", sizeBytes),
		"x-cos-forbid-overwrite": "true",
	}, nil
}

func (m *mockCloudSyncBlobStore) HeadObject(_ context.Context, objectKey string) (bool, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	size, ok := m.objects[objectKey]
	return ok, size, nil
}

func (m *mockCloudSyncBlobStore) PresignGet(ctx context.Context, objectKey string, ttl time.Duration) (string, error) {
	return m.PresignGetWithOptions(ctx, objectKey, ttl, CloudSyncPresignGetOptions{Disposition: "attachment"})
}

func (m *mockCloudSyncBlobStore) PresignGetWithOptions(_ context.Context, objectKey string, _ time.Duration, opts CloudSyncPresignGetOptions) (string, error) {
	m.mu.Lock()
	m.presignCalls = append(m.presignCalls, opts)
	m.mu.Unlock()
	u := "https://sync.example.invalid/get/" + objectKey
	var q []string
	if opts.Disposition != "" {
		q = append(q, "disposition="+url.QueryEscape(opts.Disposition))
	}
	if opts.ImageProcess != "" {
		q = append(q, opts.ImageProcess)
	}
	if len(q) > 0 {
		u += "?" + strings.Join(q, "&")
	}
	return u, nil
}

func (m *mockCloudSyncBlobStore) DeleteObject(_ context.Context, objectKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, objectKey)
	m.deleted = append(m.deleted, objectKey)
	return nil
}

func setupCloudSyncServiceTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB := model.DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	prevPG := common.UsingPostgreSQL
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	if sqlDB, sqlErr := db.DB(); sqlErr == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.CloudSyncBlob{}, &model.CloudSyncCanvas{}, &model.CloudSyncCanvasRevision{}))
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
		common.UsingPostgreSQL = prevPG
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func writeRestrictedSecretFileForTest(t *testing.T, name, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(value+"\n"), 0o600))
	return path
}

func TestInitCloudSyncStorageEnvValidation(t *testing.T) {
	restore := SetCloudSyncStoreForTest(nil, nil)
	t.Cleanup(restore)

	// 1. Empty SYNC_COS_BUCKET disables cleanly without failing startup.
	t.Setenv("SYNC_COS_BUCKET", "")
	t.Setenv("SYNC_COS_REGION", "")
	t.Setenv("SYNC_COS_SECRET_ID", "")
	t.Setenv("SYNC_COS_SECRET_ID_FILE", "")
	t.Setenv("SYNC_COS_SECRET_KEY", "")
	t.Setenv("SYNC_COS_SECRET_KEY_FILE", "")
	t.Setenv("SYNC_DEFAULT_QUOTA_BYTES", "")
	t.Setenv("SYNC_MAX_BLOB_BYTES", "")
	t.Setenv("SYNC_MAX_CANVASES_PER_USER", "")
	t.Setenv("SYNC_MAX_CANVAS_JSON_BYTES", "")
	require.NoError(t, InitCloudSyncStorage(context.Background()))
	require.False(t, IsCloudSyncEnabled())
	cfg := GetCloudSyncConfig()
	require.Equal(t, DefaultCloudSyncQuotaBytes, cfg.DefaultQuotaBytes)
	require.Equal(t, DefaultCloudSyncMaxBlobBytes, cfg.MaxBlobBytes)
	require.Equal(t, DefaultCloudSyncMaxCanvasesPerUser, cfg.MaxCanvasesPerUser)
	require.Equal(t, DefaultCloudSyncMaxCanvasJSONBytes, cfg.MaxCanvasJSONBytes)

	// 1b. Direct secret env vars fail-loud even when SYNC_COS_BUCKET is empty.
	t.Setenv("SYNC_COS_SECRET_ID", "direct-secret-disallowed-value")
	require.Error(t, InitCloudSyncStorage(context.Background()))
	t.Setenv("SYNC_COS_SECRET_ID", "")
	t.Setenv("SYNC_COS_SECRET_KEY", "direct-secret-disallowed-value")
	require.Error(t, InitCloudSyncStorage(context.Background()))
	t.Setenv("SYNC_COS_SECRET_KEY", "")

	// 2. Invalid quota env fails loudly.
	t.Setenv("SYNC_DEFAULT_QUOTA_BYTES", "not-a-number")
	require.Error(t, InitCloudSyncStorage(context.Background()))
	t.Setenv("SYNC_DEFAULT_QUOTA_BYTES", "2097152")
	t.Setenv("SYNC_MAX_BLOB_BYTES", "1048576")
	t.Setenv("SYNC_MAX_CANVASES_PER_USER", "50")
	t.Setenv("SYNC_MAX_CANVAS_JSON_BYTES", "33554432")

	// 3. Invalid bucket or region rejected when SYNC_COS_BUCKET is set.
	t.Setenv("SYNC_COS_BUCKET", "bad_bucket")
	t.Setenv("SYNC_COS_REGION", "ap-guangzhou")
	require.Error(t, InitCloudSyncStorage(context.Background()))

	t.Setenv("SYNC_COS_BUCKET", "sync-example-1234567890")
	t.Setenv("SYNC_COS_REGION", "us-east-1")
	require.Error(t, InitCloudSyncStorage(context.Background()))

	// 4. Restricted secret files succeed and enable storage.
	t.Setenv("SYNC_COS_REGION", "ap-guangzhou")
	idFile := writeRestrictedSecretFileForTest(t, "sync_id", "test-sync-secret-id-0123456789abcdef")
	keyFile := writeRestrictedSecretFileForTest(t, "sync_key", "test-sync-secret-key-0123456789abcdef")
	t.Setenv("SYNC_COS_SECRET_ID_FILE", idFile)
	t.Setenv("SYNC_COS_SECRET_KEY_FILE", keyFile)

	require.NoError(t, InitCloudSyncStorage(context.Background()))
	require.True(t, IsCloudSyncEnabled())
	cfg = GetCloudSyncConfig()
	require.Equal(t, int64(2097152), cfg.DefaultQuotaBytes)
	require.Equal(t, int64(1048576), cfg.MaxBlobBytes)
	require.Equal(t, int64(50), cfg.MaxCanvasesPerUser)
	require.Equal(t, int64(33554432), cfg.MaxCanvasJSONBytes)
}

func TestCOSCloudSyncStorePresignPutUsesActualSigV4Signer(t *testing.T) {
	client := s3.New(s3.Options{
		BaseEndpoint:               aws.String("https://cos.ap-guangzhou.myqcloud.com"),
		Region:                     "ap-guangzhou",
		UsePathStyle:               false,
		AuthSchemePreference:       []string{"sigv4"},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider("test-ak", "test-sk", ""),
	})
	store := NewCOSCloudSyncStoreWithClients(client, s3.NewPresignClient(client), "sync-example-1234567890", 10<<20)

	sha := strings.Repeat("e", 64)
	key, err := BuildCloudSyncBlobObjectKey(7, sha)
	require.NoError(t, err)

	putURL, headers, err := store.PresignPut(context.Background(), key, "image/png", 4096, 15*time.Minute)
	require.NoError(t, err)
	parsedPut, err := url.Parse(putURL)
	require.NoError(t, err)
	signedHeaders := ";" + strings.ToLower(parsedPut.Query().Get("X-Amz-SignedHeaders")) + ";"
	require.NotEmpty(t, parsedPut.Query().Get("X-Amz-Signature"))
	require.Contains(t, signedHeaders, ";content-length;")
	require.Contains(t, signedHeaders, ";content-type;")
	require.Contains(t, signedHeaders, ";x-cos-forbid-overwrite;")
	require.Equal(t, "4096", headers["Content-Length"])
	require.Equal(t, "image/png", headers["Content-Type"])
	require.Equal(t, "true", headers["x-cos-forbid-overwrite"])

	getURL, err := store.PresignGet(context.Background(), key, 10*time.Minute)
	require.NoError(t, err)
	parsedGet, err := url.Parse(getURL)
	require.NoError(t, err)
	require.Equal(t, "attachment", parsedGet.Query().Get("response-content-disposition"))
}

func TestCOSCloudSyncStorePresignConstrainedPutAndHeadAndGet(t *testing.T) {
	api := &fakeCloudSyncS3API{objects: map[string]int64{}}
	presigner := &fakeCloudSyncPresigner{}
	store := NewCOSCloudSyncStoreWithClients(api, presigner, "sync-example-1234567890", 1024)

	sha := strings.Repeat("a", 64)
	key, err := BuildCloudSyncBlobObjectKey(42, sha)
	require.NoError(t, err)
	require.Equal(t, "sync/blobs/v1/u42/aa/"+sha, key)
	require.True(t, IsValidCloudSyncObjectKey(key))
	require.False(t, IsValidCloudSyncObjectKey("sync/blobs/v1/u42/bb/"+sha))
	require.False(t, IsValidCloudSyncObjectKey("sync/blobs/v1/u0/aa/"+sha))

	// Constrained PUT must sign ContentLength, ContentType, and x-cos-forbid-overwrite.
	putURL, headers, err := store.PresignPut(context.Background(), key, "image/webp", 512, 10*time.Minute)
	require.NoError(t, err)
	require.Contains(t, putURL, key)
	require.Equal(t, "image/webp", headers["Content-Type"])
	require.Equal(t, "512", headers["Content-Length"])
	require.Equal(t, "true", headers["x-cos-forbid-overwrite"])
	require.NotNil(t, presigner.lastPutInput)
	require.Equal(t, int64(512), aws.ToInt64(presigner.lastPutInput.ContentLength))
	require.Equal(t, "image/webp", aws.ToString(presigner.lastPutInput.ContentType))
	require.Equal(t, 10*time.Minute, presigner.lastPutTTL)

	// Oversized PUT rejected.
	_, _, err = store.PresignPut(context.Background(), key, "image/webp", 2048, time.Minute)
	require.Error(t, err)

	// HeadObject on missing object returns (false, 0, nil).
	exists, size, err := store.HeadObject(context.Background(), key)
	require.NoError(t, err)
	require.False(t, exists)
	require.Zero(t, size)

	// HeadObject on existing object returns exact size.
	api.objects[key] = 512
	exists, size, err = store.HeadObject(context.Background(), key)
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, int64(512), size)

	// PresignGet signs GET with attachment disposition.
	getURL, err := store.PresignGet(context.Background(), key, 5*time.Minute)
	require.NoError(t, err)
	require.Contains(t, getURL, key)
	require.Equal(t, key, aws.ToString(presigner.lastGetInput.Key))
	require.Equal(t, "attachment", aws.ToString(presigner.lastGetInput.ResponseContentDisposition))
	require.Equal(t, 5*time.Minute, presigner.lastGetTTL)

	// DeleteObject removes object and succeeds idempotently.
	require.NoError(t, store.DeleteObject(context.Background(), key))
	require.NoError(t, store.DeleteObject(context.Background(), key))
}

func TestCloudSyncPendingQuotaExpirySweepAndAutoPromote(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes: 1000,
		MaxBlobBytes:      1000,
	})
	t.Cleanup(restoreStore)

	now := time.Unix(1_700_000_000, 0)
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	t.Cleanup(restoreNow)

	sha1 := strings.Repeat("1", 64)
	sha2 := strings.Repeat("2", 64)
	sha3 := strings.Repeat("3", 64)

	// 1. Disallowed active web MIME types rejected; valid media/SVG types accepted.
	_, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha1, SizeBytes: 700, MimeType: "text/html"}},
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)

	resp, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha1, SizeBytes: 700, MimeType: "image/svg+xml; charset=utf-8"}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(700), resp.PendingBytes)
	require.Equal(t, "image/svg+xml", resp.Items[0].MimeType)
	require.Equal(t, "true", resp.Items[0].Headers["x-cos-forbid-overwrite"])

	// 2. Unexpired pending row rejects changing size_bytes.
	_, err = PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha1, SizeBytes: 650, MimeType: "image/svg+xml"}},
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Equal(t, "sync_blob_size_mismatch", syncErr.Code)

	// 3. Retrying same unexpired pending sha1 refreshes without double-counting quota.
	resp, err = PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha1, SizeBytes: 700, MimeType: "image/svg+xml"}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(700), resp.PendingBytes)

	// 4. Requesting another 400 bytes within the 1-hour pending window exceeds 1000 quota -> 413.
	_, err = PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha2, SizeBytes: 400, MimeType: "image/png"}},
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, "sync_quota_exceeded", syncErr.Code)

	// 5. Simulate abandoned upload left on COS past the 1-hour window:
	//    sweep deletes COS object + expired pending DB row, freeing quota for re-presign!
	key1 := resp.Items[0].ObjectKey
	mockStore.SetObject(key1, 700)
	now = now.Add(time.Hour + time.Second)
	resp, err = PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha2, SizeBytes: 400, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(400), resp.PendingBytes)
	require.False(t, mockStore.HasObject(key1), "expired pending blob must be deleted from COS during sweep")
	var expiredCount int64
	require.NoError(t, db.Model(&model.CloudSyncBlob{}).Where("user_id = ? AND sha256 = ?", 1, sha1).Count(&expiredCount).Error)
	require.Zero(t, expiredCount, "expired pending DB row must be deleted during sweep")

	// 6. Crash-before-confirm recovery: sha2 uploaded to COS with exact size,
	//    client retries presign-upload -> auto-promotes pending -> ready and returns exists: true!
	key2 := resp.Items[0].ObjectKey
	mockStore.SetObject(key2, 400)
	promoteResp, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha2, SizeBytes: 400, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	require.True(t, promoteResp.Items[0].Exists)
	require.Empty(t, promoteResp.Items[0].UploadURL)
	require.Equal(t, int64(400), promoteResp.UsedBytes)

	// 7. Existing pending blob with mismatched COS size -> deletes corrupt COS object before re-signing.
	resp3, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha3, SizeBytes: 300, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	key3 := resp3.Items[0].ObjectKey
	mockStore.SetObject(key3, 123) // corrupt/partial size
	retry3, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha3, SizeBytes: 300, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	require.False(t, retry3.Items[0].Exists)
	require.False(t, mockStore.HasObject(key3), "corrupt pending COS object must be deleted before re-signing")
}

func TestCloudSyncCanvasLimitsAndSQLiteQuotaSerialization(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes:  1000,
		MaxBlobBytes:       1000,
		MaxCanvasesPerUser: 2,
		MaxCanvasJSONBytes: 120,
	})
	t.Cleanup(restoreStore)

	// 1. SQLite per-user mutex serializes concurrent quota presigns (quota=1000, 5 workers x 400 bytes -> at most 2 succeed, 3 get 413).
	const workers = 5
	errs := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			<-start
			sha := fmt.Sprintf("%064x", i+10)
			_, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
				Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha, SizeBytes: 400, MimeType: "image/png"}},
			})
			errs <- err
		}()
	}
	close(start)
	okCount, quotaCount := 0, 0
	for i := 0; i < workers; i++ {
		err := <-errs
		if err == nil {
			okCount++
			continue
		}
		var syncErr *CloudSyncError
		require.True(t, errors.As(err, &syncErr), "expected CloudSyncError, got %v", err)
		require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
		require.Equal(t, "sync_quota_exceeded", syncErr.Code)
		quotaCount++
	}
	require.Equal(t, 2, okCount)
	require.Equal(t, 3, quotaCount)

	// 2. Canvas JSON budget enforcement (budget=120 bytes).
	_, err := PutCloudSyncCanvas(context.Background(), 1, "c_1", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "C1", PayloadJSON: `{"data":"1234567890123456789012345678901234567890"}`, // 53 + 2 + 2 = 57 bytes
	})
	require.NoError(t, err)
	_, err = PutCloudSyncCanvas(context.Background(), 1, "c_2", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "C2", PayloadJSON: `{"data":"123456789012345678901234567890123456789012345678901234567890"}`, // 73 + 2 + 2 = 77 bytes -> total 134 > 120
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, "sync_canvas_budget_exceeded", syncErr.Code)

	// Small c_2 succeeds (hits MaxCanvasesPerUser=2).
	_, err = PutCloudSyncCanvas(context.Background(), 1, "c_2", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "C2", PayloadJSON: `{"ok":true}`,
	})
	require.NoError(t, err)

	// 3. MaxCanvasesPerUser cap enforcement (3rd active canvas rejected with 413 sync_canvas_limit_exceeded).
	_, err = PutCloudSyncCanvas(context.Background(), 1, "c_3", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "C3", PayloadJSON: `{}`,
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, "sync_canvas_limit_exceeded", syncErr.Code)
}

func TestCloudSyncContentHashAndConcurrentCreateConflict(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes: 10 << 20,
		MaxBlobBytes:      5 << 20,
	})
	t.Cleanup(restoreStore)

	// Verify exact canonical content hash formula.
	title := "分镜 01"
	payload := `{"nodes":[{"id":"n1"}]}`
	drawings := `[{"id":"d1"}]`
	manifest := `[]`
	expectedRaw := title + "\n" + payload + "\n" + drawings + "\n" + manifest
	sum := sha256.Sum256([]byte(expectedRaw))
	expectedHash := hex.EncodeToString(sum[:])

	created, err := PutCloudSyncCanvas(context.Background(), 1, "canvas_hash_test", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        title,
		DeviceName:   "Mac Studio",
		PayloadJSON:  payload,
		DrawingsJSON: drawings,
		Resources:    []json.RawMessage{},
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), created.CloudRevision)
	require.Equal(t, expectedHash, created.ContentHash)
	require.Equal(t, "Alice", created.LastEditorName)

	// Concurrent updates racing on base_revision=1: exactly one wins, others get 409 Conflict (never 500).
	const workers = 4
	results := make(chan error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			<-start
			_, putErr := PutCloudSyncCanvas(context.Background(), 1, "canvas_hash_test", CloudSyncPutCanvasRequest{
				BaseRevision: 1,
				Title:        fmt.Sprintf("Race %d", i),
				DeviceName:   fmt.Sprintf("Device-%d", i),
				PayloadJSON:  fmt.Sprintf(`{"winner":%d}`, i),
			})
			results <- putErr
		}()
	}
	close(start)

	wins := 0
	conflicts := 0
	for i := 0; i < workers; i++ {
		err := <-results
		if err == nil {
			wins++
			continue
		}
		var syncErr *CloudSyncError
		require.True(t, errors.As(err, &syncErr), "expected CloudSyncError, got %v", err)
		require.Equal(t, http.StatusConflict, syncErr.HTTPStatus)
		require.Equal(t, "sync_revision_conflict", syncErr.Code)
		conflicts++
	}
	require.Equal(t, 1, wins)
	require.Equal(t, workers-1, conflicts)
}

func TestCloudSyncBetaAllowlist(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "beta1", DisplayName: "Beta 1", AffCode: "beta1", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "beta2", DisplayName: "Beta 2", AffCode: "beta2", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 3, Username: "public3", DisplayName: "Public 3", AffCode: "pub3", Status: common.UserStatusEnabled}).Error)

	// Invalid env syntax fails fast at startup.
	t.Setenv("SYNC_COS_BUCKET", "")
	for _, bad := range []string{"abc", "1,0", "1,-2", "1,,2"} {
		t.Setenv("SYNC_ALLOWED_USER_IDS", bad)
		require.Error(t, InitCloudSyncStorage(context.Background()), "expected error for %q", bad)
	}
	t.Setenv("SYNC_ALLOWED_USER_IDS", "1, 2")
	require.NoError(t, InitCloudSyncStorage(context.Background()))
	require.True(t, GetCloudSyncConfig().IsUserAllowed(1))
	require.True(t, GetCloudSyncConfig().IsUserAllowed(2))
	require.False(t, GetCloudSyncConfig().IsUserAllowed(3))

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes: 10 << 20,
		MaxBlobBytes:      5 << 20,
		AllowedUserIDs:    map[int]struct{}{1: {}, 2: {}},
	})
	t.Cleanup(restoreStore)

	// Allowlisted users succeed.
	st1, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.True(t, st1.Enabled)
	_, err = PutCloudSyncCanvas(context.Background(), 1, "beta_canvas", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "Beta", PayloadJSON: `{}`,
	})
	require.NoError(t, err)

	// Non-allowlisted users see enabled=false on /status and 403 sync_beta_restricted on data APIs.
	st3, err := GetCloudSyncStatus(context.Background(), 3)
	require.NoError(t, err)
	require.False(t, st3.Enabled)

	_, err = ListCloudSyncCanvases(context.Background(), 3, false, 0, "", 20)
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	require.Equal(t, "sync_beta_restricted", syncErr.Code)

	_, err = PutCloudSyncCanvas(context.Background(), 3, "blocked_canvas", CloudSyncPutCanvasRequest{
		BaseRevision: 0, Title: "Blocked", PayloadJSON: `{}`,
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	require.Equal(t, "sync_beta_restricted", syncErr.Code)

	// Empty allowlist opens access to all users.
	restoreAll := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes: 10 << 20,
		MaxBlobBytes:      5 << 20,
	})
	defer restoreAll()
	st3All, err := GetCloudSyncStatus(context.Background(), 3)
	require.NoError(t, err)
	require.True(t, st3All.Enabled)
}

func cloudSyncStrPtr(s string) *string {
	return &s
}

func TestCloudSyncResolveFolderMeta(t *testing.T) {
	// 1. Modern client: explicit fields trimmed and take precedence over payload.
	id, name, err := resolveCloudSyncFolderMetaForPut(
		cloudSyncStrPtr("  proj_explicit  "),
		cloudSyncStrPtr("  显式项目  "),
		[]byte(`{"folderId":"proj_old","libraryFolder":{"id":"proj_old","name":"旧项目"}}`),
		nil,
	)
	require.NoError(t, err)
	require.Equal(t, "proj_explicit", id)
	require.Equal(t, "显式项目", name)

	// 2. Modern client: explicit empty folder_id ungroups and NEVER falls back to payload or existing.
	liveExisting := &model.CloudSyncCanvas{FolderID: "proj_live", FolderName: "线上项目", Deleted: false}
	id, name, err = resolveCloudSyncFolderMetaForPut(
		cloudSyncStrPtr(""),
		cloudSyncStrPtr("不应保留的旧名"),
		[]byte(`{"folderId":"proj_stale","libraryFolder":{"id":"proj_stale","name":"过期项目"}}`),
		liveExisting,
	)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	// 3. Modern client: overlong explicit folder_id returns 400 invalid_request.
	_, _, err = resolveCloudSyncFolderMetaForPut(cloudSyncStrPtr(strings.Repeat("f", 81)), nil, []byte(`{}`), nil)
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Equal(t, "invalid_request", syncErr.Code)

	// 4. Modern client: explicit folder_id + empty/nil folder_name falls back to libraryFolder.name when ID matches or is empty.
	id, name, err = resolveCloudSyncFolderMetaForPut(cloudSyncStrPtr("proj_a"), nil, []byte(`{"libraryFolder":{"id":"proj_a","name":"项目 A"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "proj_a", id)
	require.Equal(t, "项目 A", name)

	id, name, err = resolveCloudSyncFolderMetaForPut(cloudSyncStrPtr("proj_a"), cloudSyncStrPtr(""), []byte(`{"libraryFolder":{"name":"匿名 ID 项目"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "proj_a", id)
	require.Equal(t, "匿名 ID 项目", name)

	// 5. Modern client: explicit folder_id + empty folder_name ignores mismatched libraryFolder.id.
	id, name, err = resolveCloudSyncFolderMetaForPut(cloudSyncStrPtr("proj_b"), nil, []byte(`{"libraryFolder":{"id":"proj_a","name":"旧项目名"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "proj_b", id)
	require.Equal(t, "", name)

	// 6. Legacy client (reqFolderID == nil): fallback from payload folderId + libraryFolder.name.
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"folderId":"proj_v294","libraryFolder":{"id":"proj_v294","name":"短剧第一季"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "proj_v294", id)
	require.Equal(t, "短剧第一季", name)

	// 7. Legacy client: fallback from libraryFolder.id ONLY when payload folderId key is omitted.
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"libraryFolder":{"id":"proj_lib_only","name":"仅 LibraryFolder"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "proj_lib_only", id)
	require.Equal(t, "仅 LibraryFolder", name)

	// 8. Legacy client on brand-new canvas: explicit payload "folderId": "" or null NEVER resurrects stale libraryFolder.
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"folderId":"","libraryFolder":{"id":"proj_1","name":"旧项目"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"folderId":null,"libraryFolder":{"id":"proj_1","name":"旧项目"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	// 9. Legacy client on already-grouped live canvas with empty payload folderId + stale libraryFolder preserves existing grouping.
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"folderId":"","libraryFolder":{"id":"proj_stale","name":"过期项目"}}`), liveExisting)
	require.NoError(t, err)
	require.Equal(t, "proj_live", id)
	require.Equal(t, "线上项目", name)

	// 10. Legacy client reviving soft-deleted canvas with no payload folder does NOT resurrect deleted folder.
	deletedExisting := &model.CloudSyncCanvas{FolderID: "proj_deleted", FolderName: "已删除项目", Deleted: true}
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"nodes":[]}`), deletedExisting)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	// 11. Empty final folderID forces folderName to empty even if reqFolderName or libraryFolder.name is present.
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, cloudSyncStrPtr("孤立项目名"), []byte(`{"nodes":[]}`), nil)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, []byte(`{"libraryFolder":{"name":"无 ID 项目"}}`), nil)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	// 12. Non-object JSON payload handled safely without panic or stray values.
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, cloudSyncStrPtr("ignored"), []byte(`["not","an","object"]`), nil)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	// 13. Overlong payload fallback folderId (>80 bytes) is dropped cleanly (never truncated into a forged prefix ID).
	longID := strings.Repeat("目", 30)   // 90 UTF-8 bytes
	longName := strings.Repeat("画", 90) // 270 UTF-8 bytes
	overlongPayload, err := json.Marshal(map[string]any{
		"folderId": longID,
		"libraryFolder": map[string]any{
			"id":   longID,
			"name": longName,
		},
	})
	require.NoError(t, err)
	id, name, err = resolveCloudSyncFolderMetaForPut(nil, nil, overlongPayload, nil)
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.Equal(t, "", name)

	// 14. Overlong folderName (>240 UTF-8 bytes) is cleanly truncated on UTF-8 rune boundaries.
	id, name, err = resolveCloudSyncFolderMetaForPut(cloudSyncStrPtr("proj_utf8"), cloudSyncStrPtr(longName), []byte(`{}`), nil)
	require.NoError(t, err)
	require.Equal(t, "proj_utf8", id)
	require.LessOrEqual(t, len(name), cloudSyncMaxFolderNameBytes)
	require.True(t, utf8.ValidString(name))
	require.Equal(t, strings.Repeat("画", 80), name) // 240 bytes
}

func TestCloudSyncCanvasProjectFolderPersistenceLifecycle(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		DefaultQuotaBytes: 10 << 20,
		MaxBlobBytes:      5 << 20,
	})
	t.Cleanup(restoreStore)

	ctx := context.Background()

	// 1. Explicit folder_id exceeding 80 UTF-8 bytes returns 400 invalid_request.
	_, err := PutCloudSyncCanvas(ctx, 1, "c_bad_folder", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Too Long Folder ID",
		FolderID:     cloudSyncStrPtr(strings.Repeat("f", 81)),
		FolderName:   cloudSyncStrPtr("Valid Name"),
		PayloadJSON:  `{}`,
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Equal(t, "invalid_request", syncErr.Code)

	// 2. Explicit folder_id + folder_name persisted and returned by Put / Get / List.
	put1, err := PutCloudSyncCanvas(ctx, 1, "c_explicit", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Episode 1",
		FolderID:     cloudSyncStrPtr("  folder_alpha  "),
		FolderName:   cloudSyncStrPtr("  第一季项目  "),
		PayloadJSON:  `{"nodes":[]}`,
	})
	require.NoError(t, err)
	require.Equal(t, "folder_alpha", put1.FolderID)
	require.Equal(t, "第一季项目", put1.FolderName)

	got1, err := GetCloudSyncCanvas(ctx, 1, "c_explicit", false)
	require.NoError(t, err)
	require.Equal(t, "folder_alpha", got1.FolderID)
	require.Equal(t, "第一季项目", got1.FolderName)

	list1, err := ListCloudSyncCanvases(ctx, 1, false, 0, "", 20)
	require.NoError(t, err)
	require.Len(t, list1.Items, 1)
	require.Equal(t, "folder_alpha", list1.Items[0].FolderID)
	require.Equal(t, "第一季项目", list1.Items[0].FolderName)

	// 3. Fallback extraction from payload_json (folderId + libraryFolder.name) when explicit fields are omitted.
	putFallback, err := PutCloudSyncCanvas(ctx, 1, "c_fallback", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Legacy Client Canvas",
		PayloadJSON:  `{"folderId":"folder_legacy","libraryFolder":{"id":"folder_legacy","name":"旧版客户端项目"}}`,
	})
	require.NoError(t, err)
	require.Equal(t, "folder_legacy", putFallback.FolderID)
	require.Equal(t, "旧版客户端项目", putFallback.FolderName)

	gotFallback, err := GetCloudSyncCanvas(ctx, 1, "c_fallback", false)
	require.NoError(t, err)
	require.Equal(t, "folder_legacy", gotFallback.FolderID)
	require.Equal(t, "旧版客户端项目", gotFallback.FolderName)

	list2, err := ListCloudSyncCanvases(ctx, 1, false, 0, "", 20)
	require.NoError(t, err)
	byID := map[string]CloudSyncCanvasSummary{}
	for _, item := range list2.Items {
		byID[item.CanvasID] = item
	}
	require.Equal(t, "folder_legacy", byID["c_fallback"].FolderID)
	require.Equal(t, "旧版客户端项目", byID["c_fallback"].FolderName)

	// 4. Reassigning canvas to a different project updates both folder_id and folder_name.
	putReassigned, err := PutCloudSyncCanvas(ctx, 1, "c_explicit", CloudSyncPutCanvasRequest{
		BaseRevision: 1,
		Title:        "Episode 1",
		FolderID:     cloudSyncStrPtr("folder_beta"),
		FolderName:   cloudSyncStrPtr("第二季项目"),
		PayloadJSON:  `{"folderId":"folder_beta","libraryFolder":{"id":"folder_beta","name":"第二季项目"}}`,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), putReassigned.CloudRevision)
	require.Equal(t, "folder_beta", putReassigned.FolderID)
	require.Equal(t, "第二季项目", putReassigned.FolderName)

	gotReassigned, err := GetCloudSyncCanvas(ctx, 1, "c_explicit", false)
	require.NoError(t, err)
	require.Equal(t, "folder_beta", gotReassigned.FolderID)
	require.Equal(t, "第二季项目", gotReassigned.FolderName)

	// 4b. Legacy v2.9.4 update (FolderID == nil) on an already-grouped live canvas with payload "folderId": "" + stale libraryFolder preserves existing grouping.
	putLegacyPreserve, err := PutCloudSyncCanvas(ctx, 1, "c_explicit", CloudSyncPutCanvasRequest{
		BaseRevision: 2,
		Title:        "Episode 1 (v2.9.4 edit)",
		PayloadJSON:  `{"folderId":"","libraryFolder":{"id":"folder_stale","name":"过期项目"},"nodes":[{"id":"n1"}]}`,
	})
	require.NoError(t, err)
	require.Equal(t, int64(3), putLegacyPreserve.CloudRevision)
	require.Equal(t, "folder_beta", putLegacyPreserve.FolderID)
	require.Equal(t, "第二季项目", putLegacyPreserve.FolderName)

	// 5. Explicit ungrouping (FolderID = ptr("")) clears both folder_id and folder_name even when stale libraryFolder is present in payload_json.
	putUngrouped, err := PutCloudSyncCanvas(ctx, 1, "c_explicit", CloudSyncPutCanvasRequest{
		BaseRevision: 3,
		Title:        "Episode 1",
		FolderID:     cloudSyncStrPtr(""),
		FolderName:   cloudSyncStrPtr("不应保留的旧名"),
		PayloadJSON:  `{"folderId":"folder_beta","libraryFolder":{"id":"folder_beta","name":"第二季项目"}}`,
	})
	require.NoError(t, err)
	require.Equal(t, int64(4), putUngrouped.CloudRevision)
	require.Empty(t, putUngrouped.FolderID)
	require.Empty(t, putUngrouped.FolderName)

	gotUngrouped, err := GetCloudSyncCanvas(ctx, 1, "c_explicit", false)
	require.NoError(t, err)
	require.Empty(t, gotUngrouped.FolderID)
	require.Empty(t, gotUngrouped.FolderName)

	listUngrouped, err := ListCloudSyncCanvases(ctx, 1, false, 0, "", 20)
	require.NoError(t, err)
	for _, item := range listUngrouped.Items {
		if item.CanvasID == "c_explicit" {
			require.Empty(t, item.FolderID)
			require.Empty(t, item.FolderName)
		}
	}

	// 5b. Brand-new legacy canvas with explicit empty payload folderId + stale libraryFolder stays ungrouped.
	putStaleNew, err := PutCloudSyncCanvas(ctx, 1, "c_stale_new", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Stale New",
		PayloadJSON:  `{"folderId":"","libraryFolder":{"id":"proj_1","name":"旧项目"}}`,
	})
	require.NoError(t, err)
	require.Empty(t, putStaleNew.FolderID)
	require.Empty(t, putStaleNew.FolderName)

	// 5c. Overlong payload fallback folderId (>80 bytes) is dropped cleanly (not truncated into a forged ID).
	overlongID := strings.Repeat("p", 85)
	putOverlongFallback, err := PutCloudSyncCanvas(ctx, 1, "c_overlong_fallback", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Overlong Fallback",
		PayloadJSON:  fmt.Sprintf(`{"folderId":%q,"libraryFolder":{"id":%q,"name":"超长项目"}}`, overlongID, overlongID),
	})
	require.NoError(t, err)
	require.Empty(t, putOverlongFallback.FolderID)
	require.Empty(t, putOverlongFallback.FolderName)

	// 6. Soft-delete and revive stores the new folder_id + folder_name.
	delResp, err := DeleteCloudSyncCanvas(ctx, 1, "c_fallback", nil, "MacBook")
	require.NoError(t, err)
	require.True(t, delResp.Deleted)

	revived, err := PutCloudSyncCanvas(ctx, 1, "c_fallback", CloudSyncPutCanvasRequest{
		BaseRevision: 0,
		Title:        "Revived Canvas",
		FolderID:     cloudSyncStrPtr("folder_revived"),
		FolderName:   cloudSyncStrPtr("复活后的项目"),
		PayloadJSON:  `{"nodes":[{"id":"n2"}]}`,
	})
	require.NoError(t, err)
	require.False(t, revived.Deleted)
	require.Equal(t, "folder_revived", revived.FolderID)
	require.Equal(t, "复活后的项目", revived.FolderName)

	gotRevived, err := GetCloudSyncCanvas(ctx, 1, "c_fallback", false)
	require.NoError(t, err)
	require.Equal(t, "folder_revived", gotRevived.FolderID)
	require.Equal(t, "复活后的项目", gotRevived.FolderName)

	listAfterRevive, err := ListCloudSyncCanvases(ctx, 1, false, 0, "", 20)
	require.NoError(t, err)
	foundRevived := false
	for _, item := range listAfterRevive.Items {
		if item.CanvasID == "c_fallback" {
			foundRevived = true
			require.Equal(t, "folder_revived", item.FolderID)
			require.Equal(t, "复活后的项目", item.FolderName)
		}
	}
	require.True(t, foundRevived)
}

func TestCloudSyncPresignDownloadModesQuotaAndWebEntitlement(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
	))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "alice", DisplayName: "Alice", Status: common.UserStatusEnabled}).Error)

	mockStore := newMockCloudSyncBlobStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:                  CloudSyncAccessModeOpen,
		DefaultQuotaBytes:           10 << 20,
		DefaultMonthlyDownloadBytes: 1000,
		MaxBlobBytes:                5 << 20,
		MaxCanvasesPerUser:          200,
		MaxCanvasJSONBytes:          16 << 20,
		TrashRetentionSeconds:       86400,
	})
	t.Cleanup(restoreStore)

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	t.Cleanup(SetCloudSyncNowForTest(func() time.Time { return now }))

	// Adjust Free plan download limit to 1000 bytes for quota testing.
	dlLimit := int64(1000)
	_, err := model.UpdateBeefTVMembershipPlan(model.BeefTVPlanFree, model.BeefTVPlanUpdateInput{
		MonthlyDownloadBytes: &dlLimit,
	})
	require.NoError(t, err)

	// Upload + confirm a raster image (600 bytes), a video (400 bytes), and an unsupported raster-like MIME (image/svg+xml, 200 bytes).
	imgSHA := strings.Repeat("1", 64)
	vidSHA := strings.Repeat("2", 64)
	svgSHA := strings.Repeat("3", 64)
	upResp, err := PresignCloudSyncBlobUpload(context.Background(), 1, CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{
			{SHA256: imgSHA, SizeBytes: 600, MimeType: "image/png"},
			{SHA256: vidSHA, SizeBytes: 400, MimeType: "video/mp4"},
			{SHA256: svgSHA, SizeBytes: 200, MimeType: "image/svg+xml"},
		},
	})
	require.NoError(t, err)
	for _, item := range upResp.Items {
		mockStore.SetObject(item.ObjectKey, item.SizeBytes)
	}
	_, err = ConfirmCloudSyncBlobs(context.Background(), 1, CloudSyncBlobConfirmRequest{SHA256s: []string{imgSHA, vidSHA, svgSHA}})
	require.NoError(t, err)

	// 1. Free user status exposes web_access_enabled=false and monthly_cloud_export_minutes=0
	// while web access is disabled, and exposes the 10-minute default once Free web access is enabled.
	stFree, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.False(t, stFree.WebAccessEnabled)
	require.Zero(t, stFree.MonthlyCloudExportMinutes)

	enableFreeWeb := true
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanFree, model.BeefTVPlanUpdateInput{
		WebAccessEnabled: &enableFreeWeb,
	})
	require.NoError(t, err)
	stFreeWeb, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.True(t, stFreeWeb.WebAccessEnabled)
	require.Equal(t, 10, stFreeWeb.MonthlyCloudExportMinutes)
	disableFreeWeb := false
	_, err = model.UpdateBeefTVMembershipPlan(model.BeefTVPlanFree, model.BeefTVPlanUpdateInput{
		WebAccessEnabled: &disableFreeWeb,
	})
	require.NoError(t, err)

	// 2. Invalid mode returns 400 invalid_request.
	_, err = PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{imgSHA},
		Mode:    "unknown_mode",
	})
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Equal(t, "invalid_request", syncErr.Code)

	// 2b. mode=preview rejects with 400 preview_not_supported when store CI is disabled (even for raster image).
	_, err = PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{imgSHA},
		Mode:    "preview",
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Equal(t, "preview_not_supported", syncErr.Code)

	// Enable CI thumbnail support on the mock store for remaining preview tests.
	mockStore.SetCIEnabled(true)

	// 2c. mode=preview rejects non-raster (video/mp4), unsupported image MIME (image/svg+xml),
	// and mixed batches without charging download quota.
	for _, badBatch := range [][]string{{vidSHA}, {svgSHA}, {imgSHA, vidSHA}} {
		_, err = PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
			SHA256s: badBatch,
			Mode:    "preview",
		})
		require.ErrorAs(t, err, &syncErr)
		require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
		require.Equal(t, "preview_not_supported", syncErr.Code)
	}

	// 3. Default / attachment mode uses disposition=attachment and charges monthly download quota (600 bytes).
	dlAttach, err := PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{imgSHA},
	})
	require.NoError(t, err)
	require.Equal(t, int64(600), dlAttach.MonthlyDownloadUsedBytes)
	require.Equal(t, int64(1000), dlAttach.MonthlyDownloadLimitBytes)
	calls := mockStore.PresignCalls()
	require.Len(t, calls, 1)
	require.Equal(t, "attachment", calls[0].Disposition)
	require.Empty(t, calls[0].ImageProcess)

	// 4. Inline mode uses disposition=inline and STILL charges monthly download quota (600 + 400 = 1000 bytes).
	dlInline, err := PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{vidSHA},
		Mode:    "inline",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1000), dlInline.MonthlyDownloadUsedBytes)
	calls = mockStore.PresignCalls()
	require.Len(t, calls, 2)
	require.Equal(t, "inline", calls[1].Disposition)
	require.Empty(t, calls[1].ImageProcess)

	// 5. Inline / attachment at quota ceiling fails with 429, while mode="preview" for raster images
	// MUST NOT reserve quota and succeeds with CI thumbnail transform!
	_, err = PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{imgSHA},
		Mode:    "inline",
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusTooManyRequests, syncErr.HTTPStatus)
	require.Equal(t, "sync_download_quota_exceeded", syncErr.Code)

	dlPreview, err := PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{imgSHA},
		Mode:    "preview",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1000), dlPreview.MonthlyDownloadUsedBytes)
	require.Equal(t, int64(1000), dlPreview.MonthlyDownloadLimitBytes)
	calls = mockStore.PresignCalls()
	require.Len(t, calls, 4)
	require.Equal(t, "inline", calls[3].Disposition)
	require.Equal(t, cloudSyncPreviewImageProcess, calls[3].ImageProcess)

	// 5b. mode="poster" succeeds for videos without charging quota and rejects images.
	_, err = PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{imgSHA},
		Mode:    "poster",
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Equal(t, "poster_not_supported", syncErr.Code)

	dlPoster, err := PresignCloudSyncBlobDownload(context.Background(), 1, CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{vidSHA},
		Mode:    "poster",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1000), dlPoster.MonthlyDownloadUsedBytes)
	calls = mockStore.PresignCalls()
	require.Len(t, calls, 5)
	require.Equal(t, "inline", calls[4].Disposition)
	require.True(t, calls[4].VideoPoster)
	require.Empty(t, calls[4].ImageProcess)

	// 6. Grant Pro -> status exposes web_access_enabled=true and monthly_cloud_export_minutes=60.
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       1,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, now)
	require.NoError(t, err)
	stPro, err := GetCloudSyncStatus(context.Background(), 1)
	require.NoError(t, err)
	require.True(t, stPro.WebAccessEnabled)
	require.Equal(t, 60, stPro.MonthlyCloudExportMinutes)
}
