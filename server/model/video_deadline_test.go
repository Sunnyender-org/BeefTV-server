package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// enableVideoReconcileSweep mirrors a deployment where the health monitor (and
// therefore every customer-facing deadline) is actually running.
func enableVideoReconcileSweep(t *testing.T) {
	t.Helper()
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
}

// A submission that never learned its provider identity holds the customer's
// money for no reason: waiting cannot resolve it, because the provider cannot
// be enumerated and its create call is not idempotent.
func TestRefundUnreconciledVideoTaskReturnsTheReservation(t *testing.T) {
	enableVideoReconcileSweep(t)
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "deadline", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.First(task, task.ID).Error)
	task.Status = TaskStatusReconciling
	task.PrivateData.VideoDispatchStarted = true
	task.PrivateData.VideoDispatchStartedAt = time.Now().Add(-time.Hour).Unix()
	require.NoError(t, DB.Model(task).Updates(map[string]any{"status": task.Status, "private_data": task.PrivateData}).Error)

	refunded, result, err := RefundUnreconciledVideoTask(ctx, task.ID, "deadline expired")
	require.NoError(t, err)
	require.True(t, result.Won)
	require.Equal(t, string(TaskStatusFailure), string(refunded.Status))
	require.Equal(t, "deadline expired", refunded.FailReason)
	require.NotZero(t, refunded.FinishTime)

	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota, "the whole reservation comes back")

	var audits []VideoReconciliation
	require.NoError(t, DB.Find(&audits).Error)
	require.Len(t, audits, 1)
	require.Zero(t, audits[0].AdminID, "expiry is attributable to the system, not an operator")
	require.True(t, audits[0].ConfirmedFailure)

	// A second sweep must find nothing left to refund.
	_, again, err := RefundUnreconciledVideoTask(ctx, task.ID, "deadline expired")
	require.NoError(t, err)
	require.False(t, again.Won)
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
}

// The refund is decided under the row lock, so a callback that published the
// identity while the sweep was reading must win: refunding that would throw
// away a generation the provider has already accepted.
func TestRefundUnreconciledVideoTaskLeavesRecoverableTasksAlone(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "recoverable", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.First(task, task.ID).Error)
	task.Status = TaskStatusReconciling
	task.PrivateData.UpstreamTaskID = "cgt-recoverable"
	require.NoError(t, DB.Model(task).Updates(map[string]any{"status": task.Status, "private_data": task.PrivateData}).Error)

	_, result, err := RefundUnreconciledVideoTask(ctx, task.ID, "deadline expired")
	require.NoError(t, err)
	require.False(t, result.Won)

	var fresh Task
	require.NoError(t, DB.First(&fresh, task.ID).Error)
	require.Equal(t, string(TaskStatusReconciling), string(fresh.Status))
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 4000, user.Quota, "the reservation stays with the live generation")
}

func TestRefundUnreconciledVideoTaskIgnoresTerminalTasks(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	row, task := videoReservation(t, "already-done", WalletMarketDomestic, 1000, 3000)
	require.NoError(t, ReserveVideoTask(ctx, row.ID, task, "wallet_only", ""))
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status": TaskStatusFailure, "progress": "100%", "finish_time": time.Now().Unix(),
	}).Error)

	_, result, err := RefundUnreconciledVideoTask(ctx, task.ID, "deadline expired")
	require.NoError(t, err)
	require.False(t, result.Won, "a closed task is never refunded twice")
}

func TestVideoReconcileDeadline(t *testing.T) {
	enableVideoReconcileSweep(t)
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "")
	require.Equal(t, 1800, VideoReconcileDeadlineSeconds())
	require.Equal(t, int64(1800), VideoReconcileDeadline(1000)-1000)

	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "0")
	require.Zero(t, VideoReconcileDeadlineSeconds())
	require.Zero(t, VideoReconcileDeadline(1000), "zero disables the deadline instead of promising an immediate refund")

	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "60")
	require.Equal(t, int64(1060), VideoReconcileDeadline(1000))
	require.Zero(t, VideoReconcileDeadline(0), "a submission without a time has no deadline")
}

// A deadline nobody enforces must never be shown: the projections read the same
// predicate the monitor starts on.
func TestVideoReconcileDeadlineIsAbsentWithoutASweep(t *testing.T) {
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "false")
	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "false")
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "60")
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })

	require.False(t, VideoReconcileSweepEnabled())
	require.Zero(t, VideoReconcileDeadlineSeconds(), "no monitor, no promise")
	require.Zero(t, VideoReconcileDeadline(1000))

	common.IsMasterNode = false
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	require.False(t, VideoReconcileSweepEnabled(), "a replica never runs the sweep")
	require.Zero(t, VideoReconcileDeadlineSeconds())
}

func TestRecordLateVideoCallbackKeepsThePaidIdentity(t *testing.T) {
	videoCallbackDB(t)
	ctx := context.Background()
	require.NoError(t, RecordLateVideoCallback(ctx, 0, "cgt-ignored", ""))
	require.NoError(t, RecordLateVideoCallback(ctx, 7, "  ", "completed"))

	require.NoError(t, RecordLateVideoCallback(ctx, 7, "cgt-late", "completed"))
	require.NoError(t, RecordLateVideoCallback(ctx, 7, "cgt-late", "completed"), "provider retries")
	require.NoError(t, RecordLateVideoCallback(ctx, 7, "cgt-late", "failed"))
	var audits []VideoReconciliation
	require.NoError(t, DB.Find(&audits).Error)
	require.Len(t, audits, 1, "one row per paid generation, however often it is delivered")
	require.NoError(t, RecordLateVideoCallback(ctx, 7, "cgt-other", "completed"))
	require.NoError(t, DB.Find(&audits).Error)
	require.Len(t, audits, 2, "a different generation is its own row")
	require.Zero(t, audits[0].AdminID)
	require.Contains(t, audits[0].Reason, "cgt-late")
	require.Contains(t, audits[0].Reason, "completed")
}

// The age metric drives both the escalation and the reminder, so it has to come
// from the database rather than from a hand-built struct in an alert test.
func TestReadVideoHealthReportsTheAgeOfAnUnresolvedSubmission(t *testing.T) {
	videoCallbackDB(t)
	now := time.Now()
	submitted := now.Add(-20 * time.Minute).Unix()
	task := &Task{
		TaskID: "task_health_age", Platform: "54", UserId: 1, ChannelId: 254, Quota: 100,
		Status: TaskStatusReconciling, Progress: "0%", SubmitTime: submitted,
	}
	require.NoError(t, DB.Create(task).Error)
	require.NoError(t, DB.Create(&VideoSubmission{
		ID: "sub-health-age", PublicTaskID: task.TaskID, TaskID: task.ID, UserID: 1,
		State: "unknown", CreatedAt: submitted,
	}).Error)

	health, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 1, health.UnresolvedSubmissions)
	require.InDelta(t, 20*60, health.OldestUnresolvedAgeSeconds, 5)

	// A zero submit_time must not collapse the age of every other row.
	require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Update("submit_time", 0).Error)
	require.NoError(t, DB.Model(&VideoSubmission{}).Where("id = ?", "sub-health-age").Update("created_at", submitted).Error)
	health, err = ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 1, health.UnresolvedSubmissions)
	require.InDelta(t, 20*60, health.OldestUnresolvedAgeSeconds, 5, "falls back to the submission's own timestamp")
}

func TestVideoStalledTaskAgeSeconds(t *testing.T) {
	t.Setenv("VIDEO_STALLED_TASK_AGE_SECONDS", "")
	require.Equal(t, 6*3600, VideoStalledTaskAgeSeconds())
	t.Setenv("VIDEO_STALLED_TASK_AGE_SECONDS", "120")
	require.Equal(t, 120, VideoStalledTaskAgeSeconds())
	t.Setenv("VIDEO_STALLED_TASK_AGE_SECONDS", "0")
	require.Equal(t, 60, VideoStalledTaskAgeSeconds(), "a zero threshold is never useful")
}

// A task that reached the provider but never finishes is polled forever with the
// reservation held and no deadline to expire it; age alone must still make it
// visible, not fail it.
func TestReadVideoHealthReportsStalledInFlightTasks(t *testing.T) {
	videoCallbackDB(t)
	now := time.Now()
	stalledAt := now.Add(-7 * time.Hour).Unix()
	require.NoError(t, DB.Create(&Task{
		TaskID: "task_stalled", Platform: "54", UserId: 1, ChannelId: 254, Quota: 1000,
		Status: TaskStatusInProgress, Progress: "50%", SubmitTime: stalledAt,
		PrivateData: TaskPrivateData{UpstreamTaskID: "cgt-never-finishes"},
	}).Error)
	require.NoError(t, DB.Create(&Task{
		TaskID: "task_healthy", Platform: "54", UserId: 1, ChannelId: 254, Quota: 1000,
		Status: TaskStatusInProgress, Progress: "50%", SubmitTime: now.Add(-3 * time.Minute).Unix(),
	}).Error)

	health, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 2, health.InFlight)
	require.EqualValues(t, 1, health.StalledInFlight)
	require.InDelta(t, 7*3600, health.OldestStalledAgeSeconds, 5)
}
