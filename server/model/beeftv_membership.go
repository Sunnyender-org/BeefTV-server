package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BeefTVPlanFree   = "free"
	BeefTVPlanPro    = "pro"
	BeefTVPlanStudio = "studio"

	BeefTVMembershipScopePersonal = "personal"
	BeefTVMembershipScopeTeam     = "team"

	BeefTVMembershipOwnerUser = "user"
	BeefTVMembershipOwnerTeam = "team"

	BeefTVMembershipStatusNone       = "none"
	BeefTVMembershipStatusActive     = "active"
	BeefTVMembershipStatusGrace      = "grace"
	BeefTVMembershipStatusExpired    = "expired"
	BeefTVMembershipStatusCanceled   = "canceled"
	BeefTVMembershipStatusSuperseded = "superseded"

	BeefTVBillingCycleMonthly = "monthly"
	BeefTVBillingCycleYearly  = "yearly"
	BeefTVBillingCycleManual  = "manual"

	BeefTVMembershipGraceDays = 14
	BeefTVMaxRequestIDLen     = 96
	beefTVGiB                 = int64(1) << 30
	beefTVTiB                 = int64(1) << 40
)

var (
	ErrBeefTVPlanNotFound        = errors.New("会员套餐不存在或未启用")
	ErrBeefTVPlanNotPurchasable  = errors.New("该套餐无需购买")
	ErrBeefTVInvalidBillingCycle = errors.New("不支持的计费周期，仅支持按月或按年")
	ErrBeefTVInvalidSeatCount    = errors.New("席位数量不合法")
	ErrBeefTVInvalidInput        = errors.New("参数不合法")
	ErrBeefTVStudioRequired      = errors.New("该操作需要先开通团队云空间（Studio）套餐")
)

func validateBeefTVRequestID(raw string) (string, error) {
	reqID := strings.TrimSpace(raw)
	if len(reqID) > BeefTVMaxRequestIDLen {
		return "", fmt.Errorf("%w: request_id 长度不能超过 %d 字节", ErrBeefTVInvalidInput, BeefTVMaxRequestIDLen)
	}
	return reqID, nil
}

func truncateBeefTVRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// BeefTVMembershipPlan stores configurable BeefTV membership tiers.
// All prices are stored in integer CNY fen (100 fen = ¥1.00) to avoid floating-point drift.
type BeefTVMembershipPlan struct {
	ID                        int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Code                      string `json:"code" gorm:"type:varchar(32);uniqueIndex;not null"`
	Name                      string `json:"name" gorm:"type:varchar(64);not null"`
	Description               string `json:"description" gorm:"type:varchar(255);default:''"`
	Scope                     string `json:"scope" gorm:"type:varchar(16);not null;default:'personal'"`
	MonthlyPriceFen           int64  `json:"monthly_price_fen" gorm:"not null;default:0"`
	YearlyPriceFen            int64  `json:"yearly_price_fen" gorm:"not null;default:0"`
	ExtraSeatMonthlyFen       int64  `json:"extra_seat_monthly_fen" gorm:"not null;default:0"`
	ExtraSeatYearlyFen        int64  `json:"extra_seat_yearly_fen" gorm:"not null;default:0"`
	MonthlyPriceUSDCents      int64  `json:"monthly_price_usd_cents" gorm:"not null;default:0"`
	YearlyPriceUSDCents       int64  `json:"yearly_price_usd_cents" gorm:"not null;default:0"`
	ExtraSeatMonthlyUSDCents  int64  `json:"extra_seat_monthly_usd_cents" gorm:"not null;default:0"`
	ExtraSeatYearlyUSDCents   int64  `json:"extra_seat_yearly_usd_cents" gorm:"not null;default:0"`
	StorageLimitBytes         int64  `json:"storage_limit_bytes" gorm:"not null;default:0"`
	MonthlyDownloadBytes      int64  `json:"monthly_download_bytes" gorm:"not null;default:0"`
	VersionHistoryDays        int    `json:"version_history_days" gorm:"not null;default:7"`
	IncludedSeats             int    `json:"included_seats" gorm:"not null;default:1"`
	MaxSeats                  int    `json:"max_seats" gorm:"not null;default:1"`
	MonthlyBonusQuota         int    `json:"monthly_bonus_quota" gorm:"not null;default:0"`
	WebAccessEnabled          bool   `json:"web_access_enabled" gorm:"not null;default:false"`
	MonthlyCloudExportMinutes int    `json:"monthly_cloud_export_minutes" gorm:"not null;default:0"`
	FeaturesJSON              string `json:"-" gorm:"type:text"`
	Enabled                   bool   `json:"enabled" gorm:"not null;default:true"`
	SortOrder                 int    `json:"sort_order" gorm:"not null;default:0"`
	CreatedAt                 int64  `json:"created_at" gorm:"bigint;not null;default:0"`
	UpdatedAt                 int64  `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVMembershipPlan) TableName() string {
	return "beeftv_membership_plans"
}

func (p BeefTVMembershipPlan) Features() []string {
	if strings.TrimSpace(p.FeaturesJSON) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(p.FeaturesJSON), &out); err != nil {
		return nil
	}
	return out
}

// BeefTVMembership records an active or historical membership entitlement for a user or team.
// Each purchase/renewal inserts a new immutable row (marking any previous active row as superseded)
// so historical request_id idempotency keys and billing records are permanently preserved.
type BeefTVMembership struct {
	ID                   int     `json:"id" gorm:"primaryKey;autoIncrement"`
	OwnerType            string  `json:"owner_type" gorm:"type:varchar(16);not null;index:idx_btv_mem_owner,priority:1"`
	OwnerID              int     `json:"owner_id" gorm:"not null;index:idx_btv_mem_owner,priority:2"`
	PlanCode             string  `json:"plan_code" gorm:"type:varchar(32);not null;index"`
	BillingCycle         string  `json:"billing_cycle" gorm:"type:varchar(16);not null;default:'monthly'"`
	Status               string  `json:"status" gorm:"type:varchar(16);not null;default:'active';index"`
	SeatLimit            int     `json:"seat_limit" gorm:"not null;default:1"`
	ExtraSeats           int     `json:"extra_seats" gorm:"not null;default:0"`
	StorageLimitBytes    int64   `json:"storage_limit_bytes" gorm:"not null;default:0"`
	MonthlyDownloadBytes int64   `json:"monthly_download_bytes" gorm:"not null;default:0"`
	VersionHistoryDays   int     `json:"version_history_days" gorm:"not null;default:7"`
	CurrentPeriodStart   int64   `json:"current_period_start" gorm:"bigint;not null;default:0"`
	CurrentPeriodEnd     int64   `json:"current_period_end" gorm:"bigint;not null;default:0"`
	GraceUntil           int64   `json:"grace_until" gorm:"bigint;not null;default:0"`
	Source               string  `json:"source" gorm:"type:varchar(32);not null;default:'wallet'"`
	PaidQuota            int64   `json:"paid_quota" gorm:"not null;default:0"`
	RequestID            *string `json:"-" gorm:"type:varchar(96);uniqueIndex:ux_btv_mem_req"`
	Note                 string  `json:"note" gorm:"type:varchar(255);default:''"`
	CreatedAt            int64   `json:"created_at" gorm:"bigint;not null;default:0"`
	UpdatedAt            int64   `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (BeefTVMembership) TableName() string {
	return "beeftv_memberships"
}

// EffectiveBeefTVMembership is the resolved runtime view for a user or team.
type EffectiveBeefTVMembership struct {
	PlanCode                  string `json:"plan_code"`
	PlanName                  string `json:"plan_name"`
	Scope                     string `json:"scope"`
	Status                    string `json:"status"`
	BillingCycle              string `json:"billing_cycle"`
	SeatLimit                 int    `json:"seat_limit"`
	ExtraSeats                int    `json:"extra_seats"`
	StorageLimitBytes         int64  `json:"storage_limit_bytes"`
	MonthlyDownloadBytes      int64  `json:"monthly_download_bytes"`
	VersionHistoryDays        int    `json:"version_history_days"`
	MonthlyBonusQuota         int    `json:"monthly_bonus_quota"`
	WebAccessEnabled          bool   `json:"web_access_enabled"`
	MonthlyCloudExportMinutes int    `json:"monthly_cloud_export_minutes"`
	CurrentPeriodStart        int64  `json:"current_period_start"`
	CurrentPeriodEnd          int64  `json:"current_period_end"`
	GraceUntil                int64  `json:"grace_until"`
	MembershipID              int    `json:"membership_id,omitempty"`
}

const beefTVWebEntitlementBackfillOptionKey = "beeftv_web_entitlement_backfilled_v1"

// BeefTVMembershipPlanSpec holds canonical default web entitlements for a BeefTV plan code.
type BeefTVMembershipPlanSpec struct {
	WebAccessEnabled          bool
	MonthlyCloudExportMinutes int
}

// DefaultBeefTVMembershipPlanSpec returns the canonical seeded web entitlement defaults for a plan code.
func DefaultBeefTVMembershipPlanSpec(planCode string) BeefTVMembershipPlanSpec {
	switch strings.TrimSpace(strings.ToLower(planCode)) {
	case BeefTVPlanPro:
		return BeefTVMembershipPlanSpec{
			WebAccessEnabled:          true,
			MonthlyCloudExportMinutes: 60,
		}
	case BeefTVPlanStudio:
		return BeefTVMembershipPlanSpec{
			WebAccessEnabled:          true,
			MonthlyCloudExportMinutes: 300,
		}
	default:
		return BeefTVMembershipPlanSpec{
			WebAccessEnabled:          false,
			MonthlyCloudExportMinutes: 10,
		}
	}
}

// IsWebEditionEntitled is the single canonical predicate determining whether an
// effective membership grants access to BeefTV Web Edition based on admin-configured
// plan entitlements (`web_access_enabled`) and active/grace standing.
func IsWebEditionEntitled(eff *EffectiveBeefTVMembership) bool {
	if eff == nil || !eff.WebAccessEnabled {
		return false
	}
	return eff.Status == BeefTVMembershipStatusActive || eff.Status == BeefTVMembershipStatusGrace
}

func defaultBeefTVMembershipPlans(now int64) []BeefTVMembershipPlan {
	encode := func(items []string) string {
		b, _ := json.Marshal(items)
		return string(b)
	}
	freeSpec := DefaultBeefTVMembershipPlanSpec(BeefTVPlanFree)
	proSpec := DefaultBeefTVMembershipPlanSpec(BeefTVPlanPro)
	studioSpec := DefaultBeefTVMembershipPlanSpec(BeefTVPlanStudio)
	return []BeefTVMembershipPlan{
		{
			Code:                      BeefTVPlanFree,
			Name:                      "Free 免费版",
			Description:               "默认个人创作，含 1 GB 云空间与跨设备云同步",
			Scope:                     BeefTVMembershipScopePersonal,
			MonthlyPriceFen:           0,
			YearlyPriceFen:            0,
			ExtraSeatMonthlyFen:       0,
			ExtraSeatYearlyFen:        0,
			StorageLimitBytes:         1 * beefTVGiB,
			MonthlyDownloadBytes:      5 * beefTVGiB,
			VersionHistoryDays:        7,
			IncludedSeats:             1,
			MaxSeats:                  1,
			MonthlyBonusQuota:         0,
			WebAccessEnabled:          freeSpec.WebAccessEnabled,
			MonthlyCloudExportMinutes: freeSpec.MonthlyCloudExportMinutes,
			FeaturesJSON: encode([]string{
				"1 GB 个人云空间（按项目手动开启云同步）",
				"7 天版本历史记录",
				"个人算力余额按量付费",
			}),
			Enabled:   true,
			SortOrder: 10,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			Code:                      BeefTVPlanPro,
			Name:                      "Pro 个人版",
			Description:               "多设备同步与高频个人创作",
			Scope:                     BeefTVMembershipScopePersonal,
			MonthlyPriceFen:           2900,
			YearlyPriceFen:            29900,
			ExtraSeatMonthlyFen:       0,
			ExtraSeatYearlyFen:        0,
			MonthlyPriceUSDCents:      900,
			YearlyPriceUSDCents:       8900,
			ExtraSeatMonthlyUSDCents:  0,
			ExtraSeatYearlyUSDCents:   0,
			StorageLimitBytes:         50 * beefTVGiB,
			MonthlyDownloadBytes:      100 * beefTVGiB,
			VersionHistoryDays:        30,
			IncludedSeats:             1,
			MaxSeats:                  1,
			MonthlyBonusQuota:         0,
			WebAccessEnabled:          proSpec.WebAccessEnabled,
			MonthlyCloudExportMinutes: proSpec.MonthlyCloudExportMinutes,
			FeaturesJSON: encode([]string{
				"50 GB 个人云空间（每月 100 GB 云端下载流量）",
				"30 天版本历史记录与一键恢复",
				"跨电脑自动去重秒传与多设备同步",
			}),
			Enabled:   true,
			SortOrder: 20,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			Code:                      BeefTVPlanStudio,
			Name:                      "Studio 团队云空间",
			Description:               "团队共享云同步空间与多人云同步席位（团队共享算力池免费开放）",
			Scope:                     BeefTVMembershipScopeTeam,
			MonthlyPriceFen:           29900,
			YearlyPriceFen:            298000,
			ExtraSeatMonthlyFen:       4900,
			ExtraSeatYearlyFen:        49000,
			MonthlyPriceUSDCents:      5900,
			YearlyPriceUSDCents:       59000,
			ExtraSeatMonthlyUSDCents:  1000,
			ExtraSeatYearlyUSDCents:   10000,
			StorageLimitBytes:         200 * beefTVGiB,
			MonthlyDownloadBytes:      1 * beefTVTiB,
			VersionHistoryDays:        90,
			IncludedSeats:             5,
			MaxSeats:                  200,
			MonthlyBonusQuota:         0,
			WebAccessEnabled:          studioSpec.WebAccessEnabled,
			MonthlyCloudExportMinutes: studioSpec.MonthlyCloudExportMinutes,
			FeaturesJSON: encode([]string{
				"含 5 个可分配的团队云同步席位（超出可按需增购）",
				"200 GB 团队共享云空间（每月 1 TB 云端下载流量，90 天历史版本）",
				"云同步席位成员可参与团队画布多人协作",
				"团队共享算力余额池、成员限额与消费明细本身免费不限席位",
			}),
			Enabled:   true,
			SortOrder: 30,
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
}

func defaultFreeEffectiveMembership() *EffectiveBeefTVMembership {
	free := defaultBeefTVMembershipPlans(0)[0]
	return &EffectiveBeefTVMembership{
		PlanCode:                  free.Code,
		PlanName:                  free.Name,
		Scope:                     free.Scope,
		Status:                    BeefTVMembershipStatusActive,
		BillingCycle:              BeefTVBillingCycleManual,
		SeatLimit:                 free.IncludedSeats,
		ExtraSeats:                0,
		StorageLimitBytes:         free.StorageLimitBytes,
		MonthlyDownloadBytes:      free.MonthlyDownloadBytes,
		VersionHistoryDays:        free.VersionHistoryDays,
		MonthlyBonusQuota:         0,
		WebAccessEnabled:          free.WebAccessEnabled,
		MonthlyCloudExportMinutes: free.MonthlyCloudExportMinutes,
	}
}

// EnsureDefaultBeefTVMembershipPlans seeds default BeefTV plans without overwriting admin edits.
// Called once during startup migration (migrateDB / migrateDBFast), never on read paths.
func EnsureDefaultBeefTVMembershipPlans() error {
	return ensureDefaultBeefTVMembershipPlansWithDB(DB)
}

func ensureDefaultBeefTVMembershipPlansWithDB(tx *gorm.DB) error {
	if tx == nil {
		return errors.New("database is nil")
	}
	now := time.Now().Unix()
	plans := defaultBeefTVMembershipPlans(now)
	for _, plan := range plans {
		p := plan
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "code"}},
			DoNothing: true,
		}).Create(&p).Error; err != nil {
			return err
		}
	}
	if err := backfillBeefTVWebEntitlementDefaultsOnce(tx, plans); err != nil {
		return err
	}
	if err := backfillBeefTVStudioPlanCopyOnce(tx, plans); err != nil {
		return err
	}
	if err := backfillBeefTVWebCopyOnce(tx, plans); err != nil {
		return err
	}
	if err := backfillBeefTVUSDPricesOnce(tx, plans); err != nil {
		return err
	}
	return backfillBeefTVFreeCloudExportMinutesOnce(tx, plans)
}

const beefTVFreeCloudExport10mV1OptionKey = "beeftv_free_cloud_export_10m_v1"

// backfillBeefTVFreeCloudExportMinutesOnce upgrades existing Free plan rows
// still at 0 monthly cloud export minutes to the new 10-minute default once,
// while preserving any subsequent operator customization.
func backfillBeefTVFreeCloudExportMinutesOnce(tx *gorm.DB, plans []BeefTVMembershipPlan) error {
	if tx == nil || !tx.Migrator().HasTable(&Option{}) {
		return nil
	}
	var done Option
	err := tx.Where(&Option{Key: beefTVFreeCloudExport10mV1OptionKey}).First(&done).Error
	if err == nil && done.Value == "true" {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	for _, plan := range plans {
		if plan.Code != BeefTVPlanFree || plan.MonthlyCloudExportMinutes <= 0 {
			continue
		}
		if err := tx.Model(&BeefTVMembershipPlan{}).
			Where("code = ? AND monthly_cloud_export_minutes = ?", BeefTVPlanFree, 0).
			Updates(map[string]any{
				"monthly_cloud_export_minutes": plan.MonthlyCloudExportMinutes,
				"updated_at":                   plan.UpdatedAt,
			}).Error; err != nil {
			return err
		}
	}
	return tx.Save(&Option{
		Key:   beefTVFreeCloudExport10mV1OptionKey,
		Value: "true",
	}).Error
}

const beefTVUSDPricesV1OptionKey = "beeftv_usd_prices_v1"

// backfillBeefTVUSDPricesOnce populates USD cents columns for existing plan rows
// whose USD pricing fields are all zero, preserving any operator customizations.
func backfillBeefTVUSDPricesOnce(tx *gorm.DB, plans []BeefTVMembershipPlan) error {
	if tx == nil || !tx.Migrator().HasTable(&Option{}) {
		return nil
	}
	var done Option
	err := tx.Where(&Option{Key: beefTVUSDPricesV1OptionKey}).First(&done).Error
	if err == nil && done.Value == "true" {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	for _, plan := range plans {
		if plan.MonthlyPriceUSDCents == 0 && plan.YearlyPriceUSDCents == 0 &&
			plan.ExtraSeatMonthlyUSDCents == 0 && plan.ExtraSeatYearlyUSDCents == 0 {
			continue
		}
		if err := tx.Model(&BeefTVMembershipPlan{}).
			Where("code = ? AND monthly_price_usd_cents = 0 AND yearly_price_usd_cents = 0 AND extra_seat_monthly_usd_cents = 0 AND extra_seat_yearly_usd_cents = 0", plan.Code).
			Updates(map[string]any{
				"monthly_price_usd_cents":      plan.MonthlyPriceUSDCents,
				"yearly_price_usd_cents":       plan.YearlyPriceUSDCents,
				"extra_seat_monthly_usd_cents": plan.ExtraSeatMonthlyUSDCents,
				"extra_seat_yearly_usd_cents":  plan.ExtraSeatYearlyUSDCents,
				"updated_at":                   plan.UpdatedAt,
			}).Error; err != nil {
			return err
		}
	}
	return tx.Save(&Option{
		Key:   beefTVUSDPricesV1OptionKey,
		Value: "true",
	}).Error
}

const beefTVWebCopyV1OptionKey = "beeftv_web_copy_v1"

// backfillBeefTVWebCopyOnce refreshes existing plan rows still carrying the
// previous built-in web copy while preserving operator-customized copy.
func backfillBeefTVWebCopyOnce(tx *gorm.DB, plans []BeefTVMembershipPlan) error {
	if tx == nil || !tx.Migrator().HasTable(&Option{}) {
		return nil
	}
	var done Option
	err := tx.Where(&Option{Key: beefTVWebCopyV1OptionKey}).First(&done).Error
	if err == nil && done.Value == "true" {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	oldStudioFeatures, marshalErr := json.Marshal([]string{
		"含 5 个可分配的团队云同步席位（超出可按需增购）",
		"200 GB 团队共享云空间（每月 1 TB 云端下载流量，90 天历史版本）",
		"云同步席位成员享 Web 版访问与团队画布多人协作",
		"团队共享算力余额池、成员限额与消费明细本身免费不限席位",
	})
	if marshalErr != nil {
		return marshalErr
	}
	for _, plan := range plans {
		switch plan.Code {
		case BeefTVPlanFree:
			if err := tx.Model(&BeefTVMembershipPlan{}).
				Where("code = ? AND description = ?", BeefTVPlanFree, "默认纯本地创作，适合个人体验云同步").
				Updates(map[string]any{
					"description": plan.Description,
					"updated_at":  plan.UpdatedAt,
				}).Error; err != nil {
				return err
			}
		case BeefTVPlanStudio:
			if err := tx.Model(&BeefTVMembershipPlan{}).
				Where("code = ? AND features_json = ?", BeefTVPlanStudio, string(oldStudioFeatures)).
				Updates(map[string]any{
					"features_json": plan.FeaturesJSON,
					"updated_at":    plan.UpdatedAt,
				}).Error; err != nil {
				return err
			}
		}
	}
	return tx.Save(&Option{
		Key:   beefTVWebCopyV1OptionKey,
		Value: "true",
	}).Error
}

const beefTVStudioPlanCopyV2OptionKey = "beeftv_studio_plan_copy_v2"

func backfillBeefTVStudioPlanCopyOnce(tx *gorm.DB, plans []BeefTVMembershipPlan) error {
	if tx == nil || !tx.Migrator().HasTable(&Option{}) {
		return nil
	}
	var done Option
	err := tx.Where(&Option{Key: beefTVStudioPlanCopyV2OptionKey}).First(&done).Error
	if err == nil && done.Value == "true" {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	for _, plan := range plans {
		if plan.Code != BeefTVPlanStudio {
			continue
		}
		// Only refresh rows still carrying the previous built-in default title so
		// custom operator edits are preserved.
		if err := tx.Model(&BeefTVMembershipPlan{}).
			Where("code = ? AND name = ?", BeefTVPlanStudio, "Studio 团队版").
			Updates(map[string]any{
				"name":          plan.Name,
				"description":   plan.Description,
				"features_json": plan.FeaturesJSON,
				"updated_at":    plan.UpdatedAt,
			}).Error; err != nil {
			return err
		}
	}
	return tx.Save(&Option{
		Key:   beefTVStudioPlanCopyV2OptionKey,
		Value: "true",
	}).Error
}

func backfillBeefTVWebEntitlementDefaultsOnce(tx *gorm.DB, plans []BeefTVMembershipPlan) error {
	if tx == nil || !tx.Migrator().HasTable(&Option{}) {
		return nil
	}
	var done Option
	err := tx.Where(&Option{Key: beefTVWebEntitlementBackfillOptionKey}).First(&done).Error
	if err == nil && done.Value == "true" {
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	for _, plan := range plans {
		if !plan.WebAccessEnabled && plan.MonthlyCloudExportMinutes <= 0 {
			continue
		}
		if err := tx.Model(&BeefTVMembershipPlan{}).
			Where("code = ? AND web_access_enabled = ? AND monthly_cloud_export_minutes = ?", plan.Code, false, 0).
			Updates(map[string]any{
				"web_access_enabled":           plan.WebAccessEnabled,
				"monthly_cloud_export_minutes": plan.MonthlyCloudExportMinutes,
			}).Error; err != nil {
			return err
		}
	}
	return tx.Save(&Option{
		Key:   beefTVWebEntitlementBackfillOptionKey,
		Value: "true",
	}).Error
}

// ListBeefTVMembershipPlans is strictly read-only (no INSERT side effects).
func ListBeefTVMembershipPlans(includeDisabled bool) ([]BeefTVMembershipPlan, error) {
	query := DB.Model(&BeefTVMembershipPlan{}).Order("sort_order ASC, id ASC")
	if !includeDisabled {
		query = query.Where("enabled = ?", true)
	}
	var plans []BeefTVMembershipPlan
	if err := query.Find(&plans).Error; err != nil {
		return nil, err
	}
	return plans, nil
}

// GetBeefTVMembershipPlanByCodeWithDB is strictly read-only (no INSERT side effects).
func GetBeefTVMembershipPlanByCodeWithDB(tx *gorm.DB, code string) (*BeefTVMembershipPlan, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	var plan BeefTVMembershipPlan
	err := tx.Where("code = ?", code).First(&plan).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrBeefTVPlanNotFound
	}
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

func BeefTVFenToQuota(fen int64) int64 {
	if fen <= 0 {
		return 0
	}
	unit := common.QuotaPerUnit
	if unit <= 0 {
		unit = 500000
	}
	unitInt := int64(math.Round(unit))
	if unitInt%100 == 0 {
		return fen * (unitInt / 100)
	}
	return int64(math.Round(float64(fen) * unit / 100.0))
}

func effectiveMembershipStatus(m *BeefTVMembership, now int64) string {
	if m == nil {
		return BeefTVMembershipStatusExpired
	}
	if m.Status == BeefTVMembershipStatusCanceled || m.Status == BeefTVMembershipStatusSuperseded {
		return m.Status
	}
	if m.CurrentPeriodEnd == 0 || m.CurrentPeriodEnd >= now {
		return BeefTVMembershipStatusActive
	}
	if m.GraceUntil > 0 && m.GraceUntil >= now {
		return BeefTVMembershipStatusGrace
	}
	return BeefTVMembershipStatusExpired
}

// ResolveEffectiveUserMembership resolves the user's current personal BeefTV plan (Pro or Free).
func ResolveEffectiveUserMembership(userID int, now int64) (*EffectiveBeefTVMembership, error) {
	return ResolveEffectiveUserMembershipWithDB(DB, userID, now)
}

func ResolveEffectiveUserMembershipWithDB(tx *gorm.DB, userID int, now int64) (*EffectiveBeefTVMembership, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	var rows []BeefTVMembership
	if err := tx.Where("owner_type = ? AND owner_id = ? AND status NOT IN ?",
		BeefTVMembershipOwnerUser, userID, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
		Order("current_period_end DESC, id DESC").
		Limit(5).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		m := &rows[i]
		effStatus := effectiveMembershipStatus(m, now)
		if effStatus == BeefTVMembershipStatusActive || effStatus == BeefTVMembershipStatusGrace {
			plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, m.PlanCode)
			if pErr != nil && !errors.Is(pErr, ErrBeefTVPlanNotFound) {
				return nil, pErr
			}
			planName := m.PlanCode
			scope := BeefTVMembershipScopePersonal
			storageLimit := m.StorageLimitBytes
			dlLimit := m.MonthlyDownloadBytes
			historyDays := m.VersionHistoryDays
			spec := DefaultBeefTVMembershipPlanSpec(m.PlanCode)
			webAccessEnabled := spec.WebAccessEnabled
			exportMinutes := spec.MonthlyCloudExportMinutes
			if pErr == nil && plan != nil {
				planName = plan.Name
				scope = plan.Scope
				if plan.StorageLimitBytes > 0 {
					storageLimit = plan.StorageLimitBytes
				}
				if plan.MonthlyDownloadBytes > 0 {
					dlLimit = plan.MonthlyDownloadBytes
				}
				if plan.VersionHistoryDays > 0 {
					historyDays = plan.VersionHistoryDays
				}
				webAccessEnabled = plan.WebAccessEnabled
				exportMinutes = plan.MonthlyCloudExportMinutes
			}
			return &EffectiveBeefTVMembership{
				PlanCode:                  m.PlanCode,
				PlanName:                  planName,
				Scope:                     scope,
				Status:                    effStatus,
				BillingCycle:              m.BillingCycle,
				SeatLimit:                 m.SeatLimit,
				ExtraSeats:                m.ExtraSeats,
				StorageLimitBytes:         storageLimit,
				MonthlyDownloadBytes:      dlLimit,
				VersionHistoryDays:        historyDays,
				MonthlyBonusQuota:         0,
				WebAccessEnabled:          webAccessEnabled,
				MonthlyCloudExportMinutes: exportMinutes,
				CurrentPeriodStart:        m.CurrentPeriodStart,
				CurrentPeriodEnd:          m.CurrentPeriodEnd,
				GraceUntil:                m.GraceUntil,
				MembershipID:              m.ID,
			}, nil
		}
	}
	freePlan, err := GetBeefTVMembershipPlanByCodeWithDB(tx, BeefTVPlanFree)
	if err != nil {
		if errors.Is(err, ErrBeefTVPlanNotFound) {
			return defaultFreeEffectiveMembership(), nil
		}
		return nil, err
	}
	return &EffectiveBeefTVMembership{
		PlanCode:                  freePlan.Code,
		PlanName:                  freePlan.Name,
		Scope:                     freePlan.Scope,
		Status:                    BeefTVMembershipStatusActive,
		BillingCycle:              BeefTVBillingCycleManual,
		SeatLimit:                 freePlan.IncludedSeats,
		ExtraSeats:                0,
		StorageLimitBytes:         freePlan.StorageLimitBytes,
		MonthlyDownloadBytes:      freePlan.MonthlyDownloadBytes,
		VersionHistoryDays:        freePlan.VersionHistoryDays,
		MonthlyBonusQuota:         0,
		WebAccessEnabled:          freePlan.WebAccessEnabled,
		MonthlyCloudExportMinutes: freePlan.MonthlyCloudExportMinutes,
	}, nil
}

// ResolveEffectiveTeamMembership resolves a team's active/grace/expired Studio membership.
func ResolveEffectiveTeamMembership(teamID int, now int64) (*EffectiveBeefTVMembership, error) {
	return ResolveEffectiveTeamMembershipWithDB(DB, teamID, now)
}

func ResolveEffectiveTeamMembershipWithDB(tx *gorm.DB, teamID int, now int64) (*EffectiveBeefTVMembership, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	studioPlan, _ := GetBeefTVMembershipPlanByCodeWithDB(tx, BeefTVPlanStudio)
	var rows []BeefTVMembership
	if err := tx.Where("owner_type = ? AND owner_id = ? AND status NOT IN ?",
		BeefTVMembershipOwnerTeam, teamID, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
		Order("current_period_end DESC, id DESC").
		Limit(5).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		best := &rows[0]
		for i := range rows {
			st := effectiveMembershipStatus(&rows[i], now)
			if st == BeefTVMembershipStatusActive {
				best = &rows[i]
				break
			}
		}
		effStatus := effectiveMembershipStatus(best, now)
		planName := best.PlanCode
		storageLimit := best.StorageLimitBytes
		dlLimit := best.MonthlyDownloadBytes
		historyDays := best.VersionHistoryDays
		spec := DefaultBeefTVMembershipPlanSpec(best.PlanCode)
		webAccessEnabled := spec.WebAccessEnabled
		exportMinutes := spec.MonthlyCloudExportMinutes
		plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, best.PlanCode)
		if pErr != nil && !errors.Is(pErr, ErrBeefTVPlanNotFound) {
			return nil, pErr
		}
		if pErr == nil && plan != nil {
			planName = plan.Name
			if plan.StorageLimitBytes > 0 {
				storageLimit = plan.StorageLimitBytes
			}
			if plan.MonthlyDownloadBytes > 0 {
				dlLimit = plan.MonthlyDownloadBytes
			}
			if plan.VersionHistoryDays > 0 {
				historyDays = plan.VersionHistoryDays
			}
			webAccessEnabled = plan.WebAccessEnabled
			exportMinutes = plan.MonthlyCloudExportMinutes
		}
		if effStatus != BeefTVMembershipStatusActive && effStatus != BeefTVMembershipStatusGrace {
			webAccessEnabled = false
			exportMinutes = 0
		}
		return &EffectiveBeefTVMembership{
			PlanCode:                  best.PlanCode,
			PlanName:                  planName,
			Scope:                     BeefTVMembershipScopeTeam,
			Status:                    effStatus,
			BillingCycle:              best.BillingCycle,
			SeatLimit:                 best.SeatLimit,
			ExtraSeats:                best.ExtraSeats,
			StorageLimitBytes:         storageLimit,
			MonthlyDownloadBytes:      dlLimit,
			VersionHistoryDays:        historyDays,
			MonthlyBonusQuota:         0,
			WebAccessEnabled:          webAccessEnabled,
			MonthlyCloudExportMinutes: exportMinutes,
			CurrentPeriodStart:        best.CurrentPeriodStart,
			CurrentPeriodEnd:          best.CurrentPeriodEnd,
			GraceUntil:                best.GraceUntil,
			MembershipID:              best.ID,
		}, nil
	}
	_ = studioPlan
	return &EffectiveBeefTVMembership{
		PlanCode:                  BeefTVPlanStudio,
		PlanName:                  "未开通团队云空间",
		Scope:                     BeefTVMembershipScopeTeam,
		Status:                    BeefTVMembershipStatusNone,
		BillingCycle:              "",
		SeatLimit:                 0,
		StorageLimitBytes:         0,
		MonthlyDownloadBytes:      0,
		VersionHistoryDays:        0,
		WebAccessEnabled:          false,
		MonthlyCloudExportMinutes: 0,
	}, nil
}

// HasUserWebEditionAccess checks whether userID is entitled to access BeefTV Web Edition
// via an active/grace personal Pro plan or an active (non-frozen) Studio team membership.
func HasUserWebEditionAccess(ctx context.Context, userID int) (bool, string, error) {
	if DB == nil {
		return false, "", errors.New("database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return HasUserWebEditionAccessWithDB(DB.WithContext(ctx), userID, time.Now().Unix())
}

func HasUserWebEditionAccessWithDB(tx *gorm.DB, userID int, now int64) (bool, string, error) {
	if tx == nil {
		return false, "", errors.New("database is nil")
	}
	if userID <= 0 {
		return false, "", nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	if tx.Migrator().HasTable(&BeefTVMembership{}) && tx.Migrator().HasTable(&BeefTVMembershipPlan{}) {
		eff, err := ResolveEffectiveUserMembershipWithDB(tx, userID, now)
		if err != nil {
			return false, "", err
		}
		if IsWebEditionEntitled(eff) {
			return true, eff.PlanCode, nil
		}
	}
	if tx.Migrator().HasTable(&BeefTVTeamMember{}) && tx.Migrator().HasTable(&BeefTVTeam{}) &&
		tx.Migrator().HasTable(&BeefTVMembership{}) && tx.Migrator().HasTable(&BeefTVMembershipPlan{}) {
		var teamIDs []int
		if err := tx.Model(&BeefTVTeamMember{}).
			Where("user_id = ? AND status = ? AND cloud_sync_enabled = ?", userID, BeefTVTeamMemberStatusActive, true).
			Order("joined_at ASC, id ASC").
			Pluck("team_id", &teamIDs).Error; err != nil {
			return false, "", err
		}
		if len(teamIDs) > 0 {
			var activeTeams []BeefTVTeam
			if err := tx.Where("id IN ? AND status = ?", teamIDs, BeefTVTeamStatusActive).Find(&activeTeams).Error; err != nil {
				return false, "", err
			}
			for _, t := range activeTeams {
				teamEff, err := ResolveEffectiveTeamMembershipWithDB(tx, t.ID, now)
				if err != nil {
					return false, "", err
				}
				if IsWebEditionEntitled(teamEff) {
					return true, teamEff.PlanCode, nil
				}
			}
		}
	}
	return false, BeefTVPlanFree, nil
}

// HasWebTokenSpaceAccess enforces live per-request Web Edition entitlement for
// a minted beeftv-web token scoped either to a personal space (teamID == 0) or
// an active Studio team space (teamID > 0).
func HasWebTokenSpaceAccess(ctx context.Context, userID int, teamID int) (bool, error) {
	if DB == nil {
		return false, errors.New("database is nil")
	}
	if userID <= 0 {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	db := DB.WithContext(ctx)
	now := time.Now().Unix()
	if teamID > 0 {
		if !db.Migrator().HasTable(&BeefTVTeamMember{}) || !db.Migrator().HasTable(&BeefTVTeam{}) ||
			!db.Migrator().HasTable(&BeefTVMembership{}) || !db.Migrator().HasTable(&BeefTVMembershipPlan{}) {
			return false, nil
		}
		var memberCount int64
		if err := db.Model(&BeefTVTeamMember{}).
			Where("team_id = ? AND user_id = ? AND status = ? AND cloud_sync_enabled = ?", teamID, userID, BeefTVTeamMemberStatusActive, true).
			Count(&memberCount).Error; err != nil {
			return false, err
		}
		if memberCount == 0 {
			return false, nil
		}
		var team BeefTVTeam
		if err := db.Where("id = ? AND status = ?", teamID, BeefTVTeamStatusActive).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
		eff, err := ResolveEffectiveTeamMembershipWithDB(db, team.ID, now)
		if err != nil {
			return false, err
		}
		return IsWebEditionEntitled(eff), nil
	}
	if !db.Migrator().HasTable(&BeefTVMembership{}) || !db.Migrator().HasTable(&BeefTVMembershipPlan{}) {
		return false, nil
	}
	eff, err := ResolveEffectiveUserMembershipWithDB(db, userID, now)
	if err != nil {
		return false, err
	}
	return IsWebEditionEntitled(eff), nil
}

type BeefTVSubscribeResult struct {
	Membership *BeefTVMembership `json:"membership"`
	Team       *BeefTVTeam       `json:"team,omitempty"`
	PaidFen    int64             `json:"paid_fen"`
	PaidQuota  int64             `json:"paid_quota"`
}

func billingCycleDurationSeconds(cycle string) (int64, error) {
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case BeefTVBillingCycleMonthly:
		return 30 * 86400, nil
	case BeefTVBillingCycleYearly:
		return 365 * 86400, nil
	default:
		return 0, ErrBeefTVInvalidBillingCycle
	}
}

func effectiveExtraSeatYearlyFen(plan *BeefTVMembershipPlan) int64 {
	if plan == nil {
		return 0
	}
	if plan.ExtraSeatYearlyFen > 0 {
		return plan.ExtraSeatYearlyFen
	}
	return plan.ExtraSeatMonthlyFen * 12
}

func effectiveExtraSeatYearlyUSDCents(plan *BeefTVMembershipPlan) int64 {
	if plan == nil {
		return 0
	}
	if plan.ExtraSeatYearlyUSDCents > 0 {
		return plan.ExtraSeatYearlyUSDCents
	}
	return plan.ExtraSeatMonthlyUSDCents * 12
}

func computeSubscriptionPriceMinor(plan *BeefTVMembershipPlan, cycle string, extraSeats int, currency string) (int64, error) {
	if !strings.EqualFold(strings.TrimSpace(currency), "USD") {
		return computeSubscriptionPriceFen(plan, cycle, extraSeats)
	}
	if plan == nil {
		return 0, ErrBeefTVPlanNotFound
	}
	if extraSeats < 0 {
		return 0, ErrBeefTVInvalidSeatCount
	}
	if plan.MaxSeats > 0 && plan.IncludedSeats+extraSeats > plan.MaxSeats {
		return 0, fmt.Errorf("%w: up to %d seats supported", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
	}
	switch cycle {
	case BeefTVBillingCycleMonthly:
		return plan.MonthlyPriceUSDCents + int64(extraSeats)*plan.ExtraSeatMonthlyUSDCents, nil
	case BeefTVBillingCycleYearly:
		return plan.YearlyPriceUSDCents + int64(extraSeats)*effectiveExtraSeatYearlyUSDCents(plan), nil
	default:
		return 0, ErrBeefTVInvalidBillingCycle
	}
}

func computeSubscriptionPriceFen(plan *BeefTVMembershipPlan, cycle string, extraSeats int) (int64, error) {
	if plan == nil {
		return 0, ErrBeefTVPlanNotFound
	}
	if extraSeats < 0 {
		return 0, ErrBeefTVInvalidSeatCount
	}
	if plan.MaxSeats > 0 && plan.IncludedSeats+extraSeats > plan.MaxSeats {
		return 0, fmt.Errorf("%w: 最多支持 %d 个席位", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
	}
	switch cycle {
	case BeefTVBillingCycleMonthly:
		return plan.MonthlyPriceFen + int64(extraSeats)*plan.ExtraSeatMonthlyFen, nil
	case BeefTVBillingCycleYearly:
		return plan.YearlyPriceFen + int64(extraSeats)*effectiveExtraSeatYearlyFen(plan), nil
	default:
		return 0, ErrBeefTVInvalidBillingCycle
	}
}

// ComputeSeatExpansionPriceFen computes the exact CNY fen cost for adding `addSeats` mid-cycle.
// Uses billing-cycle-aware pricing: 30-day remaining months × monthly seat price, capped at the
// yearly seat price for yearly memberships (so adding seats on a 12-month yearly plan never
// costs more than the advertised annual seat price).
// ComputeSeatExpansionPriceMinor computes the exact minor-unit cost (CNY fen or USD cents)
// for adding `addSeats` mid-cycle using the same 30-day remaining month & yearly cap formula.
func ComputeSeatExpansionPriceMinor(plan *BeefTVMembershipPlan, billingCycle string, addSeats int, nowUnix, periodEnd int64, currency string) int64 {
	if !strings.EqualFold(strings.TrimSpace(currency), "USD") {
		return ComputeSeatExpansionPriceFen(plan, billingCycle, addSeats, nowUnix, periodEnd)
	}
	if plan == nil || addSeats <= 0 {
		return 0
	}
	months := int64(1)
	remainingSec := int64(0)
	if periodEnd > nowUnix {
		remainingSec = periodEnd - nowUnix
		months = (remainingSec + 30*86400 - 1) / (30 * 86400)
		if months < 1 {
			months = 1
		}
		if months > 12 {
			months = 12
		}
	}
	perSeatCents := plan.ExtraSeatMonthlyUSDCents * months
	if strings.EqualFold(strings.TrimSpace(billingCycle), BeefTVBillingCycleYearly) {
		yearlySeat := effectiveExtraSeatYearlyUSDCents(plan)
		if yearlySeat > 0 && (remainingSec >= 335*86400 || perSeatCents > yearlySeat) {
			perSeatCents = yearlySeat
		}
	}
	return int64(addSeats) * perSeatCents
}

func ComputeSeatExpansionPriceFen(plan *BeefTVMembershipPlan, billingCycle string, addSeats int, nowUnix, periodEnd int64) int64 {
	if plan == nil || addSeats <= 0 {
		return 0
	}
	months := int64(1)
	remainingSec := int64(0)
	if periodEnd > nowUnix {
		remainingSec = periodEnd - nowUnix
		months = (remainingSec + 30*86400 - 1) / (30 * 86400)
		if months < 1 {
			months = 1
		}
		if months > 12 {
			months = 12
		}
	}
	perSeatFen := plan.ExtraSeatMonthlyFen * months
	if strings.EqualFold(strings.TrimSpace(billingCycle), BeefTVBillingCycleYearly) {
		yearlySeat := effectiveExtraSeatYearlyFen(plan)
		if yearlySeat > 0 && (remainingSec >= 335*86400 || perSeatFen > yearlySeat) {
			perSeatFen = yearlySeat
		}
	}
	return int64(addSeats) * perSeatFen
}

// UpdateBeefTVMembershipPlan lets root admins live-tune pricing, storage, download limits, or seats.
type BeefTVPlanUpdateInput struct {
	Name                      *string  `json:"name"`
	Description               *string  `json:"description"`
	MonthlyPriceFen           *int64   `json:"monthly_price_fen"`
	YearlyPriceFen            *int64   `json:"yearly_price_fen"`
	ExtraSeatMonthlyFen       *int64   `json:"extra_seat_monthly_fen"`
	ExtraSeatYearlyFen        *int64   `json:"extra_seat_yearly_fen"`
	MonthlyPriceUSDCents      *int64   `json:"monthly_price_usd_cents"`
	YearlyPriceUSDCents       *int64   `json:"yearly_price_usd_cents"`
	ExtraSeatMonthlyUSDCents  *int64   `json:"extra_seat_monthly_usd_cents"`
	ExtraSeatYearlyUSDCents   *int64   `json:"extra_seat_yearly_usd_cents"`
	StorageLimitBytes         *int64   `json:"storage_limit_bytes"`
	MonthlyDownloadBytes      *int64   `json:"monthly_download_bytes"`
	VersionHistoryDays        *int     `json:"version_history_days"`
	IncludedSeats             *int     `json:"included_seats"`
	MaxSeats                  *int     `json:"max_seats"`
	MonthlyBonusQuota         *int     `json:"monthly_bonus_quota"`
	WebAccessEnabled          *bool    `json:"web_access_enabled"`
	MonthlyCloudExportMinutes *int     `json:"monthly_cloud_export_minutes"`
	Features                  []string `json:"features"`
	Enabled                   *bool    `json:"enabled"`
}

func UpdateBeefTVMembershipPlan(code string, input BeefTVPlanUpdateInput) (*BeefTVMembershipPlan, error) {
	var updated BeefTVMembershipPlan
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := GetBeefTVMembershipPlanByCodeWithDB(tx, code)
		if err != nil {
			return err
		}
		if input.Name != nil {
			name := strings.TrimSpace(*input.Name)
			if name == "" || len([]rune(name)) > 64 {
				return fmt.Errorf("%w: 套餐名称须为 1 到 64 个字符", ErrBeefTVInvalidInput)
			}
			plan.Name = name
		}
		if input.Description != nil {
			desc := strings.TrimSpace(*input.Description)
			if len([]rune(desc)) > 255 {
				return fmt.Errorf("%w: 套餐描述不能超过 255 个字符", ErrBeefTVInvalidInput)
			}
			plan.Description = desc
		}
		if input.MonthlyPriceFen != nil {
			if *input.MonthlyPriceFen < 0 {
				return fmt.Errorf("%w: 月付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.MonthlyPriceFen = *input.MonthlyPriceFen
		}
		if input.YearlyPriceFen != nil {
			if *input.YearlyPriceFen < 0 {
				return fmt.Errorf("%w: 年付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.YearlyPriceFen = *input.YearlyPriceFen
		}
		if input.ExtraSeatMonthlyFen != nil {
			if *input.ExtraSeatMonthlyFen < 0 {
				return fmt.Errorf("%w: 额外席位月付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.ExtraSeatMonthlyFen = *input.ExtraSeatMonthlyFen
		}
		if input.ExtraSeatYearlyFen != nil {
			if *input.ExtraSeatYearlyFen < 0 {
				return fmt.Errorf("%w: 额外席位年付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.ExtraSeatYearlyFen = *input.ExtraSeatYearlyFen
		}
		if input.MonthlyPriceUSDCents != nil {
			if *input.MonthlyPriceUSDCents < 0 {
				return fmt.Errorf("%w: 美元月付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.MonthlyPriceUSDCents = *input.MonthlyPriceUSDCents
		}
		if input.YearlyPriceUSDCents != nil {
			if *input.YearlyPriceUSDCents < 0 {
				return fmt.Errorf("%w: 美元年付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.YearlyPriceUSDCents = *input.YearlyPriceUSDCents
		}
		if input.ExtraSeatMonthlyUSDCents != nil {
			if *input.ExtraSeatMonthlyUSDCents < 0 {
				return fmt.Errorf("%w: 美元额外席位月付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.ExtraSeatMonthlyUSDCents = *input.ExtraSeatMonthlyUSDCents
		}
		if input.ExtraSeatYearlyUSDCents != nil {
			if *input.ExtraSeatYearlyUSDCents < 0 {
				return fmt.Errorf("%w: 美元额外席位年付价格不能为负", ErrBeefTVInvalidInput)
			}
			plan.ExtraSeatYearlyUSDCents = *input.ExtraSeatYearlyUSDCents
		}
		if input.StorageLimitBytes != nil {
			if *input.StorageLimitBytes < 0 {
				return fmt.Errorf("%w: 存储空间上限不能为负", ErrBeefTVInvalidInput)
			}
			plan.StorageLimitBytes = *input.StorageLimitBytes
		}
		if input.MonthlyDownloadBytes != nil {
			if *input.MonthlyDownloadBytes < 0 {
				return fmt.Errorf("%w: 月度下载流量不能为负", ErrBeefTVInvalidInput)
			}
			plan.MonthlyDownloadBytes = *input.MonthlyDownloadBytes
		}
		if input.VersionHistoryDays != nil {
			if *input.VersionHistoryDays < 0 {
				return fmt.Errorf("%w: 历史记录天数不能为负", ErrBeefTVInvalidInput)
			}
			plan.VersionHistoryDays = *input.VersionHistoryDays
		}
		if input.IncludedSeats != nil {
			if *input.IncludedSeats < 1 {
				return ErrBeefTVInvalidSeatCount
			}
			plan.IncludedSeats = *input.IncludedSeats
		}
		if input.MaxSeats != nil {
			if *input.MaxSeats < 1 {
				return ErrBeefTVInvalidSeatCount
			}
			plan.MaxSeats = *input.MaxSeats
		}
		if plan.MaxSeats > 0 && plan.IncludedSeats > plan.MaxSeats {
			return ErrBeefTVInvalidSeatCount
		}
		if input.MonthlyBonusQuota != nil {
			if *input.MonthlyBonusQuota != 0 {
				return fmt.Errorf("%w: 每月赠送算力额度将在后续版本开放，当前请保持为 0", ErrBeefTVInvalidInput)
			}
			plan.MonthlyBonusQuota = 0
		}
		if input.WebAccessEnabled != nil {
			plan.WebAccessEnabled = *input.WebAccessEnabled
		}
		if input.MonthlyCloudExportMinutes != nil {
			if *input.MonthlyCloudExportMinutes < 0 {
				return fmt.Errorf("%w: 每月云端导出时长不能为负", ErrBeefTVInvalidInput)
			}
			plan.MonthlyCloudExportMinutes = *input.MonthlyCloudExportMinutes
		}
		if input.Features != nil {
			b, _ := json.Marshal(input.Features)
			plan.FeaturesJSON = string(b)
		}
		if input.Enabled != nil {
			plan.Enabled = *input.Enabled
		}
		plan.UpdatedAt = time.Now().Unix()
		if err := tx.Save(plan).Error; err != nil {
			return err
		}
		updated = *plan
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// AdminGrantBeefTVMembership lets root admins manually grant or extend a user/team membership.
type BeefTVAdminGrantParams struct {
	OwnerType    string `json:"owner_type"` // "user" or "team"
	UserID       int    `json:"user_id"`    // required when owner_type == "user", or owner of new studio team when owner_type == "team" and team_public_id is empty
	TeamPublicID string `json:"team_public_id"`
	TeamName     string `json:"team_name"`
	PlanCode     string `json:"plan_code"`
	DurationDays int    `json:"duration_days"`
	ExtraSeats   int    `json:"extra_seats"`
	Note         string `json:"note"`
}

func AdminGrantBeefTVMembership(params BeefTVAdminGrantParams, now time.Time) (*BeefTVSubscribeResult, error) {
	if params.DurationDays <= 0 || params.DurationDays > 3650 {
		return nil, fmt.Errorf("%w: 有效天数须在 1 到 3650 天之间", ErrBeefTVInvalidInput)
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	durationSec := int64(params.DurationDays) * 86400
	var out BeefTVSubscribeResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		plan, err := GetBeefTVMembershipPlanByCodeWithDB(tx, params.PlanCode)
		if err != nil {
			return err
		}
		if plan.Code == BeefTVPlanFree {
			return ErrBeefTVPlanNotPurchasable
		}
		extraSeats := params.ExtraSeats
		if extraSeats < 0 {
			return ErrBeefTVInvalidSeatCount
		}
		ownerType := strings.ToLower(strings.TrimSpace(params.OwnerType))
		if ownerType == "" {
			if plan.Scope == BeefTVMembershipScopeTeam {
				ownerType = BeefTVMembershipOwnerTeam
			} else {
				ownerType = BeefTVMembershipOwnerUser
			}
		}
		if (plan.Scope == BeefTVMembershipScopeTeam && ownerType != BeefTVMembershipOwnerTeam) ||
			(plan.Scope == BeefTVMembershipScopePersonal && ownerType != BeefTVMembershipOwnerUser) {
			return fmt.Errorf("%w: 归属类型与套餐范围不匹配", ErrBeefTVInvalidInput)
		}
		var ownerID int
		var team *BeefTVTeam
		switch ownerType {
		case BeefTVMembershipOwnerUser:
			if params.UserID <= 0 {
				return fmt.Errorf("%w: 请指定目标用户 ID", ErrBeefTVInvalidInput)
			}
			var u User
			if err := forUpdateTx(tx).Select("id").First(&u, params.UserID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("%w: 目标用户不存在", ErrBeefTVInvalidInput)
				}
				return err
			}
			ownerID = u.Id
			extraSeats = 0
		case BeefTVMembershipOwnerTeam:
			if strings.TrimSpace(params.TeamPublicID) != "" {
				var existing BeefTVTeam
				if err := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(params.TeamPublicID)).First(&existing).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return ErrBeefTVTeamNotFound
					}
					return err
				}
				team = &existing
				ownerID = existing.ID
			} else {
				if params.UserID <= 0 {
					return fmt.Errorf("%w: 新建团队时请指定负责人用户 ID", ErrBeefTVInvalidInput)
				}
				var u User
				if err := forUpdateTx(tx).Select("id").First(&u, params.UserID).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return fmt.Errorf("%w: 负责人用户不存在", ErrBeefTVInvalidInput)
					}
					return err
				}
				name := strings.TrimSpace(params.TeamName)
				if name == "" {
					name = "团队空间"
				}
				created, cErr := createBeefTVTeamWithDB(tx, u.Id, name, nowUnix)
				if cErr != nil {
					return cErr
				}
				team = created
				ownerID = created.ID
			}
		default:
			return fmt.Errorf("%w: 无效的归属类型", ErrBeefTVInvalidInput)
		}

		seatLimit := plan.IncludedSeats + extraSeats
		if plan.MaxSeats > 0 && seatLimit > plan.MaxSeats {
			return ErrBeefTVInvalidSeatCount
		}
		if ownerType == BeefTVMembershipOwnerTeam {
			seatUsed, sErr := countTeamCloudSyncSeatsWithDB(tx, ownerID)
			if sErr != nil {
				return sErr
			}
			if seatLimit < int(seatUsed) {
				return fmt.Errorf("%w：当前已有 %d 位成员分配了云同步席位，总席位不能少于已分配席位数", ErrBeefTVTeamCloudSyncSeatFull, seatUsed)
			}
		}

		var current BeefTVMembership
		hasCurrent := false
		if err := forUpdateTx(tx).
			Where("owner_type = ? AND owner_id = ? AND plan_code = ? AND status NOT IN ?",
				ownerType, ownerID, plan.Code, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
			Order("current_period_end DESC, id DESC").
			First(&current).Error; err == nil {
			hasCurrent = true
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		periodStart := nowUnix
		periodEnd := nowUnix + durationSec
		if hasCurrent && current.CurrentPeriodEnd > nowUnix {
			periodStart = current.CurrentPeriodStart
			periodEnd = current.CurrentPeriodEnd + durationSec
		}
		if hasCurrent {
			if err := tx.Model(&BeefTVMembership{}).
				Where("id = ?", current.ID).
				Updates(map[string]any{
					"status":     BeefTVMembershipStatusSuperseded,
					"updated_at": nowUnix,
				}).Error; err != nil {
				return err
			}
		}
		graceUntil := periodEnd + int64(BeefTVMembershipGraceDays)*86400
		note := truncateBeefTVRunes(params.Note, 255)
		if note == "" {
			note = "管理员开通"
		}
		created := BeefTVMembership{
			OwnerType:            ownerType,
			OwnerID:              ownerID,
			PlanCode:             plan.Code,
			BillingCycle:         BeefTVBillingCycleManual,
			Status:               BeefTVMembershipStatusActive,
			SeatLimit:            seatLimit,
			ExtraSeats:           extraSeats,
			StorageLimitBytes:    plan.StorageLimitBytes,
			MonthlyDownloadBytes: plan.MonthlyDownloadBytes,
			VersionHistoryDays:   plan.VersionHistoryDays,
			CurrentPeriodStart:   periodStart,
			CurrentPeriodEnd:     periodEnd,
			GraceUntil:           graceUntil,
			Source:               "admin_grant",
			Note:                 note,
			CreatedAt:            nowUnix,
			UpdatedAt:            nowUnix,
		}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		if ownerType == BeefTVMembershipOwnerTeam {
			if err := ensureTeamCloudSyncOwnerSeatWithDB(tx, ownerID, nowUnix); err != nil {
				return err
			}
		}
		out.Membership = &created
		out.Team = team
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
