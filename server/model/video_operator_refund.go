package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

const VideoResultUnavailableRefunded = "video_result_unavailable_refunded"
const VideoResultUnavailableRefundedMessage = "视频结果无法取回，预扣费用已退还。"

// RefundUnresolvedVideoTask is an explicit operator decision to absorb an
// unknown provider outcome. It is never evidence of a provider-confirmed failure
// and is never called by the poller or a deadline sweep.
func RefundUnresolvedVideoTask(ctx context.Context, publicID, upstreamID, reason string, adminID int) (Task, TaskBillingResult, error) {
	var task Task
	var result TaskBillingResult
	publicID, upstreamID, reason = strings.TrimSpace(publicID), strings.TrimSpace(upstreamID), strings.TrimSpace(reason)
	if adminID <= 0 || publicID == "" || upstreamID == "" || len(publicID) > 191 || len(upstreamID) > 191 || len(reason) < 10 || len(reason) > 1000 {
		return task, result, errors.New("operator, original task identities and recorded refund decision required")
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		// Use the same Task -> VideoPoll order as every polling publisher.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", publicID).First(&task).Error; err != nil {
			return err
		}
		if !IsVideoTaskPlatform(task.Platform) || (task.Status != TaskStatusNotStart && task.Status != TaskStatusSubmitted && task.Status != TaskStatusInProgress) {
			return errors.New("task is not an accepted unfinished video")
		}
		if task.PrivateData.UpstreamTaskID != upstreamID {
			return ErrVideoCallbackIdentityMismatch
		}
		if task.SubmitTime <= 0 || task.SubmitTime >= time.Now().Unix()-int64(VideoStalledTaskAgeSeconds()) || task.Quota <= 0 || task.PrivateData.BillingState != "" {
			return errors.New("task is not stalled with an unsettled reservation")
		}
		// Online operations own a separate ledger and must use their own recovery.
		if tx.Migrator().HasTable(&OnlineTaskOperation{}) {
			var count int64
			if err := tx.Model(&OnlineTaskOperation{}).Where("task_id = ?", publicID).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return errors.New("online task requires its ledger recovery")
			}
		}
		var poll VideoPoll
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", task.ID).First(&poll).Error; err != nil {
			return err
		}
		switch poll.LastErrorCode {
		case "permission_error", "invalid_request_error", "query_error", "empty_output":
		default:
			return errors.New("task lacks repeated non-transient query failures")
		}
		if !poll.Active || poll.Failures < 5 {
			return errors.New("task lacks repeated non-transient query failures")
		}
		data, err := common.Marshal(map[string]any{
			"id": upstreamID, "status": "failed",
			"error": map[string]string{"code": VideoResultUnavailableRefunded, "message": VideoResultUnavailableRefundedMessage},
		})
		if err != nil {
			return err
		}
		before := task.Status
		task.Status, task.Progress, task.FinishTime = TaskStatusFailure, "100%", time.Now().Unix()
		task.FailReason, task.Data = VideoResultUnavailableRefundedMessage, data
		result, err = CompleteTaskBillingWithDB(tx, &task, before, 0, true)
		if err != nil {
			return err
		}
		if !result.Won {
			return errors.New("task reservation changed before operator refund")
		}
		// Revoke any in-flight publisher and its scheduling completion together
		// with the refund. Its old lease cannot reopen this poll after commit.
		if err := tx.Model(&VideoPoll{}).Where("task_id = ?", task.ID).Updates(map[string]any{
			"active": false, "lease_id": "", "lease_until": 0,
		}).Error; err != nil {
			return err
		}
		return tx.Create(&VideoReconciliation{
			TaskID: task.ID, AdminID: adminID, ConfirmedFailure: false, CreatedAt: time.Now().Unix(),
			Reason: "[refund_unresolved; provider outcome unknown; platform absorbs cost] " + reason,
		}).Error
	})
	if err != nil {
		return Task{}, TaskBillingResult{}, err
	}
	PublishTaskBillingCommit(&task, result)
	return task, result, nil
}
