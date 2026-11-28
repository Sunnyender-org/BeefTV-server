package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func seedJourneyEvent(t *testing.T, visitorID, sessionID, eventType, eventKey, path, market string, createdAt int64) *AnalyticsEvent {
	t.Helper()
	event := &AnalyticsEvent{
		EventID:   visitorID + ":" + eventType + ":" + eventKey + ":" + path + ":" + common.GetUUID(),
		EventType: eventType,
		EventKey:  eventKey,
		VisitorID: visitorID,
		SessionID: sessionID,
		Path:      path,
		Market:    market,
		Source:    "direct",
		CreatedAt: createdAt,
	}
	require.NoError(t, DB.Create(event).Error)
	return event
}

func journeyTestRange(start, end int64) BusinessDateRange {
	return BusinessDateRange{
		StartDate:      "2026-09-01",
		EndDate:        "2026-09-30",
		StartTimestamp: start,
		EndTimestamp:   end,
		Timezone:       "Asia/Shanghai",
	}
}

func TestBuildBusinessJourneyDerivesStagesFromPersonEventsAndPaymentFacts(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_000_000)
	seedJourneyEvent(t, "v1", "s1", AnalyticsEventPageView, "", "/", "global", t0)
	seedJourneyEvent(t, "v1", "s1", AnalyticsEventEntryClick, analyticsEntryOnlineExperience, "/pricing", "global", t0+10)
	seedJourneyEvent(t, "v1", "s1", AnalyticsEventRegister, "", "/login", "global", t0+20)
	seedJourneyEvent(t, "v1", "s1", AnalyticsEventModelSuccess, "", "/v1/chat", "global", t0+30)
	seedJourneyEvent(t, "v2", "s2", AnalyticsEventPageView, "", "/pricing", "global", t0+10)

	require.NoError(t, DB.Create(&AnalyticsUserAttribution{
		UserID:       41,
		VisitorID:    "v1",
		SessionID:    "s1",
		RegisteredAt: t0 + 20,
	}).Error)
	require.NoError(t, DB.Create(&User{Id: 41, Username: "journey-buyer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId:        41,
		Money:         100,
		TradeNo:       "journey-topup-1",
		PaymentMethod: "stripe",
		ProductType:   "global_credit",
		Status:        common.TopUpStatusSuccess,
		CreateTime:    t0 + 40,
		CompleteTime:  t0 + 40,
	}).Error)

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketGlobal,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, response.Total)
	require.Len(t, response.Items, 2)

	byVisitor := map[string]BusinessJourneyVisit{}
	for _, item := range response.Items {
		byVisitor[item.VisitorID] = item
	}

	registered := byVisitor["v1"]
	require.True(t, registered.Registered)
	require.True(t, registered.Paid)
	require.Equal(t, 41, registered.UserID)
	require.Equal(t, "journey-buyer", registered.Username)
	require.EqualValues(t, 100, registered.PaidAmountUSD)
	require.Equal(t, t0+40, registered.FirstPaidAt)
	require.Equal(t, BusinessJourneyStagePaid, registered.LastStage)
	require.Equal(t,
		[]string{BusinessJourneyStageVisit, BusinessJourneyStageInterest, BusinessJourneyStageRegistered, BusinessJourneyStageFirstCall, BusinessJourneyStagePaid},
		registered.Stages)
	require.Contains(t, registered.StepKeys, analyticsEntryOnlineExperience)
	require.Equal(t, 1, registered.Sessions)

	anonymous := byVisitor["v2"]
	require.False(t, anonymous.Registered)
	require.False(t, anonymous.Paid)
	require.Equal(t, []string{BusinessJourneyStageVisit}, anonymous.Stages)
	require.Equal(t, BusinessJourneyStageVisit, anonymous.LastStage)
	require.Equal(t, "/pricing", anonymous.LastPath)

	require.EqualValues(t, 2, response.Totals.Visitors)
	require.EqualValues(t, 1, response.Totals.RegisteredVisitors)
	require.EqualValues(t, 1, response.Totals.PaidVisitors)
	require.InDelta(t, 1.0, response.Totals.RegisteredToPaidRate, 0.0001)

	stageCounts := map[string]int64{}
	for _, stage := range response.Stages {
		stageCounts[stage.Key] = stage.Visitors
	}
	require.EqualValues(t, 2, stageCounts[BusinessJourneyStageVisit])
	require.EqualValues(t, 1, stageCounts[BusinessJourneyStageInterest])
	require.EqualValues(t, 1, stageCounts[BusinessJourneyStageRegistered])
	require.EqualValues(t, 1, stageCounts[BusinessJourneyStageFirstCall])
	require.EqualValues(t, 1, stageCounts[BusinessJourneyStagePaid])
}

func TestBuildBusinessJourneyCountsPeopleNotEvents(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_100_000)
	for index := int64(0); index < 5; index++ {
		seedJourneyEvent(t, "noisy-visitor", "s1", AnalyticsEventPageView, "", "/", "domestic", t0+index)
	}
	seedJourneyEvent(t, "quiet-visitor", "s2", AnalyticsEventPageView, "", "/pricing", "domestic", t0)

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketDomestic,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, response.Totals.Visitors)
	require.EqualValues(t, 2, response.Stages[0].Visitors)
	for _, item := range response.Items {
		if item.VisitorID == "noisy-visitor" {
			require.Equal(t, 5, item.Events)
		}
	}
}

func TestBuildBusinessJourneyMarketFilterExcludesOtherSites(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_200_000)
	seedJourneyEvent(t, "global-visitor", "s1", AnalyticsEventPageView, "", "/", "global", t0)
	seedJourneyEvent(t, "domestic-visitor", "s2", AnalyticsEventPageView, "", "/", "domestic", t0+1)

	global, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketGlobal,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, global.Total)
	require.Equal(t, "global-visitor", global.Items[0].VisitorID)

	consolidated, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketConsolidated,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, consolidated.Total)
}

func TestBuildBusinessJourneySegmentFilterAndPendingTopUp(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_300_000)
	seedJourneyEvent(t, "pending-visitor", "s1", AnalyticsEventPageView, "", "/", "global", t0)
	seedJourneyEvent(t, "pending-visitor", "s1", AnalyticsEventRegister, "", "/login", "global", t0+1)
	require.NoError(t, DB.Create(&AnalyticsUserAttribution{UserID: 7, VisitorID: "pending-visitor", SessionID: "s1", RegisteredAt: t0 + 1}).Error)
	// A pending order is not revenue: the journey must stay "not paid".
	require.NoError(t, DB.Create(&TopUp{
		UserId:        7,
		Money:         100,
		TradeNo:       "journey-topup-pending",
		PaymentMethod: "stripe",
		ProductType:   "global_credit",
		Status:        "pending",
		CreateTime:    t0 + 2,
	}).Error)

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketGlobal,
		Segment:   BusinessJourneySegmentRegistered,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, response.Total)
	require.False(t, response.Items[0].Paid)
	require.Equal(t, []string{BusinessJourneyStageVisit, BusinessJourneyStageRegistered}, response.Items[0].Stages)

	paidOnly, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketGlobal,
		Segment:   BusinessJourneySegmentPaid,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 0, paidOnly.Total)
}

func TestBuildBusinessJourneySubscriptionCountsAsPaidFact(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_400_000)
	seedJourneyEvent(t, "subscriber", "s1", AnalyticsEventPageView, "", "/", "domestic", t0)
	seedJourneyEvent(t, "subscriber", "s1", AnalyticsEventRegister, "", "/login", "domestic", t0+1)
	require.NoError(t, DB.Create(&AnalyticsUserAttribution{UserID: 8, VisitorID: "subscriber", SessionID: "s1", RegisteredAt: t0 + 1}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId:        8,
		PlanId:        1,
		Money:         30,
		TradeNo:       "journey-sub-1",
		PaymentMethod: "alipay",
		Status:        common.TopUpStatusSuccess,
		CreateTime:    t0 + 2,
		CompleteTime:  t0 + 2,
	}).Error)

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketConsolidated,
		Segment:   BusinessJourneySegmentPaid,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, response.Total)
	require.True(t, response.Items[0].Paid)
	require.Equal(t, t0+2, response.Items[0].FirstPaidAt)
	require.InDelta(t, 30, response.Items[0].PaidAmountCNY, 0.0001)
}

// The journey amount must follow the same provider→currency rule as the revenue
// views, otherwise the per-person number contradicts 经营复盘 for the same user.
func TestBuildBusinessJourneySubscriptionAmountFollowsProviderCurrency(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_450_000)
	orders := []struct {
		userID  int
		visitor string
		tradeNo string
		method  string
		money   float64
		wantCNY float64
		wantUSD float64
	}{
		{userID: 91, visitor: "infini-visitor", tradeNo: "sub-infini", method: "infini", money: 20, wantCNY: 0, wantUSD: 20},
		{userID: 92, visitor: "stripe-visitor", tradeNo: "sub-stripe", method: "stripe", money: 20, wantCNY: 0, wantUSD: 0},
		{userID: 93, visitor: "epay-visitor", tradeNo: "sub-epay", method: "alipay", money: 68, wantCNY: 68, wantUSD: 0},
	}
	for index, order := range orders {
		e := seedJourneyEvent(t, order.visitor, "s1", AnalyticsEventPageView, "", "/", "global", t0+int64(index))
		require.NoError(t, DB.Model(e).Update("user_id", order.userID).Error)
		require.NoError(t, DB.Create(&AnalyticsUserAttribution{UserID: order.userID, VisitorID: order.visitor, SessionID: "s1", RegisteredAt: t0 + 1}).Error)
		require.NoError(t, DB.Create(&SubscriptionOrder{
			UserId:        order.userID,
			PlanId:        1,
			Money:         order.money,
			TradeNo:       order.tradeNo,
			PaymentMethod: order.method,
			Status:        common.TopUpStatusSuccess,
			CreateTime:    t0 + 5,
			CompleteTime:  t0 + 5,
		}).Error)
	}

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketConsolidated,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)

	byVisitor := map[string]BusinessJourneyVisit{}
	for _, item := range response.Items {
		byVisitor[item.VisitorID] = item
	}
	for _, order := range orders {
		item := byVisitor[order.visitor]
		require.True(t, item.Paid, order.visitor)
		require.InDelta(t, order.wantCNY, item.PaidAmountCNY, 0.0001, order.visitor)
		require.InDelta(t, order.wantUSD, item.PaidAmountUSD, 0.0001, order.visitor)
	}
	// stripe/creem cannot be attributed to a currency, so they must not create
	// a fake amount in either currency.
	require.Zero(t, byVisitor["stripe-visitor"].PaidAmountCNY)
	require.Zero(t, byVisitor["stripe-visitor"].PaidAmountUSD)
}

// A legacy (pre-canonicalisation) key must land in the same stage in the row
// tags and in the header funnel, otherwise the two halves of one screen
// disagree and 注册 conversion can exceed 100%.
func TestBuildBusinessJourneyFunnelAgreesWithRowStagesForLegacyKeys(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_470_000)
	seedJourneyEvent(t, "legacy-key-visitor", "s1", AnalyticsEventPageView, "", "/", "global", t0)
	// Written before server-side canonicalisation: an alias with mixed case.
	seedJourneyEvent(t, "legacy-key-visitor", "s1", AnalyticsEventEntryClick, "Register", "/register", "global", t0+1)
	seedJourneyEvent(t, "legacy-key-visitor", "s1", AnalyticsEventRegister, "", "/login", "global", t0+2)
	seedJourneyEvent(t, "plain-visitor", "s2", AnalyticsEventPageView, "", "/", "global", t0)

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0-100, t0+1000),
		Market:    BusinessMarketGlobal,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)

	byKey := map[string]int64{}
	for _, stage := range response.Stages {
		byKey[stage.Key] = stage.Visitors
	}
	require.EqualValues(t, 1, byKey[BusinessJourneyStageInterest])
	require.EqualValues(t, 2, byKey[BusinessJourneyStageVisit])

	var row BusinessJourneyVisit
	for _, item := range response.Items {
		if item.VisitorID == "legacy-key-visitor" {
			row = item
		}
	}
	require.Contains(t, row.Stages, BusinessJourneyStageInterest)
	require.Equal(t, []string{BusinessAnalyticsEntrySignupStart}, row.StepKeys)
	for _, stage := range response.Stages {
		if stage.Key == BusinessJourneyStageRegistered {
			require.LessOrEqual(t, stage.ConversionFromPrevious, 1.0)
		}
	}
}

func TestBuildBusinessJourneyReturningVisitorsUseBoundedLookback(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_480_000)
	const day = int64(24 * 60 * 60)
	// 10 days earlier: a genuine return visit.
	seedJourneyEvent(t, "recent-return", "s-old", AnalyticsEventPageView, "", "/", "global", t0-10*day)
	seedJourneyEvent(t, "recent-return", "s1", AnalyticsEventPageView, "", "/", "global", t0+1)
	// 200 days earlier: outside the bounded lookback, and must not be counted.
	seedJourneyEvent(t, "ancient-return", "s-old", AnalyticsEventPageView, "", "/", "global", t0-200*day)
	seedJourneyEvent(t, "ancient-return", "s1", AnalyticsEventPageView, "", "/", "global", t0+1)

	response, err := BuildBusinessJourney(BusinessJourneyQuery{
		DateRange: journeyTestRange(t0, t0+1000),
		Market:    BusinessMarketGlobal,
		Segment:   BusinessJourneySegmentAll,
		Limit:     20,
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, response.Totals.Visitors)
	require.EqualValues(t, 1, response.Totals.ReturningVisitors)
}

func TestBuildBusinessJourneyTimelineOrdersStepsAndLabels(t *testing.T) {
	truncateTables(t)

	const t0 = int64(1_780_500_000)
	seedJourneyEvent(t, "timeline-visitor", "s1", AnalyticsEventPageView, "", "/", "global", t0)
	seedJourneyEvent(t, "timeline-visitor", "s1", AnalyticsEventClick, "", "/pricing", "global", t0+1)
	seedJourneyEvent(t, "timeline-visitor", "s1", AnalyticsEventEntryClick, analyticsEntryOnlineExperience, "/pricing", "global", t0+2)
	seedJourneyEvent(t, "timeline-visitor", "s2", AnalyticsEventRegister, "", "/login", "global", t0+3)

	timeline, err := BuildBusinessJourneyTimeline("timeline-visitor", journeyTestRange(t0-100, t0+1000))
	require.NoError(t, err)
	require.False(t, timeline.Truncated)
	require.Len(t, timeline.Events, 4)
	require.Equal(t, t0, timeline.Events[0].CreatedAt)
	require.Equal(t, BusinessJourneyStageVisit, timeline.Events[0].Stage)
	require.Equal(t, "访问 /", timeline.Events[0].Label)
	require.Equal(t, "点击", timeline.Events[1].Label)
	require.Equal(t, "", timeline.Events[1].Stage)
	require.Equal(t, BusinessJourneyStageInterest, timeline.Events[2].Stage)
	require.Equal(t, "点击入口 在线体验", timeline.Events[2].Label)
	require.Equal(t, BusinessJourneyStageRegistered, timeline.Events[3].Stage)
	require.Equal(t, []string{BusinessJourneyStageVisit, BusinessJourneyStageInterest, BusinessJourneyStageRegistered}, timeline.Stages)
	require.Equal(t, BusinessJourneyStageRegistered, timeline.LastStage)
}

func TestBuildBusinessJourneyTimelineRequiresVisitor(t *testing.T) {
	truncateTables(t)

	_, err := BuildBusinessJourneyTimeline("   ", journeyTestRange(0, 10))
	require.ErrorIs(t, err, errBusinessJourneyVisitorRequired)
}

func TestCanonicalAnalyticsEntryKeyKeepsOneStepVocabulary(t *testing.T) {
	require.Equal(t, "console_dashboard", CanonicalAnalyticsEntryKey("Dashboard"))
	require.Equal(t, "topup", CanonicalAnalyticsEntryKey(" billing "))
	require.Equal(t, BusinessAnalyticsEntryKeyCreate, CanonicalAnalyticsEntryKey("create_api_key"))
	require.Equal(t, BusinessAnalyticsEntrySignupStart, CanonicalAnalyticsEntryKey("Register"))
	require.Equal(t, "", CanonicalAnalyticsEntryKey("   "))
	require.Equal(t, "custom_step", CanonicalAnalyticsEntryKey("Custom_Step"))
}
