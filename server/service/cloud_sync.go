package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
)

const (
	cloudSyncPendingWindowSeconds int64 = 3600 // 1 hour active reservation window
	cloudSyncMaxSweepPendingRows        = 50
	cloudSyncMaxBatchBlobs              = 200
	cloudSyncMaxCanvasResources         = 5000
	cloudSyncBlobQueryChunkSize         = 200
	cloudSyncMaxPayloadBytes            = 16 << 20 // 16 MiB
	cloudSyncMaxDrawingsBytes           = 8 << 20  // 8 MiB
	cloudSyncMaxManifestBytes           = 2 << 20  // 2 MiB
	cloudSyncMaxRevisions         int64 = 200
	cloudSyncDefaultCanvasLimit         = 100
	cloudSyncMaxCanvasLimit             = 500
	cloudSyncMaxTitleBytes              = 240
	cloudSyncMaxFolderIDBytes           = 80
	cloudSyncMaxFolderNameBytes         = 240
	cloudSyncMaxSummaryBytes            = 240
	cloudSyncMaxDeviceNameBytes         = 120
	cloudSyncMaxActorNameBytes          = 120
	cloudSyncDeleteSummary              = "移出云同步"
)

var (
	cloudSyncCanvasIDRegex         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
	cloudSyncNow                   = time.Now
	errCloudSyncConcurrentConflict = errors.New("cloud sync concurrent revision conflict")

	cloudSyncDisallowedMimeTypes = map[string]struct{}{
		"text/html":                {},
		"application/xhtml+xml":    {},
		"text/javascript":          {},
		"application/javascript":   {},
		"application/x-javascript": {},
		"text/ecmascript":          {},
		"application/ecmascript":   {},
	}
)

func SetCloudSyncNowForTest(fn func() time.Time) func() {
	prev := cloudSyncNow
	if fn == nil {
		cloudSyncNow = time.Now
	} else {
		cloudSyncNow = fn
	}
	return func() {
		cloudSyncNow = prev
	}
}

// CloudSyncError carries structured HTTP error semantics from the service layer
// to the Gin controller without leaking internal database or storage details.
type CloudSyncError struct {
	HTTPStatus    int
	Code          string
	Message       string
	Data          any
	MissingSHA256 []string
}

func (e *CloudSyncError) Error() string {
	return e.Code + ": " + e.Message
}

func newCloudSyncError(status int, code, message string) *CloudSyncError {
	return &CloudSyncError{HTTPStatus: status, Code: code, Message: message}
}

type CloudSyncConflictData struct {
	CanvasID          string `json:"canvas_id"`
	ServerRevision    int64  `json:"server_revision"`
	ServerContentHash string `json:"server_content_hash"`
	ServerEditorName  string `json:"server_editor_name"`
	ServerDeviceName  string `json:"server_device_name"`
	ServerUpdatedAt   int64  `json:"server_updated_at"`
}

type CloudSyncQuotaExceededData struct {
	QuotaBytes     int64 `json:"quota_bytes"`
	UsedBytes      int64 `json:"used_bytes"`
	PendingBytes   int64 `json:"pending_bytes"`
	RequestedBytes int64 `json:"requested_bytes"`
	RemainingBytes int64 `json:"remaining_bytes"`
}

type CloudSyncStatusResponse struct {
	Enabled                   bool                    `json:"enabled"`
	UserID                    int                     `json:"user_id"`
	Username                  string                  `json:"username"`
	SpaceType                 string                  `json:"space_type"`
	TeamID                    string                  `json:"team_id"`
	SpaceName                 string                  `json:"space_name"`
	Role                      string                  `json:"role"`
	PlanCode                  string                  `json:"plan_code"`
	PlanName                  string                  `json:"plan_name"`
	PlanStatus                string                  `json:"plan_status"`
	WebAccessEnabled          bool                    `json:"web_access_enabled"`
	MonthlyCloudExportMinutes int                     `json:"monthly_cloud_export_minutes"`
	QuotaBytes                int64                   `json:"quota_bytes"`
	UsedBytes                 int64                   `json:"used_bytes"`
	PendingBytes              int64                   `json:"pending_bytes"`
	RemainingBytes            int64                   `json:"remaining_bytes"`
	MemberStorageLimitBytes   int64                   `json:"member_storage_limit_bytes,omitempty"`
	MemberStorageUsedBytes    int64                   `json:"member_storage_used_bytes,omitempty"`
	MonthlyDownloadLimitBytes int64                   `json:"monthly_download_limit_bytes"`
	MonthlyDownloadUsedBytes  int64                   `json:"monthly_download_used_bytes"`
	UsageMonth                string                  `json:"usage_month"`
	CloudSyncSeatAssigned     bool                    `json:"cloud_sync_seat_assigned"`
	CanWrite                  bool                    `json:"can_write"`
	CanPurgeTrash             bool                    `json:"can_purge_trash"`
	MaxBlobBytes              int64                   `json:"max_blob_bytes"`
	BlobCount                 int64                   `json:"blob_count"`
	CanvasCount               int64                   `json:"canvas_count"`
	TrashCanvasCount          int64                   `json:"trash_canvas_count"`
	TrashRetentionHours       int                     `json:"trash_retention_hours"`
	ServerTime                int64                   `json:"server_time"`
	Spaces                    []CloudSyncSpaceSummary `json:"spaces"`
}

const cloudSyncCOSParallelLimit = 8

// runBoundedParallel executes fn(ctx, i) for i in [0, total) with at most limit
// concurrent goroutines, cancelling remaining work on the first error.
func runBoundedParallel(ctx context.Context, total, limit int, fn func(context.Context, int) error) error {
	if total <= 0 {
		return nil
	}
	if limit <= 1 || total == 1 {
		for i := 0; i < total; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(ctx, i); err != nil {
				return err
			}
		}
		return nil
	}
	g, runCtx := errgroup.WithContext(ctx)
	g.SetLimit(min(limit, total))
	for i := 0; i < total; i++ {
		if runCtx.Err() != nil {
			break
		}
		idx := i
		g.Go(func() error {
			if runCtx.Err() != nil {
				return nil
			}
			return fn(runCtx, idx)
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}

func ComputeCloudSyncContentHash(title, payloadJSON, drawingsJSON, resourceManifestJSON string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(title))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(payloadJSON))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(drawingsJSON))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(resourceManifestJSON))
	return hex.EncodeToString(h.Sum(nil))
}

func requireCloudSyncStoreAndUser(userID int) (CloudSyncBlobStore, CloudSyncConfig, error) {
	if userID <= 0 {
		return nil, CloudSyncConfig{}, newCloudSyncError(http.StatusUnauthorized, "unauthorized", "未登录或凭证无效")
	}
	store := GetCloudSyncBlobStore()
	cfg := GetCloudSyncConfig()
	if store == nil && GetGlobalCloudSyncCOSStore() == nil && GetGlobalCloudSyncR2Store() == nil {
		return nil, cfg, newCloudSyncError(http.StatusServiceUnavailable, "sync_disabled", "云同步服务尚未启用")
	}
	if cfg.EffectiveAccessMode() == CloudSyncAccessModeDisabled {
		return nil, cfg, newCloudSyncError(http.StatusServiceUnavailable, "sync_disabled", "云同步服务已暂停维护，请稍后再试")
	}
	if !cfg.IsUserAllowed(userID) {
		return nil, cfg, newCloudSyncError(http.StatusForbidden, "sync_beta_restricted", "云同步功能当前仅对内测用户开放")
	}
	if model.DB == nil {
		return nil, cfg, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "数据库服务暂不可用")
	}
	return store, cfg, nil
}

func newCloudSyncConflictError(canvasID string, existing *model.CloudSyncCanvas) *CloudSyncError {
	data := CloudSyncConflictData{CanvasID: canvasID}
	if existing != nil {
		data.ServerRevision = existing.CloudRevision
		data.ServerContentHash = existing.ContentHash
		data.ServerEditorName = existing.LastEditorName
		data.ServerDeviceName = existing.LastDeviceName
		data.ServerUpdatedAt = existing.UpdatedAt
	}
	return &CloudSyncError{
		HTTPStatus: http.StatusConflict,
		Code:       "sync_revision_conflict",
		Message:    "云端画布已有更新版本，请先同步最新内容",
		Data:       data,
	}
}

func newCloudSyncQuotaExceededError(quotaBytes, usedBytes, pendingBytes, requestedBytes int64) *CloudSyncError {
	remaining := quotaBytes - usedBytes - pendingBytes
	if remaining < 0 {
		remaining = 0
	}
	return &CloudSyncError{
		HTTPStatus: http.StatusRequestEntityTooLarge,
		Code:       "sync_quota_exceeded",
		Message:    "云同步存储空间不足",
		Data: CloudSyncQuotaExceededData{
			QuotaBytes:     quotaBytes,
			UsedBytes:      usedBytes,
			PendingBytes:   pendingBytes,
			RequestedBytes: requestedBytes,
			RemainingBytes: remaining,
		},
	}
}

func resolveCloudSyncActorName(userID int) string {
	if model.DB != nil {
		if user, err := model.GetUserById(userID, false); err == nil && user != nil {
			if name := strings.TrimSpace(user.DisplayName); name != "" {
				return truncateUTF8Bytes(name, cloudSyncMaxActorNameBytes)
			}
			if name := strings.TrimSpace(user.Username); name != "" {
				return truncateUTF8Bytes(name, cloudSyncMaxActorNameBytes)
			}
		}
	}
	return fmt.Sprintf("user-%d", userID)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func normalizeCloudSyncMimeType(raw string) (string, error) {
	mimeType := strings.TrimSpace(raw)
	if mimeType == "" {
		return "application/octet-stream", nil
	}
	if len(mimeType) > 120 {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "mime_type 长度超过限制")
	}
	for i := 0; i < len(mimeType); i++ {
		if mimeType[i] < 0x20 || mimeType[i] == 0x7f {
			return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "mime_type 包含非法字符")
		}
	}
	mediaType, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "mime_type 格式无效")
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" || len(mediaType) > 120 {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "mime_type 格式无效")
	}
	if _, forbidden := cloudSyncDisallowedMimeTypes[mediaType]; forbidden {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "不支持的 mime_type 类型")
	}
	return mediaType, nil
}

func normalizeCloudSyncSHA256List(raw []string) ([]string, error) {
	if len(raw) == 0 || len(raw) > cloudSyncMaxBatchBlobs {
		return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", fmt.Sprintf("sha256s 数量须在 1 到 %d 之间", cloudSyncMaxBatchBlobs))
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		normalized := strings.ToLower(strings.TrimSpace(s))
		if !cloudSyncSHA256Regex.MatchString(normalized) {
			return nil, newCloudSyncError(http.StatusBadRequest, "invalid_request", "无效的 sha256 摘要格式")
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out, nil
}

func validateCloudSyncCanvasID(canvasID string) error {
	if !cloudSyncCanvasIDRegex.MatchString(canvasID) {
		return newCloudSyncError(http.StatusBadRequest, "invalid_request", "canvas_id 格式无效")
	}
	return nil
}

func normalizeCloudSyncDrawings(rawDrawings []json.RawMessage, fallbackDrawingsJSON string) (string, error) {
	if rawDrawings != nil {
		for _, item := range rawDrawings {
			if !json.Valid(item) {
				return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "drawings 数组包含非法 JSON 项")
			}
		}
		if len(rawDrawings) == 0 {
			return "[]", nil
		}
		encoded, err := json.Marshal(rawDrawings)
		if err != nil {
			return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "drawings 序列化失败")
		}
		if len(encoded) > cloudSyncMaxDrawingsBytes {
			return "", newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", "画笔数据体积超过上限")
		}
		return string(encoded), nil
	}
	if strings.TrimSpace(fallbackDrawingsJSON) == "" {
		return "[]", nil
	}
	if len(fallbackDrawingsJSON) > cloudSyncMaxDrawingsBytes {
		return "", newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", "画笔数据体积超过上限")
	}
	if !json.Valid([]byte(fallbackDrawingsJSON)) {
		return "", newCloudSyncError(http.StatusBadRequest, "invalid_request", "drawings_json 必须为合法 JSON")
	}
	return fallbackDrawingsJSON, nil
}

func normalizeCloudSyncResources(rawResources []json.RawMessage, fallbackManifestJSON string) (string, []string, int, error) {
	items := rawResources
	if items == nil && strings.TrimSpace(fallbackManifestJSON) != "" {
		if len(fallbackManifestJSON) > cloudSyncMaxManifestBytes {
			return "", nil, 0, newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", "素材清单体积超过上限")
		}
		if err := json.Unmarshal([]byte(fallbackManifestJSON), &items); err != nil {
			return "", nil, 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "resource_manifest_json 必须为合法 JSON 数组")
		}
	}
	if len(items) == 0 {
		return "[]", nil, 0, nil
	}
	if len(items) > cloudSyncMaxCanvasResources {
		return "", nil, 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", fmt.Sprintf("单个画布关联素材数量不能超过 %d", cloudSyncMaxCanvasResources))
	}
	normalizedObjects := make([]map[string]any, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	uniqueSHAs := make([]string, 0, len(items))
	for _, rawItem := range items {
		var obj map[string]any
		if err := json.Unmarshal(rawItem, &obj); err != nil || obj == nil {
			return "", nil, 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "resources 数组项必须为合法 JSON 对象")
		}
		rawSHA, ok := obj["sha256"].(string)
		if !ok {
			return "", nil, 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "resources 数组项缺少合法的 sha256 字段")
		}
		sha := strings.ToLower(strings.TrimSpace(rawSHA))
		if !cloudSyncSHA256Regex.MatchString(sha) {
			return "", nil, 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "resources 数组项包含无效的 sha256")
		}
		obj["sha256"] = sha
		normalizedObjects = append(normalizedObjects, obj)
		if _, dup := seen[sha]; !dup {
			seen[sha] = struct{}{}
			uniqueSHAs = append(uniqueSHAs, sha)
		}
	}
	manifestBytes, err := json.Marshal(normalizedObjects)
	if err != nil {
		return "", nil, 0, newCloudSyncError(http.StatusBadRequest, "invalid_request", "素材清单序列化失败")
	}
	if len(manifestBytes) > cloudSyncMaxManifestBytes {
		return "", nil, 0, newCloudSyncError(http.StatusRequestEntityTooLarge, "sync_payload_too_large", "素材清单体积超过上限")
	}
	return string(manifestBytes), uniqueSHAs, len(normalizedObjects), nil
}

func findMissingReadyCloudSyncBlobsForSpace(db *gorm.DB, teamID, ownerUserID int, uniqueSHAs []string) ([]string, error) {
	if len(uniqueSHAs) == 0 {
		return nil, nil
	}
	found := make(map[string]struct{}, len(uniqueSHAs))
	for start := 0; start < len(uniqueSHAs); start += cloudSyncBlobQueryChunkSize {
		end := start + cloudSyncBlobQueryChunkSize
		if end > len(uniqueSHAs) {
			end = len(uniqueSHAs)
		}
		var rows []struct {
			SHA256 string `gorm:"column:sha256"`
		}
		if err := db.Model(&model.CloudSyncBlob{}).
			Select("sha256").
			Where("team_id = ? AND user_id = ? AND status = ? AND sha256 IN ?", teamID, ownerUserID, model.CloudSyncBlobStatusReady, uniqueSHAs[start:end]).
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			found[r.SHA256] = struct{}{}
		}
	}
	var missing []string
	for _, sha := range uniqueSHAs {
		if _, ok := found[sha]; !ok {
			missing = append(missing, sha)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

func rawJSONArrayOrEmpty(raw string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return json.RawMessage("[]")
	}
	return json.RawMessage(trimmed)
}

func GetCloudSyncStatus(ctx context.Context, userID int) (*CloudSyncStatusResponse, error) {
	return GetCloudSyncStatusForSpace(ctx, userID, "")
}

func GetCloudSyncStatusForSpace(ctx context.Context, userID int, teamPublicID string) (*CloudSyncStatusResponse, error) {
	if userID <= 0 {
		return nil, newCloudSyncError(http.StatusUnauthorized, "unauthorized", "未登录或凭证无效")
	}
	nowTime := cloudSyncNow()
	now := nowTime.Unix()
	cfg := GetCloudSyncConfig()
	username := resolveCloudSyncActorName(userID)
	usageMonth := model.BeefTVBillingMonthCST(nowTime)
	trashRetentionHours := int((cfg.TrashRetentionSeconds + 3599) / 3600)
	if trashRetentionHours <= 0 {
		trashRetentionHours = 1
	}
	market := CloudSyncMarketFromContext(ctx)
	if !IsCloudSyncEnabled() || !cfg.IsUserAllowed(userID) {
		return &CloudSyncStatusResponse{
			Enabled:                   false,
			UserID:                    userID,
			Username:                  username,
			SpaceType:                 CloudSyncSpaceTypePersonal,
			TeamID:                    "",
			SpaceName:                 LocalizeSpaceNameForMarket(market, "个人空间"),
			Role:                      model.BeefTVTeamRoleOwner,
			PlanCode:                  model.BeefTVPlanFree,
			PlanName:                  LocalizePlanNameForMarket(market, model.BeefTVPlanFree, "Free 免费版"),
			PlanStatus:                model.BeefTVMembershipStatusActive,
			WebAccessEnabled:          false,
			MonthlyCloudExportMinutes: 0,
			QuotaBytes:                cfg.DefaultQuotaBytes,
			UsedBytes:                 0,
			PendingBytes:              0,
			RemainingBytes:            cfg.DefaultQuotaBytes,
			MonthlyDownloadLimitBytes: cfg.DefaultMonthlyDownloadBytes,
			MonthlyDownloadUsedBytes:  0,
			UsageMonth:                usageMonth,
			CanWrite:                  false,
			CanPurgeTrash:             false,
			MaxBlobBytes:              cfg.MaxBlobBytes,
			BlobCount:                 0,
			CanvasCount:               0,
			TrashCanvasCount:          0,
			TrashRetentionHours:       trashRetentionHours,
			ServerTime:                now,
			Spaces:                    []CloudSyncSpaceSummary{},
		}, nil
	}
	if model.DB == nil {
		return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "数据库服务暂不可用")
	}
	space, err := resolveCloudSyncSpaceForStatus(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return nil, err
	}
	db := model.DB.WithContext(ctx)
	var usedBytes, blobCount, pendingBytes, memberUsedBytes, dlUsedBytes, canvasCount, trashCanvasCount int64
	canReadSpaceStats := space.TeamID <= 0 ||
		(space.PlanStatus != model.BeefTVMembershipStatusNone &&
			(space.CloudSyncSeatAssigned || space.Role == model.BeefTVTeamRoleOwner || space.Role == model.BeefTVTeamRoleAdmin))
	if canReadSpaceStats {
		usedBytes, blobCount, err = sumCloudSyncSpaceReadyBytes(db, space.TeamID, space.OwnerUserID)
		if err != nil {
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步状态失败")
		}
		pendingBytes, err = sumCloudSyncSpaceActivePendingBytes(db, space.TeamID, space.OwnerUserID, now-cloudSyncPendingWindowSeconds, nil)
		if err != nil {
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步状态失败")
		}
		if space.TeamID > 0 && space.MemberStorageLimitBytes > 0 {
			memberUsedBytes, _ = sumCloudSyncMemberTeamReadyBytes(db, space.TeamID, userID)
		}
		dlUsedBytes, _, err = getCloudSyncMonthlyDownloadUsage(db, space.ScopeType, space.ScopeID, space.UsageMonth)
		if err != nil {
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步状态失败")
		}
		if err := db.Model(&model.CloudSyncCanvas{}).
			Where("team_id = ? AND user_id = ? AND deleted = ?", space.TeamID, space.OwnerUserID, false).
			Count(&canvasCount).Error; err != nil {
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步状态失败")
		}
		if err := db.Model(&model.CloudSyncCanvas{}).
			Where("team_id = ? AND user_id = ? AND deleted = ?", space.TeamID, space.OwnerUserID, true).
			Count(&trashCanvasCount).Error; err != nil {
			return nil, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询云同步状态失败")
		}
	}
	remaining := space.StorageLimitBytes - usedBytes - pendingBytes
	if remaining < 0 {
		remaining = 0
	}
	spaces, _ := listCloudSyncUserSpaces(ctx, userID, cfg)
	if spaces == nil {
		spaces = []CloudSyncSpaceSummary{}
	}
	spaceName := LocalizeSpaceNameForMarket(market, "个人空间")
	if space.TeamID > 0 {
		spaceName = space.TeamName
	}
	return &CloudSyncStatusResponse{
		Enabled:                   true,
		UserID:                    userID,
		Username:                  username,
		SpaceType:                 space.SpaceType,
		TeamID:                    space.TeamPublicID,
		SpaceName:                 spaceName,
		Role:                      space.Role,
		PlanCode:                  space.PlanCode,
		PlanName:                  LocalizePlanNameForMarket(market, space.PlanCode, space.PlanName),
		PlanStatus:                space.PlanStatus,
		WebAccessEnabled:          space.WebAccessEnabled,
		MonthlyCloudExportMinutes: space.MonthlyCloudExportMinutes,
		QuotaBytes:                space.StorageLimitBytes,
		UsedBytes:                 usedBytes,
		PendingBytes:              pendingBytes,
		RemainingBytes:            remaining,
		MemberStorageLimitBytes:   space.MemberStorageLimitBytes,
		MemberStorageUsedBytes:    memberUsedBytes,
		MonthlyDownloadLimitBytes: space.MonthlyDownloadLimitBytes,
		MonthlyDownloadUsedBytes:  dlUsedBytes,
		UsageMonth:                space.UsageMonth,
		CloudSyncSeatAssigned:     space.CloudSyncSeatAssigned,
		CanWrite:                  space.CanWrite,
		CanPurgeTrash:             space.CanPurgeTrash,
		MaxBlobBytes:              cfg.MaxBlobBytes,
		BlobCount:                 blobCount,
		CanvasCount:               canvasCount,
		TrashCanvasCount:          trashCanvasCount,
		TrashRetentionHours:       trashRetentionHours,
		ServerTime:                now,
		Spaces:                    spaces,
	}, nil
}
