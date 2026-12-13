package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type CloudSyncCanvasSummary struct {
	CanvasID         string `json:"canvas_id"`
	Title            string `json:"title"`
	FolderID         string `json:"folder_id,omitempty"`
	FolderName       string `json:"folder_name,omitempty"`
	CloudRevision    int64  `json:"cloud_revision"`
	ContentHash      string `json:"content_hash"`
	ResourceCount    int    `json:"resource_count"`
	LastEditorUserID int    `json:"last_editor_user_id"`
	LastEditorName   string `json:"last_editor_name"`
	LastDeviceName   string `json:"last_device_name"`
	Deleted          bool   `json:"deleted"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

type CloudSyncCanvasListResponse struct {
	Items      []CloudSyncCanvasSummary `json:"items"`
	HasMore    bool                     `json:"has_more"`
	NextCursor string                   `json:"next_cursor"`
	ServerTime int64                    `json:"server_time"`
}

type CloudSyncCanvasDetail struct {
	CanvasID             string          `json:"canvas_id"`
	Title                string          `json:"title"`
	FolderID             string          `json:"folder_id,omitempty"`
	FolderName           string          `json:"folder_name,omitempty"`
	CloudRevision        int64           `json:"cloud_revision"`
	ContentHash          string          `json:"content_hash"`
	PayloadJSON          string          `json:"payload_json"`
	Drawings             json.RawMessage `json:"drawings"`
	DrawingsJSON         string          `json:"drawings_json"`
	ResourceManifestJSON string          `json:"resource_manifest_json"`
	Resources            json.RawMessage `json:"resources"`
	ResourceCount        int             `json:"resource_count"`
	LastEditorUserID     int             `json:"last_editor_user_id"`
	LastEditorName       string          `json:"last_editor_name"`
	LastDeviceName       string          `json:"last_device_name"`
	Deleted              bool            `json:"deleted"`
	CreatedAt            int64           `json:"created_at"`
	UpdatedAt            int64           `json:"updated_at"`
}

type CloudSyncPutCanvasRequest struct {
	BaseRevision         int64             `json:"base_revision"`
	RestoreFromRevision  int64             `json:"restore_from_revision,omitempty"`
	Title                string            `json:"title"`
	FolderID             *string           `json:"folder_id,omitempty"`
	FolderName           *string           `json:"folder_name,omitempty"`
	Summary              string            `json:"summary"`
	DeviceName           string            `json:"device_name"`
	PayloadJSON          string            `json:"payload_json"`
	Drawings             []json.RawMessage `json:"drawings"`
	DrawingsJSON         string            `json:"drawings_json"`
	Resources            []json.RawMessage `json:"resources"`
	ResourceManifestJSON string            `json:"resource_manifest_json"`
}

type CloudSyncDeleteCanvasResponse struct {
	CanvasID       string `json:"canvas_id"`
	Title          string `json:"title,omitempty"`
	CloudRevision  int64  `json:"cloud_revision"`
	Deleted        bool   `json:"deleted"`
	AlreadyDeleted bool   `json:"already_deleted,omitempty"`
	UpdatedAt      int64  `json:"updated_at"`
}

type CloudSyncRevisionSummary struct {
	CloudRevision int64  `json:"cloud_revision"`
	Title         string `json:"title"`
	Summary       string `json:"summary"`
	ContentHash   string `json:"content_hash"`
	ResourceCount int    `json:"resource_count"`
	ActorUserID   int    `json:"actor_user_id"`
	ActorName     string `json:"actor_name"`
	DeviceName    string `json:"device_name"`
	CreatedAt     int64  `json:"created_at"`
}

type CloudSyncRevisionListResponse struct {
	CanvasID string                     `json:"canvas_id"`
	Items    []CloudSyncRevisionSummary `json:"items"`
}

type CloudSyncRevisionDetail struct {
	CanvasID             string          `json:"canvas_id"`
	CloudRevision        int64           `json:"cloud_revision"`
	Title                string          `json:"title"`
	Summary              string          `json:"summary"`
	ContentHash          string          `json:"content_hash"`
	PayloadJSON          string          `json:"payload_json"`
	Drawings             json.RawMessage `json:"drawings"`
	DrawingsJSON         string          `json:"drawings_json"`
	ResourceManifestJSON string          `json:"resource_manifest_json"`
	Resources            json.RawMessage `json:"resources"`
	ResourceCount        int             `json:"resource_count"`
	ActorUserID          int             `json:"actor_user_id"`
	ActorName            string          `json:"actor_name"`
	DeviceName           string          `json:"device_name"`
	CreatedAt            int64           `json:"created_at"`
}

func resolveCloudSyncFolderMetaForPut(reqFolderID, reqFolderName *string, payloadBytes []byte, existing *model.CloudSyncCanvas) (folderID string, folderName string, err error) {
	var parsedPayload bool
	var payloadMeta struct {
		FolderID      json.RawMessage `json:"folderId"`
		LibraryFolder *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"libraryFolder"`
	}
	parsePayload := func() (libID, libName string) {
		if !parsedPayload {
			parsedPayload = true
			if len(bytes.TrimSpace(payloadBytes)) > 0 {
				_ = json.Unmarshal(payloadBytes, &payloadMeta)
			}
		}
		if payloadMeta.LibraryFolder != nil {
			libID = strings.TrimSpace(payloadMeta.LibraryFolder.ID)
			libName = strings.TrimSpace(payloadMeta.LibraryFolder.Name)
		}
		return libID, libName
	}

	reqName := ""
	if reqFolderName != nil {
		reqName = strings.TrimSpace(*reqFolderName)
	}

	if reqFolderID != nil {
		id := strings.TrimSpace(*reqFolderID)
		if len(id) > cloudSyncMaxFolderIDBytes {
			return "", "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "项目文件夹标识长度超过限制")
		}
		if id == "" {
			return "", "", nil
		}
		name := reqName
		if name == "" {
			libID, libName := parsePayload()
			if libName != "" && (libID == "" || libID == id) {
				name = libName
			}
		}
		name = strings.TrimSpace(truncateUTF8Bytes(name, cloudSyncMaxFolderNameBytes))
		return id, name, nil
	}

	libID, libName := parsePayload()
	id := ""
	trimmedRawFolderID := bytes.TrimSpace(payloadMeta.FolderID)
	hasExplicitPayloadFolderID := len(trimmedRawFolderID) > 0
	if hasExplicitPayloadFolderID {
		var payloadFolderID string
		if !bytes.Equal(trimmedRawFolderID, []byte("null")) && json.Unmarshal(trimmedRawFolderID, &payloadFolderID) == nil {
			id = strings.TrimSpace(payloadFolderID)
		}
	} else {
		id = libID
	}
	if len(id) > cloudSyncMaxFolderIDBytes {
		id = ""
	}
	if id != "" {
		name := reqName
		if name == "" && libName != "" && (libID == "" || libID == id) {
			name = libName
		}
		name = strings.TrimSpace(truncateUTF8Bytes(name, cloudSyncMaxFolderNameBytes))
		return id, name, nil
	}
	if existing != nil && !existing.Deleted && existing.FolderID != "" {
		return existing.FolderID, existing.FolderName, nil
	}
	return "", "", nil
}

func cloudSyncRevisionRetentionCutoff(versionHistoryDays int, nowUnix int64) int64 {
	if versionHistoryDays <= 0 {
		versionHistoryDays = 7
	}
	cutoff := nowUnix - int64(versionHistoryDays)*86400
	if cutoff < 0 {
		return 0
	}
	return cutoff
}

func pruneCloudSyncCanvasRevisionsForSpace(tx *gorm.DB, teamID, ownerUserID int, canvasID string, newRev int64, versionHistoryDays int, nowUnix int64) error {
	cutoff := cloudSyncRevisionRetentionCutoff(versionHistoryDays, nowUnix)
	capCutoff := newRev - cloudSyncMaxRevisions
	if capCutoff > 0 && cutoff > 0 {
		return tx.Where(
			"team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision < ? AND (cloud_revision <= ? OR created_at < ?)",
			teamID, ownerUserID, canvasID, newRev, capCutoff, cutoff,
		).Delete(&model.CloudSyncCanvasRevision{}).Error
	}
	if capCutoff > 0 {
		return tx.Where(
			"team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision <= ?",
			teamID, ownerUserID, canvasID, capCutoff,
		).Delete(&model.CloudSyncCanvasRevision{}).Error
	}
	if cutoff > 0 {
		return tx.Where(
			"team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision < ? AND created_at < ?",
			teamID, ownerUserID, canvasID, newRev, cutoff,
		).Delete(&model.CloudSyncCanvasRevision{}).Error
	}
	return nil
}

func parseCloudSyncCanvasCursor(raw string) (int64, string, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, "", false, nil
	}
	left, right, ok := strings.Cut(trimmed, ":")
	if !ok || left == "" || right == "" {
		return 0, "", false, newCloudSyncError(http.StatusBadRequest, "invalid_request", "cursor 格式无效")
	}
	updatedAt, err := strconv.ParseInt(left, 10, 64)
	if err != nil || updatedAt < 0 {
		return 0, "", false, newCloudSyncError(http.StatusBadRequest, "invalid_request", "cursor 时间戳无效")
	}
	if err := validateCloudSyncCanvasID(right); err != nil {
		return 0, "", false, newCloudSyncError(http.StatusBadRequest, "invalid_request", "cursor 画布标识无效")
	}
	return updatedAt, right, true, nil
}

func ListCloudSyncCanvases(ctx context.Context, userID int, includeDeleted bool, since int64, cursor string, limit int) (*CloudSyncCanvasListResponse, error) {
	return ListCloudSyncCanvasesForSpace(ctx, userID, "", includeDeleted, since, cursor, limit)
}

func ListCloudSyncCanvasesForSpace(ctx context.Context, userID int, teamPublicID string, includeDeleted bool, since int64, cursor string, limit int) (*CloudSyncCanvasListResponse, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = cloudSyncDefaultCanvasLimit
	}
	if limit > cloudSyncMaxCanvasLimit {
		limit = cloudSyncMaxCanvasLimit
	}
	cursorUpdatedAt, cursorCanvasID, hasCursor, err := parseCloudSyncCanvasCursor(cursor)
	if err != nil {
		return nil, err
	}

	q := model.DB.WithContext(ctx).Model(&model.CloudSyncCanvas{}).
		Select("canvas_id, title, folder_id, folder_name, cloud_revision, content_hash, resource_count, last_editor_user_id, last_editor_name, last_device_name, deleted, created_at, updated_at").
		Where("team_id = ? AND user_id = ?", space.TeamID, space.OwnerUserID)
	if !includeDeleted {
		q = q.Where("deleted = ?", false)
	}
	if since > 0 {
		q = q.Where("updated_at >= ?", since)
	}
	if hasCursor {
		q = q.Where("(updated_at < ?) OR (updated_at = ? AND canvas_id > ?)", cursorUpdatedAt, cursorUpdatedAt, cursorCanvasID)
	}

	var rows []model.CloudSyncCanvas
	if err := q.Order("updated_at DESC, canvas_id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "获取云端画布列表失败")
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]CloudSyncCanvasSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, CloudSyncCanvasSummary{
			CanvasID:         row.CanvasID,
			Title:            row.Title,
			FolderID:         row.FolderID,
			FolderName:       row.FolderName,
			CloudRevision:    row.CloudRevision,
			ContentHash:      row.ContentHash,
			ResourceCount:    row.ResourceCount,
			LastEditorUserID: row.LastEditorUserID,
			LastEditorName:   row.LastEditorName,
			LastDeviceName:   row.LastDeviceName,
			Deleted:          row.Deleted,
			CreatedAt:        row.CreatedAt,
			UpdatedAt:        row.UpdatedAt,
		})
	}
	nextCursor := ""
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nextCursor = fmt.Sprintf("%d:%s", last.UpdatedAt, last.CanvasID)
	}
	return &CloudSyncCanvasListResponse{
		Items:      items,
		HasMore:    hasMore,
		NextCursor: nextCursor,
		ServerTime: cloudSyncNow().Unix(),
	}, nil
}

func GetCloudSyncCanvas(ctx context.Context, userID int, canvasID string, includeDeleted bool) (*CloudSyncCanvasDetail, error) {
	return GetCloudSyncCanvasForSpace(ctx, userID, "", canvasID, includeDeleted)
}

func GetCloudSyncCanvasForSpace(ctx context.Context, userID int, teamPublicID string, canvasID string, includeDeleted bool) (*CloudSyncCanvasDetail, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	var row model.CloudSyncCanvas
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCloudSyncError(http.StatusNotFound, "sync_canvas_not_found", "云端画布不存在")
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "读取云端画布失败")
	}
	if row.Deleted && !includeDeleted {
		return nil, newCloudSyncError(http.StatusNotFound, "sync_canvas_not_found", "云端画布不存在")
	}
	return &CloudSyncCanvasDetail{
		CanvasID:             row.CanvasID,
		Title:                row.Title,
		FolderID:             row.FolderID,
		FolderName:           row.FolderName,
		CloudRevision:        row.CloudRevision,
		ContentHash:          row.ContentHash,
		PayloadJSON:          row.PayloadJSON,
		Drawings:             rawJSONArrayOrEmpty(row.DrawingsJSON),
		DrawingsJSON:         row.DrawingsJSON,
		ResourceManifestJSON: row.ResourceManifestJSON,
		Resources:            rawJSONArrayOrEmpty(row.ResourceManifestJSON),
		ResourceCount:        row.ResourceCount,
		LastEditorUserID:     row.LastEditorUserID,
		LastEditorName:       row.LastEditorName,
		LastDeviceName:       row.LastDeviceName,
		Deleted:              row.Deleted,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
	}, nil
}

func PutCloudSyncCanvas(ctx context.Context, userID int, canvasID string, req CloudSyncPutCanvasRequest) (*CloudSyncCanvasSummary, error) {
	return PutCloudSyncCanvasForSpace(ctx, userID, "", canvasID, req)
}

func PutCloudSyncCanvasForSpace(ctx context.Context, userID int, teamPublicID string, canvasID string, req CloudSyncPutCanvasRequest) (*CloudSyncCanvasSummary, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	if req.BaseRevision < 0 {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "base_revision 不能为负数")
	}
	title := strings.TrimSpace(req.Title)
	if len(title) > cloudSyncMaxTitleBytes {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "画布标题长度超过限制")
	}
	if req.FolderID != nil && len(strings.TrimSpace(*req.FolderID)) > cloudSyncMaxFolderIDBytes {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "项目文件夹标识长度超过限制")
	}
	summary := truncateUTF8Bytes(strings.TrimSpace(req.Summary), cloudSyncMaxSummaryBytes)
	deviceName := truncateUTF8Bytes(strings.TrimSpace(req.DeviceName), cloudSyncMaxDeviceNameBytes)

	payloadBytes := []byte(req.PayloadJSON)
	if len(payloadBytes) == 0 {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "payload_json 不能为空")
	}
	if len(payloadBytes) > cloudSyncMaxPayloadBytes {
		return nil, newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", "画布数据体积超过 16 MiB 上限")
	}
	if !json.Valid(payloadBytes) {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "payload_json 必须为合法 JSON")
	}

	drawingsJSON, err := normalizeCloudSyncDrawings(req.Drawings, req.DrawingsJSON)
	if err != nil {
		return nil, err
	}

	manifestJSON, uniqueSHAs, resourceCount, err := normalizeCloudSyncResources(req.Resources, req.ResourceManifestJSON)
	if err != nil {
		return nil, err
	}

	contentHash := ComputeCloudSyncContentHash(title, req.PayloadJSON, drawingsJSON, manifestJSON)
	actorName := resolveCloudSyncActorName(userID)
	now := cloudSyncNow().Unix()
	newJSONBytes := int64(len(req.PayloadJSON) + len(drawingsJSON) + len(manifestJSON))

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	var result *CloudSyncCanvasSummary
	createdAttempt := false
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}

		missing, err := findMissingReadyCloudSyncBlobsForSpace(tx, space.TeamID, space.OwnerUserID, uniqueSHAs)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			return &CloudSyncError{
				HTTPStatus:    http.StatusBadRequest,
				Code:          "sync_blob_missing",
				Message:       "部分引用素材尚未完成上传，请先上传并确认",
				MissingSHA256: missing,
				Data:          map[string]any{"missing_sha256s": missing},
			}
		}

		var existing model.CloudSyncCanvas
		lookupErr := tx.Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).First(&existing).Error
		isNewCanvas := errors.Is(lookupErr, gorm.ErrRecordNotFound)
		if lookupErr != nil && !isNewCanvas {
			return lookupErr
		}

		isRevive := !isNewCanvas && existing.Deleted
		if isNewCanvas && req.BaseRevision != 0 {
			return newCloudSyncConflictError(canvasID, nil)
		}
		if !isNewCanvas {
			if isRevive {
				if req.BaseRevision != 0 && req.BaseRevision != existing.CloudRevision {
					return newCloudSyncConflictError(canvasID, &existing)
				}
			} else if existing.CloudRevision != req.BaseRevision {
				return newCloudSyncConflictError(canvasID, &existing)
			}
		}

		if isNewCanvas || isRevive {
			var activeCount int64
			if err := tx.Model(&model.CloudSyncCanvas{}).
				Where("team_id = ? AND user_id = ? AND deleted = ?", space.TeamID, space.OwnerUserID, false).
				Count(&activeCount).Error; err != nil {
				return err
			}
			maxCanvases := cfg.MaxCanvasesPerUser
			if space.TeamID > 0 {
				maxCanvases = cfg.MaxCanvasesPerUser * 5
			}
			if activeCount >= maxCanvases {
				return &CloudSyncError{
					HTTPStatus: http.StatusRequestEntityTooLarge,
					Code:       "sync_canvas_limit_exceeded",
					Message:    fmt.Sprintf("云同步画布数量已达上限（%d 个）", maxCanvases),
					Data: map[string]any{
						"max_canvases":    maxCanvases,
						"active_canvases": activeCount,
					},
				}
			}
		}

		otherCanvasBytes, err := sumCloudSyncSpaceActiveCanvasJSONBytes(tx, space.TeamID, space.OwnerUserID, canvasID)
		if err != nil {
			return err
		}
		maxJSONBytes := cfg.MaxCanvasJSONBytes
		if space.TeamID > 0 {
			maxJSONBytes = cfg.MaxCanvasJSONBytes * 5
		}
		if otherCanvasBytes+newJSONBytes > maxJSONBytes {
			return &CloudSyncError{
				HTTPStatus: http.StatusRequestEntityTooLarge,
				Code:       "sync_canvas_budget_exceeded",
				Message:    "云同步画布元数据总容量超出上限",
				Data: map[string]any{
					"max_canvas_json_bytes":  maxJSONBytes,
					"used_canvas_json_bytes": otherCanvasBytes,
					"requested_bytes":        newJSONBytes,
				},
			}
		}

		var existingForFolder *model.CloudSyncCanvas
		if !isNewCanvas {
			existingForFolder = &existing
		}
		folderID, folderName, err := resolveCloudSyncFolderMetaForPut(req.FolderID, req.FolderName, payloadBytes, existingForFolder)
		if err != nil {
			return err
		}

		if isNewCanvas {
			createdAttempt = true
			canvas := model.CloudSyncCanvas{
				TeamID:               space.TeamID,
				UserID:               space.OwnerUserID,
				CanvasID:             canvasID,
				Title:                title,
				FolderID:             folderID,
				FolderName:           folderName,
				CloudRevision:        1,
				ContentHash:          contentHash,
				PayloadJSON:          req.PayloadJSON,
				DrawingsJSON:         drawingsJSON,
				ResourceManifestJSON: manifestJSON,
				ResourceCount:        resourceCount,
				LastEditorUserID:     userID,
				LastEditorName:       actorName,
				LastDeviceName:       deviceName,
				Deleted:              false,
				CreatedAt:            now,
				UpdatedAt:            now,
			}
			if err := tx.Create(&canvas).Error; err != nil {
				return err
			}
			rev := model.CloudSyncCanvasRevision{
				TeamID:               space.TeamID,
				UserID:               space.OwnerUserID,
				CanvasID:             canvasID,
				CloudRevision:        1,
				Title:                title,
				Summary:              summary,
				ContentHash:          contentHash,
				PayloadJSON:          req.PayloadJSON,
				DrawingsJSON:         drawingsJSON,
				ResourceManifestJSON: manifestJSON,
				ResourceCount:        resourceCount,
				ActorUserID:          userID,
				ActorName:            actorName,
				DeviceName:           deviceName,
				CreatedAt:            now,
			}
			if err := tx.Create(&rev).Error; err != nil {
				return err
			}
			result = &CloudSyncCanvasSummary{
				CanvasID:         canvas.CanvasID,
				Title:            canvas.Title,
				FolderID:         canvas.FolderID,
				FolderName:       canvas.FolderName,
				CloudRevision:    canvas.CloudRevision,
				ContentHash:      canvas.ContentHash,
				ResourceCount:    canvas.ResourceCount,
				LastEditorUserID: canvas.LastEditorUserID,
				LastEditorName:   canvas.LastEditorName,
				LastDeviceName:   canvas.LastDeviceName,
				Deleted:          canvas.Deleted,
				CreatedAt:        canvas.CreatedAt,
				UpdatedAt:        canvas.UpdatedAt,
			}
			return nil
		}

		expectedRev := existing.CloudRevision
		newRev := expectedRev + 1
		res := tx.Model(&model.CloudSyncCanvas{}).
			Where("team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision = ?", space.TeamID, space.OwnerUserID, canvasID, expectedRev).
			Updates(map[string]any{
				"title":                  title,
				"folder_id":              folderID,
				"folder_name":            folderName,
				"cloud_revision":         newRev,
				"content_hash":           contentHash,
				"payload_json":           req.PayloadJSON,
				"drawings_json":          drawingsJSON,
				"resource_manifest_json": manifestJSON,
				"resource_count":         resourceCount,
				"last_editor_user_id":    userID,
				"last_editor_name":       actorName,
				"last_device_name":       deviceName,
				"deleted":                false,
				"updated_at":             now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errCloudSyncConcurrentConflict
		}

		rev := model.CloudSyncCanvasRevision{
			TeamID:               space.TeamID,
			UserID:               space.OwnerUserID,
			CanvasID:             canvasID,
			CloudRevision:        newRev,
			Title:                title,
			Summary:              summary,
			ContentHash:          contentHash,
			PayloadJSON:          req.PayloadJSON,
			DrawingsJSON:         drawingsJSON,
			ResourceManifestJSON: manifestJSON,
			ResourceCount:        resourceCount,
			ActorUserID:          userID,
			ActorName:            actorName,
			DeviceName:           deviceName,
			CreatedAt:            now,
		}
		if err := tx.Create(&rev).Error; err != nil {
			return err
		}
		if err := pruneCloudSyncCanvasRevisionsForSpace(tx, space.TeamID, space.OwnerUserID, canvasID, newRev, space.VersionHistoryDays, now); err != nil {
			return err
		}

		result = &CloudSyncCanvasSummary{
			CanvasID:         canvasID,
			Title:            title,
			FolderID:         folderID,
			FolderName:       folderName,
			CloudRevision:    newRev,
			ContentHash:      contentHash,
			ResourceCount:    resourceCount,
			LastEditorUserID: userID,
			LastEditorName:   actorName,
			LastDeviceName:   deviceName,
			Deleted:          false,
			CreatedAt:        existing.CreatedAt,
			UpdatedAt:        now,
		}
		return nil
	})
	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		var latest model.CloudSyncCanvas
		if lookupErr := model.DB.WithContext(ctx).
			Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).
			First(&latest).Error; lookupErr == nil && (latest.CloudRevision != req.BaseRevision || errors.Is(txErr, errCloudSyncConcurrentConflict) || createdAttempt) {
			return nil, newCloudSyncConflictError(canvasID, &latest)
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "保存云端画布失败")
	}
	return result, nil
}

func DeleteCloudSyncCanvas(ctx context.Context, userID int, canvasID string, baseRevision *int64, deviceName string) (*CloudSyncDeleteCanvasResponse, error) {
	return DeleteCloudSyncCanvasForSpace(ctx, userID, "", canvasID, baseRevision, deviceName)
}

func DeleteCloudSyncCanvasForSpace(ctx context.Context, userID int, teamPublicID string, canvasID string, baseRevision *int64, deviceName string) (*CloudSyncDeleteCanvasResponse, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	if baseRevision != nil && *baseRevision <= 0 {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "base_revision 必须为正整数")
	}
	deviceName = truncateUTF8Bytes(strings.TrimSpace(deviceName), cloudSyncMaxDeviceNameBytes)
	actorName := resolveCloudSyncActorName(userID)
	now := cloudSyncNow().Unix()

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	var result *CloudSyncDeleteCanvasResponse
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.CloudSyncCanvas
		if err := tx.Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return newCloudSyncError(http.StatusNotFound, "sync_canvas_not_found", "云端画布不存在")
			}
			return err
		}
		if baseRevision != nil && existing.CloudRevision != *baseRevision {
			return newCloudSyncConflictError(canvasID, &existing)
		}
		if existing.Deleted {
			result = &CloudSyncDeleteCanvasResponse{
				CanvasID:       existing.CanvasID,
				Title:          existing.Title,
				CloudRevision:  existing.CloudRevision,
				Deleted:        true,
				AlreadyDeleted: true,
				UpdatedAt:      existing.UpdatedAt,
			}
			return nil
		}

		newRev := existing.CloudRevision + 1
		res := tx.Model(&model.CloudSyncCanvas{}).
			Where("team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision = ?", space.TeamID, space.OwnerUserID, canvasID, existing.CloudRevision).
			Updates(map[string]any{
				"deleted":             true,
				"cloud_revision":      newRev,
				"last_editor_user_id": userID,
				"last_editor_name":    actorName,
				"last_device_name":    deviceName,
				"updated_at":          now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errCloudSyncConcurrentConflict
		}

		rev := model.CloudSyncCanvasRevision{
			TeamID:               space.TeamID,
			UserID:               space.OwnerUserID,
			CanvasID:             canvasID,
			CloudRevision:        newRev,
			Title:                existing.Title,
			Summary:              cloudSyncDeleteSummary,
			ContentHash:          existing.ContentHash,
			PayloadJSON:          existing.PayloadJSON,
			DrawingsJSON:         existing.DrawingsJSON,
			ResourceManifestJSON: existing.ResourceManifestJSON,
			ResourceCount:        existing.ResourceCount,
			ActorUserID:          userID,
			ActorName:            actorName,
			DeviceName:           deviceName,
			CreatedAt:            now,
		}
		if err := tx.Create(&rev).Error; err != nil {
			return err
		}
		if err := pruneCloudSyncCanvasRevisionsForSpace(tx, space.TeamID, space.OwnerUserID, canvasID, newRev, space.VersionHistoryDays, now); err != nil {
			return err
		}

		result = &CloudSyncDeleteCanvasResponse{
			CanvasID:      canvasID,
			Title:         existing.Title,
			CloudRevision: newRev,
			Deleted:       true,
			UpdatedAt:     now,
		}
		return nil
	})
	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		if errors.Is(txErr, errCloudSyncConcurrentConflict) || baseRevision != nil {
			var latest model.CloudSyncCanvas
			if lookupErr := model.DB.WithContext(ctx).
				Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).
				First(&latest).Error; lookupErr == nil && (errors.Is(txErr, errCloudSyncConcurrentConflict) || (baseRevision != nil && latest.CloudRevision != *baseRevision)) {
				return nil, newCloudSyncConflictError(canvasID, &latest)
			}
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "移出云同步失败")
	}
	return result, nil
}

func ListCloudSyncCanvasRevisions(ctx context.Context, userID int, canvasID string, limit int) (*CloudSyncRevisionListResponse, error) {
	return ListCloudSyncCanvasRevisionsForSpace(ctx, userID, "", canvasID, limit)
}

func ListCloudSyncCanvasRevisionsForSpace(ctx context.Context, userID int, teamPublicID string, canvasID string, limit int) (*CloudSyncRevisionListResponse, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > int(cloudSyncMaxRevisions) {
		limit = int(cloudSyncMaxRevisions)
	}
	var canvas model.CloudSyncCanvas
	if err := model.DB.WithContext(ctx).
		Select("cloud_revision").
		Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).
		First(&canvas).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCloudSyncError(http.StatusNotFound, "sync_canvas_not_found", "云端画布不存在")
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询画布历史版本失败")
	}
	cutoff := cloudSyncRevisionRetentionCutoff(space.VersionHistoryDays, cloudSyncNow().Unix())
	var rows []model.CloudSyncCanvasRevision
	if err := model.DB.WithContext(ctx).Model(&model.CloudSyncCanvasRevision{}).
		Select("cloud_revision, title, summary, content_hash, resource_count, actor_user_id, actor_name, device_name, created_at").
		Where("team_id = ? AND user_id = ? AND canvas_id = ? AND (created_at >= ? OR cloud_revision = ?)",
			space.TeamID, space.OwnerUserID, canvasID, cutoff, canvas.CloudRevision).
		Order("cloud_revision DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询画布历史版本失败")
	}
	items := make([]CloudSyncRevisionSummary, 0, len(rows))
	for _, row := range rows {
		items = append(items, CloudSyncRevisionSummary{
			CloudRevision: row.CloudRevision,
			Title:         row.Title,
			Summary:       row.Summary,
			ContentHash:   row.ContentHash,
			ResourceCount: row.ResourceCount,
			ActorUserID:   row.ActorUserID,
			ActorName:     row.ActorName,
			DeviceName:    row.DeviceName,
			CreatedAt:     row.CreatedAt,
		})
	}
	return &CloudSyncRevisionListResponse{CanvasID: canvasID, Items: items}, nil
}

func GetCloudSyncCanvasRevision(ctx context.Context, userID int, canvasID string, rev int64) (*CloudSyncRevisionDetail, error) {
	return GetCloudSyncCanvasRevisionForSpace(ctx, userID, "", canvasID, rev)
}

func GetCloudSyncCanvasRevisionForSpace(ctx context.Context, userID int, teamPublicID string, canvasID string, rev int64) (*CloudSyncRevisionDetail, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	if rev <= 0 {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "版本号必须为正整数")
	}
	var canvas model.CloudSyncCanvas
	if err := model.DB.WithContext(ctx).
		Select("cloud_revision").
		Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, space.OwnerUserID, canvasID).
		First(&canvas).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCloudSyncError(http.StatusNotFound, "sync_revision_not_found", "指定的历史版本不存在或已超出保留周期")
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "读取历史版本失败")
	}
	cutoff := cloudSyncRevisionRetentionCutoff(space.VersionHistoryDays, cloudSyncNow().Unix())
	var row model.CloudSyncCanvasRevision
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND canvas_id = ? AND cloud_revision = ? AND (created_at >= ? OR cloud_revision = ?)",
			space.TeamID, space.OwnerUserID, canvasID, rev, cutoff, canvas.CloudRevision).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newCloudSyncError(http.StatusNotFound, "sync_revision_not_found", "指定的历史版本不存在或已超出保留周期")
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "读取历史版本失败")
	}
	return &CloudSyncRevisionDetail{
		CanvasID:             row.CanvasID,
		CloudRevision:        row.CloudRevision,
		Title:                row.Title,
		Summary:              row.Summary,
		ContentHash:          row.ContentHash,
		PayloadJSON:          row.PayloadJSON,
		Drawings:             rawJSONArrayOrEmpty(row.DrawingsJSON),
		DrawingsJSON:         row.DrawingsJSON,
		ResourceManifestJSON: row.ResourceManifestJSON,
		Resources:            rawJSONArrayOrEmpty(row.ResourceManifestJSON),
		ResourceCount:        row.ResourceCount,
		ActorUserID:          row.ActorUserID,
		ActorName:            row.ActorName,
		DeviceName:           row.DeviceName,
		CreatedAt:            row.CreatedAt,
	}, nil
}
