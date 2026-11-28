package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostVideoReferenceImageRejectsInvalidAndUnavailableStorage(t *testing.T) {
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	for _, input := range []string{"data:image/png;base64,bad", "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("not an image")), "data:text/html;base64,PHNjcmlwdD4=", "data:image/png;base64," + strings.Repeat("A", base64.StdEncoding.EncodedLen(30<<20)+1)} {
		u, err := HostVideoReferenceImage(context.Background(), input)
		require.Error(t, err)
		require.Empty(t, u)
	}
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	_, err := HostVideoReferenceImage(context.Background(), "data:image/png;base64,"+base64.StdEncoding.EncodeToString(b.Bytes()))
	require.ErrorContains(t, err, "storage is unavailable")
}

func TestHostVideoReferenceImagePersistsExactBytesAndSignedURL(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{Bucket: "test", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 300, 300))))
	u, err := HostVideoReferenceImage(context.Background(), "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(b.Bytes()))
	require.NoError(t, err)
	require.Contains(t, u, "https://images.example.invalid/o/")
	// The token contains an opaque object identity; its MIME comes from bytes,
	// not from the untrusted data URL header.
	require.True(t, strings.HasSuffix(u, "/file.png"))
	token := strings.TrimSuffix(strings.TrimPrefix(u, "https://images.example.invalid/o/"), "/file.png")
	claims, err := DecodeWorkerToken(keyring, token)
	require.NoError(t, err)
	require.Equal(t, ObjectKindTransientImage, claims.Kind)
	key, err := BuildOpaqueObjectKey(claims.Kind, claims.ObjectID)
	require.NoError(t, err)
	reader, meta, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, b.Bytes(), got)
	require.Equal(t, "image/png", meta.ContentType)
	require.Equal(t, 1, api.puts)

	// Re-hosting the exact same bytes skips duplicate R2 PutObject and returns
	// the same content-addressed object key and hourly-aligned signed URL.
	u2, err := HostVideoReferenceImage(context.Background(), "data:image/png;base64,"+base64.StdEncoding.EncodeToString(b.Bytes()))
	require.NoError(t, err)
	require.Equal(t, 1, api.puts)
	require.Equal(t, u, u2)

	var warmed []string
	r2ReferenceWarmHook = func(readURL string) {
		warmed = append(warmed, readURL)
	}
	t.Cleanup(func() { r2ReferenceWarmHook = nil })
	mp4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	v1, err := HostVideoReferenceMedia(context.Background(), "data:video/mp4;base64,"+base64.StdEncoding.EncodeToString(mp4), "video")
	require.NoError(t, err)
	require.Equal(t, 2, api.puts)
	v2, err := HostVideoReferenceMedia(context.Background(), "data:video/mp4;base64,"+base64.StdEncoding.EncodeToString(mp4), "video")
	require.NoError(t, err)
	require.Equal(t, 2, api.puts)
	require.Equal(t, v1, v2)
	require.Equal(t, []string{v1, v2}, warmed)
}

func TestBridgeOverseasReferenceMediaURLMirrorsCOSObjectToR2AndReuses(t *testing.T) {
	cosStore, _, _ := setupCOSObjectFixture(t)
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x66), nil)
	require.NoError(t, err)
	r2API := newFakeS3()
	r2Store := NewR2ObjectStoreWithClients(r2API, &fakeS3Presigner{}, ObjectStorageSettings{
		Bucket:          "r2-edge-test",
		DeliveryBaseURL: "https://images.example.invalid",
		Keyring:         keyring,
	})
	t.Cleanup(SetManagedVideoObjectStoreForTest(r2Store))

	ctx := context.Background()
	objectID := bytes.Repeat([]byte{0x4a}, 16)
	cosKey, err := BuildCOSObjectKey(ObjectKindTransientImage, objectID)
	require.NoError(t, err)
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 64, 64))))
	_, err = cosStore.Put(ctx, cosKey, bytes.NewReader(b.Bytes()), "image/png")
	require.NoError(t, err)

	cosURL, err := cosStore.SignedURL(ctx, cosKey, videoReferenceReadTTL)
	require.NoError(t, err)

	bridgedURL, err := BridgeOverseasReferenceMediaURL(ctx, cosURL)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(bridgedURL, "https://images.example.invalid/o/"))
	require.True(t, strings.HasSuffix(bridgedURL, "/file.png"))
	require.Equal(t, 1, r2API.puts)

	r2Key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, objectID)
	require.NoError(t, err)
	reader, meta, err := r2Store.Get(ctx, r2Key)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, b.Bytes(), got)
	require.Equal(t, "image/png", meta.ContentType)

	// Second bridge of the same COS object reuses R2 via Head without another PutObject.
	bridgedURL2, err := BridgeOverseasReferenceMediaURL(ctx, cosURL)
	require.NoError(t, err)
	require.Equal(t, 1, r2API.puts)
	require.Equal(t, bridgedURL, bridgedURL2)

	// Unsigned or non-COS URLs are rejected.
	_, err = BridgeOverseasReferenceMediaURL(ctx, "https://private.cos.example.invalid/"+cosKey)
	require.Error(t, err)
	_, err = BridgeOverseasReferenceMediaURL(ctx, "https://images.example.invalid/o/token/file.png?signature=test")
	require.Error(t, err)
}

