package model

import (
	"gorm.io/gorm"
)

const (
	BeefTVMediaScopePersonal = "personal"
	BeefTVMediaScopeTeam     = "team"

	BeefTVMediaOpCompose           = "compose"
	BeefTVMediaOpCrop              = "crop"
	BeefTVMediaOpTrimBatch         = "trim_batch"
	BeefTVMediaOpMerge             = "merge"
	BeefTVMediaOpLabel             = "label"
	BeefTVMediaOpSeparateAudio     = "separate_audio"
	BeefTVMediaOpTranscodePlayback = "transcode_playback"
	BeefTVMediaOpTranscribe        = "transcribe"

	BeefTVMediaQualityStandard = "standard"
	BeefTVMediaQualityTopSpeed = "top_speed"

	BeefTVMediaStatusQueued     = "queued"
	BeefTVMediaStatusProcessing = "processing"
	BeefTVMediaStatusSucceeded  = "succeeded"
	BeefTVMediaStatusFailed     = "failed"
)

// BeefTVMediaJob tracks async Tencent Cloud MPS media processing & ASR jobs
// reading/writing directly from/to the caller's cloud-sync COS space.
type BeefTVMediaJob struct {
	ID                  int64   `json:"-" gorm:"primaryKey;autoIncrement"`
	PublicID            string  `json:"job_id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID              int     `json:"user_id" gorm:"not null;index:idx_btv_media_job_user_created,priority:1"`
	TeamID              int     `json:"team_id" gorm:"not null;default:0;index:idx_btv_media_job_scope_created,priority:1"`
	ScopeType           string  `json:"scope_type" gorm:"type:varchar(16);not null;uniqueIndex:ux_btv_media_job_req,priority:1;index:idx_btv_media_job_scope_created,priority:2"`
	ScopeID             int     `json:"scope_id" gorm:"not null;uniqueIndex:ux_btv_media_job_req,priority:2;index:idx_btv_media_job_scope_created,priority:3"`
	RequestID           *string `json:"request_id,omitempty" gorm:"type:varchar(96);uniqueIndex:ux_btv_media_job_req,priority:3"`
	Operation           string  `json:"operation" gorm:"type:varchar(32);not null"`
	Quality             string  `json:"quality" gorm:"type:varchar(16);not null;default:'standard'"`
	Status              string  `json:"status" gorm:"type:varchar(16);not null;default:'queued';index"`
	MPSTaskID           string  `json:"-" gorm:"column:mps_task_id;type:varchar(128);not null;default:'';index"`
	ChannelID           int     `json:"-" gorm:"not null;default:0"`
	BillingMonth        string  `json:"billing_month" gorm:"type:varchar(7);not null;default:''"`
	InputSummaryJSON    string  `json:"-" gorm:"type:text;not null;default:'{}'"`
	OutputBlobsJSON     string  `json:"-" gorm:"type:text;not null;default:'[]'"`
	TranscriptJSON      string  `json:"-" gorm:"type:text;not null;default:'null'"`
	EstimatedMinutes    float64 `json:"estimated_minutes" gorm:"not null;default:0"`
	ActualMinutes       float64 `json:"actual_minutes" gorm:"not null;default:0"`
	IncludedMinutesUsed float64 `json:"included_minutes_used" gorm:"not null;default:0"`
	PreholdQuota        int64   `json:"prehold_quota" gorm:"not null;default:0"`
	SettledQuota        int64   `json:"settled_quota" gorm:"not null;default:0"`
	BillingSettled      bool    `json:"billing_settled" gorm:"not null;default:false"`
	ErrorCode           string  `json:"error_code,omitempty" gorm:"type:varchar(64);not null;default:''"`
	ErrorMessage        string  `json:"error_message,omitempty" gorm:"type:varchar(512);not null;default:''"`
	CreatedAt           int64   `json:"created_at" gorm:"bigint;not null;default:0;index:idx_btv_media_job_user_created,priority:2;index:idx_btv_media_job_scope_created,priority:4"`
	UpdatedAt           int64   `json:"updated_at" gorm:"bigint;not null;default:0"`
	CompletedAt         int64   `json:"completed_at,omitempty" gorm:"bigint;not null;default:0"`
}

func (BeefTVMediaJob) TableName() string {
	return "beeftv_media_jobs"
}

// BeefTVMediaMonthlyUsage tracks monthly included and overage media processing
// minutes per personal user or Studio team (natural CST month YYYY-MM).
type BeefTVMediaMonthlyUsage struct {
	ID                  int64   `json:"-" gorm:"primaryKey;autoIncrement"`
	ScopeType           string  `json:"scope_type" gorm:"type:varchar(16);not null;uniqueIndex:ux_btv_media_usage_scope_month,priority:1"`
	ScopeID             int     `json:"scope_id" gorm:"not null;uniqueIndex:ux_btv_media_usage_scope_month,priority:2"`
	UsageMonth          string  `json:"usage_month" gorm:"type:varchar(7);not null;uniqueIndex:ux_btv_media_usage_scope_month,priority:3"`
	IncludedMinutesUsed float64 `json:"included_minutes_used" gorm:"not null;default:0"`
	OverageMinutesUsed  float64 `json:"overage_minutes_used" gorm:"not null;default:0"`
	UpdatedAt           int64   `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVMediaMonthlyUsage) TableName() string {
	return "beeftv_media_monthly_usage"
}

// GenerateBeefTVMediaJobPublicID generates a prefixed opaque public job ID.
func GenerateBeefTVMediaJobPublicID() (string, error) {
	return generateBeefTVPublicID("mjob_", 12)
}

// BeefTVMediaForUpdateTx applies SELECT ... FOR UPDATE on MySQL/PostgreSQL transactions.
func BeefTVMediaForUpdateTx(tx *gorm.DB) *gorm.DB {
	return forUpdateTx(tx)
}
