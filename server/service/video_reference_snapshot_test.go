package service

import (
	"context"
	"io"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestReferenceSnapshotUsesExistingR2AndTerminalCleanup(t *testing.T) {
	truncate(t)
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{url: "https://bucket.example.invalid/video"}, ObjectStorageSettings{Bucket: "test", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	const id = 700
	seedUser(t, id, 9900)
	seedToken(t, id, id, "reference-cleanup", 9900)
	seedChannel(t, id)
	for _, status := range []model.TaskStatus{model.TaskStatusSuccess, model.TaskStatusFailure} {
		key, u, err := SnapshotReferenceVideo(context.Background(), []byte("measured bytes"))
		require.NoError(t, err)
		require.Contains(t, u, "https://images.example.invalid/o/")
		r, _, err := store.Get(context.Background(), key)
		require.NoError(t, err)
		b, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		require.Equal(t, "measured bytes", string(b))
		task := makeTask(id, id, 100, id, BillingSourceWallet, 0)
		task.TaskID += string(status)
		task.PrivateData.ReferenceVideoObjectKeys = []string{key}
		task.PrivateData.BillingContext.PerCallBilling = true
		require.NoError(t, task.Insert())
		task.Status = status
		won, err := FinalizeTaskBilling(context.Background(), task, model.TaskStatusInProgress, 100, "reference test")
		require.NoError(t, err)
		require.True(t, won)
		if status == model.TaskStatusFailure {
			require.Equal(t, 10000, getUserQuota(t, id))
			require.Equal(t, 10000, getTokenRemainQuota(t, id))
		} else {
			require.Equal(t, 9900, getUserQuota(t, id))
		}
		_, err = ValidateManagedVideoObject(context.Background(), key)
		require.Error(t, err)
		CleanupReferenceVideos([]string{key})
	}
}

func TestReferenceSnapshotUnavailableStorageFailsClosed(t *testing.T) {
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	key, u, err := SnapshotReferenceVideo(context.Background(), []byte("mp4"))
	require.Error(t, err)
	require.Empty(t, key)
	require.Empty(t, u)
}
