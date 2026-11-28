package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestOnlineVideoArchivePolledManagedResult(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "managed-result"}).Error)
	store := NewLocalObjectStore(t.TempDir())
	defer SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))()
	defer SetManagedVideoObjectStoreForTest(store)()
	key := "transient/video/v1/" + strings.Repeat("a", 32)
	_, err := store.Put(context.Background(), key, strings.NewReader("video-bytes"), "video/mp4")
	require.NoError(t, err)
	a, err := model.CreateArtifact(&model.Artifact{UserId: 1, TaskID: "managed-task", Status: model.ArtifactStatusUploading, Type: model.ArtifactTypeVideo, SizeBytes: 100000000})
	require.NoError(t, err)
	task := &model.Task{UserId: 1, TaskID: "managed-task", Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultObjectKey: key, ResultURL: "https://must-not-fetch.invalid/proxy", VideoDeliveryState: "ready"}}
	op := &model.OnlineTaskOperation{UserId: 1, TaskID: task.TaskID, ArtifactPublicID: a.PublicID, Operation: constant.TaskActionText2Video, IdempotencyKeyHash: "managed", RequestHash: "managed"}
	require.NoError(t, db.Create(op).Error)
	require.NoError(t, archiveOnlineExperienceVideoImpl(context.Background(), &OnlineExperienceTaskSnapshot{Task: task, Operation: op, Artifact: a}))
	a, err = model.GetArtifactByPublicID(1, a.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusReady, a.Status)
	require.EqualValues(t, 11, a.SizeBytes)
	_, err = model.GetArtifactByPublicID(2, a.PublicID)
	require.Error(t, err)
}

func TestOnlineVideoPolledProxyUsesAuthenticatedChannelContent(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/videos/upstream-1/content", r.URL.Path)
		require.Equal(t, "Bearer task-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("result-video"))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	settings.AllowedPorts = []string{u.Port()}
	db := setupOnlineExperienceVideoSubmitDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Key: "unused-current-key", BaseURL: &server.URL}
	require.NoError(t, db.Create(ch).Error)
	task := &model.Task{UserId: 1, TaskID: "public-task", ChannelId: ch.Id, Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-1", Key: "task-key", ResultURL: "https://must-not-fetch.invalid/v1/videos/public-task/content"}}
	payload, mime, err := loadOnlineExperienceVideoBytes(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, "result-video", string(payload))
	require.Equal(t, "video/mp4", mime)
}

func TestOnlineVideoResultBlocksPrivateDownloadAndCredentialRedirect(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost"+strings.TrimPrefix(r.Host, "127.0.0.1")+"/elsewhere", http.StatusFound)
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	settings.AllowedPorts = []string{u.Port()}
	_, _, err := downloadOnlineVideoResult(context.Background(), server.URL, "")
	require.Error(t, err)
	settings.AllowPrivateIp = true
	_, _, err = downloadOnlineVideoResult(context.Background(), server.URL, "Bearer test-key")
	require.Error(t, err)
	_, _, err = onlineVideoResultLocation(&model.Task{PrivateData: model.TaskPrivateData{ResultURL: "https://beefapi.com/v1/videos/task/content"}}, &model.Channel{Type: constant.ChannelTypeDoubaoVideo})
	require.Error(t, err)
}

func TestOnlineVideoFailureReleasesReservation(t *testing.T) {
	for _, terminalPoll := range []bool{false, true} {
		t.Run(map[bool]string{false: "dispatch", true: "poll"}[terminalPoll], func(t *testing.T) {
			db := setupOnlineExperienceVideoSubmitDB(t)
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "failed-video"}).Error)
			a, err := model.CreateArtifact(&model.Artifact{UserId: 1, TaskID: "failed-task", Status: model.ArtifactStatusUploading, Type: model.ArtifactTypeVideo, SizeBytes: 100000000})
			require.NoError(t, err)
			task := &model.Task{UserId: 1, TaskID: "failed-task", Status: model.TaskStatusSubmitting}
			require.NoError(t, db.Create(task).Error)
			require.NoError(t, db.Create(&model.VideoSubmission{ID: task.TaskID, PublicTaskID: task.TaskID, UserID: 1, State: "submitting"}).Error)
			op := &model.OnlineTaskOperation{UserId: 1, TaskID: task.TaskID, ArtifactPublicID: a.PublicID, Operation: constant.TaskActionText2Video, IdempotencyKeyHash: "failure", RequestHash: "failure"}
			require.NoError(t, db.Create(op).Error)
			if terminalPoll {
				task.Status = model.TaskStatusFailure
				require.NoError(t, db.Save(task).Error)
				require.NoError(t, archiveOnlineExperienceVideoImpl(context.Background(), &OnlineExperienceTaskSnapshot{Task: task, Operation: op, Artifact: a}))
			} else {
				require.NoError(t, FailOnlineExperienceVideoSubmit(1, task.TaskID, "failed", "failed"))
			}
			a, err = model.GetArtifactByPublicID(1, a.PublicID)
			require.NoError(t, err)
			require.Equal(t, model.ArtifactStatusFailed, a.Status)
			if !terminalPoll {
				var submission model.VideoSubmission
				require.NoError(t, db.First(&submission, "id = ?", task.TaskID).Error)
				require.Equal(t, "failed", submission.State)
			}
			require.Zero(t, a.SizeBytes)
			usage, err := GetOnlineArtifactStorageUsage(1)
			require.NoError(t, err)
			require.Zero(t, usage.ReservedBytes)
			_, err = CreateGeneratedArtifactReservation(&model.Artifact{UserId: 1, TaskID: "second", Type: model.ArtifactTypeVideo, Status: model.ArtifactStatusUploading}, 100000000)
			require.NoError(t, err)
		})
	}
}

func TestOnlineVideoArchivePolledHTTPSResult(t *testing.T) {
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("polled-video"))
	}))
	defer server.Close()
	httpClient.Transport = server.Client().Transport
	u, _ := url.Parse(server.URL)
	settings.AllowedPorts = []string{u.Port()}
	db := setupOnlineExperienceVideoSubmitDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "https-video"}).Error)
	ch := &model.Channel{Type: constant.ChannelTypeDoubaoVideo, Key: "never-send-provider-key"}
	require.NoError(t, db.Create(ch).Error)
	defer SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))()
	a, err := model.CreateArtifact(&model.Artifact{UserId: 1, TaskID: "https-task", Status: model.ArtifactStatusUploading, Type: model.ArtifactTypeVideo, SizeBytes: 100000000})
	require.NoError(t, err)
	task := &model.Task{UserId: 1, TaskID: "https-task", ChannelId: ch.Id, Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultURL: server.URL + "/polled.mp4"}}
	op := &model.OnlineTaskOperation{UserId: 1, TaskID: task.TaskID, ArtifactPublicID: a.PublicID, Operation: constant.TaskActionText2Video, IdempotencyKeyHash: "https", RequestHash: "https"}
	require.NoError(t, db.Create(op).Error)
	require.NoError(t, archiveOnlineExperienceVideoImpl(context.Background(), &OnlineExperienceTaskSnapshot{Task: task, Operation: op, Artifact: a}))
	a, err = model.GetArtifactByPublicID(1, a.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusReady, a.Status)
	require.EqualValues(t, 12, a.SizeBytes)
}
