package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestManagedAudioCloudTransferAndQueryUseMetadataOnly(t *testing.T) {
	caller, _, task := videoProjectionFixture(t)
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	key := common.COSPrimaryVideoPrefix + strings.Repeat("a", 32)
	task.Platform = constant.TaskPlatformManagedAudio
	task.Action = "audio_generate"
	require.NoError(t, task.Update())
	calls := 0
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Less(t, len(raw), 4096)
		var control struct {
			MediaType string `json:"media_type"`
			MaxBytes  int64  `json:"max_bytes"`
		}
		require.NoError(t, common.Unmarshal(raw, &control))
		require.Equal(t, "audio", control.MediaType)
		require.Equal(t, MaxManagedAudioBytes, control.MaxBytes)
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("audio"), ContentType: "audio/mpeg"}
		fake.metadata[key] = map[string]string{"expected-bytes": "5"}
		fake.mu.Unlock()
		io.WriteString(w, `{"size":5}`)
	})
	for range 2 {
		size, err := store.TransferAudio(context.Background(), &model.VideoDelivery{ObjectKey: key, SourceURL: "https://media.example/audio.mp3"})
		require.NoError(t, err)
		require.EqualValues(t, 5, size)
	}
	require.Equal(t, 1, calls)
	task.PrivateData.ResultObjectKey = key
	task.PrivateData.VideoDeliveryState = "ready"
	require.NoError(t, task.Update())
	fake.getErr = errors.New("media byte reads are forbidden")
	for range 3 {
		out, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "audio")
		require.NoError(t, err)
		require.Equal(t, "completed", out.Status)
		require.Len(t, out.Outputs, 1)
		require.Equal(t, "audio", out.Outputs[0].Kind)
		require.Contains(t, out.Outputs[0].URL, ".cos.ap-guangzhou.myqcloud.com/")
		require.Equal(t, 100, *out.ChargedQuota)
	}
	_, err := ResolveManagedTask(context.Background(), caller, "video/attempt", "video")
	require.ErrorIs(t, err, ErrMediaTaskNotFound)
	task.Properties.Deleted = true
	require.NoError(t, task.Update())
	_, err = ResolveManagedTask(context.Background(), caller, "video/attempt", "audio")
	require.ErrorIs(t, err, ErrMediaTaskNotFound)
	require.Equal(t, 1, calls)
}

func TestManagedAudioStorageDoesNotAcceptVideoOrUnverifiedLength(t *testing.T) {
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	key := common.COSPrimaryVideoPrefix + strings.Repeat("b", 32)
	fake.objects[key] = memoryStoredObject{Body: []byte("audio"), ContentType: "video/mp4"}
	fake.metadata[key] = map[string]string{"expected-bytes": "5"}
	_, err := managedAudioTaskURL(context.Background(), key)
	require.Error(t, err)
	fake.objects[key] = memoryStoredObject{Body: []byte("audio"), ContentType: "audio/mpeg"}
	fake.metadata[key] = map[string]string{"expected-bytes": "6"}
	_, err = managedAudioTaskURL(context.Background(), key)
	require.Error(t, err)
}

func TestManagedAudioRecoveryFromTaskDataAndDeadlinePreservesLastError(t *testing.T) {
	_, _, task := videoProjectionFixture(t)
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	prevStore := cosVideoStore
	cosVideoStore = store
	t.Cleanup(func() { cosVideoStore = prevStore })

	key := common.COSPrimaryVideoPrefix + strings.Repeat("c", 32)
	audioURL := "https://speech-1250000002.cos.accelerate.myqcloud.com/speech/sample.mp3"
	task.Platform = constant.TaskPlatformManagedAudio
	task.Action = "audio_synthesize"
	task.Data = []byte(`{"task_id":"task_sample","status":"SUCCESS","url":"` + audioURL + `"}`)
	task.PrivateData.ResultURL = ""
	task.PrivateData.VideoDeliveryState = "failed"
	require.NoError(t, task.Update())

	job := model.VideoDelivery{
		TaskID:    task.ID,
		State:     "failed",
		LastError: "invalid_transfer",
		ObjectKey: key,
	}
	require.NoError(t, model.DB.Create(&job).Error)

	// RetryFailedVideoDelivery must recover SourceURL from task.Data["url"].
	reconcileRecentFailedManagedAudioDeliveries(context.Background())
	state, err := model.RetryFailedVideoDelivery(model.DB, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, "pending", state)

	claimed, err := model.ClaimVideoDelivery(model.DB, time.Now().Unix()+1)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, audioURL, claimed.SourceURL)

	// If deadline has already expired after a previous error, transferVideoJob preserves LastError.
	claimed.LastError = "invalid_transfer"
	claimed.Deadline = 1
	_, err = transferVideoJob(context.Background(), claimed)
	var controlErr *videoTransferError
	require.ErrorAs(t, err, &controlErr)
	require.Equal(t, "invalid_transfer", controlErr.Code)

	// With valid deadline and empty job.SourceURL, transferVideoJob recovers from task.Data["url"].
	claimed.Deadline = 4102444800
	claimed.SourceURL = ""
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("audio-mp3"), ContentType: "audio/mpeg"}
		fake.metadata[key] = map[string]string{"expected-bytes": "9"}
		fake.mu.Unlock()
		_, _ = io.WriteString(w, `{"size":9}`)
	})
	size, err := transferVideoJob(context.Background(), claimed)
	require.NoError(t, err)
	require.EqualValues(t, 9, size)
}
