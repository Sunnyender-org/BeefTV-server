package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// VideoSubmission records acceptance, never a second generation or money ledger.
// A claim is not expired automatically: a crashed POST may have reached upstream.
type VideoSubmission struct {
	ID           string `gorm:"primaryKey;type:varchar(64)"`
	RequestHash  string `gorm:"type:varchar(64)"`
	UserID       int    `gorm:"index"`
	TokenID      int
	Market       string `gorm:"type:varchar(16);index"`
	TaskID       int64  `gorm:"index"`
	PublicTaskID string `gorm:"type:varchar(191);index"`
	RequestID    string `gorm:"type:varchar(191)"`
	ChannelID    int    `gorm:"index"`
	CreatedAt    int64  `gorm:"index"`
	UpdatedAt    int64
	State        string `gorm:"type:varchar(20);index"`
	// RequestedCount is how many videos this claim asked for. Admission uses it so
	// an in-flight batch occupies N slots while it waits for its tasks, instead of
	// one slot per submission row.
	RequestedCount      int
	ReservedQuota       int
	AcceptedQuota       int
	LogVersion          int
	PublishedLogVersion int
	ResponseCode        int
	ResponseBody        string `gorm:"type:text"`
	ResponseType        string `gorm:"type:varchar(80)"`
	ResponseRatios      string `gorm:"type:text"`
}

var ErrVideoSubmissionConflict = errors.New("idempotency key was already used with a different request")

// ClaimVideoSubmission uses the unique key as the cross-process ownership gate.
// No transaction is held while contacting a provider.
func ClaimVideoSubmission(ctx context.Context, row *VideoSubmission) (bool, error) {
	row.CreatedAt = time.Now().Unix()
	row.UpdatedAt = row.CreatedAt
	row.State = "submitting"
	r := DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if r.Error != nil {
		return false, r.Error
	}
	if r.RowsAffected == 1 {
		return true, nil
	}
	var previous VideoSubmission
	if err := DB.WithContext(ctx).First(&previous, "id = ?", row.ID).Error; err != nil {
		return false, err
	}
	if previous.RequestHash != row.RequestHash {
		return false, ErrVideoSubmissionConflict
	}
	*row = previous
	return false, nil
}

// CompleteVideoSubmission retains the original public response across restarts.
// Only a still-owned first execution can publish; repeats never execute upstream.
func CompleteVideoSubmission(ctx context.Context, row *VideoSubmission, state string, status int, body, contentType, ratios string) error {
	r := DB.WithContext(ctx).Model(&VideoSubmission{}).Where("id = ? AND state = ?", row.ID, "submitting").Updates(map[string]any{
		"state": state, "response_code": status, "response_body": body, "response_type": contentType, "response_ratios": ratios, "updated_at": time.Now().Unix(),
	})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// VideoAdmissionGate serializes only acceptance checks, never network work.
// Tasks own accepted generation slots; unlinked submissions cover the POST gap.
type VideoAdmissionGate struct {
	ID      int `gorm:"primaryKey;autoIncrement:false"`
	Touched int64
}

var ErrVideoCapacity = errors.New("video in-flight capacity reached")
var ErrVideoChannelCapacity = fmt.Errorf("channel %w", ErrVideoCapacity)
var ErrExternalVideoConcurrency = errors.New("external api video concurrency limit reached")

func desktopManagedTokenIDSet(tx *gorm.DB, userID int) map[int]bool {
	out := map[int]bool{}
	if tx == nil || userID <= 0 {
		return out
	}
	var ids []int
	if err := tx.Model(&DesktopAuthDevice{}).
		Where("user_id = ? AND client_id = ? AND token_id > ?", userID, DesktopAuthBeefTVClientID, 0).
		Distinct("token_id").
		Pluck("token_id", &ids).Error; err != nil {
		return out
	}
	for _, id := range ids {
		if id > 0 {
			out[id] = true
		}
	}
	return out
}

// unlinkedInflightVideoSubmissions selects admitted submissions still in the
// pre-task POST gap. Rows that already acquired a task (task_id > 0) or
// published terminal billing logs (published_log_version >= 3) are owned by
// tasks (or have already finished and been purged), so they must never hold
// concurrency slots if their historical task row is later deleted.
func unlinkedInflightVideoSubmissions(db *gorm.DB) *gorm.DB {
	return db.Table("video_submissions AS s").
		Where("s.channel_id > ? AND s.state IN ? AND s.task_id = ? AND s.published_log_version < ?", 0, []string{"submitting", "unknown"}, 0, 3).
		Where("NOT EXISTS (SELECT 1 FROM tasks t WHERE t.task_id = s.public_task_id AND t.user_id = s.user_id)")
}

func countExternalInflightVideoSlots(tx *gorm.DB, userID int, excludeSubmissionID string) (int64, error) {
	if tx == nil || userID <= 0 {
		return 0, nil
	}
	desktopSet := desktopManagedTokenIDSet(tx, userID)

	var activeTasks []Task
	if err := videoPollingTasks(tx).
		Select("id", "task_id", "private_data").
		Where("user_id = ?", userID).
		Find(&activeTasks).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, t := range activeTasks {
		tid := t.PrivateData.TokenId
		if tid > 0 && !desktopSet[tid] {
			count++
		}
	}

	q := unlinkedInflightVideoSubmissions(tx).
		Where("s.user_id = ? AND s.token_id > ?", userID, 0)
	if excludeSubmissionID != "" {
		q = q.Where("s.id <> ?", excludeSubmissionID)
	}
	if len(desktopSet) > 0 {
		desktopIDs := make([]int, 0, len(desktopSet))
		for id := range desktopSet {
			desktopIDs = append(desktopIDs, id)
		}
		q = q.Where("s.token_id NOT IN ?", desktopIDs)
	}
	var reserved int64
	if err := q.Select("COALESCE(SUM(COALESCE(s.requested_count, 1)), 0)").Scan(&reserved).Error; err != nil {
		return 0, err
	}
	return count + reserved, nil
}

// CountChannelInflightVideoSlots returns the current number of active polling
// video tasks plus unlinked reserved submission slots targeting channelID.
// Mirrors the exact channel capacity predicate enforced in admitVideoSubmission.
func CountChannelInflightVideoSlots(ctx context.Context, channelID int) (int64, error) {
	if DB == nil || channelID <= 0 {
		return 0, nil
	}
	db := DB
	if ctx != nil {
		db = db.WithContext(ctx)
	}
	var activeTasks int64
	if err := videoPollingTasks(db).Where("channel_id = ?", channelID).Count(&activeTasks).Error; err != nil {
		return 0, err
	}
	var reserved int64
	if err := unlinkedInflightVideoSubmissions(db).
		Where("s.channel_id = ?", channelID).
		Select("COALESCE(SUM(COALESCE(s.requested_count, 1)), 0)").
		Scan(&reserved).Error; err != nil {
		return 0, err
	}
	return activeTasks + reserved, nil
}

// CountUserExternalInflightVideos returns the current number of active/reserved
// async video/audio/upscale generation slots held by external manual API keys
// for userID, excluding BeefTV desktop-managed and web sessions.
func CountUserExternalInflightVideos(ctx context.Context, userID int) int {
	if DB == nil || userID <= 0 {
		return 0
	}
	n, err := countExternalInflightVideoSlots(DB.WithContext(ctx), userID, "")
	if err != nil || n < 0 {
		return 0
	}
	return int(n)
}

func AdmitVideoSubmission(ctx context.Context, row *VideoSubmission, channelID, userLimit, channelLimit int, globalLimits ...int) error {
	return AdmitVideoBatchSubmission(ctx, row, channelID, 1, userLimit, channelLimit, globalLimits...)
}

// AdmitVideoBatchSubmission reserves count slots in one short transaction. A
// batch of N needs `in flight + N <= limit`; raising the threshold instead would
// let two batches each pass a check that neither can actually satisfy.
func AdmitVideoBatchSubmission(ctx context.Context, row *VideoSubmission, channelID, count, userLimit, channelLimit int, globalLimits ...int) error {
	if count < 1 {
		count = 1
	}
	globalLimit := 0
	if len(globalLimits) > 0 {
		globalLimit = globalLimits[0]
	}
	return admitVideoSubmission(ctx, row, channelID, count, userLimit, channelLimit, globalLimit, 0, 0)
}

// AdmitVideoBatchSubmissionWithExternalLimit enforces both standard video
// admission limits and an external-API-only combined concurrency cap across
// active external async video tasks plus other in-flight external sync/image leases.
func AdmitVideoBatchSubmissionWithExternalLimit(ctx context.Context, row *VideoSubmission, channelID, count, userLimit, channelLimit, globalLimit, externalUserLimit, externalOtherInflight int) error {
	if count < 1 {
		count = 1
	}
	return admitVideoSubmission(ctx, row, channelID, count, userLimit, channelLimit, globalLimit, externalUserLimit, externalOtherInflight)
}

func admitVideoSubmission(ctx context.Context, row *VideoSubmission, channelID, count, userLimit, channelLimit, globalLimit, externalUserLimit, externalOtherInflight int) error {
	db := DB.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoAdmissionGate{ID: 1}).Error; err != nil {
		return err
	}
	need := int64(count)
	return db.Transaction(func(tx *gorm.DB) error {
		// A write also obtains SQLite's writer lock before any capacity reads.
		if err := tx.Model(&VideoAdmissionGate{}).Where("id = ?", 1).Update("touched", time.Now().UnixNano()).Error; err != nil {
			return err
		}
		var current VideoSubmission
		if err := tx.First(&current, "id = ?", row.ID).Error; err != nil {
			return err
		}
		if current.State != "submitting" {
			return errors.New("submission is not pending")
		}
		tasks := videoPollingTasks(tx)
		// Record what this claim occupies before anyone counts it, so a batch in
		// flight holds N slots rather than one.
		if err := tx.Model(&VideoSubmission{}).Where("id = ?", row.ID).Update("requested_count", need).Error; err != nil {
			return err
		}
		// Unlinked submissions still waiting for their tasks count the videos they
		// asked for (`requested_count`), not one row each.
		reservedSlots := func(scope string, args ...any) (int64, error) {
			q := unlinkedInflightVideoSubmissions(tx).Where("s.id <> ?", row.ID)
			if scope != "" {
				q = q.Where(scope, args...)
			}
			var sum int64
			if err := q.Select("COALESCE(SUM(COALESCE(s.requested_count, 1)), 0)").Scan(&sum).Error; err != nil {
				return 0, err
			}
			return sum, nil
		}
		if globalLimit > 0 {
			var n int64
			if err := videoPollingTasks(tx).Count(&n).Error; err != nil {
				return err
			}
			r, err := reservedSlots("")
			if err != nil {
				return err
			}
			if n+r+need > int64(globalLimit) {
				return ErrVideoCapacity
			}
		}
		if externalUserLimit > 0 {
			extSlots, err := countExternalInflightVideoSlots(tx, row.UserID, row.ID)
			if err != nil {
				return err
			}
			other := int64(max(0, externalOtherInflight))
			if extSlots+other+need > int64(externalUserLimit) {
				return ErrExternalVideoConcurrency
			}
		}
		if userLimit > 0 {
			var n int64
			if err := tasks.Where("user_id = ? AND site_market = ?", row.UserID, row.Market).Count(&n).Error; err != nil {
				return err
			}
			r, err := reservedSlots("s.user_id = ? AND s.market = ?", row.UserID, row.Market)
			if err != nil {
				return err
			}
			if n+r+need > int64(userLimit) {
				return ErrVideoCapacity
			}
		}
		if channelLimit > 0 {
			var n int64
			if err := videoPollingTasks(tx).Where("channel_id = ?", channelID).Count(&n).Error; err != nil {
				return err
			}
			// Rebuild: GORM statement chaining must not retain the tenant predicate.
			r, err := reservedSlots("s.channel_id = ?", channelID)
			if err != nil {
				return err
			}
			if n+r+need > int64(channelLimit) {
				return ErrVideoChannelCapacity
			}
		}
		if err := tx.Model(&VideoSubmission{}).Where("id = ? AND state = ?", row.ID, "submitting").Update("channel_id", channelID).Error; err != nil {
			return err
		}
		row.ChannelID = channelID
		return nil
	})
}

// unfundedVideoSubmissions selects only claims that never acquired a funded
// task. A public-ID match protects an incomplete/legacy link as well.
func unfundedVideoSubmissions(db *gorm.DB) *gorm.DB {
	return db.Model(&VideoSubmission{}).
		Where("state = ? AND task_id = ? AND reserved_quota = ? AND accepted_quota = ?", "submitting", 0, 0, 0).
		Where("NOT EXISTS (SELECT 1 FROM tasks t WHERE t.task_id = video_submissions.public_task_id)")
}

// CloseStaleUnfundedVideoSubmissions retains a terminal receipt instead of
// deleting the claim: a paused old owner cannot resume funding after expiry.
// The admission gate is also taken by both single and batch funding.
func CloseStaleUnfundedVideoSubmissions(ctx context.Context, cutoff int64) (int64, error) {
	var closed int64
	body, err := common.Marshal(map[string]any{"error": map[string]string{
		"code":    "video_submission_not_started",
		"message": "The original submission did not start and was not charged. Start a new request with a new Idempotency-Key.",
	}})
	if err != nil {
		return 0, err
	}
	db := DB.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoAdmissionGate{ID: 1}).Error; err != nil {
		return 0, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&VideoAdmissionGate{}).Where("id = ?", 1).Update("touched", time.Now().UnixNano()).Error; err != nil {
			return err
		}
		var rows []VideoSubmission
		if err := unfundedVideoSubmissions(tx).Where("created_at < ? AND updated_at < ?", cutoff, cutoff).
			Order("created_at ASC, id ASC").Limit(100).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			r := unfundedVideoSubmissions(tx).Where("id = ? AND created_at < ? AND updated_at < ?", row.ID, cutoff, cutoff).
				Updates(map[string]any{"state": "rejected", "response_code": 503, "response_type": "application/json", "response_body": string(body), "updated_at": time.Now().Unix()})
			if r.Error != nil {
				return r.Error
			}
			closed += r.RowsAffected
		}
		return nil
	})
	return closed, err
}
