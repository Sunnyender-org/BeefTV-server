package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFalUpscalePublishAndInvoiceScheduleRollbackTogether(t *testing.T) {
	pollDB(t)
	task := pollTask(t, 1, 1)
	task.Platform = constant.TaskPlatformFalUpscale
	task.PrivateData.UpstreamTaskID = "original-upscale"
	require.NoError(t, task.Update())
	result := *task
	result.Status, result.Progress, result.FinishTime = TaskStatusSuccess, "100%", time.Now().Unix()
	result.PrivateData.ResultURL = "https://v3.fal.media/original.png"
	result.Data = []byte(`{"status":"COMPLETED"}`)
	failure := errors.New("schedule write failed")
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("topaz:reject-schedule", func(tx *gorm.DB) {
		if tx.Statement.Table == "video_polls" {
			tx.AddError(failure)
		}
	}))
	t.Cleanup(func() { DB.Callback().Create().Remove("topaz:reject-schedule") })
	won, err := PublishFalUpscaleResult(context.Background(), &result, task.Status, nil)
	require.ErrorIs(t, err, failure)
	require.False(t, won)
	var current Task
	require.NoError(t, DB.First(&current, task.ID).Error)
	require.EqualValues(t, TaskStatusInProgress, current.Status)
	require.Empty(t, current.PrivateData.ResultURL)
	var count int64
	require.NoError(t, DB.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, DB.Callback().Create().Remove("topaz:reject-schedule"))
	won, err = PublishFalUpscaleResult(context.Background(), &result, task.Status, nil)
	require.NoError(t, err)
	require.True(t, won)
	require.True(t, result.FalUpscaleInvoicePending())
	require.NoError(t, DB.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Update("next_poll_at", 0).Error)
	now := time.Now().UnixMilli()
	old, err := ClaimVideoPoll(context.Background(), 1, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, old)
	require.NoError(t, DB.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Update("lease_until", now-1).Error)
	newer, err := ClaimVideoPoll(context.Background(), 1, now+2, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, newer)
	_, err = CompleteTaskBillingContext(WithVideoPollLease(context.Background(), *old), &result, TaskStatusSuccess, 0, false)
	require.ErrorIs(t, err, ErrVideoPollLeaseLost)
	require.ErrorIs(t, FinishVideoPoll(context.Background(), *old, now, 1, 200, "", "", true), ErrVideoPollLeaseLost)
	var job VideoPoll
	require.NoError(t, DB.First(&job, "task_id = ?", task.ID).Error)
	require.Equal(t, newer.LeaseID, job.LeaseID)
	require.True(t, job.Active)
	require.NoError(t, DB.First(&current, task.ID).Error)
	require.True(t, current.FalUpscaleInvoicePending())
	require.Equal(t, result.PrivateData.ResultURL, current.PrivateData.ResultURL)
}

func TestFalUpscaleImageOutboxRollsBackWithResultAndInvoice(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&ImageTransfer{}))
	task := pollTask(t, 1, 1)
	task.Platform, task.Action = constant.TaskPlatformFalUpscale, "upscale_image"
	task.PrivateData.UpstreamTaskID = "original-image"
	require.NoError(t, task.Update())
	result := *task
	result.Status, result.FinishTime = TaskStatusSuccess, time.Now().Unix()
	result.PrivateData.ResultURL = "https://provider.example/result.png"
	row := transferTestRow("upscale-rollback", result.FinishTime)
	row.TaskID, row.RequestID, row.SourceURL = task.ID, "fal-upscale:"+task.TaskID, result.PrivateData.ResultURL
	failure := errors.New("invoice schedule unavailable")
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("upscale:rollback", func(tx *gorm.DB) {
		if tx.Statement.Table == "video_polls" {
			tx.AddError(failure)
		}
	}))
	t.Cleanup(func() { DB.Callback().Create().Remove("upscale:rollback") })
	won, err := PublishFalUpscaleResult(context.Background(), &result, task.Status, &row)
	require.ErrorIs(t, err, failure)
	require.False(t, won)
	var count int64
	require.NoError(t, DB.Model(&ImageTransfer{}).Where("id = ?", row.ID).Count(&count).Error)
	require.Zero(t, count)
	var current Task
	require.NoError(t, DB.First(&current, task.ID).Error)
	require.Equal(t, task.Status, current.Status)
	require.Empty(t, current.PrivateData.ResultURL)
}
