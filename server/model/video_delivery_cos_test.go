package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCOSVideoDeliveryPreservesOriginalAndSettlement(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	db := deliveryDB(t)
	task := Task{TaskID: "existing-video", SiteMarket: "enterprise", Status: TaskStatusSuccess, Quota: 123,
		PrivateData: TaskPrivateData{WalletMarket: "enterprise", BillingState: TaskBillingSettled, ResultObjectKey: "original-key", VideoDeliveryState: "ready"}}
	require.NoError(t, db.Create(&task).Error)
	job := VideoDelivery{TaskID: task.ID, ObjectKey: "original-key", State: "ready", Bytes: 12}
	require.NoError(t, db.Create(&job).Error)
	for range 2 {
		state, err := EnsureCOSVideoDelivery(db, &task)
		require.NoError(t, err)
		require.Equal(t, "pending", state)
	}
	now := time.Now().Unix()
	claimed, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, 1, claimed.COSAttempts)
	require.Zero(t, claimed.Attempts)
	other, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.Nil(t, other)
	require.NoError(t, CompleteCOSVideoDelivery(db, claimed))
	state, err := EnsureCOSVideoDelivery(db, &task)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	var got Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.Equal(t, task.PrivateData, got.PrivateData)
	require.Equal(t, 123, got.Quota)
	require.EqualValues(t, TaskStatusSuccess, got.Status)
}

func TestCOSVideoDeliveryLeaseLossDoesNotDeleteOriginal(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	db := deliveryDB(t)
	task := Task{SiteMarket: "enterprise", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{ResultObjectKey: "key"}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&VideoDelivery{TaskID: task.ID, ObjectKey: "key", State: "ready", COSState: "pending", Deadline: time.Now().Unix() + 3600}).Error)
	first, err := ClaimVideoDelivery(db, time.Now().Unix())
	require.NoError(t, err)
	second, err := ClaimVideoDelivery(db, time.Now().Unix()+int64((VideoDeliveryAttemptTimeout+time.Minute)/time.Second)+1)
	require.NoError(t, err)
	require.ErrorContains(t, CompleteCOSVideoDelivery(db, first), "lease lost")
	require.NoError(t, CompleteCOSVideoDelivery(db, second))
	var got VideoDelivery
	require.NoError(t, db.First(&got, first.ID).Error)
	require.Equal(t, "ready", got.State)
	require.Equal(t, "ready", got.COSState)
}

func TestCOSVideoDeliveryFailureAndDisabledFlagKeepR2Ready(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	db := deliveryDB(t)
	task := Task{SiteMarket: "enterprise", Status: TaskStatusSuccess, Quota: 123, PrivateData: TaskPrivateData{ResultObjectKey: "key", VideoDeliveryState: "ready", BillingState: TaskBillingSettled}}
	require.NoError(t, db.Create(&task).Error)
	job := VideoDelivery{TaskID: task.ID, ObjectKey: "key", State: "ready", COSState: "pending", Deadline: time.Now().Unix() - 1}
	require.NoError(t, db.Create(&job).Error)
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	claim, err := ClaimVideoDelivery(db, time.Now().Unix())
	require.NoError(t, err)
	require.Nil(t, claim)
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	claim, err = ClaimVideoDelivery(db, time.Now().Unix())
	require.NoError(t, err)
	require.NoError(t, RetryCOSVideoDelivery(db, claim, time.Now().Unix()))
	require.NoError(t, db.First(&job, job.ID).Error)
	require.Equal(t, "ready", job.State)
	require.Equal(t, "failed", job.COSState)
	var got Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.Equal(t, task.PrivateData, got.PrivateData)
	require.Equal(t, 123, got.Quota)
}

func TestCOSVideoDeliveryDoesNotPublishAfterTaskDeletion(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	db := deliveryDB(t)
	task := Task{SiteMarket: "enterprise", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{ResultObjectKey: "key"}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&VideoDelivery{TaskID: task.ID, ObjectKey: "key", State: "ready", COSState: "pending"}).Error)
	job, err := ClaimVideoDelivery(db, time.Now().Unix())
	require.NoError(t, err)
	task.Properties.Deleted = true
	require.NoError(t, db.Model(&task).Update("properties", task.Properties).Error)
	require.ErrorIs(t, CompleteCOSVideoDelivery(db, job), ErrVideoDeliveryUnavailable)
	_, err = EnsureCOSVideoDelivery(db, &task)
	require.ErrorIs(t, err, ErrVideoDeliveryUnavailable)
}

func TestCOSVideoDeliveryLeasedCandidatesDoNotHideDueJob(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	db := deliveryDB(t)
	now := time.Now().Unix()
	for id := int64(1); id <= 8; id++ {
		require.NoError(t, db.Create(&VideoDelivery{TaskID: id, State: "ready", COSState: "pending", NextAttempt: now - 100, LeaseUntil: now + 420}).Error)
	}
	due := VideoDelivery{TaskID: 99, State: "ready", COSState: "pending", NextAttempt: now, Deadline: now + 3600}
	require.NoError(t, db.Create(&due).Error)
	claimed, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, due.ID, claimed.ID)
}

func TestCOSVideoDeliveryExpiredCopyFallsBackWithoutWorker(t *testing.T) {
	db := deliveryDB(t)
	task := Task{Status: TaskStatusSuccess, Quota: 123, PrivateData: TaskPrivateData{WalletMarket: "enterprise", ResultObjectKey: "original", BillingState: TaskBillingSettled}}
	require.NoError(t, db.Create(&task).Error)
	job := VideoDelivery{TaskID: task.ID, ObjectKey: "original", State: "ready", COSState: "pending", Deadline: time.Now().Unix() - 1, LeaseID: "stale", LeaseUntil: time.Now().Unix() + 420}
	require.NoError(t, db.Create(&job).Error)
	state, err := EnsureCOSVideoDelivery(db, &task)
	require.NoError(t, err)
	require.Equal(t, "failed", state)
	require.NoError(t, db.First(&job, job.ID).Error)
	require.Equal(t, "ready", job.State)
	require.Empty(t, job.LeaseID)
	require.NoError(t, db.First(&task, task.ID).Error)
	require.Equal(t, "original", task.PrivateData.ResultObjectKey)
	require.Equal(t, 123, task.Quota)
}

func TestCOSVideoDeliveryMissingCopyCannotUndoCleanup(t *testing.T) {
	db := deliveryDB(t)
	task := Task{Status: TaskStatusSuccess, PrivateData: TaskPrivateData{WalletMarket: "enterprise", ResultObjectKey: "original"}}
	require.NoError(t, db.Create(&task).Error)
	job := VideoDelivery{TaskID: task.ID, ObjectKey: "original", State: "cleanup", COSState: "ready"}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, RequeueMissingCOSVideoDelivery(db, &task))
	require.NoError(t, db.First(&job, job.ID).Error)
	require.Equal(t, "cleanup", job.State)
	require.Equal(t, "ready", job.COSState)
}

func TestCOSPrimaryRolloutPinsStorageAcrossActivation(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "false")
	db := deliveryDB(t)
	old := Task{TaskID: "compatibility-phase", Platform: DoubaoVideoTaskPlatform(), Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&old).Error)
	require.NoError(t, EnsureVideoDelivery(db, &old))
	var oldJob VideoDelivery
	require.NoError(t, db.Where("task_id = ?", old.ID).First(&oldJob).Error)
	require.NotContains(t, oldJob.ObjectKey, "/cos/")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	next := Task{TaskID: "activated-phase", Platform: DoubaoVideoTaskPlatform(), Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&next).Error)
	require.NoError(t, EnsureVideoDelivery(db, &next))
	var nextJob VideoDelivery
	require.NoError(t, db.Where("task_id = ?", next.ID).First(&nextJob).Error)
	require.Contains(t, nextJob.ObjectKey, "/cos/")
	// Existing queue entries keep their location when readers/workers overlap.
	require.NoError(t, db.First(&oldJob, oldJob.ID).Error)
	require.NotContains(t, oldJob.ObjectKey, "/cos/")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "false")
	require.NoError(t, db.First(&nextJob, nextJob.ID).Error)
	require.Contains(t, nextJob.ObjectKey, "/cos/")
}
