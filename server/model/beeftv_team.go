package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

const (
	BeefTVTeamStatusActive   = "active"
	BeefTVTeamStatusDisabled = "disabled"

	BeefTVTeamRoleOwner  = "owner"
	BeefTVTeamRoleAdmin  = "admin"
	BeefTVTeamRoleMember = "member"

	BeefTVTeamMemberStatusActive  = "active"
	BeefTVTeamMemberStatusFrozen  = "frozen"
	BeefTVTeamMemberStatusRemoved = "removed"
	BeefTVTeamMemberStatusRevoked = "revoked" // Permanent for this team and user, unlike a removal.

	BeefTVLimitModeUnlimited = "unlimited"
	BeefTVLimitModeTotal     = "total"
	BeefTVLimitModeMonthly   = "monthly"

	BeefTVInviteStatusActive    = "active"
	BeefTVInviteStatusRevoked   = "revoked"
	BeefTVInviteStatusExhausted = "exhausted"

	BeefTVLedgerTransferIn  = "transfer_in"
	BeefTVLedgerTransferOut = "transfer_out"
	BeefTVLedgerAdminAdjust = "admin_adjust"

	BeefTVMaxSingleTransferQuota              = int64(1_000_000) * 500_000 // ¥1,000,000 cap per single transfer
	BeefTVTeamMaxMembers                      = 100
	BeefTVUserMaxOwnedTeams                   = 5
	beefTVTeamCloudSyncSeatsBackfillOptionKey = "beeftv_team_cloud_sync_seats_backfilled_v1"
)

var (
	beefTVCSTZone = time.FixedZone("Asia/Shanghai", 8*3600)

	ErrBeefTVTeamNotFound            = errors.New("团队不存在")
	ErrBeefTVTeamInactive            = errors.New("团队已停用")
	ErrBeefTVTeamPermissionDenied    = errors.New("无权执行此团队操作")
	ErrBeefTVTeamMemberNotFound      = errors.New("你不是该团队的有效成员")
	ErrBeefTVTeamModelExcluded       = errors.New("团队未授权使用该模型，请联系团队管理员")
	ErrBeefTVTeamMemberRevoked       = errors.New("该成员在此团队的资格已注销，无法重新加入")
	ErrBeefTVTeamMemberFrozen        = errors.New("你的团队成员权限已停用，请联系团队管理员")
	ErrBeefTVTeamQuotaInsufficient   = errors.New("团队共享余额不足，请联系团队管理员充值")
	ErrBeefTVTeamMemberLimitExceeded = errors.New("已达到个人在当前团队的消费限额，请联系团队管理员调额")
	ErrBeefTVTeamSeatFull            = errors.New("团队云同步席位已满，请先回收其他成员席位或增购云同步席位")
	ErrBeefTVTeamCloudSyncSeatFull   = ErrBeefTVTeamSeatFull
	ErrBeefTVTeamCloudSyncRequired   = errors.New("该团队尚未开通团队云空间（Studio），无法分配云同步席位")
	ErrBeefTVTeamMemberCapReached    = errors.New("团队成员数量已达上限（最多 100 人）")
	ErrBeefTVUserOwnedTeamCapReached = errors.New("每个账号最多创建 5 个团队")
	ErrBeefTVTeamAlreadyMember       = errors.New("你已经是该团队成员")
	ErrBeefTVTeamInviteInvalid       = errors.New("团队邀请链接无效、已撤销或已过期")
	ErrBeefTVTeamCannotModifyOwner   = errors.New("不能移除、停用、注销或降级团队负责人")
	ErrBeefTVTeamInvalidName         = errors.New("团队名称长度须在 1 到 60 个字符之间")
	ErrBeefTVTeamInvalidLimit        = errors.New("成员额度设置不合法")
	ErrBeefTVTeamInvalidTransfer     = errors.New("划转金额不合法")
)

// BeefTVBillingMonthCST returns the canonical YYYY-MM billing month in Asia/Shanghai (UTC+8).
func BeefTVBillingMonthCST(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return now.In(beefTVCSTZone).Format("2006-01")
}

// BeefTVTeam is an enterprise shared-wallet & collaboration space on beeftv.cn.
type BeefTVTeam struct {
	ID                      int    `json:"-" gorm:"primaryKey;autoIncrement"`
	PublicID                string `json:"id" gorm:"type:varchar(32);uniqueIndex;not null"`
	Name                    string `json:"name" gorm:"type:varchar(80);not null"`
	OwnerUserID             int    `json:"owner_user_id" gorm:"not null;index"`
	Status                  string `json:"status" gorm:"type:varchar(16);not null;default:'active';index"`
	Quota                   int64  `json:"quota" gorm:"not null;default:0"`
	UsedQuota               int64  `json:"used_quota" gorm:"not null;default:0"`
	RequestCount            int64  `json:"request_count" gorm:"not null;default:0"`
	CustomStorageLimitBytes int64  `json:"custom_storage_limit_bytes" gorm:"not null;default:0"`
	CreatedAt               int64  `json:"created_at" gorm:"bigint;not null;default:0"`
	UpdatedAt               int64  `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVTeam) TableName() string {
	return "beeftv_teams"
}

// BeefTVTeamMember controls a member's role, freeze status, and spend cap inside a BeefTVTeam.
type BeefTVTeamMember struct {
	ID                int      `json:"id" gorm:"primaryKey;autoIncrement"`
	TeamID            int      `json:"-" gorm:"not null;uniqueIndex:idx_btv_team_member,priority:1;index"`
	UserID            int      `json:"user_id" gorm:"not null;uniqueIndex:idx_btv_team_member,priority:2;index"`
	Role              string   `json:"role" gorm:"type:varchar(16);not null;default:'member'"`
	Status            string   `json:"status" gorm:"type:varchar(16);not null;default:'active';index"`
	LimitMode         string   `json:"limit_mode" gorm:"type:varchar(16);not null;default:'unlimited'"`
	SpendLimitQuota   int64    `json:"spend_limit_quota" gorm:"not null;default:0"`
	ExcludedModels    []string `json:"excluded_models" gorm:"type:text;serializer:json"`
	StorageLimitBytes int64    `json:"storage_limit_bytes" gorm:"not null;default:0"`
	CloudSyncEnabled  bool     `json:"cloud_sync_enabled" gorm:"not null;default:false"`
	TotalUsedQuota    int64    `json:"total_used_quota" gorm:"not null;default:0"`
	MonthUsedQuota    int64    `json:"month_used_quota" gorm:"not null;default:0"`
	UsageMonth        string   `json:"usage_month" gorm:"type:varchar(7);not null;default:''"`
	RequestCount      int64    `json:"request_count" gorm:"not null;default:0"`
	JoinedAt          int64    `json:"joined_at" gorm:"bigint;not null;default:0"`
	UpdatedAt         int64    `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVTeamMember) TableName() string {
	return "beeftv_team_members"
}

// EffectiveMonthUsed returns the member's spend in the current CST month without mutating the DB.
func (m *BeefTVTeamMember) EffectiveMonthUsed(now time.Time) int64 {
	if m == nil {
		return 0
	}
	if m.UsageMonth != BeefTVBillingMonthCST(now) {
		return 0
	}
	return m.MonthUsedQuota
}

// EffectiveRemainingLimit returns (remainingQuota, hasLimit) for this member at `now`.
func (m *BeefTVTeamMember) EffectiveRemainingLimit(now time.Time) (int64, bool) {
	if m == nil {
		return 0, true
	}
	switch m.LimitMode {
	case BeefTVLimitModeTotal:
		rem := m.SpendLimitQuota - m.TotalUsedQuota
		if rem < 0 {
			rem = 0
		}
		return rem, true
	case BeefTVLimitModeMonthly:
		rem := m.SpendLimitQuota - m.EffectiveMonthUsed(now)
		if rem < 0 {
			rem = 0
		}
		return rem, true
	default:
		return 0, false
	}
}

// BeefTVTeamInvite stores hashed invite links/codes for joining a BeefTVTeam.
type BeefTVTeamInvite struct {
	ID                int    `json:"id" gorm:"primaryKey;autoIncrement"`
	TeamID            int    `json:"-" gorm:"not null;index"`
	InviterUserID     int    `json:"inviter_user_id" gorm:"not null"`
	Role              string `json:"role" gorm:"type:varchar(16);not null;default:'member'"`
	LimitMode         string `json:"limit_mode" gorm:"type:varchar(16);not null;default:'unlimited'"`
	SpendLimitQuota   int64  `json:"spend_limit_quota" gorm:"not null;default:0"`
	StorageLimitBytes int64  `json:"storage_limit_bytes" gorm:"not null;default:0"`
	CloudSyncEnabled  bool   `json:"cloud_sync_enabled" gorm:"not null;default:false"`
	TokenHash         string `json:"-" gorm:"type:varchar(64);uniqueIndex;not null"`
	TokenPrefix       string `json:"token_prefix" gorm:"type:varchar(24);not null;default:''"`
	MaxUses           int    `json:"max_uses" gorm:"not null;default:1"`
	UsedCount         int    `json:"used_count" gorm:"not null;default:0"`
	Status            string `json:"status" gorm:"type:varchar(16);not null;default:'active';index"`
	Note              string `json:"note" gorm:"type:varchar(120);default:''"`
	ExpiresAt         int64  `json:"expires_at" gorm:"bigint;not null;default:0"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint;not null;default:0"`
	UpdatedAt         int64  `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVTeamInvite) TableName() string {
	return "beeftv_team_invites"
}

// BeefTVTeamWalletLedger records every shared-pool funding movement (transfer in/out, admin adjustment).
type BeefTVTeamWalletLedger struct {
	ID           int     `json:"id" gorm:"primaryKey;autoIncrement"`
	TeamID       int     `json:"-" gorm:"not null;index:idx_btv_ledger_team_created,priority:1"`
	ActorUserID  int     `json:"actor_user_id" gorm:"not null;index"`
	TargetUserID int     `json:"target_user_id,omitempty" gorm:"not null;default:0"`
	EntryType    string  `json:"entry_type" gorm:"type:varchar(32);not null;index"`
	DeltaQuota   int64   `json:"delta_quota" gorm:"not null;default:0"`
	BalanceAfter int64   `json:"balance_after" gorm:"not null;default:0"`
	RequestID    *string `json:"-" gorm:"type:varchar(96);uniqueIndex:ux_btv_team_ledger_req"`
	Note         string  `json:"note" gorm:"type:varchar(255);default:''"`
	CreatedAt    int64   `json:"created_at" gorm:"bigint;not null;default:0;index:idx_btv_ledger_team_created,priority:2"`
}

func (BeefTVTeamWalletLedger) TableName() string {
	return "beeftv_team_wallet_ledgers"
}

func generateBeefTVPublicID(prefix string, numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func HashBeefTVInviteCode(rawCode string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawCode)))
	return hex.EncodeToString(sum[:])
}

func validateBeefTVTeamName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	runes := []rune(trimmed)
	if len(runes) < 1 || len(runes) > 60 {
		return "", ErrBeefTVTeamInvalidName
	}
	return trimmed, nil
}

func validateBeefTVLimit(mode string, limitQuota int64) (string, int64, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = BeefTVLimitModeUnlimited
	}
	switch mode {
	case BeefTVLimitModeUnlimited:
		return BeefTVLimitModeUnlimited, 0, nil
	case BeefTVLimitModeTotal, BeefTVLimitModeMonthly:
		if limitQuota < 0 || limitQuota > BeefTVMaxSingleTransferQuota*100 {
			return "", 0, ErrBeefTVTeamInvalidLimit
		}
		return mode, limitQuota, nil
	default:
		return "", 0, ErrBeefTVTeamInvalidLimit
	}
}

func countTeamCloudSyncSeatsWithDB(db *gorm.DB, teamID int) (int64, error) {
	var seatUsed int64
	err := db.Model(&BeefTVTeamMember{}).
		Where("team_id = ? AND status IN ? AND cloud_sync_enabled = ?", teamID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}, true).
		Count(&seatUsed).Error
	return seatUsed, err
}

func countTeamMembersWithDB(db *gorm.DB, teamID int) (int64, error) {
	var memberCount int64
	err := db.Model(&BeefTVTeamMember{}).
		Where("team_id = ? AND status IN ?", teamID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).
		Count(&memberCount).Error
	return memberCount, err
}

func ensureTeamCloudSyncOwnerSeatWithDB(tx *gorm.DB, teamID int, nowUnix int64) error {
	seatUsed, err := countTeamCloudSyncSeatsWithDB(tx, teamID)
	if err != nil {
		return err
	}
	if seatUsed > 0 {
		return nil
	}
	return tx.Model(&BeefTVTeamMember{}).
		Where("team_id = ? AND role = ? AND status = ?", teamID, BeefTVTeamRoleOwner, BeefTVTeamMemberStatusActive).
		Updates(map[string]any{
			"cloud_sync_enabled": true,
			"updated_at":         nowUnix,
		}).Error
}

func EffectiveTeamMemberCap(effPlan *EffectiveBeefTVMembership) int {
	capLimit := BeefTVTeamMaxMembers
	if effPlan != nil && effPlan.Status == BeefTVMembershipStatusActive && effPlan.SeatLimit > capLimit {
		capLimit = effPlan.SeatLimit
	}
	return capLimit
}

func countUserOwnedActiveTeamsWithDB(db *gorm.DB, ownerUserID int) (int64, error) {
	var ownedCount int64
	err := db.Model(&BeefTVTeam{}).
		Where("owner_user_id = ? AND status = ?", ownerUserID, BeefTVTeamStatusActive).
		Count(&ownedCount).Error
	return ownedCount, err
}

func verifyTeamCloudSyncSeatAssignableTx(tx *gorm.DB, teamID int, effPlan *EffectiveBeefTVMembership, nowUnix int64) error {
	if effPlan == nil {
		var pErr error
		effPlan, pErr = ResolveEffectiveTeamMembershipWithDB(tx, teamID, nowUnix)
		if pErr != nil {
			return pErr
		}
	}
	if effPlan.Status != BeefTVMembershipStatusActive {
		return ErrBeefTVTeamCloudSyncRequired
	}
	seatUsed, sErr := countTeamCloudSyncSeatsWithDB(tx, teamID)
	if sErr != nil {
		return sErr
	}
	if int(seatUsed) >= effPlan.SeatLimit {
		return ErrBeefTVTeamCloudSyncSeatFull
	}
	return nil
}

// BackfillExistingStudioTeamCloudSyncSeats runs strictly once (guarded by an options sentinel)
// to preserve cloud-sync access for pre-existing Studio teams after introducing explicit
// per-member cloud_sync_enabled seat assignment.
func BackfillExistingStudioTeamCloudSyncSeats(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(&BeefTVTeam{}) || !db.Migrator().HasTable(&BeefTVTeamMember{}) || !db.Migrator().HasTable(&BeefTVMembership{}) {
		return nil
	}
	hasOptions := db.Migrator().HasTable(&Option{})
	if hasOptions {
		var done Option
		err := db.Where(&Option{Key: beefTVTeamCloudSyncSeatsBackfillOptionKey}).First(&done).Error
		if err == nil && done.Value == "true" {
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	var teamIDs []int
	if err := db.Model(&BeefTVMembership{}).
		Where("owner_type = ? AND status NOT IN ?", BeefTVMembershipOwnerTeam, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
		Distinct("owner_id").
		Pluck("owner_id", &teamIDs).Error; err != nil {
		return err
	}
	nowUnix := time.Now().Unix()
	for _, teamID := range teamIDs {
		if teamID <= 0 {
			continue
		}
		seatUsed, err := countTeamCloudSyncSeatsWithDB(db, teamID)
		if err != nil || seatUsed > 0 {
			continue
		}
		effPlan, pErr := ResolveEffectiveTeamMembershipWithDB(db, teamID, nowUnix)
		limit := 5
		if pErr == nil && effPlan != nil && effPlan.SeatLimit > 0 {
			limit = effPlan.SeatLimit
		}
		var members []BeefTVTeamMember
		if err := db.Where("team_id = ? AND status = ?", teamID, BeefTVTeamMemberStatusActive).
			Order("CASE role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, joined_at ASC, id ASC").
			Limit(limit).
			Find(&members).Error; err != nil {
			continue
		}
		ids := make([]int, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.ID)
		}
		if len(ids) > 0 {
			if err := db.Model(&BeefTVTeamMember{}).Where("id IN ?", ids).Updates(map[string]any{
				"cloud_sync_enabled": true,
				"updated_at":         nowUnix,
			}).Error; err != nil {
				return err
			}
		}
		// Preserve legacy pending invites created before per-member seat assignment
		// when the existing Studio team still has an active/grace cloud-space plan.
		if pErr == nil && effPlan != nil &&
			(effPlan.Status == BeefTVMembershipStatusActive || effPlan.Status == BeefTVMembershipStatusGrace) &&
			db.Migrator().HasTable(&BeefTVTeamInvite{}) {
			if err := db.Model(&BeefTVTeamInvite{}).
				Where("team_id = ? AND status = ? AND cloud_sync_enabled = ?", teamID, BeefTVInviteStatusActive, false).
				Updates(map[string]any{
					"cloud_sync_enabled": true,
					"updated_at":         nowUnix,
				}).Error; err != nil {
				return err
			}
		}
	}
	if hasOptions {
		if err := db.Save(&Option{
			Key:   beefTVTeamCloudSyncSeatsBackfillOptionKey,
			Value: "true",
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// CreateBeefTVTeamForUser lets any signed-in user freely create a shared-wallet compute team
// (up to BeefTVUserMaxOwnedTeams active teams per owner; team cloud space is purchased separately).
func CreateBeefTVTeamForUser(ownerUserID int, name string, now time.Time) (*BeefTVTeam, error) {
	if ownerUserID <= 0 {
		return nil, ErrBeefTVTeamPermissionDenied
	}
	if _, err := validateBeefTVTeamName(name); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	var created *BeefTVTeam
	err := DB.Transaction(func(tx *gorm.DB) error {
		var u User
		if err := forUpdateTx(tx).Select("id").First(&u, ownerUserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamPermissionDenied
			}
			return err
		}
		ownedCount, err := countUserOwnedActiveTeamsWithDB(tx, ownerUserID)
		if err != nil {
			return err
		}
		if int(ownedCount) >= BeefTVUserMaxOwnedTeams {
			return ErrBeefTVUserOwnedTeamCapReached
		}
		t, err := createBeefTVTeamWithDB(tx, ownerUserID, name, nowUnix)
		if err != nil {
			return err
		}
		created = t
		return nil
	})
	return created, err
}

func createBeefTVTeamWithDB(tx *gorm.DB, ownerUserID int, name string, nowUnix int64) (*BeefTVTeam, error) {
	cleanName, err := validateBeefTVTeamName(name)
	if err != nil {
		return nil, err
	}
	pubID, err := generateBeefTVPublicID("team_", 8)
	if err != nil {
		return nil, err
	}
	team := BeefTVTeam{
		PublicID:    pubID,
		Name:        cleanName,
		OwnerUserID: ownerUserID,
		Status:      BeefTVTeamStatusActive,
		CreatedAt:   nowUnix,
		UpdatedAt:   nowUnix,
	}
	if err := tx.Create(&team).Error; err != nil {
		return nil, err
	}
	ownerMember := BeefTVTeamMember{
		TeamID:     team.ID,
		UserID:     ownerUserID,
		Role:       BeefTVTeamRoleOwner,
		Status:     BeefTVTeamMemberStatusActive,
		LimitMode:  BeefTVLimitModeUnlimited,
		UsageMonth: BeefTVBillingMonthCST(time.Unix(nowUnix, 0)),
		JoinedAt:   nowUnix,
		UpdatedAt:  nowUnix,
	}
	if err := tx.Create(&ownerMember).Error; err != nil {
		return nil, err
	}
	return &team, nil
}

// CreateBeefTVTeamForAdmin creates a team directly (used by root/admin accounts or tests with an explicit membership grant).
func CreateBeefTVTeamForAdmin(ownerUserID int, name string, seatLimit int, durationDays int, now time.Time) (*BeefTVTeam, *BeefTVMembership, error) {
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	if seatLimit < 1 {
		seatLimit = 5
	}
	if durationDays <= 0 {
		durationDays = 365
	}
	var team *BeefTVTeam
	var membership *BeefTVMembership
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := ensureDefaultBeefTVMembershipPlansWithDB(tx); err != nil {
			return err
		}
		t, err := createBeefTVTeamWithDB(tx, ownerUserID, name, nowUnix)
		if err != nil {
			return err
		}
		plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, BeefTVPlanStudio)
		if pErr != nil {
			return pErr
		}
		extra := seatLimit - plan.IncludedSeats
		if extra < 0 {
			extra = 0
		}
		end := nowUnix + int64(durationDays)*86400
		m := BeefTVMembership{
			OwnerType:            BeefTVMembershipOwnerTeam,
			OwnerID:              t.ID,
			PlanCode:             plan.Code,
			BillingCycle:         BeefTVBillingCycleManual,
			Status:               BeefTVMembershipStatusActive,
			SeatLimit:            seatLimit,
			ExtraSeats:           extra,
			StorageLimitBytes:    plan.StorageLimitBytes,
			MonthlyDownloadBytes: plan.MonthlyDownloadBytes,
			VersionHistoryDays:   plan.VersionHistoryDays,
			CurrentPeriodStart:   nowUnix,
			CurrentPeriodEnd:     end,
			GraceUntil:           end + int64(BeefTVMembershipGraceDays)*86400,
			Source:               "admin_grant",
			Note:                 "管理员创建团队空间",
			CreatedAt:            nowUnix,
			UpdatedAt:            nowUnix,
		}
		if err := tx.Create(&m).Error; err != nil {
			return err
		}
		if err := ensureTeamCloudSyncOwnerSeatWithDB(tx, t.ID, nowUnix); err != nil {
			return err
		}
		team = t
		membership = &m
		return nil
	})
	return team, membership, err
}

func GetBeefTVTeamByID(teamID int) (*BeefTVTeam, error) {
	if teamID <= 0 {
		return nil, ErrBeefTVTeamNotFound
	}
	var team BeefTVTeam
	err := DB.First(&team, teamID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrBeefTVTeamNotFound
	}
	if err != nil {
		return nil, err
	}
	return &team, nil
}

func GetBeefTVTeamByPublicID(publicID string) (*BeefTVTeam, error) {
	publicID = strings.TrimSpace(publicID)
	if publicID == "" {
		return nil, ErrBeefTVTeamNotFound
	}
	var team BeefTVTeam
	err := DB.Where("public_id = ?", publicID).First(&team).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrBeefTVTeamNotFound
	}
	if err != nil {
		return nil, err
	}
	return &team, nil
}

func GetBeefTVTeamMember(teamID, userID int) (*BeefTVTeamMember, error) {
	var m BeefTVTeamMember
	err := DB.Where("team_id = ? AND user_id = ?", teamID, userID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrBeefTVTeamMemberNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Team exclusions apply to public model IDs before upstream channel mapping.
func TeamModelExcluded(excluded []string, name string) bool {
	if len(excluded) == 0 {
		return false
	}
	name = strings.ToLower(strings.TrimSpace(name))
	base, _ := ratio_setting.CompactBaseModelName(name)
	match := ratio_setting.FormatMatchingModelName(base)
	for _, denied := range excluded {
		if strings.EqualFold(denied, name) || strings.EqualFold(denied, base) || strings.EqualFold(denied, match) {
			return true
		}
	}
	return false
}

// BeefTVTeamBillingState is the live authorization & balance snapshot used by TokenAuth and BillingSession.
type BeefTVTeamBillingState struct {
	Team             BeefTVTeam
	Member           BeefTVTeamMember
	EffectiveQuota   int64 // min(team.Quota, memberRemainingLimit)
	MemberHasLimit   bool
	MemberRemaining  int64
	CurrentMonthUsed int64
}

// GetBeefTVTeamBillingState validates active team + active unfrozen membership and computes available spend.
func GetBeefTVTeamBillingState(teamID, userID int, now time.Time) (*BeefTVTeamBillingState, error) {
	if teamID <= 0 {
		return nil, ErrBeefTVTeamNotFound
	}
	if now.IsZero() {
		now = time.Now()
	}
	var team BeefTVTeam
	if err := DB.First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBeefTVTeamNotFound
		}
		return nil, err
	}
	if team.Status != BeefTVTeamStatusActive {
		return nil, ErrBeefTVTeamInactive
	}
	var member BeefTVTeamMember
	if err := DB.Where("team_id = ? AND user_id = ?", teamID, userID).First(&member).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBeefTVTeamMemberNotFound
		}
		return nil, err
	}
	switch member.Status {
	case BeefTVTeamMemberStatusActive:
	case BeefTVTeamMemberStatusFrozen:
		return nil, ErrBeefTVTeamMemberFrozen
	default:
		return nil, ErrBeefTVTeamMemberNotFound
	}
	effQuota := team.Quota
	memberRem, hasLimit := member.EffectiveRemainingLimit(now)
	if hasLimit && memberRem < effQuota {
		effQuota = memberRem
	}
	return &BeefTVTeamBillingState{
		Team:             team,
		Member:           member,
		EffectiveQuota:   effQuota,
		MemberHasLimit:   hasLimit,
		MemberRemaining:  memberRem,
		CurrentMonthUsed: member.EffectiveMonthUsed(now),
	}, nil
}

// BeefTVTeamSummary combines team metadata, membership plan, and caller's own member state.
type BeefTVTeamSummary struct {
	Team              BeefTVTeam                 `json:"team"`
	Member            BeefTVTeamMember           `json:"my_member"`
	Membership        *EffectiveBeefTVMembership `json:"membership"`
	SeatUsed          int64                      `json:"seat_used"`
	MemberCount       int64                      `json:"member_count"`
	CloudSyncSeatUsed int64                      `json:"cloud_sync_seat_used"`
}

func ListUserBeefTVTeams(userID int, now time.Time) ([]BeefTVTeamSummary, error) {
	if userID <= 0 {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var memberships []BeefTVTeamMember
	if err := DB.Where("user_id = ? AND status IN ?", userID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).
		Order("joined_at DESC, id DESC").
		Find(&memberships).Error; err != nil {
		return nil, err
	}
	if len(memberships) == 0 {
		return []BeefTVTeamSummary{}, nil
	}
	teamIDs := make([]int, 0, len(memberships))
	for _, m := range memberships {
		teamIDs = append(teamIDs, m.TeamID)
	}
	var teams []BeefTVTeam
	if err := DB.Where("id IN ?", teamIDs).Find(&teams).Error; err != nil {
		return nil, err
	}
	teamByID := make(map[int]BeefTVTeam, len(teams))
	for _, t := range teams {
		teamByID[t.ID] = t
	}
	out := make([]BeefTVTeamSummary, 0, len(memberships))
	for _, m := range memberships {
		t, ok := teamByID[m.TeamID]
		if !ok {
			continue
		}
		memberCount, _ := countTeamMembersWithDB(DB, t.ID)
		cloudSyncSeatUsed, _ := countTeamCloudSyncSeatsWithDB(DB, t.ID)
		effPlan, _ := ResolveEffectiveTeamMembership(t.ID, now.Unix())
		mCopy := m
		mCopy.MonthUsedQuota = mCopy.EffectiveMonthUsed(now)
		mCopy.UsageMonth = BeefTVBillingMonthCST(now)
		out = append(out, BeefTVTeamSummary{
			Team:              t,
			Member:            mCopy,
			Membership:        effPlan,
			SeatUsed:          cloudSyncSeatUsed,
			MemberCount:       memberCount,
			CloudSyncSeatUsed: cloudSyncSeatUsed,
		})
	}
	return out, nil
}

// GetBeefTVTeamsMapByIDs returns a map[teamID]BeefTVTeam for enriching token lists.
func GetBeefTVTeamsMapByIDs(teamIDs []int) (map[int]BeefTVTeam, error) {
	out := make(map[int]BeefTVTeam)
	if len(teamIDs) == 0 {
		return out, nil
	}
	var teams []BeefTVTeam
	if err := DB.Where("id IN ?", teamIDs).Find(&teams).Error; err != nil {
		return nil, err
	}
	for _, t := range teams {
		out[t.ID] = t
	}
	return out, nil
}

func UpdateBeefTVTeamName(teamPublicID string, actorUserID int, newName string) (*BeefTVTeam, error) {
	cleanName, err := validateBeefTVTeamName(newName)
	if err != nil {
		return nil, err
	}
	var updated BeefTVTeam
	err = DB.Transaction(func(tx *gorm.DB) error {
		var team BeefTVTeam
		if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(teamPublicID)).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		var actor BeefTVTeamMember
		if err := tx.Where("team_id = ? AND user_id = ? AND status = ?", team.ID, actorUserID, BeefTVTeamMemberStatusActive).First(&actor).Error; err != nil {
			return ErrBeefTVTeamPermissionDenied
		}
		if actor.Role != BeefTVTeamRoleOwner && actor.Role != BeefTVTeamRoleAdmin {
			return ErrBeefTVTeamPermissionDenied
		}
		team.Name = cleanName
		team.UpdatedAt = time.Now().Unix()
		if err := tx.Save(&team).Error; err != nil {
			return err
		}
		updated = team
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// TransferBeefTVTeamWallet atomically moves quota between the team owner's personal enterprise wallet
// and the team's shared compute pool. direction must be "to_team" or "to_personal".
func TransferBeefTVTeamWallet(teamPublicID string, ownerUserID int, direction string, amountQuota int64, note string, requestID string, now time.Time) (*BeefTVTeam, *BeefTVTeamWalletLedger, error) {
	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction == "" {
		direction = "to_team"
	}
	if direction != "to_team" && direction != "to_personal" {
		return nil, nil, ErrBeefTVTeamInvalidTransfer
	}
	if amountQuota <= 0 || amountQuota > BeefTVMaxSingleTransferQuota || amountQuota > int64(math.MaxInt) {
		return nil, nil, ErrBeefTVTeamInvalidTransfer
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	reqID, err := validateBeefTVRequestID(requestID)
	if err != nil {
		return nil, nil, err
	}
	note = truncateBeefTVRunes(note, 200)

	expectedEntryType := BeefTVLedgerTransferIn
	expectedDelta := amountQuota
	if direction == "to_personal" {
		expectedEntryType = BeefTVLedgerTransferOut
		expectedDelta = -amountQuota
	}

	var updatedTeam BeefTVTeam
	var ledger BeefTVTeamWalletLedger
	err = DB.Transaction(func(tx *gorm.DB) error {
		var team BeefTVTeam
		if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(teamPublicID)).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		if team.OwnerUserID != ownerUserID {
			return ErrBeefTVTeamPermissionDenied
		}
		if reqID != "" {
			var existing BeefTVTeamWalletLedger
			if findErr := tx.Where("request_id = ?", reqID).First(&existing).Error; findErr == nil {
				if existing.TeamID != team.ID || existing.ActorUserID != ownerUserID || existing.EntryType != expectedEntryType || existing.DeltaQuota != expectedDelta {
					return fmt.Errorf("%w: 重复的划转请求标识且参数不一致", ErrBeefTVInvalidInput)
				}
				updatedTeam = team
				ledger = existing
				return nil
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}

		var entryType string
		var delta int64
		if common.IsBizEdition() {
			return fmt.Errorf("%w: 企业积分版暂不支持个人积分与团队余额池互转", ErrBeefTVInvalidInput)
		}
		if direction == "to_team" {
			if team.Status != BeefTVTeamStatusActive {
				return ErrBeefTVTeamInactive
			}
			if err := DecreaseUserQuotaStrictForMarketWithDB(tx, ownerUserID, WalletMarketEnterprise, int(amountQuota)); err != nil {
				return err
			}
			res := tx.Model(&BeefTVTeam{}).Where("id = ? AND status = ?", team.ID, BeefTVTeamStatusActive).Updates(map[string]any{
				"quota":      gorm.Expr("quota + ?", amountQuota),
				"updated_at": nowUnix,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrBeefTVTeamInactive
			}
			team.Quota += amountQuota
			team.UpdatedAt = nowUnix
			entryType = BeefTVLedgerTransferIn
			delta = amountQuota
			if note == "" {
				note = "从负责人个人余额转入团队余额池"
			}
		} else {
			res := tx.Model(&BeefTVTeam{}).Where("id = ? AND quota >= ?", team.ID, amountQuota).Updates(map[string]any{
				"quota":      gorm.Expr("quota - ?", amountQuota),
				"updated_at": nowUnix,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrBeefTVTeamQuotaInsufficient
			}
			if err := IncreaseUserQuotaForMarketWithDB(tx, ownerUserID, WalletMarketEnterprise, int(amountQuota)); err != nil {
				return err
			}
			team.Quota -= amountQuota
			team.UpdatedAt = nowUnix
			entryType = BeefTVLedgerTransferOut
			delta = -amountQuota
			if note == "" {
				note = "从团队余额池退回负责人个人余额"
			}
		}

		var reqIDPtr *string
		if reqID != "" {
			r := reqID
			reqIDPtr = &r
		}
		ledger = BeefTVTeamWalletLedger{
			TeamID:       team.ID,
			ActorUserID:  ownerUserID,
			EntryType:    entryType,
			DeltaQuota:   delta,
			BalanceAfter: team.Quota,
			RequestID:    reqIDPtr,
			Note:         note,
			CreatedAt:    nowUnix,
		}
		if err := tx.Create(&ledger).Error; err != nil {
			return err
		}
		updatedTeam = team
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &updatedTeam, &ledger, nil
}

type BeefTVCreateInviteParams struct {
	TeamPublicID      string
	ActorUserID       int
	Role              string // "admin" or "member"
	LimitMode         string
	SpendLimitQuota   int64
	StorageLimitBytes int64
	CloudSyncEnabled  bool
	MaxUses           int
	ExpiresHours      int
	Note              string
}

// CreateBeefTVTeamInvite creates a hashed team invite and returns the plaintext invite code ONCE.
func CreateBeefTVTeamInvite(params BeefTVCreateInviteParams, now time.Time) (*BeefTVTeamInvite, string, error) {
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	role := strings.ToLower(strings.TrimSpace(params.Role))
	if role == "" {
		role = BeefTVTeamRoleMember
	}
	if role != BeefTVTeamRoleMember && role != BeefTVTeamRoleAdmin {
		return nil, "", ErrBeefTVTeamPermissionDenied
	}
	limitMode, spendLimit, err := validateBeefTVLimit(params.LimitMode, params.SpendLimitQuota)
	if err != nil {
		return nil, "", err
	}
	if err := ValidateCloudSyncStorageLimitBytes(params.StorageLimitBytes); err != nil {
		return nil, "", err
	}
	maxUses := params.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}
	if maxUses > 50 {
		return nil, "", errors.New("单条邀请链接最多允许使用 50 次")
	}
	expiresHours := params.ExpiresHours
	if expiresHours <= 0 {
		expiresHours = 24 * 7
	}
	if expiresHours > 24*30 {
		expiresHours = 24 * 30
	}
	note := strings.TrimSpace(params.Note)
	if len([]rune(note)) > 100 {
		note = string([]rune(note)[:100])
	}

	rawCode, err := generateBeefTVPublicID("btv_inv_", 16)
	if err != nil {
		return nil, "", err
	}
	tokenHash := HashBeefTVInviteCode(rawCode)
	tokenPrefix := rawCode[:14] + "..."

	var invite BeefTVTeamInvite
	err = DB.Transaction(func(tx *gorm.DB) error {
		var team BeefTVTeam
		if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(params.TeamPublicID)).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		if team.Status != BeefTVTeamStatusActive {
			return ErrBeefTVTeamInactive
		}
		var actor BeefTVTeamMember
		if err := tx.Where("team_id = ? AND user_id = ? AND status = ?", team.ID, params.ActorUserID, BeefTVTeamMemberStatusActive).First(&actor).Error; err != nil {
			return ErrBeefTVTeamPermissionDenied
		}
		if actor.Role != BeefTVTeamRoleOwner && actor.Role != BeefTVTeamRoleAdmin {
			return ErrBeefTVTeamPermissionDenied
		}
		// Only owner can invite admins.
		if role == BeefTVTeamRoleAdmin && actor.Role != BeefTVTeamRoleOwner {
			return ErrBeefTVTeamPermissionDenied
		}
		effPlan, pErr := ResolveEffectiveTeamMembershipWithDB(tx, team.ID, nowUnix)
		if pErr != nil {
			return pErr
		}
		memberCount, mErr := countTeamMembersWithDB(tx, team.ID)
		if mErr != nil {
			return mErr
		}
		if int(memberCount) >= EffectiveTeamMemberCap(effPlan) {
			return ErrBeefTVTeamMemberCapReached
		}
		if params.CloudSyncEnabled {
			if err := verifyTeamCloudSyncSeatAssignableTx(tx, team.ID, effPlan, nowUnix); err != nil {
				return err
			}
		}

		invite = BeefTVTeamInvite{
			TeamID:            team.ID,
			InviterUserID:     params.ActorUserID,
			Role:              role,
			LimitMode:         limitMode,
			SpendLimitQuota:   spendLimit,
			StorageLimitBytes: params.StorageLimitBytes,
			CloudSyncEnabled:  params.CloudSyncEnabled,
			TokenHash:         tokenHash,
			TokenPrefix:       tokenPrefix,
			MaxUses:           maxUses,
			UsedCount:         0,
			Status:            BeefTVInviteStatusActive,
			Note:              note,
			ExpiresAt:         nowUnix + int64(expiresHours)*3600,
			CreatedAt:         nowUnix,
			UpdatedAt:         nowUnix,
		}
		return tx.Create(&invite).Error
	})
	if err != nil {
		return nil, "", err
	}
	return &invite, rawCode, nil
}

// AcceptBeefTVTeamInvite atomically consumes an invite code, verifies seat cap, and adds the user.
func AcceptBeefTVTeamInvite(rawCode string, userID int, now time.Time) (*BeefTVTeam, *BeefTVTeamMember, error) {
	if userID <= 0 || strings.TrimSpace(rawCode) == "" {
		return nil, nil, ErrBeefTVTeamInviteInvalid
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	tokenHash := HashBeefTVInviteCode(rawCode)
	currentMonth := BeefTVBillingMonthCST(now)

	var joinedTeam BeefTVTeam
	var joinedMember BeefTVTeamMember
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Look up invite first to obtain team_id, then lock team -> invite -> members in canonical order.
		var inviteRef BeefTVTeamInvite
		if err := tx.Where("token_hash = ?", tokenHash).First(&inviteRef).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamInviteInvalid
			}
			return err
		}
		var team BeefTVTeam
		if err := forUpdateTx(tx).First(&team, inviteRef.TeamID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		if team.Status != BeefTVTeamStatusActive {
			return ErrBeefTVTeamInactive
		}
		// Touch team row to serialize SQLite concurrent invite acceptances against seat limit.
		if err := tx.Model(&BeefTVTeam{}).Where("id = ?", team.ID).Update("updated_at", nowUnix).Error; err != nil {
			return err
		}
		var invite BeefTVTeamInvite
		if err := forUpdateTx(tx).First(&invite, inviteRef.ID).Error; err != nil {
			return ErrBeefTVTeamInviteInvalid
		}
		if invite.Status != BeefTVInviteStatusActive || invite.ExpiresAt <= nowUnix || invite.UsedCount >= invite.MaxUses {
			return ErrBeefTVTeamInviteInvalid
		}

		var existingMember BeefTVTeamMember
		hasExisting := false
		if err := tx.Where("team_id = ? AND user_id = ?", team.ID, userID).First(&existingMember).Error; err == nil {
			hasExisting = true
			if existingMember.Status == BeefTVTeamMemberStatusRevoked {
				return ErrBeefTVTeamMemberRevoked
			}
			if existingMember.Status == BeefTVTeamMemberStatusActive || existingMember.Status == BeefTVTeamMemberStatusFrozen {
				return ErrBeefTVTeamAlreadyMember
			}
			// Prevent a removed/previously-frozen member from self-rejoining with an old invite
			// created before they left/were removed (stops cap-bypass & self-unfreeze loops).
			if invite.CreatedAt <= existingMember.UpdatedAt {
				return ErrBeefTVTeamInviteInvalid
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		effPlan, pErr := ResolveEffectiveTeamMembershipWithDB(tx, team.ID, nowUnix)
		if pErr != nil {
			return pErr
		}
		memberCount, mErr := countTeamMembersWithDB(tx, team.ID)
		if mErr != nil {
			return mErr
		}
		if int(memberCount) >= EffectiveTeamMemberCap(effPlan) {
			return ErrBeefTVTeamMemberCapReached
		}

		grantCloudSync := false
		if invite.CloudSyncEnabled {
			if effPlan != nil && effPlan.Status == BeefTVMembershipStatusActive {
				seatUsed, sErr := countTeamCloudSyncSeatsWithDB(tx, team.ID)
				if sErr != nil {
					return sErr
				}
				if int(seatUsed) < effPlan.SeatLimit {
					grantCloudSync = true
				}
			}
		}

		// Conditionally consume one invite use (SQLite + PG/MySQL safe).
		nextUsed := invite.UsedCount + 1
		nextStatus := invite.Status
		if nextUsed >= invite.MaxUses {
			nextStatus = BeefTVInviteStatusExhausted
		}
		res := tx.Model(&BeefTVTeamInvite{}).
			Where("id = ? AND status = ? AND used_count = ? AND used_count < max_uses", invite.ID, BeefTVInviteStatusActive, invite.UsedCount).
			Updates(map[string]any{
				"used_count": nextUsed,
				"status":     nextStatus,
				"updated_at": nowUnix,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrBeefTVTeamInviteInvalid
		}

		if hasExisting {
			existingMember.Role = invite.Role
			existingMember.Status = BeefTVTeamMemberStatusActive
			existingMember.LimitMode = invite.LimitMode
			existingMember.SpendLimitQuota = invite.SpendLimitQuota
			existingMember.StorageLimitBytes = invite.StorageLimitBytes
			existingMember.CloudSyncEnabled = grantCloudSync
			// Preserve historical TotalUsedQuota, RequestCount, ExcludedModels, and same-month MonthUsedQuota
			// so leaving and re-joining can never wipe audit history, reset spend caps, or bypass model exclusions.
			if existingMember.UsageMonth != currentMonth {
				existingMember.MonthUsedQuota = 0
				existingMember.UsageMonth = currentMonth
			}
			existingMember.JoinedAt = nowUnix
			existingMember.UpdatedAt = nowUnix
			if err := tx.Save(&existingMember).Error; err != nil {
				return err
			}
			joinedMember = existingMember
		} else {
			created := BeefTVTeamMember{
				TeamID:            team.ID,
				UserID:            userID,
				Role:              invite.Role,
				Status:            BeefTVTeamMemberStatusActive,
				LimitMode:         invite.LimitMode,
				SpendLimitQuota:   invite.SpendLimitQuota,
				StorageLimitBytes: invite.StorageLimitBytes,
				CloudSyncEnabled:  grantCloudSync,
				UsageMonth:        currentMonth,
				JoinedAt:          nowUnix,
				UpdatedAt:         nowUnix,
			}
			if err := tx.Create(&created).Error; err != nil {
				return err
			}
			joinedMember = created
		}
		joinedTeam = team
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &joinedTeam, &joinedMember, nil
}

func RevokeBeefTVTeamInvite(teamPublicID string, actorUserID int, inviteID int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var team BeefTVTeam
		if err := tx.Where("public_id = ?", strings.TrimSpace(teamPublicID)).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		var actor BeefTVTeamMember
		if err := tx.Where("team_id = ? AND user_id = ? AND status = ?", team.ID, actorUserID, BeefTVTeamMemberStatusActive).First(&actor).Error; err != nil {
			return ErrBeefTVTeamPermissionDenied
		}
		if actor.Role != BeefTVTeamRoleOwner && actor.Role != BeefTVTeamRoleAdmin {
			return ErrBeefTVTeamPermissionDenied
		}
		res := tx.Model(&BeefTVTeamInvite{}).
			Where("id = ? AND team_id = ? AND status = ?", inviteID, team.ID, BeefTVInviteStatusActive).
			Updates(map[string]any{"status": BeefTVInviteStatusRevoked, "updated_at": time.Now().Unix()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrBeefTVTeamInviteInvalid
		}
		return nil
	})
}

type BeefTVUpdateMemberParams struct {
	TeamPublicID      string
	ActorUserID       int
	TargetUserID      int
	Role              *string
	Status            *string
	ConfirmRevocation bool
	LimitMode         *string
	SpendLimitQuota   *int64
	ExcludedModels    *[]string
	StorageLimitBytes *int64
	CloudSyncEnabled  *bool
}

func UpdateBeefTVTeamMember(params BeefTVUpdateMemberParams) (*BeefTVTeamMember, error) {
	nowUnix := time.Now().Unix()
	var updated BeefTVTeamMember
	err := DB.Transaction(func(tx *gorm.DB) error {
		var team BeefTVTeam
		if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(params.TeamPublicID)).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		// Touch team row to serialize SQLite concurrent cloud-sync seat grants.
		if params.CloudSyncEnabled != nil && *params.CloudSyncEnabled {
			if err := tx.Model(&BeefTVTeam{}).Where("id = ?", team.ID).Update("updated_at", nowUnix).Error; err != nil {
				return err
			}
		}
		var actor BeefTVTeamMember
		if err := tx.Where("team_id = ? AND user_id = ? AND status = ?", team.ID, params.ActorUserID, BeefTVTeamMemberStatusActive).First(&actor).Error; err != nil {
			return ErrBeefTVTeamPermissionDenied
		}
		if actor.Role != BeefTVTeamRoleOwner && actor.Role != BeefTVTeamRoleAdmin {
			return ErrBeefTVTeamPermissionDenied
		}
		var target BeefTVTeamMember
		if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ? AND status IN ?", team.ID, params.TargetUserID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamMemberNotFound
			}
			return err
		}
		// Admins can only manage regular members.
		if actor.Role == BeefTVTeamRoleAdmin && target.Role != BeefTVTeamRoleMember {
			return ErrBeefTVTeamPermissionDenied
		}

		if params.Role != nil {
			nextRole := strings.ToLower(strings.TrimSpace(*params.Role))
			if nextRole != BeefTVTeamRoleAdmin && nextRole != BeefTVTeamRoleMember {
				return ErrBeefTVTeamPermissionDenied
			}
			if target.Role == BeefTVTeamRoleOwner {
				return ErrBeefTVTeamCannotModifyOwner
			}
			if actor.Role != BeefTVTeamRoleOwner {
				return ErrBeefTVTeamPermissionDenied
			}
			target.Role = nextRole
		}

		if params.Status != nil {
			nextStatus := strings.ToLower(strings.TrimSpace(*params.Status))
			if target.Role == BeefTVTeamRoleOwner && nextStatus != BeefTVTeamMemberStatusActive {
				return ErrBeefTVTeamCannotModifyOwner
			}
			switch nextStatus {
			case BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen:
			case BeefTVTeamMemberStatusRevoked:
				if actor.Role != BeefTVTeamRoleOwner {
					return ErrBeefTVTeamPermissionDenied
				}
				if !params.ConfirmRevocation {
					return fmt.Errorf("%w: 请确认注销团队成员资格", ErrBeefTVInvalidInput)
				}
				target.CloudSyncEnabled = false
			default:
				return fmt.Errorf("%w: 无效的成员状态", ErrBeefTVInvalidInput)
			}
			target.Status = nextStatus
		}

		if params.LimitMode != nil || params.SpendLimitQuota != nil {
			mode := target.LimitMode
			if params.LimitMode != nil {
				mode = *params.LimitMode
			}
			limitVal := target.SpendLimitQuota
			if params.SpendLimitQuota != nil {
				limitVal = *params.SpendLimitQuota
			}
			validMode, validLimit, lErr := validateBeefTVLimit(mode, limitVal)
			if lErr != nil {
				return lErr
			}
			target.LimitMode = validMode
			target.SpendLimitQuota = validLimit
		}

		if params.StorageLimitBytes != nil {
			if err := ValidateCloudSyncStorageLimitBytes(*params.StorageLimitBytes); err != nil {
				return err
			}
			target.StorageLimitBytes = *params.StorageLimitBytes
		}

		if params.CloudSyncEnabled != nil {
			wantSeat := *params.CloudSyncEnabled
			if wantSeat && !target.CloudSyncEnabled {
				if team.Status != BeefTVTeamStatusActive {
					return ErrBeefTVTeamInactive
				}
				if target.Status != BeefTVTeamMemberStatusActive {
					return fmt.Errorf("%w: 已停用的成员无法分配云同步席位，请先恢复正常状态", ErrBeefTVInvalidInput)
				}
				if err := verifyTeamCloudSyncSeatAssignableTx(tx, team.ID, nil, nowUnix); err != nil {
					return err
				}
			}
			target.CloudSyncEnabled = wantSeat
		}

		target.UpdatedAt = nowUnix
		updates := map[string]any{
			"role":                target.Role,
			"status":              target.Status,
			"limit_mode":          target.LimitMode,
			"spend_limit_quota":   target.SpendLimitQuota,
			"storage_limit_bytes": target.StorageLimitBytes,
			"cloud_sync_enabled":  target.CloudSyncEnabled,
			"updated_at":          target.UpdatedAt,
		}
		if params.ExcludedModels != nil {
			if target.Role == BeefTVTeamRoleOwner {
				return ErrBeefTVTeamCannotModifyOwner
			}
			names := *params.ExcludedModels
			if len(names) > 1000 {
				return fmt.Errorf("%w: 最多排除 1000 个模型", ErrBeefTVInvalidInput)
			}
			target.ExcludedModels = make([]string, 0, len(names))
			seen := make(map[string]bool, len(names))
			for _, raw := range names {
				name := strings.TrimSpace(raw)
				if name == "" || len(name) > 255 || strings.ContainsAny(name, "\x00\r\n") {
					return fmt.Errorf("%w: 无效的模型名称", ErrBeefTVInvalidInput)
				}
				key := strings.ToLower(name)
				if !seen[key] {
					seen[key] = true
					target.ExcludedModels = append(target.ExcludedModels, name)
				}
			}
			encoded, err := common.Marshal(target.ExcludedModels)
			if err != nil || len(encoded) > 65535 {
				return fmt.Errorf("%w: 模型列表过长", ErrBeefTVInvalidInput)
			}
			updates["excluded_models"] = string(encoded)
		}
		if err := tx.Model(&BeefTVTeamMember{}).Where("id = ?", target.ID).Updates(updates).Error; err != nil {
			return err
		}
		updated = target
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func RemoveBeefTVTeamMember(teamPublicID string, actorUserID int, targetUserID int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var team BeefTVTeam
		if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(teamPublicID)).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamNotFound
			}
			return err
		}
		selfLeave := actorUserID == targetUserID
		var actor BeefTVTeamMember
		actorQuery := tx.Where("team_id = ? AND user_id = ?", team.ID, actorUserID)
		if selfLeave {
			actorQuery = actorQuery.Where("status IN ?", []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen})
		} else {
			actorQuery = actorQuery.Where("status = ?", BeefTVTeamMemberStatusActive)
		}
		if err := actorQuery.First(&actor).Error; err != nil {
			return ErrBeefTVTeamPermissionDenied
		}
		var target BeefTVTeamMember
		if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ? AND status IN ?", team.ID, targetUserID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamMemberNotFound
			}
			return err
		}
		if target.Role == BeefTVTeamRoleOwner {
			return ErrBeefTVTeamCannotModifyOwner
		}
		// Allow a member/admin (even if frozen) to leave voluntarily, or owner to remove admin/member, or admin to remove member.
		if !selfLeave {
			if actor.Role == BeefTVTeamRoleMember {
				return ErrBeefTVTeamPermissionDenied
			}
			if actor.Role == BeefTVTeamRoleAdmin && target.Role != BeefTVTeamRoleMember {
				return ErrBeefTVTeamPermissionDenied
			}
		}
		return tx.Model(&BeefTVTeamMember{}).Where("id = ?", target.ID).Updates(map[string]any{
			"status":             BeefTVTeamMemberStatusRemoved,
			"cloud_sync_enabled": false,
			"updated_at":         time.Now().Unix(),
		}).Error
	})
}

// ---------------------------------------------------------------------------
// Atomic Team Compute Billing Primitives (Sync Relay + Async Tasks)
// ---------------------------------------------------------------------------

// DecreaseTeamQuotaStrict atomically reserves compute quota from a team's shared pool
// and enforces the member's active status & spend cap (with CST natural-month rollover).
func DecreaseTeamQuotaStrict(teamID, userID int, amount int64, now time.Time) (string, error) {
	var billingMonth string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		billingMonth, txErr = DecreaseTeamQuotaStrictWithDB(tx, teamID, userID, amount, now)
		return txErr
	})
	return billingMonth, err
}

// DecreaseTeamQuotaStrictWithDB joins an existing transaction (e.g. async video/image task reservation).
func DecreaseTeamQuotaStrictWithDB(tx *gorm.DB, teamID, userID int, amount int64, now time.Time, models ...string) (string, error) {
	if tx == nil {
		return "", errors.New("database transaction is nil")
	}
	if teamID <= 0 || userID <= 0 {
		return "", ErrBeefTVTeamNotFound
	}
	if amount < 0 {
		return "", errors.New("quota cannot be negative")
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	billingMonth := BeefTVBillingMonthCST(now)

	var team BeefTVTeam
	if err := forUpdateTx(tx).First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrBeefTVTeamNotFound
		}
		return "", err
	}
	if team.Status != BeefTVTeamStatusActive {
		return "", ErrBeefTVTeamInactive
	}
	if team.Quota < amount || (amount == 0 && team.Quota < 0) {
		return "", ErrBeefTVTeamQuotaInsufficient
	}

	// Conditional UPDATE on team first: acquires the SQLite writer lock (in addition to
	// FOR UPDATE on Postgres/MySQL) before reading member counters so concurrent debits
	// on the same team serialize cleanly. Any subsequent member error rolls back this debit.
	teamRes := tx.Model(&BeefTVTeam{}).
		Where("id = ? AND status = ? AND quota >= ?", teamID, BeefTVTeamStatusActive, amount).
		Updates(map[string]any{
			"quota":         gorm.Expr("quota - ?", amount),
			"used_quota":    gorm.Expr("used_quota + ?", amount),
			"request_count": gorm.Expr("request_count + 1"),
			"updated_at":    nowUnix,
		})
	if teamRes.Error != nil {
		return "", teamRes.Error
	}
	if teamRes.RowsAffected != 1 {
		return "", ErrBeefTVTeamQuotaInsufficient
	}

	var member BeefTVTeamMember
	if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ?", teamID, userID).First(&member).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrBeefTVTeamMemberNotFound
		}
		return "", err
	}
	switch member.Status {
	case BeefTVTeamMemberStatusActive:
	case BeefTVTeamMemberStatusFrozen:
		return "", ErrBeefTVTeamMemberFrozen
	default:
		return "", ErrBeefTVTeamMemberNotFound
	}

	for _, name := range models {
		if TeamModelExcluded(member.ExcludedModels, name) {
			return "", ErrBeefTVTeamModelExcluded
		}
	}
	monthUsed := member.EffectiveMonthUsed(now)
	switch member.LimitMode {
	case BeefTVLimitModeTotal:
		if member.TotalUsedQuota+amount > member.SpendLimitQuota || (amount == 0 && member.TotalUsedQuota > member.SpendLimitQuota) {
			return "", ErrBeefTVTeamMemberLimitExceeded
		}
	case BeefTVLimitModeMonthly:
		if monthUsed+amount > member.SpendLimitQuota || (amount == 0 && monthUsed > member.SpendLimitQuota) {
			return "", ErrBeefTVTeamMemberLimitExceeded
		}
	}

	// Conditional UPDATE on member enforces cap + atomic CST natural-month rollover without
	// relying on MySQL UPDATE SET column evaluation order (team & member rows are exclusively locked).
	nextMonthUsed := monthUsed + amount
	memberQuery := tx.Model(&BeefTVTeamMember{}).
		Where("id = ? AND status = ?", member.ID, BeefTVTeamMemberStatusActive)
	switch member.LimitMode {
	case BeefTVLimitModeTotal:
		memberQuery = memberQuery.Where("total_used_quota + ? <= spend_limit_quota", amount)
	case BeefTVLimitModeMonthly:
		memberQuery = memberQuery.Where("(CASE WHEN usage_month = ? THEN month_used_quota ELSE 0 END) + ? <= spend_limit_quota", billingMonth, amount)
	}
	memberRes := memberQuery.Updates(map[string]any{
		"total_used_quota": gorm.Expr("total_used_quota + ?", amount),
		"month_used_quota": nextMonthUsed,
		"usage_month":      billingMonth,
		"request_count":    gorm.Expr("request_count + 1"),
		"updated_at":       nowUnix,
	})
	if memberRes.Error != nil {
		return "", memberRes.Error
	}
	if memberRes.RowsAffected != 1 {
		return "", ErrBeefTVTeamMemberLimitExceeded
	}
	return billingMonth, nil
}

// AdjustTeamQuotaSettlement settles a post-run delta (positive overrun or negative refund).
func AdjustTeamQuotaSettlement(teamID, userID int, delta int64, billingMonth string, countDelta int, now time.Time) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		return AdjustTeamQuotaSettlementWithDB(tx, teamID, userID, delta, billingMonth, countDelta, now)
	})
}

// AdjustTeamQuotaSettlementWithDB joins an existing transaction to apply settlement overrun or refund.
func AdjustTeamQuotaSettlementWithDB(tx *gorm.DB, teamID, userID int, delta int64, billingMonth string, countDelta int, now time.Time) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	if delta == 0 && countDelta == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if delta < 0 {
		return RefundTeamQuotaWithDB(tx, teamID, userID, -delta, billingMonth, countDelta < 0, now)
	}
	nowUnix := now.Unix()
	currentMonth := BeefTVBillingMonthCST(now)
	if billingMonth == "" {
		billingMonth = currentMonth
	}

	var team BeefTVTeam
	if err := forUpdateTx(tx).First(&team, teamID).Error; err != nil {
		return err
	}
	teamUpdates := map[string]any{
		"quota":      gorm.Expr("quota - ?", delta),
		"used_quota": gorm.Expr("used_quota + ?", delta),
		"updated_at": nowUnix,
	}
	if countDelta != 0 {
		teamUpdates["request_count"] = gorm.Expr("request_count + ?", countDelta)
	}
	if err := tx.Model(&BeefTVTeam{}).Where("id = ?", teamID).Updates(teamUpdates).Error; err != nil {
		return err
	}

	var member BeefTVTeamMember
	if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ?", teamID, userID).First(&member).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	memberUpdates := map[string]any{
		"total_used_quota": gorm.Expr("total_used_quota + ?", delta),
		"updated_at":       nowUnix,
	}
	if countDelta != 0 {
		memberUpdates["request_count"] = gorm.Expr("request_count + ?", countDelta)
	}
	if member.UsageMonth == billingMonth {
		memberUpdates["month_used_quota"] = gorm.Expr("month_used_quota + ?", delta)
	} else if billingMonth == currentMonth {
		memberUpdates["month_used_quota"] = delta
		memberUpdates["usage_month"] = currentMonth
	}
	return tx.Model(&BeefTVTeamMember{}).Where("id = ?", member.ID).Updates(memberUpdates).Error
}

// RefundTeamQuota returns unused/failed pre-consumed quota back to the team pool.
func RefundTeamQuota(teamID, userID int, amount int64, billingMonth string, decrementRequestCount bool, now time.Time) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		return RefundTeamQuotaWithDB(tx, teamID, userID, amount, billingMonth, decrementRequestCount, now)
	})
}

// RefundTeamQuotaWithDB returns quota to the team pool inside an existing transaction.
// Cross-month refunds return money to team.Quota and reduce TotalUsedQuota without skewing a newer month's MonthUsedQuota.
func RefundTeamQuotaWithDB(tx *gorm.DB, teamID, userID int, amount int64, billingMonth string, decrementRequestCount bool, now time.Time) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	if amount < 0 {
		return errors.New("refund amount cannot be negative")
	}
	if amount == 0 && !decrementRequestCount {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()

	var team BeefTVTeam
	if err := forUpdateTx(tx).First(&team, teamID).Error; err != nil {
		return err
	}
	teamUpdates := map[string]any{
		"quota":      gorm.Expr("quota + ?", amount),
		"used_quota": gorm.Expr("CASE WHEN used_quota >= ? THEN used_quota - ? ELSE 0 END", amount, amount),
		"updated_at": nowUnix,
	}
	if decrementRequestCount {
		teamUpdates["request_count"] = gorm.Expr("CASE WHEN request_count >= 1 THEN request_count - 1 ELSE 0 END")
	}
	if err := tx.Model(&BeefTVTeam{}).Where("id = ?", teamID).Updates(teamUpdates).Error; err != nil {
		return err
	}

	var member BeefTVTeamMember
	if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ?", teamID, userID).First(&member).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	memberUpdates := map[string]any{
		"total_used_quota": gorm.Expr("CASE WHEN total_used_quota >= ? THEN total_used_quota - ? ELSE 0 END", amount, amount),
		"updated_at":       nowUnix,
	}
	if billingMonth != "" && member.UsageMonth == billingMonth {
		memberUpdates["month_used_quota"] = gorm.Expr("CASE WHEN month_used_quota >= ? THEN month_used_quota - ? ELSE 0 END", amount, amount)
	}
	if decrementRequestCount {
		memberUpdates["request_count"] = gorm.Expr("CASE WHEN request_count >= 1 THEN request_count - 1 ELSE 0 END")
	}
	return tx.Model(&BeefTVTeamMember{}).Where("id = ?", member.ID).Updates(memberUpdates).Error
}

// BeefTVTeamMemberView enriches a member row with display user info for owner/admin views.
type BeefTVTeamMemberView struct {
	UserID            int      `json:"user_id"`
	Username          string   `json:"username"`
	DisplayName       string   `json:"display_name"`
	Email             string   `json:"email"`
	Role              string   `json:"role"`
	Status            string   `json:"status"`
	LimitMode         string   `json:"limit_mode"`
	SpendLimitQuota   int64    `json:"spend_limit_quota"`
	ExcludedModels    []string `json:"excluded_models"`
	StorageLimitBytes int64    `json:"storage_limit_bytes"`
	StorageUsedBytes  int64    `json:"storage_used_bytes"`
	CloudSyncEnabled  bool     `json:"cloud_sync_enabled"`
	TotalUsedQuota    int64    `json:"total_used_quota"`
	MonthUsedQuota    int64    `json:"month_used_quota"`
	UsageMonth        string   `json:"usage_month"`
	RequestCount      int64    `json:"request_count"`
	JoinedAt          int64    `json:"joined_at"`
}

func ListBeefTVTeamMemberViews(teamID int, now time.Time) ([]BeefTVTeamMemberView, error) {
	if now.IsZero() {
		now = time.Now()
	}
	currentMonth := BeefTVBillingMonthCST(now)
	var members []BeefTVTeamMember
	if err := DB.Where("team_id = ? AND status IN ?", teamID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).
		Order("CASE role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, joined_at ASC, id ASC").
		Find(&members).Error; err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return []BeefTVTeamMemberView{}, nil
	}
	userIDs := make([]int, 0, len(members))
	for _, m := range members {
		userIDs = append(userIDs, m.UserID)
	}
	var users []User
	if err := DB.Select("id", "username", "display_name", "email").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
		return nil, err
	}
	userMap := make(map[int]User, len(users))
	for _, u := range users {
		userMap[u.Id] = u
	}
	storageUsedByUser := make(map[int]int64)
	if DB.Migrator().HasTable(&CloudSyncBlob{}) {
		var storageRows []struct {
			UploaderUserID int   `gorm:"column:uploader_user_id"`
			UsedBytes      int64 `gorm:"column:used_bytes"`
		}
		if err := DB.Model(&CloudSyncBlob{}).
			Select("uploader_user_id, COALESCE(SUM(size_bytes), 0) AS used_bytes").
			Where("team_id = ? AND uploader_user_id IN ? AND status IN ?", teamID, userIDs, []string{CloudSyncBlobStatusReady, CloudSyncBlobStatusDeleting}).
			Group("uploader_user_id").
			Scan(&storageRows).Error; err == nil {
			for _, r := range storageRows {
				storageUsedByUser[r.UploaderUserID] = r.UsedBytes
			}
		}
	}
	out := make([]BeefTVTeamMemberView, 0, len(members))
	for _, m := range members {
		u := userMap[m.UserID]
		out = append(out, BeefTVTeamMemberView{
			UserID:            m.UserID,
			Username:          u.Username,
			DisplayName:       u.DisplayName,
			Email:             u.Email,
			Role:              m.Role,
			Status:            m.Status,
			LimitMode:         m.LimitMode,
			SpendLimitQuota:   m.SpendLimitQuota,
			ExcludedModels:    m.ExcludedModels,
			StorageLimitBytes: m.StorageLimitBytes,
			StorageUsedBytes:  storageUsedByUser[m.UserID],
			CloudSyncEnabled:  m.CloudSyncEnabled,
			TotalUsedQuota:    m.TotalUsedQuota,
			MonthUsedQuota:    m.EffectiveMonthUsed(now),
			UsageMonth:        currentMonth,
			RequestCount:      m.RequestCount,
			JoinedAt:          m.JoinedAt,
		})
	}
	return out, nil
}

func ListBeefTVTeamInvites(teamID int) ([]BeefTVTeamInvite, error) {
	var invites []BeefTVTeamInvite
	err := DB.Where("team_id = ?", teamID).Order("created_at DESC, id DESC").Limit(50).Find(&invites).Error
	return invites, err
}

func ListBeefTVTeamLedger(teamID int, page, pageSize int) ([]BeefTVTeamWalletLedger, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	query := DB.Model(&BeefTVTeamWalletLedger{}).Where("team_id = ?", teamID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []BeefTVTeamWalletLedger
	if err := query.Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// ---------------------------------------------------------------------------
// Admin Team Membership Management (for /console/user back-office)
// ---------------------------------------------------------------------------

type BeefTVAdminTeamItem struct {
	ID                        string `json:"id"`
	Name                      string `json:"name"`
	Status                    string `json:"status"`
	OwnerUserID               int    `json:"owner_user_id"`
	OwnerUsername             string `json:"owner_username"`
	OwnerEmail                string `json:"owner_email"`
	Quota                     int64  `json:"quota"`
	UsedQuota                 int64  `json:"used_quota"`
	MemberCount               int    `json:"member_count"`
	MemberCap                 int    `json:"member_cap"`
	SeatUsed                  int    `json:"seat_used"`
	SeatLimit                 int    `json:"seat_limit"`
	PlanCode                  string `json:"plan_code"`
	PlanStatus                string `json:"plan_status"`
	PeriodEnd                 int64  `json:"current_period_end"`
	CustomStorageLimitBytes   int64  `json:"custom_storage_limit_bytes"`
	StorageLimitBytes         int64  `json:"storage_limit_bytes"`
	StorageUsedBytes          int64  `json:"storage_used_bytes"`
	MonthlyDownloadLimitBytes int64  `json:"monthly_download_limit_bytes"`
	MonthlyDownloadUsedBytes  int64  `json:"monthly_download_used_bytes"`
	CanvasCount               int64  `json:"canvas_count"`
	CreatedAt                 int64  `json:"created_at"`
}

func verifyAdminCanManageTeamOwner(tx *gorm.DB, actorRole int, ownerUserID int) error {
	if actorRole == common.RoleRootUser {
		return nil
	}
	if actorRole < common.RoleAdminUser || ownerUserID <= 0 {
		return ErrBeefTVTeamPermissionDenied
	}
	var owner User
	if err := tx.Select("id", "role").First(&owner, ownerUserID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrBeefTVTeamPermissionDenied
		}
		return err
	}
	if actorRole <= owner.Role {
		return ErrBeefTVTeamPermissionDenied
	}
	return nil
}

// lockBeefTVTeamForAdminWrite acquires a write lock on the target team as the VERY FIRST
// statement in a transaction so InnoDB REPEATABLE READ establishes its read view after
// waiting on the lock and SQLite avoids read-to-write lock upgrade deadlocks.
func lockBeefTVTeamForAdminWrite(tx *gorm.DB, publicID string, nowUnix int64) (*BeefTVTeam, error) {
	pubID := strings.TrimSpace(publicID)
	if pubID == "" {
		return nil, ErrBeefTVTeamNotFound
	}
	if common.UsingSQLite {
		res := tx.Model(&BeefTVTeam{}).Where("public_id = ?", pubID).Update("updated_at", nowUnix)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			return nil, ErrBeefTVTeamNotFound
		}
	}
	var team BeefTVTeam
	if err := forUpdateTx(tx).Where("public_id = ?", pubID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBeefTVTeamNotFound
		}
		return nil, err
	}
	return &team, nil
}

func ListAllBeefTVTeamsForAdmin(actorRole int, keyword string, page, pageSize int, now time.Time) ([]BeefTVAdminTeamItem, int64, error) {
	if actorRole < common.RoleAdminUser {
		return nil, 0, ErrBeefTVTeamPermissionDenied
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()

	query := DB.Model(&BeefTVTeam{})
	if actorRole != common.RoleRootUser {
		query = query.Where("owner_user_id IN (SELECT id FROM users WHERE deleted_at IS NULL AND role < ?)", actorRole)
	}
	kw := strings.TrimSpace(keyword)
	if kw != "" {
		like := "%" + kw + "%"
		query = query.Where("name LIKE ? OR public_id LIKE ?", like, like)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var teams []BeefTVTeam
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&teams).Error; err != nil {
		return nil, 0, err
	}
	if len(teams) == 0 {
		return []BeefTVAdminTeamItem{}, total, nil
	}

	teamIDs := make([]int, 0, len(teams))
	ownerIDs := make([]int, 0, len(teams))
	for _, t := range teams {
		teamIDs = append(teamIDs, t.ID)
		ownerIDs = append(ownerIDs, t.OwnerUserID)
	}
	var owners []User
	if err := DB.Select("id", "username", "display_name", "email").Where("id IN ?", ownerIDs).Find(&owners).Error; err != nil {
		return nil, 0, err
	}
	ownerMap := make(map[int]User, len(owners))
	for _, u := range owners {
		ownerMap[u.Id] = u
	}

	type seatCountRow struct {
		TeamID int
		Cnt    int
	}
	var memberRows []seatCountRow
	if err := DB.Model(&BeefTVTeamMember{}).
		Select("team_id, COUNT(*) AS cnt").
		Where("team_id IN ? AND status IN ?", teamIDs, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).
		Group("team_id").
		Scan(&memberRows).Error; err != nil {
		return nil, 0, err
	}
	memberMap := make(map[int]int, len(memberRows))
	for _, r := range memberRows {
		memberMap[r.TeamID] = r.Cnt
	}
	var seatRows []seatCountRow
	if err := DB.Model(&BeefTVTeamMember{}).
		Select("team_id, COUNT(*) AS cnt").
		Where("team_id IN ? AND status IN ? AND cloud_sync_enabled = ?", teamIDs, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}, true).
		Group("team_id").
		Scan(&seatRows).Error; err != nil {
		return nil, 0, err
	}
	seatMap := make(map[int]int, len(seatRows))
	for _, r := range seatRows {
		seatMap[r.TeamID] = r.Cnt
	}

	// Batch-load all team memberships in a single query to avoid N+1 lookups.
	var memRows []BeefTVMembership
	if err := DB.Where("owner_type = ? AND owner_id IN ? AND status NOT IN ?",
		BeefTVMembershipOwnerTeam, teamIDs, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
		Order("current_period_end DESC, id DESC").
		Find(&memRows).Error; err != nil {
		return nil, 0, err
	}
	memByTeam := make(map[int]*BeefTVMembership, len(teams))
	for i := range memRows {
		row := &memRows[i]
		prev, exists := memByTeam[row.OwnerID]
		if !exists {
			memByTeam[row.OwnerID] = row
			continue
		}
		if effectiveMembershipStatus(prev, nowUnix) != BeefTVMembershipStatusActive &&
			effectiveMembershipStatus(row, nowUnix) == BeefTVMembershipStatusActive {
			memByTeam[row.OwnerID] = row
		}
	}

	defaultStudioStorage := int64(200) * beefTVGiB
	defaultStudioDownload := int64(1) * beefTVTiB
	if studioPlan, pErr := GetBeefTVMembershipPlanByCodeWithDB(DB, BeefTVPlanStudio); pErr == nil && studioPlan != nil {
		if studioPlan.StorageLimitBytes > 0 {
			defaultStudioStorage = studioPlan.StorageLimitBytes
		}
		if studioPlan.MonthlyDownloadBytes > 0 {
			defaultStudioDownload = studioPlan.MonthlyDownloadBytes
		}
	}

	storageUsedMap := make(map[int]int64, len(teamIDs))
	if DB.Migrator().HasTable(&CloudSyncBlob{}) {
		var blobRows []struct {
			TeamID int   `gorm:"column:team_id"`
			Bytes  int64 `gorm:"column:bytes"`
		}
		if err := DB.Model(&CloudSyncBlob{}).
			Select("team_id, COALESCE(SUM(size_bytes), 0) AS bytes").
			Where("team_id IN ? AND user_id = 0 AND status IN ?", teamIDs, []string{CloudSyncBlobStatusReady, CloudSyncBlobStatusDeleting}).
			Group("team_id").
			Scan(&blobRows).Error; err == nil {
			for _, r := range blobRows {
				storageUsedMap[r.TeamID] = r.Bytes
			}
		}
	}
	canvasCountMap := make(map[int]int64, len(teamIDs))
	if DB.Migrator().HasTable(&CloudSyncCanvas{}) {
		var canvasRows []struct {
			TeamID int   `gorm:"column:team_id"`
			Cnt    int64 `gorm:"column:cnt"`
		}
		if err := DB.Model(&CloudSyncCanvas{}).
			Select("team_id, COUNT(*) AS cnt").
			Where("team_id IN ? AND user_id = 0 AND deleted = ?", teamIDs, false).
			Group("team_id").
			Scan(&canvasRows).Error; err == nil {
			for _, r := range canvasRows {
				canvasCountMap[r.TeamID] = r.Cnt
			}
		}
	}
	dlUsedMap := make(map[int]int64, len(teamIDs))
	currentMonth := BeefTVBillingMonthCST(now)
	if DB.Migrator().HasTable(&CloudSyncDownloadUsage{}) {
		var dlRows []struct {
			ScopeID int   `gorm:"column:scope_id"`
			Bytes   int64 `gorm:"column:bytes"`
		}
		if err := DB.Model(&CloudSyncDownloadUsage{}).
			Select("scope_id, downloaded_bytes AS bytes").
			Where("scope_type = ? AND scope_id IN ? AND usage_month = ?", CloudSyncScopeTypeTeam, teamIDs, currentMonth).
			Scan(&dlRows).Error; err == nil {
			for _, r := range dlRows {
				dlUsedMap[r.ScopeID] = r.Bytes
			}
		}
	}

	out := make([]BeefTVAdminTeamItem, 0, len(teams))
	for _, t := range teams {
		u := ownerMap[t.OwnerUserID]
		seatLimit := 0
		planCode := BeefTVPlanStudio
		planStatus := BeefTVMembershipStatusNone
		storageLimit := int64(0)
		downloadLimit := int64(0)
		var periodEnd int64
		memberCap := BeefTVTeamMaxMembers
		if best := memByTeam[t.ID]; best != nil {
			seatLimit = best.SeatLimit
			planCode = best.PlanCode
			planStatus = effectiveMembershipStatus(best, nowUnix)
			periodEnd = best.CurrentPeriodEnd
			if planStatus == BeefTVMembershipStatusActive && seatLimit > memberCap {
				memberCap = seatLimit
			}
			storageLimit = best.StorageLimitBytes
			if storageLimit <= 0 {
				storageLimit = defaultStudioStorage
			}
			downloadLimit = best.MonthlyDownloadBytes
			if downloadLimit <= 0 {
				downloadLimit = defaultStudioDownload
			}
		}
		if planStatus != BeefTVMembershipStatusNone && t.CustomStorageLimitBytes > 0 {
			storageLimit = t.CustomStorageLimitBytes
		}
		out = append(out, BeefTVAdminTeamItem{
			ID:                        t.PublicID,
			Name:                      t.Name,
			Status:                    t.Status,
			OwnerUserID:               t.OwnerUserID,
			OwnerUsername:             u.Username,
			OwnerEmail:                u.Email,
			Quota:                     t.Quota,
			UsedQuota:                 t.UsedQuota,
			MemberCount:               memberMap[t.ID],
			MemberCap:                 memberCap,
			SeatUsed:                  seatMap[t.ID],
			SeatLimit:                 seatLimit,
			PlanCode:                  planCode,
			PlanStatus:                planStatus,
			PeriodEnd:                 periodEnd,
			CustomStorageLimitBytes:   t.CustomStorageLimitBytes,
			StorageLimitBytes:         storageLimit,
			StorageUsedBytes:          storageUsedMap[t.ID],
			MonthlyDownloadLimitBytes: downloadLimit,
			MonthlyDownloadUsedBytes:  dlUsedMap[t.ID],
			CanvasCount:               canvasCountMap[t.ID],
			CreatedAt:                 t.CreatedAt,
		})
	}
	return out, total, nil
}

type AdminAddBeefTVTeamMemberParams struct {
	ActorRole         int
	TeamPublicID      string
	TargetUserID      int
	Role              string
	LimitMode         string
	SpendLimitQuota   int64
	StorageLimitBytes int64
	CloudSyncEnabled  bool
}

// AdminAddBeefTVTeamMember lets an authorized site admin directly add a user into a BeefTV team
// (respecting RBAC hierarchy on both target user and team owner, seat cap, and preserving
// historical spend counters if re-adding a removed member).
func AdminAddBeefTVTeamMember(params AdminAddBeefTVTeamMemberParams, now time.Time) (*BeefTVTeam, *BeefTVTeamMember, error) {
	if params.TargetUserID <= 0 {
		return nil, nil, fmt.Errorf("%w: 无效的目标用户 ID", ErrBeefTVInvalidInput)
	}
	role := strings.ToLower(strings.TrimSpace(params.Role))
	if role == "" {
		role = BeefTVTeamRoleMember
	}
	if role != BeefTVTeamRoleMember && role != BeefTVTeamRoleAdmin {
		return nil, nil, fmt.Errorf("%w: 仅支持分配 member 或 admin 角色", ErrBeefTVInvalidInput)
	}
	limitMode, spendLimit, err := validateBeefTVLimit(params.LimitMode, params.SpendLimitQuota)
	if err != nil {
		return nil, nil, err
	}
	if err := ValidateCloudSyncStorageLimitBytes(params.StorageLimitBytes); err != nil {
		return nil, nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	currentMonth := BeefTVBillingMonthCST(now)

	var joinedTeam BeefTVTeam
	var joinedMember BeefTVTeamMember
	err = DB.Transaction(func(tx *gorm.DB) error {
		// Lock team as the very first statement so MVCC read snapshots and SQLite write locks serialize cleanly.
		team, lErr := lockBeefTVTeamForAdminWrite(tx, params.TeamPublicID, nowUnix)
		if lErr != nil {
			return lErr
		}
		if err := verifyAdminCanManageTeamOwner(tx, params.ActorRole, team.OwnerUserID); err != nil {
			return err
		}
		if team.Status != BeefTVTeamStatusActive {
			return ErrBeefTVTeamInactive
		}

		var u User
		if err := tx.Select("id", "role").First(&u, params.TargetUserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: 目标用户不存在", ErrBeefTVInvalidInput)
			}
			return err
		}
		if params.ActorRole != common.RoleRootUser && params.ActorRole <= u.Role {
			return ErrBeefTVTeamPermissionDenied
		}

		var existing BeefTVTeamMember
		hasExisting := false
		if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ?", team.ID, params.TargetUserID).First(&existing).Error; err == nil {
			hasExisting = true
			if existing.Status == BeefTVTeamMemberStatusActive || existing.Status == BeefTVTeamMemberStatusFrozen {
				return ErrBeefTVTeamAlreadyMember
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		effPlan, pErr := ResolveEffectiveTeamMembershipWithDB(tx, team.ID, nowUnix)
		if pErr != nil {
			return pErr
		}
		memberCount, mErr := countTeamMembersWithDB(tx, team.ID)
		if mErr != nil {
			return mErr
		}
		if int(memberCount) >= EffectiveTeamMemberCap(effPlan) {
			return ErrBeefTVTeamMemberCapReached
		}
		if params.CloudSyncEnabled {
			if err := verifyTeamCloudSyncSeatAssignableTx(tx, team.ID, effPlan, nowUnix); err != nil {
				return err
			}
		}

		if hasExisting {
			updates := map[string]any{
				"role":                role,
				"status":              BeefTVTeamMemberStatusActive,
				"limit_mode":          limitMode,
				"spend_limit_quota":   spendLimit,
				"excluded_models":     "[]",
				"storage_limit_bytes": params.StorageLimitBytes,
				"cloud_sync_enabled":  params.CloudSyncEnabled,
				"joined_at":           nowUnix,
				"updated_at":          nowUnix,
			}
			if existing.UsageMonth != currentMonth {
				updates["month_used_quota"] = int64(0)
				updates["usage_month"] = currentMonth
				existing.MonthUsedQuota = 0
				existing.UsageMonth = currentMonth
			}
			if err := tx.Model(&BeefTVTeamMember{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return err
			}
			existing.Role = role
			existing.Status = BeefTVTeamMemberStatusActive
			existing.LimitMode = limitMode
			existing.SpendLimitQuota = spendLimit
			existing.ExcludedModels = []string{}
			existing.StorageLimitBytes = params.StorageLimitBytes
			existing.CloudSyncEnabled = params.CloudSyncEnabled
			existing.JoinedAt = nowUnix
			existing.UpdatedAt = nowUnix
			joinedMember = existing
		} else {
			created := BeefTVTeamMember{
				TeamID:            team.ID,
				UserID:            params.TargetUserID,
				Role:              role,
				Status:            BeefTVTeamMemberStatusActive,
				LimitMode:         limitMode,
				SpendLimitQuota:   spendLimit,
				StorageLimitBytes: params.StorageLimitBytes,
				CloudSyncEnabled:  params.CloudSyncEnabled,
				UsageMonth:        currentMonth,
				JoinedAt:          nowUnix,
				UpdatedAt:         nowUnix,
			}
			if err := tx.Create(&created).Error; err != nil {
				return err
			}
			joinedMember = created
		}
		joinedTeam = *team
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &joinedTeam, &joinedMember, nil
}

// AdminUpdateBeefTVTeamMember lets an authorized site admin adjust a member's role, status, or spend limit.
func AdminUpdateBeefTVTeamMember(actorRole int, teamPublicID string, targetUserID int, role, status, limitMode *string, spendLimitQuota *int64) (*BeefTVTeamMember, error) {
	return AdminUpdateBeefTVTeamMemberWithStorage(actorRole, teamPublicID, targetUserID, role, status, limitMode, spendLimitQuota, nil)
}

// AdminUpdateBeefTVTeamMemberWithStorage lets an authorized site admin adjust a member's role, status, spend limit, and per-member storage cap.
func AdminUpdateBeefTVTeamMemberWithStorage(actorRole int, teamPublicID string, targetUserID int, role, status, limitMode *string, spendLimitQuota *int64, storageLimitBytes *int64) (*BeefTVTeamMember, error) {
	return AdminUpdateBeefTVTeamMemberFull(actorRole, teamPublicID, targetUserID, role, status, limitMode, spendLimitQuota, storageLimitBytes, nil)
}

// AdminUpdateBeefTVTeamMemberFull lets an authorized site admin adjust a member's role, status, spend limit, per-member storage cap, and cloud-sync seat assignment.
func AdminUpdateBeefTVTeamMemberFull(actorRole int, teamPublicID string, targetUserID int, role, status, limitMode *string, spendLimitQuota *int64, storageLimitBytes *int64, cloudSyncEnabled *bool) (*BeefTVTeamMember, error) {
	if targetUserID <= 0 {
		return nil, fmt.Errorf("%w: 无效的目标用户 ID", ErrBeefTVInvalidInput)
	}
	if storageLimitBytes != nil {
		if err := ValidateCloudSyncStorageLimitBytes(*storageLimitBytes); err != nil {
			return nil, err
		}
	}
	nowUnix := time.Now().Unix()
	var updated BeefTVTeamMember
	err := DB.Transaction(func(tx *gorm.DB) error {
		team, lErr := lockBeefTVTeamForAdminWrite(tx, teamPublicID, nowUnix)
		if lErr != nil {
			return lErr
		}
		if err := verifyAdminCanManageTeamOwner(tx, actorRole, team.OwnerUserID); err != nil {
			return err
		}
		var u User
		if err := tx.Select("id", "role").First(&u, targetUserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: 目标用户不存在", ErrBeefTVInvalidInput)
			}
			return err
		}
		if actorRole != common.RoleRootUser && actorRole <= u.Role {
			return ErrBeefTVTeamPermissionDenied
		}
		var target BeefTVTeamMember
		if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ? AND status IN ?", team.ID, targetUserID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamMemberNotFound
			}
			return err
		}
		if target.Role == BeefTVTeamRoleOwner {
			if (role != nil && strings.ToLower(strings.TrimSpace(*role)) != BeefTVTeamRoleOwner) ||
				(status != nil && strings.ToLower(strings.TrimSpace(*status)) != BeefTVTeamMemberStatusActive) {
				return ErrBeefTVTeamCannotModifyOwner
			}
		} else {
			if role != nil {
				nextRole := strings.ToLower(strings.TrimSpace(*role))
				if nextRole != BeefTVTeamRoleMember && nextRole != BeefTVTeamRoleAdmin {
					return fmt.Errorf("%w: 角色仅支持 member 或 admin", ErrBeefTVInvalidInput)
				}
				target.Role = nextRole
			}
			if status != nil {
				nextStatus := strings.ToLower(strings.TrimSpace(*status))
				if nextStatus != BeefTVTeamMemberStatusActive && nextStatus != BeefTVTeamMemberStatusFrozen {
					return fmt.Errorf("%w: 状态仅支持 active 或 frozen", ErrBeefTVInvalidInput)
				}
				target.Status = nextStatus
			}
		}
		if limitMode != nil || spendLimitQuota != nil {
			mode := target.LimitMode
			if limitMode != nil {
				mode = *limitMode
			}
			limit := target.SpendLimitQuota
			if spendLimitQuota != nil {
				limit = *spendLimitQuota
			}
			validMode, validLimit, err := validateBeefTVLimit(mode, limit)
			if err != nil {
				return err
			}
			target.LimitMode = validMode
			target.SpendLimitQuota = validLimit
		}
		if storageLimitBytes != nil {
			target.StorageLimitBytes = *storageLimitBytes
		}
		if cloudSyncEnabled != nil {
			wantSeat := *cloudSyncEnabled
			if wantSeat && !target.CloudSyncEnabled {
				if team.Status != BeefTVTeamStatusActive {
					return ErrBeefTVTeamInactive
				}
				if target.Status != BeefTVTeamMemberStatusActive {
					return fmt.Errorf("%w: 已停用的成员无法分配云同步席位，请先恢复正常状态", ErrBeefTVInvalidInput)
				}
				if err := verifyTeamCloudSyncSeatAssignableTx(tx, team.ID, nil, nowUnix); err != nil {
					return err
				}
			}
			target.CloudSyncEnabled = wantSeat
		}
		target.UpdatedAt = nowUnix
		// Targeted column update avoids overwriting concurrent billing counters.
		if err := tx.Model(&BeefTVTeamMember{}).Where("id = ?", target.ID).Updates(map[string]any{
			"role":                target.Role,
			"status":              target.Status,
			"limit_mode":          target.LimitMode,
			"spend_limit_quota":   target.SpendLimitQuota,
			"storage_limit_bytes": target.StorageLimitBytes,
			"cloud_sync_enabled":  target.CloudSyncEnabled,
			"updated_at":          target.UpdatedAt,
		}).Error; err != nil {
			return err
		}
		updated = target
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// AdminUpdateBeefTVTeam lets Root admins update team name, active/disabled status, or custom storage override.
func AdminUpdateBeefTVTeam(actorRole int, teamPublicID string, name *string, status *string, customStorageLimitBytes *int64) (*BeefTVTeam, error) {
	if actorRole != common.RoleRootUser {
		return nil, ErrBeefTVTeamPermissionDenied
	}
	if customStorageLimitBytes != nil {
		if err := ValidateCloudSyncStorageLimitBytes(*customStorageLimitBytes); err != nil {
			return nil, err
		}
	}
	nowUnix := time.Now().Unix()
	var updated BeefTVTeam
	err := DB.Transaction(func(tx *gorm.DB) error {
		team, lErr := lockBeefTVTeamForAdminWrite(tx, teamPublicID, nowUnix)
		if lErr != nil {
			return lErr
		}
		updates := map[string]any{
			"updated_at": nowUnix,
		}
		if name != nil {
			cleanName, nErr := validateBeefTVTeamName(*name)
			if nErr != nil {
				return nErr
			}
			team.Name = cleanName
			updates["name"] = cleanName
		}
		if status != nil {
			nextStatus := strings.ToLower(strings.TrimSpace(*status))
			if nextStatus != BeefTVTeamStatusActive && nextStatus != BeefTVTeamStatusDisabled {
				return fmt.Errorf("%w: 团队状态仅支持 active 或 disabled", ErrBeefTVInvalidInput)
			}
			team.Status = nextStatus
			updates["status"] = nextStatus
		}
		if customStorageLimitBytes != nil {
			team.CustomStorageLimitBytes = *customStorageLimitBytes
			updates["custom_storage_limit_bytes"] = *customStorageLimitBytes
		}
		team.UpdatedAt = nowUnix
		if err := tx.Model(&BeefTVTeam{}).Where("id = ?", team.ID).Updates(updates).Error; err != nil {
			return err
		}
		updated = *team
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// AdminRemoveBeefTVTeamMember lets an authorized site admin remove a non-owner member from a team, freeing one seat.
func AdminRemoveBeefTVTeamMember(actorRole int, teamPublicID string, targetUserID int) error {
	if targetUserID <= 0 {
		return fmt.Errorf("%w: 无效的目标用户 ID", ErrBeefTVInvalidInput)
	}
	nowUnix := time.Now().Unix()
	return DB.Transaction(func(tx *gorm.DB) error {
		team, lErr := lockBeefTVTeamForAdminWrite(tx, teamPublicID, nowUnix)
		if lErr != nil {
			return lErr
		}
		if err := verifyAdminCanManageTeamOwner(tx, actorRole, team.OwnerUserID); err != nil {
			return err
		}
		var u User
		if err := tx.Select("id", "role").First(&u, targetUserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: 目标用户不存在", ErrBeefTVInvalidInput)
			}
			return err
		}
		if actorRole != common.RoleRootUser && actorRole <= u.Role {
			return ErrBeefTVTeamPermissionDenied
		}
		var target BeefTVTeamMember
		if err := forUpdateTx(tx).Where("team_id = ? AND user_id = ? AND status IN ?", team.ID, targetUserID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVTeamMemberNotFound
			}
			return err
		}
		if target.Role == BeefTVTeamRoleOwner {
			return ErrBeefTVTeamCannotModifyOwner
		}
		return tx.Model(&BeefTVTeamMember{}).Where("id = ?", target.ID).Updates(map[string]any{
			"status":             BeefTVTeamMemberStatusRemoved,
			"cloud_sync_enabled": false,
			"updated_at":         nowUnix,
		}).Error
	})
}
