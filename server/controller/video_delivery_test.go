package controller

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestManagedVideoURLWaitsThenRedirectsR2WithoutProxying(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoDelivery{}))
	key := "transient/video/v1/" + strings.Repeat("7", 32)
	task := &model.Task{TaskID: "delivery-routing", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: model.TaskPrivateData{TokenId: 7, BillingState: model.TaskBillingSettled, VideoDeliveryState: "pending"}}
	require.NoError(t, model.DB.Create(task).Error)
	job := &model.VideoDelivery{TaskID: task.ID, State: "pending", Deadline: time.Now().Unix() + 3600, SourceURL: "https://video.example/source.mp4", ObjectKey: key}
	require.NoError(t, model.DB.Create(job).Error)
	check := func(status int, want string) {
		c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/"+task.TaskID+"/content", nil, 1)
		c.Set("token_id", 7)
		c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		VideoProxy(c)
		require.Equal(t, status, rec.Code)
		require.Equal(t, want, rec.Header().Get("Location"))
		if status == http.StatusFound {
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		} else {
			require.Equal(t, "5", rec.Header().Get("Retry-After"))
		}
	}
	check(http.StatusServiceUnavailable, "")
	store := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
	_, err := store.Put(context.Background(), key, strings.NewReader("mp4"), "video/mp4")
	require.NoError(t, err)
	restore := service.SetManagedVideoObjectStoreForTest(store)
	defer restore()
	claimed, err := model.ClaimVideoDelivery(model.DB, time.Now().Unix())
	require.NoError(t, err)
	require.NoError(t, model.CompleteVideoDelivery(model.DB, claimed, 3))
	check(http.StatusFound, "https://images.example.invalid/o/video-token")
}
