package model

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/samber/hot"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Subscription duration units
const (
	SubscriptionDurationYear   = "year"
	SubscriptionDurationMonth  = "month"
	SubscriptionDurationDay    = "day"
	SubscriptionDurationHour   = "hour"
	SubscriptionDurationCustom = "custom"
)

// Subscription billing cycles used by purchase orders.
const (
	SubscriptionBillingCycleMonthly   = "monthly"
	SubscriptionBillingCycleQuarterly = "quarterly"

	SubscriptionQuarterlyDurationMultiplier = 3
)

// Subscription quota reset period
const (
	SubscriptionResetNever   = "never"
	SubscriptionResetDaily   = "daily"
	SubscriptionResetWeekly  = "weekly"
	SubscriptionResetMonthly = "monthly"
	SubscriptionResetCustom  = "custom"
)

var (
	ErrSubscriptionOrderNotFound                         = errors.New("subscription order not found")
	ErrSubscriptionOrderStatusInvalid                    = errors.New("subscription order status invalid")
	errSubscriptionAffiliateClawbackConfirmationRequired = errors.New("subscription affiliate clawback confirmation required")

	// ErrNoActiveSubscription is returned when the user has no usable active subscription.
	ErrNoActiveSubscription = errors.New("no active subscription")
	// ErrSubscriptionQuotaInsufficient is returned when the available subscription quota cannot
	// cover the requested amount (legacy all-or-nothing pre-consume), or — in the composite
	// monthly-card-fallback path — when the wallet cannot cover the overflow segment either.
	ErrSubscriptionQuotaInsufficient = errors.New("subscription quota insufficient")
	// ErrSubscriptionPreConsumeRefunded is returned when a pre-consume record for the request id
	// has already been refunded (a retry must not re-lock it).
	ErrSubscriptionPreConsumeRefunded = errors.New("subscription pre-consume already refunded")
	// ErrSubscriptionReservationConflict fails closed when a subscription changed after candidate
	// selection. The outer durable submit transaction may safely retry the entire reservation.
	ErrSubscriptionReservationConflict = errors.New("subscription reservation serialization failure")
)

const (
	subscriptionPlanCacheNamespace     = "new-api:subscription_plan:v1"
	subscriptionPlanInfoCacheNamespace = "new-api:subscription_plan_info:v1"
)

var (
	subscriptionPlanCacheOnce     sync.Once
	subscriptionPlanInfoCacheOnce sync.Once

	subscriptionPlanCache     *cachex.HybridCache[SubscriptionPlan]
	subscriptionPlanInfoCache *cachex.HybridCache[SubscriptionPlanInfo]
)

const subscriptionOrderMatchWindowSeconds int64 = 300

var subscriptionAffiliateRewardRatePattern = regexp.MustCompile(`比例\s+([0-9]+(?:\.[0-9]+)?)%`)

func subscriptionPlanCacheTTL() time.Duration {
	ttlSeconds := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_CACHE_TTL", 300)
	if ttlSeconds <= 0 {
		ttlSeconds = 300
	}
	return time.Duration(ttlSeconds) * time.Second
}

func subscriptionPlanInfoCacheTTL() time.Duration {
	ttlSeconds := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_INFO_CACHE_TTL", 120)
	if ttlSeconds <= 0 {
		ttlSeconds = 120
	}
	return time.Duration(ttlSeconds) * time.Second
}

func subscriptionPlanCacheCapacity() int {
	capacity := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_CACHE_CAP", 5000)
	if capacity <= 0 {
		capacity = 5000
	}
	return capacity
}

func subscriptionPlanInfoCacheCapacity() int {
	capacity := common.GetEnvOrDefault("SUBSCRIPTION_PLAN_INFO_CACHE_CAP", 10000)
	if capacity <= 0 {
		capacity = 10000
	}
	return capacity
}

func getSubscriptionPlanCache() *cachex.HybridCache[SubscriptionPlan] {
	subscriptionPlanCacheOnce.Do(func() {
		ttl := subscriptionPlanCacheTTL()
		subscriptionPlanCache = cachex.NewHybridCache[SubscriptionPlan](cachex.HybridCacheConfig[SubscriptionPlan]{
			Namespace: cachex.Namespace(subscriptionPlanCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[SubscriptionPlan]{},
			Memory: func() *hot.HotCache[string, SubscriptionPlan] {
				return hot.NewHotCache[string, SubscriptionPlan](hot.LRU, subscriptionPlanCacheCapacity()).
					WithTTL(ttl).
					WithJanitor().
					Build()
			},
		})
	})
	return subscriptionPlanCache
}

func getSubscriptionPlanInfoCache() *cachex.HybridCache[SubscriptionPlanInfo] {
	subscriptionPlanInfoCacheOnce.Do(func() {
		ttl := subscriptionPlanInfoCacheTTL()
		subscriptionPlanInfoCache = cachex.NewHybridCache[SubscriptionPlanInfo](cachex.HybridCacheConfig[SubscriptionPlanInfo]{
			Namespace: cachex.Namespace(subscriptionPlanInfoCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.JSONCodec[SubscriptionPlanInfo]{},
			Memory: func() *hot.HotCache[string, SubscriptionPlanInfo] {
				return hot.NewHotCache[string, SubscriptionPlanInfo](hot.LRU, subscriptionPlanInfoCacheCapacity()).
					WithTTL(ttl).
					WithJanitor().
					Build()
			},
		})
	})
	return subscriptionPlanInfoCache
}

func subscriptionPlanCacheKey(id int) string {
	if id <= 0 {
		return ""
	}
	return strconv.Itoa(id)
}

func InvalidateSubscriptionPlanCache(planId int) {
	if planId <= 0 {
		return
	}
	cache := getSubscriptionPlanCache()
	_, _ = cache.DeleteMany([]string{subscriptionPlanCacheKey(planId)})
	infoCache := getSubscriptionPlanInfoCache()
	_ = infoCache.Purge()
}

// Subscription plan
type SubscriptionPlan struct {
	Id int `json:"id"`

	Title    string `json:"title" gorm:"type:varchar(128);not null"`
	Subtitle string `json:"subtitle" gorm:"type:varchar(255);default:''"`

	// Display money amount (follow existing code style: float64 for money).
	// Keep decimal precision for MySQL/PostgreSQL; SQLite maps this field to
	// numeric in EnsureSQLiteSubscriptionTables to avoid sqlite_master DDL parse issues.
	PriceAmount float64 `json:"price_amount" gorm:"type:decimal(10,6);not null;default:0"`
	Currency    string  `json:"currency" gorm:"type:varchar(8);not null;default:'USD'"`

	// RenewalDiscount applies when an active user renews the same plan before expiry.
	// 1 = no discount, 0.95 = 95% of PriceAmount.
	// Keep this tag in sync with the SQLite numeric mapping in EnsureSQLiteSubscriptionTables.
	RenewalDiscount float64 `json:"renewal_discount" gorm:"type:decimal(5,4);not null;default:1"`
	// QuarterlyDiscount prices the derived quarterly card as PriceAmount * 3 * discount.
	// 0.9 = quarterly card is 10% off the three monthly periods.
	QuarterlyDiscount float64 `json:"quarterly_discount" gorm:"type:decimal(5,4);not null;default:0.9"`

	DurationUnit  string `json:"duration_unit" gorm:"type:varchar(16);not null;default:'month'"`
	DurationValue int    `json:"duration_value" gorm:"type:int;not null;default:1"`
	CustomSeconds int64  `json:"custom_seconds" gorm:"type:bigint;not null;default:0"`

	Enabled   bool `json:"enabled" gorm:"default:true"`
	SortOrder int  `json:"sort_order" gorm:"type:int;default:0"`

	StripePriceId  string `json:"stripe_price_id" gorm:"type:varchar(128);default:''"`
	CreemProductId string `json:"creem_product_id" gorm:"type:varchar(128);default:''"`

	// Max purchases per user (0 = unlimited)
	MaxPurchasePerUser int `json:"max_purchase_per_user" gorm:"type:int;default:0"`

	// Global inventory cap. 0 = 不限。Admin manually raises it to "add stock".
	// `CurrentSalesCount` is auto-incremented inside the create-subscription
	// transaction (atomic UPDATE) and is read-only from the admin UI.
	MaxTotalPurchases int64 `json:"max_total_purchases" gorm:"type:bigint;default:0"`
	CurrentSalesCount int64 `json:"current_sales_count" gorm:"type:bigint;default:0"`

	// Upgrade user group after purchase (empty = no change)
	UpgradeGroup string `json:"upgrade_group" gorm:"type:varchar(64);default:''"`

	// Total quota (amount in quota units, 0 = unlimited)
	TotalAmount int64 `json:"total_amount" gorm:"type:bigint;not null;default:0"`

	// Quota reset period for plan
	QuotaResetPeriod        string `json:"quota_reset_period" gorm:"type:varchar(16);default:'never'"`
	QuotaResetCustomSeconds int64  `json:"quota_reset_custom_seconds" gorm:"type:bigint;default:0"`

	// DailyRefreshEnabled lets active members reset the current period's used quota manually.
	// The field name is kept for API/DB compatibility; the entitlement is counted per
	// subscription reset period, not per calendar day.
	DailyRefreshEnabled bool `json:"daily_refresh_enabled" gorm:"default:false"`
	DailyRefreshLimit   int  `json:"daily_refresh_limit" gorm:"type:int;default:0"`
	// DailyRefreshValidDays limits how long the one-time refresh credit pack can be used
	// after it is granted. 0 means the whole subscription lifetime.
	DailyRefreshValidDays int `json:"daily_refresh_valid_days" gorm:"type:int;default:0"`
	// Optional absolute availability window for the refresh pack. 0 means unset.
	DailyRefreshValidFrom  int64 `json:"daily_refresh_valid_from" gorm:"type:bigint;default:0"`
	DailyRefreshValidUntil int64 `json:"daily_refresh_valid_until" gorm:"type:bigint;default:0"`
	// DailyRefreshAmount is kept for backward-compatible payloads; refresh always resets current period used quota.
	DailyRefreshAmount int64 `json:"daily_refresh_amount" gorm:"type:bigint;default:0"`

	CreatedAt int64 `json:"created_at" gorm:"bigint"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

func (p *SubscriptionPlan) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	p.CreatedAt = now
	p.UpdatedAt = now
	if p.RenewalDiscount <= 0 || p.RenewalDiscount > 1 {
		p.RenewalDiscount = 1
	}
	if p.QuarterlyDiscount <= 0 || p.QuarterlyDiscount > 1 {
		p.QuarterlyDiscount = 0.9
	}
	p.normalizeDailyRefreshFields()
	return nil
}

func (p *SubscriptionPlan) BeforeUpdate(tx *gorm.DB) error {
	p.UpdatedAt = common.GetTimestamp()
	p.normalizeDailyRefreshFields()
	return nil
}

// Subscription order (payment -> webhook -> create UserSubscription)
type SubscriptionOrder struct {
	Id     int     `json:"id"`
	UserId int     `json:"user_id" gorm:"index"`
	PlanId int     `json:"plan_id" gorm:"index"`
	Money  float64 `json:"money"`

	TradeNo       string `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod string `json:"payment_method" gorm:"type:varchar(50)"`
	Status        string `json:"status"`
	CreateTime    int64  `json:"create_time"`
	CompleteTime  int64  `json:"complete_time"`

	ProviderPayload string `json:"provider_payload" gorm:"type:text"`

	IsRenewal             bool  `json:"is_renewal" gorm:"default:false;index"`
	RenewalSubscriptionId int   `json:"renewal_subscription_id" gorm:"index"`
	RenewalBaseEndTime    int64 `json:"renewal_base_end_time" gorm:"bigint"`
	// Keep this decimal tag in sync with the SQLite numeric mapping in EnsureSQLiteSubscriptionTables.
	AppliedDiscount    float64 `json:"applied_discount" gorm:"type:decimal(5,4);not null;default:1"`
	BillingCycle       string  `json:"billing_cycle" gorm:"type:varchar(16);not null;default:'monthly';index"`
	DurationMultiplier int     `json:"duration_multiplier" gorm:"type:int;not null;default:1"`
}

func (o *SubscriptionOrder) Insert() error {
	if o.CreateTime == 0 {
		o.CreateTime = common.GetTimestamp()
	}
	o.BillingCycle = NormalizeSubscriptionBillingCycle(o.BillingCycle)
	o.DurationMultiplier = NormalizeSubscriptionDurationMultiplier(o.DurationMultiplier)
	if o.AppliedDiscount <= 0 || o.AppliedDiscount > 1 {
		o.AppliedDiscount = 1
	}
	return DB.Create(o).Error
}

func (o *SubscriptionOrder) Update() error {
	return DB.Save(o).Error
}

func GetSubscriptionOrderByTradeNo(tradeNo string) *SubscriptionOrder {
	order, err := FindSubscriptionOrderByTradeNo(tradeNo)
	if err != nil {
		return nil
	}
	return order
}

// FindSubscriptionOrderByTradeNo is the error-aware form of
// GetSubscriptionOrderByTradeNo: a nil order with a nil error means the row does
// not exist, while a non-nil error means the lookup failed. See
// FindTopUpByTradeNo for why the difference matters to a payment callback.
func FindSubscriptionOrderByTradeNo(tradeNo string) (*SubscriptionOrder, error) {
	if tradeNo == "" {
		return nil, nil
	}
	var order SubscriptionOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &order, nil
}

// User subscription instance
type UserSubscription struct {
	Id     int `json:"id"`
	UserId int `json:"user_id" gorm:"index;index:idx_user_sub_active,priority:1"`
	PlanId int `json:"plan_id" gorm:"index"`

	AmountTotal int64 `json:"amount_total" gorm:"type:bigint;not null;default:0"`
	AmountUsed  int64 `json:"amount_used" gorm:"type:bigint;not null;default:0"`

	StartTime int64  `json:"start_time" gorm:"bigint"`
	EndTime   int64  `json:"end_time" gorm:"bigint;index;index:idx_user_sub_active,priority:3"`
	Status    string `json:"status" gorm:"type:varchar(32);index;index:idx_user_sub_active,priority:2"` // active/expired/cancelled

	Source       string `json:"source" gorm:"type:varchar(32);default:'order'"` // order/admin
	OrderTradeNo string `json:"order_trade_no" gorm:"type:varchar(255);default:'';index"`

	LastResetTime int64 `json:"last_reset_time" gorm:"type:bigint;default:0"`
	NextResetTime int64 `json:"next_reset_time" gorm:"type:bigint;default:0;index"`

	// DailyRefreshGrantedAt is the timestamp when the refresh-count pack was
	// granted to this subscription. The API field name keeps the legacy
	// "daily_refresh" prefix, but validity is counted from this grant time.
	DailyRefreshGrantedAt int64 `json:"daily_refresh_granted_at" gorm:"type:bigint;not null;default:0;index"`

	// ResetEpoch is a monotonically increasing counter, incremented every time the
	// subscription is actually reset to a new billing period (see maybeResetUserSubscriptionWithPlanTx).
	// It is the canonical "period anchor": pre-consume records store the epoch at pre-consume
	// time, and settle/refund compare against the current epoch to detect a cross-period reset.
	ResetEpoch int64 `json:"reset_epoch" gorm:"type:bigint;not null;default:0"`

	UpgradeGroup  string `json:"upgrade_group" gorm:"type:varchar(64);default:''"`
	PrevUserGroup string `json:"prev_user_group" gorm:"type:varchar(64);default:''"`

	// ExpiryReminderSentAt is the timestamp (Unix seconds) at which a
	// "subscription expiring soon" email was dispatched for this row. 0
	// means no reminder has been sent. The cron in
	// service/subscription_expiry_reminder_task.go uses this as the dedup
	// marker so it only emails each subscription once per lifetime,
	// regardless of how many cron ticks the row stays in the window.
	ExpiryReminderSentAt int64 `json:"expiry_reminder_sent_at" gorm:"type:bigint;not null;default:0;index"`

	CreatedAt int64 `json:"created_at" gorm:"bigint"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

func (s *UserSubscription) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	s.CreatedAt = now
	s.UpdatedAt = now
	return nil
}

func (s *UserSubscription) BeforeUpdate(tx *gorm.DB) error {
	s.UpdatedAt = common.GetTimestamp()
	return nil
}

type SubscriptionSummary struct {
	Subscription *UserSubscription               `json:"subscription"`
	DailyRefresh *SubscriptionDailyRefreshStatus `json:"daily_refresh,omitempty"`
}

type SubscriptionDailyRefreshStatus struct {
	Enabled      bool   `json:"enabled"`
	UsedCount    int64  `json:"used_count"`
	Limit        int    `json:"limit"`
	Remaining    int    `json:"remaining"`
	RefreshQuota int64  `json:"refresh_quota"`
	RefreshDate  string `json:"refresh_date"`
	ValidDays    int    `json:"valid_days"`
	WindowStart  int64  `json:"window_start"`
	ValidUntil   int64  `json:"valid_until"`
	LastClaimAt  int64  `json:"last_claim_at,omitempty"`
}

func NormalizeSubscriptionBillingCycle(cycle string) string {
	switch strings.TrimSpace(cycle) {
	case SubscriptionBillingCycleQuarterly:
		return SubscriptionBillingCycleQuarterly
	default:
		return SubscriptionBillingCycleMonthly
	}
}

func NormalizeSubscriptionDurationMultiplier(multiplier int) int {
	if multiplier <= 0 {
		return 1
	}
	return multiplier
}

func calcPlanEndTime(start time.Time, plan *SubscriptionPlan) (int64, error) {
	return calcPlanEndTimeWithMultiplier(start, plan, 1)
}

func calcPlanEndTimeWithMultiplier(start time.Time, plan *SubscriptionPlan, durationMultiplier int) (int64, error) {
	if plan == nil {
		return 0, errors.New("plan is nil")
	}
	durationMultiplier = NormalizeSubscriptionDurationMultiplier(durationMultiplier)
	if plan.DurationValue <= 0 && plan.DurationUnit != SubscriptionDurationCustom {
		return 0, errors.New("duration_value must be > 0")
	}
	durationValue := plan.DurationValue * durationMultiplier
	switch plan.DurationUnit {
	case SubscriptionDurationYear:
		return start.AddDate(durationValue, 0, 0).Unix(), nil
	case SubscriptionDurationMonth:
		return start.AddDate(0, durationValue, 0).Unix(), nil
	case SubscriptionDurationDay:
		return start.Add(time.Duration(durationValue) * 24 * time.Hour).Unix(), nil
	case SubscriptionDurationHour:
		return start.Add(time.Duration(durationValue) * time.Hour).Unix(), nil
	case SubscriptionDurationCustom:
		if plan.CustomSeconds <= 0 {
			return 0, errors.New("custom_seconds must be > 0")
		}
		return start.Add(time.Duration(plan.CustomSeconds*int64(durationMultiplier)) * time.Second).Unix(), nil
	default:
		return 0, fmt.Errorf("invalid duration_unit: %s", plan.DurationUnit)
	}
}

func NormalizeResetPeriod(period string) string {
	switch strings.TrimSpace(period) {
	case SubscriptionResetDaily, SubscriptionResetWeekly, SubscriptionResetMonthly, SubscriptionResetCustom:
		return strings.TrimSpace(period)
	default:
		return SubscriptionResetNever
	}
}

func calcNextResetTime(base time.Time, plan *SubscriptionPlan, endUnix int64) int64 {
	if plan == nil {
		return 0
	}
	period := NormalizeResetPeriod(plan.QuotaResetPeriod)
	if period == SubscriptionResetNever {
		return 0
	}
	var next time.Time
	switch period {
	case SubscriptionResetDaily:
		next = time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).
			AddDate(0, 0, 1)
	case SubscriptionResetWeekly:
		// Align to next Monday 00:00
		weekday := int(base.Weekday()) // Sunday=0
		// Convert to Monday=1..Sunday=7
		if weekday == 0 {
			weekday = 7
		}
		daysUntil := 8 - weekday
		next = time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).
			AddDate(0, 0, daysUntil)
	case SubscriptionResetMonthly:
		// Align to first day of next month 00:00
		next = time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, base.Location()).
			AddDate(0, 1, 0)
	case SubscriptionResetCustom:
		if plan.QuotaResetCustomSeconds <= 0 {
			return 0
		}
		next = base.Add(time.Duration(plan.QuotaResetCustomSeconds) * time.Second)
	default:
		return 0
	}
	if endUnix > 0 && next.Unix() > endUnix {
		return 0
	}
	return next.Unix()
}

func GetSubscriptionPlanById(id int) (*SubscriptionPlan, error) {
	return getSubscriptionPlanByIdTx(nil, id)
}

func getSubscriptionPlanByIdTx(tx *gorm.DB, id int) (*SubscriptionPlan, error) {
	if id <= 0 {
		return nil, errors.New("invalid plan id")
	}
	key := subscriptionPlanCacheKey(id)
	if tx == nil && key != "" {
		if cached, found, err := getSubscriptionPlanCache().Get(key); err == nil && found {
			return &cached, nil
		}
	}
	var plan SubscriptionPlan
	query := DB
	if tx != nil {
		query = tx
	}
	if err := query.Where("id = ?", id).First(&plan).Error; err != nil {
		return nil, err
	}
	if tx == nil {
		_ = getSubscriptionPlanCache().SetWithTTL(key, plan, subscriptionPlanCacheTTL())
	}
	return &plan, nil
}

func CountUserSubscriptionsByPlan(userId int, planId int) (int64, error) {
	if userId <= 0 || planId <= 0 {
		return 0, errors.New("invalid userId or planId")
	}
	var count int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND plan_id = ?", userId, planId).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func CountUserSubscriptionsByUser(userId int) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	var count int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ?", userId).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func CountActiveUserSubscriptionsByPlan(userId int, planId int) (int64, error) {
	return countActiveUserSubscriptionsByPlanTx(DB, userId, planId)
}

func CountSuccessfulSubscriptionOrdersByUser(userId int) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	var count int64
	if err := DB.Model(&SubscriptionOrder{}).
		Where("user_id = ? AND status = ?", userId, common.TopUpStatusSuccess).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func countActiveUserSubscriptionsByPlanTx(tx *gorm.DB, userId int, planId int) (int64, error) {
	if userId <= 0 || planId <= 0 {
		return 0, errors.New("invalid userId or planId")
	}
	if tx == nil {
		tx = DB
	}
	now := getDBTimestampTx(tx)
	var count int64
	if err := tx.Model(&UserSubscription{}).
		Where("user_id = ? AND plan_id = ? AND status = ? AND end_time > ?", userId, planId, "active", now).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (p *SubscriptionPlan) NormalizedRenewalDiscount() float64 {
	if p == nil {
		return 1
	}
	if p.RenewalDiscount <= 0 || p.RenewalDiscount > 1 {
		return 1
	}
	return p.RenewalDiscount
}

func (p *SubscriptionPlan) NormalizedQuarterlyDiscount() float64 {
	if p == nil {
		return 0.9
	}
	if p.QuarterlyDiscount <= 0 || p.QuarterlyDiscount > 1 {
		return 0.9
	}
	return p.QuarterlyDiscount
}

func (p *SubscriptionPlan) normalizeDailyRefreshFields() {
	if p == nil {
		return
	}
	if !p.DailyRefreshEnabled {
		if p.DailyRefreshLimit < 0 {
			p.DailyRefreshLimit = 0
		}
		p.DailyRefreshValidDays = 0
		p.DailyRefreshValidFrom = 0
		p.DailyRefreshValidUntil = 0
		p.DailyRefreshAmount = 0
		return
	}
	if p.DailyRefreshLimit <= 0 {
		p.DailyRefreshLimit = 1
	}
	if p.DailyRefreshValidDays < 0 {
		p.DailyRefreshValidDays = 0
	}
	if p.DailyRefreshValidFrom < 0 {
		p.DailyRefreshValidFrom = 0
	}
	if p.DailyRefreshValidUntil < 0 {
		p.DailyRefreshValidUntil = 0
	}
	p.DailyRefreshAmount = 0
}

func (p *SubscriptionPlan) NormalizedDailyRefreshLimit() int {
	if p == nil || !p.DailyRefreshEnabled {
		return 0
	}
	if p.DailyRefreshLimit <= 0 {
		return 1
	}
	return p.DailyRefreshLimit
}

func (p *SubscriptionPlan) NormalizedDailyRefreshValidDays() int {
	if p == nil || !p.DailyRefreshEnabled || p.DailyRefreshValidDays <= 0 {
		return 0
	}
	return p.DailyRefreshValidDays
}

func (o *SubscriptionOrder) NormalizedBillingCycle() string {
	if o == nil {
		return SubscriptionBillingCycleMonthly
	}
	return NormalizeSubscriptionBillingCycle(o.BillingCycle)
}

func (o *SubscriptionOrder) NormalizedDurationMultiplier() int {
	if o == nil {
		return 1
	}
	return NormalizeSubscriptionDurationMultiplier(o.DurationMultiplier)
}

func RoundSubscriptionMoney(amount float64) float64 {
	return math.Round(amount*100) / 100
}

func CalculateSubscriptionRenewalPrice(plan *SubscriptionPlan) float64 {
	if plan == nil {
		return 0
	}
	return RoundSubscriptionMoney(plan.PriceAmount * plan.NormalizedRenewalDiscount())
}

func CalculateSubscriptionQuarterlyPrice(plan *SubscriptionPlan) float64 {
	if plan == nil {
		return 0
	}
	return RoundSubscriptionMoney(plan.PriceAmount * SubscriptionQuarterlyDurationMultiplier * plan.NormalizedQuarterlyDiscount())
}

func GetActiveUserSubscriptionOfPlan(userId int, planId int) (*UserSubscription, error) {
	return getActiveUserSubscriptionOfPlanTx(DB, userId, planId, false)
}

func GetRenewableUserSubscriptionOfPlan(userId int, planId int, subscriptionId int) (*UserSubscription, error) {
	if userId <= 0 || planId <= 0 || subscriptionId <= 0 {
		return nil, errors.New("invalid userId, planId or subscriptionId")
	}
	var sub UserSubscription
	if err := DB.Where("id = ? AND user_id = ? AND plan_id = ?", subscriptionId, userId, planId).
		First(&sub).Error; err != nil {
		return nil, err
	}
	if sub.Status == "cancelled" {
		return nil, errors.New("订阅已作废，无法续费")
	}
	return &sub, nil
}

func getActiveUserSubscriptionOfPlanTx(tx *gorm.DB, userId int, planId int, forUpdate bool) (*UserSubscription, error) {
	if userId <= 0 || planId <= 0 {
		return nil, errors.New("invalid userId or planId")
	}
	if tx == nil {
		tx = DB
	}
	now := getDBTimestampTx(tx)
	query := tx.Where("user_id = ? AND plan_id = ? AND status = ? AND end_time > ?",
		userId, planId, "active", now).
		Order("end_time desc, id desc").
		Limit(1)
	if forUpdate {
		query = forUpdateTx(query)
	}
	var sub UserSubscription
	res := query.Find(&sub)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return &sub, nil
}

// SubscriptionOrdersSummary aggregates successful subscription orders in a time window.
// Money is split into reliably-attributable buckets only — Stripe and Creem store
// plan.PriceAmount as metadata (the actual charge is decided by the Stripe Price /
// Creem Product configured outside this system), so we cannot honestly attribute
// their Money to a single currency. They contribute to Count but not to either
// money bucket. Once subscription_orders gets a `currency` column, this should
// switch to row-level attribution.
type SubscriptionOrdersSummary struct {
	Count    int64                          `json:"count"`
	MoneyCNY float64                        `json:"money_cny"` // epay/alipay/wxpay/... (epay client charges in CNY directly)
	MoneyUSD float64                        `json:"money_usd"` // infini (we converted CNY→USD before charging)
	Plans    []SubscriptionPlanSalesSummary `json:"plans"`
}

type SubscriptionPlanSalesSummary struct {
	PlanId    int    `json:"plan_id"`
	PlanTitle string `json:"plan_title"`
	Count     int64  `json:"count"`
}

// SumSuccessfulSubscriptionOrdersBetween returns count + money breakdown of successful
// SubscriptionOrders in [start, end] (complete_time). Mirrors SumAllTopUpsBetween's purpose:
// give the admin a per-window "monthly card sold" stat alongside 充值额度.
func SumSuccessfulSubscriptionOrdersBetween(start, end int64) (SubscriptionOrdersSummary, error) {
	return sumSuccessfulSubscriptionOrdersBetween(nil, start, end)
}

// SumSuccessfulSubscriptionOrdersForUsersBetween scopes successful subscription order
// totals to the specified users. Empty userIDs returns a zero summary rather than all users.
func SumSuccessfulSubscriptionOrdersForUsersBetween(userIDs []int, start, end int64) (SubscriptionOrdersSummary, error) {
	if len(userIDs) == 0 {
		return SubscriptionOrdersSummary{}, nil
	}
	return sumSuccessfulSubscriptionOrdersBetween(userIDs, start, end)
}

func sumSuccessfulSubscriptionOrdersBetween(userIDs []int, start, end int64) (SubscriptionOrdersSummary, error) {
	type row struct {
		Count    int64
		MoneyCNY float64
		MoneyUSD float64
	}
	var r row
	q := DB.Model(&SubscriptionOrder{}).Where("status = ?", common.TopUpStatusSuccess)
	if len(userIDs) > 0 {
		q = q.Where("user_id IN ?", userIDs)
	}
	if start > 0 {
		q = q.Where("complete_time >= ?", start)
	}
	if end > 0 {
		q = q.Where("complete_time <= ?", end)
	}
	// Bucket attribution rules:
	//   - 'infini'        → Money is USD (we converted plan.PriceAmount/USDExchangeRate)
	//   - 'stripe'/'creem' → Money is plan.PriceAmount stored as metadata only; the actual
	//                       charge unit is decided by the external Stripe Price / Creem
	//                       Product, so we cannot honestly attribute it. Excluded.
	//   - everything else  → epay variants (alipay/wxpay/...), charged in CNY directly.
	if err := q.Select(
		"COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_method NOT IN ('infini','stripe','creem') THEN money ELSE 0 END), 0) AS money_cny, " +
			"COALESCE(SUM(CASE WHEN payment_method = 'infini' THEN money ELSE 0 END), 0) AS money_usd",
	).Scan(&r).Error; err != nil {
		return SubscriptionOrdersSummary{}, err
	}
	var plans []SubscriptionPlanSalesSummary
	planQ := DB.Table("subscription_orders").
		Select("subscription_orders.plan_id AS plan_id, COALESCE(subscription_plans.title, '') AS plan_title, COUNT(subscription_orders.id) AS count").
		Joins("LEFT JOIN subscription_plans ON subscription_plans.id = subscription_orders.plan_id").
		Where("subscription_orders.status = ?", common.TopUpStatusSuccess)
	if len(userIDs) > 0 {
		planQ = planQ.Where("subscription_orders.user_id IN ?", userIDs)
	}
	if start > 0 {
		planQ = planQ.Where("subscription_orders.complete_time >= ?", start)
	}
	if end > 0 {
		planQ = planQ.Where("subscription_orders.complete_time <= ?", end)
	}
	if err := planQ.
		Group("subscription_orders.plan_id, subscription_plans.title").
		Order("COUNT(subscription_orders.id) DESC, subscription_plans.title ASC").
		Scan(&plans).Error; err != nil {
		return SubscriptionOrdersSummary{}, err
	}
	return SubscriptionOrdersSummary{
		Count:    r.Count,
		MoneyCNY: r.MoneyCNY,
		MoneyUSD: r.MoneyUSD,
		Plans:    plans,
	}, nil
}

// UserHasActiveSubscriptionOfPlan returns whether the user currently holds an active (status=active,
// not yet expired) subscription of the given plan. Used by purchase handlers to refuse
// re-purchasing an active subscription (default policy: one active per plan per user).
func UserHasActiveSubscriptionOfPlan(userId int, planId int) (bool, error) {
	if userId <= 0 || planId <= 0 {
		return false, errors.New("invalid userId or planId")
	}
	now := GetDBTimestamp()
	var count int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND plan_id = ? AND status = ? AND end_time > ?",
			userId, planId, "active", now).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func getUserGroupByIdTx(tx *gorm.DB, userId int) (string, error) {
	if userId <= 0 {
		return "", errors.New("invalid userId")
	}
	if tx == nil {
		tx = DB
	}
	var group string
	if err := tx.Model(&User{}).Where("id = ?", userId).Select(quotedGroupColumn()).Find(&group).Error; err != nil {
		return "", err
	}
	return group, nil
}

func downgradeUserGroupForSubscriptionTx(tx *gorm.DB, sub *UserSubscription, now int64) (string, error) {
	if tx == nil || sub == nil {
		return "", errors.New("invalid downgrade args")
	}
	upgradeGroup := strings.TrimSpace(sub.UpgradeGroup)
	if upgradeGroup == "" {
		return "", nil
	}
	currentGroup, err := getUserGroupByIdTx(tx, sub.UserId)
	if err != nil {
		return "", err
	}
	if currentGroup != upgradeGroup {
		return "", nil
	}
	var activeSub UserSubscription
	activeQuery := tx.Where("user_id = ? AND status = ? AND end_time > ? AND id <> ? AND upgrade_group <> ''",
		sub.UserId, "active", now, sub.Id).
		Order("end_time desc, id desc").
		Limit(1).
		Find(&activeSub)
	if activeQuery.Error == nil && activeQuery.RowsAffected > 0 {
		return "", nil
	}
	prevGroup := strings.TrimSpace(sub.PrevUserGroup)
	if prevGroup == "" || prevGroup == currentGroup {
		return "", nil
	}
	if err := tx.Model(&User{}).Where("id = ?", sub.UserId).
		Update("group", prevGroup).Error; err != nil {
		return "", err
	}
	return prevGroup, nil
}

func CreateUserSubscriptionFromPlanTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, source string, orderTradeNo ...string) (*UserSubscription, error) {
	return CreateUserSubscriptionFromPlanWithDurationTx(tx, userId, plan, source, 1, orderTradeNo...)
}

func CreateUserSubscriptionFromPlanWithDurationTx(tx *gorm.DB, userId int, plan *SubscriptionPlan, source string, durationMultiplier int, orderTradeNo ...string) (*UserSubscription, error) {
	if tx == nil {
		return nil, errors.New("tx is nil")
	}
	if plan == nil || plan.Id == 0 {
		return nil, errors.New("invalid plan")
	}
	if userId <= 0 {
		return nil, errors.New("invalid user id")
	}
	if plan.MaxPurchasePerUser > 0 {
		count, err := countActiveUserSubscriptionsByPlanTx(tx, userId, plan.Id)
		if err != nil {
			return nil, err
		}
		if count >= int64(plan.MaxPurchasePerUser) {
			return nil, errors.New("已达到该套餐购买上限")
		}
	}
	// Global inventory check + atomic decrement. We re-read the plan row
	// inside the transaction so two concurrent buyers can't both pass the
	// `count < cap` check against a stale snapshot. The UPDATE uses a
	// conditional WHERE to be safe against races even on weaker DBs that
	// don't honour SELECT...FOR UPDATE the same way.
	//
	// NOTE: `current_sales_count` tracks lifetime gross sales, not net
	// active users. Admin-initiated invalidate / delete paths do NOT
	// decrement it, since refund handling is "manual via group owner"
	// per product spec. If you want to re-open a slot after a refund,
	// raise `max_total_purchases` in the admin form — that's the
	// documented add-stock workflow.
	if plan.MaxTotalPurchases > 0 {
		var locked SubscriptionPlan
		if err := forUpdateTx(tx).
			Where("id = ?", plan.Id).First(&locked).Error; err != nil {
			return nil, err
		}
		if locked.MaxTotalPurchases > 0 && locked.CurrentSalesCount >= locked.MaxTotalPurchases {
			return nil, errors.New("该套餐已售罄")
		}
		res := tx.Model(&SubscriptionPlan{}).
			Where("id = ? AND (max_total_purchases = 0 OR current_sales_count < max_total_purchases)", plan.Id).
			UpdateColumn("current_sales_count", gorm.Expr("current_sales_count + 1"))
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			return nil, errors.New("该套餐已售罄")
		}
	}
	nowUnix := getDBTimestampTx(tx)
	now := time.Unix(nowUnix, 0)
	endUnix, err := calcPlanEndTimeWithMultiplier(now, plan, durationMultiplier)
	if err != nil {
		return nil, err
	}
	resetBase := now
	nextReset := calcNextResetTime(resetBase, plan, endUnix)
	lastReset := int64(0)
	if nextReset > 0 {
		lastReset = now.Unix()
	}
	dailyRefreshGrantedAt := int64(0)
	if plan.DailyRefreshEnabled {
		dailyRefreshGrantedAt = now.Unix()
	}
	upgradeGroup := strings.TrimSpace(plan.UpgradeGroup)
	prevGroup := ""
	if upgradeGroup != "" {
		var u User
		if err := forUpdateTx(tx).Select("id", "group").Where("id = ?", userId).First(&u).Error; err != nil {
			return nil, err
		}
		if u.Group != upgradeGroup {
			prevGroup = u.Group
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("group", upgradeGroup).Error; err != nil {
				return nil, err
			}
		}
	}
	sub := &UserSubscription{
		UserId:                userId,
		PlanId:                plan.Id,
		AmountTotal:           plan.TotalAmount,
		AmountUsed:            0,
		StartTime:             now.Unix(),
		EndTime:               endUnix,
		Status:                "active",
		Source:                source,
		OrderTradeNo:          firstNonEmptyString(orderTradeNo...),
		LastResetTime:         lastReset,
		NextResetTime:         nextReset,
		DailyRefreshGrantedAt: dailyRefreshGrantedAt,
		UpgradeGroup:          upgradeGroup,
		PrevUserGroup:         prevGroup,
		CreatedAt:             common.GetTimestamp(),
		UpdatedAt:             common.GetTimestamp(),
	}
	if err := tx.Create(sub).Error; err != nil {
		return nil, err
	}
	recordSubscriptionCreditDeltaBestEffortWithDB(tx, userId, makeSubCreditWatermarkEntry(*sub, 0, sub.AmountTotal, now.Unix()))
	return sub, nil
}

func RenewUserSubscriptionFromOrderTx(tx *gorm.DB, order *SubscriptionOrder, plan *SubscriptionPlan) (*UserSubscription, error) {
	if tx == nil {
		return nil, errors.New("tx is nil")
	}
	if order == nil || order.RenewalSubscriptionId <= 0 {
		return nil, errors.New("invalid renewal order")
	}
	if plan == nil || plan.Id <= 0 {
		return nil, errors.New("invalid plan")
	}
	upgradeGroup := strings.TrimSpace(plan.UpgradeGroup)
	var lockedUser User
	hasLockedUser := false
	if upgradeGroup != "" && order.UserId > 0 {
		if err := forUpdateTx(tx).Select("id", "group").Where("id = ?", order.UserId).First(&lockedUser).Error; err != nil {
			return nil, err
		}
		hasLockedUser = true
	}
	var sub UserSubscription
	if err := forUpdateTx(tx).
		Where("id = ?", order.RenewalSubscriptionId).
		First(&sub).Error; err != nil {
		return nil, err
	}
	if sub.UserId != order.UserId || sub.PlanId != order.PlanId {
		return nil, errors.New("续费订单与订阅不匹配")
	}
	if sub.Status == "cancelled" {
		return nil, errors.New("订阅已作废，无法续费")
	}
	nowUnix := getDBTimestampTx(tx)
	wasExpired := sub.EndTime <= nowUnix
	baseUnix := sub.EndTime
	if order.RenewalBaseEndTime > baseUnix {
		baseUnix = order.RenewalBaseEndTime
	}
	if nowUnix > baseUnix {
		baseUnix = nowUnix
	}
	newEndUnix, err := calcPlanEndTimeWithMultiplier(time.Unix(baseUnix, 0), plan, order.NormalizedDurationMultiplier())
	if err != nil {
		return nil, err
	}
	updateMap := map[string]interface{}{
		"end_time":                newEndUnix,
		"status":                  "active",
		"expiry_reminder_sent_at": 0,
		"updated_at":              common.GetTimestamp(),
	}
	if plan.DailyRefreshEnabled {
		updateMap["daily_refresh_granted_at"] = nowUnix
	}
	if wasExpired {
		updateMap["amount_used"] = 0
		updateMap["last_reset_time"] = nowUnix
		updateMap["reset_epoch"] = sub.ResetEpoch + 1
		nextReset := calcNextResetTime(time.Unix(nowUnix, 0), plan, newEndUnix)
		updateMap["next_reset_time"] = nextReset
	} else if sub.NextResetTime == 0 {
		nextReset := calcNextResetTime(time.Unix(nowUnix, 0), plan, newEndUnix)
		if nextReset > 0 {
			updateMap["next_reset_time"] = nextReset
			if sub.LastResetTime == 0 {
				updateMap["last_reset_time"] = nowUnix
			}
		}
	}
	if upgradeGroup != "" {
		currentGroup := lockedUser.Group
		if !hasLockedUser {
			var groupErr error
			currentGroup, groupErr = getUserGroupByIdTx(tx, sub.UserId)
			if groupErr != nil {
				return nil, groupErr
			}
		}
		if currentGroup != upgradeGroup {
			if sub.PrevUserGroup == "" {
				updateMap["prev_user_group"] = currentGroup
			}
			if err := tx.Model(&User{}).Where("id = ?", sub.UserId).
				Update("group", upgradeGroup).Error; err != nil {
				return nil, err
			}
		}
		updateMap["upgrade_group"] = upgradeGroup
	}
	if err := tx.Model(&UserSubscription{}).Where("id = ?", sub.Id).Updates(updateMap).Error; err != nil {
		return nil, err
	}
	if wasExpired && sub.AmountTotal > 0 {
		recordSubscriptionCreditDeltaBestEffortWithDB(tx, sub.UserId, subCreditWatermarkEntry{
			SubID:         sub.Id,
			CreditedQuota: sub.AmountTotal,
			CardRemAfter:  sub.AmountTotal,
			BoundedActive: newEndUnix > nowUnix,
		})
	}
	if err := tx.Where("id = ?", sub.Id).First(&sub).Error; err != nil {
		return nil, err
	}
	return &sub, nil
}

// SubscriptionActivatedHook fires from CompleteSubscriptionOrder once an
// order transitions pending → success. Set to nil to disable. Registered by
// the service package at init time to dispatch the activation email — kept as
// a hook variable here so the model package doesn't depend on service.
//
// Idempotent retries (order already in success state) do NOT fire this hook;
// only the real pending→success transition does.
//
// durationMultiplier is the normalized multiplier persisted on the completed
// order (1 for a monthly card, 3 for a quarterly card). Implementations MUST
// use it when presenting the purchased validity period.
//
// Implementations MUST be cheap (offload work to gopool.Go) so the
// subscription-payment webhook ACK isn't delayed.
var SubscriptionActivatedHook func(userId int, plan *SubscriptionPlan, durationMultiplier int)

// SubscriptionRenewedHook fires once after a pending renewal order commits.
// It is intentionally separate from activation so customer messaging and
// analytics can distinguish first purchase from renewal.
var SubscriptionRenewedHook func(userId int, plan *SubscriptionPlan, durationMultiplier int, subscriptionId int, endTime int64)

// Complete a subscription order (idempotent). Creates a UserSubscription snapshot from the plan.
func CompleteSubscriptionOrder(tradeNo string, providerPayload string) error {
	_, err := CompleteSubscriptionOrderWithTransition(tradeNo, providerPayload)
	return err
}

// CompleteSubscriptionOrderWithTransition has the same idempotent completion
// semantics as CompleteSubscriptionOrder and also reports whether this call
// performed the real pending -> success transition.
func CompleteSubscriptionOrderWithTransition(tradeNo string, providerPayload string) (bool, error) {
	if tradeNo == "" {
		return false, errors.New("tradeNo is empty")
	}
	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}
	var logUserId int
	var logPlanTitle string
	var logMoney float64
	var logPaymentMethod string
	var upgradeGroup string
	var activatedPlan *SubscriptionPlan
	var activatedDurationMultiplier int
	var activatedSubId int
	var activatedEndTime int64
	var activatedTradeNo string
	var commissionEligible bool
	var renewalOrder bool
	var commissionPriceAmount float64
	var transitioned bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(refCol+" = ?", tradeNo).First(&order).Error; err != nil {
			return ErrSubscriptionOrderNotFound
		}
		if order.Status == common.TopUpStatusSuccess {
			return nil
		}
		if order.Status != common.TopUpStatusPending {
			return ErrSubscriptionOrderStatusInvalid
		}
		plan, err := getSubscriptionPlanByIdTx(tx, order.PlanId)
		if err != nil {
			return err
		}
		if !plan.Enabled {
			// still allow completion for already purchased orders
		}
		upgradeGroup = strings.TrimSpace(plan.UpgradeGroup)
		durationMultiplier := order.NormalizedDurationMultiplier()
		discount := order.AppliedDiscount
		if discount <= 0 || discount > 1 {
			discount = 1
		}
		commissionPriceAmount = RoundSubscriptionMoney(plan.PriceAmount * float64(durationMultiplier) * discount)
		var sub *UserSubscription
		if order.IsRenewal {
			sub, err = RenewUserSubscriptionFromOrderTx(tx, &order, plan)
			if err != nil {
				return err
			}
			renewalOrder = true
		} else {
			sub, err = CreateUserSubscriptionFromPlanWithDurationTx(tx, order.UserId, plan, "order", durationMultiplier, order.TradeNo)
			if err != nil {
				return err
			}
		}
		if err := upsertSubscriptionTopUpTx(tx, &order); err != nil {
			return err
		}
		order.Status = common.TopUpStatusSuccess
		order.CompleteTime = common.GetTimestamp()
		if providerPayload != "" {
			order.ProviderPayload = providerPayload
		}
		if err := tx.Save(&order).Error; err != nil {
			return err
		}
		if err := upsertCompletedSubscriptionCycleTx(tx, &order, sub); err != nil {
			return err
		}
		logUserId = order.UserId
		logPlanTitle = plan.Title
		logMoney = order.Money
		logPaymentMethod = order.PaymentMethod
		activatedPlan = plan
		activatedDurationMultiplier = durationMultiplier
		if sub != nil {
			activatedSubId = sub.Id
			activatedEndTime = sub.EndTime
		}
		activatedTradeNo = order.TradeNo
		commissionEligible = true
		transitioned = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if upgradeGroup != "" && logUserId > 0 {
		_ = UpdateUserGroupCache(logUserId, upgradeGroup)
	}
	if transitioned && logUserId > 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(logUserId)
	}
	if logUserId > 0 {
		msg := fmt.Sprintf("订阅购买成功，套餐: %s，支付金额: %.2f，支付方式: %s", logPlanTitle, logMoney, logPaymentMethod)
		if renewalOrder {
			msg = fmt.Sprintf("订阅续费成功，套餐: %s，支付金额: %.2f，支付方式: %s", logPlanTitle, logMoney, logPaymentMethod)
		}
		RecordLog(logUserId, LogTypeTopup, msg)
		// Fire the activation hook only on the real transition — already-success
		// retries return early above (activatedPlan stays nil).
		if !renewalOrder && SubscriptionActivatedHook != nil && activatedPlan != nil {
			SubscriptionActivatedHook(logUserId, activatedPlan, activatedDurationMultiplier)
		}
		if renewalOrder && SubscriptionRenewedHook != nil && activatedPlan != nil {
			SubscriptionRenewedHook(logUserId, activatedPlan, activatedDurationMultiplier, activatedSubId, activatedEndTime)
		}
		if !renewalOrder && activatedPlan != nil && activatedTradeNo != "" {
			granted, bonus, bonusErr := GrantNewPurchaseSubscriptionBonus(logUserId, activatedSubId, activatedPlan.Id, activatedTradeNo)
			if bonusErr != nil {
				common.SysError(fmt.Sprintf(
					"subscription bonus new-purchase grant failed: trade_no=%s user_id=%d plan_id=%d sub_id=%d bonus=%d err=%v",
					activatedTradeNo, logUserId, activatedPlan.Id, activatedSubId, bonus, bonusErr))
			} else if granted {
				RecordActivityRewardNotice(logUserId, "会员购买赠送已到账", fmt.Sprintf(
					"会员购买赠送：套餐 %s，额外发放 %s",
					activatedPlan.Title, logger.FormatQuota(int(bonus))))
			}
		}
		if commissionEligible && activatedPlan != nil && activatedTradeNo != "" {
			RewardInviterForSubscriptionPurchase(logUserId, activatedPlan.Id, activatedTradeNo, commissionPriceAmount)
		}
		if activatedTradeNo != "" {
			RecordAnalyticsSubscriptionSuccess(logUserId, activatedTradeNo, logPaymentMethod, logMoney, 0)
		}
	}
	return transitioned, nil
}

func upsertSubscriptionTopUpTx(tx *gorm.DB, order *SubscriptionOrder) error {
	if tx == nil || order == nil {
		return errors.New("invalid subscription order")
	}
	now := common.GetTimestamp()
	var topup TopUp
	if err := tx.Where("trade_no = ?", order.TradeNo).First(&topup).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			topup = TopUp{
				UserId:        order.UserId,
				Amount:        0,
				Money:         order.Money,
				TradeNo:       order.TradeNo,
				PaymentMethod: order.PaymentMethod,
				CreateTime:    order.CreateTime,
				CompleteTime:  now,
				Status:        common.TopUpStatusSuccess,
			}
			return tx.Create(&topup).Error
		}
		return err
	}
	topup.Money = order.Money
	if topup.PaymentMethod == "" {
		topup.PaymentMethod = order.PaymentMethod
	}
	if topup.CreateTime == 0 {
		topup.CreateTime = order.CreateTime
	}
	topup.CompleteTime = now
	topup.Status = common.TopUpStatusSuccess
	return tx.Save(&topup).Error
}

func ExpireSubscriptionOrder(tradeNo string) error {
	if tradeNo == "" {
		return errors.New("tradeNo is empty")
	}
	refCol := "`trade_no`"
	if common.UsingPostgreSQL {
		refCol = `"trade_no"`
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var order SubscriptionOrder
		if err := forUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(&order).Error; err != nil {
			return ErrSubscriptionOrderNotFound
		}
		if order.Status != common.TopUpStatusPending {
			return nil
		}
		order.Status = common.TopUpStatusExpired
		order.CompleteTime = common.GetTimestamp()
		return tx.Save(&order).Error
	})
}

// Admin bind (no payment). Creates a UserSubscription from a plan.
//
// Deprecated: use AdminBindSubscriptionWithBillingCycle when the caller can choose monthly or quarterly cards.
func AdminBindSubscription(userId int, planId int, sourceNote string) (string, error) {
	return AdminBindSubscriptionWithBillingCycle(userId, planId, SubscriptionBillingCycleMonthly, sourceNote)
}

func AdminBindSubscriptionWithBillingCycle(userId int, planId int, billingCycle string, sourceNote string) (string, error) {
	if userId <= 0 || planId <= 0 {
		return "", errors.New("invalid userId or planId")
	}
	plan, err := GetSubscriptionPlanById(planId)
	if err != nil {
		return "", err
	}
	durationMultiplier := 1
	if NormalizeSubscriptionBillingCycle(billingCycle) == SubscriptionBillingCycleQuarterly {
		durationMultiplier = SubscriptionQuarterlyDurationMultiplier
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		_, err := CreateUserSubscriptionFromPlanWithDurationTx(tx, userId, plan, "admin", durationMultiplier)
		return err
	})
	if err != nil {
		return "", err
	}
	if userId > 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(userId)
	}
	if strings.TrimSpace(plan.UpgradeGroup) != "" {
		_ = UpdateUserGroupCache(userId, plan.UpgradeGroup)
		return fmt.Sprintf("用户分组将升级到 %s", plan.UpgradeGroup), nil
	}
	return "", nil
}

// GetAllActiveUserSubscriptions returns all active subscriptions for a user.
func GetAllActiveUserSubscriptions(userId int) ([]SubscriptionSummary, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var subs []UserSubscription
	err := DB.Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", now).
		Order("end_time desc, id desc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return buildSubscriptionSummaries(subs), nil
}

// HasActiveUserSubscription returns whether the user has any active subscription.
// This is a lightweight existence check to avoid heavy pre-consume transactions.
func HasActiveUserSubscription(userId int) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid userId")
	}
	now := common.GetTimestamp()
	var count int64
	if err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", now).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetAllUserSubscriptions returns all subscriptions (active and expired) for a user.
func GetAllUserSubscriptions(userId int) ([]SubscriptionSummary, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	var subs []UserSubscription
	err := DB.Where("user_id = ?", userId).
		Order("end_time desc, id desc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return buildSubscriptionSummaries(subs), nil
}

// AdminUserSubscriptionRow is one row in the admin 月卡复盘 table —
// a UserSubscription joined with the buying user + plan title, plus
// the optional "subscription-side cumulative consumption" total. The
// TotalConsumed field is populated separately by AdminFetchUserSubscriptions
// to keep the main JOIN cheap; see comment on that function.
type AdminUserSubscriptionRow struct {
	UserSubscription
	Username      string `json:"username" gorm:"column:username"`
	UserEmail     string `json:"user_email" gorm:"column:user_email"`
	PlanTitle     string `json:"plan_title" gorm:"column:plan_title"`
	PlanResetKind string `json:"plan_reset_kind" gorm:"column:plan_reset_kind"`
	// TotalConsumed is the cumulative SUBSCRIPTION-side billing for THIS
	// UserSubscription, computed by summing the `subscription_consumed`
	// field from per-request consume logs (the same field the "使用记录"
	// page surfaces). Covers both pure-subscription billings and the
	// subscription portion of composite (sub→wallet fallback) billings.
	// Wallet-only billings contribute 0. This is the SAME number a user
	// would get by adding up the per-row subscription column in their own
	// usage log, so it matches the user's mental model exactly.
	//
	// Why logs (not subscription_pre_consume_records): logs carry the
	// FINAL settled amount via the `subscription_consumed` JSON field
	// (= pre_consumed + post_delta), which captures upstream usage drift.
	// pre_consume_records.pre_consumed is only the PRE-estimate and isn't
	// rewritten on settle, so summing it under-counts when actual usage
	// exceeds the estimate (typical for Anthropic/OpenAI streaming where
	// max_tokens is an upper bound but real usage can be 2× larger). The
	// 2026-05-19 first-attempt fix used pre_consume_records and was off
	// by up to 50% for high-drift users (verified on lesliesong:
	// pre_consumed sum = $5.00 vs log-derived ground truth = $10.04).
	// The log-based path returns ground truth exactly.
	TotalConsumed int64 `json:"total_consumed" gorm:"-"`
}

// AdminFetchUserSubscriptionsParams collects the filter knobs the admin
// page exposes. All fields are optional; zero/empty means "no filter".
type AdminFetchUserSubscriptionsParams struct {
	Status          string // "active" | "expired" | "cancelled"
	PlanId          int    // 0 = any
	UsernameKeyword string // partial match
	DaysRemainingLt int    // > 0 enables filter
	IncludeConsumed bool   // when true, also populate TotalConsumed via a second query
	SortBy          string // "end_time" (default) | "amount_used" | "start_time"
	SortDesc        bool
	Page            int
	PageSize        int
}

// AdminFetchUserSubscriptions runs the JOIN query for the 月卡复盘
// table. Strategy (matches Codex review recommendation):
//
//  1. Main query: user_subscriptions LEFT JOIN users + subscription_plans
//     with WHERE + ORDER BY + LIMIT/OFFSET. Keeps page latency at
//     "logs page level" because it's an indexed lookup + one bounded
//     fetch.
//  2. IF caller asks for TotalConsumed: one extra GROUP BY logs query
//     scoped to the user_ids on THIS page. We bucket the result in Go
//     and per-row filter by sub.start_time so users with multiple subs
//     get a deterministic per-row attribution.
//
// We deliberately do NOT compute TotalConsumed inside the main JOIN —
// that would force a per-row correlated subquery against logs, which is
// quadratic and would tank with > 1k subscriptions.
func AdminFetchUserSubscriptions(params AdminFetchUserSubscriptionsParams) ([]AdminUserSubscriptionRow, int64, error) {
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize <= 0 || params.PageSize > 200 {
		params.PageSize = 20
	}
	offset := (params.Page - 1) * params.PageSize
	now := GetDBTimestamp()

	// Reserved-word safe quoting helper. Postgres uses "x", MySQL/SQLite
	// use `x`. We piggyback on the existing commonGroupCol / commonKeyCol
	// pattern in model/main.go and emit raw fragments where needed.
	usersTable := "users"
	plansTable := "subscription_plans"

	tx := DB.Table("user_subscriptions AS us").
		Select("us.*, u.username AS username, u.email AS user_email, p.title AS plan_title, p.quota_reset_period AS plan_reset_kind").
		Joins("LEFT JOIN " + usersTable + " AS u ON u.id = us.user_id").
		Joins("LEFT JOIN " + plansTable + " AS p ON p.id = us.plan_id")

	switch params.Status {
	case "active":
		tx = tx.Where("us.status = ? AND us.end_time > ?", "active", now)
	case "expired":
		tx = tx.Where("us.status = ? OR (us.status = ? AND us.end_time <= ?)", "expired", "active", now)
	case "cancelled":
		tx = tx.Where("us.status = ?", "cancelled")
	}
	if params.PlanId > 0 {
		tx = tx.Where("us.plan_id = ?", params.PlanId)
	}
	if strings.TrimSpace(params.UsernameKeyword) != "" {
		kw := "%" + strings.TrimSpace(params.UsernameKeyword) + "%"
		tx = tx.Where("u.username LIKE ? OR u.email LIKE ?", kw, kw)
	}
	if params.DaysRemainingLt > 0 {
		threshold := now + int64(params.DaysRemainingLt)*86400
		tx = tx.Where("us.end_time > ? AND us.end_time <= ?", now, threshold)
	}

	// Total count for pagination — re-build the WHERE-only chain so we
	// don't pull every row.
	var total int64
	if err := tx.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	sortCol := "us.end_time"
	switch params.SortBy {
	case "amount_used":
		sortCol = "us.amount_used"
	case "start_time":
		sortCol = "us.start_time"
	}
	order := sortCol + " ASC"
	if params.SortDesc {
		order = sortCol + " DESC"
	}

	var rows []AdminUserSubscriptionRow
	if err := tx.Order(order).Limit(params.PageSize).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}

	if !params.IncludeConsumed || len(rows) == 0 {
		return rows, total, nil
	}

	// Lazy consumed calc — log-based ground truth.
	//
	// Each consume log carries a JSON `other` field with the request's
	// billing breakdown. For sub-billed requests it includes:
	//   "subscription_id": <id>
	//   "subscription_consumed": <final amount deducted from this sub>
	// (= pre_consumed + post_delta, settled). Wallet-only billings
	// omit these fields entirely; composite billings include them with
	// the subscription portion separated from the wallet portion.
	//
	// We narrow the log scan via a LIKE filter on the marker substring,
	// then parse each matching row's JSON in Go to bucket by sub_id.
	// LIKE is portable across SQLite/MySQL/PostgreSQL (project rule);
	// JSON functions are NOT portable so the parse stays in Go.
	//
	// History of this query:
	//   v1 (bug): sum logs.quota for all consume logs — included wallet
	//             consumption, over-counted by up to 25×.
	//   v2:       sum subscription_pre_consume_records.pre_consumed where
	//             status=consumed — correct billing side but pre-estimate
	//             only, under-counted post-deltas by up to 50%.
	//   v3 (now): sum logs.other.subscription_consumed — final settled
	//             per-request amounts; ground truth, matches "使用记录"
	//             page exactly.
	subIds := make(map[int]struct{}, len(rows))
	earliestStart := int64(0)
	for _, r := range rows {
		subIds[r.Id] = struct{}{}
		if earliestStart == 0 || r.StartTime < earliestStart {
			earliestStart = r.StartTime
		}
	}
	userIds := make([]int, 0, len(rows))
	seenUser := make(map[int]struct{}, len(rows))
	for _, r := range rows {
		if _, ok := seenUser[r.UserId]; !ok {
			seenUser[r.UserId] = struct{}{}
			userIds = append(userIds, r.UserId)
		}
	}
	type logRow struct {
		Other string `gorm:"column:other"`
	}
	var logRows []logRow
	if err := LOG_DB.Table("logs").
		Select("other").
		Where(
			"user_id IN ? AND type = ? AND created_at >= ? AND (other LIKE ? OR other LIKE ?)",
			userIds, LogTypeConsume, earliestStart,
			"%\"billing_source\":\"subscription\"%",
			"%\"billing_source\":\"composite\"%",
		).
		Find(&logRows).Error; err != nil {
		// Don't fail the whole request — consumed is an enrichment, not
		// the primary signal. Frontend renders "-" when 0. But log so
		// silent zeros don't mislead admins indefinitely (per Codex 2026-05-19).
		common.SysError(fmt.Sprintf(
			"AdminFetchUserSubscriptions: subscription_consumed log scan failed, "+
				"page rows will show 0 consumed: %v", err,
		))
		return rows, total, nil
	}
	consumedBySubId := make(map[int]int64, len(rows))
	for _, lr := range logRows {
		var meta struct {
			SubscriptionId       int   `json:"subscription_id"`
			SubscriptionConsumed int64 `json:"subscription_consumed"`
		}
		if err := common.UnmarshalJsonStr(lr.Other, &meta); err != nil {
			continue
		}
		if meta.SubscriptionId == 0 || meta.SubscriptionConsumed == 0 {
			continue
		}
		if _, ok := subIds[meta.SubscriptionId]; !ok {
			continue
		}
		consumedBySubId[meta.SubscriptionId] += meta.SubscriptionConsumed
	}
	for i := range rows {
		rows[i].TotalConsumed = consumedBySubId[rows[i].Id]
	}
	return rows, total, nil
}

func buildSubscriptionSummaries(subs []UserSubscription) []SubscriptionSummary {
	if len(subs) == 0 {
		return []SubscriptionSummary{}
	}
	now := GetDBTimestamp()
	result := make([]SubscriptionSummary, 0, len(subs))
	for _, sub := range subs {
		subCopy := sub
		summary := SubscriptionSummary{
			Subscription: &subCopy,
		}
		if plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId); err == nil && plan != nil {
			if dailyRefresh, err := buildSubscriptionDailyRefreshStatusTx(DB, &subCopy, plan, now); err == nil && dailyRefresh != nil && dailyRefresh.Enabled {
				summary.DailyRefresh = dailyRefresh
			}
		}
		result = append(result, summary)
	}
	return result
}

type AdminSubscriptionActionOptions struct {
	ForceClawback bool
}

type AdminSubscriptionActionResult struct {
	Message                   string                                `json:"message,omitempty"`
	NeedsClawbackConfirmation bool                                  `json:"needs_clawback_confirmation,omitempty"`
	Clawback                  *SubscriptionAffiliateClawbackSummary `json:"clawback,omitempty"`
}

type SubscriptionAffiliateClawbackSummary struct {
	InviterId             int    `json:"inviter_id"`
	InvitedUserId         int    `json:"invited_user_id"`
	PlanId                int    `json:"plan_id"`
	TradeNo               string `json:"trade_no"`
	Reward                int64  `json:"reward"`
	AffQuotaDeduct        int64  `json:"aff_quota_deduct"`
	BalanceQuotaDeduct    int64  `json:"balance_quota_deduct"`
	ManualQuota           int64  `json:"manual_quota"`
	Applied               bool   `json:"applied"`
	NeedsConfirmation     bool   `json:"needs_confirmation"`
	RewardDisplay         string `json:"reward_display"`
	AffQuotaDeductDisplay string `json:"aff_quota_deduct_display"`
	BalanceDeductDisplay  string `json:"balance_quota_deduct_display"`
	ManualQuotaDisplay    string `json:"manual_quota_display"`
}

func firstAdminSubscriptionActionOptions(opts ...AdminSubscriptionActionOptions) AdminSubscriptionActionOptions {
	if len(opts) == 0 {
		return AdminSubscriptionActionOptions{}
	}
	return opts[0]
}

func (s *SubscriptionAffiliateClawbackSummary) fillDisplays() {
	if s == nil {
		return
	}
	s.RewardDisplay = logger.FormatQuota(int(s.Reward))
	s.AffQuotaDeductDisplay = logger.FormatQuota(int(s.AffQuotaDeduct))
	s.BalanceDeductDisplay = logger.FormatQuota(int(s.BalanceQuotaDeduct))
	s.ManualQuotaDisplay = logger.FormatQuota(int(s.ManualQuota))
}

func buildAdminSubscriptionResultMessage(downgradeGroup string, clawback *SubscriptionAffiliateClawbackSummary) string {
	parts := make([]string, 0, 3)
	if downgradeGroup != "" {
		parts = append(parts, fmt.Sprintf("用户分组将回退到 %s", downgradeGroup))
	}
	if clawback != nil && clawback.Applied && clawback.Reward > 0 {
		msg := fmt.Sprintf(
			"已回滚邀请返佣 %s（邀请余额扣回 %s，账户余额扣回 %s",
			clawback.RewardDisplay,
			clawback.AffQuotaDeductDisplay,
			clawback.BalanceDeductDisplay,
		)
		if clawback.ManualQuota > 0 {
			msg += fmt.Sprintf("，待人工追扣 %s", clawback.ManualQuotaDisplay)
		}
		msg += "）"
		parts = append(parts, msg)
	}
	return strings.Join(parts, "，")
}

func parseSubscriptionAffiliateRewardRate(content string) (float64, error) {
	matches := subscriptionAffiliateRewardRatePattern.FindStringSubmatch(content)
	if len(matches) < 2 {
		return 0, errors.New("无法解析原订阅返佣比例")
	}
	percent, err := strconv.ParseFloat(matches[1], 64)
	if err != nil || percent <= 0 {
		return 0, errors.New("原订阅返佣比例无效")
	}
	return percent / 100, nil
}

func findSubscriptionOrderForUserSubscriptionTx(tx *gorm.DB, sub *UserSubscription) (*SubscriptionOrder, error) {
	if tx == nil || sub == nil || sub.Source != "order" {
		return nil, nil
	}
	if tradeNo := strings.TrimSpace(sub.OrderTradeNo); tradeNo != "" {
		var order SubscriptionOrder
		if err := forUpdateTx(tx).
			Where("trade_no = ? AND user_id = ? AND plan_id = ? AND status = ?", tradeNo, sub.UserId, sub.PlanId, common.TopUpStatusSuccess).
			First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("订阅关联订单不存在或未成功：%s", tradeNo)
			}
			return nil, err
		}
		return &order, nil
	}
	refTime := sub.StartTime
	if refTime <= 0 {
		refTime = sub.CreatedAt
	}
	if refTime <= 0 {
		common.SysLog(fmt.Sprintf("subscription affiliate rollback skipped: missing subscription time sub_id=%d user_id=%d plan_id=%d", sub.Id, sub.UserId, sub.PlanId))
		return nil, nil
	}
	minTime := refTime - subscriptionOrderMatchWindowSeconds
	if minTime < 0 {
		minTime = 0
	}
	maxTime := refTime + subscriptionOrderMatchWindowSeconds
	var orders []SubscriptionOrder
	if err := forUpdateTx(tx).
		Where("user_id = ? AND plan_id = ? AND status = ?", sub.UserId, sub.PlanId, common.TopUpStatusSuccess).
		Where("complete_time BETWEEN ? AND ?", minTime, maxTime).
		Find(&orders).Error; err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		common.SysLog(fmt.Sprintf("subscription affiliate rollback skipped: no matching order sub_id=%d user_id=%d plan_id=%d start_time=%d", sub.Id, sub.UserId, sub.PlanId, sub.StartTime))
		return nil, nil
	}
	best := orders[0]
	bestDistance := absInt64(best.CompleteTime - refTime)
	for _, order := range orders[1:] {
		distance := absInt64(order.CompleteTime - refTime)
		if distance < bestDistance || (distance == bestDistance && order.Id > best.Id) {
			best = order
			bestDistance = distance
		}
	}
	return &best, nil
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func minInt64(a int64, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func rollbackSubscriptionAffiliateCommissionForSubTx(tx *gorm.DB, sub *UserSubscription, opts AdminSubscriptionActionOptions) (*SubscriptionAffiliateClawbackSummary, error) {
	order, err := findSubscriptionOrderForUserSubscriptionTx(tx, sub)
	if err != nil || order == nil {
		return nil, err
	}
	return rollbackSubscriptionAffiliateCommissionForOrderTx(tx, order, opts)
}

func rollbackSubscriptionAffiliateCommissionForOrderTx(tx *gorm.DB, order *SubscriptionOrder, opts AdminSubscriptionActionOptions) (*SubscriptionAffiliateClawbackSummary, error) {
	if tx == nil || order == nil || strings.TrimSpace(order.TradeNo) == "" {
		return nil, nil
	}
	tradeNo := strings.TrimSpace(order.TradeNo)
	var rewardLog Log
	if err := tx.Where("type = ? AND content LIKE ? AND content LIKE ?", LogTypeSystem, "%购买订阅获得返佣%", "%"+tradeNo+"%").
		Order("id desc").First(&rewardLog).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if rewardLog.UserId <= 0 {
		return nil, errors.New("原订阅返佣日志缺少邀请人")
	}
	var rollbackCount int64
	if err := tx.Model(&Log{}).
		Where("user_id = ? AND type = ? AND content LIKE ? AND content LIKE ?", rewardLog.UserId, LogTypeSystem, "%订阅返佣回滚%", "%"+tradeNo+"%").
		Count(&rollbackCount).Error; err != nil {
		return nil, err
	}
	if rollbackCount > 0 {
		return nil, nil
	}
	rate, err := parseSubscriptionAffiliateRewardRate(rewardLog.Content)
	if err != nil {
		return nil, err
	}
	plan, err := getSubscriptionPlanByIdTx(tx, order.PlanId)
	if err != nil {
		return nil, err
	}
	baseQuota, ok := subscriptionAffiliateCommissionBaseQuota(plan.PriceAmount)
	if !ok {
		return nil, errors.New("无法计算订阅返佣回滚基数")
	}
	reward := int64(float64(baseQuota) * rate)
	if reward <= 0 {
		return nil, errors.New("订阅返佣回滚金额无效")
	}
	if reward > MaxSingleQuotaIncrease {
		return nil, errors.New("订阅返佣回滚金额超过单次上限")
	}
	var inviter User
	if err := forUpdateTx(tx).
		Where("id = ?", rewardLog.UserId).First(&inviter).Error; err != nil {
		return nil, err
	}
	if int64(inviter.AffHistoryQuota) < reward {
		return nil, fmt.Errorf("邀请返佣历史余额不足，无法回滚订单 %s 的返佣 %s", tradeNo, logger.FormatQuota(int(reward)))
	}
	affQuotaDeduct := minInt64(int64(inviter.AffQuota), reward)
	remaining := reward - affQuotaDeduct
	balanceQuotaDeduct := minInt64(int64(inviter.Quota), remaining)
	manualQuota := remaining - balanceQuotaDeduct
	summary := &SubscriptionAffiliateClawbackSummary{
		InviterId:          rewardLog.UserId,
		InvitedUserId:      order.UserId,
		PlanId:             order.PlanId,
		TradeNo:            tradeNo,
		Reward:             reward,
		AffQuotaDeduct:     affQuotaDeduct,
		BalanceQuotaDeduct: balanceQuotaDeduct,
		ManualQuota:        manualQuota,
	}
	summary.fillDisplays()
	if (balanceQuotaDeduct > 0 || manualQuota > 0) && !opts.ForceClawback {
		summary.NeedsConfirmation = true
		return summary, errSubscriptionAffiliateClawbackConfirmationRequired
	}
	res := tx.Model(&User{}).
		Where("id = ? AND aff_quota >= ? AND quota >= ? AND aff_history >= ?", rewardLog.UserId, affQuotaDeduct, balanceQuotaDeduct, reward).
		Updates(map[string]interface{}{
			"aff_quota":   gorm.Expr("aff_quota - ?", affQuotaDeduct),
			"quota":       gorm.Expr("quota - ?", balanceQuotaDeduct),
			"aff_history": gorm.Expr("aff_history - ?", reward),
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, fmt.Errorf("邀请返佣余额不足，无法自动回滚订单 %s 的返佣 %s", tradeNo, logger.FormatQuota(int(reward)))
	}
	manualMessage := ""
	if manualQuota > 0 {
		manualMessage = fmt.Sprintf("，待人工追扣 %s", summary.ManualQuotaDisplay)
	}
	rollbackLog := &Log{
		UserId:    rewardLog.UserId,
		Username:  inviter.Username,
		CreatedAt: common.GetTimestamp(),
		Type:      LogTypeSystem,
		Content: fmt.Sprintf(
			"订阅返佣回滚：邀请用户 %d 订单 %s 已退款/作废，扣回返佣 %s（邀请余额扣回 %s，账户余额扣回 %s%s，套餐 %d，比例 %.2f%%）",
			order.UserId, tradeNo, logger.LogQuota(int(reward)), logger.LogQuota(int(affQuotaDeduct)),
			logger.LogQuota(int(balanceQuotaDeduct)), manualMessage, order.PlanId, rate*100),
	}
	if err := tx.Create(rollbackLog).Error; err != nil {
		return nil, err
	}
	if manualQuota > 0 {
		manualLog := &Log{
			UserId:    rewardLog.UserId,
			Username:  inviter.Username,
			CreatedAt: common.GetTimestamp(),
			Type:      LogTypeSystem,
			Content: fmt.Sprintf(
				"订阅返佣待人工追扣：邀请用户 %d 订单 %s 仍需追扣 %s（套餐 %d）",
				order.UserId, tradeNo, logger.LogQuota(int(manualQuota)), order.PlanId),
		}
		if err := tx.Create(manualLog).Error; err != nil {
			return nil, err
		}
	}
	summary.Applied = true
	return summary, nil
}

// AdminInvalidateUserSubscription marks a user subscription as cancelled and ends it immediately.
func AdminInvalidateUserSubscription(userSubscriptionId int, opts ...AdminSubscriptionActionOptions) (*AdminSubscriptionActionResult, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	actionOpts := firstAdminSubscriptionActionOptions(opts...)
	now := common.GetTimestamp()
	cacheGroup := ""
	downgradeGroup := ""
	var userId int
	var clawback *SubscriptionAffiliateClawbackSummary
	err := DB.Transaction(func(tx *gorm.DB) error {
		var probe UserSubscription
		if err := tx.Select("id", "user_id", "upgrade_group").Where("id = ?", userSubscriptionId).First(&probe).Error; err != nil {
			return err
		}
		if strings.TrimSpace(probe.UpgradeGroup) != "" && probe.UserId > 0 {
			var lockedUser User
			if err := forUpdateTx(tx).Select("id", "group").Where("id = ?", probe.UserId).First(&lockedUser).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		var sub UserSubscription
		if err := forUpdateTx(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		userId = sub.UserId
		if summary, err := rollbackSubscriptionAffiliateCommissionForSubTx(tx, &sub, actionOpts); err != nil {
			if errors.Is(err, errSubscriptionAffiliateClawbackConfirmationRequired) {
				clawback = summary
			}
			return err
		} else if summary != nil {
			clawback = summary
		}
		if err := tx.Model(&sub).Updates(map[string]interface{}{
			"status":     "cancelled",
			"end_time":   now,
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		target, err := downgradeUserGroupForSubscriptionTx(tx, &sub, now)
		if err != nil {
			return err
		}
		if target != "" {
			cacheGroup = target
			downgradeGroup = target
		}
		return nil
	})
	if errors.Is(err, errSubscriptionAffiliateClawbackConfirmationRequired) {
		return &AdminSubscriptionActionResult{
			NeedsClawbackConfirmation: true,
			Clawback:                  clawback,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		_ = UpdateUserGroupCache(userId, cacheGroup)
	}
	result := &AdminSubscriptionActionResult{Clawback: clawback}
	result.Message = buildAdminSubscriptionResultMessage(downgradeGroup, clawback)
	return result, nil
}

// AdminDeleteUserSubscription hard-deletes a user subscription.
func AdminDeleteUserSubscription(userSubscriptionId int, opts ...AdminSubscriptionActionOptions) (*AdminSubscriptionActionResult, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	actionOpts := firstAdminSubscriptionActionOptions(opts...)
	now := common.GetTimestamp()
	cacheGroup := ""
	downgradeGroup := ""
	var userId int
	var clawback *SubscriptionAffiliateClawbackSummary
	err := DB.Transaction(func(tx *gorm.DB) error {
		var probe UserSubscription
		if err := tx.Select("id", "user_id", "upgrade_group").Where("id = ?", userSubscriptionId).First(&probe).Error; err != nil {
			return err
		}
		if strings.TrimSpace(probe.UpgradeGroup) != "" && probe.UserId > 0 {
			var lockedUser User
			if err := forUpdateTx(tx).Select("id", "group").Where("id = ?", probe.UserId).First(&lockedUser).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		var sub UserSubscription
		if err := forUpdateTx(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		userId = sub.UserId
		if summary, err := rollbackSubscriptionAffiliateCommissionForSubTx(tx, &sub, actionOpts); err != nil {
			if errors.Is(err, errSubscriptionAffiliateClawbackConfirmationRequired) {
				clawback = summary
			}
			return err
		} else if summary != nil {
			clawback = summary
		}
		target, err := downgradeUserGroupForSubscriptionTx(tx, &sub, now)
		if err != nil {
			return err
		}
		if target != "" {
			cacheGroup = target
			downgradeGroup = target
		}
		if err := tx.Where("id = ?", userSubscriptionId).Delete(&UserSubscription{}).Error; err != nil {
			return err
		}
		return nil
	})
	if errors.Is(err, errSubscriptionAffiliateClawbackConfirmationRequired) {
		return &AdminSubscriptionActionResult{
			NeedsClawbackConfirmation: true,
			Clawback:                  clawback,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if cacheGroup != "" && userId > 0 {
		_ = UpdateUserGroupCache(userId, cacheGroup)
	}
	result := &AdminSubscriptionActionResult{Clawback: clawback}
	result.Message = buildAdminSubscriptionResultMessage(downgradeGroup, clawback)
	return result, nil
}

type SubscriptionPreConsumeResult struct {
	UserSubscriptionId int
	PreConsumed        int64
	AmountTotal        int64
	AmountUsedBefore   int64
	AmountUsedAfter    int64
	// PeriodEpoch is the subscription's ResetEpoch at the time the pre-consume record was created.
	PeriodEpoch int64
}

// ExpireDueSubscriptions marks expired subscriptions and handles group downgrade.
func ExpireDueSubscriptions(limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := DB.Where("status = ? AND end_time > 0 AND end_time <= ?", "active", now).
		Order("end_time asc, id asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return 0, err
	}
	if len(subs) == 0 {
		return 0, nil
	}
	expiredCount := 0
	userIds := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		if sub.UserId > 0 {
			userIds[sub.UserId] = struct{}{}
		}
	}
	for userId := range userIds {
		cacheGroup := ""
		err := DB.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&UserSubscription{}).
				Where("user_id = ? AND status = ? AND end_time > 0 AND end_time <= ?", userId, "active", now).
				Updates(map[string]interface{}{
					"status":     "expired",
					"updated_at": common.GetTimestamp(),
				})
			if res.Error != nil {
				return res.Error
			}
			expiredCount += int(res.RowsAffected)

			// If there's an active upgraded subscription, keep current group.
			var activeSub UserSubscription
			activeQuery := tx.Where("user_id = ? AND status = ? AND end_time > ? AND upgrade_group <> ''",
				userId, "active", now).
				Order("end_time desc, id desc").
				Limit(1).
				Find(&activeSub)
			if activeQuery.Error == nil && activeQuery.RowsAffected > 0 {
				return nil
			}

			// No active upgraded subscription, downgrade to previous group if needed.
			var lastExpired UserSubscription
			expiredQuery := tx.Where("user_id = ? AND status = ? AND upgrade_group <> ''",
				userId, "expired").
				Order("end_time desc, id desc").
				Limit(1).
				Find(&lastExpired)
			if expiredQuery.Error != nil || expiredQuery.RowsAffected == 0 {
				return nil
			}
			upgradeGroup := strings.TrimSpace(lastExpired.UpgradeGroup)
			prevGroup := strings.TrimSpace(lastExpired.PrevUserGroup)
			if upgradeGroup == "" || prevGroup == "" {
				return nil
			}
			currentGroup, err := getUserGroupByIdTx(tx, userId)
			if err != nil {
				return err
			}
			if currentGroup != upgradeGroup || currentGroup == prevGroup {
				return nil
			}
			if err := tx.Model(&User{}).Where("id = ?", userId).
				Update("group", prevGroup).Error; err != nil {
				return err
			}
			cacheGroup = prevGroup
			return nil
		})
		if err != nil {
			return expiredCount, err
		}
		if cacheGroup != "" {
			_ = UpdateUserGroupCache(userId, cacheGroup)
		}
	}
	return expiredCount, nil
}

// SubscriptionPreConsumeRecord stores idempotent pre-consume operations per request.
type SubscriptionPreConsumeRecord struct {
	Id                 int    `json:"id"`
	RequestId          string `json:"request_id" gorm:"type:varchar(64);uniqueIndex"`
	UserId             int    `json:"user_id" gorm:"index"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"index"`
	PreConsumed        int64  `json:"pre_consumed" gorm:"type:bigint;not null;default:0"`
	SettledAmount      int64  `json:"settled_amount" gorm:"type:bigint;not null;default:0"`
	// PeriodEpoch is the UserSubscription.ResetEpoch captured when this record was created.
	// On settle/refund, if the subscription's current ResetEpoch differs, the pre-consume is
	// considered "absorbed by the period reset" and the amount_used delta is NOT applied.
	// Legacy records (created before this column existed) default to 0 and are treated
	// conservatively as "same period" against a never-reset subscription (ResetEpoch=0).
	PeriodEpoch int64  `json:"period_epoch" gorm:"type:bigint;not null;default:0"`
	Status      string `json:"status" gorm:"type:varchar(32);index"` // consumed/settled/refunded
	CreatedAt   int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt   int64  `json:"updated_at" gorm:"bigint;index"`
}

func (r *SubscriptionPreConsumeRecord) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	r.CreatedAt = now
	r.UpdatedAt = now
	return nil
}

func (r *SubscriptionPreConsumeRecord) BeforeUpdate(tx *gorm.DB) error {
	r.UpdatedAt = common.GetTimestamp()
	return nil
}

const subscriptionQuotaRefreshClaimStatusGranted = "granted"

type SubscriptionQuotaRefreshClaim struct {
	Id                 int    `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId             int    `json:"user_id" gorm:"not null;index"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"not null;index"`
	PlanId             int    `json:"plan_id" gorm:"not null;default:0;index"`
	RefreshDate        string `json:"refresh_date" gorm:"type:varchar(16);not null;index"`
	RefreshIndex       int    `json:"refresh_index" gorm:"type:int;not null;default:1"`
	ClaimKey           string `json:"claim_key" gorm:"type:varchar(96);not null;uniqueIndex"`
	GrantedQuota       int64  `json:"granted_quota" gorm:"type:bigint;not null;default:0"`
	AmountUsedBefore   int64  `json:"amount_used_before" gorm:"type:bigint;not null;default:0"`
	AmountUsedAfter    int64  `json:"amount_used_after" gorm:"type:bigint;not null;default:0"`
	Source             string `json:"source" gorm:"type:varchar(32);not null;default:'user'"`
	Status             string `json:"status" gorm:"type:varchar(32);not null;default:'granted';index"`
	CreatedAt          int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint"`
}

func (SubscriptionQuotaRefreshClaim) TableName() string {
	return "subscription_quota_refresh_claims"
}

func (r *SubscriptionQuotaRefreshClaim) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	r.CreatedAt = now
	r.UpdatedAt = now
	if r.Status == "" {
		r.Status = subscriptionQuotaRefreshClaimStatusGranted
	}
	if r.Source == "" {
		r.Source = "user"
	}
	return nil
}

func (r *SubscriptionQuotaRefreshClaim) BeforeUpdate(tx *gorm.DB) error {
	r.UpdatedAt = common.GetTimestamp()
	return nil
}

type SubscriptionQuotaRefreshResult struct {
	Subscription *UserSubscription               `json:"subscription"`
	DailyRefresh *SubscriptionDailyRefreshStatus `json:"daily_refresh"`
	GrantedQuota int64                           `json:"granted_quota"`
}

func subscriptionRefreshLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return loc
}

func subscriptionRefreshDateKey(unix int64) string {
	return time.Unix(unix, 0).In(subscriptionRefreshLocation()).Format("2006-01-02")
}

func subscriptionRefreshWindow(sub *UserSubscription, plan *SubscriptionPlan) (int64, int64, int) {
	if sub == nil {
		return 0, 0, 0
	}
	start := subscriptionRefreshClaimAnchor(sub)
	grantStart := start
	if plan != nil && plan.DailyRefreshValidFrom > start {
		start = plan.DailyRefreshValidFrom
	}
	end := int64(0)
	validDays := 0
	if plan != nil {
		validDays = plan.NormalizedDailyRefreshValidDays()
	}
	if validDays > 0 && grantStart > 0 {
		end = grantStart + int64(validDays)*86400
	}
	if plan != nil && plan.DailyRefreshValidUntil > 0 {
		end = minPositiveUnix(end, plan.DailyRefreshValidUntil)
	}
	if end <= 0 {
		end = sub.EndTime
	}
	if end > 0 && start > 0 && end < start {
		end = start
	}
	return start, end, validDays
}

func subscriptionRefreshClaimAnchor(sub *UserSubscription) int64 {
	if sub == nil {
		return 0
	}
	if sub.DailyRefreshGrantedAt > 0 {
		return sub.DailyRefreshGrantedAt
	}
	if sub.StartTime > 0 {
		return sub.StartTime
	}
	return sub.CreatedAt
}

func minPositiveUnix(a int64, b int64) int64 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if b < a {
		return b
	}
	return a
}

func subscriptionDailyRefreshQuota(plan *SubscriptionPlan, sub *UserSubscription) int64 {
	if plan == nil || sub == nil || !plan.DailyRefreshEnabled || sub.AmountTotal <= 0 {
		return 0
	}
	return sub.AmountTotal
}

func isSubscriptionRefreshClaimConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") ||
		strings.Contains(msg, "duplicate") ||
		strings.Contains(msg, "constraint")
}

func buildSubscriptionDailyRefreshStatusTx(tx *gorm.DB, sub *UserSubscription, plan *SubscriptionPlan, now int64) (*SubscriptionDailyRefreshStatus, error) {
	if tx == nil {
		tx = DB
	}
	status := &SubscriptionDailyRefreshStatus{
		Enabled:     false,
		RefreshDate: subscriptionRefreshDateKey(now),
	}
	if sub == nil || plan == nil {
		return status, nil
	}
	limit := plan.NormalizedDailyRefreshLimit()
	quota := subscriptionDailyRefreshQuota(plan, sub)
	windowStart, validUntil, validDays := subscriptionRefreshWindow(sub, plan)
	if windowStart > 0 {
		status.RefreshDate = subscriptionRefreshDateKey(windowStart)
	}
	status.ValidDays = validDays
	status.WindowStart = windowStart
	status.ValidUntil = validUntil
	if sub.Status != "active" || sub.EndTime <= now || limit <= 0 || quota <= 0 {
		return status, nil
	}
	status.Enabled = true
	status.Limit = limit
	status.RefreshQuota = quota

	var claims []SubscriptionQuotaRefreshClaim
	q := tx.Where(
		"user_subscription_id = ? AND status = ?",
		sub.Id, subscriptionQuotaRefreshClaimStatusGranted,
	)
	claimAnchor := subscriptionRefreshClaimAnchor(sub)
	if sub.DailyRefreshGrantedAt > 0 && claimAnchor > 0 {
		q = q.Where("claim_key LIKE ?", fmt.Sprintf("period:%d:%d:%%", sub.Id, claimAnchor))
	} else {
		if claimAnchor > 0 {
			q = q.Where("created_at >= ?", claimAnchor)
		}
		if validUntil > 0 {
			q = q.Where("created_at < ?", validUntil)
		}
	}
	if err := q.Order("created_at desc, id desc").Find(&claims).Error; err != nil {
		return nil, err
	}
	status.UsedCount = int64(len(claims))
	remaining := limit - len(claims)
	if windowStart > 0 && now < windowStart {
		remaining = 0
	}
	if validUntil > 0 && now >= validUntil {
		remaining = 0
	}
	if remaining < 0 {
		remaining = 0
	}
	status.Remaining = remaining
	if len(claims) > 0 {
		status.LastClaimAt = claims[0].CreatedAt
	}
	return status, nil
}

func ClaimSubscriptionDailyRefresh(userId int, userSubscriptionId int) (*SubscriptionQuotaRefreshResult, error) {
	if userId <= 0 || userSubscriptionId <= 0 {
		return nil, errors.New("参数错误")
	}
	var result SubscriptionQuotaRefreshResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		now := getDBTimestampTx(tx)
		var sub UserSubscription
		if err := forUpdateTx(tx).
			Where("id = ? AND user_id = ?", userSubscriptionId, userId).
			First(&sub).Error; err != nil {
			return err
		}
		if sub.Status != "active" || sub.EndTime <= now {
			return errors.New("当前订阅未生效，无法刷新额度")
		}
		plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
		if err != nil {
			return err
		}
		if err := maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, now); err != nil {
			return err
		}
		limit := plan.NormalizedDailyRefreshLimit()
		quota := subscriptionDailyRefreshQuota(plan, &sub)
		if limit <= 0 || quota <= 0 {
			return errors.New("当前套餐未开启刷新权益")
		}
		if sub.AmountUsed <= 0 {
			return errors.New("当前无需刷新，本周期额度尚未消耗")
		}
		status, err := buildSubscriptionDailyRefreshStatusTx(tx, &sub, plan, now)
		if err != nil {
			return err
		}
		if status.ValidUntil > 0 && now >= status.ValidUntil {
			return errors.New("刷新次数已过期")
		}
		if status.WindowStart > 0 && now < status.WindowStart {
			return errors.New("刷新次数尚未开始")
		}
		if status.Remaining <= 0 {
			return errors.New("本期刷新次数已用完")
		}
		claimAnchor := subscriptionRefreshClaimAnchor(&sub)
		refund := sub.AmountUsed
		before := sub.AmountUsed
		after := int64(0)
		claim := &SubscriptionQuotaRefreshClaim{
			UserId:             userId,
			UserSubscriptionId: sub.Id,
			PlanId:             sub.PlanId,
			RefreshDate:        status.RefreshDate,
			RefreshIndex:       int(status.UsedCount) + 1,
			ClaimKey:           fmt.Sprintf("period:%d:%d:%d", sub.Id, claimAnchor, int(status.UsedCount)+1),
			GrantedQuota:       refund,
			AmountUsedBefore:   before,
			AmountUsedAfter:    after,
			Source:             "user",
			Status:             subscriptionQuotaRefreshClaimStatusGranted,
		}
		if err := tx.Create(claim).Error; err != nil {
			if isSubscriptionRefreshClaimConflict(err) {
				return errors.New("刷新请求处理中，请刷新后重试")
			}
			return err
		}
		sub.AmountUsed = after
		if err := tx.Save(&sub).Error; err != nil {
			return err
		}
		recordSubscriptionCreditDeltaBestEffortWithDB(tx, userId, makeSubCreditWatermarkEntry(sub, after, refund, now))
		nextStatus, err := buildSubscriptionDailyRefreshStatusTx(tx, &sub, plan, now)
		if err != nil {
			return err
		}
		subCopy := sub
		result.Subscription = &subCopy
		result.DailyRefresh = nextStatus
		result.GrantedQuota = refund
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result.Subscription != nil && result.GrantedQuota > 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(userId)
		RecordLog(userId, LogTypeSystem, fmt.Sprintf(
			"会员周期刷新：订阅 #%d，刷新 %s，本周期已用从 %s 调整为 %s",
			result.Subscription.Id,
			logger.FormatQuota(int(result.GrantedQuota)),
			logger.FormatQuota(int(result.GrantedQuota+result.Subscription.AmountUsed)),
			logger.FormatQuota(int(result.Subscription.AmountUsed)),
		))
	}
	return &result, nil
}

func maybeResetUserSubscriptionWithPlanTx(tx *gorm.DB, sub *UserSubscription, plan *SubscriptionPlan, now int64) error {
	if tx == nil || sub == nil || plan == nil {
		return errors.New("invalid reset args")
	}
	if sub.NextResetTime > 0 && sub.NextResetTime > now {
		return nil
	}
	if NormalizeResetPeriod(plan.QuotaResetPeriod) == SubscriptionResetNever {
		return nil
	}
	baseUnix := sub.LastResetTime
	if baseUnix <= 0 {
		baseUnix = sub.StartTime
	}
	base := time.Unix(baseUnix, 0)
	next := calcNextResetTime(base, plan, sub.EndTime)
	advanced := false
	for next > 0 && next <= now {
		advanced = true
		base = time.Unix(next, 0)
		next = calcNextResetTime(base, plan, sub.EndTime)
	}
	if !advanced {
		if sub.NextResetTime == 0 && next > 0 {
			sub.NextResetTime = next
			sub.LastResetTime = base.Unix()
			return tx.Save(sub).Error
		}
		return nil
	}
	prevUsed := sub.AmountUsed
	sub.AmountUsed = 0
	sub.LastResetTime = base.Unix()
	sub.NextResetTime = next
	sub.ResetEpoch++ // bump period anchor: any pre-consume record from the old epoch is now stale
	if err := tx.Save(sub).Error; err != nil {
		return err
	}
	if prevUsed > 0 {
		recordSubscriptionCreditDeltaBestEffortWithDB(tx, sub.UserId, makeSubCreditWatermarkEntry(*sub, 0, prevUsed, now))
	}
	return nil
}

// GetActiveSubscriptionAvailableQuota returns an optimistic estimate of how much quota the
// user's most-eligible active subscription can currently provide (after any due reset).
// It does NOT mutate the database — the precise lock-and-reserve happens in
// PreConsumeUserSubscriptionPartial. Used by the composite (monthly-card fallback) funding path
// to decide the subscription vs. wallet split. Returns subId=0 when there is no active subscription.
// unlimited=true means AmountTotal<=0 (treat as effectively infinite).
func GetActiveSubscriptionAvailableQuota(userId int) (subId int, available int64, unlimited bool, err error) {
	if userId <= 0 {
		return 0, 0, false, errors.New("invalid userId")
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := DB.Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", now).
		Order("end_time asc, id asc").
		Find(&subs).Error; err != nil {
		return 0, 0, false, err
	}
	for _, sub := range subs {
		if sub.AmountTotal <= 0 {
			// unlimited subscription — pick it
			return sub.Id, 0, true, nil
		}
		used := sub.AmountUsed
		if sub.NextResetTime > 0 && sub.NextResetTime <= now {
			// a reset is due; the precise path will zero this out
			used = 0
		}
		avail := sub.AmountTotal - used
		if avail > 0 {
			return sub.Id, avail, false, nil
		}
	}
	return 0, 0, false, nil
}

// PreConsumeUserSubscription pre-consumes from any active subscription total quota.
// It requires the full amount to be available on a single subscription (legacy, all-or-nothing).
// consumeOrder controls how multiple active subscriptions are walked when
// looking for one with enough quota:
//
//	"" / "expires_first" — default. Earlier-expiring first (existing behaviour).
//	"high_first"         — Larger per-period cap first. Useful when the user
//	                       wants their premium card drained before the
//	                       starter card so leftover cheap quota is preserved.
//	"low_first"          — Smaller per-period cap first. Mirror of the above.
//
// In all cases `end_time asc, id asc` is the tiebreaker so the walk stays
// deterministic across same-amount subscriptions.
func PreConsumeUserSubscription(requestId string, userId int, modelName string, quotaType int, amount int64, consumeOrder string) (*SubscriptionPreConsumeResult, error) {
	var result *SubscriptionPreConsumeResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		result, reserveErr = PreConsumeUserSubscriptionWithDB(tx, requestId, userId, modelName, quotaType, amount, consumeOrder)
		return reserveErr
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// PreConsumeUserSubscriptionWithDB performs a full, all-or-nothing
// subscription pre-consume through the supplied database handle. It does not
// open or commit a nested transaction, allowing a durable task submitter to
// reserve subscription quota atomically with its own lifecycle records.
func PreConsumeUserSubscriptionWithDB(tx *gorm.DB, requestId string, userId int, modelName string, quotaType int, amount int64, consumeOrder string) (*SubscriptionPreConsumeResult, error) {
	return preConsumeUserSubscriptionWithDB(tx, requestId, userId, modelName, amount, false, consumeOrder)
}

// PreConsumeUserSubscriptionPartial pre-consumes up to `requested` from the most-eligible active
// subscription. It may grant LESS than requested (the caller — composite funding — covers the
// remainder from the wallet). requested<=0 returns PreConsumed=0 with no record and no error.
func PreConsumeUserSubscriptionPartial(requestId string, userId int, modelName string, requested int64, consumeOrder string) (*SubscriptionPreConsumeResult, error) {
	return preConsumeUserSubscriptionImpl(requestId, userId, modelName, requested, true, consumeOrder)
}

// subscriptionConsumeOrderClause returns the ORDER BY clause that walks a
// user's active subscriptions.
//
// Caveat: `amount_total` is the PER-RESET cap, not a normalised "tier"
// value. If user holds plan A weekly-$500 and plan B daily-$100, the
// `high_first` policy will drain A before B even though A only refreshes
// once a week. Acceptable today because all production plans use the
// same daily reset cadence; revisit (e.g. JOIN to plan.price_amount) if
// mixed-cadence plans become common.
func subscriptionConsumeOrderClause(consumeOrder string) string {
	switch consumeOrder {
	case "high_first":
		return "amount_total DESC, end_time ASC, id ASC"
	case "low_first":
		return "amount_total ASC, end_time ASC, id ASC"
	default: // "expires_first" / empty / unknown
		return "end_time ASC, id ASC"
	}
}

func sortUserSubscriptionsForConsumeOrder(subs []UserSubscription, consumeOrder string) {
	if len(subs) <= 1 {
		return
	}
	sort.SliceStable(subs, func(i, j int) bool {
		a, b := subs[i], subs[j]
		switch consumeOrder {
		case "high_first":
			if a.AmountTotal != b.AmountTotal {
				return a.AmountTotal > b.AmountTotal
			}
		case "low_first":
			if a.AmountTotal != b.AmountTotal {
				return a.AmountTotal < b.AmountTotal
			}
		}
		if a.EndTime != b.EndTime {
			return a.EndTime < b.EndTime
		}
		return a.Id < b.Id
	})
}

func preConsumeUserSubscriptionImpl(requestId string, userId int, modelName string, amount int64, allowPartial bool, consumeOrder string) (*SubscriptionPreConsumeResult, error) {
	var result *SubscriptionPreConsumeResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		result, reserveErr = preConsumeUserSubscriptionWithDB(tx, requestId, userId, modelName, amount, allowPartial, consumeOrder)
		return reserveErr
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func preConsumeUserSubscriptionWithDB(tx *gorm.DB, requestId string, userId int, modelName string, amount int64, allowPartial bool, consumeOrder string) (*SubscriptionPreConsumeResult, error) {
	if tx == nil {
		return nil, errors.New("database transaction is nil")
	}
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	if strings.TrimSpace(requestId) == "" {
		return nil, errors.New("requestId is empty")
	}
	if amount <= 0 {
		if allowPartial {
			return &SubscriptionPreConsumeResult{PreConsumed: 0}, nil
		}
		return nil, errors.New("amount must be > 0")
	}
	now := getDBTimestampTx(tx)

	returnValue := &SubscriptionPreConsumeResult{}

	err := func() error {
		var existing SubscriptionPreConsumeRecord
		query := tx.Where("request_id = ?", requestId).Limit(1).Find(&existing)
		if query.Error != nil {
			return query.Error
		}
		if query.RowsAffected > 0 {
			if existing.Status == "refunded" {
				return ErrSubscriptionPreConsumeRefunded
			}
			var sub UserSubscription
			if err := tx.Where("id = ?", existing.UserSubscriptionId).First(&sub).Error; err != nil {
				return err
			}
			returnValue.UserSubscriptionId = sub.Id
			returnValue.PreConsumed = existing.PreConsumed
			returnValue.PeriodEpoch = existing.PeriodEpoch
			returnValue.AmountTotal = sub.AmountTotal
			returnValue.AmountUsedBefore = sub.AmountUsed
			returnValue.AmountUsedAfter = sub.AmountUsed
			return nil
		}

		var subs []UserSubscription
		if err := forUpdateTx(tx).
			Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", now).
			Order("id ASC").
			Find(&subs).Error; err != nil {
			return ErrNoActiveSubscription
		}
		sortUserSubscriptionsForConsumeOrder(subs, consumeOrder)
		if len(subs) == 0 {
			if allowPartial {
				returnValue.PreConsumed = 0
				return nil
			}
			return ErrNoActiveSubscription
		}
		for _, candidate := range subs {
			sub := candidate
			plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
			if err != nil {
				return err
			}
			if err := maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, now); err != nil {
				return err
			}
			grant := amount
			if sub.AmountTotal > 0 {
				remain := sub.AmountTotal - sub.AmountUsed
				if remain <= 0 {
					continue
				}
				if remain < grant {
					if !allowPartial {
						continue
					}
					grant = remain
				}
			}
			if grant <= 0 {
				continue
			}
			record := &SubscriptionPreConsumeRecord{
				RequestId:          requestId,
				UserId:             userId,
				UserSubscriptionId: sub.Id,
				PreConsumed:        grant,
				PeriodEpoch:        sub.ResetEpoch,
				Status:             "consumed",
			}
			if err := tx.Create(record).Error; err != nil {
				var dup SubscriptionPreConsumeRecord
				if err2 := tx.Where("request_id = ?", requestId).First(&dup).Error; err2 == nil {
					if dup.Status == "refunded" {
						return ErrSubscriptionPreConsumeRefunded
					}
					var duplicateSub UserSubscription
					if err := tx.Where("id = ?", dup.UserSubscriptionId).First(&duplicateSub).Error; err != nil {
						return err
					}
					returnValue.UserSubscriptionId = duplicateSub.Id
					returnValue.PreConsumed = dup.PreConsumed
					returnValue.PeriodEpoch = dup.PeriodEpoch
					returnValue.AmountTotal = duplicateSub.AmountTotal
					returnValue.AmountUsedBefore = duplicateSub.AmountUsed
					returnValue.AmountUsedAfter = duplicateSub.AmountUsed
					return nil
				}
				return err
			}
			reserve := tx.Model(&UserSubscription{}).
				Where("id = ? AND reset_epoch = ? AND status = ? AND end_time > ?", sub.Id, sub.ResetEpoch, "active", now).
				Where("(amount_total <= ? OR amount_used <= amount_total - ?)", 0, grant).
				Updates(map[string]interface{}{
					"amount_used": gorm.Expr("amount_used + ?", grant),
					"updated_at":  common.GetTimestamp(),
				})
			if reserve.Error != nil {
				return reserve.Error
			}
			if reserve.RowsAffected != 1 {
				return fmt.Errorf("%w: subscription=%d", ErrSubscriptionReservationConflict, sub.Id)
			}
			var reservedSub UserSubscription
			if err := tx.Where("id = ?", sub.Id).First(&reservedSub).Error; err != nil {
				return err
			}
			usedBefore := reservedSub.AmountUsed - grant
			if usedBefore < 0 {
				return fmt.Errorf("%w: invalid amount_used subscription=%d", ErrSubscriptionReservationConflict, sub.Id)
			}
			if reservedSub.AmountTotal > 0 && grant > 0 {
				recordSubscriptionDebitWatermarkBestEffortWithDB(tx, userId, grant)
			}
			returnValue.UserSubscriptionId = sub.Id
			returnValue.PreConsumed = grant
			returnValue.PeriodEpoch = sub.ResetEpoch
			returnValue.AmountTotal = reservedSub.AmountTotal
			returnValue.AmountUsedBefore = usedBefore
			returnValue.AmountUsedAfter = reservedSub.AmountUsed
			return nil
		}
		if allowPartial {
			returnValue.PreConsumed = 0
			return nil
		}
		return fmt.Errorf("%w: need=%d", ErrSubscriptionQuotaInsufficient, amount)
	}()
	if err != nil {
		return nil, err
	}
	return returnValue, nil
}

// RefundSubscriptionPreConsume is idempotent and refunds pre-consumed subscription quota by requestId.
// If the subscription has been reset to a new billing period since the pre-consume (ResetEpoch
// differs from the record's PeriodEpoch), the old-period reservation is considered already
// absorbed by the reset, so the record is just marked refunded WITHOUT touching the new period's
// amount_used (which would otherwise corrupt the ledger). This is still idempotent.
func RefundSubscriptionPreConsume(requestId string) error {
	var applied int64
	var userID int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var refundErr error
		applied, refundErr = RefundSubscriptionPreConsumeWithDBResult(tx, requestId)
		if refundErr == nil && applied < 0 {
			var record SubscriptionPreConsumeRecord
			if readErr := tx.Select("user_id").Where("request_id = ?", strings.TrimSpace(requestId)).First(&record).Error; readErr == nil {
				userID = record.UserId
			}
		}
		return refundErr
	})
	if err == nil && applied < 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(userID)
	}
	return err
}

// RefundSubscriptionPreConsumeWithDB refunds a subscription pre-consume
// through the supplied database handle without opening a nested transaction.
func RefundSubscriptionPreConsumeWithDB(tx *gorm.DB, requestId string) error {
	_, err := RefundSubscriptionPreConsumeWithDBResult(tx, requestId)
	return err
}

// RefundSubscriptionPreConsumeWithDBResult is the auditable form used by
// durable task ledgers. appliedDelta is the signed quota change actually
// applied to the active subscription period (zero when a reset absorbed it).
func RefundSubscriptionPreConsumeWithDBResult(tx *gorm.DB, requestId string) (appliedDelta int64, err error) {
	if tx == nil {
		return 0, errors.New("database transaction is nil")
	}
	if strings.TrimSpace(requestId) == "" {
		return 0, errors.New("requestId is empty")
	}
	var record SubscriptionPreConsumeRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("request_id = ?", requestId).First(&record).Error; err != nil {
		return 0, err
	}
	if record.Status == "refunded" {
		return 0, nil
	}
	// A settled record represents final consumed quota, not a reservation
	// that remains eligible for failure refund.
	if record.Status == "settled" {
		return 0, nil
	}
	claim := tx.Model(&SubscriptionPreConsumeRecord{}).
		Where("id = ? AND status <> ?", record.Id, "refunded").
		Updates(map[string]interface{}{
			"status":     "refunded",
			"updated_at": common.GetTimestamp(),
		})
	if claim.Error != nil {
		return 0, claim.Error
	}
	if claim.RowsAffected == 0 {
		// Another transaction already claimed this refund. The status transition
		// is the idempotency fence that prevents a second quota decrement.
		return 0, nil
	}
	if record.PreConsumed <= 0 {
		return 0, nil
	}
	var sub UserSubscription
	if err := forUpdateTx(tx).
		Where("id = ?", record.UserSubscriptionId).First(&sub).Error; err != nil {
		return 0, err
	}
	if sub.ResetEpoch == record.PeriodEpoch {
		refund := tx.Model(&UserSubscription{}).
			Where("id = ? AND reset_epoch = ? AND amount_used >= ?", sub.Id, record.PeriodEpoch, record.PreConsumed).
			Updates(map[string]interface{}{
				"amount_used": gorm.Expr("amount_used - ?", record.PreConsumed),
				"updated_at":  common.GetTimestamp(),
			})
		if refund.Error != nil {
			return 0, refund.Error
		}
		if refund.RowsAffected != 1 {
			var current UserSubscription
			if err := tx.Where("id = ?", sub.Id).First(&current).Error; err != nil {
				return 0, err
			}
			if current.ResetEpoch != record.PeriodEpoch {
				// A reset raced the refund after the locked read. The old-period
				// reservation is absorbed just like the normal cross-period path.
				return 0, nil
			}
			return 0, fmt.Errorf("subscription pre-consume refund conflict: subscription=%d amount_used=%d refund=%d", current.Id, current.AmountUsed, record.PreConsumed)
		}
		recordSubscriptionCreditDeltaBestEffortWithDB(tx, record.UserId, makeSubCreditWatermarkEntry(sub, sub.AmountUsed-record.PreConsumed, record.PreConsumed, getDBTimestampTx(tx)))
		return -record.PreConsumed, nil
	}
	// Cross-period reset already absorbed the reservation; do not touch amount_used.
	return 0, nil
}

// SettleSubscriptionPreConsumeWithDB converts an idempotent subscription
// reservation into its final charge inside the caller's terminal transaction.
// A period reset absorbs the old-period refund exactly like the existing full
// refund path, so the new period's amount_used is never corrupted.
// The returned appliedDelta is the signed amount actually applied to the
// subscription after pre-consume; shortfall is an unfunded positive overrun.
func SettleSubscriptionPreConsumeWithDB(tx *gorm.DB, requestId string, finalAmount int64) (appliedDelta int64, shortfall int64, err error) {
	appliedDelta, shortfall, _, err = SettleSubscriptionPreConsumeSnapshotWithDB(tx, requestId, finalAmount)
	return appliedDelta, shortfall, err
}

func SettleSubscriptionPreConsumeSnapshotWithDB(tx *gorm.DB, requestId string, finalAmount int64) (appliedDelta int64, shortfall int64, snapshot *SubscriptionSettlementSnapshot, err error) {
	if tx == nil {
		return 0, 0, nil, errors.New("database transaction is nil")
	}
	if strings.TrimSpace(requestId) == "" {
		return 0, 0, nil, errors.New("requestId is empty")
	}
	if finalAmount < 0 {
		return 0, 0, nil, errors.New("final subscription amount must be non-negative")
	}
	var record SubscriptionPreConsumeRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("request_id = ?", requestId).First(&record).Error; err != nil {
		return 0, 0, nil, err
	}
	switch record.Status {
	case "settled":
		if record.SettledAmount != finalAmount {
			return 0, 0, nil, fmt.Errorf("subscription pre-consume settlement conflict: request=%s settled=%d actual=%d", requestId, record.SettledAmount, finalAmount)
		}
		return 0, 0, nil, nil
	case "refunded":
		return 0, 0, nil, ErrSubscriptionPreConsumeRefunded
	case "consumed":
		// continue
	default:
		return 0, 0, nil, fmt.Errorf("invalid subscription pre-consume status: %s", record.Status)
	}
	delta := finalAmount - record.PreConsumed
	if delta != 0 {
		var sub UserSubscription
		if err := forUpdateTx(tx).
			Where("id = ?", record.UserSubscriptionId).First(&sub).Error; err != nil {
			return 0, 0, nil, err
		}
		if sub.ResetEpoch == record.PeriodEpoch {
			if delta < 0 {
				refundAmount := -delta
				if sub.AmountUsed < refundAmount {
					return 0, 0, nil, fmt.Errorf("subscription pre-consume settlement conflict: subscription=%d amount_used=%d refund=%d", sub.Id, sub.AmountUsed, refundAmount)
				}
				appliedDelta = -refundAmount
			} else {
				// Preserve SubscriptionFunding/PostConsumeUserSubscriptionDelta:
				// a pure-subscription overrun is all-or-error, never partially
				// applied. The synchronous image path still delivers the result
				// when that settle call errors, so the durable path records the
				// whole post-delta as platform shortfall and commits success.
				if sub.AmountTotal > 0 && sub.AmountUsed+delta > sub.AmountTotal {
					shortfall = delta
				} else {
					appliedDelta = delta
				}
			}
			if appliedDelta != 0 {
				updated := tx.Model(&UserSubscription{}).
					Where("id = ? AND reset_epoch = ?", sub.Id, record.PeriodEpoch).
					Updates(map[string]interface{}{
						"amount_used": gorm.Expr("amount_used + ?", appliedDelta),
						"updated_at":  common.GetTimestamp(),
					})
				if updated.Error != nil {
					return 0, 0, nil, updated.Error
				}
				if updated.RowsAffected != 1 {
					return 0, 0, nil, fmt.Errorf("subscription pre-consume settlement fence lost: request=%s", requestId)
				}
				nowTx := getDBTimestampTx(tx)
				if appliedDelta < 0 {
					recordSubscriptionCreditDeltaBestEffortWithDB(tx, record.UserId, makeSubCreditWatermarkEntry(sub, sub.AmountUsed+appliedDelta, -appliedDelta, nowTx))
				} else if sub.AmountTotal > 0 && sub.Status == "active" && sub.EndTime > nowTx {
					recordSubscriptionDebitWatermarkBestEffortWithDB(tx, record.UserId, appliedDelta)
				}
			}
			if sub.AmountTotal > 0 {
				consumed := record.PreConsumed + appliedDelta
				if consumed > 0 {
					snapshot = &SubscriptionSettlementSnapshot{
						SubscriptionID: sub.Id,
						AmountTotal:    sub.AmountTotal,
						UsedAfter:      sub.AmountUsed + appliedDelta,
						Consumed:       consumed,
					}
				}
			}
		} else if delta > 0 {
			// A new period must not be charged for an old-period request. The
			// result remains successful, matching the synchronous product path,
			// while the post-delta is explicitly audited as shortfall.
			shortfall = delta
		}
	} else if finalAmount > 0 && record.PreConsumed > 0 {
		var sub UserSubscription
		if readErr := tx.Select("id", "amount_total", "amount_used", "reset_epoch").
			Where("id = ?", record.UserSubscriptionId).First(&sub).Error; readErr == nil && sub.ResetEpoch == record.PeriodEpoch && sub.AmountTotal > 0 {
			snapshot = &SubscriptionSettlementSnapshot{
				SubscriptionID: sub.Id,
				AmountTotal:    sub.AmountTotal,
				UsedAfter:      sub.AmountUsed,
				Consumed:       record.PreConsumed,
			}
		}
	}
	settled := tx.Model(&SubscriptionPreConsumeRecord{}).
		Where("id = ? AND status = ? AND pre_consumed = ?", record.Id, "consumed", record.PreConsumed).
		Updates(map[string]interface{}{
			"settled_amount": finalAmount,
			"status":         "settled",
			"updated_at":     common.GetTimestamp(),
		})
	if settled.Error != nil {
		return 0, 0, nil, settled.Error
	}
	if settled.RowsAffected != 1 {
		return 0, 0, nil, fmt.Errorf("subscription pre-consume settlement fence lost: request=%s", requestId)
	}
	return appliedDelta, shortfall, snapshot, nil
}

// PostConsumeUserSubscriptionDeltaIfSamePeriod applies a delta to amount_used only if the
// subscription's current ResetEpoch still matches expectedEpoch. Returns applied=false (no error)
// when a cross-period reset has occurred since the pre-consume — the caller must then NOT count
// this delta as applied to the subscription bucket.
func PostConsumeUserSubscriptionDeltaIfSamePeriod(userSubscriptionId int, delta int64, expectedEpoch int64) (applied bool, err error) {
	if userSubscriptionId <= 0 {
		return false, errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return true, nil
	}
	var userID int
	err = DB.Transaction(func(tx *gorm.DB) error {
		applied, userID, err = postConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx, userSubscriptionId, delta, expectedEpoch)
		return err
	})
	if err == nil && applied && delta < 0 && userID > 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(userID)
	}
	return applied, err
}

// PostConsumeUserSubscriptionDeltaIfSamePeriodWithDB joins the caller's
// transaction, allowing an async task's terminal state and funding to commit
// together. It has the same quota and epoch semantics as the public wrapper.
func PostConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx *gorm.DB, userSubscriptionId int, delta int64, expectedEpoch int64) (bool, error) {
	applied, _, err := postConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx, userSubscriptionId, delta, expectedEpoch)
	return applied, err
}

func postConsumeUserSubscriptionDeltaIfSamePeriodWithDB(tx *gorm.DB, userSubscriptionId int, delta int64, expectedEpoch int64) (bool, int, error) {
	if tx == nil {
		return false, 0, errors.New("database transaction is nil")
	}
	if userSubscriptionId <= 0 {
		return false, 0, errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return true, 0, nil
	}
	var sub UserSubscription
	if err := forUpdateTx(tx).
		Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
		return false, 0, err
	}
	if sub.ResetEpoch != expectedEpoch {
		return false, sub.UserId, nil
	}
	prevUsed := sub.AmountUsed
	newUsed := sub.AmountUsed + delta
	if newUsed < 0 {
		newUsed = 0
	}
	if sub.AmountTotal > 0 && newUsed > sub.AmountTotal {
		return false, sub.UserId, fmt.Errorf("subscription used exceeds total, used=%d total=%d", newUsed, sub.AmountTotal)
	}
	sub.AmountUsed = newUsed
	if err := tx.Save(&sub).Error; err != nil {
		return false, sub.UserId, err
	}
	nowTx := getDBTimestampTx(tx)
	if newUsed < prevUsed {
		recordSubscriptionCreditDeltaBestEffortWithDB(tx, sub.UserId, makeSubCreditWatermarkEntry(sub, newUsed, prevUsed-newUsed, nowTx))
	} else if newUsed > prevUsed && sub.AmountTotal > 0 && sub.Status == "active" && sub.EndTime > nowTx {
		recordSubscriptionDebitWatermarkBestEffortWithDB(tx, sub.UserId, newUsed-prevUsed)
	}
	return true, sub.UserId, nil
}

// PostConsumeUserSubscriptionDeltaCappedIfSamePeriod is a partial-apply variant of
// PostConsumeUserSubscriptionDeltaIfSamePeriod. Used by the composite (monthly-card) settle path
// to charge an overage to the subscription bucket BEFORE the wallet, while keeping the same
// epoch-guard and concurrency model as the original (FOR UPDATE + Transaction).
//
// Semantics differ from the original IfSamePeriod variant:
//   - delta>0 overflow: caps the apply at AmountTotal-AmountUsed (headroom) instead of erroring.
//     Returns applied = min(delta, headroom). 0 means "sub is full" (caller falls back to wallet).
//   - delta<0 over-refund: caps at AmountUsed (cannot go below 0). Returns applied = min(-delta, AmountUsed).
//   - Cross-period (ResetEpoch != expectedEpoch): returns applied=0, no error — caller's intent
//     is considered "absorbed by the period reset" (matches the existing IfSamePeriod semantics).
//   - AmountTotal<=0 means "unlimited" sub: delta is applied without cap.
//
// Returned applied is always 0..|delta|, never signed. The caller knows the sign from the
// original delta they passed in. Used by CompositeFunding.Settle(delta>0) to do sub-first overage
// absorption. The original IfSamePeriod variant stays in use for the delta<0 refund path which
// has "all-or-skip" semantics (not partial).
func PostConsumeUserSubscriptionDeltaCappedIfSamePeriod(userSubscriptionId int, delta int64, expectedEpoch int64) (applied int64, err error) {
	if userSubscriptionId <= 0 {
		return 0, errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return 0, nil
	}
	var userID int
	err = DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := forUpdateTx(tx).
			Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
			return err
		}
		userID = sub.UserId
		if sub.ResetEpoch != expectedEpoch {
			applied = 0
			return nil
		}
		if delta > 0 {
			var headroom int64
			if sub.AmountTotal <= 0 {
				headroom = delta
			} else {
				headroom = sub.AmountTotal - sub.AmountUsed
				if headroom < 0 {
					headroom = 0
				}
				if headroom > delta {
					headroom = delta
				}
			}
			if headroom == 0 {
				applied = 0
				return nil
			}
			sub.AmountUsed += headroom
			applied = headroom
		} else {
			refund := -delta
			if refund > sub.AmountUsed {
				refund = sub.AmountUsed
			}
			if refund == 0 {
				applied = 0
				return nil
			}
			sub.AmountUsed -= refund
			applied = refund
		}
		if err := tx.Save(&sub).Error; err != nil {
			return err
		}
		nowTx := getDBTimestampTx(tx)
		if delta < 0 && applied > 0 {
			recordSubscriptionCreditDeltaBestEffortWithDB(tx, sub.UserId, makeSubCreditWatermarkEntry(sub, sub.AmountUsed, applied, nowTx))
		} else if delta > 0 && applied > 0 && sub.AmountTotal > 0 && sub.Status == "active" && sub.EndTime > nowTx {
			recordSubscriptionDebitWatermarkBestEffortWithDB(tx, sub.UserId, applied)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if delta < 0 && applied > 0 && userID > 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(userID)
	}
	return applied, nil
}

// ResetDueSubscriptions resets subscriptions whose next_reset_time has passed.
func ResetDueSubscriptions(limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := DB.Where("next_reset_time > 0 AND next_reset_time <= ? AND status = ?", now, "active").
		Order("next_reset_time asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return 0, err
	}
	if len(subs) == 0 {
		return 0, nil
	}
	resetCount := 0
	for _, sub := range subs {
		subCopy := sub
		plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId)
		if err != nil || plan == nil {
			continue
		}
		var didReset bool
		err = DB.Transaction(func(tx *gorm.DB) error {
			var locked UserSubscription
			if err := forUpdateTx(tx).
				Where("id = ? AND next_reset_time > 0 AND next_reset_time <= ?", subCopy.Id, now).
				First(&locked).Error; err != nil {
				return nil
			}
			if err := maybeResetUserSubscriptionWithPlanTx(tx, &locked, plan, now); err != nil {
				return err
			}
			if locked.ResetEpoch != subCopy.ResetEpoch {
				didReset = true
			}
			resetCount++
			return nil
		})
		if err != nil {
			return resetCount, err
		}
		if didReset && subCopy.UserId > 0 {
			ResetUserSubscriptionQuotaAlertsIfRecovered(subCopy.UserId)
		}
	}
	return resetCount, nil
}

// FindSubscriptionsForExpiryReminder returns active subscriptions whose
// end_time falls inside (now, now+withinSeconds] and which have not yet had a
// reminder dispatched (expiry_reminder_sent_at = 0).
//
// Designed for the expiry-reminder cron — see
// service/subscription_expiry_reminder_task.go.
//
// limit bounds the per-tick batch so a backlog can't blow the email rate
// limit in one go; callers should iterate.
func FindSubscriptionsForExpiryReminder(withinSeconds int64, limit int) ([]UserSubscription, error) {
	if limit <= 0 {
		limit = 200
	}
	if withinSeconds <= 0 {
		return nil, nil
	}
	now := GetDBTimestamp()
	threshold := now + withinSeconds
	var subs []UserSubscription
	if err := DB.Where(
		"status = ? AND source = ? AND end_time > ? AND end_time <= ? AND expiry_reminder_sent_at = 0",
		"active", "order", now, threshold,
	).
		Order("end_time asc, id asc").
		Limit(limit).
		Find(&subs).Error; err != nil {
		return nil, err
	}
	return subs, nil
}

// MarkSubscriptionExpiryReminderSent atomically claims a subscription as
// "reminded" so concurrent cron ticks (or restarts) don't double-send. Returns
// true iff this call actually flipped the marker (i.e. it was 0 before).
//
// Callers should send the email ONLY after this returns (claimed=true, nil).
// On error, the caller skips silently — the row will be retried on the next
// tick.
func MarkSubscriptionExpiryReminderSent(id int, sentAt int64) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	if sentAt <= 0 {
		sentAt = common.GetTimestamp()
	}
	res := DB.Model(&UserSubscription{}).
		Where("id = ? AND expiry_reminder_sent_at = 0", id).
		Updates(map[string]interface{}{
			"expiry_reminder_sent_at": sentAt,
			"updated_at":              common.GetTimestamp(),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// CleanupSubscriptionPreConsumeRecords removes old idempotency records to keep table small.
func CleanupSubscriptionPreConsumeRecords(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 7 * 24 * 3600
	}
	cutoff := GetDBTimestamp() - olderThanSeconds
	res := DB.Where("updated_at < ?", cutoff).Delete(&SubscriptionPreConsumeRecord{})
	return res.RowsAffected, res.Error
}

type SubscriptionPlanInfo struct {
	PlanId    int
	PlanTitle string
}

func GetSubscriptionPlanInfoByUserSubscriptionId(userSubscriptionId int) (*SubscriptionPlanInfo, error) {
	if userSubscriptionId <= 0 {
		return nil, errors.New("invalid userSubscriptionId")
	}
	cacheKey := fmt.Sprintf("sub:%d", userSubscriptionId)
	if cached, found, err := getSubscriptionPlanInfoCache().Get(cacheKey); err == nil && found {
		return &cached, nil
	}
	var sub UserSubscription
	if err := DB.Where("id = ?", userSubscriptionId).First(&sub).Error; err != nil {
		return nil, err
	}
	plan, err := getSubscriptionPlanByIdTx(nil, sub.PlanId)
	if err != nil {
		return nil, err
	}
	info := &SubscriptionPlanInfo{
		PlanId:    sub.PlanId,
		PlanTitle: plan.Title,
	}
	_ = getSubscriptionPlanInfoCache().SetWithTTL(cacheKey, *info, subscriptionPlanInfoCacheTTL())
	return info, nil
}

// Update subscription used amount by delta (positive consume more, negative refund).
func PostConsumeUserSubscriptionDelta(userSubscriptionId int, delta int64) error {
	if userSubscriptionId <= 0 {
		return errors.New("invalid userSubscriptionId")
	}
	if delta == 0 {
		return nil
	}
	var userID int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var sub UserSubscription
		if err := forUpdateTx(tx).
			Where("id = ?", userSubscriptionId).
			First(&sub).Error; err != nil {
			return err
		}
		userID = sub.UserId
		prevUsed := sub.AmountUsed
		newUsed := sub.AmountUsed + delta
		if newUsed < 0 {
			newUsed = 0
		}
		if sub.AmountTotal > 0 && newUsed > sub.AmountTotal {
			return fmt.Errorf("subscription used exceeds total, used=%d total=%d", newUsed, sub.AmountTotal)
		}
		sub.AmountUsed = newUsed
		if err := tx.Save(&sub).Error; err != nil {
			return err
		}
		nowTx := getDBTimestampTx(tx)
		if newUsed < prevUsed {
			recordSubscriptionCreditDeltaBestEffortWithDB(tx, sub.UserId, makeSubCreditWatermarkEntry(sub, newUsed, prevUsed-newUsed, nowTx))
		} else if newUsed > prevUsed && sub.AmountTotal > 0 && sub.Status == "active" && sub.EndTime > nowTx {
			recordSubscriptionDebitWatermarkBestEffortWithDB(tx, sub.UserId, newUsed-prevUsed)
		}
		return nil
	})
	if err == nil && delta < 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(userID)
	}
	return err
}
