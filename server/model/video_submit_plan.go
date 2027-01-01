package model

import (
	"context"
	"errors"
	"strings"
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

// VideoSubmitPlanSummary holds scheduling metadata for one parked send plan
// without reading the outbound request body BLOB.
type VideoSubmitPlanSummary struct {
	TaskID            int64
	ChannelID         int
	UserID            int
	TokenID           int
	ModelName         string
	UpstreamModelName string
	CreatedAt         int64
	SubmitPriority    string
}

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

// UndispatchedVideoSubmitPlans returns a priority-aware fair slice of parked
// plans without letting one customer's large batch (or many batch users) hide
// real-time tasks behind per-user or global LIMIT caps:
//   - slice 0: non-batch-tool models without explicit submit_priority="low"
//   - slice 1: batch-tool models without explicit submit_priority="low"
//   - slice 2: explicitly downgraded submit_priority="low"
//
// Within each slice, rows are partitioned by (channel_id, user_id, token_id) so
// a user's desktop/web token is never hidden behind their own external API batch.
func UndispatchedVideoSubmitPlans(ctx context.Context, perUserLimit, maxRows int, batchToolModels []string) ([]VideoSubmitPlanSummary, error) {
	if perUserLimit <= 0 {
		perUserLimit = 4
	}
	if maxRows <= 0 {
		maxRows = 128
	}
	db := DB
	if db == nil {
		return nil, nil
	}
	normalizedTools := make([]string, 0, len(batchToolModels))
	for _, m := range batchToolModels {
		if trimmed := strings.ToLower(strings.TrimSpace(m)); trimmed != "" {
			normalizedTools = append(normalizedTools, trimmed)
		}
	}
	type rawRow struct {
		TaskID            int64           `gorm:"column:task_id"`
		ChannelID         int             `gorm:"column:channel_id"`
		UserID            int             `gorm:"column:user_id"`
		TokenID           int             `gorm:"column:token_id"`
		ModelName         string          `gorm:"column:model_name"`
		UpstreamModelName string          `gorm:"column:upstream_model_name"`
		CreatedAt         int64           `gorm:"column:created_at"`
		PrivateData       TaskPrivateData `gorm:"column:private_data"`
	}
	perChannelCap := max(16, maxRows/4)
	lowDowngradeSQL := `(COALESCE(CAST(t.private_data AS TEXT), '') LIKE '%"submit_priority":"low"%' OR COALESCE(CAST(t.private_data AS TEXT), '') LIKE '%"submit_priority": "low"%')`
	fetchSlice := func(extraWhere string, extraArgs ...any) ([]rawRow, error) {
		var rows []rawRow
		query := `
			SELECT task_id, channel_id, user_id, token_id, model_name, upstream_model_name, created_at, private_data
			FROM (
				SELECT
					task_id, channel_id, user_id, token_id, model_name, upstream_model_name, created_at, private_data, rn,
					ROW_NUMBER() OVER (PARTITION BY channel_id ORDER BY rn ASC, created_at ASC, task_id ASC) AS ch_rn
				FROM (
					SELECT
						p.task_id,
						p.channel_id,
						p.user_id,
						p.token_id,
						p.model_name,
						p.upstream_model_name,
						p.created_at,
						t.private_data,
						ROW_NUMBER() OVER (PARTITION BY p.channel_id, p.user_id, p.token_id ORDER BY p.created_at ASC, p.task_id ASC) AS rn
					FROM video_submit_plans AS p
					JOIN tasks t ON t.id = p.task_id
					WHERE p.dispatched_at = 0 AND t.status = ? AND ` + extraWhere + `
				) per_user
				WHERE rn <= ?
			) per_channel
			WHERE ch_rn <= ?
			ORDER BY rn ASC, created_at ASC, task_id ASC
			LIMIT ?
		`
		args := make([]any, 0, 4+len(extraArgs))
		args = append(args, TaskStatusSubmitting)
		args = append(args, extraArgs...)
		args = append(args, perUserLimit, perChannelCap, maxRows)
		if err := db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
			return nil, err
		}
		return rows, nil
	}
	var combined []rawRow
	if len(normalizedTools) == 0 {
		rtRows, err := fetchSlice("NOT " + lowDowngradeSQL)
		if err != nil {
			return nil, err
		}
		combined = append(combined, rtRows...)
	} else {
		rtRows, err := fetchSlice("NOT "+lowDowngradeSQL+" AND LOWER(COALESCE(p.model_name,'')) NOT IN ? AND LOWER(COALESCE(p.upstream_model_name,'')) NOT IN ?", normalizedTools, normalizedTools)
		if err != nil {
			return nil, err
		}
		toolRows, err := fetchSlice("NOT "+lowDowngradeSQL+" AND (LOWER(COALESCE(p.model_name,'')) IN ? OR LOWER(COALESCE(p.upstream_model_name,'')) IN ?)", normalizedTools, normalizedTools)
		if err != nil {
			return nil, err
		}
		combined = append(combined, rtRows...)
		combined = append(combined, toolRows...)
	}
	lowRows, err := fetchSlice(lowDowngradeSQL)
	if err != nil {
		return nil, err
	}
	combined = append(combined, lowRows...)

	seen := make(map[int64]struct{}, len(combined))
	out := make([]VideoSubmitPlanSummary, 0, len(combined))
	for _, row := range combined {
		if _, dup := seen[row.TaskID]; dup {
			continue
		}
		seen[row.TaskID] = struct{}{}
		out = append(out, VideoSubmitPlanSummary{
			TaskID:            row.TaskID,
			ChannelID:         row.ChannelID,
			UserID:            row.UserID,
			TokenID:           row.TokenID,
			ModelName:         row.ModelName,
			UpstreamModelName: row.UpstreamModelName,
			CreatedAt:         row.CreatedAt,
			SubmitPriority:    row.PrivateData.SubmitPriority,
		})
	}
	return out, nil
}

// ChannelDispatchedVideoInflightCounts counts upstream-dispatched tasks per
// channel (accepted active statuses plus claimed SUBMITTING rows already sent
// upstream). Parked plans (SUBMITTING with dispatched_at = 0) are excluded.
func ChannelDispatchedVideoInflightCounts(ctx context.Context, channelIDs []int) (map[int]int, error) {
	out := make(map[int]int, len(channelIDs))
	db := DB
	if len(channelIDs) == 0 || db == nil {
		return out, nil
	}
	type countRow struct {
		ChannelID int `gorm:"column:channel_id"`
		Cnt       int `gorm:"column:cnt"`
	}
	var rows []countRow
	activeStatuses := []TaskStatus{TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress, TaskStatusNotStart}
	recentReconcilingCutoff := time.Now().Add(-5 * time.Minute).Unix()
	err := db.WithContext(ctx).Table("tasks AS t").
		Select("t.channel_id AS channel_id, COUNT(*) AS cnt").
		Joins("LEFT JOIN video_submit_plans p ON p.task_id = t.id").
		Where("t.channel_id IN ? AND (t.status IN ? OR (t.status = ? AND p.dispatched_at > 0) OR (t.status = ? AND p.dispatched_at >= ?))",
			channelIDs, activeStatuses, TaskStatusSubmitting, TaskStatusReconciling, recentReconcilingCutoff).
		Group("t.channel_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ChannelID] = r.Cnt
	}
	return out, nil
}

// RequeueRejectedVideoSubmitPlan atomically re-parks a deferred plan after an
// explicit pre-creation rejection (such as HTTP 429 queue_full from a
// self-hosted gateway) so the durable reservoir can retry safely without
// losing or refunding the task. Both plan.Attempt and task.VideoSubmitAttempt
// advance together to keep claim fencing and reconciliation clocks aligned.
func RequeueRejectedVideoSubmitPlan(ctx context.Context, taskID int64, maxAttempts int) (bool, int, error) {
	db := DB
	if taskID <= 0 || maxAttempts <= 0 || db == nil {
		return false, 0, nil
	}
	requeued := false
	nextAttempt := 0
	err := db.WithContext(ctx).Session(&gorm.Session{Logger: db.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, taskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || task.PrivateData.UpstreamTaskID != "" {
			return nil
		}
		var plan VideoSubmitPlan
		if err := tx.First(&plan, "task_id = ?", taskID).Error; err != nil {
			return err
		}
		if plan.Attempt != task.PrivateData.VideoSubmitAttempt || plan.Attempt >= maxAttempts-1 {
			return nil
		}
		nextAttempt = plan.Attempt + 1
		if err := tx.Model(&VideoSubmitPlan{}).
			Where("task_id = ? AND attempt = ?", taskID, plan.Attempt).
			Updates(map[string]any{
				"attempt":       nextAttempt,
				"dispatched_at": 0,
			}).Error; err != nil {
			return err
		}
		task.PrivateData.VideoSubmitAttempt = nextAttempt
		task.PrivateData.VideoDispatchStarted = false
		task.PrivateData.VideoDispatchStartedAt = 0
		if err := tx.Model(&Task{}).Where("id = ?", taskID).Update("private_data", task.PrivateData).Error; err != nil {
			return err
		}
		requeued = true
		return nil
	})
	return requeued, nextAttempt, err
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

// CancelQueuedVideoSubmitPlan atomically cancels and refunds a video task that
// is still parked in the durable Postgres reservoir (SUBMITTING, undispatched,
// no upstream task ID). It locks the task row FOR UPDATE just like
// ClaimVideoSubmitPlan so dispatch and cancel cannot both win.
func CancelQueuedVideoSubmitPlan(ctx context.Context, taskID int64, reason string) (Task, TaskBillingResult, error) {
	var task Task
	var result TaskBillingResult
	if taskID <= 0 || DB == nil {
		return task, result, nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "video task cancelled"
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, taskID).Error; err != nil {
			return err
		}
		if task.Status != TaskStatusSubmitting || task.PrivateData.VideoDispatchStarted || TaskHasRecoverableUpstreamIdentity(&task) || task.PrivateData.VideoFaceRejection != "" {
			return nil
		}
		del := tx.Where("task_id = ? AND dispatched_at = 0 AND attempt = ?", taskID, task.PrivateData.VideoSubmitAttempt).Delete(&VideoSubmitPlan{})
		if del.Error != nil {
			return del.Error
		}
		if del.RowsAffected != 1 {
			return nil
		}
		now := time.Now().Unix()
		task.Status = TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		task.FailReason = reason
		var billErr error
		result, billErr = CompleteTaskBillingWithDB(tx, &task, TaskStatusSubmitting, 0, true)
		return billErr
	})
	if err != nil || !result.Won {
		return task, result, err
	}
	PublishTaskBillingCommit(&task, result)
	return task, result, nil
}
