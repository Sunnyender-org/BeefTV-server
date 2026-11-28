package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm/clause"
)

// ImageSubmission owns only request identity and response replay, never billing.
// Retain the small identity tombstone after response expiry: an old key must
// never silently launch another paid generation, including after a crash.
type ImageSubmission struct {
	// Empty for historical contracts; new tasks cannot use legacy inline receipts.
	MediaProtocol  string `gorm:"type:varchar(32);not null;default:''"`
	TaskID         string `gorm:"type:varchar(191)"`
	OwnerNonce     string `gorm:"type:varchar(64);not null"`
	ID             string `gorm:"primaryKey;type:varchar(64)"`
	RequestHash    string `gorm:"type:varchar(64);not null"`
	RequestID      string `gorm:"type:varchar(191);index"`
	CreatedAt      int64  `gorm:"index"`
	ResponseCode   int
	ResponseType   string `gorm:"type:varchar(80)"`
	ResponseRatios string `gorm:"type:text"`
	StorageKey     string `gorm:"type:varchar(191)"`
}

var ErrImageIdempotencyConflict = errors.New("image idempotency key already used with a different request")

func ClaimImageSubmission(ctx context.Context, row *ImageSubmission) (bool, error) {
	nonce := common.GetUUID()
	row.OwnerNonce = nonce
	row.CreatedAt = time.Now().Unix()
	r := DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	if r.Error != nil {
		return false, r.Error
	}
	// MySQL CLIENT_FOUND_ROWS can report 1 for an ON CONFLICT no-op.
	// Read the stored owner, rather than interpreting affected rows as ownership.
	var previous ImageSubmission
	if err := DB.WithContext(ctx).First(&previous, "id = ?", row.ID).Error; err != nil {
		return false, err
	}
	if previous.RequestHash != row.RequestHash {
		return false, ErrImageIdempotencyConflict
	}
	*row = previous
	return previous.OwnerNonce == nonce, nil
}
