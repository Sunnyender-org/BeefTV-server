package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"gorm.io/gorm"
)

const (
	ArtifactTypeImage    = "image"
	ArtifactTypeVideo    = "video"
	ArtifactTypeAudio    = "audio"
	ArtifactTypePPTX     = "pptx"
	ArtifactTypeDocument = "document"
	ArtifactTypeHTML     = "html"
	ArtifactTypeText     = "text"
	// ArtifactTypeExternal marks ledger-only artifacts whose bytes live in an
	// external object store (e.g. WorkBuddy's R2 bucket); BeefAPI never serves
	// or deletes those bytes.
	ArtifactTypeExternal = "external"

	ArtifactStatusUploading = "uploading"
	ArtifactStatusReady     = "ready"
	ArtifactStatusFailed    = "failed"
	ArtifactStatusDeleted   = "deleted"

	// ArtifactStorageLaneTransientImage holds results of synchronous API image
	// requests that the operator asked to keep for auditing. It is exempt from
	// the workspace cap and expires on its own retention clock. Every other
	// lane — including the empty lane of rows written before this column
	// existed — is workspace storage and counts against the 100 MB cap.
	ArtifactStorageLaneTransientImage = "transient_image"

	// artifactQuotaLaneCondition selects the artifacts that count against a
	// user's workspace cap. COALESCE keeps rows written before the lane column
	// existed (NULL after migration) inside the cap instead of silently
	// exempting them.
	artifactQuotaLaneCondition = "COALESCE(storage_lane, '') <> '" + ArtifactStorageLaneTransientImage + "'"
)

type Artifact struct {
	ID              int64  `json:"-" gorm:"primary_key;AUTO_INCREMENT"`
	PublicID        string `json:"id" gorm:"type:varchar(64);uniqueIndex"`
	UserId          int    `json:"user_id" gorm:"index"`
	SessionPublicID string `json:"session_id" gorm:"type:varchar(64);index"`
	MessagePublicID string `json:"message_id" gorm:"type:varchar(64);index"`
	TaskID          string `json:"task_id" gorm:"type:varchar(191);index"`
	ParentPublicID  string `json:"parent_id" gorm:"type:varchar(64);index"`
	Type            string `json:"type" gorm:"type:varchar(32);index"`
	MimeType        string `json:"mime_type" gorm:"type:varchar(191)"`
	Filename        string `json:"filename" gorm:"type:varchar(255)"`
	StorageKey      string `json:"storage_key" gorm:"type:varchar(512)"`
	SizeBytes       int64  `json:"size_bytes"`
	Status          string `json:"status" gorm:"type:varchar(32);index"`
	StorageLane     string `json:"-" gorm:"type:varchar(32);index"`
	ExternalRef     string `json:"external_ref" gorm:"type:varchar(191);index"`
	MetadataJSON    string `json:"metadata_json" gorm:"type:text"`
	CreatedAt       int64  `json:"created_at" gorm:"index"`
	UpdatedAt       int64  `json:"updated_at" gorm:"index"`
}

type ArtifactParentRef struct {
	UserId         int
	ParentPublicID string
}

func GenerateArtifactID() string {
	key, _ := common.GenerateRandomCharsKey(24)
	return "art_" + key
}

func NormalizeArtifactType(artifactType string) string {
	switch strings.TrimSpace(artifactType) {
	case ArtifactTypeImage, ArtifactTypeVideo, ArtifactTypeAudio, ArtifactTypePPTX, ArtifactTypeDocument, ArtifactTypeHTML, ArtifactTypeText, ArtifactTypeExternal:
		return strings.TrimSpace(artifactType)
	default:
		return ArtifactTypeDocument
	}
}

func NormalizeArtifactStatus(status string) string {
	switch strings.TrimSpace(status) {
	case ArtifactStatusUploading, ArtifactStatusFailed, ArtifactStatusDeleted:
		return strings.TrimSpace(status)
	default:
		return ArtifactStatusReady
	}
}

func CreateArtifact(artifact *Artifact) (*Artifact, error) {
	return CreateArtifactWithDB(DB, artifact)
}

func CreateArtifactWithDB(tx *gorm.DB, artifact *Artifact) (*Artifact, error) {
	now := common.GetTimestamp()
	artifact.PublicID = strings.TrimSpace(artifact.PublicID)
	if artifact.PublicID == "" {
		artifact.PublicID = GenerateArtifactID()
	}
	artifact.SessionPublicID = strings.TrimSpace(artifact.SessionPublicID)
	artifact.MessagePublicID = strings.TrimSpace(artifact.MessagePublicID)
	artifact.TaskID = strings.TrimSpace(artifact.TaskID)
	artifact.ParentPublicID = strings.TrimSpace(artifact.ParentPublicID)
	artifact.Type = NormalizeArtifactType(artifact.Type)
	artifact.MimeType = strings.TrimSpace(artifact.MimeType)
	artifact.Filename = strings.TrimSpace(artifact.Filename)
	artifact.StorageKey = strings.TrimSpace(artifact.StorageKey)
	artifact.Status = NormalizeArtifactStatus(artifact.Status)
	artifact.ExternalRef = strings.TrimSpace(artifact.ExternalRef)
	artifact.CreatedAt = now
	artifact.UpdatedAt = now
	if err := tx.Create(artifact).Error; err != nil {
		return nil, err
	}
	return artifact, nil
}

// GetArtifactByExternalRef returns the live (non-deleted) artifact registered
// under an external ledger reference, used for idempotent registration.
func GetArtifactByExternalRef(userId int, externalRef string) (*Artifact, error) {
	var artifact Artifact
	err := DB.Where("user_id = ? AND external_ref = ? AND status != ?", userId, strings.TrimSpace(externalRef), ArtifactStatusDeleted).
		Order("id ASC").
		First(&artifact).Error
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

func GetArtifactByExternalRefAnyStatus(userId int, externalRef string) (*Artifact, error) {
	var artifact Artifact
	err := DB.Where("user_id = ? AND external_ref = ?", userId, strings.TrimSpace(externalRef)).
		Order("id ASC").
		First(&artifact).Error
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

func RestoreExternalArtifact(artifact *Artifact) error {
	if artifact == nil || artifact.ID == 0 || artifact.Type != ArtifactTypeExternal {
		return gorm.ErrRecordNotFound
	}
	result := DB.Model(&Artifact{}).
		Where("id = ? AND user_id = ? AND type = ?", artifact.ID, artifact.UserId, ArtifactTypeExternal).
		Updates(map[string]any{
			"public_id":     artifact.PublicID,
			"mime_type":     artifact.MimeType,
			"filename":      artifact.Filename,
			"storage_key":   artifact.StorageKey,
			"size_bytes":    artifact.SizeBytes,
			"status":        ArtifactStatusReady,
			"external_ref":  artifact.ExternalRef,
			"metadata_json": artifact.MetadataJSON,
			"updated_at":    common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func GetArtifactByPublicID(userId int, publicID string) (*Artifact, error) {
	var artifact Artifact
	err := DB.Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ArtifactStatusDeleted).
		First(&artifact).Error
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

// GetArtifactByPublicIDAnyOwner resolves an artifact without an owner filter.
// Only the dashboard administrator preview path (controller.DownloadArtifact)
// may use it; every user-facing read stays on GetArtifactByPublicID.
func GetArtifactByPublicIDAnyOwner(publicID string) (*Artifact, error) {
	var artifact Artifact
	err := DB.Where("public_id = ? AND status != ?", publicID, ArtifactStatusDeleted).
		First(&artifact).Error
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

// ListArtifacts backs the workspace/作品 surfaces. Transient API-image results
// stay out: they are quota-exempt audit copies, reachable from the task log,
// not works the user owns in their 100 MB space.
func ListArtifacts(userId int, startIdx int, num int, artifactType string, filenameQuery ...string) ([]*Artifact, int64, error) {
	var artifacts []*Artifact
	var total int64
	query := DB.Model(&Artifact{}).Where("user_id = ? AND status != ?", userId, ArtifactStatusDeleted).
		Where(artifactQuotaLaneCondition)
	if strings.TrimSpace(artifactType) != "" {
		query = query.Where("type = ?", NormalizeArtifactType(artifactType))
	}
	if len(filenameQuery) > 0 {
		q := strings.TrimSpace(filenameQuery[0])
		q = strings.ReplaceAll(q, "%", "")
		q = strings.ReplaceAll(q, "_", "")
		if q != "" {
			query = query.Where("filename LIKE ?", "%"+q+"%")
		}
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := query.Order("updated_at DESC, id DESC").Limit(num).Offset(startIdx).Find(&artifacts).Error; err != nil {
		return nil, 0, err
	}
	return artifacts, total, nil
}

func SumArtifactStorageBytes(userId int) (int64, error) {
	return SumArtifactStorageBytesWithDB(DB, userId)
}

func SumArtifactStorageBytesWithDB(tx *gorm.DB, userId int) (int64, error) {
	used, reserved, err := ArtifactStorageUsageWithDB(tx, userId)
	if err != nil {
		return 0, err
	}
	return used + reserved, nil
}

// ArtifactStorageUsageWithDB returns the caller's ready object bytes and
// in-flight generation reservations. Each owned artifact row is counted once;
// message references do not add a second charge. WorkBuddy/external ledger
// rows and failed/deleted rows are excluded so quota follows the same owned
// object rules as deletion (soft-delete frees quota immediately; retention
// of the object bytes is unchanged). Transient API-image results are excluded
// as well: the operator keeps them for auditing on their own retention clock
// and they must never consume a user's workspace cap.
func ArtifactStorageUsageWithDB(tx *gorm.DB, userId int) (used int64, reserved int64, err error) {
	if tx == nil {
		tx = DB
	}
	err = tx.Model(&Artifact{}).
		Where("user_id = ? AND type != ? AND status = ?", userId, ArtifactTypeExternal, ArtifactStatusReady).
		Where(artifactQuotaLaneCondition).
		Select("COALESCE(SUM(size_bytes), 0)").
		Scan(&used).Error
	if err != nil {
		return 0, 0, err
	}
	err = tx.Model(&Artifact{}).
		Where("user_id = ? AND type != ? AND status = ?", userId, ArtifactTypeExternal, ArtifactStatusUploading).
		Where(artifactQuotaLaneCondition).
		Select("COALESCE(SUM(size_bytes), 0)").
		Scan(&reserved).Error
	return used, reserved, err
}

func ArtifactStorageUsage(userId int) (used int64, reserved int64, err error) {
	return ArtifactStorageUsageWithDB(DB, userId)
}

func ListDeletedArtifactsBefore(cutoff int64, limit int) ([]*Artifact, error) {
	var artifacts []*Artifact
	if limit <= 0 {
		limit = 100
	}
	err := DB.Where("status = ? AND updated_at < ? AND storage_key != ?", ArtifactStatusDeleted, cutoff, "").
		Order("updated_at ASC, id ASC").
		Limit(limit).
		Find(&artifacts).Error
	return artifacts, err
}

func MarkArtifactObjectDeleted(userId int, publicID string) error {
	result := DB.Model(&Artifact{}).
		Where("user_id = ? AND public_id = ? AND status = ?", userId, publicID, ArtifactStatusDeleted).
		Updates(map[string]any{
			"storage_key": "",
			"size_bytes":  0,
			"updated_at":  common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// ListArtifactsByTaskIDs resolves the results of terminal task-log rows, e.g.
// synchronous image requests, which link their artifact through task_id.
// Soft-deleted rows are included on purpose: the receipt has to publish the
// terminal state ("作品已删除" after retention) instead of pretending the task
// never produced anything. Callers that need live artifacts must filter.
func ListArtifactsByTaskIDs(taskIDs []string) ([]*Artifact, error) {
	if len(taskIDs) == 0 {
		return nil, nil
	}
	var artifacts []*Artifact
	err := DB.Where("task_id IN ?", taskIDs).
		Order("id ASC").
		Find(&artifacts).Error
	return artifacts, err
}

// ListTransientImageArtifactsBefore returns API-image audit copies for retention
// cleanup: rows past the cutoff, plus already soft-deleted rows that still hold
// an object key because their object delete failed. Retrying on this lane's own
// clock matters — the workspace deleted-object sweep waits another full
// retention window, which would keep the bytes for twice as long.
func ListTransientImageArtifactsBefore(cutoff int64, limit int) ([]*Artifact, error) {
	return ListTransientImageArtifactsBeforeAfter(cutoff, 0, 0, limit)
}

// ListTransientImageArtifactsBeforeAfter pages through expired or retryable
// sync-image audit copies using a (created_at, id) keyset cursor so a cleanup
// pass can drain large backlogs without re-scanning rows whose delete failed.
func ListTransientImageArtifactsBeforeAfter(cutoff int64, afterCreatedAt int64, afterID int64, limit int) ([]*Artifact, error) {
	if limit <= 0 {
		limit = 100
	}
	query := DB.Where("storage_lane = ? AND storage_key != ?", ArtifactStorageLaneTransientImage, "").
		Where("status = ? OR created_at < ?", ArtifactStatusDeleted, cutoff)
	if afterID > 0 {
		query = query.Where("(created_at > ?) OR (created_at = ? AND id > ?)", afterCreatedAt, afterCreatedAt, afterID)
	}
	var artifacts []*Artifact
	err := query.Order("created_at ASC, id ASC").
		Limit(limit).
		Find(&artifacts).Error
	return artifacts, err
}

// ListOnlineExperienceTerminalArtifactsForCleanup returns durable cleanup
// intents represented by terminal online-image Artifacts that still retain an
// object key. Keeping the key until deletion succeeds makes cleanup retryable
// across process crashes and transient object-store failures.
func ListOnlineExperienceTerminalArtifactsForCleanup(limit int) ([]*Artifact, error) {
	if limit <= 0 {
		limit = 100
	}
	onlineTasks := DB.Model(&Task{}).
		Select("task_id").
		Where("platform = ?", constant.TaskPlatformOnlineImage)
	var artifacts []*Artifact
	err := DB.Where("task_id IN (?)", onlineTasks).
		Where("status IN ?", []string{ArtifactStatusFailed, ArtifactStatusDeleted}).
		Where("storage_key != ?", "").
		Order("updated_at ASC, id ASC").
		Limit(limit).
		Find(&artifacts).Error
	return artifacts, err
}

func MarkOnlineExperienceTerminalArtifactObjectDeleted(userId int, publicID string, storageKey string) error {
	result := DB.Model(&Artifact{}).
		Where("user_id = ? AND public_id = ? AND storage_key = ?", userId, publicID, strings.TrimSpace(storageKey)).
		Where("status IN ?", []string{ArtifactStatusFailed, ArtifactStatusDeleted}).
		Updates(map[string]any{
			"storage_key": "",
			"size_bytes":  0,
			"updated_at":  common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func ListArtifactParentsWithVersions(limit int) ([]ArtifactParentRef, error) {
	var refs []ArtifactParentRef
	if limit <= 0 {
		limit = 100
	}
	err := DB.Model(&Artifact{}).
		Select("user_id, parent_public_id").
		Where("parent_public_id != ? AND status != ?", "", ArtifactStatusDeleted).
		Group("user_id, parent_public_id").
		Limit(limit).
		Scan(&refs).Error
	return refs, err
}

func ListArtifactVersionsByParent(userId int, parentPublicID string) ([]*Artifact, error) {
	var artifacts []*Artifact
	err := DB.Where("user_id = ? AND parent_public_id = ? AND status != ?", userId, strings.TrimSpace(parentPublicID), ArtifactStatusDeleted).
		Order("updated_at DESC, id DESC").
		Find(&artifacts).Error
	return artifacts, err
}

func ReferencedArtifactIDsByMessages(userId int, candidateIDs []string) (map[string]bool, error) {
	referenced := make(map[string]bool)
	candidateSet := make(map[string]struct{}, len(candidateIDs))
	for _, id := range candidateIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			candidateSet[id] = struct{}{}
		}
	}
	if len(candidateSet) == 0 {
		return referenced, nil
	}

	var lastID int64
	const pageSize = 500
	for {
		var messages []*ChatMessage
		if err := DB.Model(&ChatMessage{}).
			Select("id, metadata_json").
			Where("user_id = ? AND metadata_json != ? AND id > ?", userId, "", lastID).
			Order("id ASC").
			Limit(pageSize).
			Find(&messages).Error; err != nil {
			return nil, err
		}
		if len(messages) == 0 {
			break
		}
		for _, message := range messages {
			if message.ID > lastID {
				lastID = message.ID
			}
			for _, id := range artifactIDsFromMessageMetadata(message.MetadataJSON) {
				if _, ok := candidateSet[id]; ok {
					referenced[id] = true
				}
			}
		}
	}
	return referenced, nil
}

func artifactIDsFromMessageMetadata(metadataJSON string) []string {
	metadataJSON = strings.TrimSpace(metadataJSON)
	if metadataJSON == "" {
		return nil
	}
	var metadata struct {
		ArtifactIDs []string `json:"artifact_ids"`
		Artifacts   []struct {
			ID string `json:"id"`
		} `json:"artifacts"`
	}
	if err := common.UnmarshalJsonStr(metadataJSON, &metadata); err != nil {
		return nil
	}
	ids := make([]string, 0, len(metadata.ArtifactIDs)+len(metadata.Artifacts))
	for _, id := range metadata.ArtifactIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	for _, artifact := range metadata.Artifacts {
		id := strings.TrimSpace(artifact.ID)
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func GetFirstReadyArtifactByTaskID(userId int, taskID string) (*Artifact, error) {
	var artifact Artifact
	err := DB.Where("user_id = ? AND task_id = ? AND status = ?", userId, taskID, ArtifactStatusReady).
		Order("updated_at DESC, id DESC").
		First(&artifact).Error
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

func UpdateArtifact(userId int, publicID string, updates map[string]any) (*Artifact, error) {
	if len(updates) == 0 {
		return GetArtifactByPublicID(userId, publicID)
	}
	updates["updated_at"] = common.GetTimestamp()
	result := DB.Model(&Artifact{}).
		Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ArtifactStatusDeleted).
		Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return GetArtifactByPublicID(userId, publicID)
}

func DeleteArtifact(userId int, publicID string) error {
	result := DB.Model(&Artifact{}).
		Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ArtifactStatusDeleted).
		Updates(map[string]any{
			"status":     ArtifactStatusDeleted,
			"updated_at": common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
