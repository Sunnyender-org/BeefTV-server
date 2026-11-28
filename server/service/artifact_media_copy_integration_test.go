package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Real storage, opt-in, owned media only. No generation or production DB.
func TestMediaArchiveIntegration(t *testing.T) {
	if os.Getenv("MEDIA_ARCHIVE_INTEGRATION") != "1" {
		t.Skip("opt-in media archive integration")
	}
	payload, err := os.ReadFile(os.Getenv("MEDIA_ARCHIVE_FIXTURE"))
	require.NoError(t, err)
	require.Greater(t, len(payload), 100)
	previousDelivery, previousTransient, previousBackend, previousArtifact, previousCOS := imageDelivery, transientObjectStore, objectStorageBackend, artifactObjectStore, cosVideoStore
	t.Cleanup(func() {
		imageDelivery, transientObjectStore, objectStorageBackend, artifactObjectStore, cosVideoStore = previousDelivery, previousTransient, previousBackend, previousArtifact, previousCOS
	})
	require.NoError(t, InitObjectStorage())
	store := transientObjectStore.(*R2ObjectStore)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	newKey := func(kind ObjectKind) string {
		id, err := newObjectID()
		require.NoError(t, err)
		key, err := BuildOpaqueObjectKey(kind, id)
		require.NoError(t, err)
		return key
	}
	source, nativeTarget, remoteTarget := newKey(ObjectKindTransientVideo), newKey(ObjectKindArtifactFile), newKey(ObjectKindArtifactFile)
	cosKey := common.COSPrimaryVideoPrefix + source[len(prefixTransientVideo):]
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, key := range []string{source, nativeTarget, remoteTarget} {
			require.NoError(t, store.Delete(cleanup, key))
		}
		require.NoError(t, cosVideoStore.Delete(cleanup, cosKey))
	})
	_, err = store.Put(ctx, source, bytes.NewReader(payload), "video/mp4")
	require.NoError(t, err)
	stored, _, err := storeOnlineVideoArchive(ctx, &model.Task{Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultObjectKey: source}}, nativeTarget)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), stored.SizeBytes)
	sourceURL, err := store.SignedURL(ctx, source, time.Minute*5)
	require.NoError(t, err)
	_, err = cosVideoStore.TransferVideo(ctx, &model.VideoDelivery{ObjectKey: cosKey, SourceURL: sourceURL})
	require.NoError(t, err)
	began := time.Now()
	stored, _, err = storeOnlineVideoArchive(ctx, &model.Task{Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultObjectKey: cosKey}}, remoteTarget)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), stored.SizeBytes)
	t.Logf("COS-to-R2 archive bytes=%d duration_ms=%d", stored.SizeBytes, time.Since(began).Milliseconds())
	for _, key := range []string{nativeTarget, remoteTarget} {
		reader, meta, err := store.Get(ctx, key)
		require.NoError(t, err)
		body, readErr := io.ReadAll(io.LimitReader(reader, int64(len(payload))+1))
		require.NoError(t, reader.Close())
		require.NoError(t, readErr)
		require.Equal(t, sha256.Sum256(payload), sha256.Sum256(body))
		require.EqualValues(t, len(payload), meta.SizeBytes)
		require.Equal(t, "video/mp4", meta.ContentType)
	}
	t.Logf("R2-native and CF COS-to-R2 copies verified; %d original bytes preserved", len(payload))
}
