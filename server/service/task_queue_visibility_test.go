package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTaskSnapshotDetectsQueuePositionChanges(t *testing.T) {
	pos3 := 3
	pos1 := 1
	task := &model.Task{
		Status:      model.TaskStatusSubmitted,
		Progress:    "10%",
		PrivateData: model.TaskPrivateData{QueuePosition: &pos3},
	}
	snap1 := task.Snapshot()

	task.PrivateData.QueuePosition = &pos1
	snap2 := task.Snapshot()
	require.False(t, snap1.Equal(snap2), "changing queue_position must invalidate snapshot")

	task.PrivateData.QueuePosition = nil
	snap3 := task.Snapshot()
	require.False(t, snap2.Equal(snap3), "clearing queue_position must invalidate snapshot")
}

func TestResolveManagedVideoTaskExposesQueuePositionOnlyWhileQueued(t *testing.T) {
	setupVideoContentDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoSubmission{}, &model.VideoBatch{}))
	pos := 4
	task := seedVideoContentTask(t, constant.ChannelTypeFal, "https://h3-gateway.example.test")
	task.UserId = 1
	task.Platform = constant.TaskPlatformFalUpscale
	task.Status = model.TaskStatusSubmitted
	task.PrivateData.QueuePosition = &pos
	task.PrivateData.WalletMarket = model.WalletMarketEnterprise
	task.PrivateData.TokenId = 7
	task.PrivateData.VideoSubmissionID = "sub-q-1"
	require.NoError(t, model.DB.Save(task).Error)

	sub := &model.VideoSubmission{
		ID:           "sub-q-1",
		UserID:       task.UserId,
		TokenID:      7,
		Market:       model.WalletMarketEnterprise,
		TaskID:       task.ID,
		PublicTaskID: task.TaskID,
		State:        "accepted",
	}
	require.NoError(t, model.DB.Create(sub).Error)

	caller := MediaTaskCaller{UserID: task.UserId, TokenID: 7, Market: model.WalletMarketEnterprise}
	proj, err := resolveManagedVideoTask(context.Background(), caller, task.TaskID, "upscale")
	require.NoError(t, err)
	require.Equal(t, "queued", proj.Status)
	require.Equal(t, "4", string(proj.Metadata["queue_position"]))

	task.Status = model.TaskStatusInProgress
	task.PrivateData.QueuePosition = nil
	require.NoError(t, model.DB.Save(task).Error)

	proj2, err := resolveManagedVideoTask(context.Background(), caller, task.TaskID, "upscale")
	require.NoError(t, err)
	require.Equal(t, "in_progress", proj2.Status)
	_, hasQueuePos := proj2.Metadata["queue_position"]
	require.False(t, hasQueuePos)
}
