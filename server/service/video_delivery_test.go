package service

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestManagedVideoProxySlotsReleaseOnCloseAndFailure(t *testing.T) {
	store := NewR2ObjectStoreWithClients(newFakeS3(), &fakeS3Presigner{url: "https://bucket.example.invalid/video"}, ObjectStorageSettings{Bucket: "example-objects"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	key, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("original-video")), "video/mp4")
	require.NoError(t, err)
	for range 5 {
		r, _, err := OpenManagedVideoProxy(context.Background(), "invalid-key")
		require.Error(t, err)
		require.Nil(t, r)
	}
	var readers []io.ReadCloser
	for range 4 {
		r, meta, err := OpenManagedVideoProxy(context.Background(), key)
		require.NoError(t, err)
		require.EqualValues(t, 14, meta.SizeBytes)
		readers = append(readers, r)
	}
	_, _, err = OpenManagedVideoProxy(context.Background(), key)
	require.ErrorIs(t, err, ErrManagedVideoProxyBusy)
	require.NoError(t, readers[0].Close())
	_ = readers[0].Close()
	r, _, err := OpenManagedVideoProxy(context.Background(), key)
	require.NoError(t, err)
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	require.Equal(t, "original-video", string(data))
	require.NoError(t, r.Close())
	for _, r := range readers[1:] {
		require.NoError(t, r.Close())
	}
}

func TestRedactVideoResponseBodyRemovesPresignedQuery(t *testing.T) {
	raw := []byte(`{"status":"done","video":{"url":"https://bucket.example.invalid/object?X-Amz-Signature=secret","duration":4}}`)
	redacted := RedactVideoResponseBody(raw)
	require.NotContains(t, string(redacted), "secret")
	require.Contains(t, string(redacted), "REDACTED")
	require.Contains(t, string(redacted), `"duration":4`)
}

func TestManagedVideoUploadFinalizeAndDelivery(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x52), nil)
	require.NoError(t, err)
	api := newFakeS3()
	presigner := &fakeS3Presigner{url: "https://bucket.example.invalid/video?signature=secret"}
	store := NewR2ObjectStoreWithClients(api, presigner, ObjectStorageSettings{
		Bucket: "example-objects", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring,
	})
	restore := SetManagedVideoObjectStoreForTest(store)
	t.Cleanup(restore)

	key, uploadURL, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	require.Equal(t, presigner.url, uploadURL)
	kind, _, err := ParseObjectKey(key)
	require.NoError(t, err)
	require.Equal(t, ObjectKindTransientVideo, kind)

	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("mp4-bytes")), "video/mp4")
	require.NoError(t, err)
	meta, err := ValidateManagedVideoObject(context.Background(), key)
	require.NoError(t, err)
	require.Equal(t, int64(9), meta.SizeBytes)

	deliveryURL, err := ManagedVideoDeliveryURL(context.Background(), key)
	require.NoError(t, err)
	require.Contains(t, deliveryURL, "https://images.example.invalid/o/")
	require.NotContains(t, deliveryURL, key)
}

func TestFinalizeManagedVideoTaskRequiresObjectBeforeSuccess(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x53), nil)
	require.NoError(t, err)
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{url: "https://bucket.example.invalid/video"}, ObjectStorageSettings{
		Bucket: "example-objects", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring,
	})
	restore := SetManagedVideoObjectStoreForTest(store)
	t.Cleanup(restore)

	key, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	task := &model.Task{TaskID: "task_managed", PrivateData: model.TaskPrivateData{ResultObjectKey: key}}
	result := &relaycommon.TaskInfo{Status: string(model.TaskStatusSuccess), Url: "https://signed-upload.example.invalid/video"}
	require.Error(t, FinalizeManagedVideoTask(context.Background(), task, result))

	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("mp4")), "application/octet-stream")
	require.NoError(t, err)
	require.NoError(t, FinalizeManagedVideoTask(context.Background(), task, result))
	require.Contains(t, result.Url, "/v1/videos/task_managed/content")
}

func TestManagedVideoUploadFailsClosedWithoutR2(t *testing.T) {
	restore := SetManagedVideoObjectStoreForTest(nil)
	t.Cleanup(restore)
	_, _, err := PrepareManagedVideoUpload(context.Background())
	require.ErrorContains(t, err, "not configured")
}

func TestManagedVideoDeliveryRejectsUnexpectedContentType(t *testing.T) {
	api := newFakeS3()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x54), nil)
	require.NoError(t, err)
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{url: "https://bucket.example.invalid/video"}, ObjectStorageSettings{
		Bucket: "example-objects", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring,
	})
	restore := SetManagedVideoObjectStoreForTest(store)
	t.Cleanup(restore)
	key, _, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)

	api.mu.Lock()
	api.objects[key] = memoryStoredObject{Body: []byte("x"), ContentType: "text/plain"}
	api.mu.Unlock()
	_, err = ManagedVideoDeliveryURL(context.Background(), key)
	require.ErrorContains(t, err, "content type")
}
