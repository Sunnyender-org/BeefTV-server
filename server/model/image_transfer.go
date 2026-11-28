package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// ImageTransfer is a private storage outbox. It never owns generation or billing.
// Keep expired identities, but erase the supplier capability URL at expiry.
type ImageTransfer struct {
	ID          string `gorm:"primaryKey;type:varchar(64)" json:"-"`
	TaskID      int64  `gorm:"index;not null;default:0" json:"-"`
	RequestID   string `gorm:"type:varchar(191);index" json:"-"`
	SourceSHA   string `gorm:"type:varchar(64)" json:"-"`
	SourceURL   string `gorm:"type:text" json:"-"`
	ObjectKey   string `gorm:"type:varchar(191)" json:"-"`
	CreatedAt   int64  `json:"-"`
	ExpiresAt   int64  `gorm:"index" json:"-"`
	State       string `gorm:"type:varchar(20);index:idx_image_transfer_due" json:"-"`
	NextAttempt int64  `gorm:"index:idx_image_transfer_due" json:"-"`
	LeaseID     string `gorm:"type:varchar(64)" json:"-"`
	LeaseUntil  int64  `json:"-"`
	Attempts    int    `json:"-"`
	Bytes       int64  `json:"-"`
	ContentType string `gorm:"type:varchar(80)" json:"-"`
	SHA256      string `gorm:"type:varchar(64)" json:"-"`
	LastError   string `gorm:"type:varchar(80)" json:"-"`
}

const ImageTransferLease = 45 * time.Second

var ErrImageTransferUnavailable = errors.New("image transfer identity or lease unavailable")

func EnsureImageTransfer(db *gorm.DB, row *ImageTransfer) error {
	db = db.Session(&gorm.Session{Logger: logger.Discard})
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
		return err
	}
	var stored ImageTransfer
	if err := db.First(&stored, "id = ?", row.ID).Error; err != nil {
		return err
	}
	// A repeated URL in another request is a distinct object. Never refresh an
	// existing identity's deadline or trust a conflicting outbox row.
	if stored.TaskID != row.TaskID || stored.RequestID != row.RequestID || stored.SourceSHA != row.SourceSHA || stored.ObjectKey != row.ObjectKey || stored.CreatedAt != row.CreatedAt || stored.ExpiresAt != row.ExpiresAt || (stored.State != "expired" && stored.SourceURL != row.SourceURL) {
		return ErrImageTransferUnavailable
	}
	*row = stored
	return nil
}

func imageTransferIdentity(db *gorm.DB, row *ImageTransfer) *gorm.DB {
	// Supplier capability URLs occur in guarded writes. Never let a database
	// error interpolate those values into the generic SQL logger.
	return db.Session(&gorm.Session{Logger: logger.Discard}).Model(&ImageTransfer{}).Where("id = ? AND task_id = ? AND request_id = ? AND source_sha = ? AND object_key = ? AND created_at = ? AND expires_at = ?", row.ID, row.TaskID, row.RequestID, row.SourceSHA, row.ObjectKey, row.CreatedAt, row.ExpiresAt)
}

func ClaimImageTransfer(db *gorm.DB, now int64, id string) (*ImageTransfer, error) {
	query := db.Where("state = ? AND next_attempt <= ? AND lease_until <= ? AND expires_at > ?", "pending", now, now, now)
	if id != "" {
		query = query.Where("id = ?", id)
	}
	var candidates []ImageTransfer
	if err := query.Order("next_attempt,id").Limit(8).Find(&candidates).Error; err != nil {
		return nil, err
	}
	for _, row := range candidates {
		nonce := common.GetUUID()
		until := now + int64(ImageTransferLease/time.Second)
		if until > row.ExpiresAt {
			until = row.ExpiresAt
		}
		result := imageTransferIdentity(db, &row).Where("state = ? AND next_attempt <= ? AND lease_until <= ? AND expires_at > ?", "pending", now, now, now).Updates(map[string]any{"lease_id": nonce, "lease_until": until, "attempts": gorm.Expr("attempts + 1")})
		if result.Error != nil {
			return nil, result.Error
		}
		// Checking the nonce also supports MySQL CLIENT_FOUND_ROWS semantics.
		var owned ImageTransfer
		if err := db.First(&owned, "id = ? AND lease_id = ?", row.ID, nonce).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		return &owned, nil
	}
	return nil, nil
}

func ownedImageTransfer(db *gorm.DB, row *ImageTransfer, now int64) *gorm.DB {
	return imageTransferIdentity(db, row).Where("state = ? AND lease_id = ? AND lease_until > ? AND expires_at > ? AND source_url = ?", "pending", row.LeaseID, now, now, row.SourceURL)
}

func RenewImageTransfer(db *gorm.DB, row *ImageTransfer, now int64) error {
	until := now + int64(ImageTransferLease/time.Second)
	if until > row.ExpiresAt {
		until = row.ExpiresAt
	}
	result := ownedImageTransfer(db, row, now).Update("lease_until", until)
	if result.Error != nil {
		return result.Error
	}
	// An update within the same second may affect zero rows on MySQL.
	var count int64
	if err := ownedImageTransfer(db, row, now).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrImageTransferUnavailable
	}
	return nil
}

func CompleteImageTransfer(db *gorm.DB, row *ImageTransfer, now, bytes int64, mime, digest string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if row.TaskID > 0 {
			var task Task
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, row.TaskID).Error; err != nil {
				return err
			}
			if !falUpscaleImageTransferMatches(&task, row) || task.ResultHidden() || task.Status != TaskStatusSuccess {
				return ErrImageTransferUnavailable
			}
		}
		result := ownedImageTransfer(tx, row, now).Updates(map[string]any{"state": "ready", "bytes": bytes, "content_type": mime, "sha256": digest, "lease_id": "", "lease_until": 0, "last_error": ""})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrImageTransferUnavailable
		}
		return nil
	})
}

func RetryImageTransfer(db *gorm.DB, row *ImageTransfer, now int64, code string) error {
	wait := int64(10 << min(row.Attempts, 5))
	result := ownedImageTransfer(db, row, now).Updates(map[string]any{"next_attempt": now + wait, "lease_id": "", "lease_until": 0, "last_error": code})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrImageTransferUnavailable
	}
	return nil
}

func ExpireImageTransfers(db *gorm.DB, now int64) error {
	return db.Model(&ImageTransfer{}).Where("expires_at <= ? AND state <> ?", now, "expired").Updates(map[string]any{"state": "expired", "source_url": "", "lease_id": "", "lease_until": 0}).Error
}
