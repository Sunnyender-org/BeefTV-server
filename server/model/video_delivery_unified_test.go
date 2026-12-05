package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestVideoDeliveryAllProvidersAndLegacyBillingAreIndependent(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	db := deliveryDB(t)
	for i, platform := range []constant.TaskPlatform{"1", "24", "45", "48", "50", "53", "54", "55", "56", "58", "72", "future-video-provider"} {
		task := Task{TaskID: fmt.Sprintf("original-%d", i), Platform: platform, SiteMarket: "global", Status: TaskStatusSuccess, Quota: 987,
			Properties: Properties{OriginModelName: "arbitrary-model"}, PrivateData: TaskPrivateData{ResultURL: "https://cdn.provider.example/video.mp4", UpstreamTaskID: "same-original-provider-id"}}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, EnsureVideoDelivery(db, &task))
		require.NoError(t, EnsureVideoDelivery(db, &task))
		job, err := ClaimVideoDelivery(db, time.Now().Unix())
		require.NoError(t, err)
		require.NotNil(t, job)
		require.Equal(t, task.ID, job.TaskID)
		require.NoError(t, CompleteVideoDelivery(db, job, 123))
		var saved Task
		require.NoError(t, db.First(&saved, task.ID).Error)
		require.Empty(t, saved.PrivateData.BillingState, "unknown legacy settlement must remain unknown")
		require.Equal(t, task.Quota, saved.Quota)
		require.Equal(t, task.PrivateData.UpstreamTaskID, saved.PrivateData.UpstreamTaskID)
		require.Equal(t, task.PrivateData.ResultURL, saved.PrivateData.ResultURL)
		require.NoError(t, db.First(job, job.ID).Error)
		require.Empty(t, job.COSState, "COS primary does not enqueue a redundant copy")
		require.True(t, common.IsCOSPrimaryVideoKey(job.ObjectKey))
		// Remove only this completed fixture job.
		require.NoError(t, db.Delete(job).Error)
	}
}

func TestVideoDeliveryReusesExistingObjectAndExcludesNonVideoAndExternal(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	db := deliveryDB(t)
	for i, excluded := range []constant.TaskPlatform{constant.TaskPlatformSuno, constant.TaskPlatformSyncImage, constant.TaskPlatformPresentation, constant.TaskPlatformOnlineImage} {
		task := Task{TaskID: fmt.Sprint("excluded-", i), Platform: excluded, Status: TaskStatusSuccess}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, enqueueVideoDelivery(db, &task))
		require.Empty(t, task.PrivateData.VideoDeliveryState)
	}
	external := Task{Platform: "future-video-provider", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{ExternalVideoOutput: true}}
	require.NoError(t, db.Create(&external).Error)
	require.ErrorIs(t, EnsureVideoDelivery(db, &external), ErrVideoDeliveryUnavailable)
	task := Task{Platform: "future-video-provider", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{ResultObjectKey: "transient/video/v1/" + strings.Repeat("a", 32)}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, EnsureVideoDelivery(db, &task))
	var job VideoDelivery
	require.NoError(t, db.Where("task_id = ?", task.ID).First(&job).Error)
	require.Equal(t, "ready", job.State)
	require.Equal(t, task.PrivateData.ResultObjectKey, job.ObjectKey)
	require.Empty(t, job.SourceURL)
	require.Equal(t, "pending", job.COSState)
}

func TestVideoDeliveryRetainsCredentialOnlyInPrivateOriginalSource(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	db := deliveryDB(t)
	task := Task{Platform: "future-video-provider", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{Key: "secret/key", ResultURL: "https://provider.example/video?key=secret%2fkey"}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, EnsureVideoDelivery(db, &task))
	var job VideoDelivery
	require.NoError(t, db.Where("task_id = ?", task.ID).First(&job).Error)
	require.Empty(t, job.SourceURL, "server key must never go to the transfer Worker")
	require.Empty(t, task.DirectVideoSource())
	require.Equal(t, "https://provider.example/video?key=secret%2fkey", task.PrivateData.ResultURL)
}

func TestVideoDeliverySkipsDirectDeliveryTasks(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	db := deliveryDB(t)

	task := Task{
		TaskID:   "direct-seedance-fast",
		Platform: DoubaoVideoTaskPlatform(),
		Status:   TaskStatusSuccess,
		Properties: Properties{
			OriginModelName: "seedance-2.0-fast",
		},
		PrivateData: TaskPrivateData{
			MediaProtocol:       constant.ManagedMediaProtocolV1,
			BillingState:        TaskBillingSettled,
			DirectVideoDelivery: true,
			ResultURL:           "https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/video.mp4?X-Tos-Expires=86400",
		},
	}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, enqueueVideoDelivery(db, &task))
	require.Empty(t, task.PrivateData.VideoDeliveryState)
	require.ErrorIs(t, EnsureVideoDelivery(db, &task), ErrVideoDeliveryUnavailable)
	_, err := RetryFailedVideoDelivery(db, task.TaskID)
	require.ErrorIs(t, err, ErrVideoDeliveryUnavailable)

	var count int64
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&count).Error)
	require.Zero(t, count, "direct video delivery must never create a COS transfer outbox row")
}
