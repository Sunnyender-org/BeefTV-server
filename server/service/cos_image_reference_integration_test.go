package service

import (
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Opt-in real storage only: uses an owned local image, never generates a model
// request and never accesses production DB. URLs and credentials are not logged.
func TestCOSImageReferenceIntegration(t *testing.T) {
	if os.Getenv("COS_IMAGE_REFERENCE_INTEGRATION") != "1" {
		t.Skip("opt-in COS reference test")
	}
	data, err := os.ReadFile(os.Getenv("COS_IMAGE_REFERENCE_FIXTURE"))
	require.NoError(t, err)
	require.Greater(t, len(data), 7_000_000)
	db := setupOnlineExperienceVideoSubmitDB(t)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	require.NoError(t, db.AutoMigrate(&model.COSImageReference{}))
	t.Cleanup(SetCOSVideoStoreForTest(nil))
	previousDelivery, previousTransient, previousBackend := imageDelivery, transientObjectStore, objectStorageBackend
	previousArtifact := artifactObjectStore
	t.Cleanup(func() {
		imageDelivery, transientObjectStore, objectStorageBackend = previousDelivery, previousTransient, previousBackend
		artifactObjectStore = previousArtifact
	})
	require.NoError(t, InitObjectStorage())
	t.Cleanup(func() {
		require.NoError(t, CleanupCOSImageReferences(context.Background(), time.Now().Add(3*time.Hour)))
	})
	value, err := UploadCOSImageReference(context.Background(), data)
	require.NoError(t, err)
	client := &http.Client{Timeout: time.Minute}
	resp, err := client.Get(value)
	if err != nil {
		t.Fatal("signed reference read failed")
	}
	defer resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode)
	received, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(data))+1))
	require.NoError(t, err)
	require.Equal(t, sha256.Sum256(data), sha256.Sum256(received))
	var row model.COSImageReference
	require.NoError(t, db.First(&row).Error)
	require.NoError(t, CleanupCOSImageReferences(context.Background(), time.Now().Add(3*time.Hour)))
	_, err = cosVideoStore.Head(context.Background(), row.ObjectKey)
	require.ErrorIs(t, err, errCOSVideoObjectMissing)
	t.Logf("verified %d image bytes; private URL download hash matched; COS deletion confirmed", len(data))
}
