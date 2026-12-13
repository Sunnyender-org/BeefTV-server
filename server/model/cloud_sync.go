package model

const (
	CloudSyncBlobStatusPending  = "pending"
	CloudSyncBlobStatusReady    = "ready"
	CloudSyncBlobStatusDeleting = "deleting"
)

type CloudSyncBlob struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID      int    `gorm:"not null;uniqueIndex:idx_cloud_sync_blobs_user_sha,priority:1;index:idx_cloud_sync_blobs_user_status,priority:1" json:"user_id"`
	SHA256      string `gorm:"column:sha256;type:varchar(64);not null;uniqueIndex:idx_cloud_sync_blobs_user_sha,priority:2" json:"sha256"`
	ObjectKey   string `gorm:"type:varchar(255);not null" json:"object_key"`
	SizeBytes   int64  `gorm:"not null" json:"size_bytes"`
	MimeType    string `gorm:"type:varchar(120);not null;default:'application/octet-stream'" json:"mime_type"`
	Status      string `gorm:"type:varchar(16);not null;default:'pending';index:idx_cloud_sync_blobs_user_status,priority:2" json:"status"`
	CreatedAt   int64  `gorm:"bigint;not null" json:"created_at"`
	ConfirmedAt int64  `gorm:"bigint;not null;default:0" json:"confirmed_at"`
}

func (CloudSyncBlob) TableName() string {
	return "cloud_sync_blobs"
}

type CloudSyncCanvas struct {
	ID                   int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID               int    `gorm:"not null;uniqueIndex:idx_cloud_sync_canvases_user_canvas,priority:1;index:idx_cloud_sync_canvases_user_updated,priority:1" json:"user_id"`
	CanvasID             string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_canvases_user_canvas,priority:2" json:"canvas_id"`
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
	UpdatedAt            int64  `gorm:"bigint;not null;index:idx_cloud_sync_canvases_user_updated,priority:2" json:"updated_at"`
}

func (CloudSyncCanvas) TableName() string {
	return "cloud_sync_canvases"
}

type CloudSyncCanvasRevision struct {
	ID                   int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID               int    `gorm:"not null;uniqueIndex:idx_cloud_sync_revs_unique,priority:1" json:"user_id"`
	CanvasID             string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_revs_unique,priority:2" json:"canvas_id"`
	CloudRevision        int64  `gorm:"not null;uniqueIndex:idx_cloud_sync_revs_unique,priority:3" json:"cloud_revision"`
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
	CreatedAt            int64  `gorm:"bigint;not null" json:"created_at"`
}

func (CloudSyncCanvasRevision) TableName() string {
	return "cloud_sync_canvas_revisions"
}
