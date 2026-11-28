package model

const (
	PresentationJobDispatchPending   = "pending"
	PresentationJobDispatchStarted   = "started"
	PresentationJobDispatchCancelled = "cancelled"
)

// PresentationJobIdempotency is the durable submit/dispatch record for the
// authenticated V3 presentation endpoint. The owner-scoped unique index is
// intentionally additive so existing headerless presentation clients keep
// using the legacy task schema unchanged.
type PresentationJobIdempotency struct {
	ID                 int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	CreatedAt          int64  `json:"created_at" gorm:"index"`
	UpdatedAt          int64  `json:"updated_at"`
	UserId             int    `json:"user_id" gorm:"not null;uniqueIndex:ux_presentation_user_idem,priority:1;index"`
	IdempotencyKeyHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_presentation_user_idem,priority:2"`
	RequestHash        string `json:"-" gorm:"type:char(64);not null"`
	TaskID             string `json:"task_id" gorm:"type:varchar(191);not null;uniqueIndex"`
	ArtifactPublicID   string `json:"artifact_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	DispatchState      string `json:"dispatch_state" gorm:"type:varchar(20);not null;index"`
	DispatchedAt       int64  `json:"dispatched_at"`
}
