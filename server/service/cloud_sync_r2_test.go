package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

type headerCaptureCopyAPI struct {
	fakeCloudSyncS3API
	lastCopyHeaders http.Header
}

func (c *headerCaptureCopyAPI) CopyObject(ctx context.Context, in *s3.CopyObjectInput, optFns ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	opts := s3.Options{
		HTTPClient: httpClientFunc(func(req *http.Request) (*http.Response, error) {
			c.lastCopyHeaders = req.Header.Clone()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/xml"}},
				Body:       http.NoBody,
				Request:    req,
			}, nil
		}),
	}
	for _, fn := range optFns {
		fn(&opts)
	}
	// Run CopyObject via a minimal s3.Client that captures outbound headers without network I/O.
	cfg := aws.Config{
		Region:      "auto",
		Credentials: credentials.NewStaticCredentialsProvider("ak", "sk", ""),
		HTTPClient:  opts.HTTPClient,
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://acct123.r2.cloudflarestorage.com")
		o.UsePathStyle = true
		o.APIOptions = append(o.APIOptions, opts.APIOptions...)
	})
	return client.CopyObject(ctx, in)
}

type httpClientFunc func(req *http.Request) (*http.Response, error)

func (f httpClientFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCloudSyncGlobalR2RoutingIsolationAndMixedLifecycle(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	user := model.User{Username: "r2_user", Status: 1, Role: 1}
	require.NoError(t, db.Create(&user).Error)

	cosStore := newMockCloudSyncBlobStore()
	cosStore.SetCIEnabled(true)
	r2Store := newMockCloudSyncBlobStore()
	r2Store.SetCIEnabled(false)

	restoreCOS := SetCloudSyncStoreForTest(cosStore, nil)
	t.Cleanup(restoreCOS)
	restoreR2 := SetGlobalCloudSyncR2StoreForTest(r2Store)
	t.Cleanup(restoreR2)

	sumGlobal := sha256.Sum256([]byte("global-r2-blob"))
	shaGlobal := hex.EncodeToString(sumGlobal[:])
	sumDomestic := sha256.Sum256([]byte("domestic-cos-blob"))
	shaDomestic := hex.EncodeToString(sumDomestic[:])

	globalCtx := WithCloudSyncMarket(context.Background(), SiteMarketGlobal)
	domesticCtx := WithCloudSyncMarket(context.Background(), SiteMarketDomestic)

	// 1. Global market routes upload to R2 and stamps storage_backend="r2".
	globalResp, err := PresignCloudSyncBlobUploadForSpace(globalCtx, user.Id, "", CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: shaGlobal, SizeBytes: 100, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	require.Len(t, globalResp.Items, 1)
	require.False(t, globalResp.Items[0].Exists)

	var globalRow model.CloudSyncBlob
	require.NoError(t, db.Where("user_id = ? AND sha256 = ?", user.Id, shaGlobal).First(&globalRow).Error)
	require.Equal(t, model.CloudSyncStorageBackendR2, globalRow.StorageBackend)

	// 2. Domestic market routes upload to COS and stamps storage_backend="cos".
	domesticResp, err := PresignCloudSyncBlobUploadForSpace(domesticCtx, user.Id, "", CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: shaDomestic, SizeBytes: 200, MimeType: "image/png"}},
	})
	require.NoError(t, err)
	require.Len(t, domesticResp.Items, 1)
	require.False(t, domesticResp.Items[0].Exists)

	var domesticRow model.CloudSyncBlob
	require.NoError(t, db.Where("user_id = ? AND sha256 = ?", user.Id, shaDomestic).First(&domesticRow).Error)
	require.Equal(t, model.CloudSyncStorageBackendCOS, domesticRow.StorageBackend)

	// 3. Mixed COS + R2 confirm checks each blob against its own backing store.
	r2Store.SetObject(globalRow.ObjectKey, 100)
	cosStore.SetObject(domesticRow.ObjectKey, 200)
	confirmResp, err := ConfirmCloudSyncBlobsForSpace(globalCtx, user.Id, "", CloudSyncBlobConfirmRequest{
		SHA256s: []string{shaGlobal, shaDomestic},
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{shaGlobal, shaDomestic}, confirmResp.Confirmed)

	// 4. Mixed download uses each blob's backing store; mode=preview rejects R2 even when COS has CI enabled.
	dlResp, err := PresignCloudSyncBlobDownloadForSpace(globalCtx, user.Id, "", CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{shaGlobal, shaDomestic},
		Mode:    "inline",
	})
	require.NoError(t, err)
	require.Len(t, dlResp.URLs, 2)
	require.Len(t, r2Store.PresignCalls(), 1)
	require.Len(t, cosStore.PresignCalls(), 1)

	_, err = PresignCloudSyncBlobDownloadForSpace(globalCtx, user.Id, "", CloudSyncBlobPresignDownloadRequest{
		SHA256s: []string{shaGlobal},
		Mode:    "preview",
	})
	var syncErr *CloudSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, "preview_not_supported", syncErr.Code)

	// 5. Global R2 rejects server-side COS validator import cleanly with 501.
	_, err = ImportCloudSyncBlobForSpace(globalCtx, user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://example.com/a.png",
	})
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, http.StatusNotImplemented, syncErr.HTTPStatus)
	require.Equal(t, "sync_import_unavailable", syncErr.Code)

	// 6. GC deletes each blob strictly from its owning store.
	now := time.Now().Unix()
	require.NoError(t, db.Model(&model.CloudSyncBlob{}).Where("id IN ?", []int64{globalRow.ID, domesticRow.ID}).Updates(map[string]any{
		"status":     model.CloudSyncBlobStatusDeleting,
		"created_at": now - 10,
	}).Error)
	deleted, failed := tryDrainDeletingCloudSyncBlob(context.Background(), cosStore, globalRow, now)
	require.True(t, deleted)
	require.False(t, failed)
	require.Equal(t, []string{globalRow.ObjectKey}, r2Store.DeletedKeys())
	require.Empty(t, cosStore.DeletedKeys())

	deleted, failed = tryDrainDeletingCloudSyncBlob(context.Background(), cosStore, domesticRow, now)
	require.True(t, deleted)
	require.False(t, failed)
	require.Equal(t, []string{domesticRow.ObjectKey}, cosStore.DeletedKeys())
}

func TestCloudSyncGlobalFallsBackToCOSWhenR2Unset(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	user := model.User{Username: "fallback_user", Status: 1, Role: 1}
	require.NoError(t, db.Create(&user).Error)

	cosStore := newMockCloudSyncBlobStore()
	restoreCOS := SetCloudSyncStoreForTest(cosStore, nil)
	t.Cleanup(restoreCOS)
	restoreR2 := SetGlobalCloudSyncR2StoreForTest(nil)
	t.Cleanup(restoreR2)

	sum := sha256.Sum256([]byte("fallback-to-cos"))
	sha := hex.EncodeToString(sum[:])

	_, err := PresignCloudSyncBlobUploadForSpace(WithCloudSyncMarket(context.Background(), SiteMarketGlobal), user.Id, "", CloudSyncBlobPresignUploadRequest{
		Items: []CloudSyncBlobPresignUploadItemRequest{{SHA256: sha, SizeBytes: 42, MimeType: "image/png"}},
	})
	require.NoError(t, err)

	var row model.CloudSyncBlob
	require.NoError(t, db.Where("user_id = ? AND sha256 = ?", user.Id, sha).First(&row).Error)
	require.Equal(t, model.CloudSyncStorageBackendCOS, row.StorageBackend)
}

func TestInitGlobalCloudSyncR2StorageEnvValidation(t *testing.T) {
	restoreR2 := SetGlobalCloudSyncR2StoreForTest(nil)
	t.Cleanup(restoreR2)

	t.Setenv("SYNC_GLOBAL_R2_BUCKET", "")
	t.Setenv("SYNC_GLOBAL_R2_ACCOUNT_ID", "")
	t.Setenv("SYNC_GLOBAL_R2_ACCESS_KEY_ID", "")
	t.Setenv("SYNC_GLOBAL_R2_SECRET_ACCESS_KEY", "")
	t.Setenv("SYNC_GLOBAL_R2_ACCESS_KEY_ID_FILE", "")
	t.Setenv("SYNC_GLOBAL_R2_SECRET_ACCESS_KEY_FILE", "")
	require.NoError(t, InitGlobalCloudSyncR2Storage(context.Background(), 0))
	require.Nil(t, GetGlobalCloudSyncR2Store())

	// Direct secrets are rejected even when bucket is empty.
	t.Setenv("SYNC_GLOBAL_R2_ACCESS_KEY_ID", "direct-r2-key-disallowed")
	require.Error(t, InitGlobalCloudSyncR2Storage(context.Background(), 0))
	t.Setenv("SYNC_GLOBAL_R2_ACCESS_KEY_ID", "")

	t.Setenv("SYNC_GLOBAL_R2_SECRET_ACCESS_KEY", "direct-r2-secret-disallowed")
	require.Error(t, InitGlobalCloudSyncR2Storage(context.Background(), 0))
	t.Setenv("SYNC_GLOBAL_R2_SECRET_ACCESS_KEY", "")

	akFile := writeRestrictedSecretFileForTest(t, "r2-ak", strings.Repeat("a", 36))
	skFile := writeRestrictedSecretFileForTest(t, "r2-sk", strings.Repeat("b", 36))
	t.Setenv("SYNC_GLOBAL_R2_BUCKET", "beeftv-global-media")
	t.Setenv("SYNC_GLOBAL_R2_ACCOUNT_ID", "0123456789abcdef0123456789abcdef")
	t.Setenv("SYNC_GLOBAL_R2_ACCESS_KEY_ID_FILE", akFile)
	t.Setenv("SYNC_GLOBAL_R2_SECRET_ACCESS_KEY_FILE", skFile)

	require.NoError(t, InitGlobalCloudSyncR2Storage(context.Background(), 1024))
	r2Store, ok := GetGlobalCloudSyncR2Store().(*COSCloudSyncStore)
	require.True(t, ok)
	require.NotNil(t, r2Store)
	require.True(t, r2Store.isR2)
	require.Equal(t, "auto", r2Store.Region())
	require.Equal(t, "beeftv-global-media", r2Store.Bucket())
	require.False(t, r2Store.CIEnabled())
	require.True(t, IsCloudSyncEnabled())

	// PresignPut for R2 must omit Tencent COS x-cos-forbid-overwrite header.
	key, err := BuildCloudSyncBlobObjectKeyForSpace(0, 7, strings.Repeat("a", 64))
	require.NoError(t, err)
	rawURL, headers, err := r2Store.PresignPut(context.Background(), key, "image/png", 128, 10*time.Minute)
	require.NoError(t, err)
	_, hasCOSHeader := headers["x-cos-forbid-overwrite"]
	require.False(t, hasCOSHeader)
	parsed, err := url.Parse(rawURL)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(parsed.Query().Get("X-Amz-SignedHeaders")), "x-cos-forbid-overwrite")
	require.Contains(t, strings.ToLower(parsed.Query().Get("X-Amz-SignedHeaders")), "content-length")
	require.Contains(t, strings.ToLower(parsed.Query().Get("X-Amz-SignedHeaders")), "content-type")
}

func TestR2CopyObjectIfAbsentUsesCloudflareHeader(t *testing.T) {
	api := &headerCaptureCopyAPI{}
	store := NewCOSCloudSyncStoreWithClients(api, nil, "beeftv-global-media", DefaultCloudSyncMaxBlobBytes)
	store.isR2 = true

	srcKey, err := BuildCloudSyncImportTempKey(0, 7)
	require.NoError(t, err)
	dstKey, err := BuildCloudSyncBlobObjectKeyForSpace(0, 7, strings.Repeat("b", 64))
	require.NoError(t, err)

	created, err := store.CopyObjectIfAbsent(context.Background(), srcKey, dstKey, "image/png")
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, "*", api.lastCopyHeaders.Get("cf-copy-destination-if-none-match"))
	require.Empty(t, api.lastCopyHeaders.Get("x-cos-forbid-overwrite"))
}

func TestCreateVideoReferenceFromSyncBlobRejectsR2Blob(t *testing.T) {
	db := setupCloudSyncServiceTestDB(t)
	user := model.User{Username: "handoff_r2_user", Status: 1, Role: 1}
	require.NoError(t, db.Create(&user).Error)

	prevBackend := mediaStorageBackend
	prevCOS := cosObjectStore
	prevValidator := os.Getenv("REFERENCE_VALIDATOR_URL")
	mediaStorageBackend = mediaStorageBackendCOS
	cosObjectStore = &COSObjectStore{R2ObjectStore: &R2ObjectStore{bucket: "media-bucket-123"}, region: "ap-guangzhou"}
	t.Setenv("REFERENCE_VALIDATOR_URL", "http://127.0.0.1:9999")
	t.Cleanup(func() {
		mediaStorageBackend = prevBackend
		cosObjectStore = prevCOS
		_ = os.Setenv("REFERENCE_VALIDATOR_URL", prevValidator)
	})

	cosStore := &COSCloudSyncStore{bucket: "sync-test-12345678", region: "ap-guangzhou"}
	restoreCOS := SetCloudSyncStoreForTest(cosStore, nil)
	t.Cleanup(restoreCOS)

	payload := []byte("r2-video-bytes")
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])
	key, err := BuildCloudSyncBlobObjectKeyForSpace(0, user.Id, sha)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.CloudSyncBlob{
		TeamID:         0,
		UserID:         user.Id,
		UploaderUserID: user.Id,
		SHA256:         sha,
		ObjectKey:      key,
		SizeBytes:      int64(len(payload)),
		MimeType:       "image/png",
		Status:         model.CloudSyncBlobStatusReady,
		StorageBackend: model.CloudSyncStorageBackendR2,
		CreatedAt:      time.Now().Unix(),
		ConfirmedAt:    time.Now().Unix(),
	}).Error)

	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), user.Id, 1, "", VideoReferenceFromSyncBlobRequest{
		Kind:   "image",
		Bytes:  int64(len(payload)),
		SHA256: sha,
		Mime:   "image/png",
	})
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)
}
