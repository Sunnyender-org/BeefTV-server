package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// Fixtures deliberately use authenticated users without attribution rows unless
// a scenario explicitly concerns registration. Browser identity is not account identity.
func journeyV1User(t *testing.T, id int, role int) {
	t.Helper()
	require.NoError(t, DB.Create(&User{Id: id, Username: fmt.Sprintf("journey-v1-%d", id), Password: "x", AffCode: fmt.Sprintf("journey-v1-%d", id), Role: role, Status: common.UserStatusEnabled}).Error)
}

func journeyV1Event(t *testing.T, uid int, visitor, session, kind, key, path, market string, at int64) *AnalyticsEvent {
	t.Helper()
	event := &AnalyticsEvent{EventID: common.GetUUID(), UserID: uid, VisitorID: visitor, SessionID: session, EventType: kind, EventKey: key, Path: path, Market: market, CreatedAt: at, Source: "direct"}
	require.NoError(t, DB.Create(event).Error)
	return event
}

func journeyV1Range(start, end time.Time) BusinessDateRange {
	return BusinessDateRange{StartDate: start.Format("2006-01-02"), EndDate: end.Format("2006-01-02"), StartTimestamp: start.Unix(), EndTimestamp: end.Unix(), Timezone: start.Location().String()}
}

func journeyV1Query(start, end time.Time) BusinessJourneyQuery {
	return BusinessJourneyQuery{DateRange: journeyV1Range(start, end), Market: BusinessMarketGlobal, View: "users", Segment: "all", Funnel: "activation", WindowDays: 7, Cohort: "register", Limit: 100}
}

func journeyV1GlobalPayment(t *testing.T, uid int, at int64, dollars float64) {
	t.Helper()
	topup := &TopUp{UserId: uid, TradeNo: common.GetUUID(), ProductType: "global_credit", Money: dollars, PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CreateTime: at - 60, CompleteTime: at}
	require.NoError(t, DB.Create(topup).Error)
	require.NoError(t, DB.Create(&PaymentTransaction{UserID: uid, TopUpID: topup.Id, Provider: "stripe", Market: BusinessMarketGlobal, SiteVariant: "global", PricebookID: "global_usd_v1", ProductID: "global-credit-flexible", PaymentCurrency: "USD", PaymentAmountMinor: int64(dollars * 100), Status: PaymentStatusPaid, CreatedAt: at - 60, PaidAt: at}).Error)
}

// JSON assertions bind the public contract without depending on internal helper
// or aggregate field names. They also ensure a zero-denominator rate remains null.
type journeyV1RetentionMetric struct {
	Eligible int64    `json:"eligible"`
	Retained int64    `json:"retained"`
	Rate     *float64 `json:"rate"`
}

type journeyV1InsightsJSON struct {
	Funnel struct {
		Eligible       int64    `json:"eligible"`
		Converted      int64    `json:"converted"`
		Pending        int64    `json:"pending"`
		ConversionRate *float64 `json:"conversion_rate"`
	} `json:"funnel"`
	Retention []struct {
		Date    string                   `json:"cohort_date"`
		Kind    string                   `json:"cohort_kind"`
		Size    int64                    `json:"size"`
		WebD1   journeyV1RetentionMetric `json:"web_d1"`
		WebD7   journeyV1RetentionMetric `json:"web_d7"`
		UsageD1 journeyV1RetentionMetric `json:"usage_d1"`
		UsageD7 journeyV1RetentionMetric `json:"usage_d7"`
	} `json:"retention"`
}

func journeyV1Insights(t *testing.T, q BusinessJourneyQuery, now time.Time) journeyV1InsightsJSON {
	t.Helper()
	value, err := BuildBusinessJourneyInsights(q, now.Location(), now.Unix())
	require.NoError(t, err)
	data, err := common.Marshal(value)
	require.NoError(t, err)
	var result journeyV1InsightsJSON
	require.NoError(t, common.Unmarshal(data, &result))
	return result
}

func TestJourneyV1AcceptanceAuthenticatedBuyerWithoutRegistrationAttribution(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	journeyV1User(t, 101, common.RoleCommonUser)
	journeyV1Event(t, 101, "buyer-browser", "buyer-session", AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	journeyV1GlobalPayment(t, 101, start.Add(-24*time.Hour).Unix(), 10)
	journeyV1GlobalPayment(t, 101, start.Add(2*time.Hour).Unix(), 5)
	journeyV1Event(t, 101, "buyer-browser", "buyer-session", AnalyticsEventEntryClick, "usage_logs", "/console/log", BusinessMarketGlobal, start.Add(3*time.Hour).Unix())

	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	row := result.Items[0]
	require.True(t, row.Registered, "authentication proves account existence even with no registration event")
	require.Zero(t, row.RegisteredAt, "missing historical registration time must not be invented")
	require.Equal(t, 101, row.UserID)
	require.True(t, row.Paid)
	require.InDelta(t, 15, row.PaidAmountUSD, 0.000001, "linked payment and top-up are one order")
	require.InDelta(t, 5, row.PeriodPaidAmountUSD, 0.000001)
	require.Equal(t, BusinessJourneyStagePaid, row.LastStage)
	require.Equal(t, "/console/log", row.LastActionPath)
	require.Equal(t, start.Add(3*time.Hour).Unix(), row.LastActionAt)
	require.NotEmpty(t, row.LastAction)
}

func TestJourneyV1AcceptanceMarketScopedPaymentFacts(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	journeyV1User(t, 102, common.RoleCommonUser)
	journeyV1Event(t, 102, "market-browser", "market-session", AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	// A USD method on a domestic order is not a Global order. User group is not a market stamp.
	require.NoError(t, DB.Create(&TopUp{UserId: 102, TradeNo: "domestic-stripe", Money: 70, PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix()}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: 102, TradeNo: "enterprise", ProductType: TopUpProductTypeEnterpriseCredit, Money: 90, PaymentMethod: "alipay", Status: common.TopUpStatusSuccess, CompleteTime: start.Add(time.Hour).Unix()}).Error)
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	require.False(t, result.Items[0].Paid, "domestic and enterprise payments must not label a Global account paid")
	require.Zero(t, result.Items[0].PaidAmountUSD)
	require.Zero(t, result.Items[0].PaidAmountCNY)
	journeyV1GlobalPayment(t, 102, start.Add(2*time.Hour).Unix(), 10)
	result, err = BuildBusinessJourney(q)
	require.NoError(t, err)
	require.InDelta(t, 10, result.Items[0].PaidAmountUSD, 0.000001)
	require.Zero(t, result.Items[0].PaidAmountCNY)
}

func TestJourneyV1AcceptanceSharedBrowserNeverReassignsAccountHistory(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	journeyV1User(t, 103, common.RoleCommonUser)
	journeyV1User(t, 104, common.RoleCommonUser)
	at := start.Add(time.Hour).Unix()
	// The same browser and session has authenticated A, an ambiguous anonymous
	// segment, then B. Only positive identity evidence belongs to each account.
	journeyV1Event(t, 103, "shared", "shared-session", AnalyticsEventPageView, "", "/account-a", BusinessMarketGlobal, at)
	journeyV1Event(t, 0, "shared", "shared-session", AnalyticsEventPageView, "", "/ambiguous", BusinessMarketGlobal, at+10)
	journeyV1Event(t, 104, "shared", "shared-session", AnalyticsEventPageView, "", "/account-b", BusinessMarketGlobal, at+20)
	journeyV1GlobalPayment(t, 104, at+30, 10)
	q.View = "visitors"
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	require.True(t, result.Items[0].IdentityConflict)
	require.Zero(t, result.Items[0].UserID)
	require.False(t, result.Items[0].Paid, "conflicted visitor must not inherit B's account payment")
	for _, tc := range []struct {
		user       int
		own, other string
	}{{103, "/account-a", "/account-b"}, {104, "/account-b", "/account-a"}} {
		timeline, err := BuildBusinessJourneyTimelineQuery(BusinessJourneyTimelineQuery{DateRange: q.DateRange, Market: BusinessMarketGlobal, UserID: tc.user, Limit: 100})
		require.NoError(t, err)
		paths := []string{}
		for _, event := range timeline.Events {
			paths = append(paths, event.Path)
		}
		require.Contains(t, paths, tc.own)
		require.NotContains(t, paths, tc.other)
		require.NotContains(t, paths, "/ambiguous", "same-session anonymous data cannot be attached when identity switched")
	}
}

func TestJourneyV1AcceptanceAccountDedupAcrossBrowsersAndInternalFilter(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	for _, id := range []int{105, 106, 1, 2} {
		role := common.RoleCommonUser
		if id == 106 {
			role = common.RoleAdminUser
		}
		journeyV1User(t, id, role)
		journeyV1Event(t, id, fmt.Sprintf("browser-%d", id), fmt.Sprintf("session-%d", id), AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	}
	journeyV1Event(t, 105, "second-device", "second-session", AnalyticsEventPageView, "", "/console/log", BusinessMarketGlobal, start.Add(2*time.Hour).Unix())
	journeyV1Event(t, 0, "unknown-anonymous", "anon-session", AnalyticsEventPageView, "", "/pricing", BusinessMarketGlobal, start.Add(2*time.Hour).Unix())
	journeyV1GlobalPayment(t, 105, start.Add(3*time.Hour).Unix(), 10)
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Total)
	require.Len(t, result.Items, 1)
	require.Equal(t, "u:105", result.Items[0].PersonKey)
	require.Equal(t, 2, result.Items[0].Events)
	require.InDelta(t, 10, result.Items[0].PaidAmountUSD, 0.000001)
	q.IncludeInternal = true
	result, err = BuildBusinessJourney(q)
	require.NoError(t, err)
	require.EqualValues(t, 4, result.Total)
	q.IncludeInternal = false
	q.View = "visitors"
	result, err = BuildBusinessJourney(q)
	require.NoError(t, err)
	visitors := []string{}
	for _, row := range result.Items {
		visitors = append(visitors, row.VisitorID)
	}
	require.Contains(t, visitors, "unknown-anonymous", "unknown traffic must not be guessed internal")
	require.NotContains(t, visitors, "browser-106")
	require.NotContains(t, visitors, "browser-1")
	require.NotContains(t, visitors, "browser-2")
}

func TestJourneyV1AcceptanceOrderedActivationAndMatureObservationWindow(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	now := start.AddDate(0, 0, 10)
	q := journeyV1Query(start, now.Add(-time.Second))
	registered := start.Add(12 * time.Hour)
	for _, uid := range []int{201, 202, 203, 204, 205} {
		journeyV1User(t, uid, common.RoleCommonUser)
		registration := registered
		if uid == 205 {
			registration = now.Add(-24 * time.Hour)
		}
		journeyV1Event(t, uid, fmt.Sprintf("activation-%d", uid), fmt.Sprintf("activation-session-%d", uid), AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, registration.Unix())
	}
	// Only 201 activated after registration inside seven days. All facts below
	// are retained; ordering and cohort selection must decide their meaning.
	journeyV1Event(t, 201, "activation-201", "activation-session-201", "model_success", "", "/v1/responses", BusinessMarketGlobal, registered.Add(time.Hour).Unix())
	journeyV1Event(t, 202, "activation-202", "activation-session-202", "model_success", "", "/v1/responses", BusinessMarketGlobal, registered.Add(-time.Hour).Unix())
	journeyV1Event(t, 203, "activation-203", "activation-session-203", "model_success", "", "/v1/responses", BusinessMarketGlobal, registered.AddDate(0, 0, 8).Unix())
	journeyV1Event(t, 204, "activation-204", "activation-session-204", AnalyticsEventFirstSuccessfulRequest, "", "/v1/responses", BusinessMarketGlobal, registered.Add(time.Hour).Unix())
	result := journeyV1Insights(t, q, now)
	require.EqualValues(t, 4, result.Funnel.Eligible)
	require.EqualValues(t, 1, result.Funnel.Converted)
	require.EqualValues(t, 1, result.Funnel.Pending)
	require.NotNil(t, result.Funnel.ConversionRate)
	require.InDelta(t, 0.25, *result.Funnel.ConversionRate, 0.000001)
}

func TestJourneyV1AcceptancePaymentIsFirstOrderedRealPayment(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	now := start.AddDate(0, 0, 10)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	q.Funnel = "payment"
	registered := start.Add(12 * time.Hour).Unix()
	for _, uid := range []int{211, 212, 213, 214} {
		journeyV1User(t, uid, common.RoleCommonUser)
		journeyV1Event(t, uid, fmt.Sprintf("payment-%d", uid), fmt.Sprintf("payment-session-%d", uid), AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, registered)
	}
	journeyV1GlobalPayment(t, 211, registered+24*3600, 10)
	journeyV1GlobalPayment(t, 212, registered-24*3600, 5)
	journeyV1GlobalPayment(t, 212, registered+24*3600, 10)
	require.NoError(t, DB.Create(&TopUp{UserId: 213, TradeNo: "cohort-domestic", Money: 10, PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CompleteTime: registered + 3600}).Error)
	// A credit grant / telemetry claim is not a real payment fact.
	journeyV1Event(t, 214, "payment-214", "payment-session-214", AnalyticsEventTopUp, "", "/tester", BusinessMarketGlobal, registered+3600)
	result := journeyV1Insights(t, q, now)
	require.EqualValues(t, 4, result.Funnel.Eligible)
	require.EqualValues(t, 1, result.Funnel.Converted)
	require.EqualValues(t, 0, result.Funnel.Pending)
	require.NotNil(t, result.Funnel.ConversionRate)
	require.InDelta(t, 0.25, *result.Funnel.ConversionRate, 0.000001)
}

func TestJourneyV1AcceptanceD1D7WebAndUsageAreSeparateAndUseLocalDay(t *testing.T) {
	truncateTables(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, loc)
	now := start.AddDate(0, 0, 9)
	q := journeyV1Query(start, now.Add(-time.Second))
	for _, uid := range []int{301, 302, 303, 304} {
		journeyV1User(t, uid, common.RoleCommonUser)
		registration := start.Add(12 * time.Hour)
		if uid == 304 {
			registration = now.Add(-time.Hour)
		}
		journeyV1Event(t, uid, fmt.Sprintf("retention-%d", uid), fmt.Sprintf("retention-session-%d", uid), AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, registration.Unix())
	}
	// 00:01 in Shanghai is still the previous UTC date.
	journeyV1Event(t, 301, "retention-301", "d1-web", AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, start.AddDate(0, 0, 1).Add(time.Minute).Unix())
	journeyV1Event(t, 301, "retention-301", "d7-usage", "model_success", "", "/v1/responses", BusinessMarketGlobal, start.AddDate(0, 0, 7).Add(time.Hour).Unix())
	journeyV1Event(t, 302, "retention-302", "d1-usage", "model_success", "", "/v1/responses", BusinessMarketGlobal, start.AddDate(0, 0, 1).Add(time.Hour).Unix())
	journeyV1Event(t, 302, "retention-302", "d7-web", AnalyticsEventEntryClick, "console_dashboard", "/console", BusinessMarketGlobal, start.AddDate(0, 0, 7).Add(time.Hour).Unix())
	journeyV1Event(t, 303, "retention-303", "other-market", AnalyticsEventPageView, "", "/console", BusinessMarketDomestic, start.AddDate(0, 0, 1).Add(time.Hour).Unix())
	journeyV1Event(t, 303, "retention-303", "passive-exposure", AnalyticsEventEntryView, "home", "/", BusinessMarketGlobal, start.AddDate(0, 0, 7).Add(time.Hour).Unix())
	result := journeyV1Insights(t, q, now)
	foundMature, foundPending := false, false
	for _, row := range result.Retention {
		switch row.Date {
		case "2026-08-01":
			foundMature = true
			require.EqualValues(t, 3, row.Size)
			for _, metric := range []journeyV1RetentionMetric{row.WebD1, row.WebD7, row.UsageD1, row.UsageD7} {
				require.EqualValues(t, 3, metric.Eligible)
				require.EqualValues(t, 1, metric.Retained)
				require.NotNil(t, metric.Rate)
				require.InDelta(t, 1.0/3, *metric.Rate, 0.000001)
			}
		case "2026-08-09":
			foundPending = true
			require.EqualValues(t, 1, row.Size)
			for _, metric := range []journeyV1RetentionMetric{row.WebD1, row.WebD7, row.UsageD1, row.UsageD7} {
				require.Zero(t, metric.Eligible)
				require.Nil(t, metric.Rate, "immature day must be null, not zero percent")
			}
		}
	}
	require.True(t, foundMature)
	require.True(t, foundPending)
}

func TestJourneyV1AcceptanceTimelinePaginationKeepsAllEventsAndTail(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	journeyV1User(t, 401, common.RoleCommonUser)
	at := start.Add(time.Hour).Unix()
	expected := map[string]bool{}
	for i := 0; i < 620; i++ {
		event := journeyV1Event(t, 401, "long-browser", "long-session", AnalyticsEventEntryClick, "usage_logs", fmt.Sprintf("/step/%03d", i), BusinessMarketGlobal, at)
		expected[event.EventID] = true
		// Same second, different deterministic tie-break IDs. Sensitive metadata is
		// present only in storage; timeline is a safe projection.
		if i == 619 {
			require.NoError(t, DB.Model(event).Update("metadata_text", `{"api_key":"sk-must-never-leak","prompt":"private-prompt"}`).Error)
		}
	}
	journeyV1Event(t, 401, "long-browser", "domestic-session", AnalyticsEventPageView, "", "/domestic-secret", BusinessMarketDomestic, at+1)
	cursor := ""
	seen := map[string]bool{}
	lastPath := ""
	for page := 0; page < 10; page++ {
		timeline, err := BuildBusinessJourneyTimelineQuery(BusinessJourneyTimelineQuery{DateRange: q.DateRange, Market: BusinessMarketGlobal, VisitorID: "long-browser", Cursor: cursor, Limit: 100})
		require.NoError(t, err)
		require.LessOrEqual(t, len(timeline.Events), 100)
		data, err := common.Marshal(timeline)
		require.NoError(t, err)
		require.NotContains(t, string(data), "sk-must-never-leak")
		require.NotContains(t, string(data), "private-prompt")
		for _, event := range timeline.Events {
			require.Equal(t, BusinessMarketGlobal, event.Market)
			require.True(t, expected[event.EventID], "unexpected event %q", event.EventID)
			require.False(t, seen[event.EventID], "repeated event %q across cursor pages", event.EventID)
			seen[event.EventID] = true
			lastPath = event.Path
		}
		if !timeline.HasMore {
			require.Empty(t, timeline.NextCursor)
			break
		}
		require.NotEmpty(t, timeline.NextCursor)
		require.NotEqual(t, cursor, timeline.NextCursor, "cursor must advance")
		cursor = timeline.NextCursor
	}
	require.Len(t, seen, 620)
	require.Equal(t, "/step/619", lastPath)
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	require.Equal(t, "/step/619", result.Items[0].LastActionPath)
}

func TestJourneyV1AcceptanceTimelineUsesOccurrenceBeforeNetworkArrival(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	journeyV1User(t, 402, common.RoleCommonUser)
	at := start.Add(time.Hour).Unix()
	// Billing arrived first; Dashboard was buffered and received later.
	billing := journeyV1Event(t, 402, "out-of-order", "ordered-session", AnalyticsEventEntryClick, "topup", "/billing", BusinessMarketGlobal, at+10)
	dashboard := journeyV1Event(t, 402, "out-of-order", "ordered-session", AnalyticsEventEntryClick, "console_dashboard", "/dashboard", BusinessMarketGlobal, at+20)
	require.NoError(t, DB.Model(billing).Updates(map[string]interface{}{"occurred_at_ms": at*1000 + 2000, "sequence": 2}).Error)
	require.NoError(t, DB.Model(dashboard).Updates(map[string]interface{}{"occurred_at_ms": at*1000 + 1000, "sequence": 1}).Error)
	timeline, err := BuildBusinessJourneyTimelineQuery(BusinessJourneyTimelineQuery{DateRange: q.DateRange, Market: BusinessMarketGlobal, UserID: 402, Limit: 100})
	require.NoError(t, err)
	paths := []string{}
	for _, event := range timeline.Events {
		if strings.HasPrefix(event.Path, "/") {
			paths = append(paths, event.Path)
		}
	}
	require.Equal(t, []string{"/dashboard", "/billing"}, paths)
	require.Equal(t, "/billing", timeline.LastActionPath)
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Equal(t, "/billing", result.Items[0].LastActionPath)
}

func TestJourneyV1AcceptanceDropoffUsesSameMatureOrderedCohort(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	registration := start.Add(time.Hour).Unix()
	for _, uid := range []int{501, 502, 503} {
		journeyV1User(t, uid, common.RoleCommonUser)
		journeyV1Event(t, uid, fmt.Sprintf("dropoff-%d", uid), fmt.Sprintf("dropoff-session-%d", uid), AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, registration)
	}
	journeyV1Event(t, 501, "dropoff-501", "success", "model_success", "", "/v1/responses", BusinessMarketGlobal, registration+3600)
	journeyV1Event(t, 502, "dropoff-502", "too-late", "model_success", "", "/v1/responses", BusinessMarketGlobal, registration+8*86400)
	insights := journeyV1Insights(t, q, start.AddDate(0, 0, 10))
	require.EqualValues(t, 3, insights.Funnel.Eligible)
	require.EqualValues(t, 1, insights.Funnel.Converted)
	firstStep := 0
	q.DropoffStep = &firstStep
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	ids := []int{}
	for _, row := range result.Items {
		ids = append(ids, row.UserID)
	}
	require.ElementsMatch(t, []int{502, 503}, ids)
	require.EqualValues(t, insights.Funnel.Eligible-insights.Funnel.Converted, result.Total)
}

func TestJourneyV1AcceptanceVisitCohortStartsAtWebActivityNotEarlierAPIUse(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	q.Cohort = "visit"
	q.Funnel = "registration"
	journeyV1User(t, 504, common.RoleCommonUser)
	// API use can predate their first observed website visit. It must not create
	// a phantom website visit outside the requested acquisition cohort.
	journeyV1Event(t, 504, "", "", "model_success", "", "/v1/responses", BusinessMarketGlobal, start.Add(-24*time.Hour).Unix())
	journeyV1Event(t, 504, "web-504", "web-session-504", AnalyticsEventPageView, "", "/pricing", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	result := journeyV1Insights(t, q, start.AddDate(0, 0, 10))
	require.EqualValues(t, 1, result.Funnel.Eligible)
	require.EqualValues(t, 0, result.Funnel.Converted, "the existing account has no observed registration time")
	require.Len(t, result.Retention, 1)
	require.Equal(t, "2026-08-01", result.Retention[0].Date)
}

func TestJourneyV1AcceptancePriorSuccessfulUseIsNotForgottenByDateFilter(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	journeyV1User(t, 505, common.RoleCommonUser)
	successfulAt := start.Add(-48 * time.Hour).Unix()
	journeyV1Event(t, 505, "old-device", "old-session", "model_success", "", "/v1/responses", BusinessMarketGlobal, successfulAt)
	journeyV1Event(t, 505, "new-device", "today-session", AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	require.Equal(t, successfulAt, result.Items[0].FirstSuccessAt, "date filter must not erase already proven activation")
	require.Equal(t, 1, result.Items[0].Events, "historical success is a fact, not an activity in this period")
	q.Segment = "registered_no_success"
	result, err = BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Zero(t, result.Total)
	q.Segment = "success_unpaid"
	result, err = BuildBusinessJourney(q)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Total)
}

func TestJourneyV1AcceptanceCheckoutServerProjectionJoinsThePaidOrder(t *testing.T) {
	truncateTables(t)
	now := time.Now().UTC()
	start := now.Truncate(24 * time.Hour)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	q.Funnel = "checkout"
	journeyV1User(t, 601, common.RoleCommonUser)
	journeyV1Event(t, 601, "checkout-601", "checkout-session-601", AnalyticsEventEntryClick, "topup", "/console/topup", BusinessMarketGlobal, now.Add(-time.Minute).Unix())
	const tradeNo = "journey-acceptance-real-checkout"
	RecordAnalyticsResult("checkout_created", tradeNo, AnalyticsRequestContext{UserID: 601, VisitorID: "checkout-601", SessionID: "checkout-session-601", Market: BusinessMarketGlobal, Path: "/console/topup"})
	var recorded AnalyticsEvent
	require.NoError(t, DB.Where("user_id = ? AND event_type = ?", 601, "checkout_created").First(&recorded).Error)
	require.Equal(t, tradeNo, recorded.OrderID, "successful order creation must retain a private link to its payment fact")
	require.NoError(t, DB.Create(&TopUp{UserId: 601, TradeNo: tradeNo, ProductType: "global_credit", Money: 10, PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CompleteTime: now.Add(time.Minute).Unix()}).Error)
	result := journeyV1Insights(t, q, now.AddDate(0, 0, 8))
	require.EqualValues(t, 1, result.Funnel.Eligible)
	require.EqualValues(t, 1, result.Funnel.Converted)
}

func TestJourneyV1AcceptanceSameMillisecondCrossSessionOrderIsTransitive(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	journeyV1User(t, 602, common.RoleCommonUser)
	at := start.Add(time.Hour).Unix()
	// Arrival IDs interleave two tabs, while tab A's own sequence arrives late.
	a2 := journeyV1Event(t, 602, "tabs-602", "tab-a", AnalyticsEventEntryClick, "topup", "/a2", BusinessMarketGlobal, at)
	b1 := journeyV1Event(t, 602, "tabs-602", "tab-b", AnalyticsEventEntryClick, "topup", "/b1", BusinessMarketGlobal, at)
	a1 := journeyV1Event(t, 602, "tabs-602", "tab-a", AnalyticsEventEntryClick, "console_dashboard", "/a1", BusinessMarketGlobal, at)
	for _, pair := range []struct {
		event    *AnalyticsEvent
		sequence int64
	}{{a2, 2}, {b1, 1}, {a1, 1}} {
		require.NoError(t, DB.Model(pair.event).Updates(map[string]interface{}{"occurred_at_ms": at*1000 + 1, "sequence": pair.sequence}).Error)
	}
	timeline, err := BuildBusinessJourneyTimelineQuery(BusinessJourneyTimelineQuery{DateRange: q.DateRange, Market: BusinessMarketGlobal, UserID: 602, Limit: 100})
	require.NoError(t, err)
	aPaths := []string{}
	for _, event := range timeline.Events {
		if event.SessionID == "tab-a" {
			aPaths = append(aPaths, event.Path)
		}
	}
	require.Equal(t, []string{"/a1", "/a2"}, aPaths, "events in another tab must not break a tab's proven local sequence")
}

func TestJourneyV1AcceptanceLateBillingClickUsesOccurrenceForCheckoutOrder(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	q.Funnel = "checkout"
	journeyV1User(t, 603, common.RoleCommonUser)
	at := start.Add(time.Hour).Unix()
	billing := journeyV1Event(t, 603, "late-checkout", "late-checkout-session", AnalyticsEventEntryClick, "topup", "/console/topup", BusinessMarketGlobal, at+600)
	require.NoError(t, DB.Model(billing).Updates(map[string]interface{}{"occurred_at_ms": at * 1000, "sequence": 1}).Error)
	checkout := journeyV1Event(t, 603, "late-checkout", "late-checkout-session", "checkout_created", "checkout_created", "/console/topup", BusinessMarketGlobal, at+60)
	const order = "journey-late-checkout"
	require.NoError(t, DB.Model(checkout).Update("order_id", order).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: 603, TradeNo: order, ProductType: "global_credit", Money: 10, PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CompleteTime: at + 120}).Error)
	result := journeyV1Insights(t, q, start.AddDate(0, 0, 9))
	require.EqualValues(t, 1, result.Funnel.Eligible)
	require.EqualValues(t, 1, result.Funnel.Converted, "network buffering cannot reverse Billing -> order -> payment")
}

func TestJourneyV1AcceptanceLateWebActivityUsesOccurrenceForLocalRetentionDay(t *testing.T) {
	truncateTables(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, loc)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	journeyV1User(t, 604, common.RoleCommonUser)
	journeyV1Event(t, 604, "late-web", "signup", AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	occurred := start.AddDate(0, 0, 1).Add(23*time.Hour + 59*time.Minute)
	received := start.AddDate(0, 0, 2).Add(time.Minute)
	activity := journeyV1Event(t, 604, "late-web", "return", AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, received.Unix())
	require.NoError(t, DB.Model(activity).Updates(map[string]interface{}{"occurred_at_ms": occurred.UnixMilli(), "sequence": 1}).Error)
	result := journeyV1Insights(t, q, start.AddDate(0, 0, 9))
	require.Len(t, result.Retention, 1)
	require.EqualValues(t, 1, result.Retention[0].WebD1.Eligible)
	require.EqualValues(t, 1, result.Retention[0].WebD1.Retained, "event occurred on D1 even though received on D2")
}

func TestJourneyV1AcceptanceCheckoutRetryCanCompleteWithItsOwnPaidOrder(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1))
	q.Funnel = "checkout"
	journeyV1User(t, 605, common.RoleCommonUser)
	at := start.Add(time.Hour).Unix()
	journeyV1Event(t, 605, "retry-checkout", "checkout-session", AnalyticsEventEntryClick, "topup", "/console/topup", BusinessMarketGlobal, at)
	failedOrder := journeyV1Event(t, 605, "retry-checkout", "checkout-session", "checkout_created", "checkout_created", "/console/topup", BusinessMarketGlobal, at+10)
	paidOrder := journeyV1Event(t, 605, "retry-checkout", "checkout-session", "checkout_created", "checkout_created", "/console/topup", BusinessMarketGlobal, at+20)
	require.NoError(t, DB.Model(failedOrder).Update("order_id", "abandoned-order").Error)
	require.NoError(t, DB.Model(paidOrder).Update("order_id", "successful-retry-order").Error)
	require.NoError(t, DB.Create(&TopUp{UserId: 605, TradeNo: "successful-retry-order", ProductType: "global_credit", Money: 10, PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CompleteTime: at + 30}).Error)
	result := journeyV1Insights(t, q, start.AddDate(0, 0, 9))
	require.EqualValues(t, 1, result.Funnel.Eligible)
	require.EqualValues(t, 1, result.Funnel.Converted, "a successful later order in the same checkout session completes the ordered path")
}

func TestJourneyV1AcceptanceSuccessfulAPIUseIsLastActionWithoutWebRetention(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 2).Add(-time.Second))
	journeyV1User(t, 606, common.RoleCommonUser)
	journeyV1Event(t, 606, "api-person", "signup", AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	successfulAt := start.AddDate(0, 0, 1).Add(time.Hour).Unix()
	journeyV1Event(t, 606, "", "", "model_success", "model_success", "/v1/responses", BusinessMarketGlobal, successfulAt)
	result, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	require.Equal(t, successfulAt, result.Items[0].LastActionAt)
	require.Equal(t, "/v1/responses", result.Items[0].LastActionPath)
	require.Contains(t, result.Items[0].LastAction, "成功")
	insights := journeyV1Insights(t, q, start.AddDate(0, 0, 9))
	require.Len(t, insights.Retention, 1)
	require.EqualValues(t, 0, insights.Retention[0].WebD1.Retained)
	require.EqualValues(t, 1, insights.Retention[0].UsageD1.Retained)
}

func TestJourneyV1AcceptanceVisitorDropoffDeduplicatesAccountAndKeepsFollowupTimeline(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	q.View = "visitors"
	journeyV1User(t, 701, common.RoleCommonUser)
	journeyV1User(t, 702, common.RoleCommonUser)
	registration := journeyV1Event(t, 701, "dropoff-device-a", "signup-a", AnalyticsEventRegister, "", "/login", BusinessMarketGlobal, start.Add(time.Hour).Unix())
	dashboard := journeyV1Event(t, 701, "dropoff-device-b", "browse-b", AnalyticsEventPageView, "", "/console", BusinessMarketGlobal, start.Add(2*time.Hour).Unix())
	failureAt := start.AddDate(0, 0, 2).Add(3 * time.Hour)
	failure := journeyV1Event(t, 701, "dropoff-device-b", "failed-b", AnalyticsEventExperienceFailure, "", "/experience-failed", BusinessMarketGlobal, failureAt.Add(23*time.Hour).Unix())
	require.NoError(t, DB.Model(failure).Update("occurred_at_ms", failureAt.UnixMilli()).Error)
	journeyV1Event(t, 701, "dropoff-device-b", "too-late", AnalyticsEventPageView, "", "/outside-window", BusinessMarketGlobal, start.AddDate(0, 0, 9).Unix())
	journeyV1Event(t, 701, "dropoff-device-b", "other-market", AnalyticsEventPageView, "", "/domestic-only", BusinessMarketDomestic, failureAt.Unix())
	journeyV1Event(t, 702, "other-person", "other-person-session", AnalyticsEventPageView, "", "/other-person", BusinessMarketGlobal, failureAt.Unix())
	insights := journeyV1Insights(t, q, start.AddDate(0, 0, 20))
	require.EqualValues(t, 1, insights.Funnel.Eligible)
	require.Zero(t, insights.Funnel.Converted)
	firstStep := 0
	q.DropoffStep = &firstStep
	dropoff, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.EqualValues(t, insights.Funnel.Eligible, dropoff.Total, "two authenticated browsers must not become two dropoff people")
	require.Len(t, dropoff.Items, 1)
	row := dropoff.Items[0]
	require.Equal(t, "u:701", row.PersonKey)
	require.Equal(t, 701, row.UserID)
	require.Equal(t, "/experience-failed", row.LastActionPath)
	require.Equal(t, failureAt.Unix(), row.LastActionAt)
	require.Equal(t, 3, row.Events, "show follow-up activities without including another market or events after the window")

	baseTimeline := BusinessJourneyTimelineQuery{DateRange: q.DateRange, Market: BusinessMarketGlobal, UserID: 701, Limit: 100}
	ordinary, err := BuildBusinessJourneyTimelineQuery(baseTimeline)
	require.NoError(t, err)
	require.Len(t, ordinary.Events, 2, "ordinary time range must not expand unless explicitly requested")
	baseTimeline.ObservationDays = 7
	baseTimeline.Limit = 1
	first, err := BuildBusinessJourneyTimelineQuery(baseTimeline)
	require.NoError(t, err)
	require.True(t, first.HasMore)
	require.NotEmpty(t, first.NextCursor)
	require.Len(t, first.Events, 1)
	require.Equal(t, registration.EventID, first.Events[0].EventID)
	require.Equal(t, "/experience-failed", first.LastActionPath)
	// A newly received event must not leak into the cursor's original snapshot,
	// even when its event time lies between already collected events.
	inserted := journeyV1Event(t, 701, "dropoff-device-b", "late-insertion", AnalyticsEventPageView, "", "/inserted-after-first-page", BusinessMarketGlobal, start.Add(90*time.Minute).Unix())
	secondQuery := baseTimeline
	secondQuery.Cursor = first.NextCursor
	secondQuery.Limit = 100
	second, err := BuildBusinessJourneyTimelineQuery(secondQuery)
	require.NoError(t, err)
	require.False(t, second.HasMore)
	require.Empty(t, second.NextCursor)
	ids := []string{}
	for _, event := range second.Events {
		ids = append(ids, event.EventID)
		require.Equal(t, BusinessMarketGlobal, event.Market)
	}
	require.Equal(t, []string{dashboard.EventID, failure.EventID}, ids)
	require.NotContains(t, ids, inserted.EventID)
	changedWindow := secondQuery
	changedWindow.ObservationDays = 1
	_, err = BuildBusinessJourneyTimelineQuery(changedWindow)
	require.Error(t, err, "a cursor cannot be replayed against a different observation window")
	changedUser := secondQuery
	changedUser.UserID = 702
	_, err = BuildBusinessJourneyTimelineQuery(changedUser)
	require.Error(t, err, "a cursor cannot be replayed against a different person")
	changedMarket := secondQuery
	changedMarket.Market = BusinessMarketDomestic
	_, err = BuildBusinessJourneyTimelineQuery(changedMarket)
	require.Error(t, err, "a cursor cannot be replayed against a different market")
}

func TestJourneyV1RegistrationWithoutBrowserEventsStaysInDenominator(t *testing.T) {
	truncateTables(t)
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	q := journeyV1Query(start, start.AddDate(0, 0, 1).Add(-time.Second))
	journeyV1User(t, 900, common.RoleCommonUser)
	require.NoError(t, DB.Create(&AnalyticsUserAttribution{UserID: 900, SignupMarket: "global", RegisteredAt: start.Add(time.Hour).Unix(), FirstSource: "docs"}).Error)
	result := journeyV1Insights(t, q, start.AddDate(0, 0, 10))
	require.EqualValues(t, 1, result.Funnel.Eligible)
	require.Zero(t, result.Funnel.Converted)
	q.Source = "docs"
	step := 0
	q.DropoffStep = &step
	rows, err := BuildBusinessJourney(q)
	require.NoError(t, err)
	require.Len(t, rows.Items, 1)
	require.Equal(t, 900, rows.Items[0].UserID)
	require.Zero(t, rows.Items[0].Events)
	require.Empty(t, rows.Items[0].LastAction, "no fabricated browser activity")
}
