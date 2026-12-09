package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fakeCOSSigner struct {
	fakeS3Presigner
	getKey string
	getTTL time.Duration
}

func (f *fakeCOSSigner) PresignGetObject(ctx context.Context, in *s3.GetObjectInput, options ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	settings := s3.PresignOptions{}
	for _, option := range options {
		option(&settings)
	}
	f.getKey, f.getTTL = aws.ToString(in.Key), settings.Expires
	return &v4.PresignedHTTPRequest{URL: "https://private.cos.example.invalid/" + f.getKey + "?signature=test", Method: "GET"}, nil
}

func setupCOSObjectFixture(t *testing.T) (*COSObjectStore, *fakeS3, *fakeCOSSigner) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "cos.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.COSObjectLease{}))
	oldDB, oldStore, oldBackend := model.DB, cosObjectStore, mediaStorageBackend
	model.DB = db
	api, signer := newFakeS3(), &fakeCOSSigner{}
	store := newCOSObjectStore(api, signer, "private-12345678")
	cosObjectStore, mediaStorageBackend = store, mediaStorageBackendCOS
	t.Cleanup(func() { model.DB, cosObjectStore, mediaStorageBackend = oldDB, oldStore, oldBackend })
	return store, api, signer
}

func TestCOSObjectKindsRoundTripAndLease(t *testing.T) {
	store, _, signer := setupCOSObjectFixture(t)
	ctx := context.Background()
	for _, kind := range []ObjectKind{ObjectKindTransientImage, ObjectKindTransientImageJob, ObjectKindTransientVideo, ObjectKindArtifactImage, ObjectKindArtifactFile, ObjectKindImageReceipt, ObjectKindSkillPackage} {
		key, err := BuildCOSObjectKey(kind, bytes.Repeat([]byte{byte(kind)}, 16))
		require.NoError(t, err)
		parsedKind, _, err := ParseObjectKey(key)
		require.NoError(t, err)
		require.Equal(t, kind, parsedKind)
		stored, err := store.Put(ctx, key, strings.NewReader("abcdefgh"), "image/png")
		require.NoError(t, err)
		require.Equal(t, int64(8), stored.SizeBytes)
		reader, meta, err := store.Get(ctx, key)
		require.NoError(t, err)
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
		require.Equal(t, "abcdefgh", string(data))
		require.Equal(t, int64(8), meta.SizeBytes)
		part, meta, err := store.GetRange(ctx, key, 2, 3)
		require.NoError(t, err)
		require.Equal(t, "cde", string(part))
		require.Equal(t, int64(8), meta.SizeBytes)
		_, err = store.SignedURL(ctx, key, 73*time.Hour)
		require.NoError(t, err)
		require.Equal(t, key, signer.getKey)
		require.Equal(t, 73*time.Hour, signer.getTTL)
		_, err = store.SignedURL(ctx, key, 8*24*time.Hour)
		require.Error(t, err)
		require.NoError(t, store.Delete(ctx, key))
	}
	// Direct PUT receipts remain collectible after explicit staging deletion.
	require.NoError(t, CleanupCOSObjects(ctx, time.Now().Add(8*24*time.Hour)))
	var count int64
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCOSReferenceTicketsPreserveR2AndImmutableComplete(t *testing.T) {
	cosStore, cosAPI, _ := setupCOSObjectFixture(t)
	legacy, r2API, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyPNG(t)
	mediaStorageBackend = ObjectStorageBackendR2
	old := mustCreateImageUpload(t, 7, 9, data)
	require.NoError(t, simulateSignedPut(r2API, old, data))
	mediaStorageBackend = mediaStorageBackendCOS
	session := mustCreateImageUpload(t, 7, 9, data)
	ticket, err := decodeVideoReferenceTicket(legacy.keyring, session.Ticket)
	require.NoError(t, err)
	require.True(t, ticket.COS)
	staging, err := BuildCOSObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	_, err = cosAPI.PutObject(context.Background(), &s3.PutObjectInput{Key: aws.String(staging), Body: bytes.NewReader(data), ContentType: aws.String("image/png")})
	require.NoError(t, err)
	_, err = CompleteVideoReferenceUpload(context.Background(), 8, 9, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 10, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket+"x")
	require.Error(t, err)
	result, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, sha256Hex(data), result.SHA256)
	require.True(t, strings.HasPrefix(result.URL, "https://beeftv.cn"+PrivateMediaReferencePathPrefix))
	resolvedCOS, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 7, result.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.Contains(t, resolvedCOS, ".cos.example.invalid/")
	require.InDelta(t, 24*time.Hour.Seconds(), time.Until(result.ExpiresAt).Seconds(), 2)
	published, err := BuildCOSObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	// The client can rewrite staging but cannot rewrite the validated published snapshot.
	_, err = cosAPI.PutObject(context.Background(), &s3.PutObjectInput{Key: aws.String(staging), Body: strings.NewReader("malicious"), ContentType: aws.String("image/png")})
	require.NoError(t, err)
	mediaStorageBackend = ObjectStorageBackendR2 // rollout rollback does not reinterpret the ticket.
	again, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, result.URL, again.URL)
	reader, _, err := cosStore.Get(context.Background(), published)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	reader.Close()
	require.Equal(t, data, got)
	oldResult, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, old.Ticket)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(oldResult.URL, "https://beeftv.cn"+PrivateMediaReferencePathPrefix))
	resolvedR2, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 7, oldResult.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.Contains(t, resolvedR2, "images.example.invalid")
	created, err := cosStore.CopyIfAbsent(context.Background(), published, published, "image/png")
	require.NoError(t, err)
	require.False(t, created)
	cosAPI.copyErr = &smithy.GenericAPIError{Code: "FileAlreadyExists", Message: "native COS duplicate"}
	created, err = cosStore.CopyIfAbsent(context.Background(), published, published, "image/png")
	require.NoError(t, err)
	require.False(t, created)
}

func TestCOSCleanupFencesSignaturesAndRetriesDeletes(t *testing.T) {
	store, api, signer := setupCOSObjectFixture(t)
	ctx := context.Background()
	key, err := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{1}, 16))
	require.NoError(t, err)
	_, err = store.Put(ctx, key, strings.NewReader("private"), "image/png")
	require.NoError(t, err)
	// Renewal wins before the cleanup CAS: a stale expired snapshot cannot delete it.
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Where("object_key = ?", key).Update("expires_at", time.Now().Add(-time.Hour).Unix()).Error)
	_, err = store.SignedURL(ctx, key, 73*time.Hour)
	require.NoError(t, err)
	require.NoError(t, CleanupCOSObjects(ctx, time.Now()))
	_, err = store.Head(ctx, key)
	require.NoError(t, err)
	// Cleanup wins first: even a failed deletion permanently blocks another signer.
	api.deleteErr = errors.New("cloud unavailable")
	require.Error(t, CleanupCOSObjects(ctx, time.Now().Add(8*24*time.Hour)))
	previousGet := signer.getKey
	signer.getKey = ""
	_, err = store.SignedURL(ctx, key, time.Hour)
	require.Error(t, err)
	require.Empty(t, signer.getKey)
	signer.getKey = previousGet
	var lease model.COSObjectLease
	require.NoError(t, model.DB.First(&lease, "object_key = ?", key).Error)
	require.Equal(t, "deleting", lease.State)
	api.deleteErr = nil
	require.NoError(t, CleanupCOSObjects(ctx, time.Now().Add(8*24*time.Hour+11*time.Minute)))
	_, err = store.Head(ctx, key)
	require.Error(t, err)
	var count int64
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCOSImageTokensAndLocalReceiptsSurviveModeSwitch(t *testing.T) {
	cosStore, _, _ := setupCOSObjectFixture(t)
	legacy, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	local := NewLocalObjectStore(t.TempDir())
	router := &HybridObjectStore{local: local, r2: legacy, cos: cosStore, receiptWrites: local}
	data := tinyPNG(t)
	oldDelivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{Mode: ImageDeliveryModeR2Redirect, Store: legacy, Keyring: legacy.keyring, DeliveryBaseURL: "https://images.example.invalid"})
	oldToken, _, err := oldDelivery.CacheTransient(deliveryNamespaceOpenAIImage, ObjectKindTransientImage, data, "image/png", nil)
	require.NoError(t, err)
	d := NewImageDeliveryForTest(ImageDeliveryTestConfig{Mode: ImageDeliveryModeCOSRedirect, Store: router, Keyring: legacy.keyring})
	oldBytes, _, _, err := d.LookupBytes(oldToken)
	require.NoError(t, err)
	require.Equal(t, data, oldBytes)
	token, handled, err := d.CacheTransient(deliveryNamespaceOpenAIImage, ObjectKindTransientImage, data, "image/png", nil)
	require.NoError(t, err)
	require.True(t, handled)
	claims, err := DecodeProxyV2Token(legacy.keyring, token)
	require.NoError(t, err)
	require.True(t, claims.COS)
	d.mode = ImageDeliveryModeR2Redirect
	url, err := d.RedirectProxyToken(token)
	require.NoError(t, err)
	require.Contains(t, url, ".cos.example.invalid/")
	got, mime, handled, err := d.LookupBytes(token)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, data, got)
	require.Equal(t, "image/png", mime)
	t.Cleanup(SetImageDeliveryForTest(d))
	t.Cleanup(SetObjectStorageBackendForTest(ObjectStorageBackendCOS))
	t.Cleanup(SetArtifactObjectStoreForTest(router))
	payload := managedSyncImageToken(context.Background(), token)
	require.NotNil(t, payload)
	require.True(t, isCOSObjectKey(payload.managedKey))
	auditKey, _ := BuildCOSObjectKey(ObjectKindArtifactImage, bytes.Repeat([]byte{6}, 16))
	_, copiedMeta, err := copyR2MediaArtifact(context.Background(), artifactMediaStore(auditKey), payload.managedKey, auditKey, MaxArtifactUploadFileSize)
	require.NoError(t, err)
	require.Equal(t, int64(len(data)), copiedMeta.SizeBytes)
	id := bytes.Repeat([]byte{8}, 16)
	oldKey, _ := BuildOpaqueObjectKey(ObjectKindImageReceipt, id)
	_, err = local.Put(context.Background(), oldKey, strings.NewReader("original response"), "application/json")
	require.NoError(t, err)
	newKey, _ := BuildImageReceiptStorageKey(id)
	require.True(t, isCOSObjectKey(newKey))
	_, err = router.Put(context.Background(), newKey, strings.NewReader("new response"), "application/json")
	require.NoError(t, err)
	for key, want := range map[string]string{oldKey: "original response", newKey: "new response"} {
		reader, _, err := router.Get(context.Background(), key)
		require.NoError(t, err)
		body, err := io.ReadAll(reader)
		reader.Close()
		require.NoError(t, err)
		require.Equal(t, want, string(body))
	}
	r2Receipt, _ := BuildOpaqueObjectKey(ObjectKindImageReceipt, bytes.Repeat([]byte{7}, 16))
	_, err = legacy.Put(context.Background(), r2Receipt, strings.NewReader("historical R2 receipt"), "application/json")
	require.NoError(t, err)
	reader, _, err := router.Get(context.Background(), r2Receipt)
	require.NoError(t, err)
	body, err := io.ReadAll(reader)
	reader.Close()
	require.NoError(t, err)
	require.Equal(t, "historical R2 receipt", string(body))
	require.NoError(t, router.Delete(context.Background(), r2Receipt))
	_, _, err = legacy.Get(context.Background(), r2Receipt)
	require.Error(t, err)
}

type blockingCOSDelete struct {
	*fakeS3
	entered chan struct{}
	release chan struct{}
}

func (b *blockingCOSDelete) DeleteObject(ctx context.Context, in *s3.DeleteObjectInput, options ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	close(b.entered)
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.fakeS3.DeleteObject(ctx, in, options...)
}

func TestCOSCleanupConcurrentSignerCannotReviveClaimedObject(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	key, err := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{9}, 16))
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, strings.NewReader("input"), "image/png")
	require.NoError(t, err)
	blocking := &blockingCOSDelete{fakeS3: api, entered: make(chan struct{}), release: make(chan struct{})}
	store.R2ObjectStore.api = blocking
	done := make(chan error, 1)
	go func() { done <- CleanupCOSObjects(context.Background(), time.Now().Add(8*24*time.Hour)) }()
	select {
	case <-blocking.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not reach cloud delete")
	}
	_, err = store.SignedURL(context.Background(), key, 73*time.Hour)
	require.Error(t, err)
	// A second cleaner must not share the delete claim, even while bytes exist.
	require.NoError(t, CleanupCOSObjects(context.Background(), time.Now().Add(8*24*time.Hour)))
	close(blocking.release)
	require.NoError(t, <-done)
}

func TestCOSReferenceCanRetireR2ClientButKeepsTicketSigning(t *testing.T) {
	_, _, _ = setupCOSObjectFixture(t)
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x61), nil)
	require.NoError(t, err)
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{Keyring: keyring})))
	session := mustCreateImageUpload(t, 7, 9, tinyPNG(t))
	ticket, err := decodeVideoReferenceTicket(keyring, session.Ticket)
	require.NoError(t, err)
	require.True(t, ticket.COS)
}

func TestCOSSettingsRetireOnlyR2APISecrets(t *testing.T) {
	file := filepath.Join(t.TempDir(), "keyring")
	require.NoError(t, os.WriteFile(file, []byte("k1="+strings.Repeat("s", 32)), 0o600))
	t.Setenv("R2_LEGACY_READ_ENABLED", "false")
	t.Setenv("MEDIA_STORAGE_BACKEND", "cos")
	t.Setenv("OBJECT_STORAGE_BACKEND", "local")
	t.Setenv("IMAGE_DELIVERY_MODE", "cos_redirect")
	t.Setenv("R2_DELIVERY_SIGNING_KEY_FILE", file)
	settings, err := LoadObjectStorageSettings()
	require.NoError(t, err)
	require.False(t, settings.ClientNeeded)
	require.NotNil(t, settings.Keyring)
	t.Setenv("IMAGE_DELIVERY_MODE", "r2_redirect")
	_, err = LoadObjectStorageSettings()
	require.Error(t, err)
}

type lostCOSCopyReceipt struct {
	*fakeS3
	target string
	lost   bool
}

func (s *lostCOSCopyReceipt) CopyObject(ctx context.Context, in *s3.CopyObjectInput, options ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	out, err := s.fakeS3.CopyObject(ctx, in, options...)
	if err == nil && aws.ToString(in.Key) == s.target && !s.lost {
		s.lost = true
		return nil, errors.New("response lost after COS committed copy")
	}
	return out, err
}

func TestCOSReferenceLostPublishReceiptResumesOriginalSnapshot(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	legacy, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyPNG(t)
	session := mustCreateImageUpload(t, 7, 9, data)
	ticket, err := decodeVideoReferenceTicket(legacy.keyring, session.Ticket)
	require.NoError(t, err)
	staging, _ := BuildCOSObjectKey(ObjectKindTransientImage, ticket.StagingID)
	published, _ := BuildCOSObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{Key: aws.String(staging), Body: bytes.NewReader(data), ContentType: aws.String("image/png")})
	require.NoError(t, err)
	lost := &lostCOSCopyReceipt{fakeS3: api, target: published}
	store.R2ObjectStore.api = lost
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadUnavailable)
	require.True(t, lost.lost)
	result, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, sha256Hex(data), result.SHA256)
	reader, _, err := store.Get(context.Background(), published)
	require.NoError(t, err)
	body, err := io.ReadAll(reader)
	reader.Close()
	require.NoError(t, err)
	require.Equal(t, data, body)
}

func TestCOSConfigurationCannotSilentlyWriteLocalObjects(t *testing.T) {
	oldStore, oldBackend := cosObjectStore, mediaStorageBackend
	t.Cleanup(func() { cosObjectStore, mediaStorageBackend = oldStore, oldBackend })
	for _, name := range []string{"MEDIA_STORAGE_BACKEND", "OBJECT_STORAGE_BACKEND", "IMAGE_DELIVERY_MODE", "BEEFTV_SKILLHUB_STORAGE", "COS_OBJECT_BUCKET", "COS_OBJECT_REGION"} {
		t.Setenv(name, "")
	}
	for name, value := range map[string]string{"MEDIA_STORAGE_BACKEND": "COS", "OBJECT_STORAGE_BACKEND": "COS", "IMAGE_DELIVERY_MODE": "COS_REDIRECT", "BEEFTV_SKILLHUB_STORAGE": "COS"} {
		t.Run(name, func(t *testing.T) { t.Setenv(name, value); require.Error(t, initCOSObjectStore(context.Background())) })
	}
	cosObjectStore = nil
	require.Error(t, applyObjectStorageSettings(context.Background(), ObjectStorageSettings{Backend: ObjectStorageBackendCOS}))
}

type failOneCOSDelete struct {
	*fakeS3
	key string
}

func (f *failOneCOSDelete) DeleteObject(ctx context.Context, in *s3.DeleteObjectInput, options ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	if aws.ToString(in.Key) == f.key {
		return nil, errors.New("one object denied; sensitive upstream detail")
	}
	return f.fakeS3.DeleteObject(ctx, in, options...)
}

func TestCOSCleanupDoesNotStarveHealthyRows(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	ctx := context.Background()
	failed, _ := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{1}, 16))
	healthy, _ := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{2}, 16))
	for _, key := range []string{failed, healthy} {
		_, err := store.Put(ctx, key, strings.NewReader("owned"), "image/png")
		require.NoError(t, err)
	}
	now := time.Now()
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Where("state = ?", "active").Update("expires_at", now.Add(-time.Hour).Unix()).Error)
	store.R2ObjectStore.api = &failOneCOSDelete{fakeS3: api, key: failed}
	err := CleanupCOSObjects(ctx, now)
	require.ErrorContains(t, err, "deletes=1")
	require.NotContains(t, err.Error(), "sensitive upstream detail")
	_, err = store.Head(ctx, healthy)
	require.Error(t, err, "a failed delete must not defer a healthy expired object until tomorrow")
	var pending model.COSObjectLease
	require.NoError(t, model.DB.First(&pending, "object_key = ?", failed).Error)
	require.Equal(t, "deleting", pending.State)
	require.Equal(t, now.Add(10*time.Minute).Unix(), pending.ExpiresAt)
	store.R2ObjectStore.api = api
	require.NoError(t, CleanupCOSObjects(ctx, now.Add(11*time.Minute)))
	var count int64
	require.NoError(t, model.DB.Model(&model.COSObjectLease{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCOSReferenceAudioUsesExistingVideoKindAndRetainsCleanup(t *testing.T) {
	_, api, _ := setupCOSObjectFixture(t)
	legacy, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	wav := tinyWAV(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 17, 18, VideoReferenceUploadRequest{Kind: "audio", Bytes: int64(len(wav)), SHA256: sha256Hex(wav), Mime: "audio/wav"})
	require.NoError(t, err)
	ticket, err := decodeVideoReferenceTicket(legacy.keyring, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, ObjectKindTransientVideo, videoReferenceObjectKind(ticket.Kind))
	key, _ := BuildCOSObjectKey(videoReferenceObjectKind(ticket.Kind), ticket.StagingID)
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{Key: aws.String(key), Body: bytes.NewReader(wav), ContentType: aws.String("audio/wav")})
	require.NoError(t, err)
	result, err := CompleteVideoReferenceUpload(context.Background(), 17, 18, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, "audio", result.Kind)
	require.Equal(t, "audio/wav", result.Mime)
	require.Equal(t, sha256Hex(wav), result.SHA256)
	published, _ := BuildCOSObjectKey(ObjectKindTransientVideo, videoReferencePublishedID(ticket))
	var lease model.COSObjectLease
	require.NoError(t, model.DB.First(&lease, "object_key = ?", published).Error)
	require.Equal(t, "active", lease.State)
}

func TestCOSNativeOverwriteHeaderIsPresentBeforeSDKSigning(t *testing.T) {
	store, _, _ := setupCOSObjectFixture(t)
	seen := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"owned"</ETag><LastModified>2026-10-19T00:00:00Z</LastModified></CopyObjectResult>`)
	}))
	defer server.Close()
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("owned-test-id", strings.Repeat("t", 32), ""), HTTPClient: server.Client()}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(server.URL)
		o.UsePathStyle = true
	})
	store.R2ObjectStore.api = client
	source, _ := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{1}, 16))
	target, _ := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{2}, 16))
	created, err := store.CopyIfAbsent(context.Background(), source, target, "image/png")
	require.NoError(t, err)
	require.True(t, created)
	headers := <-seen
	require.Equal(t, "true", headers.Get("x-cos-forbid-overwrite"))
	require.Contains(t, headers.Get("Authorization"), "x-cos-forbid-overwrite")
	require.Empty(t, headers.Get("cf-copy-destination-if-none-match"))
}
