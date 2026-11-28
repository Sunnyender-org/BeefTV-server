package model

// COSImageReference is a cleanup receipt, never a copy of user data or a signed URL.
// Record it before upload so crashes and uncertain PUT responses remain collectible.
type COSImageReference struct {
	ObjectKey string `gorm:"primaryKey;type:varchar(160)"`
	ExpiresAt int64  `gorm:"index"`
}
