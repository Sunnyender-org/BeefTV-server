package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CloudSyncSpaceTypePersonal = "personal"
	CloudSyncSpaceTypeTeam     = "team"
)

type cloudSyncSpaceKey struct {
	TeamID      int
	OwnerUserID int
}

var (
	cloudSyncSQLiteSpaceLocksMu sync.Mutex
	cloudSyncSQLiteSpaceLocks   = map[cloudSyncSpaceKey]*sync.Mutex{}
)

// cloudSyncSpaceContext holds the resolved ownership, membership tier, storage
// ceiling, per-member sub-cap, and monthly download ceiling for one request.
type cloudSyncSpaceContext struct {
	TeamID                    int
	TeamPublicID              string
	TeamName                  string
	OwnerUserID               int // userID when personal (TeamID == 0), 0 when team (TeamID > 0)
	CallerUserID              int
	SpaceType                 string // "personal" or "team"
	ScopeType                 string // "user" or "team"
	ScopeID                   int    // userID or teamID
	Role                      string // "owner", "admin", "member"
	PlanCode                  string
	PlanName                  string
	PlanStatus                string
	WebAccessEnabled          bool
	MonthlyCloudExportMinutes int
	PeriodEnd                 int64
	StorageLimitBytes         int64
	HasCustomStorageOverride  bool
	MemberStorageLimitBytes   int64 // >0 enforces per-member sub-cap inside team pool
	MonthlyDownloadLimitBytes int64
	VersionHistoryDays        int
	UsageMonth                string
	CloudSyncSeatAssigned     bool
	CanWrite                  bool
	CanPurgeTrash             bool
}

func (s cloudSyncSpaceContext) key() cloudSyncSpaceKey {
	return cloudSyncSpaceKey{TeamID: s.TeamID, OwnerUserID: s.OwnerUserID}
}

func (s cloudSyncSpaceContext) objectPrefix() string {
	return expectedCloudSyncObjectPrefix(s.TeamID, s.OwnerUserID)
}

func (s cloudSyncSpaceContext) buildObjectKey(sha256Hex string) (string, error) {
	return BuildCloudSyncBlobObjectKeyForSpace(s.TeamID, s.OwnerUserID, sha256Hex)
}

func (s cloudSyncSpaceContext) requireReadAccess() error {
	if s.TeamID <= 0 {
		return nil
	}
	if s.PlanStatus == model.BeefTVMembershipStatusNone {
		return newCloudSyncError(http.StatusForbidden, "sync_team_cloud_not_activated", "该团队暂未开通团队云空间（Studio），不影响团队共享算力池使用")
	}
	if !s.CloudSyncSeatAssigned {
		return newCloudSyncError(http.StatusForbidden, "sync_team_seat_unassigned", "你尚未获分配该团队的云同步席位，请联系团队管理员在「团队」页分配席位")
	}
	return nil
}

func (s cloudSyncSpaceContext) requireWriteAccess() error {
	if err := s.requireReadAccess(); err != nil {
		return err
	}
	if s.CanWrite {
		return nil
	}
	if s.TeamID > 0 {
		if s.PlanStatus == model.BeefTVMembershipStatusGrace {
			return newCloudSyncError(http.StatusPaymentRequired, "sync_membership_expired", "团队云空间套餐已进入宽限期，当前仅支持拉取备份，请续费后再上传新内容")
		}
		return newCloudSyncError(http.StatusPaymentRequired, "sync_membership_expired", "团队云空间套餐已到期，当前仅支持拉取备份，请续费后再上传新内容")
	}
	return newCloudSyncError(http.StatusPaymentRequired, "sync_membership_expired", "当前套餐暂不支持写入云端，请续费后再试")
}

// CloudSyncSpaceSummary is returned in /status.spaces so the desktop client can
// render a zero-clutter segmented switcher whenever a user belongs to >=1 team.
type CloudSyncSpaceSummary struct {
	SpaceType                 string `json:"space_type"`
	TeamID                    string `json:"team_id"`
	Name                      string `json:"name"`
	Role                      string `json:"role"`
	PlanCode                  string `json:"plan_code"`
	PlanName                  string `json:"plan_name"`
	PlanStatus                string `json:"plan_status"`
	WebAccessEnabled          bool   `json:"web_access_enabled"`
	MonthlyCloudExportMinutes int    `json:"monthly_cloud_export_minutes"`
	QuotaBytes                int64  `json:"quota_bytes"`
	UsedBytes                 int64  `json:"used_bytes"`
	MemberStorageLimitBytes   int64  `json:"member_storage_limit_bytes,omitempty"`
	MemberStorageUsedBytes    int64  `json:"member_storage_used_bytes,omitempty"`
	MonthlyDownloadLimitBytes int64  `json:"monthly_download_limit_bytes"`
	MonthlyDownloadUsedBytes  int64  `json:"monthly_download_used_bytes"`
	CanvasCount               int64  `json:"canvas_count"`
	CloudSyncSeatAssigned     bool   `json:"cloud_sync_seat_assigned"`
	CanWrite                  bool   `json:"can_write"`
	CanPurgeTrash             bool   `json:"can_purge_trash"`
}

// CloudSyncDownloadQuotaExceededData is returned with HTTP 429 when a space
// reaches its monthly presigned download traffic cap.
type CloudSyncDownloadQuotaExceededData struct {
	MonthlyLimitBytes int64  `json:"monthly_limit_bytes"`
	UsedBytes         int64  `json:"used_bytes"`
	RequestedBytes    int64  `json:"requested_bytes"`
	RemainingBytes    int64  `json:"remaining_bytes"`
	UsageMonth        string `json:"usage_month"`
	PlanCode          string `json:"plan_code"`
	SpaceType         string `json:"space_type"`
}

func newCloudSyncDownloadQuotaExceededError(space cloudSyncSpaceContext, usedBytes, requestedBytes int64) *CloudSyncError {
	remaining := space.MonthlyDownloadLimitBytes - usedBytes
	if remaining < 0 {
		remaining = 0
	}
	msg := "本月云端下载流量已达上限，可升级会员或等待下月 1 日自动重置"
	if space.TeamID > 0 {
		msg = "团队本月云端下载流量已达上限，请等待下月 1 日自动重置或联系管理员扩容"
	}
	return &CloudSyncError{
		HTTPStatus: http.StatusTooManyRequests,
		Code:       "sync_download_quota_exceeded",
		Message:    msg,
		Data: CloudSyncDownloadQuotaExceededData{
			MonthlyLimitBytes: space.MonthlyDownloadLimitBytes,
			UsedBytes:         usedBytes,
			RequestedBytes:    requestedBytes,
			RemainingBytes:    remaining,
			UsageMonth:        space.UsageMonth,
			PlanCode:          space.PlanCode,
			SpaceType:         space.SpaceType,
		},
	}
}

func newCloudSyncMemberStorageExceededError(limitBytes, usedBytes, pendingBytes, requestedBytes int64) *CloudSyncError {
	remaining := limitBytes - usedBytes - pendingBytes
	if remaining < 0 {
		remaining = 0
	}
	return &CloudSyncError{
		HTTPStatus: http.StatusRequestEntityTooLarge,
		Code:       "sync_member_storage_quota_exceeded",
		Message:    "你在当前团队的个人存储上限已满，请联系团队管理员调额",
		Data: CloudSyncQuotaExceededData{
			QuotaBytes:     limitBytes,
			UsedBytes:      usedBytes,
			PendingBytes:   pendingBytes,
			RequestedBytes: requestedBytes,
			RemainingBytes: remaining,
		},
	}
}

func acquireCloudSyncSpaceSQLiteLock(space cloudSyncSpaceContext) func() {
	if !common.UsingSQLite {
		return func() {}
	}
	k := space.key()
	cloudSyncSQLiteSpaceLocksMu.Lock()
	mu, ok := cloudSyncSQLiteSpaceLocks[k]
	if !ok {
		mu = &sync.Mutex{}
		cloudSyncSQLiteSpaceLocks[k] = mu
	}
	cloudSyncSQLiteSpaceLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func lockCloudSyncSpaceQuota(tx *gorm.DB, space cloudSyncSpaceContext) error {
	if common.UsingSQLite {
		return nil
	}
	if space.TeamID > 0 {
		var team model.BeefTVTeam
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", space.TeamID).First(&team).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	var user model.User
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", space.OwnerUserID).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	return err
}

func resolvePersonalSpaceContext(db *gorm.DB, userID int, nowTime time.Time, cfg CloudSyncConfig) (cloudSyncSpaceContext, error) {
	nowUnix := nowTime.Unix()
	usageMonth := model.BeefTVBillingMonthCST(nowTime)
	space := cloudSyncSpaceContext{
		TeamID:                    0,
		OwnerUserID:               userID,
		CallerUserID:              userID,
		SpaceType:                 CloudSyncSpaceTypePersonal,
		ScopeType:                 model.CloudSyncScopeTypeUser,
		ScopeID:                   userID,
		Role:                      model.BeefTVTeamRoleOwner,
		PlanCode:                  model.BeefTVPlanFree,
		PlanName:                  "Free 免费版",
		PlanStatus:                model.BeefTVMembershipStatusActive,
		StorageLimitBytes:         cfg.DefaultQuotaBytes,
		MonthlyDownloadLimitBytes: cfg.DefaultMonthlyDownloadBytes,
		VersionHistoryDays:        7,
		UsageMonth:                usageMonth,
		CloudSyncSeatAssigned:     true,
		CanWrite:                  true,
		CanPurgeTrash:             true,
	}

	if db != nil && db.Migrator().HasTable(&model.BeefTVMembership{}) && db.Migrator().HasTable(&model.BeefTVMembershipPlan{}) {
		// Check whether free plan or paid personal membership exists in DB;
		// unseeded minimal test DBs fall back cleanly to cfg.DefaultQuotaBytes.
		var paidCount int64
		_ = db.Model(&model.BeefTVMembership{}).
			Where("owner_type = ? AND owner_id = ? AND status NOT IN ?",
				model.BeefTVMembershipOwnerUser, userID,
				[]string{model.BeefTVMembershipStatusCanceled, model.BeefTVMembershipStatusSuperseded}).
			Count(&paidCount).Error
		_, freePlanErr := model.GetBeefTVMembershipPlanByCodeWithDB(db, model.BeefTVPlanFree)
		if paidCount > 0 || freePlanErr == nil {
			eff, err := model.ResolveEffectiveUserMembershipWithDB(db, userID, nowUnix)
			if err != nil {
				return space, err
			}
			if eff != nil {
				space.PlanCode = eff.PlanCode
				space.PlanName = eff.PlanName
				space.PlanStatus = eff.Status
				space.PeriodEnd = eff.CurrentPeriodEnd
				space.WebAccessEnabled = model.IsWebEditionEntitled(eff)
				if space.WebAccessEnabled {
					space.MonthlyCloudExportMinutes = eff.MonthlyCloudExportMinutes
				}
				if eff.StorageLimitBytes > 0 {
					space.StorageLimitBytes = eff.StorageLimitBytes
				}
				if eff.MonthlyDownloadBytes > 0 {
					space.MonthlyDownloadLimitBytes = eff.MonthlyDownloadBytes
				}
				if eff.VersionHistoryDays > 0 {
					space.VersionHistoryDays = eff.VersionHistoryDays
				}
			}
		}
	}

	if db != nil && db.Migrator().HasTable(&model.CloudSyncUserOverride{}) {
		override, err := model.GetCloudSyncUserOverrideWithDB(db, userID)
		if err != nil {
			return space, err
		}
		if override != nil && override.CustomStorageLimitBytes > 0 {
			space.StorageLimitBytes = override.CustomStorageLimitBytes
			space.HasCustomStorageOverride = true
		}
	}
	return space, nil
}

func resolveTeamSpaceContext(db *gorm.DB, userID int, teamPublicID string, nowTime time.Time) (cloudSyncSpaceContext, error) {
	pubID := strings.TrimSpace(teamPublicID)
	if db == nil || !db.Migrator().HasTable(&model.BeefTVTeam{}) {
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusNotFound, "sync_team_not_found", "目标团队空间不存在")
	}
	var team model.BeefTVTeam
	if err := db.Where("public_id = ?", pubID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusNotFound, "sync_team_not_found", "目标团队空间不存在")
		}
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询团队空间失败")
	}
	if team.Status != model.BeefTVTeamStatusActive {
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusForbidden, "sync_team_inactive", "该团队空间已停用")
	}
	var member model.BeefTVTeamMember
	if err := db.Where("team_id = ? AND user_id = ?", team.ID, userID).First(&member).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusForbidden, "sync_team_access_denied", "你不是该团队的有效成员")
		}
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "校验团队成员身份失败")
	}
	switch member.Status {
	case model.BeefTVTeamMemberStatusActive:
	case model.BeefTVTeamMemberStatusFrozen:
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusForbidden, "sync_team_member_frozen", model.ErrBeefTVTeamMemberFrozen.Error())
	default:
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusForbidden, "sync_team_access_denied", "你不是该团队的有效成员")
	}

	effPlan, err := model.ResolveEffectiveTeamMembershipWithDB(db, team.ID, nowTime.Unix())
	if err != nil {
		return cloudSyncSpaceContext{}, newCloudSyncError(http.StatusInternalServerError, "sync_internal_error", "查询团队云空间套餐失败")
	}
	storageLimit := int64(0)
	dlLimit := int64(0)
	versionHistoryDays := 0
	planCode := model.BeefTVPlanStudio
	planName := "未开通团队云空间"
	planStatus := model.BeefTVMembershipStatusNone
	webAccessEnabled := false
	monthlyCloudExportMinutes := 0
	var periodEnd int64
	if effPlan != nil {
		planCode = effPlan.PlanCode
		planName = effPlan.PlanName
		planStatus = effPlan.Status
		periodEnd = effPlan.CurrentPeriodEnd
		if planStatus != model.BeefTVMembershipStatusNone {
			storageLimit = effPlan.StorageLimitBytes
			dlLimit = effPlan.MonthlyDownloadBytes
			versionHistoryDays = effPlan.VersionHistoryDays
			if member.CloudSyncEnabled {
				webAccessEnabled = model.IsWebEditionEntitled(effPlan)
				if webAccessEnabled {
					monthlyCloudExportMinutes = effPlan.MonthlyCloudExportMinutes
				}
			}
		}
	}
	hasOverride := false
	if team.CustomStorageLimitBytes > 0 && planStatus != model.BeefTVMembershipStatusNone {
		storageLimit = team.CustomStorageLimitBytes
		hasOverride = true
	}

	canPurge := planStatus != model.BeefTVMembershipStatusNone && (member.Role == model.BeefTVTeamRoleOwner || member.Role == model.BeefTVTeamRoleAdmin)
	return cloudSyncSpaceContext{
		TeamID:                    team.ID,
		TeamPublicID:              team.PublicID,
		TeamName:                  team.Name,
		OwnerUserID:               0,
		CallerUserID:              userID,
		SpaceType:                 CloudSyncSpaceTypeTeam,
		ScopeType:                 model.CloudSyncScopeTypeTeam,
		ScopeID:                   team.ID,
		Role:                      member.Role,
		PlanCode:                  planCode,
		PlanName:                  planName,
		PlanStatus:                planStatus,
		WebAccessEnabled:          webAccessEnabled,
		MonthlyCloudExportMinutes: monthlyCloudExportMinutes,
		PeriodEnd:                 periodEnd,
		StorageLimitBytes:         storageLimit,
		HasCustomStorageOverride:  hasOverride,
		MemberStorageLimitBytes:   member.StorageLimitBytes,
		MonthlyDownloadLimitBytes: dlLimit,
		VersionHistoryDays:        versionHistoryDays,
		UsageMonth:                model.BeefTVBillingMonthCST(nowTime),
		CloudSyncSeatAssigned:     member.CloudSyncEnabled,
		CanWrite:                  planStatus == model.BeefTVMembershipStatusActive && member.CloudSyncEnabled,
		CanPurgeTrash:             canPurge,
	}, nil
}

func resolveCloudSyncSpaceForStatus(ctx context.Context, userID int, teamPublicID string, cfg CloudSyncConfig) (cloudSyncSpaceContext, error) {
	db := model.DB.WithContext(ctx)
	nowTime := cloudSyncNow()
	trimmedTeam := strings.TrimSpace(teamPublicID)
	if trimmedTeam == "" {
		return resolvePersonalSpaceContext(db, userID, nowTime, cfg)
	}
	return resolveTeamSpaceContext(db, userID, trimmedTeam, nowTime)
}

func resolveCloudSyncSpace(ctx context.Context, userID int, teamPublicID string, cfg CloudSyncConfig) (cloudSyncSpaceContext, error) {
	space, err := resolveCloudSyncSpaceForStatus(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return cloudSyncSpaceContext{}, err
	}
	if err := space.requireReadAccess(); err != nil {
		return cloudSyncSpaceContext{}, err
	}
	return space, nil
}

func sumCloudSyncSpaceReadyBytes(db *gorm.DB, teamID, ownerUserID int) (int64, int64, error) {
	var agg struct {
		TotalBytes int64 `gorm:"column:total_bytes"`
		TotalCount int64 `gorm:"column:total_count"`
	}
	err := db.Model(&model.CloudSyncBlob{}).
		Select("COALESCE(SUM(size_bytes), 0) AS total_bytes, COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS total_count", model.CloudSyncBlobStatusReady).
		Where("team_id = ? AND user_id = ? AND status IN ?", teamID, ownerUserID, []string{model.CloudSyncBlobStatusReady, model.CloudSyncBlobStatusDeleting}).
		Scan(&agg).Error
	return agg.TotalBytes, agg.TotalCount, err
}

func sumCloudSyncSpaceActivePendingBytes(db *gorm.DB, teamID, ownerUserID int, cutoff int64, excludeSHA256s []string) (int64, error) {
	var agg struct {
		TotalBytes int64 `gorm:"column:total_bytes"`
	}
	q := db.Model(&model.CloudSyncBlob{}).
		Select("COALESCE(SUM(size_bytes), 0) AS total_bytes").
		Where("team_id = ? AND user_id = ? AND status = ? AND created_at >= ?", teamID, ownerUserID, model.CloudSyncBlobStatusPending, cutoff)
	if len(excludeSHA256s) > 0 {
		q = q.Where("sha256 NOT IN ?", excludeSHA256s)
	}
	err := q.Scan(&agg).Error
	return agg.TotalBytes, err
}

func sumCloudSyncMemberTeamReadyBytes(db *gorm.DB, teamID, uploaderUserID int) (int64, error) {
	if teamID <= 0 || uploaderUserID <= 0 {
		return 0, nil
	}
	var agg struct {
		TotalBytes int64 `gorm:"column:total_bytes"`
	}
	err := db.Model(&model.CloudSyncBlob{}).
		Select("COALESCE(SUM(size_bytes), 0) AS total_bytes").
		Where("team_id = ? AND uploader_user_id = ? AND status IN ?", teamID, uploaderUserID, []string{model.CloudSyncBlobStatusReady, model.CloudSyncBlobStatusDeleting}).
		Scan(&agg).Error
	return agg.TotalBytes, err
}

func sumCloudSyncMemberTeamActivePendingBytes(db *gorm.DB, teamID, uploaderUserID int, cutoff int64, excludeSHA256s []string) (int64, error) {
	if teamID <= 0 || uploaderUserID <= 0 {
		return 0, nil
	}
	var agg struct {
		TotalBytes int64 `gorm:"column:total_bytes"`
	}
	q := db.Model(&model.CloudSyncBlob{}).
		Select("COALESCE(SUM(size_bytes), 0) AS total_bytes").
		Where("team_id = ? AND uploader_user_id = ? AND status = ? AND created_at >= ?", teamID, uploaderUserID, model.CloudSyncBlobStatusPending, cutoff)
	if len(excludeSHA256s) > 0 {
		q = q.Where("sha256 NOT IN ?", excludeSHA256s)
	}
	err := q.Scan(&agg).Error
	return agg.TotalBytes, err
}

func sumCloudSyncSpaceActiveCanvasJSONBytes(db *gorm.DB, teamID, ownerUserID int, excludeCanvasID string) (int64, error) {
	var agg struct {
		TotalBytes int64 `gorm:"column:total_bytes"`
	}
	expr := "COALESCE(SUM(OCTET_LENGTH(payload_json) + OCTET_LENGTH(drawings_json) + OCTET_LENGTH(resource_manifest_json)), 0) AS total_bytes"
	if common.UsingSQLite {
		expr = "COALESCE(SUM(LENGTH(CAST(payload_json AS BLOB)) + LENGTH(CAST(drawings_json AS BLOB)) + LENGTH(CAST(resource_manifest_json AS BLOB))), 0) AS total_bytes"
	}
	q := db.Model(&model.CloudSyncCanvas{}).
		Select(expr).
		Where("team_id = ? AND user_id = ? AND deleted = ?", teamID, ownerUserID, false)
	if excludeCanvasID != "" {
		q = q.Where("canvas_id != ?", excludeCanvasID)
	}
	err := q.Scan(&agg).Error
	return agg.TotalBytes, err
}

func getCloudSyncMonthlyDownloadUsage(db *gorm.DB, scopeType string, scopeID int, usageMonth string) (int64, int64, error) {
	if db == nil || !db.Migrator().HasTable(&model.CloudSyncDownloadUsage{}) {
		return 0, 0, nil
	}
	var row model.CloudSyncDownloadUsage
	err := db.Where("scope_type = ? AND scope_id = ? AND usage_month = ?", scopeType, scopeID, usageMonth).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	return row.DownloadedBytes, row.DownloadCount, nil
}

// reserveCloudSyncDownloadBytesTx atomically enforces the monthly download cap
// and records newly issued presigned download bytes under the space lock.
func reserveCloudSyncDownloadBytesTx(ctx context.Context, space cloudSyncSpaceContext, batchBytes int64, blobCount int64, nowUnix int64) (int64, error) {
	if batchBytes <= 0 || model.DB == nil || !model.DB.Migrator().HasTable(&model.CloudSyncDownloadUsage{}) {
		return 0, nil
	}
	unlock := acquireCloudSyncSpaceSQLiteLock(space)
	defer unlock()

	var afterBytes int64
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCloudSyncSpaceQuota(tx, space); err != nil {
			return err
		}
		var usage model.CloudSyncDownloadUsage
		findErr := tx.Where("scope_type = ? AND scope_id = ? AND usage_month = ?", space.ScopeType, space.ScopeID, space.UsageMonth).First(&usage).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if space.MonthlyDownloadLimitBytes > 0 && batchBytes > space.MonthlyDownloadLimitBytes {
				return newCloudSyncDownloadQuotaExceededError(space, 0, batchBytes)
			}
			usage = model.CloudSyncDownloadUsage{
				ScopeType:       space.ScopeType,
				ScopeID:         space.ScopeID,
				UsageMonth:      space.UsageMonth,
				DownloadedBytes: batchBytes,
				DownloadCount:   blobCount,
				UpdatedAt:       nowUnix,
			}
			if err := tx.Create(&usage).Error; err != nil {
				return err
			}
			afterBytes = usage.DownloadedBytes
			return nil
		}
		if findErr != nil {
			return findErr
		}
		if space.MonthlyDownloadLimitBytes > 0 && usage.DownloadedBytes+batchBytes > space.MonthlyDownloadLimitBytes {
			return newCloudSyncDownloadQuotaExceededError(space, usage.DownloadedBytes, batchBytes)
		}
		nextBytes := usage.DownloadedBytes + batchBytes
		if err := tx.Model(&model.CloudSyncDownloadUsage{}).
			Where("id = ?", usage.ID).
			Updates(map[string]any{
				"downloaded_bytes": gorm.Expr("downloaded_bytes + ?", batchBytes),
				"download_count":   gorm.Expr("download_count + ?", blobCount),
				"updated_at":       nowUnix,
			}).Error; err != nil {
			return err
		}
		afterBytes = nextBytes
		return nil
	})
	return afterBytes, err
}

// ListCloudSyncUserSpaces returns the user's personal and active Studio team
// cloud sync spaces without requiring cloud sync storage to be active.
func ListCloudSyncUserSpaces(ctx context.Context, userID int) ([]CloudSyncSpaceSummary, error) {
	if userID <= 0 || model.DB == nil {
		return []CloudSyncSpaceSummary{}, nil
	}
	return listCloudSyncUserSpaces(ctx, userID, GetCloudSyncConfig())
}

func listCloudSyncUserSpaces(ctx context.Context, userID int, cfg CloudSyncConfig) ([]CloudSyncSpaceSummary, error) {
	db := model.DB.WithContext(ctx)
	nowTime := cloudSyncNow()
	usageMonth := model.BeefTVBillingMonthCST(nowTime)

	personalCtx, err := resolvePersonalSpaceContext(db, userID, nowTime, cfg)
	if err != nil {
		return nil, err
	}
	var personalUsed int64
	if db.Migrator().HasTable(&model.CloudSyncBlob{}) {
		personalUsed, _, _ = sumCloudSyncSpaceReadyBytes(db, 0, userID)
	}
	personalDlUsed, _, _ := getCloudSyncMonthlyDownloadUsage(db, model.CloudSyncScopeTypeUser, userID, usageMonth)
	var personalCanvasCount int64
	if db.Migrator().HasTable(&model.CloudSyncCanvas{}) {
		_ = db.Model(&model.CloudSyncCanvas{}).Where("team_id = 0 AND user_id = ? AND deleted = ?", userID, false).Count(&personalCanvasCount).Error
	}

	market := CloudSyncMarketFromContext(ctx)
	spaces := []CloudSyncSpaceSummary{
		{
			SpaceType:                 CloudSyncSpaceTypePersonal,
			TeamID:                    "",
			Name:                      LocalizeSpaceNameForMarket(market, "个人空间"),
			Role:                      model.BeefTVTeamRoleOwner,
			PlanCode:                  personalCtx.PlanCode,
			PlanName:                  LocalizePlanNameForMarket(market, personalCtx.PlanCode, personalCtx.PlanName),
			PlanStatus:                personalCtx.PlanStatus,
			WebAccessEnabled:          personalCtx.WebAccessEnabled,
			MonthlyCloudExportMinutes: personalCtx.MonthlyCloudExportMinutes,
			QuotaBytes:                personalCtx.StorageLimitBytes,
			UsedBytes:                 personalUsed,
			MonthlyDownloadLimitBytes: personalCtx.MonthlyDownloadLimitBytes,
			MonthlyDownloadUsedBytes:  personalDlUsed,
			CanvasCount:               personalCanvasCount,
			CloudSyncSeatAssigned:     true,
			CanWrite:                  personalCtx.CanWrite,
			CanPurgeTrash:             true,
		},
	}

	if !db.Migrator().HasTable(&model.BeefTVTeamMember{}) || !db.Migrator().HasTable(&model.BeefTVTeam{}) {
		return spaces, nil
	}
	var memberships []model.BeefTVTeamMember
	if err := db.Where("user_id = ? AND status = ?", userID, model.BeefTVTeamMemberStatusActive).
		Order("joined_at ASC, id ASC").
		Find(&memberships).Error; err != nil || len(memberships) == 0 {
		return spaces, nil
	}
	teamIDs := make([]int, 0, len(memberships))
	for _, m := range memberships {
		teamIDs = append(teamIDs, m.TeamID)
	}
	var teams []model.BeefTVTeam
	if err := db.Where("id IN ? AND status = ?", teamIDs, model.BeefTVTeamStatusActive).Find(&teams).Error; err != nil || len(teams) == 0 {
		return spaces, nil
	}
	teamMap := make(map[int]model.BeefTVTeam, len(teams))
	for _, t := range teams {
		teamMap[t.ID] = t
	}
	for _, m := range memberships {
		t, ok := teamMap[m.TeamID]
		if !ok {
			continue
		}
		tCtx, tErr := resolveTeamSpaceContext(db, userID, t.PublicID, nowTime)
		if tErr != nil {
			continue
		}
		var tUsed int64
		var tDlUsed int64
		var tCanvasCount int64
		var mUsed int64
		canSeeTeamCloudStats := tCtx.PlanStatus != model.BeefTVMembershipStatusNone &&
			(tCtx.CloudSyncSeatAssigned || tCtx.Role == model.BeefTVTeamRoleOwner || tCtx.Role == model.BeefTVTeamRoleAdmin)
		if canSeeTeamCloudStats {
			if db.Migrator().HasTable(&model.CloudSyncBlob{}) {
				tUsed, _, _ = sumCloudSyncSpaceReadyBytes(db, t.ID, 0)
			}
			tDlUsed, _, _ = getCloudSyncMonthlyDownloadUsage(db, model.CloudSyncScopeTypeTeam, t.ID, usageMonth)
			if db.Migrator().HasTable(&model.CloudSyncCanvas{}) {
				_ = db.Model(&model.CloudSyncCanvas{}).Where("team_id = ? AND user_id = 0 AND deleted = ?", t.ID, false).Count(&tCanvasCount).Error
			}
			if m.StorageLimitBytes > 0 && db.Migrator().HasTable(&model.CloudSyncBlob{}) {
				mUsed, _ = sumCloudSyncMemberTeamReadyBytes(db, t.ID, userID)
			}
		}
		spaces = append(spaces, CloudSyncSpaceSummary{
			SpaceType:                 CloudSyncSpaceTypeTeam,
			TeamID:                    t.PublicID,
			Name:                      t.Name,
			Role:                      tCtx.Role,
			PlanCode:                  tCtx.PlanCode,
			PlanName:                  LocalizePlanNameForMarket(market, tCtx.PlanCode, tCtx.PlanName),
			PlanStatus:                tCtx.PlanStatus,
			WebAccessEnabled:          tCtx.WebAccessEnabled,
			MonthlyCloudExportMinutes: tCtx.MonthlyCloudExportMinutes,
			QuotaBytes:                tCtx.StorageLimitBytes,
			UsedBytes:                 tUsed,
			MemberStorageLimitBytes:   m.StorageLimitBytes,
			MemberStorageUsedBytes:    mUsed,
			MonthlyDownloadLimitBytes: tCtx.MonthlyDownloadLimitBytes,
			MonthlyDownloadUsedBytes:  tDlUsed,
			CanvasCount:               tCanvasCount,
			CloudSyncSeatAssigned:     tCtx.CloudSyncSeatAssigned,
			CanWrite:                  tCtx.CanWrite,
			CanPurgeTrash:             tCtx.CanPurgeTrash,
		})
	}
	return spaces, nil
}

// ---------------------------------------------------------------------------
// Web Console & Admin Overview Projections
// ---------------------------------------------------------------------------

type CloudSyncWebSpaceSummary struct {
	Enabled                   bool   `json:"enabled"`
	StorageLimitBytes         int64  `json:"storage_limit_bytes"`
	StorageUsedBytes          int64  `json:"storage_used_bytes"`
	HasCustomStorageOverride  bool   `json:"has_custom_storage_override"`
	CustomStorageLimitBytes   int64  `json:"custom_storage_limit_bytes"`
	CustomStorageNote         string `json:"custom_storage_note,omitempty"`
	MonthlyDownloadLimitBytes int64  `json:"monthly_download_limit_bytes"`
	MonthlyDownloadUsedBytes  int64  `json:"monthly_download_used_bytes"`
	UsageMonth                string `json:"usage_month"`
	CanvasCount               int64  `json:"canvas_count"`
	TrashCanvasCount          int64  `json:"trash_canvas_count"`
	BlobCount                 int64  `json:"blob_count"`
	TrashRetentionHours       int    `json:"trash_retention_hours"`
}

func GetPersonalCloudSyncSummaryForWeb(ctx context.Context, userID int) CloudSyncWebSpaceSummary {
	cfg := GetCloudSyncConfig()
	nowTime := cloudSyncNow()
	usageMonth := model.BeefTVBillingMonthCST(nowTime)
	trashHours := int((cfg.TrashRetentionSeconds + 3599) / 3600)
	if trashHours <= 0 {
		trashHours = 24
	}
	summary := CloudSyncWebSpaceSummary{
		Enabled:                   IsCloudSyncEnabled() && cfg.IsUserAllowed(userID),
		StorageLimitBytes:         cfg.DefaultQuotaBytes,
		MonthlyDownloadLimitBytes: cfg.DefaultMonthlyDownloadBytes,
		UsageMonth:                usageMonth,
		TrashRetentionHours:       trashHours,
	}
	if model.DB == nil || userID <= 0 {
		return summary
	}
	db := model.DB.WithContext(ctx)
	if space, err := resolvePersonalSpaceContext(db, userID, nowTime, cfg); err == nil {
		summary.StorageLimitBytes = space.StorageLimitBytes
		summary.HasCustomStorageOverride = space.HasCustomStorageOverride
		summary.MonthlyDownloadLimitBytes = space.MonthlyDownloadLimitBytes
	}
	if db.Migrator().HasTable(&model.CloudSyncUserOverride{}) {
		if ov, err := model.GetCloudSyncUserOverrideWithDB(db, userID); err == nil && ov != nil {
			summary.CustomStorageLimitBytes = ov.CustomStorageLimitBytes
			summary.CustomStorageNote = ov.Note
		}
	}
	if db.Migrator().HasTable(&model.CloudSyncBlob{}) {
		used, blobs, _ := sumCloudSyncSpaceReadyBytes(db, 0, userID)
		summary.StorageUsedBytes = used
		summary.BlobCount = blobs
	}
	if db.Migrator().HasTable(&model.CloudSyncCanvas{}) {
		_ = db.Model(&model.CloudSyncCanvas{}).Where("team_id = 0 AND user_id = ? AND deleted = ?", userID, false).Count(&summary.CanvasCount).Error
		_ = db.Model(&model.CloudSyncCanvas{}).Where("team_id = 0 AND user_id = ? AND deleted = ?", userID, true).Count(&summary.TrashCanvasCount).Error
	}
	summary.MonthlyDownloadUsedBytes, _, _ = getCloudSyncMonthlyDownloadUsage(db, model.CloudSyncScopeTypeUser, userID, usageMonth)
	return summary
}

func GetTeamCloudSyncSummaryForWeb(ctx context.Context, team *model.BeefTVTeam, effPlan *model.EffectiveBeefTVMembership) CloudSyncWebSpaceSummary {
	cfg := GetCloudSyncConfig()
	nowTime := cloudSyncNow()
	usageMonth := model.BeefTVBillingMonthCST(nowTime)
	trashHours := int((cfg.TrashRetentionSeconds + 3599) / 3600)
	if trashHours <= 0 {
		trashHours = 24
	}
	activated := effPlan != nil && effPlan.Status != model.BeefTVMembershipStatusNone
	storageLimit := int64(0)
	dlLimit := int64(0)
	if activated {
		storageLimit = effPlan.StorageLimitBytes
		dlLimit = effPlan.MonthlyDownloadBytes
	}
	hasOverride := false
	customBytes := int64(0)
	if team != nil && team.CustomStorageLimitBytes > 0 && activated {
		storageLimit = team.CustomStorageLimitBytes
		hasOverride = true
		customBytes = team.CustomStorageLimitBytes
	}
	summary := CloudSyncWebSpaceSummary{
		Enabled:                   IsCloudSyncEnabled() && cfg.EffectiveAccessMode() != CloudSyncAccessModeDisabled,
		StorageLimitBytes:         storageLimit,
		HasCustomStorageOverride:  hasOverride,
		CustomStorageLimitBytes:   customBytes,
		MonthlyDownloadLimitBytes: dlLimit,
		UsageMonth:                usageMonth,
		TrashRetentionHours:       trashHours,
	}
	if model.DB == nil || team == nil || team.ID <= 0 {
		return summary
	}
	db := model.DB.WithContext(ctx)
	if db.Migrator().HasTable(&model.CloudSyncBlob{}) {
		used, blobs, _ := sumCloudSyncSpaceReadyBytes(db, team.ID, 0)
		summary.StorageUsedBytes = used
		summary.BlobCount = blobs
	}
	if db.Migrator().HasTable(&model.CloudSyncCanvas{}) {
		_ = db.Model(&model.CloudSyncCanvas{}).Where("team_id = ? AND user_id = 0 AND deleted = ?", team.ID, false).Count(&summary.CanvasCount).Error
		_ = db.Model(&model.CloudSyncCanvas{}).Where("team_id = ? AND user_id = 0 AND deleted = ?", team.ID, true).Count(&summary.TrashCanvasCount).Error
	}
	summary.MonthlyDownloadUsedBytes, _, _ = getCloudSyncMonthlyDownloadUsage(db, model.CloudSyncScopeTypeTeam, team.ID, usageMonth)
	return summary
}

type AdminCloudSyncAllowlistUser struct {
	UserID      int    `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
}

type AdminCloudSyncConfigView struct {
	StorageConfigured  bool                          `json:"storage_configured"`
	AccessMode         string                        `json:"access_mode"`
	AllowlistUserIDs   []int                         `json:"allowlist_user_ids"`
	AllowlistUsers     []AdminCloudSyncAllowlistUser `json:"allowlist_users"`
	TrashRetentionDays int                           `json:"trash_retention_days"`
	MaxBlobMB          int                           `json:"max_blob_mb"`
	MaxCanvasesPerUser int64                         `json:"max_canvases_per_user"`
}

type AdminCloudSyncTopConsumer struct {
	SpaceType                 string `json:"space_type"`
	UserID                    int    `json:"user_id,omitempty"`
	TeamID                    string `json:"team_id,omitempty"`
	Label                     string `json:"label"`
	SubLabel                  string `json:"sub_label"`
	PlanCode                  string `json:"plan_code"`
	UsedBytes                 int64  `json:"used_bytes"`
	QuotaBytes                int64  `json:"quota_bytes"`
	MonthlyDownloadUsedBytes  int64  `json:"monthly_download_used_bytes"`
	MonthlyDownloadLimitBytes int64  `json:"monthly_download_limit_bytes"`
	BlobCount                 int64  `json:"blob_count"`
	CanvasCount               int64  `json:"canvas_count"`
}

type AdminCloudSyncOverviewResponse struct {
	UsageMonth           string                      `json:"usage_month"`
	TotalStorageBytes    int64                       `json:"total_storage_bytes"`
	TotalBlobCount       int64                       `json:"total_blob_count"`
	ActiveCanvasCount    int64                       `json:"active_canvas_count"`
	TrashCanvasCount     int64                       `json:"trash_canvas_count"`
	ActiveSpaceCount     int64                       `json:"active_space_count"`
	MonthlyDownloadBytes int64                       `json:"monthly_download_bytes"`
	Config               AdminCloudSyncConfigView    `json:"config"`
	TopConsumers         []AdminCloudSyncTopConsumer `json:"top_consumers"`
}

func GetAdminCloudSyncOverview(ctx context.Context) (*AdminCloudSyncOverviewResponse, error) {
	cfg := GetCloudSyncConfig()
	nowTime := cloudSyncNow()
	usageMonth := model.BeefTVBillingMonthCST(nowTime)

	allowIDs := make([]int, 0, len(cfg.AllowedUserIDs))
	for id := range cfg.AllowedUserIDs {
		allowIDs = append(allowIDs, id)
	}
	sort.Ints(allowIDs)

	allowUsers := make([]AdminCloudSyncAllowlistUser, 0, len(allowIDs))
	if model.DB != nil && len(allowIDs) > 0 {
		var users []model.User
		if err := model.DB.WithContext(ctx).Select("id", "username", "display_name", "email").Where("id IN ?", allowIDs).Find(&users).Error; err == nil {
			uMap := make(map[int]model.User, len(users))
			for _, u := range users {
				uMap[u.Id] = u
			}
			for _, id := range allowIDs {
				u := uMap[id]
				allowUsers = append(allowUsers, AdminCloudSyncAllowlistUser{
					UserID:      id,
					Username:    u.Username,
					DisplayName: u.DisplayName,
					Email:       u.Email,
				})
			}
		}
	}

	trashDays := int(cfg.TrashRetentionSeconds / 86400)
	if trashDays < 1 {
		trashDays = 1
	}
	maxBlobMB := int(cfg.MaxBlobBytes >> 20)
	if maxBlobMB < 10 {
		maxBlobMB = 500
	}

	resp := &AdminCloudSyncOverviewResponse{
		UsageMonth: usageMonth,
		Config: AdminCloudSyncConfigView{
			StorageConfigured:  IsCloudSyncEnabled(),
			AccessMode:         cfg.EffectiveAccessMode(),
			AllowlistUserIDs:   allowIDs,
			AllowlistUsers:     allowUsers,
			TrashRetentionDays: trashDays,
			MaxBlobMB:          maxBlobMB,
			MaxCanvasesPerUser: cfg.MaxCanvasesPerUser,
		},
		TopConsumers: []AdminCloudSyncTopConsumer{},
	}
	if model.DB == nil {
		return resp, nil
	}
	db := model.DB.WithContext(ctx)

	if db.Migrator().HasTable(&model.CloudSyncBlob{}) {
		var agg struct {
			Bytes int64 `gorm:"column:bytes"`
			Cnt   int64 `gorm:"column:cnt"`
		}
		_ = db.Model(&model.CloudSyncBlob{}).
			Select("COALESCE(SUM(size_bytes), 0) AS bytes, COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS cnt", model.CloudSyncBlobStatusReady).
			Where("status IN ?", []string{model.CloudSyncBlobStatusReady, model.CloudSyncBlobStatusDeleting}).
			Scan(&agg).Error
		resp.TotalStorageBytes = agg.Bytes
		resp.TotalBlobCount = agg.Cnt
	}
	if db.Migrator().HasTable(&model.CloudSyncCanvas{}) {
		_ = db.Model(&model.CloudSyncCanvas{}).Where("deleted = ?", false).Count(&resp.ActiveCanvasCount).Error
		_ = db.Model(&model.CloudSyncCanvas{}).Where("deleted = ?", true).Count(&resp.TrashCanvasCount).Error
		var activeSpaces int64
		_ = db.Raw("SELECT COUNT(*) FROM (SELECT DISTINCT team_id, user_id FROM cloud_sync_canvases WHERE deleted = ?) AS t", false).Scan(&activeSpaces).Error
		resp.ActiveSpaceCount = activeSpaces
	}
	if db.Migrator().HasTable(&model.CloudSyncDownloadUsage{}) {
		var dlAgg struct {
			Bytes int64 `gorm:"column:bytes"`
		}
		_ = db.Model(&model.CloudSyncDownloadUsage{}).
			Select("COALESCE(SUM(downloaded_bytes), 0) AS bytes").
			Where("usage_month = ?", usageMonth).
			Scan(&dlAgg).Error
		resp.MonthlyDownloadBytes = dlAgg.Bytes
	}

	if db.Migrator().HasTable(&model.CloudSyncBlob{}) {
		var topRows []struct {
			TeamID    int   `gorm:"column:team_id"`
			UserID    int   `gorm:"column:user_id"`
			UsedBytes int64 `gorm:"column:used_bytes"`
			BlobCount int64 `gorm:"column:blob_count"`
		}
		if err := db.Model(&model.CloudSyncBlob{}).
			Select("team_id, user_id, COALESCE(SUM(size_bytes), 0) AS used_bytes, COUNT(*) AS blob_count").
			Where("status IN ?", []string{model.CloudSyncBlobStatusReady, model.CloudSyncBlobStatusDeleting}).
			Group("team_id, user_id").
			Order("used_bytes DESC").
			Limit(20).
			Scan(&topRows).Error; err == nil && len(topRows) > 0 {
			userIDs := make([]int, 0)
			teamIDs := make([]int, 0)
			for _, r := range topRows {
				if r.TeamID > 0 {
					teamIDs = append(teamIDs, r.TeamID)
				} else if r.UserID > 0 {
					userIDs = append(userIDs, r.UserID)
				}
			}
			userMap := map[int]model.User{}
			if len(userIDs) > 0 {
				var users []model.User
				_ = db.Select("id", "username", "display_name", "email").Where("id IN ?", userIDs).Find(&users).Error
				for _, u := range users {
					userMap[u.Id] = u
				}
			}
			teamMap := map[int]model.BeefTVTeam{}
			if len(teamIDs) > 0 && db.Migrator().HasTable(&model.BeefTVTeam{}) {
				var teams []model.BeefTVTeam
				_ = db.Where("id IN ?", teamIDs).Find(&teams).Error
				for _, t := range teams {
					teamMap[t.ID] = t
				}
			}

			for _, r := range topRows {
				var canvasCnt int64
				_ = db.Model(&model.CloudSyncCanvas{}).
					Where("team_id = ? AND user_id = ? AND deleted = ?", r.TeamID, r.UserID, false).
					Count(&canvasCnt).Error

				if r.TeamID > 0 {
					t := teamMap[r.TeamID]
					effPlan, _ := model.ResolveEffectiveTeamMembershipWithDB(db, r.TeamID, nowTime.Unix())
					quota := int64(200) << 30
					dlLimit := int64(1) << 40
					planCode := model.BeefTVPlanStudio
					if effPlan != nil {
						planCode = effPlan.PlanCode
						if effPlan.StorageLimitBytes > 0 {
							quota = effPlan.StorageLimitBytes
						}
						if effPlan.MonthlyDownloadBytes > 0 {
							dlLimit = effPlan.MonthlyDownloadBytes
						}
					}
					if t.CustomStorageLimitBytes > 0 {
						quota = t.CustomStorageLimitBytes
					}
					dlUsed, _, _ := getCloudSyncMonthlyDownloadUsage(db, model.CloudSyncScopeTypeTeam, r.TeamID, usageMonth)
					label := t.Name
					if label == "" {
						label = fmt.Sprintf("团队 #%d", r.TeamID)
					}
					resp.TopConsumers = append(resp.TopConsumers, AdminCloudSyncTopConsumer{
						SpaceType:                 CloudSyncSpaceTypeTeam,
						TeamID:                    t.PublicID,
						Label:                     label,
						SubLabel:                  t.PublicID,
						PlanCode:                  planCode,
						UsedBytes:                 r.UsedBytes,
						QuotaBytes:                quota,
						MonthlyDownloadUsedBytes:  dlUsed,
						MonthlyDownloadLimitBytes: dlLimit,
						BlobCount:                 r.BlobCount,
						CanvasCount:               canvasCnt,
					})
				} else {
					u := userMap[r.UserID]
					pCtx, _ := resolvePersonalSpaceContext(db, r.UserID, nowTime, cfg)
					dlUsed, _, _ := getCloudSyncMonthlyDownloadUsage(db, model.CloudSyncScopeTypeUser, r.UserID, usageMonth)
					label := strings.TrimSpace(u.DisplayName)
					if label == "" {
						label = strings.TrimSpace(u.Username)
					}
					if label == "" {
						label = fmt.Sprintf("用户 #%d", r.UserID)
					}
					sub := strings.TrimSpace(u.Email)
					if sub == "" {
						sub = fmt.Sprintf("ID #%d", r.UserID)
					}
					resp.TopConsumers = append(resp.TopConsumers, AdminCloudSyncTopConsumer{
						SpaceType:                 CloudSyncSpaceTypePersonal,
						UserID:                    r.UserID,
						Label:                     label,
						SubLabel:                  sub,
						PlanCode:                  pCtx.PlanCode,
						UsedBytes:                 r.UsedBytes,
						QuotaBytes:                pCtx.StorageLimitBytes,
						MonthlyDownloadUsedBytes:  dlUsed,
						MonthlyDownloadLimitBytes: pCtx.MonthlyDownloadLimitBytes,
						BlobCount:                 r.BlobCount,
						CanvasCount:               canvasCnt,
					})
				}
			}
		}
	}
	return resp, nil
}

type AdminUpdateCloudSyncConfigRequest struct {
	AccessMode         *string `json:"access_mode"`
	AllowlistUserIDs   *[]int  `json:"allowlist_user_ids"`
	TrashRetentionDays *int    `json:"trash_retention_days"`
	MaxBlobMB          *int    `json:"max_blob_mb"`
	MaxCanvasesPerUser *int64  `json:"max_canvases_per_user"`
}

func UpdateAdminCloudSyncConfig(req AdminUpdateCloudSyncConfigRequest) error {
	updates := make(map[string]string)
	if req.AccessMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.AccessMode))
		if mode != CloudSyncAccessModeOpen && mode != CloudSyncAccessModeAllowlist && mode != CloudSyncAccessModeDisabled {
			return fmt.Errorf("%w: 访问模式仅支持 open、allowlist 或 disabled", model.ErrBeefTVInvalidInput)
		}
		updates[model.CloudSyncAccessModeOptionKey] = mode
	}
	if req.AllowlistUserIDs != nil {
		seen := make(map[int]struct{}, len(*req.AllowlistUserIDs))
		ids := make([]int, 0, len(*req.AllowlistUserIDs))
		for _, id := range *req.AllowlistUserIDs {
			if id <= 0 {
				return fmt.Errorf("%w: 白名单用户 ID 必须为正整数", model.ErrBeefTVInvalidInput)
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
		sort.Ints(ids)
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = strconv.Itoa(id)
		}
		updates[model.CloudSyncAllowlistOptionKey] = strings.Join(parts, ",")
	}
	if req.TrashRetentionDays != nil {
		days := *req.TrashRetentionDays
		if days < 1 || days > 30 {
			return fmt.Errorf("%w: 回收站保留天数须在 1 到 30 天之间", model.ErrBeefTVInvalidInput)
		}
		updates[model.CloudSyncTrashRetentionDaysOptionKey] = strconv.Itoa(days)
	}
	if req.MaxBlobMB != nil {
		mb := *req.MaxBlobMB
		if mb < 10 || mb > 2048 {
			return fmt.Errorf("%w: 单素材上限须在 10 到 2048 MB 之间", model.ErrBeefTVInvalidInput)
		}
		updates[model.CloudSyncMaxBlobMBOptionKey] = strconv.Itoa(mb)
	}
	if req.MaxCanvasesPerUser != nil {
		n := *req.MaxCanvasesPerUser
		if n < 10 || n > 5000 {
			return fmt.Errorf("%w: 单空间画布上限须在 10 到 5000 之间", model.ErrBeefTVInvalidInput)
		}
		updates[model.CloudSyncMaxCanvasesOptionKey] = strconv.FormatInt(n, 10)
	}
	if len(updates) == 0 {
		return nil
	}
	return model.UpdateOptionsAtomically(updates)
}
