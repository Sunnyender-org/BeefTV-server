package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func videoBatchTestDB(t *testing.T) {
	t.Helper()
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoBatchItem{}, &VideoBatch{}, &Task{}))
	require.NoError(t, DB.AutoMigrate(&VideoBatch{}, &VideoBatchItem{}, &Task{}))
}

func TestVideoBatchItemsKeepFixedPositionsAndProjectState(t *testing.T) {
	videoBatchTestDB(t)
	ctx := context.Background()

	batch := VideoBatch{ID: "batch_test", SubmissionID: "sub_test", UserID: 7, Market: "global", RequestedCount: 3}
	items := []VideoBatchItem{
		{ItemIndex: 0, TaskID: 101, PublicTaskID: "task_a"},
		{ItemIndex: 1, TaskID: 102, PublicTaskID: "task_b"},
		{ItemIndex: 2, TaskID: 103, PublicTaskID: "task_c"},
	}
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return CreateVideoBatchWithDB(tx, &batch, items)
	}))

	// Positions are fixed: a later completion order changes no index.
	require.NoError(t, DB.Create(&Task{ID: 103, TaskID: "task_c", UserId: 7, Status: TaskStatusSuccess}).Error)
	require.NoError(t, DB.Create(&Task{ID: 102, TaskID: "task_b", UserId: 7, Status: TaskStatusFailure}).Error)
	require.NoError(t, DB.Create(&Task{ID: 101, TaskID: "task_a", UserId: 7, Status: TaskStatusInProgress}).Error)

	_, stored, err := GetUserVideoBatch(ctx, 7, "global", "batch_test")
	require.NoError(t, err)
	require.Len(t, stored, 3)
	require.Equal(t, []int{0, 1, 2}, []int{stored[0].ItemIndex, stored[1].ItemIndex, stored[2].ItemIndex})
	require.Equal(t, []int64{101, 102, 103}, []int64{stored[0].TaskID, stored[1].TaskID, stored[2].TaskID})

	views, err := VideoBatchItemViews(ctx, stored)
	require.NoError(t, err)
	require.Equal(t, []string{VideoBatchItemPending, VideoBatchItemFailed, VideoBatchItemCompleted},
		[]string{views[0].Status, views[1].Status, views[2].Status})
	require.Equal(t, VideoBatchStateProcessing, VideoBatchStateFromItems(views))

	// The caller cannot read a batch it does not own, or another market's.
	_, _, err = GetUserVideoBatch(ctx, 8, "global", "batch_test")
	require.Error(t, err)
	_, _, err = GetUserVideoBatch(ctx, 7, "domestic", "batch_test")
	require.Error(t, err)
}

func TestVideoBatchStatePriority(t *testing.T) {
	for name, tc := range map[string]struct {
		statuses []string
		want     string
	}{
		"all completed":       {[]string{VideoBatchItemCompleted, VideoBatchItemCompleted}, VideoBatchStateCompleted},
		"all failed":          {[]string{VideoBatchItemFailed, VideoBatchItemFailed}, VideoBatchStateFailed},
		"mixed ending":        {[]string{VideoBatchItemCompleted, VideoBatchItemFailed}, VideoBatchStatePartialFailed},
		"still generating":    {[]string{VideoBatchItemCompleted, VideoBatchItemGenerating}, VideoBatchStateProcessing},
		"reconciling":         {[]string{VideoBatchItemCompleted, VideoBatchItemReconciling}, VideoBatchStateNeedsAttention},
		"delivery attention":  {[]string{VideoBatchItemFailed, VideoBatchItemDeliveryFailed}, VideoBatchStateNeedsAttention},
		"attention beats all": {[]string{VideoBatchItemReconciling}, VideoBatchStateNeedsAttention},
	} {
		t.Run(name, func(t *testing.T) {
			views := make([]VideoBatchItemView, 0, len(tc.statuses))
			for i, status := range tc.statuses {
				views = append(views, VideoBatchItemView{Index: i, Status: status})
			}
			require.Equal(t, tc.want, VideoBatchStateFromItems(views))
		})
	}
}

func TestFailedVideoBatchPublicReasonKeepsServerKeyPrivate(t *testing.T) {
	videoBatchTestDB(t)
	task := Task{TaskID: "original-video", Status: TaskStatusFailure, Platform: "54", FailReason: "provider rejected private%2Bserver-key", PrivateData: TaskPrivateData{Key: "private+server-key"}}
	require.NoError(t, DB.Create(&task).Error)
	views, err := VideoBatchItemViews(context.Background(), []VideoBatchItem{{TaskID: task.ID, PublicTaskID: task.TaskID}})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, VideoBatchItemFailed, views[0].Status)
	require.Empty(t, views[0].FailReason)
	var stored Task
	require.NoError(t, DB.First(&stored, task.ID).Error)
	require.Equal(t, task.FailReason, stored.FailReason, "public redaction retains original private failure evidence")
}

func TestVideoBatchItemStateSeparatesGeneratedFromSaved(t *testing.T) {
	cases := map[string]struct {
		task *Task
		want string
	}{
		"reserved not dispatched": {&Task{Status: TaskStatusSubmitting}, VideoBatchItemPending},
		"dispatched unknown":      {&Task{Status: TaskStatusSubmitting, PrivateData: TaskPrivateData{VideoDispatchStarted: true}}, VideoBatchItemReconciling},
		"queued":                  {&Task{Status: TaskStatusQueued}, VideoBatchItemPending},
		"generating":              {&Task{Status: TaskStatusInProgress}, VideoBatchItemPending},
		"delivery pending":        {&Task{Status: TaskStatusSuccess, PrivateData: TaskPrivateData{VideoDeliveryState: "pending"}}, VideoBatchItemSaving},
		"delivery ready":          {&Task{Status: TaskStatusSuccess, PrivateData: TaskPrivateData{VideoDeliveryState: "ready"}}, VideoBatchItemCompleted},
		"caller-managed output":   {&Task{Status: TaskStatusSuccess}, VideoBatchItemCompleted},
		"delivery failed":         {&Task{Status: TaskStatusSuccess, PrivateData: TaskPrivateData{VideoDeliveryState: "failed"}}, VideoBatchItemDeliveryFailed},
		"generation failed":       {&Task{Status: TaskStatusFailure}, VideoBatchItemFailed},
		"reconciling":             {&Task{Status: TaskStatusReconciling}, VideoBatchItemReconciling},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, VideoBatchItemState(tc.task))
		})
	}
}

func TestClaimVideoBatchItemsFencesEveryPositionOnce(t *testing.T) {
	videoBatchTestDB(t)
	ctx := context.Background()

	first := Task{TaskID: "task_a", UserId: 7, ChannelId: 343, Status: TaskStatusSubmitting}
	second := Task{TaskID: "task_b", UserId: 7, ChannelId: 343, Status: TaskStatusSubmitting}
	require.NoError(t, DB.Create(&first).Error)
	require.NoError(t, DB.Create(&second).Error)
	batch := VideoBatch{ID: "batch_claim", SubmissionID: "sub_claim", UserID: 7, Market: "domestic", RequestedCount: 2, ChannelID: 343, Platform: "54", ModelName: "seedance-2.0-fast", Payload: []byte(`{"prompt":"cube"}`)}
	items := []VideoBatchItem{{ItemIndex: 0, TaskID: first.ID, PublicTaskID: first.TaskID}, {ItemIndex: 1, TaskID: second.ID, PublicTaskID: second.TaskID}}
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return CreateVideoBatchWithDB(tx, &batch, items) }))

	claims, err := ClaimVideoBatchItems(ctx, batch.ID, 8)
	require.NoError(t, err)
	require.Len(t, claims, 2)

	won, err := MarkVideoBatchItemDispatched(ctx, claims[0].Item.ID)
	require.NoError(t, err)
	require.True(t, won)
	won, err = MarkVideoBatchItemDispatched(ctx, claims[0].Item.ID)
	require.NoError(t, err)
	require.False(t, won, "a second sender must never win the same position")

	// One item already dispatched, one accepted by another writer, one still free.
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", claims[1].Task.ID).Update("status", TaskStatusNotStart).Error)
	claims, err = ClaimVideoBatchItems(ctx, batch.ID, 8)
	require.NoError(t, err)
	require.Empty(t, claims, "an accepted or already-sent position is never claimed again")
}

// A batch accepted right before a restart still holds positions nobody sent; the
// recovery sweep needs to find exactly those.
func TestUndispatchedVideoBatchIDsFindsOnlyUnsentPositions(t *testing.T) {
	videoBatchTestDB(t)
	ctx := context.Background()

	reserved := Task{TaskID: "task_unsent", UserId: 7, ChannelId: 343, Status: TaskStatusSubmitting}
	sent := Task{TaskID: "task_sent", UserId: 7, ChannelId: 343, Status: TaskStatusSubmitting}
	done := Task{TaskID: "task_done", UserId: 7, ChannelId: 343, Status: TaskStatusNotStart}
	for _, task := range []*Task{&reserved, &sent, &done} {
		require.NoError(t, DB.Create(task).Error)
	}
	batch := VideoBatch{ID: "batch_sweep", SubmissionID: "sub_sweep", UserID: 7, Market: "domestic", RequestedCount: 3}
	items := []VideoBatchItem{
		{ItemIndex: 0, TaskID: reserved.ID, PublicTaskID: reserved.TaskID},
		{ItemIndex: 1, TaskID: sent.ID, PublicTaskID: sent.TaskID, DispatchedAt: time.Now().Unix()},
		{ItemIndex: 2, TaskID: done.ID, PublicTaskID: done.TaskID, DispatchedAt: time.Now().Unix()},
	}
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return CreateVideoBatchWithDB(tx, &batch, items) }))

	ids, err := UndispatchedVideoBatchIDs(ctx, 4)
	require.NoError(t, err)
	require.Equal(t, []string{batch.ID}, ids, "an accepted batch with an unsent position is recoverable")

	// Once that position is dispatched the batch leaves the sweep.
	require.NoError(t, DB.Model(&VideoBatchItem{}).Where("task_id = ?", reserved.ID).Update("dispatched_at", time.Now().Unix()).Error)
	ids, err = UndispatchedVideoBatchIDs(ctx, 4)
	require.NoError(t, err)
	require.Empty(t, ids)
}
