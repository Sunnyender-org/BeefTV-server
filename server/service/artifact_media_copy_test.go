package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

func TestManagedImageAuditCopiesIndependentArtifactWithoutMediaGetOrPut(t *testing.T) {
	db := setupSyncImageTestDB(t)
	t.Cleanup(SetObjectStorageBackendForTest(ObjectStorageBackendR2))
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	t.Cleanup(SetArtifactObjectStoreForTest(NewHybridObjectStore(nil, store)))
	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)
	d := newLegacyImageDelivery()
	d.store, d.keyring = store, ring
	t.Cleanup(SetImageDeliveryForTest(d))
	oldBase := system_setting.ServerAddress
	system_setting.ServerAddress = "https://api.example"
	t.Cleanup(func() { system_setting.ServerAddress = oldBase })
	id := make([]byte, 16)
	id[0] = 1
	source, err := BuildOpaqueObjectKey(ObjectKindTransientImage, id)
	require.NoError(t, err)
	body := testSyncImagePNG(t)
	api.objects[source] = memoryStoredObject{Body: body, ContentType: "image/png"}
	api.getErr, api.putErr = errors.New("no media GET"), errors.New("no media PUT")
	token, err := EncodeProxyV2Token(ring, ProxyV2Claims{Namespace: deliveryNamespaceOpenAIImage, Kind: ObjectKindTransientImage, ObjectID: id, Expiry: time.Now().Add(time.Hour), DigestPrefix: make([]byte, 8)})
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"data": []map[string]string{{"url": system_setting.ServerAddress + "/v1/images/proxy?t=" + url.QueryEscape(token)}}})
	require.NoError(t, err)
	RecordSyncImageTask(syncImageRelayInfo(), SyncImageTaskResult{UpstreamBody: response, Quota: 123, ValidatedImageToken: token})
	var artifact model.Artifact
	require.NoError(t, db.First(&artifact).Error)
	require.Equal(t, body, api.objects[artifact.StorageKey].Body)
	require.NotEqual(t, source, artifact.StorageKey)
	require.NoError(t, store.Delete(context.Background(), artifact.StorageKey))
	_, err = store.Head(context.Background(), source)
	require.NoError(t, err, "artifact cleanup must not delete the original")
	require.Nil(t, managedSyncImageToken(context.Background(), token+"tampered"))
	// The captured upstream response still contains its original provider URL.
	// The validated token carried by the response adapter must avoid downloading
	// that provider image again after it was already stabilized in R2.
	providerResponse, err := common.Marshal(map[string]any{"data": []map[string]string{{"url": "https://must-not-fetch.invalid/provider.png"}}})
	require.NoError(t, err)
	RecordSyncImageTask(syncImageRelayInfo(), SyncImageTaskResult{UpstreamBody: providerResponse, Quota: 123, ValidatedImageToken: token})
	var count int64
	require.NoError(t, db.Model(&model.Artifact{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestOnlineVideoArchiveUsesNativeCopyAndLeavesOriginalAvailable(t *testing.T) {
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	t.Cleanup(SetArtifactObjectStoreForTest(NewHybridObjectStore(nil, store)))
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	source := "transient/video/v1/" + strings.Repeat("1", 32)
	target := "artifact/file/v1/" + strings.Repeat("2", 32)
	api.objects[source] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
	api.getErr, api.putErr = errors.New("no media GET"), errors.New("no media PUT")
	stored, meta, err := storeOnlineVideoArchive(context.Background(), &model.Task{Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultObjectKey: source}}, target)
	require.NoError(t, err)
	require.EqualValues(t, 14, stored.SizeBytes)
	require.Equal(t, "video/mp4", meta.ContentType)
	require.Equal(t, api.objects[source].Body, api.objects[target].Body)
	require.NoError(t, store.Delete(context.Background(), target))
	_, err = store.Head(context.Background(), source)
	require.NoError(t, err)
}

func TestCOSVideoArchiveUsesWorkerAndDoesNotFallBackToAPIOnFailure(t *testing.T) {
	store := primaryCOSFixture(t)
	source := common.COSPrimaryVideoPrefix + strings.Repeat("3", 32)
	store.api.(*fakeS3).objects[source] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
	store.api.(*fakeS3).getErr = errors.New("must not read COS media on API")
	api := newFakeS3()
	destination := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	t.Cleanup(SetArtifactObjectStoreForTest(destination))
	target := "artifact/file/v1/" + strings.Repeat("4", 32)
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/internal/video-archive", r.URL.Path)
		w.WriteHeader(502)
		_, _ = w.Write([]byte(`{"error":"transfer_failed"}`))
	})
	delivery := getImageDelivery()
	destination.deliveryBaseURL, destination.keyring = delivery.deliveryBaseURL, delivery.keyring
	_, _, err := storeOnlineVideoArchive(context.Background(), &model.Task{Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultObjectKey: source}}, target)
	require.ErrorContains(t, err, "transfer_failed")
	require.Zero(t, api.puts)
}

func TestPublicOnlineVideoArchiveKeepsChannelKeyOnAPIAndUsesWorker(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	channel := &model.Channel{Type: constant.ChannelTypeDoubaoVideo, Key: "must-not-leave-api"}
	require.NoError(t, db.Create(channel).Error)
	api := newFakeS3()
	api.getErr, api.putErr = errors.New("no API GET"), errors.New("no API PUT")
	store := NewR2ObjectStoreWithClients(api, nil, ObjectStorageSettings{Bucket: "bucket"})
	t.Cleanup(SetArtifactObjectStoreForTest(store))
	target := "artifact/file/v1/" + strings.Repeat("5", 32)
	calls := 0
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/internal/video-archive", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NotContains(t, string(body), channel.Key)
		api.objects[target] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
		io.WriteString(w, `{"size":14}`)
	})
	d := getImageDelivery()
	store.deliveryBaseURL, store.keyring = d.deliveryBaseURL, d.keyring
	stored, _, err := storeOnlineVideoArchive(context.Background(), &model.Task{ChannelId: channel.Id, Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultURL: "https://source.example/video.mp4"}}, target)
	require.NoError(t, err)
	require.EqualValues(t, 14, stored.SizeBytes)
	require.Equal(t, 1, calls)
	require.Zero(t, api.puts)
}
