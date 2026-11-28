package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

// ReconcileVideoTask requires an operator's recorded provider evidence. It
// either attaches a known upstream ID for normal polling or confirms failure;
// it never submits a replacement video and never invents a success charge.
func ReconcileVideoTask(ctx context.Context, publicID, upstreamID, reason string, adminID int, confirmFailure bool) (Task, TaskBillingResult, error) {
	var task Task
	var result TaskBillingResult
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", publicID).First(&task).Error; err != nil {
			return err
		}
		if !IsVideoTaskPlatform(task.Platform) {
			return errors.New("not a video task")
		}
		if task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure {
			return errors.New("task is already terminal")
		}
		if task.Status != TaskStatusReconciling && task.SubmitTime > time.Now().Add(-24*time.Hour).Unix() {
			return errors.New("task is not awaiting reconciliation")
		}
		before := task.Status
		if confirmFailure {
			task.Status = TaskStatusFailure
			task.FailReason = "Video generation failure confirmed by support."
			task.FinishTime = time.Now().Unix()
			task.Progress = "100%"
			var err error
			result, err = CompleteTaskBillingWithDB(tx, &task, before, 0, true)
			if err != nil {
				return err
			}
		} else {
			if upstreamID == "" {
				return errors.New("upstream task ID required")
			}
			// An established provider identity cannot be silently reassigned.
			if task.PrivateData.UpstreamTaskID != "" && task.PrivateData.UpstreamTaskID != upstreamID {
				return errors.New("upstream task identity mismatch")
			}
			task.PrivateData.UpstreamTaskID = upstreamID
			if task.Status == TaskStatusReconciling && task.PrivateData.VideoSubmissionID != "" {
				quota := task.Quota
				if task.PrivateData.VideoAcceptanceQuota != nil {
					quota = *task.PrivateData.VideoAcceptanceQuota
				}
				if task.PrivateData.VideoAcceptanceBillingContext != nil {
					task.PrivateData.BillingContext = task.PrivateData.VideoAcceptanceBillingContext
				}
				// A batch position is associated through its own item row; the
				// submission's single task column only ever holds the first position.
				batchID, batchErr := videoBatchIDForTaskWithDB(tx, task.ID)
				if batchErr != nil {
					return batchErr
				}
				if task.PrivateData.VideoFaceFallback != nil {
					if err := attachVideoFaceFallbackAcceptanceWithDB(tx, &task, TaskStatusReconciling); err != nil {
						return err
					}
				} else if batchID != "" {
					if err := attachVideoBatchTaskAcceptanceWithDB(tx, batchID, &task, quota, TaskStatusReconciling); err != nil {
						return err
					}
				} else if err := attachVideoTaskAcceptanceWithDB(tx, task.PrivateData.VideoSubmissionID, &task, quota, TaskStatusReconciling); err != nil {
					return err
				}
			} else {
				if task.Status == TaskStatusReconciling || task.Status == TaskStatusSubmitting {
					task.Status = TaskStatusNotStart
				}
				if err := tx.Save(&task).Error; err != nil {
					return err
				}
			}
			if err := tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Updates(map[string]any{"active": true, "next_poll_at": time.Now().UnixMilli()}).Error; err != nil {
				return err
			}
		}
		// Keep audit in the existing submission for managed POSTs. Legacy tasks
		// retain a separate small audit row so every operator action is attributable.
		return tx.Create(&VideoReconciliation{TaskID: task.ID, AdminID: adminID, Reason: reason, ConfirmedFailure: confirmFailure, CreatedAt: time.Now().Unix()}).Error
	})
	if err == nil && result.Won {
		PublishTaskBillingCommit(&task, result)
	}
	return task, result, err
}

type VideoReconciliation struct {
	ID               int64 `gorm:"primaryKey"`
	TaskID           int64 `gorm:"index"`
	AdminID          int
	Reason           string `gorm:"type:text"`
	ConfirmedFailure bool
	CreatedAt        int64
}

// RecoverStaleVideoSubmission fences an abandoned pre-dispatch task before
// refunding it. A previously started HTTP attempt remains unknown, never replayed.
func RecoverStaleVideoSubmission(ctx context.Context, taskID int64, cutoff int64) (Task, TaskBillingResult, error) {
	var task Task
	var result TaskBillingResult
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, taskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || task.SubmitTime > cutoff {
			return nil
		}
		if task.PrivateData.VideoFaceRejection != "" {
			return nil // definite rejection awaiting target selection, not unknown send
		}
		if task.PrivateData.VideoSubmissionID == "" {
			var onlineCount int64
			if tx.Migrator().HasTable(&OnlineTaskOperation{}) {
				if err := tx.Model(&OnlineTaskOperation{}).Where("task_id = ? AND user_id = ?", task.TaskID, task.UserId).Count(&onlineCount).Error; err != nil {
					return err
				}
			}
			if onlineCount > 0 {
				return tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, TaskStatusSubmitting).Update("status", TaskStatusReconciling).Error
			}
		}
		if tx.Migrator().HasTable(&VideoSubmitPlan{}) {
			var plan VideoSubmitPlan
			planErr := tx.Select("task_id", "dispatched_at", "created_at").First(&plan, "task_id = ?", task.ID).Error
			if planErr == nil {
				if plan.DispatchedAt > 0 {
					if plan.DispatchedAt > cutoff {
						// Claimed recently; the worker may still be in the pre-send
						// window. Do not refund and do not mark unknown yet.
						return nil
					}
					// The send fence was claimed long enough that the HTTP attempt
					// is unknown. Never refund and never resubmit.
					return tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, TaskStatusSubmitting).Update("status", TaskStatusReconciling).Error
				}
				// A durable unclaimed plan is queued work, not an interrupted
				// request. Slot pressure may keep it here beyond the stale window.
				return nil
			} else if !errors.Is(planErr, gorm.ErrRecordNotFound) {
				return planErr
			}
		}
		if task.PrivateData.VideoDispatchStarted {
			return tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, TaskStatusSubmitting).Update("status", TaskStatusReconciling).Error
		}
		task.Status = TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = time.Now().Unix()
		task.FailReason = "Submission interrupted before contacting provider."
		var err error
		result, err = CompleteTaskBillingWithDB(tx, &task, TaskStatusSubmitting, 0, true)
		return err
	})
	if err == nil && result.Won {
		PublishTaskBillingCommit(&task, result)
	}
	return task, result, err
}

// Preserve only upstream evidence from the caller. Funding and status are read
// under the Task lock, never copied back from a rolled-back acceptance attempt.
func PersistVideoSubmissionUnknown(ctx context.Context, evidence *Task) error {
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, evidence.ID).Error; err != nil {
			return err
		}
		if task.PrivateData.VideoSubmitAttempt != evidence.PrivateData.VideoSubmitAttempt || (task.Status != TaskStatusSubmitting && task.Status != TaskStatusReconciling) {
			return nil
		}
		task.Status = TaskStatusReconciling
		task.PrivateData.VideoSubmissionDiagnostic = evidence.PrivateData.VideoSubmissionDiagnostic
		task.PrivateData.VideoSubmissionHTTPStatus = evidence.PrivateData.VideoSubmissionHTTPStatus
		if evidence.PrivateData.UpstreamTaskID != "" {
			if task.PrivateData.UpstreamTaskID != "" && task.PrivateData.UpstreamTaskID != evidence.PrivateData.UpstreamTaskID {
				return errors.New("video evidence identity mismatch")
			}
			task.PrivateData.UpstreamTaskID = evidence.PrivateData.UpstreamTaskID
			task.PrivateData.VideoAcceptanceQuota = evidence.PrivateData.VideoAcceptanceQuota
			task.PrivateData.VideoAcceptanceBillingContext = evidence.PrivateData.VideoAcceptanceBillingContext
			task.Data = evidence.Data
		}
		return tx.Save(&task).Error
	})
}
