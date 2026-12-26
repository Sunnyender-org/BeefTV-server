package service

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestSelectPollingTasksSkipsBroadScanWhenVideoSchedulerEnabled(t *testing.T) {
	truncate(t)

	sunoTask := &model.Task{
		TaskID:   "poll-select-suno",
		Platform: constant.TaskPlatformSuno,
		Status:   model.TaskStatusInProgress,
		Progress: "10%",
	}
	otherTask := &model.Task{
		TaskID:   "poll-select-other",
		Platform: constant.TaskPlatform("54"),
		Status:   model.TaskStatusInProgress,
		Progress: "10%",
	}
	require.NoError(t, model.DB.Create(sunoTask).Error)
	require.NoError(t, model.DB.Create(otherTask).Error)

	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "true")
	gotEnabled := selectPollingTasks(100)
	require.Len(t, gotEnabled, 1)
	require.Equal(t, sunoTask.TaskID, gotEnabled[0].TaskID)

	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "false")
	gotDisabled := selectPollingTasks(100)
	require.Len(t, gotDisabled, 2)
}
