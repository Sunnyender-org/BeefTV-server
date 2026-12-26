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
)

// Generation status and the existing billing fence are independent for Topaz.
// No second financial state or funding journal is introduced.
func (t *Task) FalUpscaleInvoicePending() bool {
	return t != nil && t.Platform == constant.TaskPlatformFalUpscale && t.Status == TaskStatusSuccess && t.PrivateData.BillingState == ""
}

// TaskTerminalLogReadySQL matches tasks whose terminal status and billing
// settlement are ready to seal version-3 submission logs. Successful Topaz
// tasks remain at version 2 while their supplier invoice is still pending.
func TaskTerminalLogReadySQL(taskAlias string) (string, []any) {
	cast := "CAST(" + taskAlias + ".private_data AS TEXT)"
	if common.UsingMySQL {
		cast = "CAST(" + taskAlias + ".private_data AS CHAR)"
	}
	return "(" + taskAlias + ".status = ? OR (" + taskAlias + ".status = ? AND (" + taskAlias + ".platform <> ? OR " + cast + " LIKE ?)))",
		[]any{TaskStatusFailure, TaskStatusSuccess, constant.TaskPlatformFalUpscale, `%"billing_state":"%`}
}

const (
	taskBillingStateRefundedPattern     = `%"billing_state":"refunded"%`
	taskVideoDeliveryStateFailedPattern = `%"video_delivery_state":"failed"%`
)

// TaskDeliveryRefundLogReadySQL matches tasks refunded after initial settlement
// due to permanent delivery failure so submission logs advance to version 4.
func TaskDeliveryRefundLogReadySQL(taskAlias string) (string, []any) {
	cast := "CAST(" + taskAlias + ".private_data AS TEXT)"
	if common.UsingMySQL {
		cast = "CAST(" + taskAlias + ".private_data AS CHAR)"
	}
	return "(" + taskAlias + ".status = ? AND " + cast + " LIKE ? AND " + cast + " LIKE ?)",
		[]any{TaskStatusFailure, taskBillingStateRefundedPattern, taskVideoDeliveryStateFailedPattern}
}

// PublishFalUpscaleResult exposes a completed result without touching money.
// Scheduling joins the transaction so restart cannot orphan a pending invoice.
func PublishFalUpscaleResult(ctx context.Context, task *Task, from TaskStatus, imageTransfer *ImageTransfer) (bool, error) {
	if task == nil || task.ID <= 0 || !task.FalUpscaleInvoicePending() || task.PrivateData.ResultURL == "" {
		return false, errors.New("completed Topaz result is required")
	}
	won := false
	var committed Task
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&committed, task.ID).Error; err != nil {
			return err
		}
		if err := checkVideoPollLease(tx, task.ID); err != nil {
			return err
		}
		if committed.Status != from || committed.Status == TaskStatusSuccess || committed.Status == TaskStatusFailure || committed.PrivateData.BillingState != "" || committed.PrivateData.VideoSubmitAttempt != task.PrivateData.VideoSubmitAttempt {
			return nil
		}
		if committed.Platform != constant.TaskPlatformFalUpscale || committed.TaskID != task.TaskID || committed.UserId != task.UserId || committed.GetUpstreamTaskID() != task.GetUpstreamTaskID() {
			return errors.New("Topaz result identity mismatch")
		}
		committed.Status, committed.Progress = TaskStatusSuccess, "100%"
		committed.FinishTime, committed.Data = task.FinishTime, task.Data
		committed.PrivateData.ResultURL = task.PrivateData.ResultURL
		if execPool := strings.TrimSpace(task.PrivateData.ExecPool); execPool != "" {
			committed.PrivateData.ExecPool = execPool
		}
		if err := enqueueFalUpscaleDelivery(tx, &committed, imageTransfer); err != nil {
			return err
		}
		r := tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, from).Select("status", "progress", "finish_time", "data", "private_data").Updates(&committed)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("Topaz completion fence lost")
		}
		job := VideoPoll{TaskID: task.ID, ChannelID: committed.ChannelId, NextPollAt: time.Now().Add(time.Minute).UnixMilli(), Active: true}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "task_id"}}, DoUpdates: clause.AssignmentColumns([]string{"active"})}).Create(&job).Error; err != nil {
			return err
		}
		won = true
		return nil
	})
	if err == nil && won {
		*task = committed
	}
	return won, err
}

// The outbox joins publication, including while the original invoice is pending.
func enqueueFalUpscaleDelivery(tx *gorm.DB, task *Task, image *ImageTransfer) error {
	if task.ResultHidden() {
		return nil
	}
	if task.Action != "upscale_image" {
		return enqueueVideoDelivery(tx, task)
	}
	if !falUpscaleImageTransferMatches(task, image) {
		return ErrImageTransferUnavailable
	}
	return EnsureImageTransfer(tx, image)
}

func falUpscaleImageTransferMatches(task *Task, image *ImageTransfer) bool {
	return task != nil && image != nil && task.Platform == constant.TaskPlatformFalUpscale && task.Action == "upscale_image" && image.TaskID == task.ID && image.RequestID == "fal-upscale:"+task.TaskID && image.SourceURL == task.PrivateData.ResultURL
}

// Explicit recovery can add a missing historical outbox, never generation or money.
func EnsureFalUpscaleDelivery(db *gorm.DB, task *Task, image *ImageTransfer) error {
	if task == nil || task.ID <= 0 {
		return ErrVideoDeliveryUnavailable
	}
	var current Task
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, task.ID).Error; err != nil {
			return err
		}
		if current.Platform != constant.TaskPlatformFalUpscale || current.Status != TaskStatusSuccess || current.ResultHidden() || (current.PrivateData.BillingState != "" && current.PrivateData.BillingState != TaskBillingSettled) {
			return ErrVideoDeliveryUnavailable
		}
		before := current.PrivateData.VideoDeliveryState
		if err := enqueueFalUpscaleDelivery(tx, &current, image); err != nil {
			return err
		}
		if before != current.PrivateData.VideoDeliveryState {
			if err := tx.Model(&Task{}).Where("id = ?", current.ID).Update("private_data", current.PrivateData).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		*task = current
	}
	return err
}
