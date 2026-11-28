package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestGetByTaskIdAndTokenIsolatesCaller(t *testing.T) {
	truncateTables(t)
	owned := &Task{
		TaskID: "task_owned", UserId: 1, Platform: DoubaoVideoTaskPlatform(),
		Status: TaskStatusQueued, PrivateData: TaskPrivateData{TokenId: 11},
	}
	otherToken := &Task{
		TaskID: "task_other_token", UserId: 1, Platform: DoubaoVideoTaskPlatform(),
		Status: TaskStatusQueued, PrivateData: TaskPrivateData{TokenId: 12},
	}
	otherUser := &Task{
		TaskID: "task_other_user", UserId: 2, Platform: DoubaoVideoTaskPlatform(),
		Status: TaskStatusQueued, PrivateData: TaskPrivateData{TokenId: 11},
	}
	require.NoError(t, DB.Create(owned).Error)
	require.NoError(t, DB.Create(otherToken).Error)
	require.NoError(t, DB.Create(otherUser).Error)

	got, exist, err := GetByTaskIdAndToken(1, 11, "task_owned")
	require.NoError(t, err)
	require.True(t, exist)
	require.Equal(t, "task_owned", got.TaskID)

	_, exist, err = GetByTaskIdAndToken(1, 11, "task_other_token")
	require.NoError(t, err)
	require.False(t, exist)

	_, exist, err = GetByTaskIdAndToken(1, 11, "task_other_user")
	require.NoError(t, err)
	require.False(t, exist)

	_, exist, err = GetByTaskId(1, "task_other_token")
	require.NoError(t, err)
	require.True(t, exist, "legacy GetByTaskId remains user-only")
}

func TestListUserPlatformTasksAndHide(t *testing.T) {
	truncateTables(t)
	platform := DoubaoVideoTaskPlatform()
	require.Equal(t, constant.TaskPlatform("54"), platform)
	for i, id := range []string{"task_a", "task_b", "task_c"} {
		task := &Task{
			TaskID: id, UserId: 1, Platform: platform, Status: TaskStatusQueued,
			PrivateData: TaskPrivateData{TokenId: 11},
		}
		require.NoError(t, DB.Create(task).Error)
		require.Greater(t, task.ID, int64(i))
	}
	other := &Task{TaskID: "task_other", UserId: 2, Platform: platform, Status: TaskStatusQueued}
	require.NoError(t, DB.Create(other).Error)
	grok := &Task{TaskID: "task_grok", UserId: 1, Platform: constant.TaskPlatform("63"), Status: TaskStatusQueued}
	require.NoError(t, DB.Create(grok).Error)

	page, err := ListUserPlatformTasks(1, platform, 0, 2, false)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.Equal(t, "task_c", page[0].TaskID)
	require.Equal(t, "task_b", page[1].TaskID)

	next, err := ListUserPlatformTasks(1, platform, page[1].ID, 10, false)
	require.NoError(t, err)
	require.Len(t, next, 1)
	require.Equal(t, "task_a", next[0].TaskID)

	won, err := page[0].HideTaskResult()
	require.NoError(t, err)
	require.True(t, won)
	reloaded, exist, err := GetByTaskId(1, "task_c")
	require.NoError(t, err)
	require.True(t, exist)
	require.True(t, reloaded.ResultHidden())
	require.EqualValues(t, TaskStatusQueued, reloaded.Status)
}

func TestHideTaskResultKeepsLaterBillingOnSameStatus(t *testing.T) {
	truncateTables(t)
	task := &Task{
		TaskID: "task_hide_cas", UserId: 1, Platform: DoubaoVideoTaskPlatform(),
		Status: TaskStatusSuccess, Quota: 100,
		Properties:  Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: TaskPrivateData{TokenId: 11, BillingState: TaskBillingSettled, BillingAppliedDelta: -10},
	}
	require.NoError(t, DB.Create(task).Error)
	stale := *task

	var latest Task
	require.NoError(t, DB.First(&latest, task.ID).Error)
	latest.Quota = 250
	latest.PrivateData.BillingAppliedDelta = 40
	latest.PrivateData.WalletPreConsumed = 250
	latest.PrivateData.BillingShortfallQuota = 7
	require.NoError(t, latest.Update())

	won, err := stale.HideTaskResult()
	require.NoError(t, err)
	require.True(t, won)
	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	require.True(t, reloaded.ResultHidden())
	require.Equal(t, 250, reloaded.Quota)
	require.Equal(t, int64(40), reloaded.PrivateData.BillingAppliedDelta)
	require.Equal(t, int64(250), reloaded.PrivateData.WalletPreConsumed)
	require.Equal(t, int64(7), reloaded.PrivateData.BillingShortfallQuota)
	require.Equal(t, TaskBillingSettled, reloaded.PrivateData.BillingState)
	require.EqualValues(t, TaskStatusSuccess, reloaded.Status)
}

func TestInitTaskSnapshotsDoubaoVideoKey(t *testing.T) {
	info := &commonRelay.RelayInfo{
		UserId:      1,
		ChannelMeta: &commonRelay.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo, ChannelId: 9, ApiKey: "sk-snap"},
	}
	task := InitTask(DoubaoVideoTaskPlatform(), info)
	require.Equal(t, "sk-snap", task.PrivateData.Key)
}

func TestToPublicOpenAIVideoUsesContentPath(t *testing.T) {
	task := &Task{
		TaskID: "task_public", Status: TaskStatusSuccess,
		Properties:  Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: TaskPrivateData{ResultURL: "https://tos.example.invalid/signed.mp4?sig=secret"},
	}
	video := task.ToPublicOpenAIVideo()
	require.Equal(t, "task_public", video.ID)
	require.Equal(t, "seedance-2.0-mini", video.Model)
	require.Equal(t, "completed", video.Status)
	require.Equal(t, "/v1/videos/task_public/content", video.Metadata["url"])
	task.Properties.Deleted = true
	hidden := task.ToPublicOpenAIVideo()
	require.Nil(t, hidden.Metadata)
}
