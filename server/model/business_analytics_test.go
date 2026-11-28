package model

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestRecordAnalyticsEventCanonicalizesOversizedIdentityDeterministically(t *testing.T) {
	truncateTables(t)

	longID := "session:" + strings.Repeat("very-long-path-segment/", 12)
	first := &AnalyticsEvent{EventID: longID, EventType: AnalyticsEventPageView}
	second := &AnalyticsEvent{EventID: longID, EventType: AnalyticsEventPageView}
	different := &AnalyticsEvent{EventID: longID + "different", EventType: AnalyticsEventPageView}

	require.NoError(t, RecordAnalyticsEvent(first))
	require.NoError(t, RecordAnalyticsEvent(second))
	require.NoError(t, RecordAnalyticsEvent(different))
	require.LessOrEqual(t, utf8.RuneCountInString(first.EventID), 128)
	require.Equal(t, first.EventID, second.EventID)
	require.NotEqual(t, first.EventID, different.EventID)
	require.True(t, strings.HasPrefix(first.EventID, "sha256:v1:"))
	require.Equal(t, "sha256:v1:7182d3bdf9ac8387e2d5e99347b8894665f1c1e35b15d1d92cba237461b0539e", first.EventID)

	var count int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestCanonicalAnalyticsIdentityUsesDatabaseByteLimit(t *testing.T) {
	value := strings.Repeat("界", 50)
	require.Equal(t, 50, utf8.RuneCountInString(value))
	require.Equal(t, 150, len(value))
	require.Equal(
		t,
		"sha256:v1:67c3ed50731b235dd6c2f0bfc33ce6c31936ea6a801ddf5540e62181765e1d92",
		canonicalAnalyticsIdentity(value, 128),
	)
}

func TestRecordAnalyticsEventBoundsEveryDatabaseLimitedField(t *testing.T) {
	truncateTables(t)

	event := &AnalyticsEvent{
		EventID:      "bounded-fields",
		EventType:    AnalyticsEventPageView,
		EventKey:     strings.Repeat("键", 160),
		EventLabel:   strings.Repeat("标签", 100),
		VisitorID:    strings.Repeat("visitor", 30),
		SessionID:    strings.Repeat("session", 30),
		Source:       strings.Repeat("source", 30),
		Medium:       strings.Repeat("medium", 30),
		Campaign:     strings.Repeat("campaign", 30),
		AdID:         strings.Repeat("ad", 80),
		Path:         "/" + strings.Repeat("路径/", 220),
		Referrer:     "https://example.com/" + strings.Repeat("来源/", 220),
		OrderType:    strings.Repeat("order", 10),
		OrderID:      strings.Repeat("order-id", 20),
		MetadataText: strings.Repeat("元", 9000),
	}

	require.NoError(t, RecordAnalyticsEvent(event))
	require.LessOrEqual(t, utf8.RuneCountInString(event.EventKey), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.EventLabel), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.VisitorID), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.SessionID), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.Source), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.Medium), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.Campaign), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.AdID), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(event.Path), 512)
	require.LessOrEqual(t, utf8.RuneCountInString(event.Referrer), 512)
	require.LessOrEqual(t, utf8.RuneCountInString(event.OrderType), 32)
	require.LessOrEqual(t, utf8.RuneCountInString(event.OrderID), 128)
	require.LessOrEqual(t, len(event.MetadataText), 8192)
}

func TestBuildBusinessSummaryAggregatesDailyRevenueUsageAndCosts(t *testing.T) {
	truncateTables(t)
	prevQuotaPerUnit := common.QuotaPerUnit
	prevExchangeRate := operation_setting.USDExchangeRate
	common.QuotaPerUnit = 100
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		common.QuotaPerUnit = prevQuotaPerUnit
		operation_setting.USDExchangeRate = prevExchangeRate
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 6, 28, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)

	userA := &User{Id: 10001, Username: "biz-a", Password: "x", AffCode: "biz-a"}
	userB := &User{Id: 10002, Username: "biz-b", Password: "x", AffCode: "biz-b"}
	require.NoError(t, DB.Create(userA).Error)
	require.NoError(t, DB.Create(userB).Error)
	require.NoError(t, LOG_DB.Create(&Log{UserId: userA.Id, Type: LogTypeConsume, CreatedAt: start.Add(2 * time.Hour).Unix(), ModelName: "gpt-5.5", ChannelId: 101, Quota: 600, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"})}).Error)
	require.NoError(t, LOG_DB.Create(&Log{UserId: userB.Id, Type: LogTypeConsume, CreatedAt: start.Add(3 * time.Hour).Unix(), ModelName: "gpt-5.4", ChannelId: 102, Quota: 400, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "subscription", "subscription_consumed": 400})}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: userA.Id, TradeNo: "biz-cny", PaymentMethod: "alipay", Money: 70, Amount: 70, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: userA.Id, TradeNo: "biz-usd", PaymentMethod: "stripe", Money: 10, Amount: 10, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: userB.Id, PlanId: 1, TradeNo: "biz-sub-cny", PaymentMethod: "alipay", Money: 30, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix(), AppliedDiscount: 1, BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: userB.Id, PlanId: 1, TradeNo: "biz-sub-usd", PaymentMethod: "infini", Money: 2, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix(), AppliedDiscount: 1, BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1}).Error)
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-06-28", Category: "channel", Source: "ad-a", AmountCNY: 20, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-06-28", Category: "manual", Source: "cash", AmountCNY: 15, Direction: BusinessCostDirectionExpense, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-06-28", Category: "manual", Source: "cash", AmountCNY: 50, Direction: BusinessCostDirectionIncome, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-06-28", Category: "channel", Source: "ad-a", AmountCNY: 999, Status: BusinessCostStatusPending}))

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate:      "2026-06-28",
		EndDate:        "2026-06-28",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	require.InDelta(t, 234, resp.Totals.RevenueCNYEquivalent, 0.000001)
	require.InDelta(t, 35, resp.Totals.CostCNY, 0.000001)
	require.InDelta(t, 199, resp.Totals.GrossProfitCNY, 0.000001)
	require.InDelta(t, 50, resp.Totals.ManualIncomeCNY, 0.000001)
	require.EqualValues(t, 4, resp.Totals.TotalOrders)
	require.EqualValues(t, 1000, resp.Totals.ConsumedQuota)
	require.EqualValues(t, 400, resp.Totals.SubscriptionQuota)
	require.EqualValues(t, 600, resp.Totals.WalletQuota)
	require.EqualValues(t, 0, resp.Totals.UnclassifiedQuota)
	require.EqualValues(t, 0, resp.Totals.InternalQuota)
	require.EqualValues(t, 400, resp.Series[0].SubscriptionQuota)
	require.EqualValues(t, 600, resp.Series[0].WalletQuota)
	require.InDelta(t, 10, *resp.Totals.ConsumedUSDEquivalent, 0.000001)
	require.EqualValues(t, 2, resp.Totals.RequestCount)
	require.EqualValues(t, 2, resp.Totals.CustomerRequestCount)
	require.EqualValues(t, 0, resp.Totals.InternalRequestCount)
	require.EqualValues(t, 2, resp.Totals.ActiveAPIUsers)
	require.EqualValues(t, 0, resp.Totals.InternalActiveAPIUsers)
	require.NotEmpty(t, resp.Breakdowns.Models)
	require.NotEmpty(t, resp.Breakdowns.PaymentMethods)
	require.NotEmpty(t, resp.Breakdowns.Costs)
	require.True(t, resp.DataQuality.CostAvailable)
}

func TestBuildBusinessSummaryIncludesAffiliateWithdrawalsOnceByShanghaiDay(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 100
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 23, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)

	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{
		Date:      "2026-07-23",
		Category:  "模型渠道",
		Source:    "provider",
		AmountCNY: 10,
		Direction: BusinessCostDirectionExpense,
		Status:    BusinessCostStatusConfirmed,
	}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{
		Date:      "2026-07-23",
		Category:  "代理分佣",
		Source:    "返佣提现凭证",
		AmountCNY: 7,
		Direction: BusinessCostDirectionExpense,
		Status:    BusinessCostStatusConfirmed,
	}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{
		Date:      "2026-07-23",
		Category:  "支付渠道",
		Source:    "支付渠道费凭证",
		AmountCNY: 4,
		Direction: BusinessCostDirectionExpense,
		Status:    BusinessCostStatusConfirmed,
	}))

	withdrawals := []AffiliateWithdrawal{
		{UserId: 101, AdminId: 1, Amount: 250, Status: AffiliateWithdrawalStatusCompleted, CreatedAt: start.Unix(), UpdatedAt: start.Unix()},
		{UserId: 102, AdminId: 1, Amount: 50, Status: AffiliateWithdrawalStatusCompleted, CreatedAt: end.Unix(), UpdatedAt: end.Unix()},
		{UserId: 103, AdminId: 1, Amount: 900, Status: AffiliateWithdrawalStatusCompleted, CreatedAt: start.Add(-time.Second).Unix(), UpdatedAt: start.Add(-time.Second).Unix()},
		{UserId: 104, AdminId: 1, Amount: 900, Status: AffiliateWithdrawalStatusCompleted, CreatedAt: end.Add(time.Second).Unix(), UpdatedAt: end.Add(time.Second).Unix()},
		{UserId: 105, AdminId: 1, Amount: 900, Status: "cancelled", CreatedAt: start.Add(time.Hour).Unix(), UpdatedAt: start.Add(time.Hour).Unix()},
	}
	require.NoError(t, DB.Create(&withdrawals).Error)

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate:      "2026-07-23",
		EndDate:        "2026-07-23",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	require.InDelta(t, 17, resp.Totals.CostCNY, 0.000001)
	require.InDelta(t, -17, resp.Totals.GrossProfitCNY, 0.000001)
	require.InDelta(t, 17, resp.Series[0].CostCNY, 0.000001)
	require.InDelta(t, -17, resp.Series[0].GrossProfitCNY, 0.000001)

	withdrawalCost := requireBusinessCostBreakdown(t, resp.Breakdowns.Costs, "渠道分佣", "返佣提现")
	require.EqualValues(t, 2, withdrawalCost.Count)
	require.InDelta(t, 3, withdrawalCost.AmountCNY, 0.000001)
	paymentCost := requireBusinessCostBreakdown(t, resp.Breakdowns.Costs, "支付渠道", "支付渠道费凭证")
	require.InDelta(t, 4, paymentCost.AmountCNY, 0.000001)
	for _, item := range resp.Breakdowns.Costs {
		require.NotEqual(t, "返佣提现凭证", item.Source)
	}
}

func TestBuildBusinessSummarySeparatesInternalConsumptionForUsersOneAndTwo(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 100
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 11, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	admin := &User{Id: 99, Username: "biz-admin", Password: "x", Role: common.RoleAdminUser, AffCode: "biz-admin"}
	require.NoError(t, DB.Create(admin).Error)
	logs := []*Log{
		{UserId: 1, Type: LogTypeConsume, CreatedAt: start.Add(time.Hour).Unix(), Quota: 120, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"})},
		{UserId: 2, Type: LogTypeConsume, CreatedAt: start.Add(2 * time.Hour).Unix(), Quota: 80, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "subscription", "subscription_consumed": 80})},
		{UserId: 3, Type: LogTypeConsume, CreatedAt: start.Add(3 * time.Hour).Unix(), Quota: 300, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"})},
		{UserId: admin.Id, Type: LogTypeConsume, CreatedAt: start.Add(4 * time.Hour).Unix(), Quota: 50, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"})},
	}
	for _, log := range logs {
		require.NoError(t, LOG_DB.Create(log).Error)
	}

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate:      "2026-07-11",
		EndDate:        "2026-07-11",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.EqualValues(t, 550, resp.Totals.ConsumedQuota)
	require.EqualValues(t, 250, resp.Totals.InternalQuota)
	require.EqualValues(t, 300, resp.Totals.WalletQuota)
	require.EqualValues(t, 0, resp.Totals.SubscriptionQuota)
	require.EqualValues(t, 0, resp.Totals.UnclassifiedQuota)
	require.EqualValues(t, 250, resp.Series[0].InternalQuota)
	require.EqualValues(t, 4, resp.Totals.RequestCount)
	require.EqualValues(t, 1, resp.Totals.CustomerRequestCount)
	require.EqualValues(t, 3, resp.Totals.InternalRequestCount)
	require.EqualValues(t, 1, resp.Totals.ActiveAPIUsers)
	require.EqualValues(t, 3, resp.Totals.InternalActiveAPIUsers)
}

func TestOnlineExperienceShortfallLogsAreReportedAsPlatformShortfall(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.QuotaPerUnit = 100
	common.LogConsumeEnabled = true
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
		common.LogConsumeEnabled = previousLogConsumeEnabled
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 10, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	user := &User{Id: 10003, Username: "biz-online-shortfall", Password: "x", AffCode: "biz-online-shortfall"}
	require.NoError(t, DB.Create(user).Error)

	require.NoError(t, RecordOnlineTaskConsumeLogOnce(RecordOnlineTaskConsumeLogParams{
		UserId:           user.Id,
		TaskID:           "task_business_wallet_shortfall",
		ArtifactID:       "artifact_business_wallet_shortfall",
		ModelName:        "gpt-image-2",
		Quota:            100,
		FundingSource:    OnlineTaskFundingSourceWallet,
		WalletReserved:   20,
		AppliedPostDelta: 10,
		ShortfallQuota:   70,
		CreatedAt:        start.Add(time.Hour).Unix(),
	}))
	require.NoError(t, RecordOnlineTaskConsumeLogOnce(RecordOnlineTaskConsumeLogParams{
		UserId:               user.Id,
		TaskID:               "task_business_subscription_shortfall",
		ArtifactID:           "artifact_business_subscription_shortfall",
		ModelName:            "gpt-image-2",
		Quota:                100,
		FundingSource:        OnlineTaskFundingSourceSubscription,
		SubscriptionReserved: 40,
		AppliedPostDelta:     0,
		ShortfallQuota:       60,
		CreatedAt:            start.Add(2 * time.Hour).Unix(),
	}))

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate:      "2026-07-10",
		EndDate:        "2026-07-10",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.EqualValues(t, 200, resp.Totals.ConsumedQuota)
	require.EqualValues(t, 30, resp.Totals.WalletQuota)
	require.EqualValues(t, 40, resp.Totals.SubscriptionQuota)
	require.EqualValues(t, 130, resp.Totals.ShortfallQuota)
	require.EqualValues(t, 0, resp.Totals.UnclassifiedQuota)
}

func TestBusinessSummaryKeepsUnknownHistoricQuotaUnclassified(t *testing.T) {
	truncateTables(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 11, 0, 0, 0, 0, loc)
	user := &User{Id: 10005, Username: "biz-unknown", Password: "x", AffCode: "biz-unknown"}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Type: LogTypeConsume, CreatedAt: start.Add(time.Hour).Unix(),
		ModelName: "legacy-model", Quota: 75, Other: "{}",
	}).Error)

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate: "2026-07-11", EndDate: "2026-07-11",
		StartTimestamp: start.Unix(), EndTimestamp: start.AddDate(0, 0, 1).Add(-time.Second).Unix(),
		Timezone: "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.EqualValues(t, 0, resp.Totals.ShortfallQuota)
	require.EqualValues(t, 75, resp.Totals.UnclassifiedQuota)
}

func TestOnlineExperiencePooledBillingLogKeepsAggregateAndBreakdown(t *testing.T) {
	truncateTables(t)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })

	user := &User{Id: 10004, Username: "biz-online-pool", Password: "x", AffCode: "biz-online-pool"}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, RecordOnlineTaskConsumeLogOnce(RecordOnlineTaskConsumeLogParams{
		UserId:                      user.Id,
		TaskID:                      "task_business_pool",
		ArtifactID:                  "artifact_business_pool",
		ModelName:                   "gpt-image-2",
		Quota:                       15,
		FundingSource:               OnlineTaskFundingSourceComposite,
		BillingReservationRequestId: "task_business_pool",
		WalletSettled:               2,
		SubscriptionSettled:         13,
		SubscriptionAllocations: []BillingReservationAllocation{
			{SubscriptionId: 101, PeriodEpoch: 3, ReservedAmount: 3, SettledAmount: 3},
			{SubscriptionId: 102, PeriodEpoch: 1, ReservedAmount: 1, SettledAmount: 10, AppliedDelta: 9},
		},
		CreatedAt: common.GetTimestamp(),
	}))

	var log Log
	require.NoError(t, LOG_DB.Where("billing_key = ?", "online-task:task_business_pool").First(&log).Error)
	var other map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	require.EqualValues(t, 13, other["subscription_consumed"])
	require.EqualValues(t, 2, other["wallet_quota_deducted"])
	require.NotContains(t, other, "subscription_id")
	allocations, ok := other["subscription_allocations"].([]interface{})
	require.True(t, ok)
	require.Len(t, allocations, 2)
}

func TestBuildBusinessSummaryDoesNotDoubleCountSubscriptionMirrorTopUps(t *testing.T) {
	truncateTables(t)
	prevExchangeRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = prevExchangeRate
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 2, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)

	user := &User{Username: "biz-dedupe", Password: "x", AffCode: "biz-dedupe"}
	require.NoError(t, DB.Create(user).Error)
	plan := &SubscriptionPlan{
		Title:         "特选会员",
		PriceAmount:   428,
		Currency:      "CNY",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   1000,
	}
	require.NoError(t, DB.Create(plan).Error)

	require.NoError(t, DB.Create(&TopUp{
		UserId:        user.Id,
		TradeNo:       "biz-wallet-903",
		PaymentMethod: "alipay",
		Money:         475,
		Amount:        475,
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  start.Add(time.Hour).Unix(),
	}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId:             user.Id,
		PlanId:             plan.Id,
		TradeNo:            "biz-sub-428",
		PaymentMethod:      "alipay",
		Money:              428,
		Status:             common.TopUpStatusSuccess,
		CompleteTime:       start.Add(2 * time.Hour).Unix(),
		AppliedDiscount:    1,
		BillingCycle:       SubscriptionBillingCycleMonthly,
		DurationMultiplier: 1,
	}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:        user.Id,
		TradeNo:       "biz-sub-428",
		PaymentMethod: "alipay",
		Money:         428,
		Amount:        0,
		Status:        common.TopUpStatusSuccess,
		CompleteTime:  start.Add(2 * time.Hour).Unix(),
	}).Error)

	resp, err := BuildBusinessSummary(BusinessDateRange{
		StartDate:      "2026-07-02",
		EndDate:        "2026-07-02",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc)
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	require.InDelta(t, 903, resp.Totals.RevenueCNYEquivalent, 0.000001)
	require.InDelta(t, 475, resp.Totals.TopUpMoneyCNY, 0.000001)
	require.InDelta(t, 428, resp.Totals.SubscriptionMoneyCNY, 0.000001)
	require.EqualValues(t, 1, resp.Totals.TopUpOrders)
	require.EqualValues(t, 1, resp.Totals.SubscriptionOrders)
	require.EqualValues(t, 2, resp.Totals.TotalOrders)

	var paymentRevenue float64
	for _, item := range resp.Breakdowns.PaymentMethods {
		paymentRevenue += item.RevenueCNYEquivalent
	}
	require.InDelta(t, 903, paymentRevenue, 0.000001)

	var productRevenue float64
	for _, item := range resp.Breakdowns.ProductTypes {
		productRevenue += item.RevenueCNYEquivalent
	}
	require.InDelta(t, 903, productRevenue, 0.000001)
}

func TestBusinessTopUpsClassifyAnywayAsUSDAndPreserveGlobalQuotaUnits(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = float64(dollar)
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	user := &User{Username: "biz-anyway-usd", Password: "x"}
	require.NoError(t, DB.Create(user).Error)
	rows := []*TopUp{
		{
			UserId: user.Id, Amount: 20, Money: 20, TradeNo: "biz-cny",
			PaymentMethod: "alipay", CompleteTime: 100, Status: common.TopUpStatusSuccess,
		},
		{
			UserId: user.Id, Amount: 10 * dollar, Money: 10, TradeNo: "biz-anyway",
			PaymentMethod: "anyway", ProductType: "global_credit",
			CompleteTime: 100, Status: common.TopUpStatusSuccess,
		},
	}
	for _, row := range rows {
		require.NoError(t, DB.Create(row).Error)
	}

	stat, err := businessTopUpsBetween(90, 110)
	require.NoError(t, err)
	require.EqualValues(t, 2, stat.Count)
	require.EqualValues(t, 30*dollar, stat.TotalQuota)
	require.InDelta(t, 20, stat.MoneyCNY, 0.000001)
	require.InDelta(t, 10, stat.MoneyUSD, 0.000001)

	products, err := businessProductBreakdown(90, 110, 6.85)
	require.NoError(t, err)
	byKey := map[string]BusinessBreakdownItem{}
	for _, item := range products {
		byKey[item.Key] = item
	}
	require.InDelta(t, 10, byKey["global_credit"].AmountUSD, 0.000001)
	require.InDelta(t, 0, byKey["global_credit"].AmountCNY, 0.000001)
	require.InDelta(t, 68.5, byKey["global_credit"].RevenueCNYEquivalent, 0.000001)
}

func TestBuildBusinessSummarySeparatesDomesticAndGlobalMarkets(t *testing.T) {
	truncateTables(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	previousExchangeRate := operation_setting.USDExchangeRate
	common.QuotaPerUnit = 100
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
		operation_setting.USDExchangeRate = previousExchangeRate
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 8, 19, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	user := &User{Id: 10020, Username: "biz-market-split", Password: "x", AffCode: "biz-market-split", Quota: -250}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, DB.Create(&UserWallet{UserID: user.Id, Market: WalletMarketGlobal, Quota: -50}).Error)

	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Username: user.Username, Type: LogTypeConsume,
		CreatedAt: start.Add(time.Hour).Unix(), ModelName: "domestic-model", Market: BusinessMarketDomestic,
		Quota: 600, Other: common.MapToJsonStr(map[string]interface{}{"billing_source": "wallet"}),
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: user.Id, Username: user.Username, Type: LogTypeConsume,
		CreatedAt: start.Add(2 * time.Hour).Unix(), ModelName: "global-model", Market: BusinessMarketGlobal,
		Quota: 400, Other: common.MapToJsonStr(map[string]interface{}{
			"billing_source": "wallet", "billing_observed": true,
			"wallet_quota_deducted": 300, "billing_shortfall_quota": 100,
		}),
	}).Error)

	domesticTopUp := &TopUp{
		UserId: user.Id, TradeNo: "biz-market-domestic", PaymentMethod: "alipay",
		Money: 70, Amount: 70, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(3 * time.Hour).Unix(),
	}
	require.NoError(t, DB.Create(domesticTopUp).Error)
	globalTopUp := &TopUp{
		UserId: user.Id, TradeNo: "biz-market-global", PaymentMethod: "anyway", ProductType: "global_credit",
		Money: 10, Amount: 1000, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(4 * time.Hour).Unix(),
	}
	require.NoError(t, DB.Create(globalTopUp).Error)
	require.NoError(t, DB.Create(&PaymentTransaction{
		UserID: user.Id, TopUpID: globalTopUp.Id, Provider: "anyway", Market: BusinessMarketGlobal,
		SiteVariant: "global", PricebookID: "global_usd_v1", ProductID: "credit_10",
		PaymentCurrency: "USD", PaymentAmountMinor: 1000, QuotaGranted: 1000,
		Status: PaymentStatusPaid, FXStatus: "pending_fx", CreatedAt: start.Add(4 * time.Hour).Unix(),
		PaidAt: start.Add(4 * time.Hour).Unix(),
	}).Error)

	rangeValue := BusinessDateRange{
		StartDate: "2026-08-19", EndDate: "2026-08-19",
		StartTimestamp: start.Unix(), EndTimestamp: end.Unix(), Timezone: "Asia/Shanghai",
	}
	domestic, err := BuildBusinessSummary(rangeValue, loc, BusinessMarketDomestic)
	require.NoError(t, err)
	require.Equal(t, BusinessMarketDomestic, domestic.Scope.Market)
	require.False(t, domestic.Scope.CostsAllocated)
	require.EqualValues(t, 600, domestic.Totals.ConsumedQuota)
	require.EqualValues(t, 600, domestic.Totals.WalletQuota)
	require.InDelta(t, 70, domestic.Totals.TopUpMoneyCNY, 0.000001)
	require.Zero(t, domestic.Totals.TopUpMoneyUSD)
	require.Empty(t, domestic.Breakdowns.Shortfalls)
	require.EqualValues(t, 250, domestic.Totals.NegativeWalletQuotaDomestic)
	require.Zero(t, domestic.Totals.NegativeWalletQuotaGlobal)
	require.Len(t, domestic.Breakdowns.NegativeWallets, 1)
	require.EqualValues(t, -250, domestic.Breakdowns.NegativeWallets[0].Quota)

	global, err := BuildBusinessSummary(rangeValue, loc, BusinessMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, BusinessMarketGlobal, global.Scope.Market)
	require.Equal(t, "USD_CREDIT", global.Scope.QuotaUnit)
	require.EqualValues(t, 400, global.Totals.ConsumedQuota)
	require.EqualValues(t, 300, global.Totals.WalletQuota)
	require.Zero(t, global.Totals.NegativeWalletQuotaDomestic)
	require.EqualValues(t, 50, global.Totals.NegativeWalletQuotaGlobal)
	require.Len(t, global.Breakdowns.NegativeWallets, 1)
	require.EqualValues(t, -50, global.Breakdowns.NegativeWallets[0].Quota)
	require.EqualValues(t, 100, global.Totals.ShortfallQuota)
	require.Zero(t, global.Totals.TopUpMoneyCNY)
	require.InDelta(t, 10, global.Totals.TopUpMoneyUSD, 0.000001)
	require.Len(t, global.Breakdowns.Shortfalls, 1)
	require.Equal(t, "global-model", global.Breakdowns.Shortfalls[0].ModelName)
	require.EqualValues(t, 100, global.Breakdowns.Shortfalls[0].Quota)

	consolidated, err := BuildBusinessSummary(rangeValue, loc, BusinessMarketConsolidated)
	require.NoError(t, err)
	require.True(t, consolidated.Scope.CostsAllocated)
	require.EqualValues(t, 1000, consolidated.Totals.ConsumedQuota)
	require.InDelta(t, 140, consolidated.Totals.RevenueCNYEquivalent, 0.000001)
	require.InDelta(
		t,
		domestic.Totals.RevenueCNYEquivalent+
			(global.Totals.TopUpMoneyUSD+global.Totals.SubscriptionMoneyUSD)*consolidated.Totals.USDExchangeRate,
		consolidated.Totals.RevenueCNYEquivalent,
		0.000001,
		"consolidated sales must equal domestic CNY plus global USD converted by the summary FX rate",
	)
}

func TestAnalyticsEventsAreIdempotentAndFeedSourceROI(t *testing.T) {
	truncateTables(t)
	prevExchangeRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = prevExchangeRate
	})

	user := &User{Username: "biz-source", Password: "x", AffCode: "biz-source"}
	require.NoError(t, DB.Create(user).Error)
	now := time.Now()
	today := now.Format("2006-01-02")
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	eventAt := now.Unix()
	modelCtx := AnalyticsRequestContext{
		VisitorID: "visitor-a",
		SessionID: "session-a",
		Source:    "ad-a",
		Medium:    "cpc",
		Campaign:  "launch",
		AdID:      "creative-1",
	}
	RecordAnalyticsRegistration(user.Id, modelCtx)
	RecordAnalyticsRegistration(user.Id, modelCtx)
	require.NoError(t, RecordAnalyticsEvent(&AnalyticsEvent{EventID: "click-1", EventType: AnalyticsEventClick, Source: "ad-a", Medium: "cpc", Campaign: "launch", AdID: "creative-1", CreatedAt: eventAt}))
	require.NoError(t, RecordAnalyticsEvent(&AnalyticsEvent{EventID: "view-1", EventType: AnalyticsEventPageView, Source: "ad-a", Medium: "cpc", Campaign: "launch", AdID: "creative-1", CreatedAt: eventAt}))
	RecordAnalyticsTopUpSuccess(&TopUp{UserId: user.Id, TradeNo: "source-topup", PaymentMethod: "alipay", Money: 80, CompleteTime: eventAt}, 800)
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: today, Category: "ad", Source: "ad-a", AmountCNY: 30, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: today, Category: "server", Source: "vps", AmountCNY: 50, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: today, Category: "模型渠道费用", Source: "ad-a", AmountCNY: 70, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: today, Category: "ad", Source: "ad-a", AmountCNY: 999, Status: BusinessCostStatusPending}))

	var registerEvents int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).Where("event_type = ?", AnalyticsEventRegister).Count(&registerEvents).Error)
	require.EqualValues(t, 1, registerEvents)

	resp, err := BuildBusinessFunnel(BusinessDateRange{
		StartDate:      today,
		EndDate:        today,
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	})
	require.NoError(t, err)
	require.True(t, resp.DataQuality.TrafficAvailable)
	require.True(t, resp.DataQuality.RegisterAvailable)
	require.Len(t, resp.SourceROI, 1)
	require.Equal(t, "ad-a", resp.SourceROI[0].Source)
	require.Equal(t, "launch", resp.SourceROI[0].Campaign)
	require.Equal(t, "creative-1", resp.SourceROI[0].AdID)
	require.EqualValues(t, 1, resp.SourceROI[0].Clicks)
	require.EqualValues(t, 1, resp.SourceROI[0].Visits)
	require.EqualValues(t, 1, resp.SourceROI[0].Registrations)
	require.EqualValues(t, 1, resp.SourceROI[0].TopUps)
	require.InDelta(t, 80, resp.SourceROI[0].RevenueCNYEquivalent, 0.000001)
	require.InDelta(t, 30, resp.SourceROI[0].CostCNY, 0.000001)
	require.InDelta(t, 50, resp.SourceROI[0].GrossProfitCNY, 0.000001)
}

func TestBuildBusinessFunnelNormalizesSourceROIAndMarksSystemLinks(t *testing.T) {
	truncateTables(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 3, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	base := start.Add(time.Hour).Unix()

	events := []*AnalyticsEvent{
		{EventID: "twitter-click", EventType: AnalyticsEventClick, Source: "t.co", CreatedAt: base},
		{EventID: "twitter-view", EventType: AnalyticsEventPageView, Source: "com.twitter.android", CreatedAt: base + 1},
		{EventID: "twitter-register", EventType: AnalyticsEventRegister, UserID: 301, Source: "t.co", CreatedAt: base + 2},
		{EventID: "twitter-topup", EventType: AnalyticsEventTopUp, UserID: 301, Source: "com.twitter.android", AmountCNY: 85, CreatedAt: base + 3},
		{EventID: "oauth-view", EventType: AnalyticsEventPageView, Source: "accounts.google.com/login", CreatedAt: base + 4},
		{EventID: "oauth-topup", EventType: AnalyticsEventTopUp, Source: "accounts.google.com", AmountCNY: 25, CreatedAt: base + 5},
		{EventID: "payment-click", EventType: AnalyticsEventClick, Source: "ikunpay.com", CreatedAt: base + 6},
		{EventID: "search-view", EventType: AnalyticsEventPageView, Source: "www.google.com.hk", CreatedAt: base + 7},
		{EventID: "direct-home-view", EventType: AnalyticsEventPageView, Source: "", Path: "/", CreatedAt: base + 8},
		{EventID: "direct-chat-view", EventType: AnalyticsEventPageView, Source: "direct", Path: "/chat?model=gpt", CreatedAt: base + 9},
		{EventID: "direct-console-click", EventType: AnalyticsEventClick, Source: "direct", Path: "/console/token", CreatedAt: base + 10},
		{EventID: "direct-unknown-topup", EventType: AnalyticsEventTopUp, Source: "", AmountCNY: 10, CreatedAt: base + 11},
	}
	for _, event := range events {
		require.NoError(t, RecordAnalyticsEvent(event))
	}

	resp, err := BuildBusinessFunnel(BusinessDateRange{
		StartDate:      "2026-07-03",
		EndDate:        "2026-07-03",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	})
	require.NoError(t, err)

	twitter := requireBusinessSourceROI(t, resp.SourceROI, "X/Twitter")
	require.Equal(t, businessSourceCategorySocial, twitter.SourceCategory)
	require.ElementsMatch(t, []string{"t.co", "com.twitter.android"}, twitter.RawSources)
	require.EqualValues(t, 1, twitter.Clicks)
	require.EqualValues(t, 1, twitter.Visits)
	require.EqualValues(t, 1, twitter.Registrations)
	require.EqualValues(t, 1, twitter.TopUps)
	require.InDelta(t, 85, twitter.RevenueCNYEquivalent, 0.000001)
	require.InDelta(t, 1, twitter.VisitRegistrationRate, 0.000001)
	require.InDelta(t, 1, twitter.RegistrationPaidRate, 0.000001)
	require.InDelta(t, 1, twitter.VisitPaidRate, 0.000001)
	require.InDelta(t, 85, twitter.RevenuePerVisitCNY, 0.000001)

	oauth := requireBusinessSourceROI(t, resp.SourceROI, "Google OAuth")
	require.Equal(t, businessSourceCategorySystem, oauth.SourceCategory)
	require.InDelta(t, 25, oauth.RevenueCNYEquivalent, 0.000001)

	payment := requireBusinessSourceROI(t, resp.SourceROI, "支付回跳")
	require.Equal(t, businessSourceCategorySystem, payment.SourceCategory)
	require.EqualValues(t, 1, payment.Clicks)

	search := requireBusinessSourceROI(t, resp.SourceROI, "Google Search")
	require.Equal(t, businessSourceCategorySearch, search.SourceCategory)
	require.EqualValues(t, 1, search.Visits)

	directHome := requireBusinessSourceROI(t, resp.SourceROI, "direct / 首页")
	require.Equal(t, businessSourceCategoryUnknown, directHome.SourceCategory)
	require.EqualValues(t, 1, directHome.Visits)

	directChat := requireBusinessSourceROI(t, resp.SourceROI, "direct / 在线体验")
	require.Equal(t, businessSourceCategoryUnknown, directChat.SourceCategory)
	require.EqualValues(t, 1, directChat.Visits)

	directConsole := requireBusinessSourceROI(t, resp.SourceROI, "direct / 控制台")
	require.Equal(t, businessSourceCategoryInternal, directConsole.SourceCategory)
	require.EqualValues(t, 1, directConsole.Clicks)

	directUnknown := requireBusinessSourceROI(t, resp.SourceROI, "direct / 未知入口")
	require.Equal(t, businessSourceCategoryUnknown, directUnknown.SourceCategory)
	require.EqualValues(t, 1, directUnknown.TopUps)
	require.InDelta(t, 10, directUnknown.RevenueCNYEquivalent, 0.000001)
}

func TestBuildBusinessFunnelSplitsCampaignAdsAndCalculatesCustomerEconomics(t *testing.T) {
	truncateTables(t)
	previousRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() { operation_setting.USDExchangeRate = previousRate })

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 11, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	base := start.Add(time.Hour).Unix()
	events := []*AnalyticsEvent{
		{EventID: "ad-a-view", EventType: AnalyticsEventPageView, UserID: 201, Source: "x.com", Medium: "paid-social", Campaign: "summer", AdID: "ad-a", CreatedAt: base},
		{EventID: "ad-a-register", EventType: AnalyticsEventRegister, UserID: 201, Source: "x.com", Medium: "paid-social", Campaign: "summer", AdID: "ad-a", CreatedAt: base + 1},
		{EventID: "ad-a-first-pay", EventType: AnalyticsEventTopUp, UserID: 201, Source: "x.com", Medium: "paid-social", Campaign: "summer", AdID: "ad-a", AmountCNY: 100, CreatedAt: base + 2},
		{EventID: "ad-a-repeat-pay", EventType: AnalyticsEventTopUp, UserID: 201, Source: "x.com", Medium: "paid-social", Campaign: "summer", AdID: "ad-a", AmountCNY: 50, CreatedAt: end.Unix() + 3600},
		{EventID: "ad-b-view", EventType: AnalyticsEventPageView, UserID: 202, Source: "x.com", Medium: "paid-social", Campaign: "summer", AdID: "ad-b", CreatedAt: base + 2},
		{EventID: "ad-b-first-pay", EventType: AnalyticsEventSubscription, UserID: 202, Source: "x.com", Medium: "paid-social", Campaign: "summer", AdID: "ad-b", AmountCNY: 80, CreatedAt: base + 3},
	}
	for _, event := range events {
		require.NoError(t, RecordAnalyticsEvent(event))
	}
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-07-11", Category: "ads", Source: "ad-a", AmountCNY: 40, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-07-11", Category: "ads", Source: "ad-b", AmountCNY: 20, Status: BusinessCostStatusConfirmed}))
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{Date: "2026-07-11", Category: "ads", Source: "X/Twitter", AmountCNY: 30, Status: BusinessCostStatusConfirmed}))

	resp, err := BuildBusinessFunnel(BusinessDateRange{
		StartDate:      "2026-07-11",
		EndDate:        "2026-07-11",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	})
	require.NoError(t, err)

	byAdID := map[string]BusinessSourceROI{}
	for _, item := range resp.SourceROI {
		if item.Source == "X/Twitter" {
			byAdID[item.AdID] = item
		}
	}
	require.Len(t, byAdID, 2)
	adA := byAdID["ad-a"]
	require.Equal(t, "summer", adA.Campaign)
	require.Equal(t, "paid-social", adA.Medium)
	require.EqualValues(t, 1, adA.PaidUsers)
	require.EqualValues(t, 1, adA.FirstPaidUsers)
	require.InDelta(t, 55, adA.CostCNY, 0.000001)
	require.True(t, adA.CostEstimated)
	require.InDelta(t, 55, adA.CAC, 0.000001)
	require.InDelta(t, 150, adA.CohortLTVToDateCNY, 0.000001)
	adB := byAdID["ad-b"]
	require.EqualValues(t, 1, adB.PaidUsers)
	require.EqualValues(t, 1, adB.FirstPaidUsers)
	require.InDelta(t, 35, adB.CAC, 0.000001)
	require.True(t, adB.CostEstimated)
	require.InDelta(t, 80, adB.CohortLTVToDateCNY, 0.000001)
}

func TestBuildBusinessFunnelAggregatesEntryAndExperienceAnalytics(t *testing.T) {
	truncateTables(t)
	prevExchangeRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = prevExchangeRate
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 7, 2, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)
	session := "session-entry-a"
	visitor := "visitor-entry-a"
	base := start.Add(time.Hour).Unix()
	events := []*AnalyticsEvent{
		{EventID: "entry-view-online", EventType: AnalyticsEventEntryView, EventKey: "online_experience", EventLabel: "在线体验", VisitorID: visitor, SessionID: session, CreatedAt: base},
		{EventID: "entry-click-online", EventType: AnalyticsEventEntryClick, EventKey: "online_experience", EventLabel: "在线体验", VisitorID: visitor, SessionID: session, CreatedAt: base + 1},
		{EventID: "experience-view-online", EventType: AnalyticsEventExperienceView, EventKey: "online_experience", VisitorID: visitor, SessionID: session, CreatedAt: base + 2},
		{EventID: "experience-start-online", EventType: AnalyticsEventExperienceStart, EventKey: "online_experience", VisitorID: visitor, SessionID: session, CreatedAt: base + 3},
		{EventID: "experience-success-online", EventType: AnalyticsEventExperienceSuccess, EventKey: "online_experience", VisitorID: visitor, SessionID: session, CreatedAt: base + 4},
		{EventID: "experience-start-cancelled-online", EventType: AnalyticsEventExperienceStart, EventKey: "online_experience", VisitorID: visitor, SessionID: session, CreatedAt: base + 5},
		{EventID: "experience-cancelled-online", EventType: AnalyticsEventExperienceCancelled, EventKey: "online_experience", VisitorID: visitor, SessionID: session, CreatedAt: base + 6},
		{EventID: "register-after-online", EventType: AnalyticsEventRegister, VisitorID: visitor, SessionID: session, CreatedAt: base + 7},
		{EventID: "topup-after-online", EventType: AnalyticsEventTopUp, VisitorID: visitor, SessionID: session, AmountCNY: 80, CreatedAt: base + 8},
		{EventID: "sub-after-online", EventType: AnalyticsEventSubscription, VisitorID: visitor, SessionID: session, AmountUSD: 3, CreatedAt: base + 9},
		{EventID: "entry-view-docs", EventType: AnalyticsEventEntryView, EventKey: "docs", EventLabel: "文档", VisitorID: "visitor-docs", SessionID: "session-docs", CreatedAt: base + 10},
		{EventID: "entry-click-docs", EventType: AnalyticsEventEntryClick, EventKey: "docs", EventLabel: "文档", VisitorID: "visitor-docs", SessionID: "session-docs", CreatedAt: base + 11},
	}
	for _, event := range events {
		require.NoError(t, RecordAnalyticsEvent(event))
	}

	resp, err := BuildBusinessFunnel(BusinessDateRange{
		StartDate:      "2026-07-02",
		EndDate:        "2026-07-02",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	})
	require.NoError(t, err)
	require.True(t, resp.DataQuality.TrafficAvailable)
	require.Len(t, resp.Experience.Funnel, 5)
	require.EqualValues(t, 2, resp.Experience.Funnel[0].Count)
	require.EqualValues(t, 1, resp.Experience.Funnel[1].Count)
	require.EqualValues(t, 2, resp.Experience.Funnel[2].Count)
	require.EqualValues(t, 1, resp.Experience.Funnel[3].Count)
	require.InDelta(t, 0.5, resp.Experience.Funnel[1].ConversionFromPrevious, 0.000001)

	var online BusinessEntryPointAnalytics
	for _, entry := range resp.Experience.Entries {
		if entry.Key == "online_experience" {
			online = entry
			break
		}
	}
	require.Equal(t, "在线体验", online.Label)
	require.EqualValues(t, 2, online.Impressions)
	require.EqualValues(t, 1, online.Clicks)
	require.EqualValues(t, 2, online.Starts)
	require.EqualValues(t, 1, online.Successes)
	require.EqualValues(t, 1, online.Cancellations)
	require.EqualValues(
		t,
		online.Starts,
		online.Successes+online.Failures+online.Cancellations,
	)
	require.EqualValues(t, 1, online.Registrations)
	require.EqualValues(t, 1, online.TopUps)
	require.EqualValues(t, 1, online.Subscriptions)
	require.InDelta(t, 101, online.RevenueCNYEquivalent, 0.000001)
	require.InDelta(t, 0.5, online.ClickThroughRate, 0.000001)
	require.InDelta(t, 2, online.StartRate, 0.000001)
	require.InDelta(t, 0.5, online.SuccessRate, 0.000001)
	require.InDelta(t, 2, online.PaidConversionRate, 0.000001)
}

func TestBuildBusinessActivitiesAggregatesStructuredSources(t *testing.T) {
	truncateTables(t)
	prevQuotaPerUnit := common.QuotaPerUnit
	prevExchangeRate := operation_setting.USDExchangeRate
	prevNewUserPack := *operation_setting.GetNewUserPackSetting()
	prevSubscriptionBonus := *operation_setting.GetSubscriptionBonusSetting()
	common.QuotaPerUnit = 100
	operation_setting.USDExchangeRate = 7
	*operation_setting.GetNewUserPackSetting() = operation_setting.SupplyPackSetting{
		Key:         "welcome",
		Name:        "新人福利包",
		PayAmount:   25,
		GrantAmount: 50,
		LimitPeriod: operation_setting.SupplyPackLimitOnce,
	}
	*operation_setting.GetSubscriptionBonusSetting() = operation_setting.SubscriptionBonusSetting{
		ExistingActiveCampaignKey: "campaign-a",
	}
	t.Cleanup(func() {
		common.QuotaPerUnit = prevQuotaPerUnit
		operation_setting.USDExchangeRate = prevExchangeRate
		*operation_setting.GetNewUserPackSetting() = prevNewUserPack
		*operation_setting.GetSubscriptionBonusSetting() = prevSubscriptionBonus
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 6, 28, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)

	userA := &User{Username: "activity-a", Password: "x", AffCode: "activity-a"}
	userB := &User{Username: "activity-b", Password: "x", AffCode: "activity-b"}
	require.NoError(t, DB.Create(userA).Error)
	require.NoError(t, DB.Create(userB).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: userA.Id, TradeNo: "pack-1", ProductType: TopUpProductTypeSupplyPack, ProductKey: "dragon", ProductName: "端午补给包", PaymentMethod: "alipay", Amount: 50, Money: 25, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: userB.Id, TradeNo: "new-pack-1", ProductType: TopUpProductTypeSupplyPack, ProductKey: "welcome", ProductName: "新人福利包", PaymentMethod: "alipay", Amount: 50, Money: 25, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(2 * time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: userA.Id, TradeNo: "bonus-1", PaymentMethod: "alipay", Amount: 100, Money: 100, BonusQuota: 1500, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(3 * time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: userB.Id, PlanId: 1, TradeNo: "sub-1", PaymentMethod: "alipay", Money: 30, Status: common.TopUpStatusSuccess, CompleteTime: start.Add(4 * time.Hour).Unix(), AppliedDiscount: 1, BillingCycle: SubscriptionBillingCycleMonthly, DurationMultiplier: 1}).Error)
	require.NoError(t, DB.Create(&SubscriptionBonusClaim{UserId: userB.Id, PlanId: 1, ClaimType: SubscriptionBonusClaimTypeNewPurchase, SourceKey: "subscription_order:sub-1", GrantedQuota: 1000, Status: subscriptionBonusClaimStatusGranted, CreatedAt: start.Add(4 * time.Hour).Unix(), UpdatedAt: start.Add(4 * time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&SubscriptionBonusClaim{UserId: userA.Id, ClaimType: SubscriptionBonusClaimTypeExistingActive, CampaignKey: "campaign-a", SourceKey: "existing_active:campaign-a:user:1", GrantedQuota: 700, Status: subscriptionBonusClaimStatusGranted, CreatedAt: start.Add(5 * time.Hour).Unix(), UpdatedAt: start.Add(5 * time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&PromotionClaim{UserId: userA.Id, PeriodKey: "2026-W26", PeriodStart: start.Unix(), PeriodEnd: end.Unix(), GrantedQuota: 300, LastTier: 0, LastSettledAt: start.Add(6 * time.Hour).Unix(), CreatedAt: start.Unix(), UpdatedAt: start.Add(6 * time.Hour).Unix()}).Error)

	resp, err := BuildBusinessActivities(BusinessDateRange{
		StartDate:      "2026-06-28",
		EndDate:        "2026-06-28",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc, BusinessActivityFilter{})
	require.NoError(t, err)
	require.Len(t, resp.Series, 1)
	require.True(t, resp.DataQuality.StructuredAvailable)
	require.False(t, resp.DataQuality.NewUserRegisterAvailable)
	require.True(t, resp.DataQuality.ManualExperienceAvailable)
	require.EqualValues(t, 6, resp.Totals.ActivityCount)
	require.EqualValues(t, 2, resp.Totals.ParticipantUsers)
	require.EqualValues(t, 2, resp.Totals.PaidUsers)
	require.EqualValues(t, 4, resp.Totals.Orders)
	require.InDelta(t, 180, resp.Totals.RevenueCNYEquivalent, 0.000001)
	require.EqualValues(t, 13500, resp.Totals.GrantedQuota)
	require.InDelta(t, 135, resp.Totals.GrantedUSDEquivalent, 0.000001)
	require.InDelta(t, 135, resp.Totals.GrantCostCNYEquivalent, 0.000001)
	require.InDelta(t, 45, resp.Totals.GrossProfitCNY, 0.000001)

	newUserPack := requireBusinessActivity(t, resp.Activities, "new_user_pack:welcome")
	require.Equal(t, BusinessActivityTypeNewUserPack, newUserPack.Type)
	require.EqualValues(t, 1, newUserPack.Orders)
	require.InDelta(t, 25, newUserPack.RevenueCNYEquivalent, 0.000001)
	require.EqualValues(t, 5000, newUserPack.GrantedQuota)
	registerQuota := requireBusinessActivity(t, resp.Activities, "new_user_register_quota:default")
	require.Equal(t, businessActivityStatusUnavailable, registerQuota.Status)

	filtered, err := BuildBusinessActivities(BusinessDateRange{
		StartDate:      "2026-06-28",
		EndDate:        "2026-06-28",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc, BusinessActivityFilter{ActivityKey: "new_user_pack:welcome"})
	require.NoError(t, err)
	require.NotNil(t, filtered.Selected)
	require.Equal(t, "新人福利包", filtered.Selected.Label)
	require.EqualValues(t, 1, filtered.Totals.ActivityCount)
	require.EqualValues(t, 1, filtered.Totals.ParticipantUsers)
	require.EqualValues(t, 1, filtered.Totals.Orders)
	require.InDelta(t, 25, filtered.Totals.RevenueCNYEquivalent, 0.000001)
	require.EqualValues(t, 5000, filtered.Totals.GrantedQuota)
}

func TestBuildBusinessActivitiesAnalyzesManualNewUserExperienceLogs(t *testing.T) {
	truncateTables(t)
	prevQuotaPerUnit := common.QuotaPerUnit
	prevExchangeRate := operation_setting.USDExchangeRate
	common.QuotaPerUnit = 100
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() {
		common.QuotaPerUnit = prevQuotaPerUnit
		operation_setting.USDExchangeRate = prevExchangeRate
	})

	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 6, 28, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1).Add(-time.Second)

	user := &User{Username: "manual-new-user", Password: "x", AffCode: "manual-new-user"}
	require.NoError(t, DB.Create(user).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId:    user.Id,
		Username:  user.Username,
		Type:      LogTypeSystem,
		CreatedAt: start.Add(time.Hour).Unix(),
		Content:   "新用户体验额度已到账：获得5块钱体验额度（$5.000000 额度）",
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId:    user.Id,
		Username:  user.Username,
		Type:      LogTypeConsume,
		CreatedAt: start.Add(2 * time.Hour).Unix(),
		Quota:     120,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId:    user.Id,
		Username:  user.Username,
		Type:      LogTypeSystem,
		CreatedAt: start.Add(3 * time.Hour).Unix(),
		Content:   "新用户体验额度已到账：获得 5.00 美元体验额度（$5.000000 额度）",
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId:    user.Id,
		Username:  user.Username,
		Type:      LogTypeConsume,
		CreatedAt: start.Add(4 * time.Hour).Unix(),
		Quota:     80,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId:    user.Id,
		Username:  user.Username,
		Type:      LogTypeSystem,
		CreatedAt: start.Add(5 * time.Hour).Unix(),
		Content:   "新用户注册赠送 $5.000000 额度",
	}).Error)

	resp, err := BuildBusinessActivities(BusinessDateRange{
		StartDate:      "2026-06-28",
		EndDate:        "2026-06-28",
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       "Asia/Shanghai",
	}, loc, BusinessActivityFilter{ActivityKey: BusinessActivityTypeManualExperience + ":default"})
	require.NoError(t, err)
	require.NotNil(t, resp.Selected)
	require.Equal(t, "新用户体验额度数据分析", resp.Selected.Label)
	require.Equal(t, businessActivityStatusEstimated, resp.Selected.Status)
	require.EqualValues(t, 1, resp.Totals.ActivityCount)
	require.EqualValues(t, 1, resp.Totals.ParticipantUsers)
	require.EqualValues(t, 1000, resp.Totals.GrantedQuota)
	require.InDelta(t, 10, resp.Totals.GrantedUSDEquivalent, 0.000001)
	require.InDelta(t, 10, resp.Totals.GrantCostCNYEquivalent, 0.000001)
	require.True(t, resp.Totals.ConsumedAvailable)
	require.EqualValues(t, 200, resp.Totals.ConsumedQuota)
	require.InDelta(t, 2, resp.Totals.ConsumedUSDEquivalent, 0.000001)

	manual := requireBusinessActivity(t, resp.Activities, BusinessActivityTypeManualExperience+":default")
	require.EqualValues(t, 1000, manual.GrantedQuota)
	require.True(t, manual.ConsumedAvailable)
	require.EqualValues(t, 200, manual.ConsumedQuota)
}

func TestRecordAnalyticsFirstSuccessfulRequestIsIdempotentAndKeepsAnswerAttribution(t *testing.T) {
	truncateTables(t)

	RecordAnalyticsRegistration(9001, AnalyticsRequestContext{
		VisitorID:  "visitor-geo",
		SessionID:  "session-geo",
		Source:     "chatgpt.com",
		Campaign:   "geo-answer",
		AnswerSlug: "claude-fable-5-price",
	})
	RecordAnalyticsFirstSuccessfulRequest(9001, "claude-fable-5", "req-1", "/api/chat/completions")
	RecordAnalyticsFirstSuccessfulRequest(9001, "claude-fable-5", "req-2", "/api/chat/completions")

	var count int64
	require.NoError(t, DB.Model(&AnalyticsEvent{}).
		Where("event_type = ? AND user_id = ?", AnalyticsEventFirstSuccessfulRequest, 9001).
		Count(&count).Error)
	require.EqualValues(t, 1, count)

	var event AnalyticsEvent
	require.NoError(t, DB.Where("event_type = ? AND user_id = ?", AnalyticsEventFirstSuccessfulRequest, 9001).First(&event).Error)
	require.Equal(t, "geo_answer:claude-fable-5-price", event.EventKey)
	require.Equal(t, "chatgpt.com", event.Source)
	require.Equal(t, "req-1", metadataStringValue(t, event.MetadataText, "request_id"))

	var attribution AnalyticsUserAttribution
	require.NoError(t, DB.Where("user_id = ?", 9001).First(&attribution).Error)
	require.Equal(t, "claude-fable-5-price", attribution.FirstAnswerSlug)
	require.Equal(t, "claude-fable-5-price", attribution.LastAnswerSlug)
}

func TestRecordAnalyticsRegistrationBoundsAttributionColumns(t *testing.T) {
	truncateTables(t)

	RecordAnalyticsRegistration(9003, AnalyticsRequestContext{
		VisitorID:  strings.Repeat("访客", 90),
		SessionID:  strings.Repeat("session", 30),
		Source:     strings.Repeat("来源", 90),
		Medium:     strings.Repeat("medium", 30),
		Campaign:   strings.Repeat("campaign", 30),
		AdID:       strings.Repeat("广告", 90),
		AnswerSlug: strings.Repeat("answer", 30),
	})

	var attribution AnalyticsUserAttribution
	require.NoError(t, DB.Where("user_id = ?", 9003).First(&attribution).Error)
	require.LessOrEqual(t, len(attribution.VisitorID), 128)
	require.LessOrEqual(t, len(attribution.SessionID), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(attribution.FirstSource), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(attribution.FirstMedium), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(attribution.FirstCampaign), 128)
	require.LessOrEqual(t, len(attribution.FirstAdID), 128)
	require.LessOrEqual(t, utf8.RuneCountInString(attribution.FirstAnswerSlug), 128)
	require.True(t, strings.HasPrefix(attribution.VisitorID, analyticsIdentityHashPrefix))
	require.True(t, strings.HasPrefix(attribution.FirstAdID, analyticsIdentityHashPrefix))
}

func TestBuildBusinessFunnelAggregatesGEOAnswersAndCrawlerClaims(t *testing.T) {
	truncateTables(t)
	previousRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7
	t.Cleanup(func() { operation_setting.USDExchangeRate = previousRate })

	base := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC).Unix()
	eventKey := "geo_answer:claude-fable-5-price"
	events := []*AnalyticsEvent{
		{EventID: "legacy-geo-home-view", EventType: AnalyticsEventPageView, EventKey: "geo_answer:home", EventLabel: "BeefAPI 首页", CreatedAt: base},
		{EventID: "legacy-geo-pricing-view", EventType: AnalyticsEventPageView, EventKey: "geo_answer:pricing", EventLabel: "BeefAPI 实时公开价格", CreatedAt: base},
		{EventID: "legacy-geo-index-view", EventType: AnalyticsEventPageView, EventKey: "geo_answer:index", EventLabel: "BeefAPI 答案中心", CreatedAt: base},
		{EventID: "geo-agent-oai-1", EventType: AnalyticsEventAgentFetch, EventKey: eventKey, EventLabel: "Claude Fable 5 多少钱", Source: "OAI-SearchBot", CreatedAt: base},
		{EventID: "geo-agent-oai-2", EventType: AnalyticsEventAgentFetch, EventKey: eventKey, EventLabel: "Claude Fable 5 多少钱", Source: "OAI-SearchBot", CreatedAt: base + 1},
		{EventID: "geo-agent-doubao", EventType: AnalyticsEventAgentFetch, EventKey: eventKey, EventLabel: "Claude Fable 5 多少钱", Source: "Bytespider", CreatedAt: base + 2},
		{EventID: "geo-view", EventType: AnalyticsEventPageView, EventKey: eventKey, EventLabel: "Claude Fable 5 多少钱", Source: "chatgpt.com", CreatedAt: base + 3},
		{EventID: "geo-click", EventType: AnalyticsEventClick, EventKey: eventKey, EventLabel: "Claude Fable 5 多少钱", Source: "chatgpt.com", CreatedAt: base + 4},
		{EventID: "geo-register", EventType: AnalyticsEventRegister, EventKey: eventKey, UserID: 9002, Source: "chatgpt.com", CreatedAt: base + 5},
		{EventID: "geo-first-success", EventType: AnalyticsEventFirstSuccessfulRequest, EventKey: eventKey, UserID: 9002, Source: "chatgpt.com", CreatedAt: base + 6},
		{EventID: "geo-topup", EventType: AnalyticsEventTopUp, EventKey: eventKey, UserID: 9002, Source: "chatgpt.com", AmountCNY: 100, CreatedAt: base + 7},
		{EventID: "geo-subscription", EventType: AnalyticsEventSubscription, EventKey: eventKey, UserID: 9002, Source: "chatgpt.com", AmountUSD: 2, CreatedAt: base + 8},
	}
	for _, event := range events {
		require.NoError(t, RecordAnalyticsEvent(event))
	}

	response, err := BuildBusinessFunnel(BusinessDateRange{
		StartTimestamp: base - 1,
		EndTimestamp:   base + 60,
		StartDate:      "2026-07-15",
		EndDate:        "2026-07-15",
	})
	require.NoError(t, err)
	require.Len(t, response.GEO.Pages, 1)
	page := response.GEO.Pages[0]
	require.Equal(t, "claude-fable-5-price", page.Slug)
	require.EqualValues(t, 3, page.AgentFetches)
	require.EqualValues(t, 1, page.Views)
	require.EqualValues(t, 1, page.CTAClicks)
	require.EqualValues(t, 1, page.Registrations)
	require.EqualValues(t, 1, page.FirstSuccessfulRequests)
	require.EqualValues(t, 1, page.PaidUsers)
	require.InDelta(t, 114, page.RevenueCNYEquivalent, 0.000001)
	require.Len(t, response.GEO.Crawlers, 2)
	require.Equal(t, "OAI-SearchBot", response.GEO.Crawlers[0].Name)
	require.EqualValues(t, 2, response.GEO.Crawlers[0].Requests)
	require.Len(t, response.GEO.Funnel, 5)
	require.EqualValues(t, 1, response.GEO.Funnel[3].Count)

	chatGPT := requireBusinessSourceROI(t, response.SourceROI, "ChatGPT")
	require.EqualValues(t, 1, chatGPT.FirstSuccessfulRequests)
}

func TestBusinessSourceROIMetadataRecognizesAIReferrers(t *testing.T) {
	tests := []struct {
		source string
		want   string
	}{
		{source: "https://chatgpt.com/c/abc", want: "ChatGPT"},
		{source: "www.doubao.com", want: "豆包"},
		{source: "https://gemini.google.com/app/abc", want: "Gemini"},
		{source: "https://claude.ai/chat/abc", want: "Claude"},
		{source: "https://copilot.microsoft.com/chats/abc", want: "Microsoft Copilot"},
		{source: "https://grok.com/c/abc", want: "Grok"},
		{source: "https://poe.com/chat/abc", want: "Poe"},
		{source: "https://you.com/search?q=abc", want: "You.com"},
	}
	for _, test := range tests {
		t.Run(test.want, func(t *testing.T) {
			meta := businessSourceROIMetadataForEvent(test.source, "", "", "", "", "")
			require.Equal(t, test.want, meta.Source)
			require.Equal(t, businessSourceCategorySearch, meta.Category)
		})
	}

	label, category := businessDirectLandingLabel("/answers/what-is-beefapi?from=test")
	require.Equal(t, "GEO 答案页", label)
	require.Equal(t, businessSourceCategorySearch, category)
}

func metadataStringValue(t *testing.T, raw string, key string) string {
	t.Helper()
	value := map[string]string{}
	require.NoError(t, common.UnmarshalJsonStr(raw, &value))
	return value[key]
}

func requireBusinessActivity(t *testing.T, activities []BusinessActivitySummary, key string) BusinessActivitySummary {
	t.Helper()
	for _, activity := range activities {
		if activity.Key == key {
			return activity
		}
	}
	require.Failf(t, "activity not found", "key=%s", key)
	return BusinessActivitySummary{}
}

func requireBusinessSourceROI(t *testing.T, sources []BusinessSourceROI, source string) BusinessSourceROI {
	t.Helper()
	for _, item := range sources {
		if item.Source == source {
			return item
		}
	}
	require.Failf(t, "source ROI not found", "source=%s", source)
	return BusinessSourceROI{}
}

func requireBusinessCostBreakdown(t *testing.T, costs []BusinessCostBreakdown, category, source string) BusinessCostBreakdown {
	t.Helper()
	for _, item := range costs {
		if item.Category == category && item.Source == source {
			return item
		}
	}
	require.Failf(t, "cost breakdown not found", "category=%s source=%s", category, source)
	return BusinessCostBreakdown{}
}
