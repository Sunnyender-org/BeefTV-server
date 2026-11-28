package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// A11: positions of a batch read the same input objects. A finishing position
// must not release media its siblings still need, and the media must be released
// exactly once, after the last position is done.
func TestVideoBatchReleasesSharedMediaOnlyAfterTheLastPosition(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "media-owner", Quota: 5000}).Error)

	shared := []string{"transient/video/v1/shared-input-one", "transient/video/v1/shared-input-two"}
	finished := model.Task{TaskID: "task_media_a", UserId: 1, ChannelId: 343, Status: model.TaskStatusSuccess}
	running := model.Task{TaskID: "task_media_b", UserId: 1, ChannelId: 343, Status: model.TaskStatusInProgress}
	require.NoError(t, db.Create(&finished).Error)
	require.NoError(t, db.Create(&running).Error)

	batch := model.VideoBatch{ID: "batch_media", SubmissionID: "sub_media", UserID: 1, Market: "domestic", RequestedCount: 2}
	require.NoError(t, batch.SetReferenceKeys(shared))
	items := []model.VideoBatchItem{
		{ItemIndex: 0, TaskID: finished.ID, PublicTaskID: finished.TaskID},
		{ItemIndex: 1, TaskID: running.ID, PublicTaskID: running.TaskID},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.CreateVideoBatchWithDB(tx, &batch, items)
	}))

	// One position done, one generating: nothing is released yet.
	require.NoError(t, db.First(&running, running.ID).Error)
	require.False(t, ReleaseVideoBatchReferencesIfDone(ctx, batch.ID))
	stored, err := model.GetVideoBatchByID(ctx, batch.ID)
	require.NoError(t, err)
	require.Equal(t, shared, stored.ReferenceKeys(), "media still in use stays owned by the batch")

	// The last position finishes: the batch releases the shared objects once.
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", running.ID).Update("status", model.TaskStatusSuccess).Error)
	require.True(t, ReleaseVideoBatchReferencesIfDone(ctx, batch.ID))
	stored, err = model.GetVideoBatchByID(ctx, batch.ID)
	require.NoError(t, err)
	require.Empty(t, stored.ReferenceKeys(), "ownership moves on with the release")
	require.False(t, ReleaseVideoBatchReferencesIfDone(ctx, batch.ID), "a second finishing position cannot release again")
}

// A single-video submission keeps its own media and is untouched by the batch
// ownership rules.
func TestTaskReferenceReleaseLeavesSingleVideoPathAlone(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "single-owner", Quota: 5000}).Error)

	single := model.Task{TaskID: "task_single", UserId: 1, ChannelId: 343, Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{ReferenceVideoObjectKeys: []string{"transient/video/v1/single-input"}}}
	require.NoError(t, db.Create(&single).Error)

	batchID, err := model.VideoBatchForTask(ctx, single.ID)
	require.NoError(t, err)
	require.Empty(t, batchID, "an ordinary submission belongs to no batch")
	require.NotNil(t, single.PrivateData.ReferenceVideoObjectKeys)
	done, err := model.VideoBatchAllPositionsTerminal(ctx, "batch_missing")
	require.NoError(t, err)
	require.False(t, done, "a batch with no positions is never 'done'")
}

// A10: a log database failure must not move money or lose a position's history.
// Publishing fails, progress stays put, and the recovery pass writes exactly the
// missing entries once the database is back.
func TestVideoBatchLogFailureKeepsProgressAndRecoversExactlyOnce(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "log-owner", Quota: 5000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Name: "log-token", Key: "sk-log-key", Status: common.TokenStatusEnabled}).Error)

	first := model.Task{TaskID: "task_log_a", UserId: 1, ChannelId: 343, Group: "seedance", Quota: 800, Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "task_log_a", OriginalReservedQuota: 1000, BillingAppliedDelta: -200}}
	second := model.Task{TaskID: "task_log_b", UserId: 1, ChannelId: 343, Group: "seedance", Quota: 1000, Status: model.TaskStatusFailure,
		PrivateData: model.TaskPrivateData{TokenId: 2, FundingRequestID: "task_log_b", OriginalReservedQuota: 1000, BillingAppliedDelta: -1000}}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{ID: "sub-log-failure", TaskID: first.ID, Market: "domestic", RequestID: "req-log", ReservedQuota: 2000, LogVersion: 1}).Error)
	batch := model.VideoBatch{ID: "batch_log_failure", SubmissionID: "sub-log-failure", UserID: 1, RequestedCount: 2}
	items := []model.VideoBatchItem{
		{ItemIndex: 0, TaskID: first.ID, PublicTaskID: first.TaskID},
		{ItemIndex: 1, TaskID: second.ID, PublicTaskID: second.TaskID},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.CreateVideoBatchWithDB(tx, &batch, items)
	}))

	// The log database is gone: nothing may be reported as published.
	healthy := model.LOG_DB
	broken, err := gorm.Open(sqlite.Open("file:broken_logs?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.LOG_DB = broken
	require.Error(t, PublishVideoSubmissionLogs(ctx, "sub-log-failure"))
	model.LOG_DB = healthy
	_ = broken.Migrator().DropTable(&model.Log{})
	if sqlDB, err := broken.DB(); err == nil {
		_ = sqlDB.Close()
	}
	var progress []model.VideoBatchItem
	require.NoError(t, db.Order("item_index").Find(&progress).Error)
	require.Equal(t, 0, progress[0].PublishedLogVersion, "a failed publish must not claim progress")
	require.Equal(t, 0, progress[1].PublishedLogVersion)

	// Recovery writes the missing history for every position, once.
	require.NoError(t, RecoverVideoSubmissionLogs(ctx))
	var logs []model.Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.NotEmpty(t, logs)
	before := len(logs)
	require.NoError(t, RecoverVideoSubmissionLogs(ctx))
	var after int64
	require.NoError(t, db.Model(&model.Log{}).Count(&after).Error)
	require.Equal(t, before, int(after), "a second recovery adds nothing")

	require.NoError(t, db.Order("item_index").Find(&progress).Error)
	require.Equal(t, 3, progress[0].PublishedLogVersion)
	require.Equal(t, 3, progress[1].PublishedLogVersion)

	// The submission-level counter must catch up too: the recovery scan reads it
	// first, and a finished batch parked there forever would crowd out the rows
	// that still owe entries.
	var submission model.VideoSubmission
	require.NoError(t, db.First(&submission, "id = ?", "sub-log-failure").Error)
	require.Equal(t, 3, submission.PublishedLogVersion)

	// Logs never move money: the reservation still stands in the task ledger.
	var tasks []model.Task
	require.NoError(t, db.Order("task_id").Find(&tasks).Error)
	require.Equal(t, 800, tasks[0].Quota)
	require.Equal(t, 1000, tasks[1].Quota)
}

// The recovery sweep owns the schedule; the relay owns the sender. A batch that
// was accepted but never sent must be handed back to the dispatcher.
func TestRecoverVideoSubmissionsDispatchesUnsentBatch(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "sweep-owner", Quota: 5000}).Error)

	// A freshly accepted position is not stale, so the ten-minute sweep must leave
	// it alone and let the dispatcher sweep pick it up.
	task := model.Task{TaskID: "task_sweep", UserId: 1, ChannelId: 343, Status: model.TaskStatusSubmitting, SubmitTime: time.Now().Unix()}
	require.NoError(t, db.Create(&task).Error)
	batch := model.VideoBatch{ID: "batch_sweep_service", SubmissionID: "sub_sweep_service", UserID: 1, Market: "domestic", RequestedCount: 1}
	items := []model.VideoBatchItem{{ItemIndex: 0, TaskID: task.ID, PublicTaskID: task.TaskID}}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return model.CreateVideoBatchWithDB(tx, &batch, items) }))

	seen := make(chan string, 1)
	previous := VideoBatchDispatcher
	RegisterVideoBatchDispatcher(func(_ context.Context, batchID string) { seen <- batchID })
	t.Cleanup(func() { RegisterVideoBatchDispatcher(previous) })

	require.NoError(t, RecoverVideoSubmissions(ctx))
	select {
	case id := <-seen:
		require.Equal(t, batch.ID, id)
	case <-time.After(3 * time.Second):
		t.Fatal("an accepted batch with an unsent position was never dispatched")
	}
}
