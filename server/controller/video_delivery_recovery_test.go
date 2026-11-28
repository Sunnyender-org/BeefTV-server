package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestReconcileVideoRetriesDeliveryWithoutBillingMutation(t *testing.T) {
	setupArtifactControllerTestDB(t)
	previousRedis, previousLogDB := common.RedisEnabled, model.LOG_DB
	common.RedisEnabled, model.LOG_DB = false, model.DB
	t.Cleanup(func() { common.RedisEnabled, model.LOG_DB = previousRedis, previousLogDB })
	require.NoError(t, model.DB.AutoMigrate(&model.VideoDelivery{}, &model.Log{}))
	task := model.Task{TaskID: "saved-video", Status: model.TaskStatusSuccess, Platform: model.DoubaoVideoTaskPlatform(), Quota: 12345,
		PrivateData: model.TaskPrivateData{VideoDeliveryState: "failed", BillingState: model.TaskBillingSettled, UpstreamTaskID: "original-provider-task"},
		Data:        []byte(`{"content":{"video_url":"https://video.example/original.mp4"}}`)}
	require.NoError(t, model.DB.Create(&task).Error)
	require.NoError(t, model.DB.Create(&model.VideoDelivery{TaskID: task.ID, State: "failed", LastError: "invalid_source", ObjectKey: "original-key"}).Error)
	for i := 0; i < 2; i++ {
		c, rec := newAuthenticatedContext(t, http.MethodPost, "/api/task/video_reconcile", map[string]string{"task_id": "saved-video", "action": "retry_delivery", "reason": "Verified original provider media source"}, 1)
		ReconcileVideoTask(c)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"delivery_status":"pending"`)
	}
	var after model.Task
	require.NoError(t, model.DB.First(&after, task.ID).Error)
	require.Equal(t, task.Quota, after.Quota)
	require.Equal(t, model.TaskBillingSettled, after.PrivateData.BillingState)
	require.Equal(t, "original-provider-task", after.PrivateData.UpstreamTaskID)
	var count int64
	require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeSystem).Count(&count).Error)
	require.EqualValues(t, 2, count, "operator recovery attempts must be audited")
}
