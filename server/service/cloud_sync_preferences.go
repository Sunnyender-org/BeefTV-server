package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	cloudSyncMaxPreferencesBytes = 512 << 10 // 512 KiB
)

type CloudSyncPreferencesResponse struct {
	Exists         bool            `json:"exists"`
	Revision       int64           `json:"revision"`
	ContentHash    string          `json:"content_hash"`
	Preferences    json.RawMessage `json:"preferences,omitempty"`
	LastDeviceName string          `json:"last_device_name"`
	UpdatedAt      int64           `json:"updated_at"`
}

type CloudSyncPutPreferencesRequest struct {
	BaseRevision int64           `json:"base_revision"`
	Force        bool            `json:"force,omitempty"`
	Preferences  json.RawMessage `json:"preferences"`
	DeviceName   string          `json:"device_name"`
}

type CloudSyncPreferencesConflictData struct {
	ServerRevision    int64  `json:"server_revision"`
	ServerContentHash string `json:"server_content_hash"`
	ServerDeviceName  string `json:"server_device_name"`
	ServerUpdatedAt   int64  `json:"server_updated_at"`
}

func normalizeCloudSyncJSONObject(raw json.RawMessage, maxBytes int, emptyMsg, invalidMsg, tooLargeMsg string) (compactJSON string, canonicalHash string, err error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", "", newCloudSyncError(http.StatusBadRequest, "invalid_request", emptyMsg)
	}
	if len(trimmed) > maxBytes {
		return "", "", newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", tooLargeMsg)
	}
	if trimmed[0] != '{' {
		return "", "", newCloudSyncError(http.StatusBadRequest, "invalid_request", invalidMsg)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", "", newCloudSyncError(http.StatusBadRequest, "invalid_request", invalidMsg)
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(compact.Bytes()))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return "", "", newCloudSyncError(http.StatusBadRequest, "invalid_request", invalidMsg)
	}
	var canonicalBuf bytes.Buffer
	enc := json.NewEncoder(&canonicalBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return "", "", newCloudSyncError(http.StatusBadRequest, "invalid_request", invalidMsg)
	}
	canonicalBytes := bytes.TrimSuffix(canonicalBuf.Bytes(), []byte{'\n'})
	if len(canonicalBytes) > maxBytes {
		return "", "", newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", tooLargeMsg)
	}
	sum := sha256.Sum256(canonicalBytes)
	return string(canonicalBytes), hex.EncodeToString(sum[:]), nil
}

// GetCloudSyncPreferences returns the caller's personal synced client UX
// preferences and assistant personalization. Always scoped strictly to userID.
func GetCloudSyncPreferences(ctx context.Context, userID int) (*CloudSyncPreferencesResponse, error) {
	if _, _, err := requireCloudSyncStoreAndUser(userID); err != nil {
		return nil, err
	}
	var row model.CloudSyncUserPreferences
	err := model.DB.WithContext(ctx).Where("user_id = ?", userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &CloudSyncPreferencesResponse{Exists: false}, nil
	}
	if err != nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "读取云端偏好设置失败")
	}
	return &CloudSyncPreferencesResponse{
		Exists:         true,
		Revision:       row.Revision,
		ContentHash:    row.ContentHash,
		Preferences:    json.RawMessage(row.PreferencesJSON),
		LastDeviceName: row.LastDeviceName,
		UpdatedAt:      row.UpdatedAt,
	}, nil
}

// PutCloudSyncPreferences saves the caller's personal allowlisted client
// preferences with optimistic revision locking (unless Force is true).
func PutCloudSyncPreferences(ctx context.Context, userID int, req CloudSyncPutPreferencesRequest) (*CloudSyncPreferencesResponse, error) {
	_, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return nil, err
	}
	if req.BaseRevision < 0 {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "base_revision 不能为负数")
	}
	normalizedJSON, contentHash, err := normalizeCloudSyncJSONObject(
		req.Preferences,
		cloudSyncMaxPreferencesBytes,
		"偏好设置内容不能为空",
		"偏好设置必须为合法 JSON 对象",
		"偏好设置体积超过 512 KB 上限",
	)
	if err != nil {
		return nil, err
	}
	deviceName := truncateUTF8Bytes(strings.TrimSpace(req.DeviceName), cloudSyncMaxDeviceNameBytes)

	space, err := resolveCloudSyncSpace(ctx, userID, "", cfg)
	if err != nil {
		return nil, err
	}
	if err := space.requireWriteAccess(); err != nil {
		return nil, err
	}

	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	nowUnix := cloudSyncNow().Unix()
	var saved model.CloudSyncUserPreferences
	txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}
		var existing model.CloudSyncUserPreferences
		findErr := tx.Where("user_id = ?", userID).First(&existing).Error
		exists := true
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			exists = false
		} else if findErr != nil {
			return findErr
		}

		if exists && existing.ContentHash == contentHash {
			saved = existing
			return nil
		}

		if !req.Force {
			if !exists && req.BaseRevision != 0 {
				return &CloudSyncError{
					HTTPStatus: http.StatusConflict,
					Code:       "sync_preferences_conflict",
					Message:    "云端尚无偏好设置记录，请刷新后重试",
					Data:       CloudSyncPreferencesConflictData{ServerRevision: 0},
				}
			}
			if exists && req.BaseRevision != existing.Revision {
				return &CloudSyncError{
					HTTPStatus: http.StatusConflict,
					Code:       "sync_preferences_conflict",
					Message:    "云端偏好设置已在其他设备更新，请先拉取最新偏好或确认覆盖",
					Data: CloudSyncPreferencesConflictData{
						ServerRevision:    existing.Revision,
						ServerContentHash: existing.ContentHash,
						ServerDeviceName:  existing.LastDeviceName,
						ServerUpdatedAt:   existing.UpdatedAt,
					},
				}
			}
		}

		if !exists {
			row := model.CloudSyncUserPreferences{
				UserID:          userID,
				Revision:        1,
				ContentHash:     contentHash,
				PreferencesJSON: normalizedJSON,
				LastDeviceName:  deviceName,
				UpdatedAt:       nowUnix,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			saved = row
			return nil
		}

		nextRev := existing.Revision + 1
		res := tx.Model(&model.CloudSyncUserPreferences{}).
			Where("user_id = ? AND revision = ?", userID, existing.Revision).
			Updates(map[string]any{
				"revision":         nextRev,
				"content_hash":     contentHash,
				"preferences_json": normalizedJSON,
				"last_device_name": deviceName,
				"updated_at":       nowUnix,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return &CloudSyncError{
				HTTPStatus: http.StatusConflict,
				Code:       "sync_preferences_conflict",
				Message:    "云端偏好设置存在并发更新，请重试",
				Data: CloudSyncPreferencesConflictData{
					ServerRevision:    existing.Revision,
					ServerContentHash: existing.ContentHash,
					ServerDeviceName:  existing.LastDeviceName,
					ServerUpdatedAt:   existing.UpdatedAt,
				},
			}
		}
		saved = model.CloudSyncUserPreferences{
			UserID:          userID,
			Revision:        nextRev,
			ContentHash:     contentHash,
			PreferencesJSON: normalizedJSON,
			LastDeviceName:  deviceName,
			UpdatedAt:       nowUnix,
		}
		return nil
	})
	if txErr != nil {
		var syncErr *CloudSyncError
		if errors.As(txErr, &syncErr) {
			return nil, syncErr
		}
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "保存云端偏好设置失败")
	}

	return &CloudSyncPreferencesResponse{
		Exists:         true,
		Revision:       saved.Revision,
		ContentHash:    saved.ContentHash,
		Preferences:    json.RawMessage(saved.PreferencesJSON),
		LastDeviceName: saved.LastDeviceName,
		UpdatedAt:      saved.UpdatedAt,
	}, nil
}
