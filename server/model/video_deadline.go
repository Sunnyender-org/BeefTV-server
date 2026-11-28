package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

// TaskHasRecoverableUpstreamIdentity reports whether a task has a recorded
// provider identity that a background poller can query. Video tasks and
// durable VOD image tasks (ImageRecovery != nil) have background pollers;
// synchronous image tasks without ImageRecovery do not.
func TaskHasRecoverableUpstreamIdentity(task *Task) bool {
	if task == nil || strings.TrimSpace(task.PrivateData.UpstreamTaskID) == "" {
		return false
	}
	if task.Platform == constant.TaskPlatformSyncImage {
		return task.PrivateData.ImageRecovery != nil
	}
	return IsVideoTaskPlatform(task.Platform)
}

// RescueSyncImageTaskIdentity publishes a recorded provider identity on a
// durable VOD image task that remained in SUBMITTING or RECONCILING and wakes
// its VideoPoll row so PollSyncImage can finish the original generation.
func RescueSyncImageTaskIdentity(ctx context.Context, publicTaskID, upstreamTaskID string) (Task, bool, error) {
	publicTaskID = strings.TrimSpace(publicTaskID)
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	if publicTaskID == "" || upstreamTaskID == "" {
		return Task{}, false, errors.New("sync image task id and upstream task id are required")
	}
	var task Task
	attached := false
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", publicTaskID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrVideoCallbackTaskNotFound
			}
			return err
		}
		if task.Platform != constant.TaskPlatformSyncImage || task.PrivateData.ImageRecovery == nil {
			return ErrVideoCallbackTaskNotFound
		}
		if task.Status != TaskStatusSubmitting && task.Status != TaskStatusReconciling {
			return nil
		}
		if existing := strings.TrimSpace(task.PrivateData.UpstreamTaskID); existing != "" && existing != upstreamTaskID {
			return ErrVideoCallbackIdentityMismatch
		}
		now := time.Now()
		task.PrivateData.UpstreamTaskID = upstreamTaskID
		task.Status = TaskStatusInProgress
		task.FailReason = ""
		if err := tx.Model(&Task{}).Where("id = ?", task.ID).Updates(map[string]any{
			"status":       task.Status,
			"fail_reason":  "",
			"private_data": task.PrivateData,
		}).Error; err != nil {
			return err
		}
		poll := VideoPoll{
			TaskID:     task.ID,
			ChannelID:  task.ChannelId,
			NextPollAt: now.UnixMilli(),
			LeaseID:    "",
			LeaseUntil: 0,
			Active:     true,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "task_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"channel_id", "next_poll_at", "lease_id", "lease_until", "active"}),
		}).Create(&poll).Error; err != nil {
			return err
		}
		if err := tx.Create(&VideoReconciliation{
			TaskID:           task.ID,
			AdminID:          0,
			Reason:           "reconcile sweep published recorded upstream identity " + upstreamTaskID,
			ConfirmedFailure: false,
			CreatedAt:        now.Unix(),
		}).Error; err != nil {
			return err
		}
		attached = true
		return nil
	})
	if err != nil {
		return Task{}, false, err
	}
	return task, attached, nil
}

// RefundUnreconciledVideoTask closes a submitted generation whose provider
// identity never arrived (or a synchronous image task with no background
// poller). Waiting cannot resolve it: the provider's task list
// cannot enumerate this model family and its create call is not idempotent, so
// the honest outcome is to return the reservation and book any provider-side
// cost as platform risk.
//
// Re-checking the identity under the row lock is what keeps a callback that
// arrived while the sweep was reading from being refunded out from under it.
func RefundUnreconciledVideoTask(ctx context.Context, taskID int64, reason string) (Task, TaskBillingResult, error) {
	var task Task
	var result TaskBillingResult
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, taskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting && task.Status != TaskStatusReconciling {
			return nil
		}
		if TaskHasRecoverableUpstreamIdentity(&task) {
			// The provider identity exists and has a background poller, so this task is recoverable.
			return nil
		}
		deadline, err := videoTaskReconcileDeadlineWithDB(tx, &task)
		if err != nil {
			return err
		}
		if deadline == 0 || deadline > time.Now().Unix() {
			return nil
		}
		before := task.Status
		now := time.Now().Unix()
		task.Status = TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		task.FailReason = reason
		if task.Platform == constant.TaskPlatformSyncImage && task.PrivateData.ImageRecovery == nil && task.PrivateData.BillingState == TaskBillingRefunded {
			// Synchronous managed-image requests refund their relay BillingSession
			// before recording TaskStatusReconciling. Close the unconfirmed status
			// at the deadline without refunding the wallet a second time.
			task.Quota = 0
			updated := tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, before).Updates(map[string]any{
				"status":      task.Status,
				"progress":    task.Progress,
				"finish_time": task.FinishTime,
				"fail_reason": task.FailReason,
				"quota":       0,
			})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return nil
			}
			result.Won = true
		} else {
			result, err = CompleteTaskBillingWithDB(tx, &task, before, 0, true)
			if err != nil {
				return err
			}
			if !result.Won {
				return nil
			}
		}
		if task.Platform == constant.TaskPlatformSyncImage && task.PrivateData.ImageRecovery != nil && tx.Migrator().HasTable(&VideoPoll{}) {
			if err := tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Updates(map[string]any{
				"next_poll_at": now * 1000,
				"lease_id":     "",
				"lease_until":  0,
			}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&VideoReconciliation{
			TaskID:           task.ID,
			AdminID:          0, // system: the reconciliation deadline expired
			Reason:           reason,
			ConfirmedFailure: true,
			CreatedAt:        now,
		}).Error
	})
	if err != nil || !result.Won {
		return task, result, err
	}
	PublishTaskBillingCommit(&task, result)
	// Best effort, outside the money transaction: the online surface renders the
	// operation's error code, and leaving "under review, do not resubmit" would
	// tell a refunded customer to keep waiting. A failure here must never stop a
	// refund, and non-online tasks simply match no row.
	if updateErr := DB.Model(&OnlineTaskOperation{}).Where("task_id = ?", task.TaskID).
		Updates(map[string]any{
			"error_code":    "video_reconcile_refunded",
			"error_message": "供应商未在核对期限内确认受理，已全额退款。",
		}).Error; updateErr != nil {
		common.SysLog("video_reconcile_operation_update_failed task=" + task.TaskID)
	}
	return task, result, nil
}

// VideoReconcileSweepEnabled reports whether this deployment can expire an
// unconfirmed submission at all. The sweep runs on the master node's health
// monitor, which only starts when video polling or submission guarding is on.
// Every customer-facing deadline is gated on this, so the product never
// promises a refund that nothing will perform. service.StartVideoHealthMonitor
// uses the same predicate.
func VideoReconcileSweepEnabled() bool {
	if !common.IsMasterNode {
		return false
	}
	return common.GetEnvOrDefaultBool("VIDEO_POLL_SCHEDULER_ENABLED", false) ||
		common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false)
}

// VideoReconcileDeadlineSeconds bounds how long a submitted generation may hold
// a reservation without a provider identity. Beyond it, waiting adds nothing:
// the callback never came, the provider cannot be enumerated and its create
// call cannot be replayed. Zero means there is no deadline to show.
func VideoReconcileDeadlineSeconds() int {
	if !VideoReconcileSweepEnabled() {
		return 0
	}
	return max(0, common.GetEnvOrDefault("VIDEO_RECONCILE_DEADLINE_SECONDS", 1800))
}

// VideoReconcileDeadline reports when a submission stops waiting, so every
// surface can tell the customer when the money comes back. Zero means the
// deployment does not expire submissions.
func VideoReconcileDeadline(submitTime int64) int64 {
	deadline := VideoReconcileDeadlineSeconds()
	if deadline <= 0 || submitTime <= 0 {
		return 0
	}
	return submitTime + int64(deadline)
}

// VideoTaskReconcileDeadline is shared by expiry and customer projections. A
// queued plan or known rejection is recoverable work, not an unknown send. The
// public submit time remains the receipt's original time across attempts.
func VideoTaskReconcileDeadline(task *Task) int64 {
	deadline, _ := videoTaskReconcileDeadlineWithDB(DB, task)
	return deadline // a failed evidence read must not promise or trigger a refund
}

func videoTaskReconcileDeadlineWithDB(db *gorm.DB, task *Task) (int64, error) {
	if task == nil || VideoReconcileDeadlineSeconds() <= 0 || TaskHasRecoverableUpstreamIdentity(task) || task.PrivateData.VideoFaceRejection != "" || (task.Status != TaskStatusSubmitting && task.Status != TaskStatusReconciling) {
		return 0, nil
	}
	if !IsVideoTaskPlatform(task.Platform) && task.Platform != constant.TaskPlatformSyncImage {
		return 0, nil
	}
	started := task.PrivateData.VideoDispatchStartedAt
	if started == 0 && task.Platform == constant.TaskPlatformSyncImage {
		started = task.PrivateData.MediaDispatchStartedAt
	}
	if started == 0 && task.PrivateData.VideoSubmissionID != "" {
		// Pre-upgrade attempts and the claim-to-send window use the existing
		// journal's fence time. Never reuse the first attempt's clock for fallback.
		if db != nil && db.Migrator().HasTable(&VideoSubmitPlan{}) {
			var plan VideoSubmitPlan
			err := db.Select("attempt", "dispatched_at").First(&plan, "task_id = ?", task.ID).Error
			if err == nil && plan.Attempt == task.PrivateData.VideoSubmitAttempt {
				return VideoReconcileDeadline(plan.DispatchedAt), nil
			}
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, err
			}
		}
		if !task.PrivateData.VideoDispatchStarted || task.PrivateData.VideoSubmitAttempt > 0 {
			return 0, nil
		}
	}
	if started == 0 {
		started = task.SubmitTime // legacy first attempts without a send journal
	}
	return VideoReconcileDeadline(started), nil
}

// RecordLateVideoCallback keeps the provider identity of a callback that
// arrived after the task was closed. The generation was paid for upstream, so
// discarding the identity would make the loss unmeasurable and unrecoverable.
func RecordLateVideoCallback(ctx context.Context, taskID int64, upstreamTaskID, status string) error {
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	if taskID <= 0 || upstreamTaskID == "" {
		return nil
	}
	reason := "late callback after the task was closed: upstream task " + upstreamTaskID
	if status = strings.TrimSpace(status); status != "" {
		reason += " reported " + status
	}
	// Providers retry callbacks; the row exists to measure one paid generation.
	var existing int64
	if err := DB.WithContext(ctx).Model(&VideoReconciliation{}).
		Where("task_id = ? AND reason LIKE ?", taskID, "late callback after the task was closed: upstream task "+upstreamTaskID+"%").
		Count(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	return DB.WithContext(ctx).Create(&VideoReconciliation{
		TaskID:           taskID,
		AdminID:          0,
		Reason:           reason,
		ConfirmedFailure: false,
		CreatedAt:        time.Now().Unix(),
	}).Error
}

// VideoStalledTaskAgeSeconds is when an in-flight video stops being "still
// generating" and starts being an operational problem. It is deliberately far
// beyond any legitimate generation (the provider's own execution budget is one
// hour), because it only drives a notification, never a failure.
func VideoStalledTaskAgeSeconds() int {
	return max(60, common.GetEnvOrDefault("VIDEO_STALLED_TASK_AGE_SECONDS", 6*3600))
}
