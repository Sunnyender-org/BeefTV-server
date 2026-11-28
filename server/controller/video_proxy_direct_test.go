package controller

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDirectPrimaryAndBackupRetainTaskPermissionAndIdentity(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoDelivery{}))
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	source := "https://203.0.113.8/original.mp4"
	task := model.Task{TaskID: "direct-paid-original", SiteMarket: "enterprise", UserId: 1, Quota: 123,
		Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess, FinishTime: time.Now().Unix(),
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7, WalletMarket: "enterprise", BillingState: model.TaskBillingSettled, VideoDeliveryState: "pending"}}
	task.SetData(map[string]any{"content": map[string]any{"video_url": source}})
	require.NoError(t, model.DB.Create(&task).Error)
	request := func(userID, tokenID int, host, mode string) (int, http.Header) {
		path := "/v1/videos/" + task.TaskID + "/content"
		if mode != "" {
			path += "?delivery=" + mode
		}
		c, rec := newAuthenticatedContext(t, http.MethodGet, path, nil, userID)
		c.Request.Host = host
		c.Request.Header.Set(service.DirectVideoDeliveryHeader, "direct")
		c.Set("token_id", tokenID)
		c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		VideoProxy(c)
		return rec.Code, rec.Header()
	}
	for _, caller := range []struct {
		userID, tokenID int
		host            string
	}{
		{2, 7, "enterprise.beefapi.com"}, {1, 8, "enterprise.beefapi.com"}, {1, 7, "beefapi.com"},
	} {
		status, header := request(caller.userID, caller.tokenID, caller.host, "")
		require.Equal(t, http.StatusNotFound, status)
		require.Empty(t, header.Get("Location"))
	}
	status, header := request(1, 7, "enterprise.beefapi.com", "")
	require.Equal(t, http.StatusFound, status)
	require.Equal(t, source, header.Get("Location"))
	require.Equal(t, "no-store", header.Get("Cache-Control"))
	legacy, legacyRecorder := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/"+task.TaskID+"/content", nil, 1)
	legacy.Request.Host = "enterprise.beefapi.com"
	legacy.Set("token_id", 7)
	legacy.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	VideoProxy(legacy)
	require.Equal(t, http.StatusServiceUnavailable, legacyRecorder.Code, "old clients keep waiting for owned storage")
	require.Empty(t, legacyRecorder.Header().Get("Location"))
	for _, mode := range []string{"backup", "proxy"} {
		status, header = request(1, 7, "enterprise.beefapi.com", mode)
		require.Equal(t, http.StatusServiceUnavailable, status)
		require.Empty(t, header.Get("Location"))
		require.Equal(t, "5", header.Get("Retry-After"))
	}
	var original model.Task
	require.NoError(t, model.DB.First(&original, task.ID).Error)
	require.Equal(t, task.PrivateData, original.PrivateData)
	require.Equal(t, task.Quota, original.Quota)
	task.PrivateData.VideoDeliveryState = ""
	require.NoError(t, model.DB.Model(&task).Update("private_data", task.PrivateData).Error)
	status, header = request(1, 7, "enterprise.beefapi.com", "backup")
	require.Equal(t, http.StatusBadGateway, status)
	require.Empty(t, header.Get("Location"), "an absent archive must not repeat the failed provider route")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	// A ready archive is still read from owned storage when the direct attempt
	// has failed. Missing/pending COS never redirects the retry back to TOS.
	base := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
	key := "transient/video/v1/1234567890abcdef1234567890abcdef"
	_, err := base.Put(context.Background(), key, strings.NewReader("original-mp4"), "video/mp4")
	require.NoError(t, err)
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(base))
	store := &cosControllerAPI{}
	t.Cleanup(service.SetCOSVideoStoreForTest(service.NewCOSVideoStoreWithClients(store, store, "beeftv-video-1234567890")))
	task.PrivateData.ResultObjectKey, task.PrivateData.VideoDeliveryState = key, "ready"
	require.NoError(t, model.DB.Model(&task).Update("private_data", task.PrivateData).Error)
	job := model.VideoDelivery{TaskID: task.ID, ObjectKey: key, State: "ready", Bytes: 12}
	require.NoError(t, model.DB.Create(&job).Error)
	status, header = request(1, 7, "enterprise.beefapi.com", "backup")
	require.Equal(t, http.StatusFound, status)
	require.Contains(t, header.Get("Location"), "images.example.invalid")
	require.NoError(t, model.DB.Model(&job).Update("cos_state", "ready").Error)
	for i := 0; i < 2; i++ {
		status, header = request(1, 7, "enterprise.beefapi.com", "backup")
		require.Equal(t, http.StatusFound, status)
		require.Contains(t, header.Get("Location"), ".cos.ap-guangzhou.myqcloud.com/")
	}
	require.Equal(t, 2, store.signs, "each retry must obtain a new storage signature")
	status, header = request(1, 7, "enterprise.beefapi.com", "")
	require.Equal(t, http.StatusFound, status)
	require.Contains(t, header.Get("Location"), ".cos.ap-guangzhou.myqcloud.com/", "COS is primary even when the client requests direct delivery")
	task.Properties.Deleted = true
	require.NoError(t, model.DB.Model(&task).Update("properties", task.Properties).Error)
	status, header = request(1, 7, "enterprise.beefapi.com", "")
	require.Equal(t, http.StatusNotFound, status)
	require.Empty(t, header.Get("Location"))
}
