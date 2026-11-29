package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestCacheTransientLegacyIsNoop(t *testing.T) {
	legacyCalls := 0
	token, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("png"), "image/png", func(body []byte, contentType string) (string, error) {
		legacyCalls++
		return "legacy-token", nil
	})
	require.NoError(t, err)
	require.False(t, handled)
	require.Empty(t, token)
	require.Equal(t, 0, legacyCalls)
}

func TestCacheTransientRedirectAndFallback(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	store := NewInMemoryObjectStore()
	now := time.Unix(1_900_000_000, 0).UTC()
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeR2Redirect,
		Store:           store,
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		Now:             func() time.Time { return now },
		WorkerTTL:       5 * time.Minute,
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	body := []byte("hello-image")
	legacyCalls := 0
	token, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, body, "image/png", func([]byte, string) (string, error) {
		legacyCalls++
		return "legacy-token", nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.True(t, LooksLikeV2ImageProxyToken(token))
	require.Equal(t, 0, legacyCalls)
	require.Equal(t, 1, store.PutCalls)
	require.NotContains(t, token, "hello-image")

	location, err := RedirectImageProxyToken(token)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(location, "https://images.example.invalid/o/"))
	require.NotContains(t, location, prefixTransientImage)

	got, contentType, handled, err := LookupTransientImageBytes(token)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, body, got)
	require.Equal(t, "image/png", contentType)

	store.PutErr = errors.New("r2 unavailable")
	fallback, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, body, "image/png", func([]byte, string) (string, error) {
		legacyCalls++
		return "legacy-token", nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "legacy-token", fallback)
	require.Equal(t, 1, legacyCalls)
	metrics := delivery.SnapshotMetrics()
	require.Equal(t, int64(1), metrics.Fallbacks)
	require.Equal(t, int64(1), metrics.V2Issued)
	require.Equal(t, int64(1), metrics.LegacyIssued)
}

func TestCacheTransientShadowDoesNotChangeLegacyToken(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	store := NewInMemoryObjectStore()
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeR2Shadow,
		Store:           store,
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		ShadowSync:      true,
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	token, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("png-bytes"), "image/png", func([]byte, string) (string, error) {
		return "v1-legacy", nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "v1-legacy", token)
	require.Equal(t, 1, store.PutCalls)
	require.Equal(t, 1, store.GetCalls)
	metrics := delivery.SnapshotMetrics()
	require.EqualValues(t, 1, metrics.ShadowAttempts)
	require.EqualValues(t, 1, metrics.ShadowVerified)
	require.EqualValues(t, len("png-bytes"), metrics.ShadowBytes)
	require.Zero(t, metrics.ShadowMismatch)
	require.Zero(t, metrics.ShadowErrors)
}

type shadowMetadataMismatchStore struct {
	inner *InMemoryObjectStore
}

func (s *shadowMetadataMismatchStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	return s.inner.Put(ctx, key, r, contentType)
}

func (s *shadowMetadataMismatchStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	reader, meta, err := s.inner.Get(ctx, key)
	meta.ContentType = "image/jpeg"
	return reader, meta, err
}

func (s *shadowMetadataMismatchStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *shadowMetadataMismatchStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.inner.SignedURL(ctx, key, ttl)
}

func TestShadowVerificationRecordsMismatchAndReadError(t *testing.T) {
	t.Run("content type mismatch", func(t *testing.T) {
		store := &shadowMetadataMismatchStore{inner: NewInMemoryObjectStore()}
		delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
			Mode:       ImageDeliveryModeR2Shadow,
			Store:      store,
			ShadowSync: true,
		})
		restore := SetImageDeliveryForTest(delivery)
		t.Cleanup(restore)

		_, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("png-bytes"), "image/png", func([]byte, string) (string, error) {
			return "v1", nil
		})
		require.NoError(t, err)
		require.True(t, handled)
		metrics := delivery.SnapshotMetrics()
		require.EqualValues(t, 1, metrics.ShadowAttempts)
		require.EqualValues(t, 1, metrics.ShadowMismatch)
		require.Zero(t, metrics.ShadowVerified)
		require.Zero(t, metrics.ShadowErrors)
	})

	t.Run("read error", func(t *testing.T) {
		store := NewInMemoryObjectStore()
		store.GetErr = errors.New("read unavailable")
		delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
			Mode:       ImageDeliveryModeR2Shadow,
			Store:      store,
			ShadowSync: true,
		})
		restore := SetImageDeliveryForTest(delivery)
		t.Cleanup(restore)

		_, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("png-bytes"), "image/png", func([]byte, string) (string, error) {
			return "v1", nil
		})
		require.NoError(t, err)
		require.True(t, handled)
		metrics := delivery.SnapshotMetrics()
		require.EqualValues(t, 1, metrics.ShadowAttempts)
		require.EqualValues(t, 1, metrics.ShadowErrors)
		require.Zero(t, metrics.ShadowVerified)
		require.Zero(t, metrics.ShadowMismatch)
	})
}

func TestResetImageDeliveryMetrics(t *testing.T) {
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{Mode: ImageDeliveryModeR2Shadow, Store: NewInMemoryObjectStore(), ShadowSync: true})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	_, _, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("png"), "image/png", func([]byte, string) (string, error) {
		return "v1", nil
	})
	require.NoError(t, err)
	require.NotZero(t, CurrentImageDeliveryMetrics().ShadowAttempts)
	ResetImageDeliveryMetrics()
	require.Equal(t, ImageDeliveryMetricsSnapshot{}, CurrentImageDeliveryMetrics())
}

func TestRedirectProxyTokenRejectsExpiredAndUnknownKey(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	now := time.Unix(1_900_000_000, 0).UTC()
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeR2Redirect,
		Store:           NewInMemoryObjectStore(),
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		Now:             func() time.Time { return now },
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	expired, err := EncodeProxyV2Token(keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     bytes.Repeat([]byte{0x11}, 16),
		Expiry:       now.Add(-time.Second),
		DigestPrefix: bytes.Repeat([]byte{0x00}, 8),
	})
	require.NoError(t, err)
	_, err = RedirectImageProxyToken(expired)
	require.Error(t, err)
	require.Equal(t, "invalid token", err.Error())

	other, err := NewDeliveryKeyringForTest(testKeyMaterial(0x99), nil)
	require.NoError(t, err)
	foreign, err := EncodeProxyV2Token(other, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     bytes.Repeat([]byte{0x11}, 16),
		Expiry:       now.Add(time.Hour),
		DigestPrefix: bytes.Repeat([]byte{0x00}, 8),
	})
	require.NoError(t, err)
	_, err = RedirectImageProxyToken(foreign)
	require.Error(t, err)
}

func TestLookupBytesRejectsDigestMismatch(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	store := NewInMemoryObjectStore()
	now := time.Unix(1_900_000_000, 0).UTC()
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeR2Redirect,
		Store:           store,
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		Now:             func() time.Time { return now },
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	body := []byte("actual-bytes")
	objectID := bytes.Repeat([]byte{0x33}, 16)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, objectID)
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, bytes.NewReader(body), "image/png")
	require.NoError(t, err)
	wrong := sha256.Sum256([]byte("other"))
	token, err := EncodeProxyV2Token(keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objectID,
		Expiry:       now.Add(time.Hour),
		DigestPrefix: digestPrefix(wrong),
	})
	require.NoError(t, err)
	_, _, handled, err := LookupTransientImageBytes(token)
	require.True(t, handled)
	require.Error(t, err)
}

func TestArtifactRedirectRequiresOwnerKeyShape(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		ArtifactRedirect: true,
		Keyring:          keyring,
		DeliveryBaseURL:  "https://images.example.invalid",
		Now:              func() time.Time { return time.Unix(1_900_000_000, 0).UTC() },
		WorkerTTL:        time.Minute,
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	local := &model.Artifact{StorageKey: "1/art_x/file.png", SizeBytes: 4}
	location, redirect, err := MaybeRedirectArtifactDownload(local, WorkerDispositionAttachment)
	require.NoError(t, err)
	require.False(t, redirect)
	require.Empty(t, location)

	objectID := bytes.Repeat([]byte{0x44}, 16)
	key, err := BuildOpaqueObjectKey(ObjectKindArtifactImage, objectID)
	require.NoError(t, err)
	r2 := &model.Artifact{StorageKey: key, SizeBytes: 12}
	location, redirect, err = MaybeRedirectArtifactDownload(r2, WorkerDispositionAttachment)
	require.NoError(t, err)
	require.True(t, redirect)
	require.True(t, strings.HasPrefix(location, "https://images.example.invalid/o/"))
	require.NotContains(t, location, key)
}

type blockingMemoryStore struct {
	inner    *InMemoryObjectStore
	started  chan struct{}
	release  chan struct{}
	putCalls atomic.Int64
}

func (s *blockingMemoryStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	s.putCalls.Add(1)
	select {
	case s.started <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
	case <-ctx.Done():
		return StoredObject{}, ctx.Err()
	}
	return s.inner.Put(ctx, key, r, contentType)
}

func (s *blockingMemoryStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	return s.inner.Get(ctx, key)
}
func (s *blockingMemoryStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}
func (s *blockingMemoryStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.inner.SignedURL(ctx, key, ttl)
}

func TestCacheTransientShadowCopiesBodyAndBoundsConcurrency(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	inner := NewInMemoryObjectStore()
	store := &blockingMemoryStore{
		inner:   inner,
		started: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeR2Shadow,
		Store:           store,
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		ShadowWorkers:   1,
		ShadowQueue:     1,
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(func() {
		close(store.release)
		restore()
	})

	body := []byte("original-bytes")
	token, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, body, "image/png", func([]byte, string) (string, error) {
		return "v1-legacy", nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "v1-legacy", token)
	select {
	case <-store.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first shadow put did not start")
	}
	body[0] = 'X'

	queued, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("queued-bytes"), "image/png", func([]byte, string) (string, error) {
		return "v1-queued", nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "v1-queued", queued)

	skipped, handled, err := CacheTransientImage(deliveryNamespaceGPTImage, ObjectKindTransientImage, []byte("skipped-bytes"), "image/png", func([]byte, string) (string, error) {
		return "v1-skipped", nil
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "v1-skipped", skipped)
	require.EqualValues(t, 1, store.putCalls.Load())
	require.EqualValues(t, 1, delivery.SnapshotMetrics().ShadowSkipped)

	store.release <- struct{}{}
	require.Eventually(t, func() bool {
		inner.mu.Lock()
		defer inner.mu.Unlock()
		return len(inner.objects) == 1
	}, 2*time.Second, 10*time.Millisecond)
	inner.mu.Lock()
	defer inner.mu.Unlock()
	var stored []byte
	for _, obj := range inner.objects {
		stored = obj.Body
	}
	require.Equal(t, []byte("original-bytes"), stored)
	require.NotEqual(t, body, stored)
}

func TestShadowOpenAIImageURLFetchesAndVerifiesR2WithoutChangingUserResponse(t *testing.T) {
	store := NewInMemoryObjectStore()
	imageBytes := []byte("upstream-image-bytes")
	var downloadCalls atomic.Int64
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:       ImageDeliveryModeR2Shadow,
		Store:      store,
		ShadowSync: true,
		DownloadURL: func(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
			downloadCalls.Add(1)
			require.Equal(t, "https://images.example.invalid/result.jpg?sig=secret", rawURL)
			require.EqualValues(t, MaxArtifactUploadFileSize, maxBytes)
			return imageBytes, "image/jpeg", nil
		},
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	handled, err := ShadowOpenAIImageURL("https://images.example.invalid/result.jpg?sig=secret")
	require.NoError(t, err)
	require.True(t, handled)
	require.EqualValues(t, 1, downloadCalls.Load())
	require.Equal(t, 1, store.PutCalls)
	require.Equal(t, 1, store.GetCalls)
	require.Len(t, store.objects, 1)
	for key, object := range store.objects {
		kind, objectID, parseErr := ParseObjectKey(key)
		require.NoError(t, parseErr)
		require.Equal(t, ObjectKindTransientImage, kind)
		require.Len(t, objectID, 16)
		require.Equal(t, imageBytes, object.Body)
		require.Equal(t, "image/jpeg", object.ContentType)
	}
	metrics := delivery.SnapshotMetrics()
	require.EqualValues(t, 1, metrics.ShadowAttempts)
	require.EqualValues(t, 1, metrics.ShadowVerified)
	require.Zero(t, metrics.ShadowErrors)
	require.EqualValues(t, len(imageBytes), metrics.ShadowBytes)
}

func TestShadowOpenAIImageURLIsDisabledOutsideShadowMode(t *testing.T) {
	var downloadCalls atomic.Int64
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode: ImageDeliveryModeLegacy,
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			downloadCalls.Add(1)
			return nil, "", errors.New("must not be called")
		},
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	handled, err := ShadowOpenAIImageURL("https://images.example.invalid/result.jpg")
	require.NoError(t, err)
	require.False(t, handled)
	require.Zero(t, downloadCalls.Load())
}

func TestShadowOpenAIImageBase64RejectsNonImageWithoutWriting(t *testing.T) {
	store := NewInMemoryObjectStore()
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:       ImageDeliveryModeR2Shadow,
		Store:      store,
		ShadowSync: true,
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	handled, err := ShadowOpenAIImageBase64("bm90LWltYWdl")
	require.NoError(t, err)
	require.True(t, handled)
	require.Zero(t, store.PutCalls)
	metrics := delivery.SnapshotMetrics()
	require.EqualValues(t, 1, metrics.ShadowAttempts)
	require.EqualValues(t, 1, metrics.ShadowErrors)
	require.Zero(t, metrics.ShadowVerified)
}

func TestBuildArtifactStorageKeyR2IsOpaque(t *testing.T) {
	restore := SetObjectStorageBackendForTest(ObjectStorageBackendR2)
	t.Cleanup(restore)
	key, err := BuildArtifactStorageKey(99, "art_secret_user", "face.png")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(key, prefixArtifactImage))
	kind, objectID, err := ParseObjectKey(key)
	require.NoError(t, err)
	require.Equal(t, ObjectKindArtifactImage, kind)
	require.Len(t, objectID, 16)
	require.NotContains(t, key, "art_secret_user")
	require.NotContains(t, key, "face.png")
}

func TestStabilizeOpenAIImageURLStoresVerifiedBytesOnlyInRedirectMode(t *testing.T) {
	imageBytes := stableTestPNG(t)
	downloads := 0
	shadow := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:  ImageDeliveryModeR2Shadow,
		Store: NewInMemoryObjectStore(),
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			downloads++
			return imageBytes, "image/png", nil
		},
	})
	restoreShadow := SetImageDeliveryForTest(shadow)
	_, handled, err := StabilizeOpenAIImageURL(context.Background(), "https://images.example.invalid/result.png")
	require.NoError(t, err)
	require.False(t, handled)
	require.Zero(t, downloads)
	restoreShadow()

	keyring, err := NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x31}, 32), nil)
	require.NoError(t, err)
	redirect := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode:            ImageDeliveryModeR2Redirect,
		Store:           NewInMemoryObjectStore(),
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(_ context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
			downloads++
			require.Equal(t, "https://images.example.invalid/result.png", rawURL)
			require.EqualValues(t, MaxStableOpenAIImageBytes, maxBytes)
			return imageBytes, "image/png", nil
		},
	})
	restoreRedirect := SetImageDeliveryForTest(redirect)
	t.Cleanup(restoreRedirect)
	token, handled, err := StabilizeOpenAIImageURL(context.Background(), "https://images.example.invalid/result.png")
	require.NoError(t, err)
	require.True(t, handled)
	require.True(t, LooksLikeV2ImageProxyToken(token))
	body, contentType, handled, err := LookupTransientImageBytes(token)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, imageBytes, body)
	require.Equal(t, "image/png", contentType)
	require.Equal(t, 1, downloads)
	require.Equal(t, 2, redirect.store.(*InMemoryObjectStore).GetCalls)
}

func TestStabilizeOpenAIImageURLFailsWhenStoredObjectCannotBeReadBack(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x32}, 32), nil)
	require.NoError(t, err)
	store := NewInMemoryObjectStore()
	store.GetErr = errors.New("fixture readback outage")
	imageBytes := stableTestPNG(t)
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode: ImageDeliveryModeR2Redirect, Store: store, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			return imageBytes, "image/png", nil
		},
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	token, handled, err := StabilizeOpenAIImageURL(context.Background(), "https://images.example.invalid/result.png")
	require.Error(t, err)
	require.True(t, handled)
	require.Empty(t, token)
	require.Equal(t, 1, store.PutCalls)
	require.Equal(t, 1, store.GetCalls)
	metrics := delivery.SnapshotMetrics()
	require.Zero(t, metrics.PutSuccess)
	require.EqualValues(t, 1, metrics.PutFailure)
	require.EqualValues(t, 1, metrics.Fallbacks)
}

func TestStabilizeOpenAIImageURLRejectsHeaderOnlyDownloadedImage(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x33}, 32), nil)
	require.NoError(t, err)
	store := NewInMemoryObjectStore()
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode: ImageDeliveryModeR2Redirect, Store: store, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			return []byte{'\x89', 'P', 'N', 'G', '\r', '\n', '\x1a', '\n'}, "image/png", nil
		},
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	token, handled, err := StabilizeOpenAIImageURL(context.Background(), "https://images.example.invalid/result.png")
	require.Error(t, err)
	require.True(t, handled)
	require.Empty(t, token)
	require.Zero(t, store.PutCalls)
	require.EqualValues(t, 1, delivery.SnapshotMetrics().Fallbacks)
}

type cancellationAwareStore struct{}

func (cancellationAwareStore) Put(ctx context.Context, _ string, _ io.Reader, _ string) (StoredObject, error) {
	<-ctx.Done()
	return StoredObject{}, ctx.Err()
}
func (cancellationAwareStore) Get(context.Context, string) (io.ReadCloser, ObjectMeta, error) {
	return nil, ObjectMeta{}, errors.New("not used")
}
func (cancellationAwareStore) Delete(context.Context, string) error { return nil }
func (cancellationAwareStore) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "", errors.New("not used")
}

func TestStabilizeOpenAIImageURLCarriesCancellationIntoR2Put(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x48}, 32), nil)
	require.NoError(t, err)
	imageBytes := stableTestPNG(t)
	delivery := NewImageDeliveryForTest(ImageDeliveryTestConfig{
		Mode: ImageDeliveryModeR2Redirect, Store: cancellationAwareStore{}, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) { return imageBytes, "image/png", nil },
	})
	restore := SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	token, handled, err := StabilizeOpenAIImageURL(ctx, "https://upstream.example.invalid/result.png")
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, handled)
	require.Empty(t, token)
	require.Less(t, time.Since(started), time.Second)
	require.EqualValues(t, 1, delivery.SnapshotMetrics().Fallbacks)
}

func stableTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x21, G: 0x6e, B: 0xa6, A: 0xff})
	var body bytes.Buffer
	require.NoError(t, png.Encode(&body, img))
	return body.Bytes()
}

func TestStabilizeOpenAIImageURLsBoundedConcurrencyAndDedup(t *testing.T) {
	urls := make([]string, 0, 20)
	for i := 0; i < 16; i++ {
		urls = append(urls, fmt.Sprintf("https://upstream.example.invalid/layer-%02d.png", i))
	}
	// Duplicate URL, non-HTTPS URL, and empty entry should all be handled safely.
	urls = append(urls, "https://upstream.example.invalid/layer-00.png", "http://insecure.example.invalid/skip.png", "")

	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	var calls atomic.Int32

	results := StabilizeOpenAIImageURLs(context.Background(), urls, func(ctx context.Context, rawURL string) (string, bool, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		calls.Add(1)
		time.Sleep(25 * time.Millisecond)
		if strings.HasSuffix(rawURL, "layer-05.png") {
			return "", true, errors.New("temporary transfer error")
		}
		return "tok-" + rawURL[strings.LastIndex(rawURL, "/")+1:], true, nil
	})

	require.Len(t, results, len(urls))
	require.EqualValues(t, 16, calls.Load(), "duplicate URL should be stabilized only once")
	require.Greater(t, int(maxSeen.Load()), 1, "batch should run transfers concurrently")
	require.LessOrEqual(t, int(maxSeen.Load()), maxConcurrentImageURLTransfers, "concurrency must stay bounded")
	require.Equal(t, "tok-layer-00.png", results[0].Token)
	require.Equal(t, "tok-layer-00.png", results[16].Token, "duplicate entry should receive same token")
	require.Error(t, results[5].Err)
	require.Empty(t, results[5].Token)
	require.False(t, results[17].Handled, "non-HTTPS URL must be skipped")
	require.False(t, results[18].Handled, "empty URL must be skipped")

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var canceledCalls atomic.Int32
	canceledResults := StabilizeOpenAIImageURLs(canceledCtx, urls[:4], func(ctx context.Context, rawURL string) (string, bool, error) {
		canceledCalls.Add(1)
		return "should-not-run", true, nil
	})
	require.Zero(t, canceledCalls.Load())
	for _, res := range canceledResults {
		require.ErrorIs(t, res.Err, context.Canceled)
	}
}
