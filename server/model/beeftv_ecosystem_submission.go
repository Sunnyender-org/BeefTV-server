package model

// BeefTVEcosystemSubmission stores headless submissions of plugin packages
// (.beeftv-plugin ZIP) and canvas showcase bundles (infinite-canvas v4 ZIP)
// uploaded by external Agents (via btvpub_ publishing tokens) or web sessions.
// Payload JSON uses portable TEXT so SQLite/MySQL/PostgreSQL share the same schema.
type BeefTVEcosystemSubmission struct {
	ID             string `gorm:"type:varchar(40);primaryKey"`
	OwnerID        int    `gorm:"index;not null"`
	Author         string `gorm:"type:varchar(240)"`
	Kind           string `gorm:"type:varchar(24);uniqueIndex:idx_ecosystem_kind_slug;index:idx_ecosystem_public,priority:1;not null"` // "plugin" | "showcase"
	Slug           string `gorm:"type:varchar(80);uniqueIndex:idx_ecosystem_kind_slug;not null"`
	Title          string `gorm:"type:varchar(160);not null"`
	Summary        string `gorm:"type:text"`
	Category       string `gorm:"type:varchar(64);index"`
	MetadataJSON   string `gorm:"type:text"`
	Status         string `gorm:"type:varchar(24);index;index:idx_ecosystem_public,priority:2;not null"` // draft | submitted | approved | rejected | withdrawn
	ObjectKey      string `gorm:"type:varchar(200)"`
	ArchiveSHA256  string `gorm:"type:varchar(64)"`
	ArchiveBytes   int64
	ValidationJSON string `gorm:"type:text"`
	ReviewReason   string `gorm:"type:text"`
	ReviewerID     int
	CreatedAt      int64
	UpdatedAt      int64
	PublishedAt    int64 `gorm:"index;index:idx_ecosystem_public,priority:3"`
}

func (BeefTVEcosystemSubmission) TableName() string {
	return "beeftv_ecosystem_submissions"
}
