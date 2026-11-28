package service

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestLegacyVideoRefreshSendsNewPublicURLToWorkerWithoutAPIMediaTraffic(t *testing.T) {
	for _, scenario := range []string{"valid", "missing", "wrong-size"} {
		t.Run(scenario, func(t *testing.T) { testLegacyVideoRefresh(t, scenario) })
	}
}

func testLegacyVideoRefresh(t *testing.T, scenario string) {
	setupVideoContentDB(t)
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://provider.example")
	queries := 0
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		queries++
		return &videoContentAdaptor{result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: "https://source.example/refreshed.mp4"}}
	}
	api := newFakeS3()
	api.getErr, api.putErr = errors.New("no API GET"), errors.New("no API PUT")
	key := "transient/video/v1/" + strings.Repeat("9", 32)
	calls := 0
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		// The wire payload uses snake_case, not model persistence tags.
		var control struct {
			SourceURL string `json:"source_url"`
		}
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, common.Unmarshal(body, &control))
		if calls == 1 {
			require.Equal(t, "https://source.example/expired.mp4", control.SourceURL)
			w.WriteHeader(422)
			io.WriteString(w, `{"error":"source_invalid"}`)
			return
		}
		require.Equal(t, "https://source.example/refreshed.mp4", control.SourceURL)
		if scenario == "valid" {
			api.objects[key] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
		}
		if scenario == "wrong-size" {
			api.objects[key] = memoryStoredObject{Body: []byte("short"), ContentType: "video/mp4"}
		}
		io.WriteString(w, `{"size":14}`)
	})
	d := getImageDelivery()
	store := NewR2ObjectStoreWithAPI(api, ObjectStorageSettings{Bucket: "bucket", DeliveryBaseURL: d.deliveryBaseURL, Keyring: d.keyring})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	size, err := transferVideoJob(context.Background(), &model.VideoDelivery{TaskID: task.ID, ObjectKey: key, SourceURL: "https://source.example/expired.mp4", Deadline: time.Now().Unix() + 60})
	if scenario == "valid" {
		require.NoError(t, err)
		require.EqualValues(t, 14, size)
	} else {
		require.Error(t, err)
		require.Zero(t, size)
	}
	require.Equal(t, 1, queries)
	require.Equal(t, 2, calls)
}

func TestVideoTransferRetryNeverPublishesUnverifiedLeftoverObject(t *testing.T) {
	setupVideoContentDB(t)
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://vertex.example")
	queries := 0
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		queries++
		return &videoContentAdaptor{result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte("original-video"))}}
	}
	api := newFakeS3()
	api.deleteErr = errors.New("storage delete temporarily unavailable")
	store := NewR2ObjectStoreWithAPI(api, ObjectStorageSettings{Bucket: "bucket"})
	corrupt := &videoCorruptReceiptStore{R2ObjectStore: store}
	restore := SetManagedVideoObjectStoreForTest(corrupt)
	t.Cleanup(restore)
	key := "transient/video/v1/1234567890abcdef1234567890abcdef"
	job := &model.VideoDelivery{TaskID: task.ID, ObjectKey: key, Deadline: time.Now().Unix() + 60}
	for attempt := 1; attempt <= 2; attempt++ {
		_, err := transferVideoJob(context.Background(), job)
		require.ErrorContains(t, err, "stored bytes verification failed")
		require.Equal(t, attempt, queries, "an unverified leftover must be fetched and checked again")
		_, err = store.Head(context.Background(), key)
		require.NoError(t, err, "failed delete leaves an object whose size and MIME are insufficient proof")
	}
	require.Equal(t, 2, corrupt.deletes)
	restore()
	restore = SetManagedVideoObjectStoreForTest(store)
	t.Cleanup(restore)
	size, err := transferVideoJob(context.Background(), job)
	require.NoError(t, err)
	require.EqualValues(t, len("original-video"), size)
	require.Equal(t, 3, queries)
	reader, _, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, "original-video", string(got))
	var after model.Task
	require.NoError(t, model.DB.First(&after, task.ID).Error)
	require.Empty(t, after.PrivateData.ResultObjectKey, "only the fenced completion publishes a verified object")
	require.Equal(t, task.Quota, after.Quota)
}
