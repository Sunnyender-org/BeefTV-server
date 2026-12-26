package model

import (
	"context"
	"fmt"
	"gorm.io/gorm"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func pollDB(t *testing.T) {
	db := deliveryDB(t)
	require.NoError(t, db.Migrator().DropTable(&VideoPoll{}, &VideoPollChannel{}))
	require.NoError(t, db.AutoMigrate(&VideoPoll{}, &VideoPollChannel{}))
	old := DB
	DB = db
	t.Cleanup(func() { DB = old })
}
func pollTask(t *testing.T, id int, ch int) *Task {
	task := &Task{TaskID: fmt.Sprintf("poll-%d", id), ChannelId: ch, Platform: constant.TaskPlatform("54"), Status: TaskStatusInProgress, Progress: "50%"}
	require.NoError(t, DB.Create(task).Error)
	return task
}

func TestVideoPollDiagnosisMigrationPreservesExistingSchedule(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	task := pollTask(t, 990, 343)
	require.NoError(t, DB.Create(&VideoPoll{TaskID: task.ID, ChannelID: 343, Active: true,
		NextPollAt: 123456, Failures: 5, LastErrorCode: "query_error"}).Error)
	// Recreate the prior schema, then exercise the application's additive migration.
	require.NoError(t, DB.Migrator().DropColumn(&VideoPoll{}, "last_error_detail"))
	require.NoError(t, DB.AutoMigrate(&VideoPoll{}))
	var row VideoPoll
	require.NoError(t, DB.First(&row, "task_id = ?", task.ID).Error)
	require.EqualValues(t, 123456, row.NextPollAt)
	require.Equal(t, 5, row.Failures)
	require.True(t, row.Active)
	require.Empty(t, row.LastErrorDetail)
	job, err := ClaimVideoPoll(ctx, 343, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, job)
	require.NoError(t, FinishVideoPoll(ctx, *job, 987654, 100, 200, "permission_error", "供应商分组异常", false))
	require.NoError(t, DB.First(&row, "task_id = ?", task.ID).Error)
	require.Equal(t, "供应商分组异常", row.LastErrorDetail)
	require.Equal(t, "permission_error", row.LastErrorCode)
}
func TestVideoPollDiscoveryBeyondFirstThousand(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	tasks := make([]Task, 1101)
	for i := range tasks {
		tasks[i] = Task{TaskID: fmt.Sprintf("scan-%d", i), ChannelId: 1, Platform: constant.TaskPlatform("54"), Status: TaskStatusInProgress, Progress: "50%"}
	}
	require.NoError(t, DB.CreateInBatches(tasks, 100).Error)
	var cursor int64
	for i := 0; i < 6; i++ {
		next, err := DiscoverVideoPolls(ctx, cursor, 250)
		require.NoError(t, err)
		cursor = next
	}
	require.Zero(t, cursor)
	var count int64
	require.NoError(t, DB.Model(&VideoPoll{}).Count(&count).Error)
	require.EqualValues(t, 1101, count)
	_, err := DiscoverVideoPolls(ctx, 0, 250)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&VideoPoll{}).Count(&count).Error)
	require.EqualValues(t, 1101, count)
	channels, err := DueVideoPollChannels(ctx, time.Now().UnixMilli(), nil, 10)
	require.NoError(t, err)
	require.Equal(t, []int{1}, channels)
}
func TestVideoPollSharedCapacityCooldownAndRestart(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		pollTask(t, i, 1+i/2)
	}
	_, err := DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	claim := func(ch int, at int64) *VideoPoll {
		j, e := ClaimVideoPoll(ctx, ch, at, time.Minute, 2, 1, 500*time.Millisecond)
		require.NoError(t, e)
		return j
	}
	first := claim(1, now)
	require.NotNil(t, first)
	require.Nil(t, claim(1, now+600), "per-channel running cap persists across callers")
	second := claim(2, now)
	require.NotNil(t, second)
	require.Nil(t, claim(2, now+600), "global cap")
	require.NoError(t, FinishVideoPoll(ctx, *first, now+10000, 10, 200, "", "", false))
	require.Nil(t, claim(1, now+100), "QPS spacing survives new caller")
	require.NoError(t, CooldownVideoPollChannel(ctx, 1, now+60000))
	require.Nil(t, claim(1, now+30000), "Retry-After persists")
	require.NotNil(t, claim(1, now+61000), "expired process leases recover")
}
func TestVideoPollLatePublisherAndScheduleAreFenced(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	task := pollTask(t, 1, 1)
	_, err := DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	old, err := ClaimVideoPoll(ctx, 1, now, time.Millisecond, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, old)
	newer, err := ClaimVideoPoll(ctx, 1, now+2, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, newer)
	stale := *task
	stale.Progress = "90%"
	won, err := UpdatePolledTask(WithVideoPollLease(ctx, *old), &stale, task.Status)
	require.ErrorIs(t, err, ErrVideoPollLeaseLost)
	require.False(t, won)
	stale.Status = TaskStatusSuccess
	_, err = CompleteTaskBillingContext(WithVideoPollLease(ctx, *old), &stale, task.Status, 0, false)
	require.ErrorIs(t, err, ErrVideoPollLeaseLost)
	require.ErrorIs(t, FinishVideoPoll(ctx, *old, now+50000, 1, 200, "", "", true), ErrVideoPollLeaseLost)
	var row VideoPoll
	require.NoError(t, DB.First(&row, "task_id = ?", task.ID).Error)
	require.Equal(t, newer.LeaseID, row.LeaseID)
	require.True(t, row.Active)
	task.Progress = "60%"
	won, err = UpdatePolledTask(WithVideoPollLease(ctx, *newer), task, task.Status)
	require.NoError(t, err)
	require.True(t, won)
}

func TestVideoPollConcurrentOwnersShareGlobalCap(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	// PostgreSQL/MySQL run this test against a real pool, SQLite retains its one
	// connection because SQLite serializes writes itself.
	sql, err := DB.DB()
	require.NoError(t, err)
	if DB.Dialector.Name() != "sqlite" {
		sql.SetMaxOpenConns(8)
	}
	for i := 0; i < 10; i++ {
		pollTask(t, i, 1+i%2)
	}
	_, err = DiscoverVideoPolls(ctx, 0, 20)
	require.NoError(t, err)
	results := make(chan *VideoPoll, 8)
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(ch int) {
			defer wg.Done()
			j, e := ClaimVideoPoll(ctx, ch, time.Now().UnixMilli(), time.Minute, 2, 1, time.Millisecond)
			results <- j
			errs <- e
		}(1 + i%2)
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}
	count := 0
	for j := range results {
		if j != nil {
			count++
		}
	}
	require.Equal(t, 2, count)
}

func TestVideoPollSpacingStartsAfterAdmissionLockWait(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	pollTask(t, 1, 1)
	pollTask(t, 2, 1)
	_, err := DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	var waited atomic.Bool
	var afterWait atomic.Int64
	const hook = "test:poll-admission-delay"
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "video_poll_channels" && waited.CompareAndSwap(false, true) {
			time.Sleep(150 * time.Millisecond)
			afterWait.Store(time.Now().UnixMilli())
		}
	}))
	t.Cleanup(func() { DB.Callback().Query().Remove(hook) })
	j, err := ClaimVideoPoll(ctx, 1, time.Now().UnixMilli(), time.Minute, 8, 4, 100*time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, j)

	var ch VideoPollChannel
	require.NoError(t, DB.First(&ch, "channel_id = ?", 1).Error)
	require.GreaterOrEqual(t, ch.NextStartAt, afterWait.Load()+100, "lock wait must not consume the next request spacing")
}

func TestVideoPollFinishBeforeClaimWritePreservesBackoff(t *testing.T) {
	pollDB(t)
	ctx := context.Background()
	task := pollTask(t, 1, 1)
	_, err := DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	old := VideoPoll{TaskID: task.ID, ChannelID: 1, LeaseID: "prior"}
	require.NoError(t, DB.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Updates(map[string]any{"lease_id": "prior", "lease_until": now - 1}).Error)
	conn, _ := DB.DB()
	if DB.Dialector.Name() != "sqlite" {
		conn.SetMaxOpenConns(4)
	}
	var completed atomic.Bool
	const hook = "test:poll-finish-after-selection"
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		selected, ok := tx.Statement.Dest.(*VideoPoll)
		if !ok || selected.TaskID != task.ID || !completed.CompareAndSwap(false, true) {
			return
		}
		if DB.Dialector.Name() == "sqlite" {
			// SQLite serializes writers: deterministically exercise the same stale
			// selected row after the retry schedule was written in this transaction.
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&VideoPoll{}).Where("task_id = ? AND lease_id = ?", task.ID, "prior").Updates(map[string]any{"next_poll_at": now + 120000, "lease_id": "", "lease_until": 0}).Error)
		} else {
			// A separate connection can finish while Claim owns only admission rows.
			require.NoError(t, FinishVideoPoll(ctx, old, now+120000, 100, 429, "upstream_http", "", false))
		}
	}))
	t.Cleanup(func() { DB.Callback().Query().Remove(hook) })
	claimed, err := ClaimVideoPoll(ctx, 1, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.True(t, completed.Load())
	require.Nil(t, claimed)
	var row VideoPoll
	require.NoError(t, DB.First(&row, "task_id = ?", task.ID).Error)
	require.Empty(t, row.LeaseID)
	require.Equal(t, now+120000, row.NextPollAt)
}

func TestVideoPollingPartialIndexDefsAndNonPGNoOp(t *testing.T) {
	pollDB(t)
	defs := videoPollingPartialIndexDefs()
	require.Len(t, defs, 7)
	byName := make(map[string]pgPartialIndexDef, len(defs))
	for _, d := range defs {
		byName[d.name] = d
	}

	active, ok := byName["idx_tasks_video_polling_active"]
	require.True(t, ok)
	require.Equal(t, "tasks", active.table)
	require.Equal(t, "id, status, channel_id, submit_time", active.keyCols)
	for _, p := range nonVideoTaskPlatforms {
		require.Contains(t, active.predicate, sqlQuoteLiteral(string(p)))
	}

	refund, ok := byName["idx_tasks_delivery_refund_ready"]
	require.True(t, ok)
	require.Equal(t, "tasks", refund.table)
	require.Equal(t, "id", refund.keyCols)
	refundSQL, refundArgs := TaskDeliveryRefundLogReadySQL("t")
	require.Contains(t, refundSQL, "status = ?")
	require.Equal(t, TaskStatusFailure, refundArgs[0])
	require.Equal(t, taskBillingStateRefundedPattern, refundArgs[1])
	require.Equal(t, taskVideoDeliveryStateFailedPattern, refundArgs[2])
	require.Contains(t, refund.predicate, `status = 'FAILURE'`)
	require.Contains(t, refund.predicate, sqlQuoteLiteral(taskBillingStateRefundedPattern))
	require.Contains(t, refund.predicate, sqlQuoteLiteral(taskVideoDeliveryStateFailedPattern))

	lag, ok := byName["idx_video_submissions_log_lag"]
	require.True(t, ok)
	require.Equal(t, "video_submissions", lag.table)
	require.Equal(t, "created_at, task_id, id", lag.keyCols)

	pending, ok := byName["idx_video_submissions_pending_terminal"]
	require.True(t, ok)
	require.Equal(t, "video_submissions", pending.table)
	require.Equal(t, "created_at, task_id, id", pending.keyCols)

	due, ok := byName["idx_video_polls_active_due"]
	require.True(t, ok)
	require.Equal(t, "video_polls", due.table)
	require.Equal(t, "next_poll_at, channel_id, lease_until, task_id", due.keyCols)

	claimable, ok := byName["idx_video_deliveries_claimable"]
	require.True(t, ok)
	require.Equal(t, "video_deliveries", claimable.table)
	require.Equal(t, "next_attempt, lease_until, id", claimable.keyCols)
	require.Equal(t, "state IN ('pending', 'cleanup') OR (state = 'ready' AND cos_state = 'pending')", claimable.predicate)

	imgExpires, ok := byName["idx_image_transfers_active_expires"]
	require.True(t, ok)
	require.Equal(t, "image_transfers", imgExpires.table)
	require.Equal(t, "expires_at", imgExpires.keyCols)
	require.Equal(t, "state <> 'expired'", imgExpires.predicate)

	// Nil and non-PostgreSQL (SQLite) handles safely no-op.
	require.NoError(t, EnsureVideoPollingIndexesWithDB(nil))
	require.NoError(t, EnsureVideoPollingIndexesWithDB(DB))
}

func TestIsVideoTaskPlatformMatchesNonVideoList(t *testing.T) {
	for _, p := range nonVideoTaskPlatforms {
		require.False(t, IsVideoTaskPlatform(p), "platform %s should be non-video", p)
	}
	for _, p := range []constant.TaskPlatform{"54", constant.TaskPlatformFalUpscale, constant.TaskPlatformManagedAudio, constant.TaskPlatform("seedance")} {
		require.True(t, IsVideoTaskPlatform(p), "platform %s should be video", p)
	}
}

func TestReadVideoHealthBillingLogBacklogDeduplicatesUnion(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}, &VideoSubmitPlan{}))
	ctx := context.Background()
	now := time.Now()
	oldTime := now.Add(-10 * time.Minute).Unix()

	// Matches BOTH branches (log_version > published_log_version AND published_log_version < 3 terminal).
	bothTask := Task{
		TaskID: "backlog-both", Platform: constant.TaskPlatform("54"),
		UserId: 1, ChannelId: 1, Status: TaskStatusFailure, FinishTime: oldTime,
	}
	require.NoError(t, DB.Create(&bothTask).Error)
	require.NoError(t, DB.Create(&VideoSubmission{
		ID: "sub-both", TaskID: bothTask.ID, CreatedAt: oldTime, UpdatedAt: oldTime,
		LogVersion: 2, PublishedLogVersion: 1,
	}).Error)

	// Matches ONLY log_version > published_log_version (still in progress).
	lagTask := Task{
		TaskID: "backlog-lag", Platform: constant.TaskPlatform("54"),
		UserId: 1, ChannelId: 1, Status: TaskStatusInProgress, FinishTime: 0,
	}
	require.NoError(t, DB.Create(&lagTask).Error)
	require.NoError(t, DB.Create(&VideoSubmission{
		ID: "sub-lag", TaskID: lagTask.ID, CreatedAt: oldTime, UpdatedAt: oldTime,
		LogVersion: 2, PublishedLogVersion: 1,
	}).Error)

	// Pending Topaz invoice must be skipped.
	pendingTask := Task{
		TaskID: "backlog-pending-fal", Platform: constant.TaskPlatformFalUpscale,
		UserId: 1, ChannelId: 1, Status: TaskStatusSuccess, FinishTime: oldTime,
	}
	require.NoError(t, DB.Create(&pendingTask).Error)
	require.NoError(t, DB.Create(&VideoSubmission{
		ID: "sub-pending-fal", TaskID: pendingTask.ID, CreatedAt: oldTime, UpdatedAt: oldTime,
		LogVersion: 2, PublishedLogVersion: 2,
	}).Error)

	// Rejected row with task_id = 0 must be ignored.
	require.NoError(t, DB.Create(&VideoSubmission{
		ID: "sub-rejected-zero", TaskID: 0, CreatedAt: oldTime, UpdatedAt: oldTime,
		LogVersion: 1, PublishedLogVersion: 0, State: "rejected",
	}).Error)

	health, err := ReadVideoHealth(ctx, now)
	require.NoError(t, err)
	require.EqualValues(t, 2, health.BillingLogBacklog)
}
