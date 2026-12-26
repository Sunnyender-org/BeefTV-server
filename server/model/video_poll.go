package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

const VideoPollMaxErrorDetailRunes = 256

// VideoPoll owns scheduling only. Task remains the generation and billing truth.
type VideoPoll struct {
	TaskID          int64  `gorm:"primaryKey;autoIncrement:false"`
	ChannelID       int    `gorm:"index:idx_video_poll_due"`
	NextPollAt      int64  `gorm:"index:idx_video_poll_due"`
	LeaseID         string `gorm:"type:varchar(64)"`
	LeaseUntil      int64
	Failures        int
	LastPollAt      int64
	LastDurationMS  int64
	LastHTTPCode    int
	LastErrorCode   string `gorm:"type:varchar(40)"`
	LastErrorDetail string `gorm:"type:varchar(256)"`
	Active          bool   `gorm:"index:idx_video_poll_due"`
}

var ErrVideoPollLeaseLost = errors.New("video poll lease lost")

type videoPollContextKey struct{}

func WithVideoPollLease(ctx context.Context, job VideoPoll) context.Context {
	return context.WithValue(ctx, videoPollContextKey{}, job)
}

// Call only after locking the Task row: all publishers use Task -> VideoPoll.
func checkVideoPollLease(tx *gorm.DB, taskID int64) error {
	job, ok := tx.Statement.Context.Value(videoPollContextKey{}).(VideoPoll)
	if !ok {
		return nil
	}
	if job.TaskID != taskID {
		return ErrVideoPollLeaseLost
	}
	var row VideoPoll
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ?", taskID).First(&row).Error; err != nil {
		return err
	}
	if !row.Active || row.LeaseID != job.LeaseID || row.LeaseUntil <= time.Now().UnixMilli() {
		return ErrVideoPollLeaseLost
	}
	return nil
}

var nonVideoTaskPlatforms = []constant.TaskPlatform{
	constant.TaskPlatformSuno,
	constant.TaskPlatformMidjourney,
	constant.TaskPlatformGptImage,
	constant.TaskPlatformPresentation,
	constant.TaskPlatformOnlineImage,
	constant.TaskPlatformOnlineVideoPending,
	constant.TaskPlatformSyncImage,
}

const videoPollingPartialIndexAdvisoryLockID int64 = 0x6265656674767670

func sqlQuoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func videoPollingPartialIndexDefs() []pgPartialIndexDef {
	quotedPlatforms := make([]string, 0, len(nonVideoTaskPlatforms))
	for _, p := range nonVideoTaskPlatforms {
		quotedPlatforms = append(quotedPlatforms, sqlQuoteLiteral(string(p)))
	}
	activePollingPredicate := fmt.Sprintf(
		"platform NOT IN (%s) AND status NOT IN (%s, %s) AND progress <> '100%%'",
		strings.Join(quotedPlatforms, ","),
		sqlQuoteLiteral(string(TaskStatusSuccess)),
		sqlQuoteLiteral(string(TaskStatusFailure)),
	)
	deliveryRefundPredicate := fmt.Sprintf(
		"status = %s AND CAST(private_data AS TEXT) LIKE %s AND CAST(private_data AS TEXT) LIKE %s",
		sqlQuoteLiteral(string(TaskStatusFailure)),
		sqlQuoteLiteral(taskBillingStateRefundedPattern),
		sqlQuoteLiteral(taskVideoDeliveryStateFailedPattern),
	)
	return []pgPartialIndexDef{
		{
			table:     "tasks",
			name:      "idx_tasks_video_polling_active",
			keyCols:   "id, status, channel_id, submit_time",
			predicate: activePollingPredicate,
		},
		{
			table:     "tasks",
			name:      "idx_tasks_delivery_refund_ready",
			keyCols:   "id",
			predicate: deliveryRefundPredicate,
		},
		{
			table:     "video_submissions",
			name:      "idx_video_submissions_log_lag",
			keyCols:   "created_at, task_id, id",
			predicate: "task_id > 0 AND log_version > published_log_version",
		},
		{
			table:     "video_submissions",
			name:      "idx_video_submissions_pending_terminal",
			keyCols:   "created_at, task_id, id",
			predicate: "task_id > 0 AND published_log_version < 3",
		},
		{
			table:     "video_polls",
			name:      "idx_video_polls_active_due",
			keyCols:   "next_poll_at, channel_id, lease_until, task_id",
			predicate: "active = true",
		},
		{
			table:     "video_deliveries",
			name:      "idx_video_deliveries_claimable",
			keyCols:   "next_attempt, lease_until, id",
			predicate: "state IN ('pending', 'cleanup') OR (state = 'ready' AND cos_state = 'pending')",
		},
		{
			table:     "image_transfers",
			name:      "idx_image_transfers_active_expires",
			keyCols:   "expires_at",
			predicate: "state <> 'expired'",
		},
	}
}

// EnsureVideoPollingIndexesWithDB creates PostgreSQL partial indexes supporting
// fast video poll discovery, active due-queue scans, submission log recovery,
// video delivery claims, and active image transfer expiry without blocking writes.
func EnsureVideoPollingIndexesWithDB(db *gorm.DB) error {
	return ensurePGPartialIndexes(db, videoPollingPartialIndexAdvisoryLockID, "video polling", videoPollingPartialIndexDefs())
}

func IsVideoTaskPlatform(platform constant.TaskPlatform) bool {
	for _, nonVideo := range nonVideoTaskPlatforms {
		if platform == nonVideo {
			return false
		}
	}
	return true
}

func videoTasks(db *gorm.DB) *gorm.DB {
	return db.Model(&Task{}).Where("platform NOT IN ?", nonVideoTaskPlatforms)
}
func videoPollingTasks(db *gorm.DB) *gorm.DB {
	return videoTasks(db).Where("status NOT IN ?", []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).Where("progress <> ?", "100%")
}

// Keyset discovery wraps, so the historical first-1000 limit cannot starve tasks.
func DiscoverVideoPolls(ctx context.Context, after int64, limit int) (int64, error) {
	db := DB.WithContext(ctx)
	var tasks []Task
	if err := videoPollingTasks(db).Where("status NOT IN ?", []TaskStatus{TaskStatusSubmitting, TaskStatusReconciling}).Select("id", "channel_id").Where("id > ?", after).Order("id").Limit(limit).Find(&tasks).Error; err != nil {
		return after, err
	}
	if len(tasks) == 0 {
		return 0, nil
	}
	rows := make([]VideoPoll, 0, len(tasks))
	now := time.Now().UnixMilli()
	for _, t := range tasks {
		rows = append(rows, VideoPoll{TaskID: t.ID, ChannelID: t.ChannelId, NextPollAt: now, Active: true})
	}
	err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
	return tasks[len(tasks)-1].ID, err
}

func DueVideoPollChannels(ctx context.Context, now int64, excluded []int, limit int, perChannel ...int) ([]int, error) {
	return dueTaskPollChannels(ctx, now, excluded, limit, false, perChannel...)
}
func DueImagePollChannels(ctx context.Context, now int64, excluded []int, limit int, perChannel int) ([]int, error) {
	return dueTaskPollChannels(ctx, now, excluded, limit, true, perChannel)
}

// This queue always runs, even when generation uses the legacy video poller.
// Completed Topaz invoices must remain claimable after delivery in either mode.
func alwaysOnTaskPollIDs(db *gorm.DB) *gorm.DB {
	return db.Model(&Task{}).Select("id").Where("platform IN ? OR (platform = ? AND status = ?)", []constant.TaskPlatform{constant.TaskPlatformSyncImage, constant.TaskPlatformOnlineImage}, constant.TaskPlatformFalUpscale, TaskStatusSuccess)
}

func dueTaskPollChannels(ctx context.Context, now int64, excluded []int, limit int, imagesOnly bool, perChannel ...int) ([]int, error) {
	var channels []int
	q := DB.WithContext(ctx).Table("video_polls AS p").Joins("LEFT JOIN video_poll_channels AS c ON c.channel_id = p.channel_id").Where("p.active = ? AND p.next_poll_at <= ? AND p.lease_until <= ?", true, now, now).Where("c.next_start_at IS NULL OR c.next_start_at <= ?", now)
	if imagesOnly {
		q = q.Where("p.task_id IN (?)", alwaysOnTaskPollIDs(DB))
	}
	if len(excluded) > 0 {
		q = q.Where("p.channel_id NOT IN ?", excluded)
	}
	if len(perChannel) > 0 {
		busy := DB.Model(&VideoPoll{}).Select("channel_id").Where("active = ? AND lease_until > ? AND next_poll_at <= ?", true, now, now).Group("channel_id").Having("COUNT(*) >= ?", perChannel[0])
		q = q.Where("p.channel_id NOT IN (?)", busy)
	}
	err := q.Select("p.channel_id").Group("p.channel_id").Order("MIN(p.next_poll_at), p.channel_id").Limit(limit).Pluck("p.channel_id", &channels).Error
	return channels, err
}

// A small channel row serializes admission across blue/green processes. Row 0
// is the global capacity gate; channel IDs are positive. No network under locks.
type VideoPollChannel struct {
	ChannelID      int `gorm:"primaryKey;autoIncrement:false"`
	NextStartAt    int64
	LastCallbackAt int64 `gorm:"not null;default:0"`
}

func RecordVideoPollChannelCallback(ctx context.Context, channelID int, unixSec int64) error {
	if channelID <= 0 || unixSec <= 0 || DB == nil {
		return nil
	}
	db := DB.WithContext(ctx)
	if DB.Logger != nil {
		db = db.Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)})
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoPollChannel{ChannelID: channelID}).Error; err != nil {
		return err
	}
	return db.Model(&VideoPollChannel{}).
		Where("channel_id = ? AND (last_callback_at IS NULL OR last_callback_at < ?)", channelID, unixSec).
		Update("last_callback_at", unixSec).Error
}

func HasRecentVideoPollChannelCallback(ctx context.Context, channelID int, minUnixSec, maxUnixSec int64) bool {
	if channelID <= 0 || minUnixSec <= 0 || DB == nil {
		return false
	}
	db := DB.WithContext(ctx)
	if DB.Logger != nil {
		db = db.Session(&gorm.Session{Logger: DB.Logger.LogMode(gormlogger.Silent)})
	}
	var row VideoPollChannel
	if err := db.Select("last_callback_at").Where("channel_id = ?", channelID).First(&row).Error; err != nil {
		return false
	}
	return row.LastCallbackAt >= minUnixSec && (maxUnixSec <= 0 || row.LastCallbackAt <= maxUnixSec)
}

func ClaimVideoPoll(ctx context.Context, channelID int, now int64, lease time.Duration, workers, perChannel int, spacing time.Duration, imagesOnly ...bool) (*VideoPoll, error) {
	if channelID <= 0 {
		return nil, errors.New("invalid polling channel")
	}
	db := DB.WithContext(ctx)
	for _, id := range []int{0, channelID} {
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoPollChannel{ChannelID: id}).Error; err != nil {
			return nil, err
		}
	}
	var claimed *VideoPoll
	err := db.Transaction(func(tx *gorm.DB) error {
		var global, channel VideoPollChannel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&global, "channel_id = ?", 0).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&channel, "channel_id = ?", channelID).Error; err != nil {
			return err
		}
		// Admission may wait on another process. Budget time starts after locks,
		// never from the stale coordinator tick.
		now = max(now, time.Now().UnixMilli())
		if channel.NextStartAt > now {
			return nil
		}
		var n int64
		running := tx.Model(&VideoPoll{}).Where("active = ? AND lease_until > ? AND next_poll_at <= ?", true, now, now)
		if err := running.Count(&n).Error; err != nil {
			return err
		}
		if n >= int64(workers) {
			return nil
		}
		if err := running.Where("channel_id = ?", channelID).Count(&n).Error; err != nil {
			return err
		}
		if n >= int64(perChannel) {
			return nil
		}
		var row VideoPoll
		due := tx.Where("channel_id = ? AND active = ? AND next_poll_at <= ? AND lease_until <= ?", channelID, true, now, now)
		if len(imagesOnly) > 0 && imagesOnly[0] {
			due = due.Where("task_id IN (?)", alwaysOnTaskPollIDs(tx))
		}
		err := due.Order("next_poll_at,task_id").First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		previousLease := row.LeaseID
		row.LeaseID = common.GetUUID()
		row.LeaseUntil = now + lease.Milliseconds()
		r := tx.Model(&VideoPoll{}).Where("task_id = ? AND active = ? AND next_poll_at <= ? AND lease_until <= ? AND lease_id = ?", row.TaskID, true, now, now, previousLease).Updates(map[string]any{"lease_id": row.LeaseID, "lease_until": row.LeaseUntil})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return nil
		}

		if err := tx.Model(&VideoPollChannel{}).Where("channel_id = ?", channelID).Update("next_start_at", now+spacing.Milliseconds()).Error; err != nil {
			return err
		}
		claimed = &row
		return nil
	})
	return claimed, err
}
func CooldownVideoPollChannel(ctx context.Context, channelID int, until int64) error {
	return DB.WithContext(ctx).Model(&VideoPollChannel{}).Where("channel_id = ? AND next_start_at < ?", channelID, until).Update("next_start_at", until).Error
}

func FinishVideoPoll(ctx context.Context, job VideoPoll, next int64, duration int64, status int, code, detail string, terminal bool) error {
	failures := 0
	if code != "" {
		failures = job.Failures + 1
	}
	r := DB.WithContext(ctx).Model(&VideoPoll{}).Where("task_id = ? AND lease_id = ?", job.TaskID, job.LeaseID).Updates(map[string]any{"next_poll_at": next, "lease_id": "", "lease_until": 0, "failures": failures, "last_poll_at": time.Now().UnixMilli(), "last_duration_ms": duration, "last_http_code": status, "last_error_code": code, "last_error_detail": detail, "active": !terminal})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrVideoPollLeaseLost
	}
	return nil
}

func UpdatePolledTask(ctx context.Context, task *Task, from TaskStatus) (bool, error) {
	won := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, task.ID).Error; err != nil {
			return err
		}
		if err := checkVideoPollLease(tx, task.ID); err != nil {
			return err
		}
		if current.PrivateData.VideoSubmitAttempt != task.PrivateData.VideoSubmitAttempt {
			return nil
		}
		r := tx.Model(task).Where("status = ?", from).Select("*").Updates(task)
		won = r.RowsAffected == 1
		return r.Error
	})
	return won, err
}

func GetUnfinishedSunoTasks(limit int) []*Task {
	var tasks []*Task
	DB.Where("platform = ? AND status NOT IN ? AND progress <> ?", constant.TaskPlatformSuno, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}, "100%").Order("id").Limit(limit).Find(&tasks)
	return tasks
}
