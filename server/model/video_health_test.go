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

func TestVideoHealthExcludesPurgedAndTerminallyBilledSubmissions(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoSubmission{}))
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	now := time.Now()
	stale := now.Add(-2 * time.Hour).Unix()

	active := pollTask(t, 501, 343)
	require.NoError(t, DB.Model(active).Updates(map[string]any{
		"status":      TaskStatusReconciling,
		"submit_time": stale,
	}).Error)

	billedReconciling := pollTask(t, 502, 343)
	require.NoError(t, DB.Model(billedReconciling).Updates(map[string]any{
		"status":      TaskStatusReconciling,
		"submit_time": stale,
	}).Error)

	rows := []VideoSubmission{
		// Purged historical linked tasks (s.task_id > 0, no matching row in tasks):
		{ID: "purged-unknown-billed", PublicTaskID: "task-purged-1", TaskID: 9001, ChannelID: 343, State: "unknown", ReservedQuota: 100, PublishedLogVersion: 3, CreatedAt: stale, UpdatedAt: stale},
		{ID: "purged-submitting-billed", PublicTaskID: "task-purged-2", TaskID: 9002, ChannelID: 343, State: "submitting", ReservedQuota: 100, PublishedLogVersion: 3, CreatedAt: stale, UpdatedAt: stale},
		{ID: "purged-submitting-unbilled", PublicTaskID: "task-purged-3", TaskID: 9003, ChannelID: 343, State: "submitting", ReservedQuota: 100, PublishedLogVersion: 1, CreatedAt: stale, UpdatedAt: stale},
		// Terminally billed rows must not alert even if linked task or unlinked receipt lingered:
		{ID: "billed-reconciling", PublicTaskID: billedReconciling.TaskID, TaskID: billedReconciling.ID, ChannelID: 343, State: "unknown", ReservedQuota: 100, PublishedLogVersion: 3, CreatedAt: stale, UpdatedAt: stale},
		{ID: "billed-unlinked", PublicTaskID: "task-billed-unlinked", TaskID: 0, ChannelID: 343, State: "unknown", ReservedQuota: 100, PublishedLogVersion: 3, CreatedAt: stale, UpdatedAt: stale},
		// Genuine active unresolved submissions that must still alert:
		{ID: "real-unlinked-unknown", PublicTaskID: "task-real-unlinked", TaskID: 0, ChannelID: 343, State: "unknown", ReservedQuota: 100, PublishedLogVersion: 0, CreatedAt: stale, UpdatedAt: stale},
		{ID: "real-linked-reconciling", PublicTaskID: active.TaskID, TaskID: active.ID, ChannelID: 343, State: "submitting", ReservedQuota: 100, PublishedLogVersion: 1, CreatedAt: stale, UpdatedAt: stale},
	}
	require.NoError(t, DB.Create(&rows).Error)

	h, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 2, h.UnresolvedSubmissions)
	require.Len(t, h.UnresolvedSubmissionExamples, 2)
	got := []string{h.UnresolvedSubmissionExamples[0].TaskID, h.UnresolvedSubmissionExamples[1].TaskID}
	require.ElementsMatch(t, []string{"task-real-unlinked", active.TaskID}, got)
}
