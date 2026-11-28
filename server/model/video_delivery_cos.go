package model

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// COS is an additional delivery copy. Its queue never changes the original
// object's ready state, task identity, or settlement.
func EnsureCOSVideoDelivery(db *gorm.DB, task *Task) (string, error) {
	state := ""
	err := db.Transaction(func(tx *gorm.DB) error {
		var current Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, task.ID).Error; err != nil {
			return err
		}
		if current.Status != TaskStatusSuccess || current.Properties.Deleted || current.PrivateData.ResultObjectKey == "" {
			return ErrVideoDeliveryUnavailable
		}
		var job VideoDelivery
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", current.ID).First(&job).Error; err != nil {
			return err
		}
		if job.State != "ready" || job.ObjectKey != current.PrivateData.ResultObjectKey || task.PrivateData.ResultObjectKey != job.ObjectKey {
			return ErrVideoDeliveryUnavailable
		}
		state = job.COSState
		if state == "pending" && job.Deadline <= time.Now().Unix() {
			state = "failed"
			return tx.Model(&VideoDelivery{}).Where("id = ?", job.ID).Updates(map[string]any{
				"cos_state": state, "lease_id": "", "lease_until": 0, "last_error": "cos_copy_deadline",
			}).Error
		}
		if state != "" {
			return nil
		}
		now := time.Now().Unix()
		state = "pending"
		return tx.Model(&VideoDelivery{}).Where("id = ?", job.ID).Updates(map[string]any{
			"cos_state": state, "cos_attempts": 0, "deadline": now + 3600, "next_attempt": now,
		}).Error
	})
	return state, err
}

// A missing optional copy is requeued without changing the original task. The
// CAS cannot undo a concurrent cleanup or publish against a different object.
func RequeueMissingCOSVideoDelivery(db *gorm.DB, task *Task) error {
	now := time.Now().Unix()
	return db.Model(&VideoDelivery{}).Where("task_id = ? AND object_key = ? AND state = ? AND cos_state = ?", task.ID, task.PrivateData.ResultObjectKey, "ready", "ready").
		Updates(map[string]any{"cos_state": "pending", "cos_attempts": 0, "deadline": now + 3600, "next_attempt": now, "lease_id": "", "lease_until": 0}).Error
}

func CompleteCOSVideoDelivery(db *gorm.DB, job *VideoDelivery) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, job.TaskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSuccess || task.Properties.Deleted || task.PrivateData.ResultObjectKey != job.ObjectKey {
			return ErrVideoDeliveryUnavailable
		}
		r := tx.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND cos_state = ? AND lease_id = ?", job.ID, "ready", "pending", job.LeaseID).
			Updates(map[string]any{"cos_state": "ready", "lease_id": "", "lease_until": 0, "last_error": ""})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("COS video delivery lease lost")
		}
		return nil
	})
}

func RetryCOSVideoDelivery(db *gorm.DB, job *VideoDelivery, now int64) error {
	state, delay := "pending", int64(5)
	if now >= job.Deadline {
		state = "failed"
	}
	for i := 1; i < job.COSAttempts && delay < 300; i++ {
		delay *= 2
	}
	if delay > 300 {
		delay = 300
	}
	return db.Model(&VideoDelivery{}).Where("id = ? AND state = ? AND cos_state = ? AND lease_id = ?", job.ID, "ready", "pending", job.LeaseID).
		Updates(map[string]any{"cos_state": state, "next_attempt": now + delay, "lease_id": "", "lease_until": 0, "last_error": "cos_copy_retry"}).Error
}
