package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	cloudSyncMaxSessionPayloadBytes = 1 << 20 // 1 MiB per portable session snapshot
	cloudSyncMaxSessionsPerCanvas   = 10
)

var cloudSyncSessionIDRegex = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,80}$`)

type CloudSyncCanvasSessionItem struct {
	SessionID      string          `json:"session_id"`
	IsCurrent      bool            `json:"is_current"`
	Title          string          `json:"title"`
	TurnCount      int             `json:"turn_count"`
	Revision       int64           `json:"revision"`
	ContentHash    string          `json:"content_hash"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	LastDeviceName string          `json:"last_device_name"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
}

type CloudSyncCanvasSessionListResponse struct {
	CanvasID string                       `json:"canvas_id"`
	Items    []CloudSyncCanvasSessionItem `json:"items"`
}

type CloudSyncPutCanvasSessionRequest struct {
	BaseRevision int64           `json:"base_revision"`
	Force        bool            `json:"force,omitempty"`
	IsCurrent    bool            `json:"is_current"`
	Title        string          `json:"title"`
	TurnCount    int             `json:"turn_count"`
	DeviceName   string          `json:"device_name"`
	Payload      json.RawMessage `json:"payload"`
}

type CloudSyncSessionConflictData struct {
	CanvasID          string `json:"canvas_id"`
	SessionID         string `json:"session_id"`
	ServerRevision    int64  `json:"server_revision"`
	ServerContentHash string `json:"server_content_hash"`
	ServerDeviceName  string `json:"server_device_name"`
	ServerUpdatedAt   int64  `json:"server_updated_at"`
}

type CloudSyncDeleteCanvasSessionResponse struct {
	CanvasID  string `json:"canvas_id"`
	SessionID string `json:"session_id"`
	Deleted   bool   `json:"deleted"`
}

func validateCloudSyncSessionID(sessionID string) error {
	if !cloudSyncSessionIDRegex.MatchString(sessionID) {
		return newCloudSyncError(http.StatusBadRequest, "invalid_request", "session_id 格式无效")
	}
	return nil
}

// ListCloudSyncCanvasSessionsForSpace returns the caller's own lightweight
// assistant sessions for a synced canvas. Even inside a shared Studio team
// space, rows are strictly filtered by caller user_id so each creator's chat
// history remains private.
func ListCloudSyncCanvasSessionsForSpace(ctx context.Context, userID int, teamPublicID, canvasID string, includePayload bool) (*CloudSyncCanvasSessionListResponse, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	canvasID = strings.TrimSpace(canvasID)
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}

	cols := []string{"id", "session_id", "is_current", "title", "turn_count", "revision", "content_hash", "last_device_name", "created_at", "updated_at"}
	if includePayload {
		cols = append(cols, "payload_json")
	}
	var rows []model.CloudSyncCanvasSession
	if err := model.DB.WithContext(ctx).
		Select(cols).
		Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, userID, canvasID).
		Order("is_current DESC, updated_at DESC, id DESC").
		Limit(cloudSyncMaxSessionsPerCanvas).
		Find(&rows).Error; err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云端助手会话失败")
	}

	items := make([]CloudSyncCanvasSessionItem, 0, len(rows))
	for _, row := range rows {
		item := CloudSyncCanvasSessionItem{
			SessionID:      row.SessionID,
			IsCurrent:      row.IsCurrent,
			Title:          row.Title,
			TurnCount:      row.TurnCount,
			Revision:       row.Revision,
			ContentHash:    row.ContentHash,
			LastDeviceName: row.LastDeviceName,
			CreatedAt:      row.CreatedAt,
			UpdatedAt:      row.UpdatedAt,
		}
		if includePayload && strings.TrimSpace(row.PayloadJSON) != "" {
			item.Payload = json.RawMessage(row.PayloadJSON)
		}
		items = append(items, item)
	}
	return &CloudSyncCanvasSessionListResponse{
		CanvasID: canvasID,
		Items:    items,
	}, nil
}

// PutCloudSyncCanvasSessionForSpace upserts one lightweight portable assistant
// session snapshot for the caller on an existing synced canvas, enforcing a
// 1 MiB payload ceiling and capping stored sessions at 10 per (space, user, canvas).
func PutCloudSyncCanvasSessionForSpace(ctx context.Context, userID int, teamPublicID, canvasID, sessionID string, req CloudSyncPutCanvasSessionRequest) (*CloudSyncCanvasSessionItem, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	canvasID = strings.TrimSpace(canvasID)
	sessionID = strings.TrimSpace(sessionID)
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	if err := validateCloudSyncSessionID(sessionID); err != nil {
		return nil, err
	}
	if req.BaseRevision < 0 {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "base_revision 不能为负数")
	}
	if req.TurnCount < 0 {
		req.TurnCount = 0
	}
	normalizedJSON, contentHash, err := normalizeCloudSyncJSONObject(
		req.Payload,
		cloudSyncMaxSessionPayloadBytes,
		"助手会话内容不能为空",
		"助手会话 payload 必须为合法 JSON 对象",
		"单个助手会话快照超过 1 MB 上限",
	)
	if err != nil {
		return nil, err
	}
	title := truncateUTF8Bytes(strings.TrimSpace(req.Title), cloudSyncMaxTitleBytes)
	deviceName := truncateUTF8Bytes(strings.TrimSpace(req.DeviceName), cloudSyncMaxDeviceNameBytes)

	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	nowUnix := cloudSyncNow().Unix()
	var saved model.CloudSyncCanvasSession
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}
		var parentCanvas model.CloudSyncCanvas
		if err := tx.Select("id").
			Where("team_id = ? AND user_id = ? AND canvas_id = ? AND deleted = ?", space.TeamID, space.OwnerUserID, canvasID, false).
			First(&parentCanvas).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return newCloudSyncError(http.StatusNotFound, "sync_canvas_not_found", "请先将画布上传到云端后再同步助手会话")
			}
			return err
		}

		var existing model.CloudSyncCanvasSession
		findErr := tx.Where("team_id = ? AND user_id = ? AND canvas_id = ? AND session_id = ?",
			space.TeamID, userID, canvasID, sessionID).First(&existing).Error
		exists := true
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			exists = false
		} else if findErr != nil {
			return findErr
		}

		if exists && existing.ContentHash == contentHash && existing.IsCurrent == req.IsCurrent && existing.Title == title && existing.TurnCount == req.TurnCount {
			saved = existing
			return nil
		}

		if !req.Force {
			if !exists && req.BaseRevision != 0 {
				return &CloudSyncError{
					HTTPStatus: http.StatusConflict,
					Code:       "sync_session_conflict",
					Message:    "云端尚无该助手会话记录，请刷新后重试",
					Data: CloudSyncSessionConflictData{
						CanvasID:       canvasID,
						SessionID:      sessionID,
						ServerRevision: 0,
					},
				}
			}
			if exists && req.BaseRevision != existing.Revision {
				return &CloudSyncError{
					HTTPStatus: http.StatusConflict,
					Code:       "sync_session_conflict",
					Message:    "云端助手会话已在其他设备更新",
					Data: CloudSyncSessionConflictData{
						CanvasID:          canvasID,
						SessionID:         sessionID,
						ServerRevision:    existing.Revision,
						ServerContentHash: existing.ContentHash,
						ServerDeviceName:  existing.LastDeviceName,
						ServerUpdatedAt:   existing.UpdatedAt,
					},
				}
			}
		}

		if req.IsCurrent {
			if err := tx.Model(&model.CloudSyncCanvasSession{}).
				Where("team_id = ? AND user_id = ? AND canvas_id = ? AND session_id != ? AND is_current = ?",
					space.TeamID, userID, canvasID, sessionID, true).
				UpdateColumn("is_current", false).Error; err != nil {
				return err
			}
		}

		if !exists {
			row := model.CloudSyncCanvasSession{
				TeamID:         space.TeamID,
				UserID:         userID,
				CanvasID:       canvasID,
				SessionID:      sessionID,
				IsCurrent:      req.IsCurrent,
				Title:          title,
				TurnCount:      req.TurnCount,
				Revision:       1,
				ContentHash:    contentHash,
				PayloadJSON:    normalizedJSON,
				LastDeviceName: deviceName,
				CreatedAt:      nowUnix,
				UpdatedAt:      nowUnix,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = row
		} else {
			nextRev := existing.Revision + 1
			res := tx.Model(&model.CloudSyncCanvasSession{}).
				Where("id = ? AND revision = ?", existing.ID, existing.Revision).
				Updates(map[string]any{
					"is_current":       req.IsCurrent,
					"title":            title,
					"turn_count":       req.TurnCount,
					"revision":         nextRev,
					"content_hash":     contentHash,
					"payload_json":     normalizedJSON,
					"last_device_name": deviceName,
					"updated_at":       nowUnix,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return &CloudSyncError{
					HTTPStatus: http.StatusConflict,
					Code:       "sync_session_conflict",
					Message:    "云端助手会话存在并发更新，请重试",
					Data: CloudSyncSessionConflictData{
						CanvasID:          canvasID,
						SessionID:         sessionID,
						ServerRevision:    existing.Revision,
						ServerContentHash: existing.ContentHash,
						ServerDeviceName:  existing.LastDeviceName,
						ServerUpdatedAt:   existing.UpdatedAt,
					},
				}
			}
			saved = existing
			saved.IsCurrent = req.IsCurrent
			saved.Title = title
			saved.TurnCount = req.TurnCount
			saved.Revision = nextRev
			saved.ContentHash = contentHash
			saved.PayloadJSON = normalizedJSON
			saved.LastDeviceName = deviceName
			saved.UpdatedAt = nowUnix
		}

		// Keep at most cloudSyncMaxSessionsPerCanvas active sessions per (space, user, canvas),
		// pruning the oldest non-current sessions first.
		var sessionIDs []int64
		if err := tx.Model(&model.CloudSyncCanvasSession{}).
			Where("team_id = ? AND user_id = ? AND canvas_id = ?", space.TeamID, userID, canvasID).
			Order("is_current DESC, updated_at DESC, id DESC").
			Pluck("id", &sessionIDs).Error; err != nil {
			return err
		}
		if len(sessionIDs) > cloudSyncMaxSessionsPerCanvas {
			overflowIDs := sessionIDs[cloudSyncMaxSessionsPerCanvas:]
			if err := tx.Where("team_id = ? AND user_id = ? AND canvas_id = ? AND id IN ?",
				space.TeamID, userID, canvasID, overflowIDs).
				Delete(&model.CloudSyncCanvasSession{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "保存云端助手会话失败")
	}

	return &CloudSyncCanvasSessionItem{
		SessionID:      saved.SessionID,
		IsCurrent:      saved.IsCurrent,
		Title:          saved.Title,
		TurnCount:      saved.TurnCount,
		Revision:       saved.Revision,
		ContentHash:    saved.ContentHash,
		LastDeviceName: saved.LastDeviceName,
		CreatedAt:      saved.CreatedAt,
		UpdatedAt:      saved.UpdatedAt,
	}, nil
}

// DeleteCloudSyncCanvasSessionForSpace permanently removes one of the caller's
// own synced assistant sessions for a canvas.
func DeleteCloudSyncCanvasSessionForSpace(ctx context.Context, userID int, teamPublicID, canvasID, sessionID string) (*CloudSyncDeleteCanvasSessionResponse, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	canvasID = strings.TrimSpace(canvasID)
	sessionID = strings.TrimSpace(sessionID)
	if err := validateCloudSyncCanvasID(canvasID); err != nil {
		return nil, err
	}
	if err := validateCloudSyncSessionID(sessionID); err != nil {
		return nil, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}

	res := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND canvas_id = ? AND session_id = ?",
			space.TeamID, userID, canvasID, sessionID).
		Delete(&model.CloudSyncCanvasSession{})
	if res.Error != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "删除云端助手会话失败")
	}
	return &CloudSyncDeleteCanvasSessionResponse{
		CanvasID:  canvasID,
		SessionID: sessionID,
		Deleted:   res.RowsAffected > 0,
	}, nil
}
