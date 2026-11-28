package model

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SubscriptionRenewalCycle freezes the expiry boundary of one paid entitlement
// cycle. UserSubscription.EndTime is mutable after a renewal, so it must never
// be used as the historical D+7 renewal denominator.
type SubscriptionRenewalCycle struct {
	Id                 int     `json:"id"`
	CycleKey           string  `json:"cycle_key" gorm:"type:varchar(96);uniqueIndex"`
	SubscriptionId     int     `json:"subscription_id" gorm:"index;index:idx_subscription_cycle_seq,priority:1"`
	CycleSequence      int     `json:"cycle_sequence" gorm:"index:idx_subscription_cycle_seq,priority:2"`
	UserId             int     `json:"user_id" gorm:"index"`
	PlanId             int     `json:"plan_id" gorm:"index"`
	Source             string  `json:"source" gorm:"type:varchar(32);index"`
	OrderTradeNo       string  `json:"order_trade_no" gorm:"type:varchar(255);index"`
	BillingCycle       string  `json:"billing_cycle" gorm:"type:varchar(16);index"`
	DurationMultiplier int     `json:"duration_multiplier"`
	ExpectedEndTime    int64   `json:"expected_end_time" gorm:"bigint;index"`
	RenewedAt          int64   `json:"renewed_at" gorm:"bigint;index"`
	RenewalTradeNo     string  `json:"renewal_trade_no" gorm:"type:varchar(255);index"`
	RenewalMoney       float64 `json:"renewal_money"`
	CreatedAt          int64   `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64   `json:"updated_at" gorm:"bigint"`
}

// SubscriptionRenewalAction is the durable delivery ledger for a lifecycle
// action. It deliberately stores no email address or public click token.
type SubscriptionRenewalAction struct {
	Id             int    `json:"id"`
	ActionKey      string `json:"action_key" gorm:"type:varchar(128);uniqueIndex"`
	SubscriptionId int    `json:"subscription_id" gorm:"index"`
	UserId         int    `json:"user_id" gorm:"index"`
	PlanId         int    `json:"plan_id" gorm:"index"`
	DueAt          int64  `json:"due_at" gorm:"bigint;index"`
	Channel        string `json:"channel" gorm:"type:varchar(16);index"`
	CampaignKey    string `json:"campaign_key" gorm:"type:varchar(64);index"`
	Status         string `json:"status" gorm:"type:varchar(24);index"`
	ClaimedAt      int64  `json:"claimed_at" gorm:"bigint"`
	SentAt         int64  `json:"sent_at" gorm:"bigint"`
	FailedAt       int64  `json:"failed_at" gorm:"bigint"`
	FailureType    string `json:"failure_type" gorm:"type:varchar(96)"`
	ConvertedAt    int64  `json:"converted_at" gorm:"bigint;index"`
	RenewalTradeNo string `json:"renewal_trade_no" gorm:"type:varchar(255);index"`
	CreatedAt      int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt      int64  `json:"updated_at" gorm:"bigint"`
}

// ClaimSubscriptionExpiryReminder atomically claims the legacy subscription
// marker and creates the delivery action. A ledger insert failure rolls both
// changes back, so the next scheduler tick can safely retry.
func ClaimSubscriptionExpiryReminder(sub *UserSubscription, claimedAt int64) (*SubscriptionRenewalAction, bool, error) {
	if sub == nil || sub.Id <= 0 {
		return nil, false, nil
	}
	if claimedAt <= 0 {
		claimedAt = common.GetTimestamp()
	}
	action := &SubscriptionRenewalAction{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&UserSubscription{}).Where("id = ? AND expiry_reminder_sent_at = 0", sub.Id).Updates(map[string]interface{}{"expiry_reminder_sent_at": claimedAt, "updated_at": common.GetTimestamp()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		*action = SubscriptionRenewalAction{ActionKey: fmt.Sprintf("expiry:v1:%d:%d", sub.Id, sub.EndTime), SubscriptionId: sub.Id, UserId: sub.UserId, PlanId: sub.PlanId, DueAt: sub.EndTime, Channel: "email", CampaignKey: "subscription_expiry_v1", Status: "claimed", ClaimedAt: claimedAt, CreatedAt: claimedAt, UpdatedAt: claimedAt}
		return tx.Create(action).Error
	})
	if err != nil {
		return nil, false, err
	}
	return action, action.Id > 0, nil
}

func MarkSubscriptionRenewalActionSent(id int) error {
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&SubscriptionRenewalAction{}).Where("id = ? AND sent_at = 0", id).
			Updates(map[string]interface{}{"sent_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&SubscriptionRenewalAction{}).
			Where("id = ? AND converted_at = 0 AND failed_at = 0", id).
			Update("status", "sent").Error
	})
}

func MarkSubscriptionRenewalActionFailed(id int, failureType string) error {
	if len(failureType) > 96 {
		failureType = failureType[:96]
	}
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&SubscriptionRenewalAction{}).Where("id = ?", id).
			Updates(map[string]interface{}{"failed_at": now, "failure_type": failureType, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&SubscriptionRenewalAction{}).
			Where("id = ? AND converted_at = 0", id).
			Update("status", "failed").Error
	})
}

func renewalCycleKey(subscriptionID int, expectedEndTime int64) string {
	return fmt.Sprintf("subscription:%d:end:%d", subscriptionID, expectedEndTime)
}

func upsertCompletedSubscriptionCycleTx(tx *gorm.DB, order *SubscriptionOrder, sub *UserSubscription) error {
	if order == nil || sub == nil || order.Status != common.TopUpStatusSuccess || sub.Source != "order" {
		return nil
	}
	now := common.GetTimestamp()
	if order.IsRenewal && order.RenewalBaseEndTime > 0 {
		previousOrder := SubscriptionOrder{}
		previousQuery := tx.Where("status = ? AND user_id = ? AND plan_id = ? AND complete_time < ? AND (trade_no = ? OR (is_renewal = ? AND renewal_subscription_id = ?))",
			common.TopUpStatusSuccess, sub.UserId, order.PlanId, order.CompleteTime, sub.OrderTradeNo, true, sub.Id).
			Order("complete_time desc, id desc").First(&previousOrder)
		previousBillingCycle, previousDurationMultiplier := SubscriptionBillingCycleMonthly, 1
		previousTradeNo := ""
		if previousQuery.Error == nil {
			previousBillingCycle = previousOrder.NormalizedBillingCycle()
			previousDurationMultiplier = previousOrder.NormalizedDurationMultiplier()
			previousTradeNo = previousOrder.TradeNo
		}
		previous := SubscriptionRenewalCycle{
			CycleKey: renewalCycleKey(sub.Id, order.RenewalBaseEndTime), SubscriptionId: sub.Id,
			UserId: sub.UserId, PlanId: order.PlanId, Source: "order",
			BillingCycle: previousBillingCycle, DurationMultiplier: previousDurationMultiplier, OrderTradeNo: previousTradeNo,
			ExpectedEndTime: order.RenewalBaseEndTime, CreatedAt: now, UpdatedAt: now,
		}
		if err := createRenewalCycleWithSequenceTx(tx, &previous); err != nil {
			return err
		}
		if err := tx.Model(&SubscriptionRenewalCycle{}).Where("cycle_key = ?", previous.CycleKey).Updates(map[string]interface{}{
			"renewed_at": order.CompleteTime, "renewal_trade_no": order.TradeNo,
			"renewal_money": order.Money, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&SubscriptionRenewalAction{}).Where("subscription_id = ? AND due_at = ?", sub.Id, order.RenewalBaseEndTime).Updates(map[string]interface{}{"status": "converted", "converted_at": order.CompleteTime, "renewal_trade_no": order.TradeNo, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	current := SubscriptionRenewalCycle{
		CycleKey: renewalCycleKey(sub.Id, sub.EndTime), SubscriptionId: sub.Id,
		UserId: sub.UserId, PlanId: order.PlanId, Source: "order", OrderTradeNo: order.TradeNo,
		BillingCycle: order.NormalizedBillingCycle(), DurationMultiplier: order.NormalizedDurationMultiplier(),
		ExpectedEndTime: sub.EndTime, CreatedAt: now, UpdatedAt: now,
	}
	return createRenewalCycleWithSequenceTx(tx, &current)
}

func createRenewalCycleWithSequenceTx(tx *gorm.DB, cycle *SubscriptionRenewalCycle) error {
	var existing SubscriptionRenewalCycle
	if err := tx.Where("cycle_key = ?", cycle.CycleKey).First(&existing).Error; err == nil {
		return nil
	} else if err != gorm.ErrRecordNotFound {
		return err
	}
	if cycle.CycleSequence <= 0 {
		var maxSequence int
		if err := tx.Model(&SubscriptionRenewalCycle{}).Where("subscription_id = ?", cycle.SubscriptionId).
			Select("COALESCE(MAX(cycle_sequence), 0)").Scan(&maxSequence).Error; err != nil {
			return err
		}
		cycle.CycleSequence = maxSequence + 1
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(cycle).Error
}

type SubscriptionRenewalBackfillPreview struct {
	FrozenCycles            int64   `json:"frozen_cycles"`
	ExpectedCycles          int64   `json:"expected_cycles"`
	SafeCandidates          int64   `json:"safe_candidates"`
	ExactOrderCandidates    int64   `json:"exact_order_candidates"`
	LegacyExpiredCandidates int64   `json:"legacy_expired_candidates"`
	ExistingCycleRepairs    int64   `json:"existing_cycle_repairs"`
	AmbiguousSubscriptions  int64   `json:"ambiguous_subscriptions"`
	MissingBaseEndTime      int64   `json:"missing_base_end_time"`
	BackfillCoverage        float64 `json:"backfill_coverage"`
}

type subscriptionRenewalBackfillPlan struct {
	Preview      SubscriptionRenewalBackfillPreview
	Cycles       []SubscriptionRenewalCycle
	NewCycleKeys map[string]struct{}
}

// PreviewSubscriptionRenewalBackfill is the read-only public seam for the
// production backfill gate. Execution consumes the same internal plan.
func PreviewSubscriptionRenewalBackfill() (SubscriptionRenewalBackfillPreview, error) {
	plan, err := buildSubscriptionRenewalBackfillPlan()
	if err != nil {
		return SubscriptionRenewalBackfillPreview{}, err
	}
	return plan.Preview, nil
}

func buildSubscriptionRenewalBackfillPlan() (*subscriptionRenewalBackfillPlan, error) {
	var subs []UserSubscription
	if err := DB.Where("source = ?", "order").Find(&subs).Error; err != nil {
		return nil, err
	}
	var existing []SubscriptionRenewalCycle
	if err := DB.Where("source = ?", "order").Find(&existing).Error; err != nil {
		return nil, err
	}
	existingKeys := make(map[string]struct{}, len(existing))
	existingBySubscription := make(map[int]int, len(existing))
	existingOrderCycles := make(map[string]struct{}, len(existing))
	for _, cycle := range existing {
		existingKeys[cycle.CycleKey] = struct{}{}
		existingBySubscription[cycle.SubscriptionId]++
		if cycle.OrderTradeNo != "" {
			existingOrderCycles[fmt.Sprintf("%d:%s", cycle.SubscriptionId, cycle.OrderTradeNo)] = struct{}{}
		}
	}
	plan := &subscriptionRenewalBackfillPlan{NewCycleKeys: make(map[string]struct{})}
	plan.Preview.FrozenCycles = int64(len(existing))
	plan.Preview.ExpectedCycles = int64(len(existing))

	var plans []SubscriptionPlan
	if err := DB.Find(&plans).Error; err != nil {
		return nil, err
	}
	plansByID := make(map[int]SubscriptionPlan, len(plans))
	for _, item := range plans {
		plansByID[item.Id] = item
	}
	tradeToSubscription := make(map[string]int, len(subs))
	validSubscriptions := make(map[int]struct{}, len(subs))
	for _, sub := range subs {
		validSubscriptions[sub.Id] = struct{}{}
		if sub.OrderTradeNo != "" {
			tradeToSubscription[sub.OrderTradeNo] = sub.Id
		}
	}
	var successfulOrders []SubscriptionOrder
	if err := DB.Where("status = ?", common.TopUpStatusSuccess).
		Order("complete_time asc, id asc").Find(&successfulOrders).Error; err != nil {
		return nil, err
	}
	ordersBySubscription := make(map[int][]SubscriptionOrder, len(subs))
	for _, order := range successfulOrders {
		subscriptionID := 0
		if order.IsRenewal {
			if _, ok := validSubscriptions[order.RenewalSubscriptionId]; ok {
				subscriptionID = order.RenewalSubscriptionId
			}
		} else if order.TradeNo != "" {
			subscriptionID = tradeToSubscription[order.TradeNo]
		}
		if subscriptionID > 0 {
			ordersBySubscription[subscriptionID] = append(ordersBySubscription[subscriptionID], order)
		}
	}

	for _, sub := range subs {
		orders := ordersBySubscription[sub.Id]
		if len(orders) == 0 {
			// Natural expiry preserves the paid boundary. Admin cancellation
			// rewrites end_time to the cancellation instant and is never guessed.
			if existingBySubscription[sub.Id] > 0 {
				continue
			}
			plan.Preview.ExpectedCycles++
			item, ok := plansByID[sub.PlanId]
			expectedMonthlyEnd := int64(0)
			if ok {
				expectedMonthlyEnd, _ = calcPlanEndTimeWithMultiplier(time.Unix(sub.StartTime, 0), &item, 1)
			}
			isExactLegacyMonthly := ok && sub.Status == "expired" && sub.StartTime > 0 &&
				item.DurationUnit == SubscriptionDurationMonth && item.DurationValue == 1 && expectedMonthlyEnd == sub.EndTime
			if !isExactLegacyMonthly {
				plan.Preview.AmbiguousSubscriptions++
				continue
			}
			cycle := SubscriptionRenewalCycle{
				CycleKey: renewalCycleKey(sub.Id, sub.EndTime), SubscriptionId: sub.Id, CycleSequence: 1,
				UserId: sub.UserId, PlanId: sub.PlanId, Source: "order", OrderTradeNo: sub.OrderTradeNo,
				BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1, ExpectedEndTime: sub.EndTime,
				CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
			}
			plan.Cycles = append(plan.Cycles, cycle)
			plan.NewCycleKeys[cycle.CycleKey] = struct{}{}
			plan.Preview.SafeCandidates++
			plan.Preview.LegacyExpiredCandidates++
			continue
		}

		sort.SliceStable(orders, func(i, j int) bool { return orders[i].CompleteTime < orders[j].CompleteTime })
		for i := range orders {
			order := &orders[i]
			if i+1 == len(orders) && sub.Status == "cancelled" {
				if _, frozen := existingOrderCycles[fmt.Sprintf("%d:%s", sub.Id, order.TradeNo)]; !frozen {
					plan.Preview.ExpectedCycles++
					plan.Preview.AmbiguousSubscriptions++
				}
				continue
			}
			expectedEnd := sub.EndTime
			if i+1 < len(orders) {
				if orders[i+1].RenewalBaseEndTime <= 0 {
					plan.Preview.ExpectedCycles++
					plan.Preview.MissingBaseEndTime++
					continue
				}
				expectedEnd = orders[i+1].RenewalBaseEndTime
			}
			if expectedEnd <= 0 {
				plan.Preview.ExpectedCycles++
				plan.Preview.AmbiguousSubscriptions++
				continue
			}
			cycle := SubscriptionRenewalCycle{
				CycleKey: renewalCycleKey(sub.Id, expectedEnd), SubscriptionId: sub.Id, UserId: sub.UserId,
				PlanId: order.PlanId, Source: "order", OrderTradeNo: order.TradeNo,
				BillingCycle: order.NormalizedBillingCycle(), DurationMultiplier: order.NormalizedDurationMultiplier(),
				CycleSequence: i + 1, ExpectedEndTime: expectedEnd, CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
			}
			if i+1 < len(orders) {
				cycle.RenewedAt, cycle.RenewalTradeNo, cycle.RenewalMoney = orders[i+1].CompleteTime, orders[i+1].TradeNo, orders[i+1].Money
			}
			plan.Cycles = append(plan.Cycles, cycle)
			if _, ok := existingKeys[cycle.CycleKey]; !ok {
				plan.NewCycleKeys[cycle.CycleKey] = struct{}{}
				plan.Preview.ExpectedCycles++
				plan.Preview.SafeCandidates++
				plan.Preview.ExactOrderCandidates++
			} else {
				plan.Preview.ExistingCycleRepairs++
			}
		}
	}
	plan.Preview.BackfillCoverage = businessRatio(plan.Preview.FrozenCycles, plan.Preview.ExpectedCycles)
	if plan.Preview.BackfillCoverage > 1 {
		plan.Preview.BackfillCoverage = 1
	}
	return plan, nil
}

// BackfillSubscriptionRenewalCycles rebuilds only boundaries proven by the
// preview plan. It is explicit and idempotent; startup never runs it.
func BackfillSubscriptionRenewalCycles() (int64, error) {
	plan, err := buildSubscriptionRenewalBackfillPlan()
	if err != nil {
		return 0, err
	}
	return executeSubscriptionRenewalBackfillPlan(plan)
}

// BackfillSubscriptionRenewalCyclesIfPreviewMatches is the production write
// gate: it refuses stale or unpreviewed candidate counts and executes exactly
// the already-built plan, so the write set cannot grow after confirmation.
func BackfillSubscriptionRenewalCyclesIfPreviewMatches(expectedSafeCandidates, expectedExistingRepairs int64) (int64, error) {
	plan, err := buildSubscriptionRenewalBackfillPlan()
	if err != nil {
		return 0, err
	}
	if plan.Preview.SafeCandidates != expectedSafeCandidates {
		return 0, fmt.Errorf("renewal backfill preview changed: expected %d safe candidates, now %d", expectedSafeCandidates, plan.Preview.SafeCandidates)
	}
	if plan.Preview.ExistingCycleRepairs != expectedExistingRepairs {
		return 0, fmt.Errorf("renewal backfill preview changed: expected %d existing repairs, now %d", expectedExistingRepairs, plan.Preview.ExistingCycleRepairs)
	}
	return executeSubscriptionRenewalBackfillPlan(plan)
}

func executeSubscriptionRenewalBackfillPlan(plan *subscriptionRenewalBackfillPlan) (int64, error) {
	if plan == nil {
		return 0, errors.New("nil subscription renewal backfill plan")
	}
	var created int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		for i := range plan.Cycles {
			cycle := &plan.Cycles[i]
			if _, isNew := plan.NewCycleKeys[cycle.CycleKey]; isNew {
				res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(cycle)
				if res.Error != nil {
					return res.Error
				}
				created += res.RowsAffected
			}
			if err := tx.Model(&SubscriptionRenewalCycle{}).Where("cycle_key = ?", cycle.CycleKey).Updates(map[string]interface{}{
				"user_id": cycle.UserId, "plan_id": cycle.PlanId, "source": cycle.Source,
				"order_trade_no": cycle.OrderTradeNo, "billing_cycle": cycle.BillingCycle,
				"duration_multiplier": cycle.DurationMultiplier, "cycle_sequence": cycle.CycleSequence,
				"updated_at": common.GetTimestamp(),
			}).Error; err != nil {
				return err
			}
			if cycle.RenewedAt > 0 {
				if err := tx.Model(&SubscriptionRenewalCycle{}).Where("cycle_key = ?", cycle.CycleKey).Updates(map[string]interface{}{
					"renewed_at": cycle.RenewedAt, "renewal_trade_no": cycle.RenewalTradeNo,
					"renewal_money": cycle.RenewalMoney, "updated_at": common.GetTimestamp(),
				}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return created, nil
}

type BusinessRenewalResponse struct {
	Range        BusinessDateRange          `json:"range"`
	Granularity  string                     `json:"granularity"`
	Metrics      BusinessRenewalMetrics     `json:"metrics"`
	Series       []BusinessRenewalPoint     `json:"series"`
	Plans        []BusinessRenewalPlan      `json:"plans"`
	DataQuality  BusinessRenewalDataQuality `json:"data_quality"`
	Actions      BusinessRenewalActions     `json:"actions"`
	CalculatedAt int64                      `json:"calculated_at"`
}

type BusinessRenewalActions struct {
	Created   int64 `json:"created"`
	Sent      int64 `json:"sent"`
	Failed    int64 `json:"failed"`
	Converted int64 `json:"converted"`
}
type BusinessRenewalMetrics struct {
	Eligible         int64   `json:"eligible"`
	RenewedD7        int64   `json:"renewed_d7"`
	RenewalRate      float64 `json:"renewal_rate"`
	FirstEligible    int64   `json:"first_eligible"`
	FirstRenewedD7   int64   `json:"first_renewed_d7"`
	FirstRenewalRate float64 `json:"first_renewal_rate"`
	OnTime           int64   `json:"on_time"`
	GracePeriod      int64   `json:"grace_period"`
	RenewalRevenue   float64 `json:"renewal_revenue"`
}
type BusinessRenewalPoint struct {
	WeekStart   string  `json:"week_start"`
	WeekEnd     string  `json:"week_end"`
	Eligible    int64   `json:"eligible"`
	RenewedD7   int64   `json:"renewed_d7"`
	RenewalRate float64 `json:"renewal_rate"`
}
type BusinessRenewalPlan struct {
	PlanId      int     `json:"plan_id"`
	PlanTitle   string  `json:"plan_title"`
	Eligible    int64   `json:"eligible"`
	RenewedD7   int64   `json:"renewed_d7"`
	RenewalRate float64 `json:"renewal_rate"`
}
type BusinessRenewalDataQuality struct {
	FrozenCycles           int64   `json:"frozen_cycles"`
	ExpectedCycles         int64   `json:"expected_cycles"`
	SafeBackfillCandidates int64   `json:"safe_backfill_candidates"`
	AmbiguousSubscriptions int64   `json:"ambiguous_subscriptions"`
	MissingBaseEndTime     int64   `json:"missing_base_end_time"`
	BackfillCoverage       float64 `json:"backfill_coverage"`
	MaturedMonthlyCycles   int64   `json:"matured_monthly_cycles"`
	ExcludedInternal       int64   `json:"excluded_internal"`
	ObservationAsOf        string  `json:"observation_as_of"`
	Definition             string  `json:"definition"`
	BackfillRequired       bool    `json:"backfill_required"`
}

type renewalCycleEvaluation struct {
	Eligible, RenewedD7, FirstRenewal, OnTime, WinBack bool
	ReasonCode                                         string
}

// ResolveBusinessRenewalDateRange resolves the cohort by expected expiry date.
// Presets end at the latest date whose full D+7 observation window closed by
// yesterday, so the displayed range always matches the metric denominator.
func ResolveBusinessRenewalDateRange(rangeKey, startText, endText string, loc *time.Location, now, earliest time.Time) (BusinessDateRange, error) {
	if loc == nil {
		loc = time.Local
	}
	localNow := now.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	matureEnd := today.AddDate(0, 0, -8)
	startDay := matureEnd
	endDay := matureEnd
	rangeKey = strings.TrimSpace(rangeKey)
	if rangeKey == "" {
		rangeKey = "90d"
	}
	switch rangeKey {
	case "30d":
		startDay = matureEnd.AddDate(0, 0, -29)
	case "90d":
		startDay = matureEnd.AddDate(0, 0, -89)
	case "180d":
		startDay = matureEnd.AddDate(0, 0, -179)
	case "ytd":
		startDay = time.Date(matureEnd.Year(), time.January, 1, 0, 0, 0, 0, loc)
	case "all":
		if !earliest.IsZero() {
			e := earliest.In(loc)
			startDay = time.Date(e.Year(), e.Month(), e.Day(), 0, 0, 0, 0, loc)
		}
	case "custom":
		var err error
		startDay, err = time.ParseInLocation("2006-01-02", strings.TrimSpace(startText), loc)
		if err != nil {
			return BusinessDateRange{}, fmt.Errorf("start 必须是 YYYY-MM-DD")
		}
		endDay, err = time.ParseInLocation("2006-01-02", strings.TrimSpace(endText), loc)
		if err != nil {
			return BusinessDateRange{}, fmt.Errorf("end 必须是 YYYY-MM-DD")
		}
		if endDay.After(matureEnd) {
			return BusinessDateRange{}, fmt.Errorf("结束日期不能晚于 %s，之后的到期周期尚未观察满 D+7", matureEnd.Format("2006-01-02"))
		}
	default:
		return BusinessDateRange{}, fmt.Errorf("不支持的续费到期批次范围")
	}
	if endDay.Before(startDay) {
		return BusinessDateRange{}, fmt.Errorf("结束日期不能早于开始日期")
	}
	return BusinessDateRange{
		StartDate:      startDay.Format("2006-01-02"),
		EndDate:        endDay.Format("2006-01-02"),
		StartTimestamp: startDay.Unix(),
		EndTimestamp:   endDay.AddDate(0, 0, 1).Add(-time.Second).Unix(),
		Timezone:       loc.String(),
	}, nil
}

func EarliestSubscriptionRenewalCycleTime(loc *time.Location) (time.Time, error) {
	var cycle SubscriptionRenewalCycle
	internal, err := businessInternalUserIDSet()
	if err != nil {
		return time.Time{}, err
	}
	query := DB.Select("expected_end_time").
		Where("expected_end_time > 0 AND source = ? AND billing_cycle = ? AND duration_multiplier = ?", "order", SubscriptionBillingCycleMonthly, 1).
		Order("expected_end_time asc").Limit(1)
	if len(internal) > 0 {
		query = query.Where("user_id NOT IN ?", businessUserIDSlice(internal))
	}
	err = query.Take(&cycle).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	if loc == nil {
		loc = time.Local
	}
	return time.Unix(cycle.ExpectedEndTime, 0).In(loc), nil
}

func evaluateRenewalCycle(c SubscriptionRenewalCycle, asOf int64, customerAccount bool, firstRenewal bool) renewalCycleEvaluation {
	r := renewalCycleEvaluation{FirstRenewal: firstRenewal}
	if !customerAccount {
		r.ReasonCode = "internal_account"
		return r
	}
	if c.Source != "order" {
		r.ReasonCode = "not_paid_order"
		return r
	}
	if c.BillingCycle != SubscriptionBillingCycleMonthly || c.DurationMultiplier != 1 {
		r.ReasonCode = "not_monthly_card"
		return r
	}
	if c.ExpectedEndTime+7*86400 > asOf {
		r.ReasonCode = "observation_incomplete"
		return r
	}
	r.Eligible = true
	if c.RenewedAt <= 0 || c.RenewedAt > c.ExpectedEndTime+7*86400 {
		r.ReasonCode = "renewed_after_window"
		return r
	}
	r.RenewedD7 = true
	if c.RenewedAt <= c.ExpectedEndTime {
		r.OnTime = true
		r.ReasonCode = "renewed_on_time"
	} else {
		r.WinBack = true
		r.ReasonCode = "renewed_in_grace"
	}
	return r
}

func BuildBusinessRenewalAnalytics(dateRange BusinessDateRange, loc *time.Location) (BusinessRenewalResponse, error) {
	return buildBusinessRenewalAnalyticsAt(dateRange, loc, time.Now())
}

func buildBusinessRenewalAnalyticsAt(dateRange BusinessDateRange, loc *time.Location, currentTime time.Time) (BusinessRenewalResponse, error) {
	if loc == nil {
		loc = time.Local
	}
	start, err := time.ParseInLocation("2006-01-02", dateRange.StartDate, loc)
	if err != nil {
		return BusinessRenewalResponse{}, err
	}
	end, err := time.ParseInLocation("2006-01-02", dateRange.EndDate, loc)
	if err != nil {
		return BusinessRenewalResponse{}, err
	}
	now := currentTime.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	observationDay := today.AddDate(0, 0, -1)
	cohortEnd := end
	if cohortEnd.After(observationDay) {
		cohortEnd = observationDay
	}
	asOf := businessEndOfDay(observationDay).Unix()
	internal, err := businessInternalUserIDSet()
	if err != nil {
		return BusinessRenewalResponse{}, err
	}
	var cycles []SubscriptionRenewalCycle
	if err := DB.Where("expected_end_time >= ? AND expected_end_time <= ? AND expected_end_time + ? <= ? AND source = ? AND billing_cycle = ? AND duration_multiplier = ?",
		start.Unix(), businessEndOfDay(cohortEnd).Unix(), int64(7*86400), asOf, "order", SubscriptionBillingCycleMonthly, 1).
		Order("expected_end_time asc").Find(&cycles).Error; err != nil {
		return BusinessRenewalResponse{}, err
	}
	backfillPreview, err := PreviewSubscriptionRenewalBackfill()
	if err != nil {
		return BusinessRenewalResponse{}, err
	}
	actions := BusinessRenewalActions{}
	actionBase := func() *gorm.DB {
		query := DB.Model(&SubscriptionRenewalAction{}).Where("due_at >= ? AND due_at <= ?", start.Unix(), businessEndOfDay(end).Unix())
		if len(internal) > 0 {
			ids := make([]int, 0, len(internal))
			for id := range internal {
				ids = append(ids, id)
			}
			query = query.Where("user_id NOT IN ?", ids)
		}
		return query
	}
	_ = actionBase().Count(&actions.Created).Error
	_ = actionBase().Where("sent_at > 0").Count(&actions.Sent).Error
	_ = actionBase().Where("failed_at > 0 AND sent_at = 0 AND converted_at = 0").Count(&actions.Failed).Error
	_ = actionBase().Where("converted_at > 0").Count(&actions.Converted).Error
	firstEndBySubscription := map[int]int64{}
	if len(cycles) > 0 {
		type firstCycleRow struct {
			SubscriptionId int
			FirstEnd       int64
		}
		var rows []firstCycleRow
		if err := DB.Model(&SubscriptionRenewalCycle{}).
			Select("subscription_id, MIN(expected_end_time) AS first_end").
			Where("source = ? AND billing_cycle = ? AND duration_multiplier = ?", "order", SubscriptionBillingCycleMonthly, 1).
			Group("subscription_id").Scan(&rows).Error; err != nil {
			return BusinessRenewalResponse{}, err
		}
		for _, row := range rows {
			firstEndBySubscription[row.SubscriptionId] = row.FirstEnd
		}
	}
	metrics := BusinessRenewalMetrics{}
	excluded := int64(0)
	planMap := map[int]*BusinessRenewalPlan{}
	periodMap := map[string]*BusinessRenewalPoint{}
	granularity := businessRenewalGranularity(start, end)
	for _, c := range cycles {
		_, isInternal := internal[c.UserId]
		isFirst := firstEndBySubscription[c.SubscriptionId] == c.ExpectedEndTime
		evaluation := evaluateRenewalCycle(c, asOf, !isInternal, isFirst)
		if isInternal {
			excluded++
			continue
		}
		metrics.Eligible++
		if isFirst {
			metrics.FirstEligible++
		}
		renewed := evaluation.RenewedD7
		if renewed {
			metrics.RenewedD7++
			metrics.RenewalRevenue += c.RenewalMoney
			if isFirst {
				metrics.FirstRenewedD7++
			}
			if c.RenewedAt <= c.ExpectedEndTime {
				metrics.OnTime++
			} else {
				metrics.GracePeriod++
			}
		}
		p := planMap[c.PlanId]
		if p == nil {
			p = &BusinessRenewalPlan{PlanId: c.PlanId}
			planMap[c.PlanId] = p
		}
		p.Eligible++
		if renewed {
			p.RenewedD7++
		}
		d := time.Unix(c.ExpectedEndTime, 0).In(loc)
		periodStart := d
		periodEnd := d
		if granularity == "month" {
			periodStart = time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, loc)
			periodEnd = periodStart.AddDate(0, 1, -1)
		} else {
			offset := (int(d.Weekday()) + 6) % 7
			periodStart = d.AddDate(0, 0, -offset)
			periodEnd = periodStart.AddDate(0, 0, 6)
		}
		key := periodStart.Format("2006-01-02")
		w := periodMap[key]
		if w == nil {
			displayStart := periodStart
			displayEnd := periodEnd
			if displayStart.Before(start) {
				displayStart = start
			}
			if displayEnd.After(end) {
				displayEnd = end
			}
			w = &BusinessRenewalPoint{WeekStart: displayStart.Format("2006-01-02"), WeekEnd: displayEnd.Format("2006-01-02")}
			periodMap[key] = w
		}
		w.Eligible++
		if renewed {
			w.RenewedD7++
		}
	}
	metrics.RenewalRate = businessRatio(metrics.RenewedD7, metrics.Eligible)
	metrics.FirstRenewalRate = businessRatio(metrics.FirstRenewedD7, metrics.FirstEligible)
	var plans []SubscriptionPlan
	_ = DB.Find(&plans).Error
	titles := map[int]string{}
	for _, p := range plans {
		titles[p.Id] = p.Title
	}
	planRows := make([]BusinessRenewalPlan, 0, len(planMap))
	for _, p := range planMap {
		p.PlanTitle = titles[p.PlanId]
		p.RenewalRate = businessRatio(p.RenewedD7, p.Eligible)
		planRows = append(planRows, *p)
	}
	sort.Slice(planRows, func(i, j int) bool { return planRows[i].Eligible > planRows[j].Eligible })
	keys := make([]string, 0, len(periodMap))
	for k := range periodMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	series := make([]BusinessRenewalPoint, 0, len(keys))
	for _, k := range keys {
		w := periodMap[k]
		w.RenewalRate = businessRatio(w.RenewedD7, w.Eligible)
		series = append(series, *w)
	}
	return BusinessRenewalResponse{Range: dateRange, Granularity: granularity, Metrics: metrics, Series: series, Plans: planRows, Actions: actions, DataQuality: BusinessRenewalDataQuality{FrozenCycles: backfillPreview.FrozenCycles, ExpectedCycles: backfillPreview.ExpectedCycles, SafeBackfillCandidates: backfillPreview.SafeCandidates, AmbiguousSubscriptions: backfillPreview.AmbiguousSubscriptions, MissingBaseEndTime: backfillPreview.MissingBaseEndTime, BackfillCoverage: backfillPreview.BackfillCoverage, MaturedMonthlyCycles: metrics.Eligible, ExcludedInternal: excluded, ObservationAsOf: observationDay.Format("2006-01-02"), Definition: "付费月卡到期后 7 天内完成续购；分母仅含已完整观察 D+7 的冻结周期", BackfillRequired: backfillPreview.SafeCandidates > 0}, CalculatedAt: common.GetTimestamp()}, nil
}

func businessRenewalGranularity(start, end time.Time) string {
	startUTC := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	endUTC := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
	rangeDays := int(endUTC.Sub(startUTC).Hours()/24) + 1
	if rangeDays > 120 {
		return "month"
	}
	return "week"
}

// subscriptionRenewalBackfillQuality reports how many paid cycles can be
// reconstructed exactly from persisted order boundaries. Missing historical
// renewal_base_end_time rows are excluded instead of being guessed from the
// mutable live subscription end time.
func subscriptionRenewalBackfillQuality() (int64, int64, error) {
	preview, err := PreviewSubscriptionRenewalBackfill()
	if err != nil {
		return 0, 0, err
	}
	return preview.ExpectedCycles, preview.MissingBaseEndTime, nil
}
