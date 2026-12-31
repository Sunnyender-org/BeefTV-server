package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"
)

type trackingExternalCopyFakeS3 struct {
	*fakeS3
	mu           sync.Mutex
	copySources  []string
	copyTargets  []string
	deletedKeys  []string
	copyErr      error
	syncObjects  map[string]memoryStoredObject
	failNextCopy error
}

func newTrackingExternalCopyFakeS3(base *fakeS3) *trackingExternalCopyFakeS3 {
	return &trackingExternalCopyFakeS3{
		fakeS3:      base,
		syncObjects: map[string]memoryStoredObject{},
	}
}

func (f *trackingExternalCopyFakeS3) CopyObject(ctx context.Context, in *s3.CopyObjectInput, opts ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	f.mu.Lock()
	src := aws.ToString(in.CopySource)
	dst := aws.ToString(in.Key)
	f.copySources = append(f.copySources, src)
	f.copyTargets = append(f.copyTargets, dst)
	forced := f.copyErr
	if forced == nil && f.failNextCopy != nil {
		forced = f.failNextCopy
		f.failNextCopy = nil
	}
	// If copying from an external bucket (contains sync/blobs/v1/), satisfy from syncObjects.
	if strings.Contains(src, "/sync/blobs/v1/") {
		if forced != nil {
			f.mu.Unlock()
			return nil, forced
		}
		_, key, _ := strings.Cut(src, "/")
		obj, ok := f.syncObjects[key]
		f.mu.Unlock()
		if !ok {
			return nil, &smithy.GenericAPIError{Code: "NoSuchKey", Message: "object not found"}
		}
		f.fakeS3.mu.Lock()
		f.fakeS3.objects[dst] = memoryStoredObject{Body: append([]byte(nil), obj.Body...), ContentType: aws.ToString(in.ContentType)}
		f.fakeS3.mu.Unlock()
		return &s3.CopyObjectOutput{}, nil
	}
	f.mu.Unlock()
	if forced != nil {
		return nil, forced
	}
	return f.fakeS3.CopyObject(ctx, in, opts...)
}

func (f *trackingExternalCopyFakeS3) DeleteObject(ctx context.Context, in *s3.DeleteObjectInput, opts ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	f.mu.Lock()
	f.deletedKeys = append(f.deletedKeys, aws.ToString(in.Key))
	f.mu.Unlock()
	return f.fakeS3.DeleteObject(ctx, in, opts...)
}

func (f *trackingExternalCopyFakeS3) externalCopyCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.copySources {
		if strings.Contains(s, "/sync/blobs/v1/") {
			n++
		}
	}
	return n
}

func (f *trackingExternalCopyFakeS3) lastExternalCopySource() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.copySources) - 1; i >= 0; i-- {
		if strings.Contains(f.copySources[i], "/sync/blobs/v1/") {
			return f.copySources[i]
		}
	}
	return ""
}

func (f *trackingExternalCopyFakeS3) wasDeleted(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.deletedKeys {
		if k == key {
			return true
		}
	}
	return false
}

type syncHandoffFixture struct {
	cosStore  *COSObjectStore
	api       *trackingExternalCopyFakeS3
	syncStore *COSCloudSyncStore
	syncBucket string
	userA     model.User
	userB     model.User
	team      model.BeefTVTeam
}

func setupSyncHandoffFixture(t *testing.T) *syncHandoffFixture {
	t.Helper()
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")
	prevValidate := syncBlobValidateRemote
	syncBlobValidateRemote = func(ctx context.Context, store referenceObjectStore, key string, ticket videoReferenceTicket, endpoint string) (string, error) {
		if endpoint == "" {
			return "", errVideoReferenceUploadUnavailable
		}
		return validateCandidateVideoReference(ctx, store, key, ticket)
	}
	t.Cleanup(func() { syncBlobValidateRemote = prevValidate })
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.COSObjectLease{}))

	// Configure delivery keyring for minting /v1/media/refs/... URLs.
	keyring := &DeliveryKeyring{
		keys:      map[string][]byte{"k1": []byte("0123456789abcdef0123456789abcdef")},
		currentID: "k1",
	}
	prevDelivery := imageDelivery
	imageDelivery = &ImageDelivery{keyring: keyring, deliveryBaseURL: "https://media.example.invalid"}
	t.Cleanup(func() { imageDelivery = prevDelivery })

	prevStore, prevBackend := cosObjectStore, mediaStorageBackend
	baseAPI, signer := newFakeS3(), &fakeCOSSigner{}
	api := newTrackingExternalCopyFakeS3(baseAPI)
	store := newCOSObjectStore(api, signer, "prod-12345678")
	store.region = "ap-guangzhou"
	cosObjectStore, mediaStorageBackend = store, mediaStorageBackendCOS
	t.Cleanup(func() { cosObjectStore, mediaStorageBackend = prevStore, prevBackend })

	syncBucket := "sync-12345678"
	syncStore := NewCOSCloudSyncStoreWithClients(&fakeCloudSyncS3API{objects: map[string]int64{}}, &fakeCloudSyncPresigner{}, syncBucket, DefaultCloudSyncMaxBlobBytes)
	syncStore.region = "ap-guangzhou"
	restoreSync := SetCloudSyncStoreForTest(syncStore, &CloudSyncConfig{
		AccessMode:                  CloudSyncAccessModeOpen,
		DefaultQuotaBytes:           DefaultCloudSyncQuotaBytes,
		DefaultMonthlyDownloadBytes: DefaultCloudSyncMonthlyDownloadBytes,
		MaxBlobBytes:                DefaultCloudSyncMaxBlobBytes,
	})
	t.Cleanup(restoreSync)

	userA := model.User{Id: 101, Username: "alice", DisplayName: "Alice", AffCode: "AFFA", Status: 1}
	userB := model.User{Id: 102, Username: "bob", DisplayName: "Bob", AffCode: "AFFB", Status: 1}
	require.NoError(t, model.DB.Create(&userA).Error)
	require.NoError(t, model.DB.Create(&userB).Error)

	team, _, err := model.CreateBeefTVTeamForAdmin(userA.Id, "Alpha", 5, 30, time.Now())
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.BeefTVTeamMember{}).Where("team_id = ? AND user_id = ?", team.ID, userA.Id).Update("cloud_sync_enabled", true).Error)

	return &syncHandoffFixture{
		cosStore:   store,
		api:        api,
		syncStore:  syncStore,
		syncBucket: syncBucket,
		userA:      userA,
		userB:      userB,
		team:       *team,
	}
}

func (f *syncHandoffFixture) seedReadyBlob(t *testing.T, teamID, ownerUserID int, data []byte, mime string) (string, string) {
	t.Helper()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	space := cloudSyncSpaceContext{TeamID: teamID, OwnerUserID: ownerUserID}
	key := space.objectPrefix() + sha[:2] + "/" + sha
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID:    teamID,
		UserID:    ownerUserID,
		SHA256:    sha,
		ObjectKey: key,
		SizeBytes: int64(len(data)),
		MimeType:  mime,
		Status:    model.CloudSyncBlobStatusReady,
	}).Error)
	f.api.mu.Lock()
	f.api.syncObjects[key] = memoryStoredObject{Body: append([]byte(nil), data...), ContentType: mime}
	f.api.mu.Unlock()
	return sha, key
}

func TestCreateVideoReferenceFromSyncBlobPersonalAndDedupe(t *testing.T) {
	fx := setupSyncHandoffFixture(t)
	pngBytes := tinyPNG(t)
	sha, key := fx.seedReadyBlob(t, 0, fx.userA.Id, pngBytes, "image/png")

	ctx := WithMediaReferencePublicOrigin(context.Background(), "https://beeftv.cn")
	req := VideoReferenceFromSyncBlobRequest{
		Kind:   "image",
		Bytes:  int64(len(pngBytes)),
		SHA256: sha,
		Mime:   "image/png",
	}
	res1, err := CreateVideoReferenceFromSyncBlob(ctx, fx.userA.Id, 77, "", req)
	require.NoError(t, err)
	require.Equal(t, "image", res1.Kind)
	require.Equal(t, "image/png", res1.Mime)
	require.Equal(t, int64(len(pngBytes)), res1.Bytes)
	require.Equal(t, sha, res1.SHA256)
	parsed, err := url.Parse(res1.URL)
	require.NoError(t, err)
	require.Equal(t, "beeftv.cn", parsed.Host)
	require.True(t, strings.HasPrefix(parsed.Path, "/v1/media/refs/"))
	require.Equal(t, 1, fx.api.externalCopyCount())
	require.Equal(t, fx.syncBucket+"/"+key, fx.api.lastExternalCopySource())

	// Zero public egress download quota charged.
	var usageCount int64
	require.NoError(t, model.DB.Model(&model.CloudSyncDownloadUsage{}).Count(&usageCount).Error)
	require.Zero(t, usageCount)

	// Lease extended specifically on the published reference key.
	publishedTicket := videoReferenceTicket{
		COS:     true,
		UserID:  fx.userA.Id,
		TokenID: 77,
		Kind:    "image",
		Bytes:   int64(len(pngBytes)),
		SHA256:  sha256.Sum256(pngBytes),
		Mime:    "image/png",
		Expiry:  videoReferenceNow().UTC().Add(videoReferenceUploadTTL),
	}
	publishedKey, keyErr := referenceObjectKey(true, ObjectKindTransientImage, videoReferencePublishedID(publishedTicket))
	require.NoError(t, keyErr)
	var leaseCount int64
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Where("object_key = ? AND expires_at > ?", publishedKey, time.Now().Add(24*time.Hour).Unix()).Count(&leaseCount).Error)
	require.Equal(t, int64(1), leaseCount)

	// Second call hits fast-path dedupe without invoking external COS copy again.
	res2, err := CreateVideoReferenceFromSyncBlob(ctx, fx.userA.Id, 77, "", req)
	require.NoError(t, err)
	require.Equal(t, res1.SHA256, res2.SHA256)
	require.Equal(t, 1, fx.api.externalCopyCount())
}

func TestCreateVideoReferenceFromSyncBlobTeamSpace(t *testing.T) {
	fx := setupSyncHandoffFixture(t)
	pngBytes := tinyPNG(t)
	sha, key := fx.seedReadyBlob(t, fx.team.ID, 0, pngBytes, "image/png")

	ctx := WithMediaReferencePublicOrigin(context.Background(), "https://beeftv.cn")
	req := VideoReferenceFromSyncBlobRequest{
		Kind:   "image",
		Bytes:  int64(len(pngBytes)),
		SHA256: sha,
		Mime:   "image/png",
	}
	res, err := CreateVideoReferenceFromSyncBlob(ctx, fx.userA.Id, 77, fx.team.PublicID, req)
	require.NoError(t, err)
	require.Equal(t, sha, res.SHA256)
	require.Equal(t, fx.syncBucket+"/"+key, fx.api.lastExternalCopySource())

	// Non-member denied.
	_, err = CreateVideoReferenceFromSyncBlob(ctx, fx.userB.Id, 78, fx.team.PublicID, req)
	require.Error(t, err)
	status, _, _ := VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusForbidden, status)
}

func TestCreateVideoReferenceFromSyncBlobIsolationAndValidation(t *testing.T) {
	fx := setupSyncHandoffFixture(t)
	pngBytes := tinyPNG(t)
	sha, _ := fx.seedReadyBlob(t, 0, fx.userA.Id, pngBytes, "image/png")
	req := VideoReferenceFromSyncBlobRequest{Kind: "image", Bytes: int64(len(pngBytes)), SHA256: sha, Mime: "image/png"}

	// Cross-user isolation -> 404 sync_blob_not_found
	_, err := CreateVideoReferenceFromSyncBlob(context.Background(), fx.userB.Id, 88, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncBlobNotFound)
	status, code, _ := VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusNotFound, status)
	require.Equal(t, "sync_blob_not_found", code)

	// Size mismatch -> 400 video_reference_upload_mismatch
	badSize := req
	badSize.Bytes++
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", badSize)
	require.ErrorIs(t, err, errVideoReferenceUploadMismatch)

	// Oversize -> 400 invalid_request_error
	oversize := req
	oversize.Bytes = VideoReferenceImageMaxBytes + 1
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", oversize)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)

	// Pending (non-ready) blob -> 404
	pendingSHA := makeSHA("pending")
	pendingKey := "sync/blobs/v1/u101/" + pendingSHA[:2] + "/" + pendingSHA
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID: 0, UserID: fx.userA.Id, SHA256: pendingSHA, ObjectKey: pendingKey, SizeBytes: 12, MimeType: "image/png", Status: model.CloudSyncBlobStatusPending,
	}).Error)
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", VideoReferenceFromSyncBlobRequest{
		Kind: "image", Bytes: 12, SHA256: pendingSHA, Mime: "image/png",
	})
	require.ErrorIs(t, err, errVideoReferenceSyncBlobNotFound)

	// Tampered ObjectKey outside space prefix -> 403 sync_access_denied and NO COS copy
	tamperedSHA := makeSHA("tampered")
	tamperedKey := "sync/blobs/v1/u102/" + tamperedSHA[:2] + "/" + tamperedSHA
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID: 0, UserID: fx.userA.Id, SHA256: tamperedSHA, ObjectKey: tamperedKey, SizeBytes: 12, MimeType: "image/png", Status: model.CloudSyncBlobStatusReady,
	}).Error)
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", VideoReferenceFromSyncBlobRequest{
		Kind: "image", Bytes: 12, SHA256: tamperedSHA, Mime: "image/png",
	})
	status, code, _ = VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "sync_access_denied", code)
	require.Zero(t, fx.api.externalCopyCount())

	// ObjectKey sha256 suffix mismatch within same space prefix -> 403 sync_access_denied
	wrongSuffixSHA := makeSHA("wrong-suffix")
	wrongSuffixKey := "sync/blobs/v1/u101/" + pendingSHA[:2] + "/" + pendingSHA
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID: 0, UserID: fx.userA.Id, SHA256: wrongSuffixSHA, ObjectKey: wrongSuffixKey, SizeBytes: 12, MimeType: "image/png", Status: model.CloudSyncBlobStatusReady,
	}).Error)
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", VideoReferenceFromSyncBlobRequest{
		Kind: "image", Bytes: 12, SHA256: wrongSuffixSHA, Mime: "image/png",
	})
	status, code, _ = VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, "sync_access_denied", code)
	require.Zero(t, fx.api.externalCopyCount())
}

func TestCreateVideoReferenceFromSyncBlobUnavailableAndCleanup(t *testing.T) {
	fx := setupSyncHandoffFixture(t)
	pngBytes := tinyPNG(t)
	sha, key := fx.seedReadyBlob(t, 0, fx.userA.Id, pngBytes, "image/png")
	req := VideoReferenceFromSyncBlobRequest{Kind: "image", Bytes: int64(len(pngBytes)), SHA256: sha, Mime: "image/png"}

	// Missing REFERENCE_VALIDATOR_URL fails closed with 503 sync_handoff_unavailable (no in-process media read).
	t.Setenv("REFERENCE_VALIDATOR_URL", "")
	_, err := CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)
	require.Zero(t, fx.api.externalCopyCount())
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")

	// Cross-region mismatch -> 503 sync_handoff_unavailable
	fx.syncStore.region = "ap-shanghai"
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)
	status, code, _ := VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Equal(t, "sync_handoff_unavailable", code)
	fx.syncStore.region = "ap-guangzhou"

	// Non-COS backend -> 503 sync_handoff_unavailable
	mediaStorageBackend = ObjectStorageBackendR2
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)
	mediaStorageBackend = mediaStorageBackendCOS

	// COS AccessDenied -> 503 sync_handoff_unavailable
	fx.api.failNextCopy = &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)

	// COS NoSuchBucket -> 503 sync_handoff_unavailable (NOT 404 sync_blob_not_found)
	fx.api.failNextCopy = &smithy.GenericAPIError{Code: "NoSuchBucket", Message: "bucket missing"}
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)

	// Remote validator unavailable -> 503 sync_handoff_unavailable
	prevValidate := syncBlobValidateRemote
	syncBlobValidateRemote = func(context.Context, referenceObjectStore, string, videoReferenceTicket, string) (string, error) {
		return "", errVideoReferenceUploadUnavailable
	}
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)
	syncBlobValidateRemote = prevValidate

	// Video handoff invokes remote validator and returns video ref URL.
	mp4Bytes := []byte("fake-mp4-content-for-remote-validator")
	mp4SHA, mp4Key := fx.seedReadyBlob(t, 0, fx.userA.Id, mp4Bytes, "video/mp4")
	var seenValidatorKey string
	syncBlobValidateRemote = func(_ context.Context, _ referenceObjectStore, k string, tk videoReferenceTicket, ep string) (string, error) {
		seenValidatorKey = k
		require.Equal(t, "video", tk.Kind)
		require.Equal(t, "https://validator.example.invalid/validate", ep)
		return "video/mp4", nil
	}
	videoRes, err := CreateVideoReferenceFromSyncBlob(WithMediaReferencePublicOrigin(context.Background(), "https://beeftv.cn"), fx.userA.Id, 77, "", VideoReferenceFromSyncBlobRequest{
		Kind: "video", Bytes: int64(len(mp4Bytes)), SHA256: mp4SHA, Mime: "video/mp4",
	})
	require.NoError(t, err)
	require.Equal(t, "video", videoRes.Kind)
	require.Equal(t, "video/mp4", videoRes.Mime)
	require.NotEmpty(t, seenValidatorKey)
	require.Equal(t, fx.syncBucket+"/"+mp4Key, fx.api.lastExternalCopySource())
	syncBlobValidateRemote = prevValidate

	// Missing object in COS -> 404 sync_blob_not_found
	fx.api.mu.Lock()
	delete(fx.api.syncObjects, key)
	fx.api.mu.Unlock()
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncBlobNotFound)

	// Corrupt image bytes fail validator and clean up candidate key
	badData := []byte("not-a-valid-png-bytes-at-all")
	badSHA, _ := fx.seedReadyBlob(t, 0, fx.userA.Id, badData, "image/png")
	_, err = CreateVideoReferenceFromSyncBlob(context.Background(), fx.userA.Id, 77, "", VideoReferenceFromSyncBlobRequest{
		Kind: "image", Bytes: int64(len(badData)), SHA256: badSHA, Mime: "image/png",
	})
	require.Error(t, err)
	status, _, _ = VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusBadRequest, status)
	fx.api.mu.Lock()
	require.NotEmpty(t, fx.api.copyTargets)
	lastCandidate := fx.api.copyTargets[len(fx.api.copyTargets)-1]
	fx.api.mu.Unlock()
	require.True(t, fx.api.wasDeleted(lastCandidate))
}

func TestCreateVideoReferenceFromSyncBlobNilSyncStoreMapsToHandoffUnavailable(t *testing.T) {
	setupSyncHandoffFixture(t)
	restore := SetCloudSyncStoreForTest(nil, nil)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	sum := sha256.Sum256(pngBytes)
	_, err := CreateVideoReferenceFromSyncBlob(context.Background(), 101, 77, "", VideoReferenceFromSyncBlobRequest{
		Kind: "image", Bytes: int64(len(pngBytes)), SHA256: hex.EncodeToString(sum[:]), Mime: "image/png",
	})
	require.Error(t, err)
	status, code, _ := VideoReferenceUploadErrorStatus(err)
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Equal(t, "sync_handoff_unavailable", code)
}

func TestCreateVideoReferenceFromSyncBlobGlobalCrossRegionTransfer(t *testing.T) {
	fx := setupSyncHandoffFixture(t)
	globalStore := &COSCloudSyncStore{
		bucket:      "beeftv-sync-global-1234567890",
		region:      "na-siliconvalley",
		isGlobalCOS: true,
	}
	t.Cleanup(SetGlobalCloudSyncCOSStoreForTest(globalStore))

	pngBytes := tinyPNG(t)
	sum := sha256.Sum256(pngBytes)
	sha := hex.EncodeToString(sum[:])
	key, err := BuildCloudSyncBlobObjectKey(fx.userA.Id, sha)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID:         0,
		UserID:         fx.userA.Id,
		SHA256:         sha,
		ObjectKey:      key,
		SizeBytes:      int64(len(pngBytes)),
		MimeType:       "image/png",
		StorageBackend: model.CloudSyncStorageBackendCOSGlobal,
		Status:         model.CloudSyncBlobStatusReady,
	}).Error)

	req := VideoReferenceFromSyncBlobRequest{Kind: "image", Bytes: int64(len(pngBytes)), SHA256: sha, Mime: "image/png"}

	// Without overseas transfer worker configured, cross-region cos_global fails closed with 503.
	prevDelivery := imageDelivery
	keyring := getImageDelivery().keyring
	noWorker := &ImageDelivery{keyring: keyring}
	imageDelivery = noWorker
	t.Cleanup(func() { imageDelivery = prevDelivery })

	_, err = CreateVideoReferenceFromSyncBlob(WithMediaReferencePublicOrigin(context.Background(), "https://api.beeftv.ai"), fx.userA.Id, 77, "", req)
	require.ErrorIs(t, err, errVideoReferenceSyncHandoffUnavailable)
	require.Zero(t, fx.api.externalCopyCount())

	// With overseas transfer worker configured, cross-region cos_global transfers via hook + remote validator without CopyFromExternalBucket.
	withWorker := &ImageDelivery{keyring: keyring, deliveryBaseURL: "https://media.beeftv.app"}
	imageDelivery = withWorker

	var transferredKey string
	prevTransfer := syncBlobTransferCrossRegion
	prevValidate := syncBlobValidateRemote
	t.Cleanup(func() {
		syncBlobTransferCrossRegion = prevTransfer
		syncBlobValidateRemote = prevValidate
	})
	syncBlobTransferCrossRegion = func(_ context.Context, srcStore CloudSyncBlobStore, srcObjKey string, dst *COSObjectStore, candidateKey string, tk videoReferenceTicket) error {
		require.Equal(t, globalStore, srcStore)
		require.Equal(t, key, srcObjKey)
		require.Equal(t, "image", tk.Kind)
		transferredKey = candidateKey
		_, putErr := dst.Put(context.Background(), candidateKey, strings.NewReader(string(pngBytes)), "image/png")
		return putErr
	}
	syncBlobValidateRemote = func(_ context.Context, _ referenceObjectStore, k string, _ videoReferenceTicket, _ string) (string, error) {
		require.Equal(t, transferredKey, k)
		return "image/png", nil
	}

	res, err := CreateVideoReferenceFromSyncBlob(WithMediaReferencePublicOrigin(context.Background(), "https://api.beeftv.ai"), fx.userA.Id, 77, "", req)
	require.NoError(t, err)
	require.Equal(t, "image", res.Kind)
	require.Equal(t, "image/png", res.Mime)
	require.NotEmpty(t, transferredKey)
	require.Zero(t, fx.api.externalCopyCount())
}
