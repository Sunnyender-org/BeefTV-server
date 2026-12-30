package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CloudSyncBlobStatusPending  = "pending"
	CloudSyncBlobStatusReady    = "ready"
	CloudSyncBlobStatusDeleting = "deleting"

	CloudSyncScopeTypeUser = "user"
	CloudSyncScopeTypeTeam = "team"

	CloudSyncStorageBackendCOS       = "cos"
	CloudSyncStorageBackendCOSGlobal = "cos_global"
	CloudSyncStorageBackendR2        = "r2"

	CloudSyncMaxCustomStorageBytes = int64(100) << 40 // 100 TiB safety ceiling
)

type CloudSyncBlob struct {
	ID             int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	TeamID         int    `gorm:"not null;default:0;uniqueIndex:idx_cloud_sync_blobs_space_sha,priority:1;index:idx_cloud_sync_blobs_space_status,priority:1;index:idx_cloud_sync_blobs_team_uploader,priority:1" json:"team_id"`
	UserID         int    `gorm:"not null;uniqueIndex:idx_cloud_sync_blobs_space_sha,priority:2;index:idx_cloud_sync_blobs_space_status,priority:2" json:"user_id"`
	UploaderUserID int    `gorm:"not null;default:0;index:idx_cloud_sync_blobs_team_uploader,priority:2" json:"uploader_user_id"`
	SHA256         string `gorm:"column:sha256;type:varchar(64);not null;uniqueIndex:idx_cloud_sync_blobs_space_sha,priority:3" json:"sha256"`
	ObjectKey      string `gorm:"type:varchar(255);not null" json:"object_key"`
	SizeBytes      int64  `gorm:"not null" json:"size_bytes"`
	MimeType       string `gorm:"type:varchar(120);not null;default:'application/octet-stream'" json:"mime_type"`
	Status         string `gorm:"type:varchar(16);not null;default:'pending';index:idx_cloud_sync_blobs_space_status,priority:3" json:"status"`
	StorageBackend string `gorm:"type:varchar(16);not null;default:''" json:"storage_backend,omitempty"`
	CreatedAt      int64  `gorm:"bigint;not null" json:"created_at"`
	ConfirmedAt    int64  `gorm:"bigint;not null;default:0" json:"confirmed_at"`
}

func (CloudSyncBlob) TableName() string {
	return "cloud_sync_blobs"
}

type CloudSyncCanvas struct {
	ID                   int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	TeamID               int    `gorm:"not null;default:0;uniqueIndex:idx_cloud_sync_canvases_space_canvas,priority:1;index:idx_cloud_sync_canvases_space_updated,priority:1" json:"team_id"`
	UserID               int    `gorm:"not null;uniqueIndex:idx_cloud_sync_canvases_space_canvas,priority:2;index:idx_cloud_sync_canvases_space_updated,priority:2" json:"user_id"`
	CanvasID             string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_canvases_space_canvas,priority:3" json:"canvas_id"`
	Title                string `gorm:"type:varchar(240);not null;default:''" json:"title"`
	FolderID             string `gorm:"type:varchar(80);not null;default:''" json:"folder_id"`
	FolderName           string `gorm:"type:varchar(240);not null;default:''" json:"folder_name"`
	CloudRevision        int64  `gorm:"not null;default:1" json:"cloud_revision"`
	ContentHash          string `gorm:"type:varchar(64);not null;default:''" json:"content_hash"`
	PayloadJSON          string `gorm:"not null" json:"payload_json"`
	DrawingsJSON         string `gorm:"not null;default:'[]'" json:"drawings_json"`
	ResourceManifestJSON string `gorm:"not null;default:'[]'" json:"resource_manifest_json"`
	ResourceCount        int    `gorm:"not null;default:0" json:"resource_count"`
	LastEditorUserID     int    `gorm:"not null;default:0" json:"last_editor_user_id"`
	LastEditorName       string `gorm:"type:varchar(120);not null;default:''" json:"last_editor_name"`
	LastDeviceName       string `gorm:"type:varchar(120);not null;default:''" json:"last_device_name"`
	Deleted              bool   `gorm:"not null;default:false" json:"deleted"`
	CreatedAt            int64  `gorm:"bigint;not null" json:"created_at"`
	UpdatedAt            int64  `gorm:"bigint;not null;index:idx_cloud_sync_canvases_space_updated,priority:3" json:"updated_at"`
}

func (CloudSyncCanvas) TableName() string {
	return "cloud_sync_canvases"
}

type CloudSyncCanvasRevision struct {
	ID                   int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	TeamID               int    `gorm:"not null;default:0;uniqueIndex:idx_cloud_sync_revs_space_unique,priority:1;index:idx_cloud_sync_revs_created_space,priority:2" json:"team_id"`
	UserID               int    `gorm:"not null;uniqueIndex:idx_cloud_sync_revs_space_unique,priority:2;index:idx_cloud_sync_revs_created_space,priority:3" json:"user_id"`
	CanvasID             string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_revs_space_unique,priority:3" json:"canvas_id"`
	CloudRevision        int64  `gorm:"not null;uniqueIndex:idx_cloud_sync_revs_space_unique,priority:4" json:"cloud_revision"`
	Title                string `gorm:"type:varchar(240);not null;default:''" json:"title"`
	Summary              string `gorm:"type:varchar(240);not null;default:''" json:"summary"`
	ContentHash          string `gorm:"type:varchar(64);not null;default:''" json:"content_hash"`
	PayloadJSON          string `gorm:"not null" json:"payload_json"`
	DrawingsJSON         string `gorm:"not null;default:'[]'" json:"drawings_json"`
	ResourceManifestJSON string `gorm:"not null;default:'[]'" json:"resource_manifest_json"`
	ResourceCount        int    `gorm:"not null;default:0" json:"resource_count"`
	ActorUserID          int    `gorm:"not null;default:0" json:"actor_user_id"`
	ActorName            string `gorm:"type:varchar(120);not null;default:''" json:"actor_name"`
	DeviceName           string `gorm:"type:varchar(120);not null;default:''" json:"device_name"`
	CreatedAt            int64  `gorm:"bigint;not null;index:idx_cloud_sync_revs_created_space,priority:1" json:"created_at"`
}

func (CloudSyncCanvasRevision) TableName() string {
	return "cloud_sync_canvas_revisions"
}

// CloudSyncDownloadUsage tracks monthly presigned blob download traffic per
// personal user or Studio team (natural CST month YYYY-MM).
type CloudSyncDownloadUsage struct {
	ID              int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	ScopeType       string `gorm:"type:varchar(16);not null;uniqueIndex:idx_cloud_sync_dl_scope_month,priority:1" json:"scope_type"`
	ScopeID         int    `gorm:"not null;uniqueIndex:idx_cloud_sync_dl_scope_month,priority:2" json:"scope_id"`
	UsageMonth      string `gorm:"type:varchar(7);not null;uniqueIndex:idx_cloud_sync_dl_scope_month,priority:3" json:"usage_month"`
	DownloadedBytes int64  `gorm:"not null;default:0" json:"downloaded_bytes"`
	DownloadCount   int64  `gorm:"not null;default:0" json:"download_count"`
	UpdatedAt       int64  `gorm:"bigint;not null;default:0" json:"updated_at"`
}

func (CloudSyncDownloadUsage) TableName() string {
	return "cloud_sync_download_usages"
}

// CloudSyncUserOverride lets Root admins grant a custom personal cloud sync
// storage quota override for a specific user (0 = follow membership plan).
type CloudSyncUserOverride struct {
	UserID                  int    `gorm:"primaryKey;autoIncrement:false" json:"user_id"`
	CustomStorageLimitBytes int64  `gorm:"not null;default:0" json:"custom_storage_limit_bytes"`
	Note                    string `gorm:"type:varchar(255);not null;default:''" json:"note"`
	UpdatedAt               int64  `gorm:"bigint;not null;default:0" json:"updated_at"`
}

func (CloudSyncUserOverride) TableName() string {
	return "cloud_sync_user_overrides"
}

// CloudSyncUserPreferences stores personal, account-level client UX
// preferences and assistant personalization (AGENTS.md + prompt templates).
// Strictly personal per user_id (never team-shared); the client allowlist
// governs which UX fields are synced while the server enforces per-user
// isolation, valid JSON object structure, and size bounds.
type CloudSyncUserPreferences struct {
	UserID          int    `gorm:"primaryKey;autoIncrement:false" json:"user_id"`
	Revision        int64  `gorm:"not null;default:1" json:"revision"`
	ContentHash     string `gorm:"type:varchar(64);not null;default:''" json:"content_hash"`
	PreferencesJSON string `gorm:"not null" json:"preferences_json"`
	LastDeviceName  string `gorm:"type:varchar(120);not null;default:''" json:"last_device_name"`
	UpdatedAt       int64  `gorm:"bigint;not null;default:0" json:"updated_at"`
}

func (CloudSyncUserPreferences) TableName() string {
	return "cloud_sync_user_preferences"
}

// CloudSyncCanvasSession stores lightweight, portable built-in assistant
// sessions attached to a synced canvas. Scoped strictly by (team_id, user_id,
// canvas_id, session_id) where user_id is ALWAYS the caller's user ID so each
// creator's assistant conversations stay private even on shared team canvases.
type CloudSyncCanvasSession struct {
	ID             int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	TeamID         int    `gorm:"not null;default:0;uniqueIndex:idx_cloud_sync_sessions_owner_unique,priority:1;index:idx_cloud_sync_sessions_lookup,priority:1;index:idx_cloud_sync_sessions_team_canvas,priority:1" json:"team_id"`
	UserID         int    `gorm:"not null;uniqueIndex:idx_cloud_sync_sessions_owner_unique,priority:2;index:idx_cloud_sync_sessions_lookup,priority:2" json:"user_id"`
	CanvasID       string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_sessions_owner_unique,priority:3;index:idx_cloud_sync_sessions_lookup,priority:3;index:idx_cloud_sync_sessions_team_canvas,priority:2" json:"canvas_id"`
	SessionID      string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_sessions_owner_unique,priority:4" json:"session_id"`
	IsCurrent      bool   `gorm:"not null;default:false" json:"is_current"`
	Title          string `gorm:"type:varchar(240);not null;default:''" json:"title"`
	TurnCount      int    `gorm:"not null;default:0" json:"turn_count"`
	Revision       int64  `gorm:"not null;default:1" json:"revision"`
	ContentHash    string `gorm:"type:varchar(64);not null;default:''" json:"content_hash"`
	PayloadJSON    string `gorm:"not null" json:"payload_json"`
	LastDeviceName string `gorm:"type:varchar(120);not null;default:''" json:"last_device_name"`
	CreatedAt      int64  `gorm:"bigint;not null;default:0" json:"created_at"`
	UpdatedAt      int64  `gorm:"bigint;not null;default:0;index:idx_cloud_sync_sessions_lookup,priority:4" json:"updated_at"`
}

func (CloudSyncCanvasSession) TableName() string {
	return "cloud_sync_canvas_sessions"
}

func ValidateCloudSyncStorageLimitBytes(bytes int64) error {
	if bytes < 0 || bytes > CloudSyncMaxCustomStorageBytes {
		return fmt.Errorf("%w: 存储上限须在 0 到 100 TB 之间", ErrBeefTVInvalidInput)
	}
	return nil
}

func GetCloudSyncUserOverrideWithDB(tx *gorm.DB, userID int) (*CloudSyncUserOverride, error) {
	if tx == nil || userID <= 0 {
		return nil, nil
	}
	var row CloudSyncUserOverride
	err := tx.Where("user_id = ?", userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func UpsertCloudSyncUserOverride(userID int, customStorageLimitBytes int64, note string) (*CloudSyncUserOverride, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("%w: 无效的用户 ID", ErrBeefTVInvalidInput)
	}
	if err := ValidateCloudSyncStorageLimitBytes(customStorageLimitBytes); err != nil {
		return nil, err
	}
	note = truncateBeefTVRunes(strings.TrimSpace(note), 240)
	nowUnix := time.Now().Unix()
	var saved CloudSyncUserOverride
	err := DB.Transaction(func(tx *gorm.DB) error {
		var u User
		if err := tx.Select("id").First(&u, userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: 目标用户不存在", ErrBeefTVInvalidInput)
			}
			return err
		}
		row := CloudSyncUserOverride{
			UserID:                  userID,
			CustomStorageLimitBytes: customStorageLimitBytes,
			Note:                    note,
			UpdatedAt:               nowUnix,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"custom_storage_limit_bytes", "note", "updated_at"}),
		}).Create(&row).Error; err != nil {
			return err
		}
		saved = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// EnsureCloudSyncSpaceIndexes drops legacy (user_id, ...) unique indexes that
// predate team_id separation and ensures the new composite space indexes exist.
func EnsureCloudSyncSpaceIndexes() error {
	return EnsureCloudSyncSpaceIndexesWithDB(DB)
}

func EnsureCloudSyncSpaceIndexesWithDB(tx *gorm.DB) error {
	if tx == nil {
		return nil
	}
	migrator := tx.Migrator()
	newIndexes := []struct {
		model any
		name  string
	}{
		{&CloudSyncBlob{}, "idx_cloud_sync_blobs_space_sha"},
		{&CloudSyncBlob{}, "idx_cloud_sync_blobs_space_status"},
		{&CloudSyncBlob{}, "idx_cloud_sync_blobs_team_uploader"},
		{&CloudSyncCanvas{}, "idx_cloud_sync_canvases_space_canvas"},
		{&CloudSyncCanvas{}, "idx_cloud_sync_canvases_space_updated"},
		{&CloudSyncCanvasRevision{}, "idx_cloud_sync_revs_space_unique"},
		{&CloudSyncDownloadUsage{}, "idx_cloud_sync_dl_scope_month"},
		{&CloudSyncCanvasSession{}, "idx_cloud_sync_sessions_owner_unique"},
		{&CloudSyncCanvasSession{}, "idx_cloud_sync_sessions_lookup"},
		{&CloudSyncCanvasSession{}, "idx_cloud_sync_sessions_team_canvas"},
	}
	for _, idx := range newIndexes {
		if migrator.HasTable(idx.model) && !migrator.HasIndex(idx.model, idx.name) {
			if err := migrator.CreateIndex(idx.model, idx.name); err != nil {
				return err
			}
		}
	}
	legacyIndexes := []struct {
		model any
		name  string
	}{
		{&CloudSyncBlob{}, "idx_cloud_sync_blobs_user_sha"},
		{&CloudSyncBlob{}, "idx_cloud_sync_blobs_user_status"},
		{&CloudSyncCanvas{}, "idx_cloud_sync_canvases_user_canvas"},
		{&CloudSyncCanvas{}, "idx_cloud_sync_canvases_user_updated"},
		{&CloudSyncCanvasRevision{}, "idx_cloud_sync_revs_unique"},
	}
	for _, idx := range legacyIndexes {
		if migrator.HasTable(idx.model) && migrator.HasIndex(idx.model, idx.name) {
			if err := migrator.DropIndex(idx.model, idx.name); err != nil {
				return err
			}
		}
	}
	return nil
}
