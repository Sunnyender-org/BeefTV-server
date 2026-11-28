package model

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

type renewalScenario struct {
	Name               string                  `json:"name"`
	AsOfDate           string                  `json:"as_of_date"`
	DueAt              string                  `json:"due_at"`
	CycleIndex         int                     `json:"cycle_index"`
	BillingCycle       string                  `json:"billing_cycle"`
	DurationMultiplier int                     `json:"duration_multiplier"`
	Source             string                  `json:"source"`
	CustomerAccount    bool                    `json:"customer_account"`
	RenewedAt          string                  `json:"renewed_at"`
	Expected           renewalScenarioExpected `json:"expected"`
}
type renewalScenarioExpected struct {
	Eligible     bool   `json:"eligible"`
	RenewedD7    bool   `json:"renewed_d7"`
	FirstRenewal bool   `json:"first_renewal"`
	OnTime       bool   `json:"on_time"`
	WinBack      bool   `json:"win_back"`
	ReasonCode   string `json:"reason_code"`
}

func TestRenewalScenarioContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/business_renewal_scenarios.json")
	require.NoError(t, err)
	var cases []renewalScenario
	require.NoError(t, common.Unmarshal(raw, &cases))
	require.Len(t, cases, 7)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			due, err := time.Parse(time.RFC3339, tc.DueAt)
			require.NoError(t, err)
			asOf, err := time.ParseInLocation("2006-01-02 15:04:05", tc.AsOfDate+" 23:59:59", due.Location())
			require.NoError(t, err)
			cycle := SubscriptionRenewalCycle{CycleSequence: tc.CycleIndex, BillingCycle: tc.BillingCycle, DurationMultiplier: tc.DurationMultiplier, Source: tc.Source, ExpectedEndTime: due.Unix()}
			if tc.RenewedAt != "" {
				renewed, err := time.Parse(time.RFC3339, tc.RenewedAt)
				require.NoError(t, err)
				cycle.RenewedAt = renewed.Unix()
			}
			got := evaluateRenewalCycle(cycle, asOf.Unix(), tc.CustomerAccount, tc.Expected.FirstRenewal)
			require.Equal(t, tc.Expected.Eligible, got.Eligible)
			require.Equal(t, tc.Expected.RenewedD7, got.RenewedD7)
			require.Equal(t, tc.Expected.FirstRenewal, got.FirstRenewal)
			require.Equal(t, tc.Expected.OnTime, got.OnTime)
			require.Equal(t, tc.Expected.WinBack, got.WinBack)
			require.Equal(t, tc.Expected.ReasonCode, got.ReasonCode)
		})
	}
}

func TestResolveBusinessRenewalDateRangeUsesMatureDueCohorts(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	now := time.Date(2026, 7, 18, 12, 0, 0, 0, loc)

	range90, err := ResolveBusinessRenewalDateRange("90d", "", "", loc, now, time.Time{})
	require.NoError(t, err)
	require.Equal(t, "2026-04-12", range90.StartDate)
	require.Equal(t, "2026-07-10", range90.EndDate)

	custom, err := ResolveBusinessRenewalDateRange("custom", "2026-06-01", "2026-07-10", loc, now, time.Time{})
	require.NoError(t, err)
	require.Equal(t, "2026-06-01", custom.StartDate)
	require.Equal(t, "2026-07-10", custom.EndDate)

	_, err = ResolveBusinessRenewalDateRange("custom", "2026-06-01", "2026-07-18", loc, now, time.Time{})
	require.ErrorContains(t, err, "尚未观察满 D+7")

	presets := map[string][2]string{
		"30d":  {"2026-06-11", "2026-07-10"},
		"180d": {"2026-01-12", "2026-07-10"},
		"ytd":  {"2026-01-01", "2026-07-10"},
	}
	for key, want := range presets {
		got, err := ResolveBusinessRenewalDateRange(key, "", "", loc, now, time.Time{})
		require.NoError(t, err)
		require.Equal(t, want[0], got.StartDate)
		require.Equal(t, want[1], got.EndDate)
	}

	all, err := ResolveBusinessRenewalDateRange("all", "", "", loc, now, time.Date(2025, 11, 3, 20, 0, 0, 0, loc))
	require.NoError(t, err)
	require.Equal(t, "2025-11-03", all.StartDate)
	require.Equal(t, "2026-07-10", all.EndDate)
}

func TestEarliestSubscriptionRenewalCycleTimeUsesEligibleMonthlyPaidCycle(t *testing.T) {
	truncateTables(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	quarterlyDue := time.Date(2025, 1, 2, 12, 0, 0, 0, loc)
	internalDue := time.Date(2025, 2, 3, 12, 0, 0, 0, loc)
	monthlyDue := time.Date(2025, 3, 4, 12, 0, 0, 0, loc)
	cycles := []SubscriptionRenewalCycle{
		{CycleKey: "earliest-quarterly", UserId: 3, Source: "order", BillingCycle: "quarterly", DurationMultiplier: 3, ExpectedEndTime: quarterlyDue.Unix()},
		{CycleKey: "earliest-internal", UserId: 1, Source: "order", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: internalDue.Unix()},
		{CycleKey: "earliest-monthly", UserId: 3, Source: "order", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: monthlyDue.Unix()},
	}
	require.NoError(t, DB.Create(&cycles).Error)
	earliest, err := EarliestSubscriptionRenewalCycleTime(loc)
	require.NoError(t, err)
	require.Equal(t, "2025-03-04", earliest.Format("2006-01-02"))
}

func TestBusinessRenewalGranularityBoundary(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	require.Equal(t, "week", businessRenewalGranularity(start, start.AddDate(0, 0, 119)))
	require.Equal(t, "month", businessRenewalGranularity(start, start.AddDate(0, 0, 120)))
}

func TestBackfillSubscriptionRenewalCyclesIsIdempotent(t *testing.T) {
	truncateTables(t)
	plan := SubscriptionPlan{Title: "月卡", PriceAmount: 10, DurationValue: 1, DurationUnit: "month", Enabled: true}
	require.NoError(t, DB.Create(&plan).Error)
	user := User{Username: "renewal-case", Role: common.RoleCommonUser}
	require.NoError(t, DB.Create(&user).Error)
	sub := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "new-1", StartTime: 100, EndTime: 300, Status: "active"}
	require.NoError(t, DB.Create(&sub).Error)
	orders := []SubscriptionOrder{{UserId: user.Id, PlanId: plan.Id, TradeNo: "new-1", Status: common.TopUpStatusSuccess, CompleteTime: 100, BillingCycle: "monthly", DurationMultiplier: 1}, {UserId: user.Id, PlanId: plan.Id, TradeNo: "renew-1", Status: common.TopUpStatusSuccess, CompleteTime: 190, IsRenewal: true, RenewalSubscriptionId: sub.Id, RenewalBaseEndTime: 200, BillingCycle: "monthly", DurationMultiplier: 1, Money: 10}}
	for i := range orders {
		require.NoError(t, DB.Create(&orders[i]).Error)
	}
	created, err := BackfillSubscriptionRenewalCycles()
	require.NoError(t, err)
	require.Equal(t, int64(2), created)
	created, err = BackfillSubscriptionRenewalCycles()
	require.NoError(t, err)
	require.Zero(t, created)
}

func TestPreviewSubscriptionRenewalBackfillSeparatesSafeLegacyFromAmbiguousRows(t *testing.T) {
	truncateTables(t)
	plan := SubscriptionPlan{Title: "月卡", PriceAmount: 10, DurationValue: 1, DurationUnit: SubscriptionDurationMonth, Enabled: true}
	require.NoError(t, DB.Create(&plan).Error)
	user := User{Username: "renewal-preview", AffCode: "renewal-preview-code", Role: common.RoleCommonUser}
	require.NoError(t, DB.Create(&user).Error)
	monthlyStart := time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC).Unix()
	monthlyEnd := time.Date(2026, time.February, 15, 12, 0, 0, 0, time.UTC).Unix()
	quarterlyEnd := time.Date(2026, time.April, 15, 12, 0, 0, 0, time.UTC).Unix()

	matched := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "preview-matched", StartTime: 100, EndTime: 200, Status: "active"}
	expired := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "preview-expired", StartTime: monthlyStart, EndTime: monthlyEnd, Status: "expired"}
	quarterly := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "preview-quarterly", StartTime: monthlyStart, EndTime: quarterlyEnd, Status: "expired"}
	cancelled := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "preview-cancelled", StartTime: 300, EndTime: 350, Status: "cancelled"}
	active := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "preview-active", StartTime: 400, EndTime: 500, Status: "active"}
	for _, sub := range []*UserSubscription{&matched, &expired, &quarterly, &cancelled, &active} {
		require.NoError(t, DB.Create(sub).Error)
	}
	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId: user.Id, PlanId: plan.Id, TradeNo: matched.OrderTradeNo,
		Status: common.TopUpStatusSuccess, CompleteTime: matched.StartTime,
		BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1,
	}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId: user.Id, PlanId: plan.Id, TradeNo: cancelled.OrderTradeNo,
		Status: common.TopUpStatusSuccess, CompleteTime: cancelled.StartTime,
		BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1,
	}).Error)

	preview, err := PreviewSubscriptionRenewalBackfill()
	require.NoError(t, err)
	require.Equal(t, int64(0), preview.FrozenCycles)
	require.Equal(t, int64(5), preview.ExpectedCycles)
	require.Equal(t, int64(2), preview.SafeCandidates)
	require.Equal(t, int64(1), preview.ExactOrderCandidates)
	require.Equal(t, int64(1), preview.LegacyExpiredCandidates)
	require.Equal(t, int64(3), preview.AmbiguousSubscriptions)
	require.Zero(t, preview.BackfillCoverage)

	var before int64
	require.NoError(t, DB.Model(&SubscriptionRenewalCycle{}).Count(&before).Error)
	require.Zero(t, before, "preview must be read-only")

	created, err := BackfillSubscriptionRenewalCyclesIfPreviewMatches(1, preview.ExistingCycleRepairs)
	require.ErrorContains(t, err, "preview changed")
	require.Zero(t, created)
	require.NoError(t, DB.Model(&SubscriptionRenewalCycle{}).Count(&before).Error)
	require.Zero(t, before, "stale preview must not write")

	created, err = BackfillSubscriptionRenewalCyclesIfPreviewMatches(preview.SafeCandidates, preview.ExistingCycleRepairs)
	require.NoError(t, err)
	require.Equal(t, int64(2), created)
	var ambiguousCycles int64
	require.NoError(t, DB.Model(&SubscriptionRenewalCycle{}).
		Where("subscription_id IN ?", []int{quarterly.Id, cancelled.Id, active.Id}).Count(&ambiguousCycles).Error)
	require.Zero(t, ambiguousCycles)

	after, err := PreviewSubscriptionRenewalBackfill()
	require.NoError(t, err)
	require.Equal(t, int64(2), after.FrozenCycles)
	require.Equal(t, int64(5), after.ExpectedCycles)
	require.Zero(t, after.SafeCandidates)
	require.Equal(t, int64(3), after.AmbiguousSubscriptions)
	require.Equal(t, 0.4, after.BackfillCoverage)
}

func TestBackfillCancelledRenewalKeepsExactPriorCycleAndExcludesRewrittenLastBoundary(t *testing.T) {
	truncateTables(t)
	plan := SubscriptionPlan{Title: "月卡", PriceAmount: 10, DurationValue: 1, DurationUnit: SubscriptionDurationMonth, Enabled: true}
	require.NoError(t, DB.Create(&plan).Error)
	user := User{Username: "cancelled-renewal", AffCode: "cancelled-renewal-code", Role: common.RoleCommonUser}
	require.NoError(t, DB.Create(&user).Error)
	sub := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "cancelled-new", StartTime: 100, EndTime: 250, Status: "cancelled"}
	require.NoError(t, DB.Create(&sub).Error)
	orders := []SubscriptionOrder{
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "cancelled-new", Status: common.TopUpStatusSuccess, CompleteTime: 100, BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1},
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "cancelled-renew", Status: common.TopUpStatusSuccess, CompleteTime: 190, IsRenewal: true, RenewalSubscriptionId: sub.Id, RenewalBaseEndTime: 200, BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1},
	}
	for i := range orders {
		require.NoError(t, DB.Create(&orders[i]).Error)
	}
	preview, err := PreviewSubscriptionRenewalBackfill()
	require.NoError(t, err)
	require.Equal(t, int64(1), preview.SafeCandidates)
	require.Equal(t, int64(1), preview.AmbiguousSubscriptions)
	created, err := BackfillSubscriptionRenewalCyclesIfPreviewMatches(preview.SafeCandidates, preview.ExistingCycleRepairs)
	require.NoError(t, err)
	require.Equal(t, int64(1), created)
	var cycles []SubscriptionRenewalCycle
	require.NoError(t, DB.Where("subscription_id = ?", sub.Id).Find(&cycles).Error)
	require.Len(t, cycles, 1)
	require.Equal(t, int64(200), cycles[0].ExpectedEndTime)
}

func TestBackfillReordersExistingLiveCycleWithoutLosingHistory(t *testing.T) {
	truncateTables(t)
	plan := SubscriptionPlan{Title: "月卡", PriceAmount: 10, DurationValue: 1, DurationUnit: "month", Enabled: true}
	require.NoError(t, DB.Create(&plan).Error)
	user := User{Username: "late-backfill", Role: common.RoleCommonUser}
	require.NoError(t, DB.Create(&user).Error)
	sub := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "new-late", StartTime: 100, EndTime: 400, Status: "active"}
	require.NoError(t, DB.Create(&sub).Error)
	orders := []SubscriptionOrder{
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "new-late", Status: common.TopUpStatusSuccess, CompleteTime: 100, BillingCycle: "monthly", DurationMultiplier: 1},
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "renew-late-1", Status: common.TopUpStatusSuccess, CompleteTime: 190, IsRenewal: true, RenewalSubscriptionId: sub.Id, RenewalBaseEndTime: 200, BillingCycle: "monthly", DurationMultiplier: 1},
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "renew-late-2", Status: common.TopUpStatusSuccess, CompleteTime: 290, IsRenewal: true, RenewalSubscriptionId: sub.Id, RenewalBaseEndTime: 300, BillingCycle: "monthly", DurationMultiplier: 1},
	}
	for i := range orders {
		require.NoError(t, DB.Create(&orders[i]).Error)
	}
	require.NoError(t, DB.Create(&SubscriptionRenewalCycle{CycleKey: renewalCycleKey(sub.Id, 400), SubscriptionId: sub.Id, CycleSequence: 1, UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "renew-late-2", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: 400}).Error)
	created, err := BackfillSubscriptionRenewalCycles()
	require.NoError(t, err)
	require.Equal(t, int64(2), created)
	var cycles []SubscriptionRenewalCycle
	require.NoError(t, DB.Where("subscription_id = ?", sub.Id).Order("expected_end_time asc").Find(&cycles).Error)
	require.Len(t, cycles, 3)
	for i := range cycles {
		require.Equal(t, i+1, cycles[i].CycleSequence)
	}
}

func TestBuildBusinessRenewalAnalyticsUsesMaturedFrozenCycles(t *testing.T) {
	truncateTables(t)
	for i := 0; i < 2; i++ {
		require.NoError(t, DB.Create(&User{Username: fmt.Sprintf("reserved-%d", i), AffCode: fmt.Sprintf("reserved-code-%d", i), Role: common.RoleCommonUser}).Error)
	}
	customer := User{Username: "renewal-customer", AffCode: "renewal-customer-code", Role: common.RoleCommonUser}
	require.NoError(t, DB.Create(&customer).Error)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	due1, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-06-05 23:59:59", loc)
	due2, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-06-12 23:59:59", loc)
	due3, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-06-29 23:59:59", loc)
	cycles := []SubscriptionRenewalCycle{
		{CycleKey: "metric-partial-month", SubscriptionId: 104, CycleSequence: 1, UserId: customer.Id, PlanId: 1, Source: "order", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: time.Date(2026, 1, 15, 23, 59, 59, 0, loc).Unix()},
		{CycleKey: "metric-1", SubscriptionId: 101, CycleSequence: 1, UserId: customer.Id, PlanId: 1, Source: "order", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: due1.Unix(), RenewedAt: due1.Add(-time.Hour).Unix(), RenewalMoney: 10},
		{CycleKey: "metric-2", SubscriptionId: 101, CycleSequence: 2, UserId: customer.Id, PlanId: 1, Source: "order", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: due2.Unix(), RenewedAt: due2.Add(48 * time.Hour).Unix(), RenewalMoney: 10},
		{CycleKey: "metric-historical-end", SubscriptionId: 103, CycleSequence: 1, UserId: customer.Id, PlanId: 1, Source: "order", BillingCycle: "monthly", DurationMultiplier: 1, ExpectedEndTime: due3.Unix(), RenewedAt: due3.Add(48 * time.Hour).Unix(), RenewalMoney: 10},
		{CycleKey: "metric-quarterly", SubscriptionId: 102, CycleSequence: 1, UserId: customer.Id, PlanId: 1, Source: "order", BillingCycle: "quarterly", DurationMultiplier: 3, ExpectedEndTime: due1.Unix(), RenewedAt: due1.Unix()},
	}
	for i := range cycles {
		require.NoError(t, DB.Create(&cycles[i]).Error)
	}
	require.NoError(t, DB.Create(&SubscriptionRenewalAction{ActionKey: "metric-action", SubscriptionId: 101, UserId: customer.Id, PlanId: 1, DueAt: due2.Unix(), Channel: "email", CampaignKey: "subscription_expiry_v1", Status: "converted", ClaimedAt: due2.Add(-72 * time.Hour).Unix(), FailedAt: due2.Add(-48 * time.Hour).Unix(), ConvertedAt: due2.Add(48 * time.Hour).Unix()}).Error)
	result, err := buildBusinessRenewalAnalyticsAt(BusinessDateRange{StartDate: "2026-06-01", EndDate: "2026-06-30", Timezone: "Asia/Shanghai"}, loc, time.Date(2026, 7, 18, 12, 0, 0, 0, loc))
	require.NoError(t, err)
	require.Equal(t, "week", result.Granularity)
	require.Equal(t, int64(3), result.Metrics.Eligible)
	require.Equal(t, int64(3), result.Metrics.RenewedD7)
	require.Equal(t, int64(2), result.Metrics.FirstEligible)
	require.Equal(t, int64(1), result.Metrics.OnTime)
	require.Equal(t, int64(2), result.Metrics.GracePeriod)
	require.Equal(t, "2026-07-17", result.DataQuality.ObservationAsOf)
	require.Equal(t, int64(1), result.Actions.Created)
	require.Equal(t, int64(1), result.Actions.Converted)
	require.Zero(t, result.Actions.Failed)

	longRange, err := buildBusinessRenewalAnalyticsAt(BusinessDateRange{StartDate: "2026-01-12", EndDate: "2026-07-10", Timezone: "Asia/Shanghai"}, loc, time.Date(2026, 7, 18, 12, 0, 0, 0, loc))
	require.NoError(t, err)
	require.Equal(t, "month", longRange.Granularity)
	require.NotEmpty(t, longRange.Series)
	require.Equal(t, "2026-01-12", longRange.Series[0].WeekStart)
	require.Equal(t, "2026-01-31", longRange.Series[0].WeekEnd)
}

func TestBackfillExcludesMissingRenewalBaseFromFormalHistory(t *testing.T) {
	truncateTables(t)
	plan := SubscriptionPlan{Title: "月卡", PriceAmount: 10, DurationValue: 1, DurationUnit: "month", Enabled: true}
	require.NoError(t, DB.Create(&plan).Error)
	user := User{Username: "missing-base", AffCode: "missing-base-code", Role: common.RoleCommonUser}
	require.NoError(t, DB.Create(&user).Error)
	sub := UserSubscription{UserId: user.Id, PlanId: plan.Id, Source: "order", OrderTradeNo: "missing-new", StartTime: 100, EndTime: 300, Status: "active"}
	require.NoError(t, DB.Create(&sub).Error)
	orders := []SubscriptionOrder{
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "missing-new", Status: common.TopUpStatusSuccess, CompleteTime: 100, BillingCycle: "monthly", DurationMultiplier: 1},
		{UserId: user.Id, PlanId: plan.Id, TradeNo: "missing-renew", Status: common.TopUpStatusSuccess, CompleteTime: 190, IsRenewal: true, RenewalSubscriptionId: sub.Id, RenewalBaseEndTime: 0, BillingCycle: "monthly", DurationMultiplier: 1},
	}
	for i := range orders {
		require.NoError(t, DB.Create(&orders[i]).Error)
	}
	created, err := BackfillSubscriptionRenewalCycles()
	require.NoError(t, err)
	require.Equal(t, int64(1), created)
	expected, missing, err := subscriptionRenewalBackfillQuality()
	require.NoError(t, err)
	require.Equal(t, int64(2), expected)
	require.Equal(t, int64(1), missing)
}

func TestCompleteSubscriptionOrderFreezesCycleAndConvertsReminder(t *testing.T) {
	truncateTables(t)
	user := User{Username: "webhook-cycle", AffCode: "webhook-cycle-code", Role: common.RoleCommonUser, Status: 1}
	require.NoError(t, DB.Create(&user).Error)
	plan := SubscriptionPlan{Title: "精选会员", PriceAmount: 10, Currency: "CNY", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, Enabled: true, TotalAmount: 10}
	require.NoError(t, DB.Create(&plan).Error)
	initial := SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, Money: 10, TradeNo: "webhook-new", PaymentMethod: "test", Status: common.TopUpStatusPending, BillingCycle: "monthly", DurationMultiplier: 1, AppliedDiscount: 1}
	require.NoError(t, DB.Create(&initial).Error)
	require.NoError(t, CompleteSubscriptionOrder(initial.TradeNo, "test"))
	var sub UserSubscription
	require.NoError(t, DB.Where("order_trade_no = ?", initial.TradeNo).First(&sub).Error)
	firstEnd := sub.EndTime
	action := SubscriptionRenewalAction{ActionKey: fmt.Sprintf("expiry:v1:%d:%d", sub.Id, firstEnd), SubscriptionId: sub.Id, UserId: user.Id, PlanId: plan.Id, DueAt: firstEnd, Channel: "email", CampaignKey: "subscription_expiry_v1", Status: "sent", ClaimedAt: common.GetTimestamp(), SentAt: common.GetTimestamp()}
	require.NoError(t, DB.Create(&action).Error)
	renewal := SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, Money: 10, TradeNo: "webhook-renew", PaymentMethod: "test", Status: common.TopUpStatusPending, BillingCycle: "monthly", DurationMultiplier: 1, AppliedDiscount: 1, IsRenewal: true, RenewalSubscriptionId: sub.Id, RenewalBaseEndTime: firstEnd}
	require.NoError(t, DB.Create(&renewal).Error)
	require.NoError(t, CompleteSubscriptionOrder(renewal.TradeNo, "test"))
	var cycles []SubscriptionRenewalCycle
	require.NoError(t, DB.Where("subscription_id = ?", sub.Id).Order("expected_end_time asc").Find(&cycles).Error)
	require.Len(t, cycles, 2)
	require.Equal(t, renewal.TradeNo, cycles[0].RenewalTradeNo)
	require.NotZero(t, cycles[0].RenewedAt)
	require.Greater(t, cycles[1].ExpectedEndTime, cycles[0].ExpectedEndTime)
	var converted SubscriptionRenewalAction
	require.NoError(t, DB.First(&converted, action.Id).Error)
	require.Equal(t, "converted", converted.Status)
	require.Equal(t, renewal.TradeNo, converted.RenewalTradeNo)
}

func TestClaimSubscriptionExpiryReminderCreatesOneDurableAction(t *testing.T) {
	truncateTables(t)
	sub := UserSubscription{UserId: 9, PlanId: 3, Source: "order", EndTime: 2000, Status: "active"}
	require.NoError(t, DB.Create(&sub).Error)
	action, claimed, err := ClaimSubscriptionExpiryReminder(&sub, 1000)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, sub.Id, action.SubscriptionId)
	require.Equal(t, "claimed", action.Status)
	_, claimed, err = ClaimSubscriptionExpiryReminder(&sub, 1001)
	require.NoError(t, err)
	require.False(t, claimed)
	var count int64
	require.NoError(t, DB.Model(&SubscriptionRenewalAction{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
	require.NoError(t, MarkSubscriptionRenewalActionSent(action.Id))
	var stored SubscriptionRenewalAction
	require.NoError(t, DB.First(&stored, action.Id).Error)
	require.Equal(t, "sent", stored.Status)
	require.NotZero(t, stored.SentAt)
}

func TestRenewalActionDeliveryCallbackDoesNotOverwriteConversion(t *testing.T) {
	truncateTables(t)
	action := SubscriptionRenewalAction{ActionKey: "expiry:v1:1:2000", SubscriptionId: 1, UserId: 9, PlanId: 3, DueAt: 2000, Channel: "email", CampaignKey: "subscription_expiry_v1", Status: "converted", ClaimedAt: 1000, ConvertedAt: 1100, RenewalTradeNo: "renew-1", CreatedAt: 1000, UpdatedAt: 1100}
	require.NoError(t, DB.Create(&action).Error)
	require.NoError(t, MarkSubscriptionRenewalActionSent(action.Id))
	require.NoError(t, MarkSubscriptionRenewalActionFailed(action.Id, "smtpError"))
	var stored SubscriptionRenewalAction
	require.NoError(t, DB.First(&stored, action.Id).Error)
	require.Equal(t, "converted", stored.Status)
	require.NotZero(t, stored.SentAt)
	require.NotZero(t, stored.FailedAt)
}
