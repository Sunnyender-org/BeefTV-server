package model

import (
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
	ErrBeefTVStudioRequired      = errors.New("创建团队空间需要先开通 Studio 团队版会员")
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
	ID                   int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Code                 string `json:"code" gorm:"type:varchar(32);uniqueIndex;not null"`
	Name                 string `json:"name" gorm:"type:varchar(64);not null"`
	Description          string `json:"description" gorm:"type:varchar(255);default:''"`
	Scope                string `json:"scope" gorm:"type:varchar(16);not null;default:'personal'"`
	MonthlyPriceFen      int64  `json:"monthly_price_fen" gorm:"not null;default:0"`
	YearlyPriceFen       int64  `json:"yearly_price_fen" gorm:"not null;default:0"`
	ExtraSeatMonthlyFen  int64  `json:"extra_seat_monthly_fen" gorm:"not null;default:0"`
	ExtraSeatYearlyFen   int64  `json:"extra_seat_yearly_fen" gorm:"not null;default:0"`
	StorageLimitBytes    int64  `json:"storage_limit_bytes" gorm:"not null;default:0"`
	MonthlyDownloadBytes int64  `json:"monthly_download_bytes" gorm:"not null;default:0"`
	VersionHistoryDays   int    `json:"version_history_days" gorm:"not null;default:7"`
	IncludedSeats        int    `json:"included_seats" gorm:"not null;default:1"`
	MaxSeats             int    `json:"max_seats" gorm:"not null;default:1"`
	MonthlyBonusQuota    int    `json:"monthly_bonus_quota" gorm:"not null;default:0"`
	FeaturesJSON         string `json:"-" gorm:"type:text"`
	Enabled              bool   `json:"enabled" gorm:"not null;default:true"`
	SortOrder            int    `json:"sort_order" gorm:"not null;default:0"`
	CreatedAt            int64  `json:"created_at" gorm:"bigint;not null;default:0"`
	UpdatedAt            int64  `json:"updated_at" gorm:"bigint;not null;default:0"`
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
	PlanCode             string `json:"plan_code"`
	PlanName             string `json:"plan_name"`
	Scope                string `json:"scope"`
	Status               string `json:"status"`
	BillingCycle         string `json:"billing_cycle"`
	SeatLimit            int    `json:"seat_limit"`
	ExtraSeats           int    `json:"extra_seats"`
	StorageLimitBytes    int64  `json:"storage_limit_bytes"`
	MonthlyDownloadBytes int64  `json:"monthly_download_bytes"`
	VersionHistoryDays   int    `json:"version_history_days"`
	MonthlyBonusQuota    int    `json:"monthly_bonus_quota"`
	CurrentPeriodStart   int64  `json:"current_period_start"`
	CurrentPeriodEnd     int64  `json:"current_period_end"`
	GraceUntil           int64  `json:"grace_until"`
	MembershipID         int    `json:"membership_id,omitempty"`
}

func defaultBeefTVMembershipPlans(now int64) []BeefTVMembershipPlan {
	encode := func(items []string) string {
		b, _ := json.Marshal(items)
		return string(b)
	}
	return []BeefTVMembershipPlan{
		{
			Code:                 BeefTVPlanFree,
			Name:                 "Free 免费版",
			Description:          "默认纯本地创作，适合个人体验云同步",
			Scope:                BeefTVMembershipScopePersonal,
			MonthlyPriceFen:      0,
			YearlyPriceFen:       0,
			ExtraSeatMonthlyFen:  0,
			ExtraSeatYearlyFen:   0,
			StorageLimitBytes:    1 * beefTVGiB,
			MonthlyDownloadBytes: 5 * beefTVGiB,
			VersionHistoryDays:   7,
			IncludedSeats:        1,
			MaxSeats:             1,
			MonthlyBonusQuota:    0,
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
			Code:                 BeefTVPlanPro,
			Name:                 "Pro 个人版",
			Description:          "多设备同步与高频个人创作",
			Scope:                BeefTVMembershipScopePersonal,
			MonthlyPriceFen:      2900,
			YearlyPriceFen:       29900,
			ExtraSeatMonthlyFen:  0,
			ExtraSeatYearlyFen:   0,
			StorageLimitBytes:    50 * beefTVGiB,
			MonthlyDownloadBytes: 100 * beefTVGiB,
			VersionHistoryDays:   30,
			IncludedSeats:        1,
			MaxSeats:             1,
			MonthlyBonusQuota:    0,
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
			Code:                 BeefTVPlanStudio,
			Name:                 "Studio 团队版",
			Description:          "团队共享算力余额池、成员额度调控与共享云空间",
			Scope:                BeefTVMembershipScopeTeam,
			MonthlyPriceFen:      29900,
			YearlyPriceFen:       298000,
			ExtraSeatMonthlyFen:  4900,
			ExtraSeatYearlyFen:   49000,
			StorageLimitBytes:    200 * beefTVGiB,
			MonthlyDownloadBytes: 1 * beefTVTiB,
			VersionHistoryDays:   90,
			IncludedSeats:        5,
			MaxSeats:             200,
			MonthlyBonusQuota:    0,
			FeaturesJSON: encode([]string{
				"含 5 个成员席位（可按需增购额外席位）",
				"团队共享算力余额池与个人消费限额（总额 / 每月重置）",
				"成员冻结与移除、团队专属 API Key 隔离计费",
				"200 GB 团队共享云空间（每月 1 TB 云端下载流量，90 天历史版本）",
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
		PlanCode:             free.Code,
		PlanName:             free.Name,
		Scope:                free.Scope,
		Status:               BeefTVMembershipStatusActive,
		BillingCycle:         BeefTVBillingCycleManual,
		SeatLimit:            free.IncludedSeats,
		ExtraSeats:           0,
		StorageLimitBytes:    free.StorageLimitBytes,
		MonthlyDownloadBytes: free.MonthlyDownloadBytes,
		VersionHistoryDays:   free.VersionHistoryDays,
		MonthlyBonusQuota:    0,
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
	for _, plan := range defaultBeefTVMembershipPlans(now) {
		p := plan
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "code"}},
			DoNothing: true,
		}).Create(&p).Error; err != nil {
			return err
		}
	}
	return nil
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
			planName := m.PlanCode
			scope := BeefTVMembershipScopePersonal
			if pErr == nil && plan != nil {
				planName = plan.Name
				scope = plan.Scope
			}
			return &EffectiveBeefTVMembership{
				PlanCode:             m.PlanCode,
				PlanName:             planName,
				Scope:                scope,
				Status:               effStatus,
				BillingCycle:         m.BillingCycle,
				SeatLimit:            m.SeatLimit,
				ExtraSeats:           m.ExtraSeats,
				StorageLimitBytes:    m.StorageLimitBytes,
				MonthlyDownloadBytes: m.MonthlyDownloadBytes,
				VersionHistoryDays:   m.VersionHistoryDays,
				MonthlyBonusQuota:    0,
				CurrentPeriodStart:   m.CurrentPeriodStart,
				CurrentPeriodEnd:     m.CurrentPeriodEnd,
				GraceUntil:           m.GraceUntil,
				MembershipID:         m.ID,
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
		PlanCode:             freePlan.Code,
		PlanName:             freePlan.Name,
		Scope:                freePlan.Scope,
		Status:               BeefTVMembershipStatusActive,
		BillingCycle:         BeefTVBillingCycleManual,
		SeatLimit:            freePlan.IncludedSeats,
		ExtraSeats:           0,
		StorageLimitBytes:    freePlan.StorageLimitBytes,
		MonthlyDownloadBytes: freePlan.MonthlyDownloadBytes,
		VersionHistoryDays:   freePlan.VersionHistoryDays,
		MonthlyBonusQuota:    0,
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
		if plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, best.PlanCode); pErr == nil && plan != nil {
			planName = plan.Name
		}
		return &EffectiveBeefTVMembership{
			PlanCode:             best.PlanCode,
			PlanName:             planName,
			Scope:                BeefTVMembershipScopeTeam,
			Status:               effStatus,
			BillingCycle:         best.BillingCycle,
			SeatLimit:            best.SeatLimit,
			ExtraSeats:           best.ExtraSeats,
			StorageLimitBytes:    best.StorageLimitBytes,
			MonthlyDownloadBytes: best.MonthlyDownloadBytes,
			VersionHistoryDays:   best.VersionHistoryDays,
			MonthlyBonusQuota:    0,
			CurrentPeriodStart:   best.CurrentPeriodStart,
			CurrentPeriodEnd:     best.CurrentPeriodEnd,
			GraceUntil:           best.GraceUntil,
			MembershipID:         best.ID,
		}, nil
	}
	seatLimit := 5
	storageLimit := int64(200) * beefTVGiB
	dlLimit := int64(1) * beefTVTiB
	historyDays := 90
	planName := "Studio 团队版"
	if studioPlan != nil {
		seatLimit = studioPlan.IncludedSeats
		storageLimit = studioPlan.StorageLimitBytes
		dlLimit = studioPlan.MonthlyDownloadBytes
		historyDays = studioPlan.VersionHistoryDays
		planName = studioPlan.Name
	}
	return &EffectiveBeefTVMembership{
		PlanCode:             BeefTVPlanStudio,
		PlanName:             planName,
		Scope:                BeefTVMembershipScopeTeam,
		Status:               BeefTVMembershipStatusExpired,
		BillingCycle:         BeefTVBillingCycleManual,
		SeatLimit:            seatLimit,
		StorageLimitBytes:    storageLimit,
		MonthlyDownloadBytes: dlLimit,
		VersionHistoryDays:   historyDays,
	}, nil
}

type BeefTVSubscribeParams struct {
	UserID       int
	PlanCode     string
	BillingCycle string
	TeamPublicID string // optional: renew existing team; if empty on studio plan, creates a new team
	TeamName     string // optional: name for new studio team
	ExtraSeats   *int   // optional: when renewing an active team, nil preserves current extra_seats
	RequestID    string // optional: idempotency key (max 96 bytes)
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

// SubscribeBeefTVMembershipFromWallet purchases or renews a BeefTV membership using the caller's
// personal enterprise wallet balance. For Studio without an existing team, it atomically creates the team.
func SubscribeBeefTVMembershipFromWallet(params BeefTVSubscribeParams, now time.Time) (*BeefTVSubscribeResult, error) {
	if params.UserID <= 0 {
		return nil, fmt.Errorf("%w: 无效的用户身份", ErrBeefTVInvalidInput)
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	cycle := strings.ToLower(strings.TrimSpace(params.BillingCycle))
	durationSec, err := billingCycleDurationSeconds(cycle)
	if err != nil {
		return nil, err
	}
	planCode := strings.ToLower(strings.TrimSpace(params.PlanCode))
	if planCode == BeefTVPlanFree {
		return nil, ErrBeefTVPlanNotPurchasable
	}
	reqID, err := validateBeefTVRequestID(params.RequestID)
	if err != nil {
		return nil, err
	}

	var out BeefTVSubscribeResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		// Lock user first in canonical order (User -> Team -> Membership) to eliminate
		// concurrent first-purchase duplicate rows and request_id TOCTOU double-charges.
		var user User
		if err := forUpdateTx(tx).Select("id", "display_name", "username").First(&user, params.UserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: 用户不存在", ErrBeefTVInvalidInput)
			}
			return err
		}

		plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, planCode)
		if pErr != nil {
			return pErr
		}
		if !plan.Enabled {
			return ErrBeefTVPlanNotFound
		}

		var existingTeam *BeefTVTeam
		if plan.Scope == BeefTVMembershipScopeTeam && strings.TrimSpace(params.TeamPublicID) != "" {
			var lockedTeam BeefTVTeam
			if tErr := forUpdateTx(tx).Where("public_id = ?", strings.TrimSpace(params.TeamPublicID)).First(&lockedTeam).Error; tErr != nil {
				if errors.Is(tErr, gorm.ErrRecordNotFound) {
					return ErrBeefTVTeamNotFound
				}
				return tErr
			}
			if lockedTeam.OwnerUserID != params.UserID {
				return ErrBeefTVTeamPermissionDenied
			}
			if lockedTeam.Status != BeefTVTeamStatusActive {
				return ErrBeefTVTeamInactive
			}
			existingTeam = &lockedTeam
		}

		// Check idempotency AFTER acquiring locks so concurrent identical request_ids serialize cleanly.
		if reqID != "" {
			var existing BeefTVMembership
			if findErr := tx.Where("request_id = ?", reqID).First(&existing).Error; findErr == nil {
				if existing.PlanCode != planCode || existing.BillingCycle != cycle {
					return fmt.Errorf("%w: 重复的请求标识且参数不一致", ErrBeefTVInvalidInput)
				}
				if existing.OwnerType == BeefTVMembershipOwnerUser {
					if existing.OwnerID != params.UserID || plan.Scope != BeefTVMembershipScopePersonal {
						return fmt.Errorf("%w: 重复的请求标识", ErrBeefTVInvalidInput)
					}
				} else if existing.OwnerType == BeefTVMembershipOwnerTeam {
					if plan.Scope != BeefTVMembershipScopeTeam {
						return fmt.Errorf("%w: 重复的请求标识", ErrBeefTVInvalidInput)
					}
					var replayTeam BeefTVTeam
					if tErr := tx.First(&replayTeam, existing.OwnerID).Error; tErr != nil {
						return fmt.Errorf("%w: 重复的请求标识", ErrBeefTVInvalidInput)
					}
					if replayTeam.OwnerUserID != params.UserID {
						return fmt.Errorf("%w: 重复的请求标识", ErrBeefTVInvalidInput)
					}
					if strings.TrimSpace(params.TeamPublicID) != "" && replayTeam.PublicID != strings.TrimSpace(params.TeamPublicID) {
						return fmt.Errorf("%w: 重复的请求标识且团队不一致", ErrBeefTVInvalidInput)
					}
					if params.ExtraSeats != nil && *params.ExtraSeats != existing.ExtraSeats {
						return fmt.Errorf("%w: 重复的请求标识且席位数量不一致", ErrBeefTVInvalidInput)
					}
					out.Team = &replayTeam
				}
				out.Membership = &existing
				out.PaidFen = 0
				out.PaidQuota = 0
				return nil
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}

		var ownerType string
		var ownerID int
		var team *BeefTVTeam
		var periodStart = nowUnix
		var periodEnd = nowUnix + durationSec

		if plan.Scope == BeefTVMembershipScopeTeam {
			ownerType = BeefTVMembershipOwnerTeam
			if existingTeam != nil {
				team = existingTeam
				ownerID = existingTeam.ID
			} else {
				name := strings.TrimSpace(params.TeamName)
				if name == "" {
					label := strings.TrimSpace(user.DisplayName)
					if label == "" {
						label = strings.TrimSpace(user.Username)
					}
					if label != "" {
						name = label + " 的团队"
					} else {
						name = "我的团队"
					}
				}
				createdTeam, cErr := createBeefTVTeamWithDB(tx, params.UserID, name, nowUnix)
				if cErr != nil {
					return cErr
				}
				team = createdTeam
				ownerID = createdTeam.ID
			}
		} else {
			ownerType = BeefTVMembershipOwnerUser
			ownerID = params.UserID
		}

		// Load current active/latest non-superseded membership row for period stacking.
		var current BeefTVMembership
		hasCurrent := false
		if findErr := forUpdateTx(tx).
			Where("owner_type = ? AND owner_id = ? AND plan_code = ? AND status NOT IN ?",
				ownerType, ownerID, plan.Code, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
			Order("current_period_end DESC, id DESC").
			First(&current).Error; findErr == nil {
			hasCurrent = true
		} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		extraSeats := 0
		if plan.Scope == BeefTVMembershipScopeTeam {
			if hasCurrent && current.CurrentPeriodEnd > nowUnix {
				// Active Studio renewal: preserve existing paid extra seats; mid-cycle seat changes
				// must go through AddBeefTVTeamSeatsFromWallet so seat pricing cannot be bypassed or dropped.
				if params.ExtraSeats == nil {
					extraSeats = current.ExtraSeats
				} else if *params.ExtraSeats != current.ExtraSeats {
					return fmt.Errorf("%w：当前套餐仍在有效期内，续费须保持现有 %d 个额外席位；如需扩容请使用「增购席位」", ErrBeefTVInvalidSeatCount, current.ExtraSeats)
				} else {
					extraSeats = *params.ExtraSeats
				}
			} else if params.ExtraSeats != nil {
				extraSeats = *params.ExtraSeats
			}
			if extraSeats < 0 {
				return ErrBeefTVInvalidSeatCount
			}
			if existingTeam != nil {
				var seatUsed int64
				if err := tx.Model(&BeefTVTeamMember{}).
					Where("team_id = ? AND status IN ?", ownerID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).
					Count(&seatUsed).Error; err != nil {
					return err
				}
				if plan.IncludedSeats+extraSeats < int(seatUsed) {
					return fmt.Errorf("%w：当前已有 %d 位成员，套餐席位数不能少于现有成员数", ErrBeefTVTeamSeatFull, seatUsed)
				}
			}
		}

		priceFen, priceErr := computeSubscriptionPriceFen(plan, cycle, extraSeats)
		if priceErr != nil {
			return priceErr
		}
		if priceFen <= 0 {
			return ErrBeefTVPlanNotPurchasable
		}
		priceQuota := BeefTVFenToQuota(priceFen)
		if priceQuota <= 0 || priceQuota > int64(math.MaxInt) {
			return errors.New("套餐金额配置异常")
		}

		if hasCurrent && current.CurrentPeriodEnd > nowUnix {
			periodStart = current.CurrentPeriodStart
			if periodStart <= 0 {
				periodStart = nowUnix
			}
			periodEnd = current.CurrentPeriodEnd + durationSec
		}

		// Charge personal enterprise wallet atomically.
		if err := DecreaseUserQuotaStrictForMarketWithDB(tx, params.UserID, WalletMarketEnterprise, int(priceQuota)); err != nil {
			return err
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

		seatLimit := plan.IncludedSeats + extraSeats
		graceUntil := periodEnd + int64(BeefTVMembershipGraceDays)*86400
		var reqIDPtr *string
		if reqID != "" {
			r := reqID
			reqIDPtr = &r
		}

		actionLabel := "开通"
		if hasCurrent {
			actionLabel = "续费"
		}
		saved := BeefTVMembership{
			OwnerType:            ownerType,
			OwnerID:              ownerID,
			PlanCode:             plan.Code,
			BillingCycle:         cycle,
			Status:               BeefTVMembershipStatusActive,
			SeatLimit:            seatLimit,
			ExtraSeats:           extraSeats,
			StorageLimitBytes:    plan.StorageLimitBytes,
			MonthlyDownloadBytes: plan.MonthlyDownloadBytes,
			VersionHistoryDays:   plan.VersionHistoryDays,
			CurrentPeriodStart:   periodStart,
			CurrentPeriodEnd:     periodEnd,
			GraceUntil:           graceUntil,
			Source:               "wallet",
			PaidQuota:            priceQuota,
			RequestID:            reqIDPtr,
			Note:                 truncateBeefTVRunes(fmt.Sprintf("余额%s %s（%s）", actionLabel, plan.Name, cycle), 255),
			CreatedAt:            nowUnix,
			UpdatedAt:            nowUnix,
		}
		if err := tx.Create(&saved).Error; err != nil {
			return err
		}

		out = BeefTVSubscribeResult{
			Membership: &saved,
			Team:       team,
			PaidFen:    priceFen,
			PaidQuota:  priceQuota,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// AddBeefTVTeamSeatsFromWallet expands a team's active Studio seat limit from the owner's enterprise wallet.
func AddBeefTVTeamSeatsFromWallet(ownerUserID int, teamPublicID string, addSeats int, requestID string, now time.Time) (*BeefTVSubscribeResult, error) {
	if ownerUserID <= 0 || strings.TrimSpace(teamPublicID) == "" {
		return nil, ErrBeefTVTeamNotFound
	}
	if addSeats <= 0 || addSeats > 100 {
		return nil, ErrBeefTVInvalidSeatCount
	}
	reqID, err := validateBeefTVRequestID(requestID)
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	var out BeefTVSubscribeResult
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
		if team.Status != BeefTVTeamStatusActive {
			return ErrBeefTVTeamInactive
		}
		var membership BeefTVMembership
		if err := forUpdateTx(tx).
			Where("owner_type = ? AND owner_id = ? AND status NOT IN ?",
				BeefTVMembershipOwnerTeam, team.ID, []string{BeefTVMembershipStatusCanceled, BeefTVMembershipStatusSuperseded}).
			Order("current_period_end DESC, id DESC").
			First(&membership).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBeefTVStudioRequired
			}
			return err
		}
		if reqID != "" {
			var existingLedger BeefTVTeamWalletLedger
			if findErr := tx.Where("request_id = ?", reqID).First(&existingLedger).Error; findErr == nil {
				if existingLedger.TeamID != team.ID || existingLedger.ActorUserID != ownerUserID || existingLedger.EntryType != "seat_upgrade" {
					return fmt.Errorf("%w: 重复的扩容请求标识", ErrBeefTVInvalidInput)
				}
				out = BeefTVSubscribeResult{
					Membership: &membership,
					Team:       &team,
					PaidFen:    0,
					PaidQuota:  0,
				}
				return nil
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}
		if effectiveMembershipStatus(&membership, nowUnix) != BeefTVMembershipStatusActive {
			return ErrBeefTVStudioRequired
		}
		plan, pErr := GetBeefTVMembershipPlanByCodeWithDB(tx, membership.PlanCode)
		if pErr != nil {
			return pErr
		}
		nextSeats := membership.SeatLimit + addSeats
		if plan.MaxSeats > 0 && nextSeats > plan.MaxSeats {
			return fmt.Errorf("%w: 最多支持 %d 个席位", ErrBeefTVInvalidSeatCount, plan.MaxSeats)
		}
		priceFen := ComputeSeatExpansionPriceFen(plan, membership.BillingCycle, addSeats, nowUnix, membership.CurrentPeriodEnd)
		priceQuota := BeefTVFenToQuota(priceFen)
		if priceQuota > int64(math.MaxInt) {
			return errors.New("席位扩容金额超出范围")
		}
		if priceQuota > 0 {
			if err := DecreaseUserQuotaStrictForMarketWithDB(tx, ownerUserID, WalletMarketEnterprise, int(priceQuota)); err != nil {
				return err
			}
		}
		membership.SeatLimit = nextSeats
		membership.ExtraSeats += addSeats
		membership.PaidQuota += priceQuota
		membership.UpdatedAt = nowUnix
		if err := tx.Save(&membership).Error; err != nil {
			return err
		}
		var reqIDPtr *string
		if reqID != "" {
			r := reqID
			reqIDPtr = &r
		}
		seatLedger := BeefTVTeamWalletLedger{
			TeamID:       team.ID,
			ActorUserID:  ownerUserID,
			EntryType:    "seat_upgrade",
			DeltaQuota:   0,
			BalanceAfter: team.Quota,
			RequestID:    reqIDPtr,
			Note:         truncateBeefTVRunes(fmt.Sprintf("增购 %d 个席位（总席位 %d，实付 ¥%.2f）", addSeats, nextSeats, float64(priceFen)/100.0), 255),
			CreatedAt:    nowUnix,
		}
		if err := tx.Create(&seatLedger).Error; err != nil {
			return err
		}
		out = BeefTVSubscribeResult{
			Membership: &membership,
			Team:       &team,
			PaidFen:    priceFen,
			PaidQuota:  priceQuota,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateBeefTVMembershipPlan lets root admins live-tune pricing, storage, download limits, or seats.
type BeefTVPlanUpdateInput struct {
	Name                 *string  `json:"name"`
	Description          *string  `json:"description"`
	MonthlyPriceFen      *int64   `json:"monthly_price_fen"`
	YearlyPriceFen       *int64   `json:"yearly_price_fen"`
	ExtraSeatMonthlyFen  *int64   `json:"extra_seat_monthly_fen"`
	ExtraSeatYearlyFen   *int64   `json:"extra_seat_yearly_fen"`
	StorageLimitBytes    *int64   `json:"storage_limit_bytes"`
	MonthlyDownloadBytes *int64   `json:"monthly_download_bytes"`
	VersionHistoryDays   *int     `json:"version_history_days"`
	IncludedSeats        *int     `json:"included_seats"`
	MaxSeats             *int     `json:"max_seats"`
	MonthlyBonusQuota    *int     `json:"monthly_bonus_quota"`
	Features             []string `json:"features"`
	Enabled              *bool    `json:"enabled"`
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
			var seatUsed int64
			if err := tx.Model(&BeefTVTeamMember{}).
				Where("team_id = ? AND status IN ?", ownerID, []string{BeefTVTeamMemberStatusActive, BeefTVTeamMemberStatusFrozen}).
				Count(&seatUsed).Error; err != nil {
				return err
			}
			if seatLimit < int(seatUsed) {
				return fmt.Errorf("%w：当前已有 %d 位成员，套餐席位数不能少于现有成员数", ErrBeefTVTeamSeatFull, seatUsed)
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
		out.Membership = &created
		out.Team = team
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
