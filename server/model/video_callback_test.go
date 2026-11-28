package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A callback must also recover a batch position, which is associated through
// its own item row rather than the submission's task column.
func videoCallbackDB(t *testing.T) {
	t.Helper()
	videoFundingDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoBatch{}, &VideoBatchItem{}))
}

// A callback is the only way to learn the provider's task id when the
// synchronous response is lost, so attaching it must move the reservation onto
// the normal polling path without touching money.
func TestVideoCallbackAttachesReservedTask(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "callback", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))

	attached, published, err := AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-callback-1", "provider callback")
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, TaskStatusNotStart, attached.Status)
	require.Equal(t, "cgt-callback-1", attached.PrivateData.UpstreamTaskID)
	require.Equal(t, task.Quota, attached.Quota, "acceptance must not move the reservation")

	var poll VideoPoll
	require.NoError(t, DB.First(&poll, "task_id = ?", attached.ID).Error)
	require.True(t, poll.Active, "a recovered task must be pollable immediately")

	var audits []VideoReconciliation
	require.NoError(t, DB.Find(&audits).Error)
	require.Len(t, audits, 1)
	require.Zero(t, audits[0].AdminID, "the callback is attributable to the system, not an operator")
	require.Contains(t, audits[0].Reason, "cgt-callback-1")

	// Providers retry callbacks: the second one is the same acceptance.
	repeated, publishedAgain, err := AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-callback-1", "provider callback")
	require.NoError(t, err)
	require.False(t, publishedAgain)
	require.Equal(t, attached.ID, repeated.ID)
	require.NoError(t, DB.Find(&audits).Error)
	require.Len(t, audits, 1, "a repeated callback must not write a second audit row")

	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota, "the reservation stays deducted until the poll settles")
}

func TestVideoCallbackAttachesReconcilingTask(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "reconciling", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Update("status", TaskStatusReconciling).Error)

	attached, published, err := AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-reconciling-1", "provider callback")
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, TaskStatusNotStart, attached.Status)
}

// A task that already reached a terminal state on another path is not an error
// for the provider, but it is never silently re-opened either.
func TestVideoCallbackLeavesTerminalTaskAlone(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "terminal", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status": TaskStatusFailure, "progress": "100%", "finish_time": time.Now().Unix(),
	}).Error)

	_, _, err := AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-terminal-1", "provider callback")
	require.ErrorIs(t, err, ErrVideoTaskNotAwaitingAcceptance)
}

func TestVideoCallbackRejectsForeignIdentity(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "identity", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	_, published, err := AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-owner", "provider callback")
	require.NoError(t, err)
	require.True(t, published)

	_, _, err = AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-attacker", "provider callback")
	require.ErrorIs(t, err, ErrVideoCallbackIdentityMismatch)

	var fresh Task
	require.NoError(t, DB.First(&fresh, task.ID).Error)
	require.Equal(t, "cgt-owner", fresh.PrivateData.UpstreamTaskID)
}

func TestVideoCallbackUnknownTask(t *testing.T) {
	videoCallbackDB(t)
	_, _, err := AttachVideoCallbackAcceptance(context.Background(), "task_missing", "cgt-1", "provider callback")
	require.ErrorIs(t, err, ErrVideoCallbackTaskNotFound)
}

// Tasks created before the submission journal keep working: they have no fence
// row, so acceptance only has to publish the identity.
func TestVideoCallbackAttachesLegacyTaskWithoutSubmission(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	legacy := &Task{
		TaskID: "task_legacy_callback", Platform: "54", UserId: 1, ChannelId: 254,
		Quota: 0, Status: TaskStatusReconciling, Progress: "0%",
		SubmitTime: time.Now().Unix(), Properties: Properties{OriginModelName: "seedance-2.5"},
	}
	require.NoError(t, DB.Create(legacy).Error)

	attached, published, err := AttachVideoCallbackAcceptance(ctx, legacy.TaskID, "cgt-legacy-1", "provider callback")
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, TaskStatusNotStart, attached.Status)
	require.Equal(t, "cgt-legacy-1", attached.PrivateData.UpstreamTaskID)
}

func TestVideoTaskAcceptanceStateOnlyMatchesTheSameIdentityAndQuota(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "race", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))

	accepted, quotaMatches := VideoTaskAcceptanceState(task.ID, "cgt-race-1", 1000)
	require.False(t, accepted)

	_, published, err := AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-race-1", "provider callback")
	require.NoError(t, err)
	require.True(t, published)

	accepted, quotaMatches = VideoTaskAcceptanceState(task.ID, "cgt-race-1", 1000)
	require.True(t, accepted)
	require.True(t, quotaMatches, "the callback accepted at the reserved amount")

	// A caller that would have applied a different amount has to know: the
	// acceptance path cannot re-run, so it must not silently drop the delta.
	accepted, quotaMatches = VideoTaskAcceptanceState(task.ID, "cgt-race-1", 800)
	require.True(t, accepted)
	require.False(t, quotaMatches)

	accepted, _ = VideoTaskAcceptanceState(task.ID, "cgt-race-2", 1000)
	require.False(t, accepted)
	accepted, _ = VideoTaskAcceptanceState(task.ID, "", 1000)
	require.False(t, accepted)
}
