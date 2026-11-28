package model

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestVideoHealthQueryExamplesAreBoundedAndCurrent(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	now := time.Now()
	for i := 0; i < 9; i++ {
		task := pollTask(t, 800+i, 343)
		task.PrivateData.Key = "private-credential"
		task.Properties.Input = "private-prompt"
		task.SubmitTime = now.Add(-time.Duration(i) * time.Hour).Unix()
		if i == 8 {
			task.Status = TaskStatusSuccess
		}
		require.NoError(t, DB.Save(task).Error)
		failures := 7
		if i == 7 {
			failures = 4
		}
		require.NoError(t, DB.Create(&VideoPoll{TaskID: task.ID, ChannelID: 343, Active: true, Failures: failures,
			LastHTTPCode: 200, LastErrorCode: "permission_error", LastErrorDetail: "供应商分组异常"}).Error)
	}
	h, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, h.QueryFailureExamples, 5)
	require.Equal(t, "poll-806", h.QueryFailureExamples[0].TaskID)
	for _, example := range h.QueryFailureExamples {
		require.Equal(t, 200, example.HTTPCode)
		require.Equal(t, "permission_error", example.ErrorCode)
		require.Equal(t, "供应商分组异常", example.Reason)
	}
	require.NotContains(t, fmt.Sprint(h), "private-")
}

func TestVideoHealthSeparatesPollingDeliveryAndUncertainSubmission(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoSubmission{}))
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	now := time.Now()
	task := pollTask(t, 1, 254)
	require.NoError(t, DB.Model(task).Update("submit_time", now.Add(-time.Hour).Unix()).Error)
	require.NoError(t, DB.Create(&VideoPoll{TaskID: task.ID, ChannelID: 254, Active: true, NextPollAt: now.Add(-time.Minute).UnixMilli(), Failures: 5}).Error)
	require.NoError(t, DB.Create(&VideoSubmission{ID: "unknown", State: "unknown"}).Error)
	h, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 1, h.InFlight)
	require.EqualValues(t, 3600, h.OldestTaskAgeSeconds)
	require.EqualValues(t, 60, h.OldestPollOverdueSeconds)
	require.EqualValues(t, 1, h.PollsWithConsecutiveErrors)
	require.EqualValues(t, 1, h.UnresolvedSubmissions)
	require.Zero(t, h.Saving)
	require.NoError(t, DB.Model(task).Updates(map[string]any{"status": TaskStatusSuccess, "finish_time": now.Add(-6 * time.Minute).Unix()}).Error)
	require.NoError(t, DB.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Update("active", false).Error)
	require.NoError(t, DB.Create(&VideoDelivery{TaskID: task.ID, State: "pending"}).Error)
	h, err = ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.Zero(t, h.InFlight)
	require.Zero(t, h.PollsDue)
	require.EqualValues(t, 1, h.SuccessfulTasks24h)
	require.EqualValues(t, 1, h.Saving)
	require.EqualValues(t, 360, h.OldestSavingAgeSeconds)
}

func TestVideoHealthReportsUnfulfilledDeliveryBeyondDailyWindow(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	now := time.Now()
	task := pollTask(t, 99, 343)
	require.NoError(t, DB.Model(task).Updates(map[string]any{"status": TaskStatusSuccess, "finish_time": now.Add(-25 * time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&VideoDelivery{TaskID: task.ID, State: "failed", LastError: "invalid_source"}).Error)
	h, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 1, h.SavingFailed)
	require.Zero(t, h.SavingFailed24h)
	require.Len(t, h.SavingFailureExamples, 1)
	require.Equal(t, task.TaskID, h.SavingFailureExamples[0].TaskID)
	require.Equal(t, "invalid_source", h.SavingFailureExamples[0].Reason)
	require.NoError(t, DB.Model(&VideoDelivery{}).Where("task_id = ?", task.ID).Update("state", "ready").Error)
	h, err = ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.Zero(t, h.SavingFailed)
}

func TestVideoHealthSubmissionExamplesAreBoundedAndExcludeCompletedTasks(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	now := time.Now()
	for i := 1; i <= 7; i++ {
		task := pollTask(t, 100+i, 343)
		status := TaskStatusReconciling
		if i == 7 {
			status = TaskStatusSuccess
		}
		require.NoError(t, DB.Model(task).Updates(map[string]any{"status": status, "submit_time": now.Add(-time.Duration(i) * time.Minute).Unix()}).Error)
		require.NoError(t, DB.Create(&VideoSubmission{
			ID: task.TaskID, PublicTaskID: task.TaskID, TaskID: task.ID, ChannelID: 343,
			State: "unknown", CreatedAt: now.Add(-time.Duration(i) * time.Minute).Unix(),
		}).Error)
	}
	h, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 6, h.UnresolvedSubmissions)
	require.Len(t, h.UnresolvedSubmissionExamples, 5)
	var oldest Task
	require.NoError(t, DB.Where("status = ?", TaskStatusReconciling).Order("submit_time ASC").First(&oldest).Error)
	require.Equal(t, oldest.TaskID, h.UnresolvedSubmissionExamples[0].TaskID)
	require.Equal(t, 343, h.UnresolvedSubmissionExamples[0].ChannelID)
}
