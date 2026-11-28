package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTransferVideoControlOnlyAndIndependentObjectVerification(t *testing.T) {
	key := []byte(strings.Repeat("K", 32))
	ring, err := NewDeliveryKeyringForTest(key, nil)
	require.NoError(t, err)
	fake := newFakeS3()
	objectKey := "transient/video/v1/" + strings.Repeat("1", 32)
	fake.objects[objectKey] = memoryStoredObject{Body: []byte("video-data"), ContentType: "video/mp4"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/internal/video-transfer", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Less(t, len(body), 1024)
		expected := hmac.New(sha256.New, key)
		expected.Write([]byte("video-transfer-v1\n"))
		expected.Write(body)
		require.Equal(t, base64.RawURLEncoding.EncodeToString(expected.Sum(nil)), r.Header.Get("X-Transfer-Signature"))
		_, _ = w.Write([]byte(`{"size":10}`))
	}))
	defer server.Close()
	store := NewR2ObjectStoreWithAPI(fake, ObjectStorageSettings{Bucket: "test", DeliveryBaseURL: server.URL, Keyring: ring})
	job := &model.VideoDelivery{ObjectKey: objectKey, SourceURL: "https://source.example/video"}
	size, err := store.TransferVideo(context.Background(), job)
	require.NoError(t, err)
	require.EqualValues(t, 10, size)
	delete(fake.objects, objectKey)
	_, err = store.TransferVideo(context.Background(), job)
	require.Error(t, err)
}
