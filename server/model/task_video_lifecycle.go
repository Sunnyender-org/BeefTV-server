package model

import (
	"strconv"

	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DoubaoVideoTaskPlatform is the stored platform for type-54 Doubao/WhatsToken video tasks.
func DoubaoVideoTaskPlatform() constant.TaskPlatform {
	return constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeDoubaoVideo))
}

func (t *Task) ResultHidden() bool {
	return t != nil && t.Properties.Deleted
}

// GetByTaskIdAndToken requires both the owning user and the creating token.
// A token mismatch is reported as not found so callers cannot probe other keys.
func GetByTaskIdAndToken(userID, tokenID int, taskID string) (*Task, bool, error) {
	task, exist, err := GetByTaskId(userID, taskID)
	if err != nil || !exist || task == nil {
		return nil, false, err
	}
	if tokenID <= 0 || task.PrivateData.TokenId != tokenID {
		return nil, false, nil
	}
	return task, true, nil
}

// ListUserPlatformTasks returns one page of a user's tasks for a stored platform.
// Token, model, and deleted filters stay in the caller so JSON columns stay cross-DB.
func ListUserPlatformTasks(userID int, platform constant.TaskPlatform, afterID int64, limit int, ascending bool) ([]*Task, error) {
	return ListUserPlatformsTasks(userID, []constant.TaskPlatform{platform}, afterID, limit, ascending)
}

func ListUserPlatformsTasks(userID int, platforms []constant.TaskPlatform, afterID int64, limit int, ascending bool) ([]*Task, error) {
	if userID <= 0 || len(platforms) == 0 || limit <= 0 {
		return nil, nil
	}
	query := DB.Where("user_id = ? AND platform IN ?", userID, platforms)
	if afterID > 0 {
		if ascending {
			query = query.Where("id > ?", afterID)
		} else {
			query = query.Where("id < ?", afterID)
		}
	}
	order := "id desc"
	if ascending {
		order = "id asc"
	}
	var tasks []*Task
	if err := query.Order(order).Limit(limit).Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

// HideTaskResult marks only the deleted flag. It reloads properties inside a
// status CAS so a stale worker copy cannot overwrite quota or private billing.
func (t *Task) HideTaskResult() (bool, error) {
	if t == nil || t.ID <= 0 {
		return false, nil
	}
	var hidden Task
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&hidden, t.ID).Error; err != nil {
			return err
		}
		if hidden.Properties.Deleted {
			return nil
		}
		props := hidden.Properties
		props.Deleted = true
		result := tx.Model(&Task{}).Where("id = ? AND status = ?", hidden.ID, hidden.Status).Update("properties", props)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		hidden.Properties = props
		if hidden.PrivateData.VideoDeliveryState != "" {
			return scheduleVideoCleanup(tx, hidden.ID)
		}
		return nil
	})
	if err == gorm.ErrRecordNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	t.Properties = hidden.Properties
	return true, nil
}
