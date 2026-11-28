package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVideoDeliveryAcknowledgedFailureRemainsHonestAndRetryable(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	task := pollTask(t, 9901, 417)
	task.Status, task.Progress, task.Quota = TaskStatusSuccess, "100%", 12345
	task.FinishTime = time.Now().Add(-25 * time.Hour).Unix()
	task.PrivateData.BillingState = TaskBillingSettled
	task.PrivateData.VideoDeliveryState = "failed"
	task.PrivateData.UpstreamTaskID = "original-upstream"
	require.NoError(t, DB.Save(task).Error)
	job := VideoDelivery{TaskID: task.ID, State: VideoDeliveryFailedAcknowledged, LastError: "transfer_retry", ObjectKey: "original-object-key", Attempts: 18}
	require.NoError(t, DB.Create(&job).Error)

	health, err := ReadVideoHealth(context.Background(), time.Now())
	require.NoError(t, err)
	require.Zero(t, health.SavingFailed)
	require.EqualValues(t, 1, health.SavingFailedAcknowledged)
	require.Empty(t, health.SavingFailureExamples)
	claimed, err := ClaimVideoDelivery(DB, time.Now().Unix())
	require.NoError(t, err)
	require.Nil(t, claimed, "acknowledgement must not restart an expired transfer")
	var retained Task
	require.NoError(t, DB.First(&retained, task.ID).Error)
	require.EqualValues(t, TaskStatusSuccess, retained.Status)
	require.Equal(t, "failed", retained.PrivateData.VideoDeliveryState)
	require.Empty(t, retained.PrivateData.ResultObjectKey)
	require.Equal(t, TaskBillingSettled, retained.PrivateData.BillingState)
	require.Equal(t, 12345, retained.Quota)

	// A later explicit retry reopens the incident. An acknowledgement must not
	// permanently suppress a newly failed transfer of the same original task.
	state, err := RetryFailedVideoDelivery(DB, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, "pending", state)
	require.NoError(t, DB.First(&job, job.ID).Error)
	require.Equal(t, "original-object-key", job.ObjectKey)
	require.Zero(t, job.Bytes)
	claimed, err = ClaimVideoDelivery(DB, time.Now().Unix())
	require.NoError(t, err)
	require.NotNil(t, claimed)
	claimed.Deadline = time.Now().Add(-time.Second).Unix()
	require.NoError(t, RetryVideoDelivery(DB, claimed, time.Now().Unix(), "transfer_retry"))
	health, err = ReadVideoHealth(context.Background(), time.Now())
	require.NoError(t, err)
	require.Zero(t, health.SavingFailedAcknowledged)
	require.EqualValues(t, 1, health.SavingFailed)
	require.Len(t, health.SavingFailureExamples, 1)
	require.NoError(t, DB.First(&retained, task.ID).Error)
	require.EqualValues(t, TaskStatusSuccess, retained.Status)
	require.Equal(t, "original-upstream", retained.PrivateData.UpstreamTaskID)
	require.Equal(t, TaskBillingSettled, retained.PrivateData.BillingState)
	require.Equal(t, 12345, retained.Quota)
}

func TestVideoDeliveryAcknowledgementDoesNotSuppressOtherFailures(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	for n, state := range []string{VideoDeliveryFailedAcknowledged, "failed"} {
		task := pollTask(t, 9910+n, 343)
		task.Status = TaskStatusSuccess
		require.NoError(t, DB.Save(task).Error)
		require.NoError(t, DB.Create(&VideoDelivery{TaskID: task.ID, State: state, LastError: "invalid_source"}).Error)
	}
	health, err := ReadVideoHealth(context.Background(), time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 1, health.SavingFailed)
	require.EqualValues(t, 1, health.SavingFailedAcknowledged)
	require.Len(t, health.SavingFailureExamples, 1)
	require.Equal(t, "poll-9911", health.SavingFailureExamples[0].TaskID)
}
