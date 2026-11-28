package model

// COSObjectLease fences expiring private objects against new read capabilities.
// Deleting receipts survive failed cloud deletes; no source data or URL is stored.
type COSObjectLease struct {
	ObjectKey string `gorm:"primaryKey;type:varchar(160)"`
	ExpiresAt int64  `gorm:"index"`
	State     string `gorm:"type:varchar(16);index"`
}
