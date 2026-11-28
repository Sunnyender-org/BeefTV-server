package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Registered by the controller adapter at startup. The existing online worker
// runtime owns scheduling; this does not launch request-bound goroutines.
type OnlineVideoDispatcher func(context.Context, *OnlineExperienceTaskSnapshot, dto.OnlineExperienceTaskSubmitRequest) error

var onlineVideoDispatcher OnlineVideoDispatcher

func RegisterOnlineVideoDispatcher(dispatch OnlineVideoDispatcher) { onlineVideoDispatcher = dispatch }

func claimOnlineVideoDispatch(ctx context.Context, worker string, lease time.Duration, now int64) (*model.OnlineTaskOperation, error) {
	if lease < time.Second {
		lease = 10 * time.Minute
	}
	var candidates []model.OnlineTaskOperation
	err := model.DB.WithContext(ctx).Where("dispatch_phase = ? OR (dispatch_phase = ? AND lease_expires_at <= ?)", model.OnlineTaskDispatchPhaseVideoReady, model.OnlineTaskDispatchPhaseVideoClaimed, now).Order("id").Limit(16).Find(&candidates).Error
	if err != nil {
		return nil, err
	}
	for _, op := range candidates {
		token := common.GetUUID()
		result := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).Where("id = ? AND lease_version = ? AND (dispatch_phase = ? OR (dispatch_phase = ? AND lease_expires_at <= ?))", op.ID, op.LeaseVersion, model.OnlineTaskDispatchPhaseVideoReady, model.OnlineTaskDispatchPhaseVideoClaimed, now).Updates(map[string]any{"dispatch_phase": model.OnlineTaskDispatchPhaseVideoClaimed, "lease_owner": worker, "lease_token": token, "lease_version": op.LeaseVersion + 1, "lease_expires_at": now + int64(lease/time.Second), "updated_at": now})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 1 {
			op.LeaseToken = token
			op.LeaseVersion++
			op.LeaseExpiresAt = now + int64(lease/time.Second)
			return &op, nil
		}
	}
	return nil, nil
}

func beginOnlineVideoDispatch(ctx context.Context, op *model.OnlineTaskOperation, now int64) error {
	result := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).Where("id = ? AND dispatch_phase = ? AND lease_token = ? AND lease_version = ? AND lease_expires_at > ?", op.ID, model.OnlineTaskDispatchPhaseVideoClaimed, op.LeaseToken, op.LeaseVersion, now).Updates(map[string]any{"dispatch_phase": model.OnlineTaskDispatchPhaseVideoExecuting, "lease_expires_at": now + 10*60, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOnlineExperienceTaskLeaseLost
	}
	return nil
}

func RunOnlineVideoDispatchOnce(ctx context.Context, worker string, lease time.Duration, dispatch OnlineVideoDispatcher) (bool, error) {
	if dispatch == nil {
		dispatch = onlineVideoDispatcher
	}
	if dispatch == nil {
		return false, nil
	}
	if err := recoverOnlineVideoDispatches(ctx, common.GetTimestamp()); err != nil {
		return false, err
	}
	op, err := claimOnlineVideoDispatch(ctx, worker, lease, common.GetTimestamp())
	if err != nil || op == nil {
		return false, err
	}
	if err := beginOnlineVideoDispatch(ctx, op, common.GetTimestamp()); err != nil {
		return true, err
	}
	executeCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	snapshot, err := GetOnlineExperienceTaskSnapshot(op.UserId, op.TaskID)
	if err == nil {
		var payload model.OnlineTaskPayload
		err = model.DB.WithContext(executeCtx).Where("task_id = ? AND user_id = ?", op.TaskID, op.UserId).First(&payload).Error
		var request dto.OnlineExperienceTaskSubmitRequest
		if err == nil {
			err = common.UnmarshalJsonStr(payload.PayloadJSON, &request)
		}
		if err == nil {
			err = dispatch(executeCtx, snapshot, request)
		}
	}
	// Never let a disconnected submitter cancel acceptance/unknown persistence.
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finishCancel()
	if finishErr := finishOnlineVideoDispatch(finishCtx, op); finishErr != nil {
		return true, finishErr
	}
	return true, err
}

func finishOnlineVideoDispatch(ctx context.Context, op *model.OnlineTaskOperation) error {
	// Fence funding before examining queued/unreserved state. The funding
	// transaction locks this same operation row, so a late executor cannot
	// reserve money after recovery decides the task never started.
	fence := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).Where("id = ? AND dispatch_phase = ? AND lease_token = ? AND lease_version = ?", op.ID, model.OnlineTaskDispatchPhaseVideoExecuting, op.LeaseToken, op.LeaseVersion).Updates(map[string]any{"dispatch_phase": model.OnlineTaskDispatchPhaseVideoFinishing, "lease_expires_at": common.GetTimestamp()})
	if fence.Error != nil {
		return fence.Error
	}
	if fence.RowsAffected == 0 {
		var current model.OnlineTaskOperation
		if err := model.DB.WithContext(ctx).First(&current, op.ID).Error; err != nil {
			return err
		}
		if current.DispatchPhase != model.OnlineTaskDispatchPhaseVideoFinishing {
			return nil
		}
	}
	var task model.Task
	if err := model.DB.WithContext(ctx).Where("task_id = ? AND user_id = ?", op.TaskID, op.UserId).First(&task).Error; err != nil {
		return err
	}
	phase := model.OnlineTaskDispatchPhaseLinked
	switch task.Status {
	case model.TaskStatusQueued:
		// No funding exists: ReserveOnlineVideoTask changes this status atomically.
		return FailOnlineExperienceVideoSubmit(op.UserId, op.TaskID, "video_not_dispatched", "视频未提交，请重新发起。")
	case model.TaskStatusSubmitting:
		var plans int64
		if err := model.DB.WithContext(ctx).Model(&model.VideoSubmitPlan{}).Where("task_id = ?", task.ID).Count(&plans).Error; err != nil {
			return err
		}
		if plans > 0 {
			// The shared sender owns this durable reservation, even if its slot
			// is not available yet. Finishing the online worker must not refund it.
			break
		}
		if task.PrivateData.VideoSubmissionID == "" {
			// A task from an older build has no durable send fence. Do not infer that
			// quota=0 means it was never charged or sent, and never replay it.
			return markOnlineVideoUnknown(ctx, op, &task)
		}
		recovered, result, err := model.RecoverStaleVideoSubmission(ctx, task.ID, common.GetTimestamp())
		if err != nil {
			return err
		}
		if result.Won {
			RecordTaskBillingCommit(ctx, &recovered, result, "online video interrupted before dispatch")
		}
		if recovered.Status == model.TaskStatusFailure {
			return FailOnlineExperienceVideoSubmit(op.UserId, op.TaskID, "video_not_dispatched", "视频未提交，请重新发起。")
		}
		return markOnlineVideoUnknown(ctx, op, &task)
	case model.TaskStatusReconciling:
		return markOnlineVideoUnknown(ctx, op, &task)
	case model.TaskStatusFailure:
		if task.PrivateData.UpstreamTaskID != "" {
			phase = model.OnlineTaskDispatchPhaseTerminal
			break
		}
		return FailOnlineExperienceVideoSubmit(op.UserId, op.TaskID, "video_submit_rejected", "视频提交失败，请重试。")
	}
	return model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).Where("id = ? AND dispatch_phase IN ?", op.ID, []string{model.OnlineTaskDispatchPhaseVideoFinishing, model.OnlineTaskDispatchPhaseVideoUnknown}).Updates(map[string]any{"dispatch_phase": phase, "lease_expires_at": 0, "updated_at": common.GetTimestamp()}).Error
}

func markOnlineVideoUnknown(ctx context.Context, op *model.OnlineTaskOperation, task *model.Task) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Task{}).Where("id = ? AND status = ?", task.ID, model.TaskStatusSubmitting).Update("status", model.TaskStatusReconciling).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.VideoSubmission{}).Where("public_task_id = ? AND user_id = ? AND state = ?", op.TaskID, op.UserId, "submitting").Updates(map[string]any{"state": "unknown", "updated_at": common.GetTimestamp()}).Error; err != nil {
			return err
		}
		return tx.Model(&model.OnlineTaskOperation{}).Where("id = ? AND dispatch_phase <> ?", op.ID, model.OnlineTaskDispatchPhaseTerminal).Updates(map[string]any{"dispatch_phase": model.OnlineTaskDispatchPhaseVideoUnknown, "error_code": "video_submission_unknown", "error_message": "视频提交结果正在核对，请勿重复提交。", "updated_at": common.GetTimestamp()}).Error
	})
}

func recoverOnlineVideoDispatches(ctx context.Context, now int64) error {
	var operations []model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).Where("dispatch_phase IN ? AND lease_expires_at <= ?", []string{model.OnlineTaskDispatchPhaseVideoExecuting, model.OnlineTaskDispatchPhaseVideoFinishing}, now).Order("id").Limit(16).Find(&operations).Error; err != nil {
		return err
	}
	for i := range operations {
		if err := finishOnlineVideoDispatch(ctx, &operations[i]); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	return nil
}
