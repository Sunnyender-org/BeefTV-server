package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Online images keep their existing ledger/artifact owner. Recovery borrows the
// same query-only provider seam and poll scheduler, never API task billing.
func PrepareOnlineImageRecovery(ctx context.Context, taskID string, userID int, config model.ImageRecovery) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", taskID, userID).First(&task).Error; err != nil {
			return err
		}
		if task.Platform != constant.TaskPlatformOnlineImage || task.Status != model.TaskStatusInProgress {
			return errors.New("online image recovery ownership lost")
		}
		task.PrivateData.ImageRecovery = &config
		// A safe channel retry may replace a rejected attempt; no accepted identity
		// from the previous attempt can authorize recovery for this new account.
		task.PrivateData.UpstreamTaskID = ""
		task.PrivateData.UpstreamRequestID = ""
		if err := tx.Model(&task).Update("private_data", task.PrivateData).Error; err != nil {
			return err
		}
		until := time.Now().Add(10 * time.Minute).UnixMilli()
		poll := model.VideoPoll{TaskID: task.ID, ChannelID: task.ChannelId, LeaseID: "online-initial", LeaseUntil: until, NextPollAt: until, Active: true}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "task_id"}}, DoUpdates: clause.AssignmentColumns([]string{"channel_id", "lease_id", "lease_until", "next_poll_at", "active"})}).Create(&poll).Error
	})
}

func yieldOnlineImageRecovery(ctx context.Context, lease *OnlineExperienceTaskLease, identity SyncImageUpstreamIdentity) (bool, error) {
	handled := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation model.OnlineTaskOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&operation).Error; err != nil {
			return err
		}
		var task model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&task).Error; err != nil {
			return err
		}
		if task.PrivateData.ImageRecovery == nil {
			return nil
		}
		if operation.DispatchPhase != model.OnlineTaskDispatchPhaseExecuting || operation.LeaseToken != lease.LeaseToken || operation.LeaseVersion != lease.LeaseVersion {
			return ErrOnlineExperienceTaskLeaseLost
		}

		if operation.CancelRequestedAt != 0 {
			return ErrOnlineExperienceTaskCancellationRequested
		}
		identity = NewOnlineImageResultUnknownError(identity, nil).Identity
		if task.PrivateData.UpstreamTaskID == "" {
			task.PrivateData.UpstreamTaskID = identity.TaskID
		}
		if identity.RequestID != "" {
			task.PrivateData.UpstreamRequestID = identity.RequestID
		}
		if err := tx.Model(&task).Update("private_data", task.PrivateData).Error; err != nil {
			return err
		}
		if err := tx.Model(&operation).Updates(map[string]any{"dispatch_phase": model.OnlineTaskDispatchPhaseImageRecovery, "lease_owner": "", "lease_token": "", "lease_expires_at": 0, "updated_at": time.Now().Unix()}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.VideoPoll{}).Where("task_id = ? AND lease_id = ?", task.ID, "online-initial").Updates(map[string]any{"lease_until": 0, "next_poll_at": time.Now().UnixMilli()}).Error; err != nil {
			return err
		}
		handled = true
		return nil
	})
	return handled, err
}

func recoverStaleOnlineImage(ctx context.Context, userID int, taskID string, now int64) (bool, error) {
	var operation model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).Where("task_id = ? AND user_id = ?", taskID, userID).First(&operation).Error; err != nil {
		return false, err
	}
	var task model.Task
	if err := model.DB.WithContext(ctx).Where("task_id = ? AND user_id = ?", taskID, userID).First(&task).Error; err != nil {
		return false, err
	}
	if task.PrivateData.ImageRecovery == nil {
		return false, nil
	}
	if operation.LeaseExpiresAt > now {
		return true, nil
	}
	lease := &OnlineExperienceTaskLease{TaskID: taskID, UserID: userID, LeaseToken: operation.LeaseToken, LeaseOwner: operation.LeaseOwner, LeaseVersion: operation.LeaseVersion}
	return yieldOnlineImageRecovery(ctx, lease, SyncImageUpstreamIdentity{})
}

func claimOnlineImageRecovery(ctx context.Context, task *model.Task) (*OnlineExperienceTaskLease, error) {
	var lease *OnlineExperienceTaskLease
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation model.OnlineTaskOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", task.TaskID, task.UserId).First(&operation).Error; err != nil {
			return err
		}
		if operation.DispatchPhase != model.OnlineTaskDispatchPhaseImageRecovery {
			return nil
		}
		if operation.CancelRequestedAt != 0 {
			return ErrOnlineExperienceTaskCancellationRequested
		}
		token := common.GetUUID()
		version := operation.LeaseVersion + 1
		until := time.Now().Add(2 * time.Minute).Unix()
		result := tx.Model(&operation).Where("dispatch_phase = ? AND lease_version = ?", operation.DispatchPhase, operation.LeaseVersion).Updates(map[string]any{"dispatch_phase": model.OnlineTaskDispatchPhaseExecuting, "lease_owner": "image-recovery", "lease_token": token, "lease_version": version, "lease_expires_at": until})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		lease = &OnlineExperienceTaskLease{TaskID: task.TaskID, UserID: task.UserId, LeaseOwner: "image-recovery", LeaseToken: token, LeaseVersion: version, LeaseExpiresAt: until}
		return nil
	})
	return lease, err
}

func pollOnlineImage(ctx context.Context, task *model.Task, ch *model.Channel) error {
	lease, err := claimOnlineImageRecovery(ctx, task)
	if errors.Is(err, ErrOnlineExperienceTaskCancellationRequested) {
		return completeOnlineExperienceTaskCancellation(ctx, task.UserId, task.TaskID)
	}
	if err != nil || lease == nil {
		return err
	}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = yieldOnlineImageRecovery(releaseCtx, lease, SyncImageUpstreamIdentity{})
	}()
	body, failure, err := ResumeSyncImage(ctx, task, ch)
	if err != nil {
		return err
	}
	worker := &OnlineExperienceTaskWorker{}
	if failure != nil {
		return worker.finishFailureOrCancellation(ctx, lease, "upstream_failed", "图片生成失败，原预扣已退回。")
	}
	if len(body) == 0 {
		return nil
	}
	payload := decodeSyncImageBytesPayload(ctx, body)
	if payload == nil {
		return errors.New("online original image download failed")
	}
	stored, filename, mimeType, err := worker.putExecutionResult(ctx, lease, OnlineExperienceImageExecutionResult{Bytes: payload.body, MimeType: payload.contentType})
	if err != nil {
		return err
	}
	if err = worker.finishSuccess(ctx, lease, stored, filename, mimeType, dto.Usage{PromptTokens: 1, TotalTokens: 1}); err != nil {
		return err
	}
	var persisted model.Task
	if err = model.DB.WithContext(ctx).First(&persisted, task.ID).Error; err == nil {
		*task = persisted
	}
	return err
}

func clearRejectedOnlineImageRecovery(ctx context.Context, lease *OnlineExperienceTaskLease) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var op model.OnlineTaskOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&op).Error; err != nil {
			return err
		}
		if op.DispatchPhase != model.OnlineTaskDispatchPhaseExecuting || op.LeaseToken != lease.LeaseToken || op.LeaseVersion != lease.LeaseVersion {
			return ErrOnlineExperienceTaskLeaseLost
		}
		var task model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&task).Error; err != nil {
			return err
		}
		if task.PrivateData.ImageRecovery == nil {
			return nil
		}
		task.PrivateData.ImageRecovery = nil
		task.PrivateData.UpstreamTaskID = ""
		task.PrivateData.UpstreamRequestID = ""
		if err := tx.Model(&task).Update("private_data", task.PrivateData).Error; err != nil {
			return err
		}
		return tx.Model(&model.VideoPoll{}).Where("task_id = ?", task.ID).Update("active", false).Error
	})
}
