package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// One row per warning category, not per customer or task. Delivery acknowledgement
// survives restarts; the lease prevents two masters sending the same observation.
type VideoHealthNotice struct {
	Kind          string `gorm:"primaryKey;size:64"`
	ObservedAt    int64
	ActiveSince   int64
	Level         int
	NotifiedLevel int
	LastSentAt    int64
	RetryAt       int64
	LeaseID       string `gorm:"size:64"`
	LeaseUntil    int64
}

type VideoHealthNoticeClaim struct {
	Kind    string
	Level   int
	LeaseID string
}

// ImmediateLevel distinguishes a newly terminal failure from a slower volume
// escalation, without coupling the durable sender to individual warning kinds.
type VideoHealthNoticeObservation struct {
	Kind           string
	Level          int
	ObservedAt     int64
	Grace          time.Duration
	ImmediateLevel int
	// RepeatAfter re-sends an unchanged, already acknowledged level while the
	// condition persists. Zero means "acknowledge once".
	RepeatAfter time.Duration
}

// ObserveVideoHealthNotice only emits a first alert, a material escalation, or
// recovery of an acknowledged alert. Transient conditions clear without a notice.
func ObserveVideoHealthNotice(ctx context.Context, observation VideoHealthNoticeObservation, now int64) (*VideoHealthNoticeClaim, error) {
	kind, level, observedAt, grace := observation.Kind, observation.Level, observation.ObservedAt, observation.Grace
	if kind == "" || len(kind) > 64 || level < 0 || level > 4 || observation.ImmediateLevel < 0 || observation.ImmediateLevel > 4 {
		return nil, errors.New("invalid video health observation")
	}
	var claim *VideoHealthNoticeClaim
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&VideoHealthNotice{Kind: kind}).Error; err != nil {
			return err
		}
		// Acquire a write lock before the read, including SQLite where FOR UPDATE
		// is unavailable. No network operation holds this transaction open.
		if err := tx.Model(&VideoHealthNotice{}).Where("kind = ?", kind).UpdateColumn("kind", kind).Error; err != nil {
			return err
		}
		var row VideoHealthNotice
		if err := tx.First(&row, "kind = ?", kind).Error; err != nil {
			return err
		}
		if observedAt < row.ObservedAt {
			return nil
		}
		row.ObservedAt, row.Level = observedAt, level
		if level == 0 {
			row.ActiveSince = 0
		} else if row.ActiveSince == 0 {
			row.ActiveSince = observedAt
		}
		eligible := level == 0 && row.NotifiedLevel > 0
		if level > row.NotifiedLevel && observedAt-row.ActiveSince >= int64(grace/time.Second) {
			// Cluster growing incidents rather than paging on every failed task.
			crossedUrgentLevel := observation.ImmediateLevel > 0 && row.NotifiedLevel < observation.ImmediateLevel && level >= observation.ImmediateLevel
			eligible = row.NotifiedLevel == 0 || crossedUrgentLevel || now-row.LastSentAt >= 300
		}
		// An acknowledged incident must not silence a later one of the same
		// kind: while the condition persists, keep re-sending on the interval.
		// LastSentAt is only set by a delivered notice, so a failed send still
		// retries through RetryAt instead of being counted as a reminder.
		if !eligible && level >= 1 && observation.RepeatAfter > 0 && row.LastSentAt > 0 && now-row.LastSentAt >= int64(observation.RepeatAfter/time.Second) {
			eligible = true
		}
		if eligible && row.LeaseUntil <= now && row.RetryAt <= now {
			row.LeaseID, row.LeaseUntil = common.GetUUID(), now+60
			claim = &VideoHealthNoticeClaim{Kind: kind, Level: level, LeaseID: row.LeaseID}
		}
		return tx.Save(&row).Error
	})
	return claim, err
}

func FinishVideoHealthNotice(ctx context.Context, claim VideoHealthNoticeClaim, now int64, delivered bool) error {
	values := map[string]any{"lease_id": "", "lease_until": 0, "retry_at": now + 300}
	if delivered {
		values["notified_level"], values["last_sent_at"], values["retry_at"] = claim.Level, now, 0
	}
	return DB.WithContext(ctx).Model(&VideoHealthNotice{}).
		Where("kind = ? AND lease_id = ?", claim.Kind, claim.LeaseID).Updates(values).Error
}
