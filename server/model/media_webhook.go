package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MediaWebhookStatusStaging   = "staging"
	MediaWebhookStatusWaiting   = "waiting"
	MediaWebhookStatusDelivered = "delivered"
	MediaWebhookStatusFailed    = "failed"

	MediaWebhookDefaultMaxAttempts    = 5
	MediaWebhookLeaseSeconds          = 60
	MediaWebhookStagingTimeoutSeconds = 11 * 60
	MediaWebhookMaxLifetimeSeconds    = 24 * 3600
	MediaWebhookTerminalRetentionSec  = 30 * 24 * 3600
)

var mediaWebhookRetryBackoffSeconds = []int64{10, 30, 120, 600}

// MediaWebhookDelivery is a durable outbox for terminal /v1/media/tasks events.
// WebhookSecret is cleared immediately once the delivery reaches delivered or failed.
type MediaWebhookDelivery struct {
	ID             int64  `gorm:"primaryKey"`
	SubmissionKey  string `gorm:"type:varchar(64);not null;uniqueIndex"`
	EventID        string `gorm:"type:varchar(64);not null;uniqueIndex"`
	UserID         int    `gorm:"not null;index"`
	TokenID        int    `gorm:"not null"`
	Market         string `gorm:"type:varchar(16);not null"`
	TaskRef        string `gorm:"type:varchar(255);not null"`
	MediaType      string `gorm:"type:varchar(16);not null"`
	Lang           string `gorm:"type:varchar(16);default:''"`
	WebhookURL     string `gorm:"type:text;not null"`
	WebhookSecret  string `gorm:"type:text;not null"`
	Status         string `gorm:"type:varchar(20);not null;index:idx_media_webhook_due,priority:1"`
	NextAttemptAt  int64  `gorm:"not null;index:idx_media_webhook_due,priority:2"`
	LeaseID        string `gorm:"type:varchar(64);default:''"`
	LeaseUntil     int64  `gorm:"not null;default:0"`
	Attempts       int    `gorm:"not null;default:0"`
	MaxAttempts    int    `gorm:"not null;default:5"`
	LastHTTPStatus int    `gorm:"not null;default:0"`
	LastError      string `gorm:"type:varchar(120);default:''"`
	TerminalEvent  string `gorm:"type:varchar(40);default:''"`
	CreatedAt      int64  `gorm:"not null;index"`
	UpdatedAt      int64  `gorm:"not null"`
	DeliveredAt    int64  `gorm:"not null;default:0"`
}

func MediaWebhookSubmissionKey(market string, userID, tokenID int, mediaType, taskRef string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("webhook:%s:%d:%d:%s:%s", market, userID, tokenID, mediaType, taskRef)))
	return hex.EncodeToString(sum[:])
}

func StageMediaWebhookDelivery(ctx context.Context, row *MediaWebhookDelivery) error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	if row == nil || strings.TrimSpace(row.SubmissionKey) == "" || strings.TrimSpace(row.WebhookURL) == "" {
		return errors.New("invalid media webhook delivery")
	}
	now := time.Now().Unix()
	if row.EventID == "" {
		row.EventID = "evt_" + strings.ReplaceAll(common.GetUUID(), "-", "")
	}
	if row.MaxAttempts <= 0 {
		row.MaxAttempts = MediaWebhookDefaultMaxAttempts
	}
	row.Status = MediaWebhookStatusStaging
	row.NextAttemptAt = now + MediaWebhookStagingTimeoutSeconds
	row.CreatedAt = now
	row.UpdatedAt = now
	return DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error
}

func ActivateMediaWebhookDelivery(ctx context.Context, submissionKey string, now int64) error {
	if DB == nil || strings.TrimSpace(submissionKey) == "" {
		return nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	return DB.WithContext(ctx).Model(&MediaWebhookDelivery{}).
		Where("submission_key = ? AND status = ?", submissionKey, MediaWebhookStatusStaging).
		Updates(map[string]any{
			"status":          MediaWebhookStatusWaiting,
			"next_attempt_at": now,
			"updated_at":      now,
		}).Error
}

// ClaimDueMediaWebhookDelivery promotes abandoned staging rows and claims one
// due waiting row with a portable compare-and-swap lease.
func ClaimDueMediaWebhookDelivery(db *gorm.DB, now int64) (*MediaWebhookDelivery, error) {
	if db == nil {
		return nil, errors.New("database is not initialized")
	}
	staleCutoff := now - MediaWebhookStagingTimeoutSeconds
	if err := db.Model(&MediaWebhookDelivery{}).
		Where("status = ? AND created_at <= ?", MediaWebhookStatusStaging, staleCutoff).
		Updates(map[string]any{
			"status":          MediaWebhookStatusWaiting,
			"next_attempt_at": now,
			"updated_at":      now,
		}).Error; err != nil {
		return nil, err
	}

	var candidates []MediaWebhookDelivery
	if err := db.Where("status = ? AND next_attempt_at <= ? AND lease_until <= ?", MediaWebhookStatusWaiting, now, now).
		Order("next_attempt_at ASC, id ASC").
		Limit(8).
		Find(&candidates).Error; err != nil {
		return nil, err
	}
	for _, job := range candidates {
		lease := common.GetUUID()
		leaseUntil := now + MediaWebhookLeaseSeconds
		r := db.Model(&MediaWebhookDelivery{}).
			Where("id = ? AND status = ? AND lease_until <= ? AND next_attempt_at <= ?", job.ID, MediaWebhookStatusWaiting, now, now).
			Updates(map[string]any{
				"lease_id":    lease,
				"lease_until": leaseUntil,
				"updated_at":  now,
			})
		if r.Error != nil {
			return nil, r.Error
		}
		if r.RowsAffected == 1 {
			job.LeaseID = lease
			job.LeaseUntil = leaseUntil
			return &job, nil
		}
	}
	return nil, nil
}

func DeferMediaWebhookDelivery(db *gorm.DB, row *MediaWebhookDelivery, nextAttemptAt, now int64) error {
	if db == nil || row == nil {
		return errors.New("invalid webhook delivery")
	}
	return db.Model(&MediaWebhookDelivery{}).
		Where("id = ? AND lease_id = ? AND status = ?", row.ID, row.LeaseID, MediaWebhookStatusWaiting).
		Updates(map[string]any{
			"lease_id":        "",
			"lease_until":     0,
			"next_attempt_at": nextAttemptAt,
			"updated_at":      now,
		}).Error
}

func MarkMediaWebhookDelivered(db *gorm.DB, row *MediaWebhookDelivery, httpStatus int, event string, now int64) error {
	if db == nil || row == nil {
		return errors.New("invalid webhook delivery")
	}
	return db.Model(&MediaWebhookDelivery{}).
		Where("id = ? AND lease_id = ? AND status = ?", row.ID, row.LeaseID, MediaWebhookStatusWaiting).
		Updates(map[string]any{
			"status":           MediaWebhookStatusDelivered,
			"attempts":         row.Attempts + 1,
			"last_http_status": httpStatus,
			"last_error":       "",
			"terminal_event":   truncateWebhookField(event, 40),
			"webhook_url":      redactMediaWebhookURL(row.WebhookURL),
			"webhook_secret":   "",
			"lease_id":         "",
			"lease_until":      0,
			"delivered_at":     now,
			"updated_at":       now,
		}).Error
}

func RetryOrFailMediaWebhookDelivery(db *gorm.DB, row *MediaWebhookDelivery, httpStatus int, errCode, event string, permanent bool, now int64) error {
	if db == nil || row == nil {
		return errors.New("invalid webhook delivery")
	}
	maxAttempts := row.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = MediaWebhookDefaultMaxAttempts
	}
	nextAttempts := row.Attempts + 1
	updates := map[string]any{
		"attempts":         nextAttempts,
		"last_http_status": httpStatus,
		"last_error":       truncateWebhookField(errCode, 120),
		"terminal_event":   truncateWebhookField(event, 40),
		"lease_id":         "",
		"lease_until":      0,
		"updated_at":       now,
	}
	if permanent || nextAttempts >= maxAttempts {
		updates["status"] = MediaWebhookStatusFailed
		updates["webhook_url"] = redactMediaWebhookURL(row.WebhookURL)
		updates["webhook_secret"] = ""
	} else {
		idx := nextAttempts - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(mediaWebhookRetryBackoffSeconds) {
			idx = len(mediaWebhookRetryBackoffSeconds) - 1
		}
		updates["next_attempt_at"] = now + mediaWebhookRetryBackoffSeconds[idx]
	}
	return db.Model(&MediaWebhookDelivery{}).
		Where("id = ? AND lease_id = ? AND status = ?", row.ID, row.LeaseID, MediaWebhookStatusWaiting).
		Updates(updates).Error
}

// CleanupTerminalMediaWebhookDeliveries deletes up to limit terminal rows
// updated before cutoff using a cross-DB select-then-delete pattern.
func CleanupTerminalMediaWebhookDeliveries(db *gorm.DB, cutoff int64, limit int) (int64, error) {
	if db == nil || cutoff <= 0 {
		return 0, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var ids []int64
	if err := db.Model(&MediaWebhookDelivery{}).
		Where("status IN ? AND updated_at < ?", []string{MediaWebhookStatusDelivered, MediaWebhookStatusFailed}, cutoff).
		Order("id ASC").
		Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := db.Where("id IN ?", ids).Delete(&MediaWebhookDelivery{})
	return res.RowsAffected, res.Error
}

// redactMediaWebhookURL strips path/query/fragment credentials after terminal
// completion while keeping scheme + host for support diagnostics.
func redactMediaWebhookURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[redacted]"
	}
	return u.Scheme + "://" + u.Host + "/[redacted]"
}

func truncateWebhookField(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
