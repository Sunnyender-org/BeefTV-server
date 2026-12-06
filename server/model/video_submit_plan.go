package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

var errVideoSubmitClaimUnavailable = errors.New("video submit plan is not claimable")

// VideoSubmitPlan is the frozen send plan for one already-reserved video.
// Acceptance (identity, money, local receipt) is durable before the provider
// call; this row is what a deferred sender needs to reproduce that call without
// the original HTTP request or a channel credential.
type VideoSubmitPlan struct {
	Attempt               int    `gorm:"not null;default:0"`
	TaskID                int64  `gorm:"primaryKey"`
	SubmissionID          string `gorm:"type:varchar(64);index"`
	UserID                int    `gorm:"index"`
	TokenID               int
	Market                string `gorm:"type:varchar(16);index"`
	RequestID             string `gorm:"type:varchar(191)"`
	ChannelID             int
	ChannelKeyIndex       int
	CredentialFingerprint string `gorm:"type:varchar(64)"`
	Platform              string `gorm:"type:varchar(32)"`
	RoutingGroup          string `gorm:"type:varchar(64)"`
	ModelName             string `gorm:"type:varchar(191)"`
	UpstreamModelName     string `gorm:"type:varchar(191)"`
	OriginTaskID          string `gorm:"type:varchar(191)"`
	RequestMethod         string `gorm:"type:varchar(16)"`
	RequestPath           string `gorm:"type:varchar(255)"`
	IsModelMapped         bool
	ContentType           string `gorm:"type:varchar(255)"`
	Payload               []byte
	DispatchedAt          int64 `gorm:"index"`
	CreatedAt             int64 `gorm:"index"`
}

// SaveVideoSubmitPlan records the outbound body and routing of one reserved
// task. It never stores a provider credential: dispatch re-reads the channel.
func SaveVideoSubmitPlan(ctx context.Context, plan *VideoSubmitPlan, task *Task) error {
	if plan == nil || task == nil {
		return errors.New("video submit plan missing")
	}
	now := time.Now().Unix()
	plan.CreatedAt = now
	plan.DispatchedAt = 0
	return DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		var owned Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&owned, task.ID).Error; err != nil {
			return err
		}
		if owned.Status != TaskStatusSubmitting || owned.PrivateData.VideoDispatchStarted {
			return errVideoSubmitClaimUnavailable
		}
		if err := tx.Create(plan).Error; err != nil {
			return err
		}
		owned.PrivateData.ReferenceVideoObjectKeys = append([]string(nil), task.PrivateData.ReferenceVideoObjectKeys...)
		if len(task.PrivateData.ReferenceMediaKinds) > 0 {
			owned.PrivateData.ReferenceMediaKinds = append([]string(nil), task.PrivateData.ReferenceMediaKinds...)
		}
		owned.PrivateData.ResultObjectKey = task.PrivateData.ResultObjectKey
		owned.PrivateData.ExternalVideoOutput = task.PrivateData.ExternalVideoOutput
		owned.PrivateData.DirectVideoDelivery = task.PrivateData.DirectVideoDelivery
		owned.PrivateData.DirectVideoDeliveryByChannel = task.PrivateData.DirectVideoDeliveryByChannel
		owned.PrivateData.VideoDeliveryManaged = task.PrivateData.VideoDeliveryManaged
		return tx.Model(&Task{}).Where("id = ?", owned.ID).Update("private_data", owned.PrivateData).Error
	})
}

// ClaimVideoSubmitPlan is the once-only send fence. The task row is locked with
// the plan so a stale refund cannot mark FAILURE and still let this worker POST.
func ClaimVideoSubmitPlan(ctx context.Context, taskID int64) (bool, *VideoSubmitPlan, *Task, error) {
	now := time.Now().Unix()
	var plan VideoSubmitPlan
	var task Task
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, taskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || task.PrivateData.VideoDispatchStarted || task.PrivateData.VideoFaceRejection != "" {
			return errVideoSubmitClaimUnavailable
		}
		r := tx.Model(&VideoSubmitPlan{}).Where("task_id = ? AND dispatched_at = 0 AND attempt = ?", taskID, task.PrivateData.VideoSubmitAttempt).Update("dispatched_at", now)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errVideoSubmitClaimUnavailable
		}
		return tx.First(&plan, "task_id = ?", taskID).Error
	})
	if errors.Is(err, errVideoSubmitClaimUnavailable) {
		return false, nil, nil, nil
	}
	if err != nil {
		return false, nil, nil, err
	}
	return true, &plan, &task, nil
}

// VideoSubmitPlanPayloadRetention is how long outbound request bodies are kept
// on terminal video submit plans for post-mortem debugging before being cleared.
const VideoSubmitPlanPayloadRetention = 72 * time.Hour

// UndispatchedVideoSubmitTaskIDs lists reserved videos nobody has sent yet.
// A process that died after the local receipt would otherwise only be refunded
// by the stale sweep, after the caller already holds a task id.
func UndispatchedVideoSubmitTaskIDs(ctx context.Context, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 8
	}
	var ids []int64
	err := DB.WithContext(ctx).Table("video_submit_plans AS p").
		Joins("JOIN tasks t ON t.id = p.task_id").
		Where("p.dispatched_at = 0 AND t.status = ?", TaskStatusSubmitting).
		Order("p.created_at").
		Limit(limit).
		Pluck("p.task_id", &ids).Error
	return ids, err
}

// PruneTerminalVideoSubmitPlanPayloads clears outbound request payloads on
// dispatched plans whose tasks have reached SUCCESS or FAILURE and aged past
// cutoff, keeping metadata rows intact while preventing unbounded TOAST growth.
func PruneTerminalVideoSubmitPlanPayloads(ctx context.Context, cutoff int64, limit int) (int64, error) {
	if DB == nil || !DB.WithContext(ctx).Migrator().HasTable(&VideoSubmitPlan{}) || !DB.WithContext(ctx).Migrator().HasTable(&Task{}) {
		return 0, nil
	}
	if limit <= 0 {
		limit = 200
	}
	silent := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)})
	var taskIDs []int64
	if err := silent.Table("video_submit_plans AS p").
		Joins("JOIN tasks t ON t.id = p.task_id").
		Where("p.payload IS NOT NULL AND p.dispatched_at > 0 AND p.created_at < ? AND t.status IN ?",
			cutoff, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
		Order("p.created_at ASC").
		Limit(limit).
		Pluck("p.task_id", &taskIDs).Error; err != nil {
		return 0, err
	}
	if len(taskIDs) == 0 {
		return 0, nil
	}
	res := silent.Model(&VideoSubmitPlan{}).
		Where("task_id IN ? AND payload IS NOT NULL", taskIDs).
		Update("payload", nil)
	return res.RowsAffected, res.Error
}
