package model

// SkillHub state is separate from inference tokens, wallet balances and desktop login.
// Payload JSON uses portable TEXT so SQLite/MySQL/PostgreSQL share the same schema.
type SkillHubAuthorization struct {
	ID             string `gorm:"type:varchar(40);primaryKey"`
	DeviceHash     string `gorm:"type:char(64);uniqueIndex"`
	UserCode       string `gorm:"type:varchar(20);uniqueIndex"`
	ClientName     string `gorm:"type:varchar(80)"`
	UserID         int    `gorm:"index"`
	Status         string `gorm:"type:varchar(20);index"`
	ExpiresAt      int64  `gorm:"index"`
	ApprovedAt     int64
	LastPolledAt   int64
	TokenHash      string `gorm:"type:char(64);index"`
	TokenExpiresAt int64
	Revoked        bool
}

type SkillHubSubmission struct {
	Author        string `gorm:"type:varchar(240)"`
	ID            string `gorm:"type:varchar(40);primaryKey"`
	OwnerID       int    `gorm:"index"`
	SkillID       string `gorm:"type:varchar(80);index"`
	Revision      int
	Status        string `gorm:"type:varchar(24);index"`
	MetadataJSON  string `gorm:"type:text"`
	ManifestJSON  string `gorm:"type:text"`
	WarningsJSON  string `gorm:"type:text"`
	ObjectKey     string `gorm:"type:varchar(160)"`
	ContentHash   string `gorm:"type:char(64)"`
	ArchiveSHA256 string `gorm:"type:char(64)"`
	ArchiveBytes  int64
	PreviewDigest string `gorm:"type:char(64)"`
	ReleaseID     string `gorm:"type:varchar(40)"`
	ReviewReason  string `gorm:"type:text"`
	CreatedAt     int64
	UpdatedAt     int64
}

type SkillHubRelease struct {
	SearchText   string `gorm:"type:text"`
	Sequence     uint   `gorm:"primaryKey;autoIncrement"`
	ID           string `gorm:"type:varchar(40);uniqueIndex"`
	SkillID      string `gorm:"type:varchar(80);uniqueIndex:idx_skillhub_version;index"`
	VersionLabel string `gorm:"type:varchar(40);uniqueIndex:idx_skillhub_version"`
	Name         string `gorm:"type:varchar(240)"`
	Description  string `gorm:"type:text"`
	Author       string `gorm:"type:varchar(240)"`
	OwnerID      int    `gorm:"index"`
	SubmissionID string `gorm:"type:varchar(40);uniqueIndex"`
	PayloadJSON  string `gorm:"type:text"`
	ObjectKey    string `gorm:"type:varchar(160)"`
	PublishedAt  int64  `gorm:"index"`
	Unlisted     bool   `gorm:"index"`
}

type SkillHubIdempotency struct {
	ID           string `gorm:"type:char(64);primaryKey"`
	OwnerID      int    `gorm:"index"`
	RequestHash  string `gorm:"type:char(64)"`
	ResponseJSON string `gorm:"type:text"`
	CreatedAt    int64
}

type SkillHubReview struct {
	ID            string `gorm:"type:varchar(40);primaryKey"`
	SubmissionID  string `gorm:"type:varchar(40);index"`
	ReleaseID     string `gorm:"type:varchar(40);index"`
	PreviewDigest string `gorm:"type:char(64)"`
	ContentHash   string `gorm:"type:char(64)"`
	ArchiveSHA256 string `gorm:"type:char(64)"`
	ReviewerID    int
	OwnerID       int    `gorm:"index"`
	EvidenceJSON  string `gorm:"type:text"`
	ReadAt        int64
	Revision      int
	Decision      string `gorm:"type:varchar(20)"`
	Reason        string `gorm:"type:text"`
	CreatedAt     int64
}
