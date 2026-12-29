package model

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

const (
	analyticsEntryOnlineExperience = "online_experience"
	analyticsEntryTopUp            = "topup"
	analyticsEntryMembership       = "membership"
	analyticsEntryDocs             = "docs"
	analyticsEntryAPIKey           = "api_key"
	analyticsEntryPricing          = "pricing"
	analyticsEntryConsole          = "console"
	analyticsEntryHome             = "home"
)

const (
	businessSourceCategoryReferral = "referral"
	businessSourceCategorySearch   = "search"
	businessSourceCategorySocial   = "social"
	businessSourceCategorySystem   = "system"
	businessSourceCategoryUnknown  = "unknown"
	businessSourceCategoryInternal = "internal"
)

const (
	businessAffiliateWithdrawalCostCategory = "渠道分佣"
	businessAffiliateWithdrawalCostSource   = "返佣提现"
)

const (
	BusinessMarketConsolidated = "consolidated"
	BusinessMarketDomestic     = "domestic"
	BusinessMarketGlobal       = "global"
	BusinessMarketEnterprise   = "enterprise"
)

type BusinessDateRange struct {
	StartDate      string `json:"start_date"`
	EndDate        string `json:"end_date"`
	StartTimestamp int64  `json:"start_timestamp"`
	EndTimestamp   int64  `json:"end_timestamp"`
	Timezone       string `json:"timezone"`
}

type BusinessSummaryResponse struct {
	Range       BusinessDateRange    `json:"range"`
	Scope       BusinessMarketScope  `json:"scope"`
	Totals      BusinessTotals       `json:"totals"`
	Series      []BusinessDailyPoint `json:"series"`
	Breakdowns  BusinessBreakdowns   `json:"breakdowns"`
	Affiliate   BusinessAffiliate    `json:"affiliate"`
	DataQuality BusinessDataQuality  `json:"data_quality"`
}

type BusinessMarketScope struct {
	Market         string `json:"market"`
	Label          string `json:"label"`
	QuotaUnit      string `json:"quota_unit"`
	QuotaSymbol    string `json:"quota_symbol"`
	CostsAllocated bool   `json:"costs_allocated"`
}

type BusinessTotals struct {
	RevenueCNYEquivalent          float64  `json:"revenue_cny_equivalent"`
	TopUpMoneyCNY                 float64  `json:"topup_money_cny"`
	TopUpMoneyUSD                 float64  `json:"topup_money_usd"`
	SubscriptionMoneyCNY          float64  `json:"subscription_money_cny"`
	SubscriptionMoneyUSD          float64  `json:"subscription_money_usd"`
	ManualIncomeCNY               float64  `json:"manual_income_cny"`
	TopUpOrders                   int64    `json:"topup_orders"`
	SubscriptionOrders            int64    `json:"subscription_orders"`
	TotalOrders                   int64    `json:"total_orders"`
	ConsumedQuota                 int64    `json:"consumed_quota"`
	ConsumedUSDEquivalent         *float64 `json:"consumed_usd_equivalent"`
	SubscriptionQuota             int64    `json:"subscription_quota"`
	WalletQuota                   int64    `json:"wallet_quota"`
	ShortfallQuota                int64    `json:"shortfall_quota"`
	NegativeWalletQuotaDomestic   int64    `json:"negative_wallet_quota_domestic"`
	NegativeWalletQuotaEnterprise int64    `json:"negative_wallet_quota_enterprise"`
	NegativeWalletQuotaGlobal     int64    `json:"negative_wallet_quota_global"`
	UnclassifiedQuota             int64    `json:"unclassified_quota"`
	InternalQuota                 int64    `json:"internal_quota"`
	RequestCount                  int64    `json:"request_count"`
	CustomerRequestCount          int64    `json:"customer_request_count"`
	InternalRequestCount          int64    `json:"internal_request_count"`
	ActiveAPIUsers                int64    `json:"active_api_users"`
	InternalActiveAPIUsers        int64    `json:"internal_active_api_users"`
	CostCNY                       float64  `json:"cost_cny"`
	GrossProfitCNY                float64  `json:"gross_profit_cny"`
	USDExchangeRate               float64  `json:"usd_exchange_rate"`
}

type BusinessDailyPoint struct {
	Date                   string   `json:"date"`
	RevenueCNYEquivalent   float64  `json:"revenue_cny_equivalent"`
	TopUpMoneyCNY          float64  `json:"topup_money_cny"`
	TopUpMoneyUSD          float64  `json:"topup_money_usd"`
	SubscriptionMoneyCNY   float64  `json:"subscription_money_cny"`
	SubscriptionMoneyUSD   float64  `json:"subscription_money_usd"`
	ManualIncomeCNY        float64  `json:"manual_income_cny"`
	TopUpOrders            int64    `json:"topup_orders"`
	SubscriptionOrders     int64    `json:"subscription_orders"`
	TotalOrders            int64    `json:"total_orders"`
	ConsumedQuota          int64    `json:"consumed_quota"`
	ConsumedUSDEquivalent  *float64 `json:"consumed_usd_equivalent"`
	SubscriptionQuota      int64    `json:"subscription_quota"`
	WalletQuota            int64    `json:"wallet_quota"`
	ShortfallQuota         int64    `json:"shortfall_quota"`
	UnclassifiedQuota      int64    `json:"unclassified_quota"`
	InternalQuota          int64    `json:"internal_quota"`
	RequestCount           int64    `json:"request_count"`
	CustomerRequestCount   int64    `json:"customer_request_count"`
	InternalRequestCount   int64    `json:"internal_request_count"`
	ActiveAPIUsers         int64    `json:"active_api_users"`
	InternalActiveAPIUsers int64    `json:"internal_active_api_users"`
	CostCNY                float64  `json:"cost_cny"`
	GrossProfitCNY         float64  `json:"gross_profit_cny"`
}

type BusinessBreakdowns struct {
	Models          []BusinessBreakdownItem      `json:"models"`
	Channels        []BusinessBreakdownItem      `json:"channels"`
	PaymentMethods  []BusinessBreakdownItem      `json:"payment_methods"`
	ProductTypes    []BusinessBreakdownItem      `json:"product_types"`
	Costs           []BusinessCostBreakdown      `json:"costs"`
	Shortfalls      []BusinessShortfallItem      `json:"shortfalls"`
	NegativeWallets []BusinessNegativeWalletItem `json:"negative_wallets"`
}

type BusinessNegativeWalletItem struct {
	Market   string `json:"market"`
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
	Quota    int64  `json:"quota"`
}

type BusinessShortfallItem struct {
	Market       string `json:"market"`
	ModelName    string `json:"model_name"`
	UserID       int    `json:"user_id"`
	Username     string `json:"username"`
	RequestCount int64  `json:"request_count"`
	Quota        int64  `json:"quota"`
	Reason       string `json:"reason"`
}

type BusinessBreakdownItem struct {
	Key                  string  `json:"key"`
	Label                string  `json:"label"`
	Count                int64   `json:"count"`
	Quota                int64   `json:"quota"`
	AmountCNY            float64 `json:"amount_cny"`
	AmountUSD            float64 `json:"amount_usd"`
	RevenueCNYEquivalent float64 `json:"revenue_cny_equivalent"`
}

type BusinessAffiliateMarket struct {
	Market                   string  `json:"market"`
	Currency                 string  `json:"currency"`
	CurrentRewardQuota       int64   `json:"current_reward_quota"`
	HistoricalRewardQuota    int64   `json:"historical_reward_quota"`
	TransferredQuota         int64   `json:"transferred_quota"`
	WithdrawnQuota           int64   `json:"withdrawn_quota"`
	TransferredUSDEquivalent float64 `json:"transferred_usd_equivalent"`
	WithdrawnUSDEquivalent   float64 `json:"withdrawn_usd_equivalent"`
}

type BusinessAffiliate struct {
	InvitedUsers             int64                              `json:"invited_users"`
	CurrentRewardQuota       int64                              `json:"current_reward_quota"`
	HistoricalRewardQuota    int64                              `json:"historical_reward_quota"`
	TransferredQuota         int64                              `json:"transferred_quota"`
	WithdrawnQuota           int64                              `json:"withdrawn_quota"`
	TransferredUSDEquivalent float64                            `json:"transferred_usd_equivalent"`
	WithdrawnUSDEquivalent   float64                            `json:"withdrawn_usd_equivalent"`
	Markets                  map[string]BusinessAffiliateMarket `json:"markets,omitempty"`
}

type BusinessCostBreakdown struct {
	Key       string  `json:"key"`
	Category  string  `json:"category"`
	Source    string  `json:"source"`
	Direction string  `json:"direction"`
	Count     int64   `json:"count"`
	AmountCNY float64 `json:"amount_cny"`
}

type BusinessDataQuality struct {
	TrafficAvailable      bool   `json:"traffic_available"`
	RegisterAvailable     bool   `json:"register_available"`
	AttributionAvailable  bool   `json:"attribution_available"`
	CostAvailable         bool   `json:"cost_available"`
	TrafficNote           string `json:"traffic_note"`
	RegisterNote          string `json:"register_note"`
	AttributionNote       string `json:"attribution_note"`
	CostNote              string `json:"cost_note"`
	AnalyticsFirstEventAt int64  `json:"analytics_first_event_at"`
	CostLatestUpdatedAt   int64  `json:"cost_latest_updated_at"`
}

type BusinessFunnelResponse struct {
	Range       BusinessDateRange    `json:"range"`
	Steps       []BusinessFunnelStep `json:"steps"`
	SourceROI   []BusinessSourceROI  `json:"source_roi"`
	Experience  BusinessExperience   `json:"experience"`
	GEO         BusinessGEOAnalytics `json:"geo"`
	DataQuality BusinessDataQuality  `json:"data_quality"`
}

type BusinessFunnelStep struct {
	Key                    string  `json:"key"`
	Label                  string  `json:"label"`
	Count                  int64   `json:"count"`
	ConversionFromPrevious float64 `json:"conversion_from_previous"`
}

type BusinessSourceROI struct {
	Source                  string   `json:"source"`
	SourceCategory          string   `json:"source_category"`
	Medium                  string   `json:"medium,omitempty"`
	Campaign                string   `json:"campaign,omitempty"`
	AdID                    string   `json:"ad_id,omitempty"`
	RawSources              []string `json:"raw_sources,omitempty"`
	Clicks                  int64    `json:"clicks"`
	Visits                  int64    `json:"visits"`
	Registrations           int64    `json:"registrations"`
	FirstSuccessfulRequests int64    `json:"first_successful_requests"`
	TopUps                  int64    `json:"topups"`
	Subscriptions           int64    `json:"subscriptions"`
	PaidUsers               int64    `json:"paid_users"`
	FirstPaidUsers          int64    `json:"first_paid_users"`
	RevenueCNYEquivalent    float64  `json:"revenue_cny_equivalent"`
	CostCNY                 float64  `json:"cost_cny"`
	CostEstimated           bool     `json:"cost_estimated"`
	GrossProfitCNY          float64  `json:"gross_profit_cny"`
	VisitRegistrationRate   float64  `json:"visit_registration_rate"`
	RegistrationPaidRate    float64  `json:"registration_paid_rate"`
	VisitPaidRate           float64  `json:"visit_paid_rate"`
	RevenuePerVisitCNY      float64  `json:"revenue_per_visit_cny"`
	CAC                     float64  `json:"cac_cny"`
	CohortLTVToDateCNY      float64  `json:"cohort_ltv_to_date_cny"`
}

type BusinessGEOAnalytics struct {
	Funnel     []BusinessExperienceStep `json:"funnel"`
	Pages      []BusinessGEOPage        `json:"pages"`
	Crawlers   []BusinessGEOCrawler     `json:"crawlers"`
	Visibility BusinessGEOVisibility    `json:"visibility"`
}

type BusinessGEORateMetric struct {
	Evaluated int64    `json:"evaluated"`
	Positive  int64    `json:"positive"`
	Rate      *float64 `json:"rate"`
}

type BusinessGEOVisibility struct {
	BaselineVersion string                          `json:"baseline_version"`
	Samples         int64                           `json:"samples"`
	BatchCount      int64                           `json:"batch_count"`
	PromptCount     int64                           `json:"prompt_count"`
	SurfaceCount    int64                           `json:"surface_count"`
	LatestBatchID   string                          `json:"latest_batch_id"`
	LatestBatchSize int64                           `json:"latest_batch_size"`
	LastCapturedAt  int64                           `json:"last_captured_at"`
	Search          BusinessGEORateMetric           `json:"search"`
	Citation        BusinessGEORateMetric           `json:"citation"`
	Absorption      BusinessGEORateMetric           `json:"absorption"`
	BrandMention    BusinessGEORateMetric           `json:"brand_mention"`
	Recommendation  BusinessGEORateMetric           `json:"recommendation"`
	PriceAccuracy   BusinessGEORateMetric           `json:"price_accuracy"`
	Platforms       []BusinessGEOPlatformVisibility `json:"platforms"`
	Recent          []BusinessGEOObservationSummary `json:"recent"`
}

type BusinessGEOPlatformVisibility struct {
	Platform       string                `json:"platform"`
	Surface        string                `json:"surface"`
	Samples        int64                 `json:"samples"`
	Search         BusinessGEORateMetric `json:"search"`
	Citation       BusinessGEORateMetric `json:"citation"`
	Absorption     BusinessGEORateMetric `json:"absorption"`
	BrandMention   BusinessGEORateMetric `json:"brand_mention"`
	Recommendation BusinessGEORateMetric `json:"recommendation"`
	PriceAccuracy  BusinessGEORateMetric `json:"price_accuracy"`
}

type BusinessGEOObservationSummary struct {
	ID              int    `json:"id"`
	BatchID         string `json:"batch_id"`
	PromptID        string `json:"prompt_id"`
	PromptText      string `json:"prompt_text"`
	Platform        string `json:"platform"`
	Surface         string `json:"surface"`
	Run             int    `json:"run"`
	CapturedAt      int64  `json:"captured_at"`
	SearchStatus    string `json:"search_status"`
	CitationStatus  string `json:"citation_status"`
	AbsorptionLevel string `json:"absorption_level"`
	BrandStatus     string `json:"brand_status"`
	PriceStatus     string `json:"price_status"`
	CitationCount   int    `json:"citation_count"`
	EvidenceURL     string `json:"evidence_url"`
}

type BusinessGEOPage struct {
	Slug                    string  `json:"slug"`
	Title                   string  `json:"title"`
	AgentFetches            int64   `json:"agent_fetches"`
	Views                   int64   `json:"views"`
	CTAClicks               int64   `json:"cta_clicks"`
	Registrations           int64   `json:"registrations"`
	FirstSuccessfulRequests int64   `json:"first_successful_requests"`
	PaidUsers               int64   `json:"paid_users"`
	RevenueCNYEquivalent    float64 `json:"revenue_cny_equivalent"`
}

type BusinessGEOCrawler struct {
	Name       string `json:"name"`
	Requests   int64  `json:"requests"`
	LastSeenAt int64  `json:"last_seen_at"`
}

type BusinessExperience struct {
	Funnel  []BusinessExperienceStep      `json:"funnel"`
	Entries []BusinessEntryPointAnalytics `json:"entries"`
}

type BusinessExperienceStep struct {
	Key                    string  `json:"key"`
	Label                  string  `json:"label"`
	Count                  int64   `json:"count"`
	ConversionFromPrevious float64 `json:"conversion_from_previous"`
}

type BusinessEntryPointAnalytics struct {
	Key                  string  `json:"key"`
	Label                string  `json:"label"`
	Impressions          int64   `json:"impressions"`
	Clicks               int64   `json:"clicks"`
	Starts               int64   `json:"starts"`
	Successes            int64   `json:"successes"`
	Failures             int64   `json:"failures"`
	Cancellations        int64   `json:"cancellations"`
	Registrations        int64   `json:"registrations"`
	TopUps               int64   `json:"topups"`
	Subscriptions        int64   `json:"subscriptions"`
	RevenueCNYEquivalent float64 `json:"revenue_cny_equivalent"`
	ClickThroughRate     float64 `json:"click_through_rate"`
	StartRate            float64 `json:"start_rate"`
	SuccessRate          float64 `json:"success_rate"`
	PaidConversionRate   float64 `json:"paid_conversion_rate"`
}

type businessUsageAggregate struct {
	HasEnterpriseUsage     bool
	ConsumedQuota          int64
	SubscriptionQuota      int64
	WalletQuota            int64
	ShortfallQuota         int64
	UnclassifiedQuota      int64
	InternalQuota          int64
	RequestCount           int64
	CustomerRequestCount   int64
	InternalRequestCount   int64
	ActiveAPIUsers         int64
	InternalActiveAPIUsers int64
}

func NormalizeBusinessMarketScope(scope string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", BusinessMarketConsolidated:
		return BusinessMarketConsolidated, true
	case BusinessMarketDomestic:
		return BusinessMarketDomestic, true
	case BusinessMarketEnterprise:
		return BusinessMarketEnterprise, true
	case BusinessMarketGlobal:
		return BusinessMarketGlobal, true
	default:
		return "", false
	}
}

func businessSummaryIncludesCosts(scope string) bool {
	return scope == BusinessMarketConsolidated || (scope == BusinessMarketEnterprise && common.IsDedicatedBeefTVServer())
}

func businessMarketScope(scope string) BusinessMarketScope {
	switch scope {
	case BusinessMarketEnterprise:
		if common.IsDedicatedBeefTVServer() {
			return BusinessMarketScope{Market: scope, Label: "BeefTV", QuotaUnit: "CNY", QuotaSymbol: "¥", CostsAllocated: true}
		}
		return BusinessMarketScope{Market: scope, Label: "企业业务", QuotaUnit: "CNY", QuotaSymbol: "¥", CostsAllocated: false}
	case BusinessMarketDomestic:
		return BusinessMarketScope{
			Market:         scope,
			Label:          "国内业务",
			QuotaUnit:      operation_setting.GetQuotaDisplayType(),
			QuotaSymbol:    operation_setting.GetCurrencySymbol(),
			CostsAllocated: false,
		}
	case BusinessMarketGlobal:
		return BusinessMarketScope{
			Market:         scope,
			Label:          "海外业务",
			QuotaUnit:      "USD_CREDIT",
			QuotaSymbol:    "$",
			CostsAllocated: false,
		}
	default:
		return BusinessMarketScope{
			Market:         BusinessMarketConsolidated,
			Label:          "合并经营",
			QuotaUnit:      "MIXED",
			CostsAllocated: true,
		}
	}
}

func BuildBusinessSummary(dateRange BusinessDateRange, loc *time.Location, requestedScope ...string) (BusinessSummaryResponse, error) {
	if loc == nil {
		loc = time.Local
	}
	scope := BusinessMarketConsolidated
	if len(requestedScope) > 0 {
		if normalized, ok := NormalizeBusinessMarketScope(requestedScope[0]); ok {
			scope = normalized
		}
	}
	rate := businessUSDExchangeRate()
	cash, err := businessCashAmountsByDate(dateRange.StartDate, dateRange.EndDate)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	affiliateWithdrawals, err := businessAffiliateWithdrawalAmountsBetween(
		dateRange.StartTimestamp,
		dateRange.EndTimestamp,
		loc,
		rate,
	)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	points := make([]BusinessDailyPoint, 0)
	startDay, err := time.ParseInLocation("2006-01-02", dateRange.StartDate, loc)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	endDay, err := time.ParseInLocation("2006-01-02", dateRange.EndDate, loc)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	internalUserIDs, err := businessInternalUserIDSet()
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	includeCosts := businessSummaryIncludesCosts(scope)
	totals := BusinessTotals{USDExchangeRate: rate, ConsumedUSDEquivalent: businessLegacyUSDQuota(0, scope, false)}
	if includeCosts {
		totals.CostCNY = cash.TotalCost + affiliateWithdrawals.TotalCost
		totals.ManualIncomeCNY = cash.TotalIncome
	}
	for day := startDay; !day.After(endDay); day = day.AddDate(0, 0, 1) {
		dayStart := day.Unix()
		dayEnd := day.AddDate(0, 0, 1).Add(-time.Second).Unix()
		topup, err := businessTopUpsBetween(dayStart, dayEnd, scope)
		if err != nil {
			return BusinessSummaryResponse{}, err
		}
		sub, err := businessSubscriptionsBetween(dayStart, dayEnd, scope)
		if err != nil {
			return BusinessSummaryResponse{}, err
		}
		usage, err := businessUsageBetween(dayStart, dayEnd, internalUserIDs, scope)
		if err != nil {
			return BusinessSummaryResponse{}, err
		}
		date := day.Format("2006-01-02")
		manualIncome := float64(0)
		if includeCosts {
			manualIncome = cash.IncomeByDate[date]
		}
		revenue := topup.MoneyCNY + sub.MoneyCNY + (topup.MoneyUSD+sub.MoneyUSD)*rate + manualIncome
		cost := float64(0)
		if includeCosts {
			cost = cash.CostByDate[date] + affiliateWithdrawals.CostByDate[date]
		}
		point := BusinessDailyPoint{
			Date:                   date,
			RevenueCNYEquivalent:   revenue,
			TopUpMoneyCNY:          topup.MoneyCNY,
			TopUpMoneyUSD:          topup.MoneyUSD,
			SubscriptionMoneyCNY:   sub.MoneyCNY,
			SubscriptionMoneyUSD:   sub.MoneyUSD,
			ManualIncomeCNY:        manualIncome,
			TopUpOrders:            topup.Count,
			SubscriptionOrders:     sub.Count,
			TotalOrders:            topup.Count + sub.Count,
			ConsumedQuota:          usage.ConsumedQuota,
			ConsumedUSDEquivalent:  businessLegacyUSDQuota(usage.ConsumedQuota, scope, usage.HasEnterpriseUsage),
			SubscriptionQuota:      usage.SubscriptionQuota,
			WalletQuota:            usage.WalletQuota,
			ShortfallQuota:         usage.ShortfallQuota,
			UnclassifiedQuota:      usage.UnclassifiedQuota,
			InternalQuota:          usage.InternalQuota,
			RequestCount:           usage.RequestCount,
			CustomerRequestCount:   usage.CustomerRequestCount,
			InternalRequestCount:   usage.InternalRequestCount,
			ActiveAPIUsers:         usage.ActiveAPIUsers,
			InternalActiveAPIUsers: usage.InternalActiveAPIUsers,
			CostCNY:                cost,
			GrossProfitCNY:         revenue - cost,
		}
		points = append(points, point)
		totals.RevenueCNYEquivalent += point.RevenueCNYEquivalent
		totals.TopUpMoneyCNY += point.TopUpMoneyCNY
		totals.TopUpMoneyUSD += point.TopUpMoneyUSD
		totals.SubscriptionMoneyCNY += point.SubscriptionMoneyCNY
		totals.SubscriptionMoneyUSD += point.SubscriptionMoneyUSD
		totals.TopUpOrders += point.TopUpOrders
		totals.SubscriptionOrders += point.SubscriptionOrders
		totals.TotalOrders += point.TotalOrders
		totals.ConsumedQuota += point.ConsumedQuota
		if point.ConsumedUSDEquivalent == nil {
			totals.ConsumedUSDEquivalent = nil
		} else if totals.ConsumedUSDEquivalent != nil {
			*totals.ConsumedUSDEquivalent += *point.ConsumedUSDEquivalent
		}
		totals.SubscriptionQuota += point.SubscriptionQuota
		totals.WalletQuota += point.WalletQuota
		totals.ShortfallQuota += point.ShortfallQuota
		totals.InternalQuota += point.InternalQuota
		totals.UnclassifiedQuota += point.UnclassifiedQuota
		totals.RequestCount += point.RequestCount
		totals.CustomerRequestCount += point.CustomerRequestCount
		totals.InternalRequestCount += point.InternalRequestCount
	}
	totals.ActiveAPIUsers, totals.InternalActiveAPIUsers, err = businessActiveUserCountsBetween(
		dateRange.StartTimestamp,
		dateRange.EndTimestamp,
		internalUserIDs,
		scope,
	)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	totals.GrossProfitCNY = totals.RevenueCNYEquivalent - totals.CostCNY
	breakdowns, err := businessBreakdowns(dateRange, rate, affiliateWithdrawals, scope, internalUserIDs)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	for _, item := range breakdowns.NegativeWallets {
		debt := -item.Quota
		if debt <= 0 {
			continue
		}
		if item.Market == BusinessMarketGlobal {
			totals.NegativeWalletQuotaGlobal += debt
		} else if item.Market == BusinessMarketEnterprise {
			totals.NegativeWalletQuotaEnterprise += debt
		} else {
			totals.NegativeWalletQuotaDomestic += debt
		}
	}
	affiliate, err := businessAffiliateSummary(rate)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	quality, err := businessDataQuality(dateRange.StartTimestamp, dateRange.EndTimestamp, dateRange.StartDate, dateRange.EndDate)
	if err != nil {
		return BusinessSummaryResponse{}, err
	}
	return BusinessSummaryResponse{
		Range:       dateRange,
		Scope:       businessMarketScope(scope),
		Totals:      totals,
		Series:      points,
		Breakdowns:  breakdowns,
		Affiliate:   affiliate,
		DataQuality: quality,
	}, nil
}

func BuildBusinessFunnel(dateRange BusinessDateRange) (BusinessFunnelResponse, error) {
	quality, err := businessDataQuality(dateRange.StartTimestamp, dateRange.EndTimestamp, dateRange.StartDate, dateRange.EndDate)
	if err != nil {
		return BusinessFunnelResponse{}, err
	}
	eventCounts := map[string]int64{}
	rows := []struct {
		EventType string
		Count     int64
	}{}
	err = DB.Model(&AnalyticsEvent{}).
		Select("event_type, COUNT(*) AS count").
		Where("created_at >= ? AND created_at <= ?", dateRange.StartTimestamp, dateRange.EndTimestamp).
		Group("event_type").
		Scan(&rows).Error
	if err != nil {
		return BusinessFunnelResponse{}, err
	}
	for _, row := range rows {
		eventCounts[row.EventType] = row.Count
	}
	eventCounts[AnalyticsEventClick] += eventCounts[AnalyticsEventEntryClick]
	stepDefs := []struct {
		key   string
		label string
	}{
		{AnalyticsEventClick, "点击"},
		{AnalyticsEventPageView, "访问"},
		{AnalyticsEventRegister, "注册"},
		{AnalyticsEventFirstSuccessfulRequest, "首次模型成功"},
		{AnalyticsEventTopUp, "充值"},
		{AnalyticsEventSubscription, "订阅"},
	}
	steps := make([]BusinessFunnelStep, 0, len(stepDefs))
	var previous int64
	for _, def := range stepDefs {
		count := eventCounts[def.key]
		rate := 0.0
		if previous > 0 {
			rate = float64(count) / float64(previous)
		}
		steps = append(steps, BusinessFunnelStep{
			Key:                    def.key,
			Label:                  def.label,
			Count:                  count,
			ConversionFromPrevious: rate,
		})
		previous = count
	}
	sourceROI, err := businessSourceROI(dateRange)
	if err != nil {
		return BusinessFunnelResponse{}, err
	}
	experience, err := businessExperienceAnalytics(dateRange)
	if err != nil {
		return BusinessFunnelResponse{}, err
	}
	geo, err := businessGEOAnalytics(dateRange)
	if err != nil {
		return BusinessFunnelResponse{}, err
	}
	return BusinessFunnelResponse{
		Range:       dateRange,
		Steps:       steps,
		SourceROI:   sourceROI,
		Experience:  experience,
		GEO:         geo,
		DataQuality: quality,
	}, nil
}

func businessGEOAnalytics(dateRange BusinessDateRange) (BusinessGEOAnalytics, error) {
	visibility, err := businessGEOVisibility(dateRange)
	if err != nil {
		return BusinessGEOAnalytics{}, err
	}
	type geoEventRow struct {
		EventKey   string
		EventLabel string
		EventType  string
		Source     string
		UserID     int
		Count      int64
		AmountCNY  float64
		AmountUSD  float64
		LastSeenAt int64
	}
	rows := []geoEventRow{}
	if err := DB.Model(&AnalyticsEvent{}).
		Select("event_key, event_label, event_type, source, user_id, COUNT(*) AS count, COALESCE(SUM(amount_cny), 0) AS amount_cny, COALESCE(SUM(amount_usd), 0) AS amount_usd, MAX(created_at) AS last_seen_at").
		Where("created_at >= ? AND created_at <= ?", dateRange.StartTimestamp, dateRange.EndTimestamp).
		Where("event_key LIKE ?", "geo_answer:%").
		Where("event_key NOT IN ?", []string{"geo_answer:home", "geo_answer:pricing", "geo_answer:index"}).
		Group("event_key, event_label, event_type, source, user_id").
		Scan(&rows).Error; err != nil {
		return BusinessGEOAnalytics{}, err
	}

	rate := businessUSDExchangeRate()
	pages := map[string]*BusinessGEOPage{}
	paidUsersByPage := map[string]map[int]struct{}{}
	allPaidUsers := map[int]struct{}{}
	crawlers := map[string]*BusinessGEOCrawler{}
	getPage := func(eventKey string) *BusinessGEOPage {
		slug := strings.TrimPrefix(eventKey, "geo_answer:")
		if pages[slug] == nil {
			pages[slug] = &BusinessGEOPage{Slug: slug}
		}
		return pages[slug]
	}

	var totalViews int64
	var totalClicks int64
	var totalRegistrations int64
	var totalFirstSuccesses int64
	for _, row := range rows {
		page := getPage(row.EventKey)
		if page.Title == "" && strings.TrimSpace(row.EventLabel) != "" && row.EventType != AnalyticsEventFirstSuccessfulRequest {
			page.Title = strings.TrimSpace(row.EventLabel)
		}
		switch row.EventType {
		case AnalyticsEventAgentFetch:
			page.AgentFetches += row.Count
			name := strings.TrimSpace(row.Source)
			if name == "" {
				name = "Unknown crawler"
			}
			if crawlers[name] == nil {
				crawlers[name] = &BusinessGEOCrawler{Name: name}
			}
			crawlers[name].Requests += row.Count
			if row.LastSeenAt > crawlers[name].LastSeenAt {
				crawlers[name].LastSeenAt = row.LastSeenAt
			}
		case AnalyticsEventPageView:
			page.Views += row.Count
			totalViews += row.Count
		case AnalyticsEventClick, AnalyticsEventEntryClick:
			page.CTAClicks += row.Count
			totalClicks += row.Count
		case AnalyticsEventRegister:
			page.Registrations += row.Count
			totalRegistrations += row.Count
		case AnalyticsEventFirstSuccessfulRequest:
			page.FirstSuccessfulRequests += row.Count
			totalFirstSuccesses += row.Count
		case AnalyticsEventTopUp, AnalyticsEventSubscription:
			if row.UserID > 0 {
				if paidUsersByPage[page.Slug] == nil {
					paidUsersByPage[page.Slug] = map[int]struct{}{}
				}
				paidUsersByPage[page.Slug][row.UserID] = struct{}{}
				allPaidUsers[row.UserID] = struct{}{}
			}
		}
		page.RevenueCNYEquivalent += row.AmountCNY + row.AmountUSD*rate
	}

	pageItems := make([]BusinessGEOPage, 0, len(pages))
	for slug, page := range pages {
		page.PaidUsers = int64(len(paidUsersByPage[slug]))
		if page.Title == "" {
			page.Title = slug
		}
		pageItems = append(pageItems, *page)
	}
	sort.Slice(pageItems, func(i, j int) bool {
		if pageItems[i].FirstSuccessfulRequests != pageItems[j].FirstSuccessfulRequests {
			return pageItems[i].FirstSuccessfulRequests > pageItems[j].FirstSuccessfulRequests
		}
		if pageItems[i].Registrations != pageItems[j].Registrations {
			return pageItems[i].Registrations > pageItems[j].Registrations
		}
		if pageItems[i].Views != pageItems[j].Views {
			return pageItems[i].Views > pageItems[j].Views
		}
		return pageItems[i].Slug < pageItems[j].Slug
	})

	crawlerItems := make([]BusinessGEOCrawler, 0, len(crawlers))
	for _, crawler := range crawlers {
		crawlerItems = append(crawlerItems, *crawler)
	}
	sort.Slice(crawlerItems, func(i, j int) bool {
		if crawlerItems[i].Requests != crawlerItems[j].Requests {
			return crawlerItems[i].Requests > crawlerItems[j].Requests
		}
		return crawlerItems[i].Name < crawlerItems[j].Name
	})

	stepDefs := []struct {
		key   string
		label string
		count int64
	}{
		{AnalyticsEventPageView, "答案页访问", totalViews},
		{AnalyticsEventClick, "点击体验/价格", totalClicks},
		{AnalyticsEventRegister, "注册", totalRegistrations},
		{AnalyticsEventFirstSuccessfulRequest, "首次模型成功", totalFirstSuccesses},
		{"paid_user", "付费用户", int64(len(allPaidUsers))},
	}
	funnel := make([]BusinessExperienceStep, 0, len(stepDefs))
	var previous int64
	for _, def := range stepDefs {
		conversion := 0.0
		if previous > 0 {
			conversion = float64(def.count) / float64(previous)
		}
		funnel = append(funnel, BusinessExperienceStep{
			Key:                    def.key,
			Label:                  def.label,
			Count:                  def.count,
			ConversionFromPrevious: conversion,
		})
		previous = def.count
	}

	return BusinessGEOAnalytics{
		Funnel:     funnel,
		Pages:      pageItems,
		Crawlers:   crawlerItems,
		Visibility: visibility,
	}, nil
}

func businessGEOVisibility(dateRange BusinessDateRange) (BusinessGEOVisibility, error) {
	observations := make([]GEOObservation, 0)
	if err := DB.Model(&GEOObservation{}).
		Select("id, baseline_version, batch_id, prompt_id, prompt_text, platform, surface, run, captured_at, search_status, citation_status, absorption_level, brand_status, price_status, citation_count, evidence_url").
		Where("captured_at >= ? AND captured_at <= ?", dateRange.StartTimestamp, dateRange.EndTimestamp).
		Order("captured_at DESC").
		Order("id DESC").
		Find(&observations).Error; err != nil {
		return BusinessGEOVisibility{}, err
	}

	visibility := BusinessGEOVisibility{
		Platforms: []BusinessGEOPlatformVisibility{},
		Recent:    []BusinessGEOObservationSummary{},
	}
	if len(observations) == 0 {
		return visibility, nil
	}

	batches := make(map[string]struct{})
	prompts := make(map[string]struct{})
	surfaces := make(map[string]struct{})
	platformRows := make(map[string]*BusinessGEOPlatformVisibility)
	visibility.LatestBatchID = observations[0].BatchID
	visibility.LastCapturedAt = observations[0].CapturedAt
	visibility.BaselineVersion = observations[0].BaselineVersion

	for _, observation := range observations {
		visibility.Samples++
		batches[observation.BatchID] = struct{}{}
		prompts[observation.PromptID] = struct{}{}
		surfaceKey := observation.Platform + ":" + observation.Surface
		surfaces[surfaceKey] = struct{}{}
		if observation.BatchID == visibility.LatestBatchID {
			visibility.LatestBatchSize++
		}

		addGEOObservationToMetrics(
			observation,
			&visibility.Search,
			&visibility.Citation,
			&visibility.Absorption,
			&visibility.BrandMention,
			&visibility.Recommendation,
			&visibility.PriceAccuracy,
		)
		platformRow := platformRows[surfaceKey]
		if platformRow == nil {
			platformRow = &BusinessGEOPlatformVisibility{
				Platform: observation.Platform,
				Surface:  observation.Surface,
			}
			platformRows[surfaceKey] = platformRow
		}
		platformRow.Samples++
		addGEOObservationToMetrics(
			observation,
			&platformRow.Search,
			&platformRow.Citation,
			&platformRow.Absorption,
			&platformRow.BrandMention,
			&platformRow.Recommendation,
			&platformRow.PriceAccuracy,
		)

		if len(visibility.Recent) < 8 {
			visibility.Recent = append(visibility.Recent, BusinessGEOObservationSummary{
				ID:              observation.Id,
				BatchID:         observation.BatchID,
				PromptID:        observation.PromptID,
				PromptText:      observation.PromptText,
				Platform:        observation.Platform,
				Surface:         observation.Surface,
				Run:             observation.Run,
				CapturedAt:      observation.CapturedAt,
				SearchStatus:    observation.SearchStatus,
				CitationStatus:  observation.CitationStatus,
				AbsorptionLevel: observation.AbsorptionLevel,
				BrandStatus:     observation.BrandStatus,
				PriceStatus:     observation.PriceStatus,
				CitationCount:   observation.CitationCount,
				EvidenceURL:     observation.EvidenceURL,
			})
		}
	}

	visibility.BatchCount = int64(len(batches))
	visibility.PromptCount = int64(len(prompts))
	visibility.SurfaceCount = int64(len(surfaces))
	finalizeGEORateMetrics(
		&visibility.Search,
		&visibility.Citation,
		&visibility.Absorption,
		&visibility.BrandMention,
		&visibility.Recommendation,
		&visibility.PriceAccuracy,
	)
	for _, row := range platformRows {
		finalizeGEORateMetrics(
			&row.Search,
			&row.Citation,
			&row.Absorption,
			&row.BrandMention,
			&row.Recommendation,
			&row.PriceAccuracy,
		)
		visibility.Platforms = append(visibility.Platforms, *row)
	}
	sort.Slice(visibility.Platforms, func(i, j int) bool {
		if visibility.Platforms[i].Samples != visibility.Platforms[j].Samples {
			return visibility.Platforms[i].Samples > visibility.Platforms[j].Samples
		}
		if visibility.Platforms[i].Platform != visibility.Platforms[j].Platform {
			return visibility.Platforms[i].Platform < visibility.Platforms[j].Platform
		}
		return visibility.Platforms[i].Surface < visibility.Platforms[j].Surface
	})
	return visibility, nil
}

func addGEOObservationToMetrics(
	observation GEOObservation,
	search *BusinessGEORateMetric,
	citation *BusinessGEORateMetric,
	absorption *BusinessGEORateMetric,
	brandMention *BusinessGEORateMetric,
	recommendation *BusinessGEORateMetric,
	priceAccuracy *BusinessGEORateMetric,
) {
	if observation.SearchStatus != GEOSearchStatusUnknown {
		search.Evaluated++
		if observation.SearchStatus == GEOSearchStatusTriggered {
			search.Positive++
		}
	}
	if observation.CitationStatus != GEOCitationStatusUnknown {
		citation.Evaluated++
		if observation.CitationStatus == GEOCitationStatusCited {
			citation.Positive++
		}
	}
	if observation.AbsorptionLevel != GEOAbsorptionUnknown {
		absorption.Evaluated++
		if observation.AbsorptionLevel == GEOAbsorptionGeneral || observation.AbsorptionLevel == GEOAbsorptionDeep {
			absorption.Positive++
		}
	}
	if observation.BrandStatus != GEOBrandStatusUnknown {
		brandMention.Evaluated++
		recommendation.Evaluated++
		if observation.BrandStatus == GEOBrandStatusMentioned || observation.BrandStatus == GEOBrandStatusRecommended {
			brandMention.Positive++
		}
		if observation.BrandStatus == GEOBrandStatusRecommended {
			recommendation.Positive++
		}
	}
	if observation.PriceStatus == GEOPriceStatusCorrect || observation.PriceStatus == GEOPriceStatusIncorrect {
		priceAccuracy.Evaluated++
		if observation.PriceStatus == GEOPriceStatusCorrect {
			priceAccuracy.Positive++
		}
	}
}

func finalizeGEORateMetrics(metrics ...*BusinessGEORateMetric) {
	for _, metric := range metrics {
		if metric == nil || metric.Evaluated == 0 {
			continue
		}
		rate := float64(metric.Positive) / float64(metric.Evaluated)
		metric.Rate = &rate
	}
}

func businessUSDExchangeRate() float64 {
	if operation_setting.USDExchangeRate > 0 {
		return operation_setting.USDExchangeRate
	}
	return 7.3
}

// Subscription completion mirrors the paid order into top_ups for cash-led stats.
// Business analytics splits recharge and subscription revenue, so mirrored rows
// must be excluded from the recharge side to avoid double-counting.
func businessTopUpsQuery(start, end int64) *gorm.DB {
	query := DB.Model(&TopUp{}).
		Where("top_ups.status = ?", common.TopUpStatusSuccess).
		Where("NOT EXISTS (SELECT 1 FROM subscription_orders WHERE subscription_orders.trade_no = top_ups.trade_no AND subscription_orders.status = ?)", common.TopUpStatusSuccess)
	if start > 0 {
		query = query.Where("top_ups.complete_time >= ?", start)
	}
	if end > 0 {
		query = query.Where("top_ups.complete_time <= ?", end)
	}
	return query
}

func businessTopUpsBetween(start, end int64, requestedScope ...string) (UserTopUpSummary, error) {
	scope := BusinessMarketConsolidated
	if len(requestedScope) > 0 {
		scope = requestedScope[0]
	}
	if scope == BusinessMarketGlobal {
		return businessGlobalPaymentsBetween(start, end)
	}
	type row struct {
		DomesticAmount   int64
		EnterpriseAmount int64
		GlobalQuota      int64
		Count            int64
		MoneyCNY         float64
		MoneyUSD         float64
	}
	var r row
	query := businessTopUpsQuery(start, end)
	if scope == BusinessMarketEnterprise {
		query = query.Where("product_type = ?", TopUpProductTypeEnterpriseCredit)
	}
	if scope == BusinessMarketDomestic {
		query = query.Where("(product_type IS NULL OR product_type NOT IN ?)", []string{"global_credit", TopUpProductTypeEnterpriseCredit}).
			Where("NOT EXISTS (SELECT 1 FROM payment_transactions WHERE payment_transactions.top_up_id = top_ups.id AND payment_transactions.market = ?)", BusinessMarketGlobal)
	}
	if err := query.Select(
		"COALESCE(SUM(CASE WHEN product_type IN ('global_credit','enterprise_credit') THEN 0 ELSE amount END), 0) AS domestic_amount, " +
			"COALESCE(SUM(CASE WHEN product_type = 'enterprise_credit' THEN amount ELSE 0 END), 0) AS enterprise_amount, " +
			"COALESCE(SUM(CASE WHEN product_type = 'global_credit' THEN amount ELSE 0 END), 0) AS global_quota, " +
			"COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_method IN ('stripe','infini','waffo','paypal','anyway') THEN money ELSE 0 END), 0) AS money_usd, " +
			"COALESCE(SUM(CASE WHEN payment_method NOT IN ('stripe','infini','waffo','paypal','anyway','creem') OR payment_method IS NULL OR payment_method = '' THEN money ELSE 0 END), 0) AS money_cny",
	).Scan(&r).Error; err != nil {
		return UserTopUpSummary{}, err
	}
	return UserTopUpSummary{
		TotalQuota: int64(float64(r.DomesticAmount+r.EnterpriseAmount)*common.QuotaPerUnit) + r.GlobalQuota,
		Count:      r.Count,
		MoneyCNY:   r.MoneyCNY,
		MoneyUSD:   r.MoneyUSD,
	}, nil
}

func businessGlobalPaymentsBetween(start, end int64) (UserTopUpSummary, error) {
	type row struct {
		Count    int64
		MoneyCNY float64
		MoneyUSD float64
		Quota    int64
	}
	var r row
	query := DB.Model(&PaymentTransaction{}).
		Where("market = ?", BusinessMarketGlobal).
		Where("status IN ?", []string{PaymentStatusPaid, PaymentStatusPartiallyRefunded, PaymentStatusRefunded})
	if start > 0 {
		query = query.Where("paid_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("paid_at <= ?", end)
	}
	if err := query.Select(
		"COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_currency = 'CNY' THEN payment_amount_minor - refund_amount_minor ELSE 0 END), 0) / 100.0 AS money_cny, " +
			"COALESCE(SUM(CASE WHEN payment_currency = 'USD' THEN payment_amount_minor - refund_amount_minor ELSE 0 END), 0) / 100.0 AS money_usd, " +
			"COALESCE(SUM(quota_granted), 0) AS quota",
	).Scan(&r).Error; err != nil {
		return UserTopUpSummary{}, err
	}
	return UserTopUpSummary{TotalQuota: r.Quota, Count: r.Count, MoneyCNY: r.MoneyCNY, MoneyUSD: r.MoneyUSD}, nil
}

func businessSubscriptionsBetween(start, end int64, scope string) (SubscriptionOrdersSummary, error) {
	switch scope {
	case BusinessMarketGlobal:
		return SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween(start, end, "USD")
	case BusinessMarketEnterprise:
		return SumSuccessfulBeefTVMembershipOrdersForCurrencyBetween(start, end, "CNY")
	case BusinessMarketDomestic:
		return SumSuccessfulSubscriptionOrdersBetween(start, end)
	default:
		dom, err := SumSuccessfulSubscriptionOrdersBetween(start, end)
		if err != nil {
			return SubscriptionOrdersSummary{}, err
		}
		bt, err := SumSuccessfulBeefTVMembershipOrdersBetween(start, end)
		if err != nil {
			return SubscriptionOrdersSummary{}, err
		}
		return MergeSubscriptionOrdersSummary(dom, bt), nil
	}
}

// businessLegacyUSDQuota preserves the historical domestic/global projection.
// Enterprise credits are CNY units, so neither enterprise nor a mixed aggregate
// containing enterprise usage has a meaningful value in this legacy USD field.
func businessLegacyUSDQuota(quota int64, scope string, hasEnterprise bool) *float64 {
	if scope == BusinessMarketEnterprise || hasEnterprise {
		return nil
	}
	value := quotaToUSD(quota)
	return &value
}

func quotaToUSD(quota int64) float64 {
	if common.QuotaPerUnit <= 0 {
		return 0
	}
	return float64(quota) / common.QuotaPerUnit
}

func businessUsageBetween(start, end int64, internalUserIDs map[int]struct{}, scope string) (businessUsageAggregate, error) {
	rows := []struct {
		Type   int
		Market string
		UserID int
		Quota  int64
		Other  string
	}{}
	query := applyBusinessLogMarketScope(LOG_DB.Model(&Log{}).Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}), scope)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	if err := query.Select("type, user_id, quota, other, market").Scan(&rows).Error; err != nil {
		return businessUsageAggregate{}, err
	}
	usage := businessUsageAggregate{}
	customerActiveUsers := map[int]struct{}{}
	internalActiveUsers := map[int]struct{}{}
	for _, row := range rows {
		if row.Market == BusinessMarketEnterprise {
			usage.HasEnterpriseUsage = true
		}
		if row.Type == LogTypeRefund {
			usage.ConsumedQuota -= row.Quota
			if businessUserIsInternal(row.UserID, internalUserIDs) {
				usage.InternalQuota -= row.Quota
				continue
			}
			subscriptionQuota, walletQuota, shortfallQuota, classified := classifyBusinessLogQuota(row.Quota, row.Other)
			usage.SubscriptionQuota -= subscriptionQuota
			usage.WalletQuota -= walletQuota
			usage.ShortfallQuota -= shortfallQuota
			if classified < row.Quota {
				usage.UnclassifiedQuota -= row.Quota - classified
			}
			continue
		}
		usage.RequestCount++
		usage.ConsumedQuota += row.Quota
		if businessUserIsInternal(row.UserID, internalUserIDs) {
			usage.InternalRequestCount++
			usage.InternalQuota += row.Quota
			internalActiveUsers[row.UserID] = struct{}{}
			continue
		}
		usage.CustomerRequestCount++
		customerActiveUsers[row.UserID] = struct{}{}
		subscriptionQuota, walletQuota, shortfallQuota, classified := classifyBusinessLogQuota(row.Quota, row.Other)
		usage.SubscriptionQuota += subscriptionQuota
		usage.WalletQuota += walletQuota
		usage.ShortfallQuota += shortfallQuota
		if classified < row.Quota {
			usage.UnclassifiedQuota += row.Quota - classified
		}
	}
	usage.ActiveAPIUsers = int64(len(customerActiveUsers))
	usage.InternalActiveAPIUsers = int64(len(internalActiveUsers))
	return usage, nil
}

type businessLogBillingMeta struct {
	BillingSource         string `json:"billing_source"`
	BillingObserved       bool   `json:"billing_observed"`
	SubscriptionConsumed  int64  `json:"subscription_consumed"`
	WalletQuotaDeducted   int64  `json:"wallet_quota_deducted"`
	BillingShortfallQuota int64  `json:"billing_shortfall_quota"`
	ShortfallQuota        int64  `json:"shortfall_quota"`
}

func classifyBusinessLogQuota(quota int64, other string) (subscriptionQuota int64, walletQuota int64, shortfallQuota int64, classified int64) {
	if quota <= 0 {
		return 0, 0, 0, 0
	}
	var meta businessLogBillingMeta
	if strings.TrimSpace(other) == "" || common.UnmarshalJsonStr(other, &meta) != nil {
		return 0, 0, 0, 0
	}
	if meta.BillingObserved {
		// Durable online-task logs carry the actually applied deductions. Zero
		// is meaningful when settlement had a shortfall, so never fall back to
		// requested/actual quota merely because an explicit value is zero.
		switch strings.TrimSpace(meta.BillingSource) {
		case "subscription":
			subscriptionQuota = positiveInt64(meta.SubscriptionConsumed)
		case "wallet":
			walletQuota = positiveInt64(meta.WalletQuotaDeducted)
		case "composite":
			subscriptionQuota = positiveInt64(meta.SubscriptionConsumed)
			walletQuota = positiveInt64(meta.WalletQuotaDeducted)
		default:
			return 0, 0, 0, 0
		}
	} else {
		// Preserve historic consume-log semantics for rows written before
		// billing_observed existed.
		switch strings.TrimSpace(meta.BillingSource) {
		case "subscription":
			subscriptionQuota = firstPositiveInt64(meta.SubscriptionConsumed, quota)
		case "wallet":
			walletQuota = quota
		case "composite":
			subscriptionQuota = positiveInt64(meta.SubscriptionConsumed)
			walletQuota = positiveInt64(meta.WalletQuotaDeducted)
		default:
			return 0, 0, 0, 0
		}
	}
	if subscriptionQuota > quota {
		subscriptionQuota = quota
		walletQuota = 0
	}
	if subscriptionQuota+walletQuota > quota {
		walletQuota = quota - subscriptionQuota
	}
	remaining := quota - subscriptionQuota - walletQuota
	if remaining > 0 {
		shortfallQuota = firstPositiveInt64(meta.BillingShortfallQuota, meta.ShortfallQuota)
		if shortfallQuota > remaining {
			shortfallQuota = remaining
		}
	}
	classified = subscriptionQuota + walletQuota + shortfallQuota
	return subscriptionQuota, walletQuota, shortfallQuota, classified
}

func firstPositiveInt64(values ...int64) int64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func positiveInt64(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func businessInternalUserIDSet() (map[int]struct{}, error) {
	ids := []int{}
	if err := DB.Model(&User{}).
		Where("role >= ?", common.RoleAdminUser).
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	result := map[int]struct{}{
		1: {},
		2: {},
	}
	for _, id := range ids {
		result[id] = struct{}{}
	}
	return result, nil
}

func businessUserIsInternal(userID int, internalUserIDs map[int]struct{}) bool {
	_, ok := internalUserIDs[userID]
	return ok
}

func applyBusinessLogMarketScope(query *gorm.DB, scope string) *gorm.DB {
	switch scope {
	case BusinessMarketDomestic:
		return query.Where("market = ?", BusinessMarketDomestic)
	case BusinessMarketEnterprise:
		return query.Where("market = ?", BusinessMarketEnterprise)
	case BusinessMarketGlobal:
		return query.Where("market = ?", BusinessMarketGlobal)
	default:
		return query
	}
}

func businessActiveUserCountsBetween(start, end int64, internalUserIDs map[int]struct{}, scope string) (int64, int64, error) {
	users, err := businessActiveUserSetBetween(start, end, internalUserIDs, scope)
	if err != nil {
		return 0, 0, err
	}
	var internalCount int64
	query := applyBusinessLogMarketScope(LOG_DB.Model(&Log{}).Where("type = ?", LogTypeConsume), scope)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	internalIDs := businessUserIDSlice(internalUserIDs)
	if len(internalIDs) > 0 {
		if err := query.Where("user_id IN ?", internalIDs).
			Distinct("user_id").
			Count(&internalCount).Error; err != nil {
			return 0, 0, err
		}
	}
	return int64(len(users)), internalCount, nil
}

func businessActiveUserSetBetween(start, end int64, internalUserIDs map[int]struct{}, scope ...string) (map[int]struct{}, error) {
	marketScope := BusinessMarketConsolidated
	if len(scope) > 0 {
		marketScope = scope[0]
	}
	query := applyBusinessLogMarketScope(LOG_DB.Model(&Log{}).Where("type = ?", LogTypeConsume), marketScope)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	internalIDs := businessUserIDSlice(internalUserIDs)
	if len(internalIDs) > 0 {
		query = query.Where("user_id NOT IN ?", internalIDs)
	}
	ids := []int{}
	if err := query.Distinct("user_id").Pluck("user_id", &ids).Error; err != nil {
		return nil, err
	}
	result := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		result[id] = struct{}{}
	}
	return result, nil
}

func businessUserIDSlice(users map[int]struct{}) []int {
	ids := make([]int, 0, len(users))
	for id := range users {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func businessBreakdowns(dateRange BusinessDateRange, rate float64, affiliateWithdrawals businessAffiliateWithdrawalAmounts, scope string, internalUserIDs map[int]struct{}) (BusinessBreakdowns, error) {
	start := dateRange.StartTimestamp
	end := dateRange.EndTimestamp
	models, err := businessModelBreakdown(start, end, scope)
	if err != nil {
		return BusinessBreakdowns{}, err
	}
	channels, err := businessChannelBreakdown(start, end, scope)
	if err != nil {
		return BusinessBreakdowns{}, err
	}
	payments, err := businessPaymentBreakdown(start, end, rate, scope)
	if err != nil {
		return BusinessBreakdowns{}, err
	}
	products, err := businessProductBreakdown(start, end, rate, scope)
	if err != nil {
		return BusinessBreakdowns{}, err
	}
	costs := []BusinessCostBreakdown{}
	if businessSummaryIncludesCosts(scope) {
		costs, err = businessCostBreakdown(dateRange.StartDate, dateRange.EndDate, affiliateWithdrawals)
		if err != nil {
			return BusinessBreakdowns{}, err
		}
	}
	shortfalls, err := businessShortfallBreakdown(start, end, scope, internalUserIDs)
	if err != nil {
		return BusinessBreakdowns{}, err
	}
	negativeWallets, err := businessNegativeWalletBreakdown(scope, internalUserIDs)
	if err != nil {
		return BusinessBreakdowns{}, err
	}
	return BusinessBreakdowns{
		Models:          models,
		Channels:        channels,
		PaymentMethods:  payments,
		ProductTypes:    products,
		Costs:           costs,
		Shortfalls:      shortfalls,
		NegativeWallets: negativeWallets,
	}, nil
}

func businessNegativeWalletBreakdown(scope string, internalUserIDs map[int]struct{}) ([]BusinessNegativeWalletItem, error) {
	items := make([]BusinessNegativeWalletItem, 0)
	internalIDs := businessUserIDSlice(internalUserIDs)
	if scope == BusinessMarketDomestic || scope == BusinessMarketConsolidated {
		rows := make([]BusinessNegativeWalletItem, 0)
		query := DB.Table("users").
			Select("users.id AS user_id, users.username AS username, 'domestic' AS market, users.quota AS quota").
			Where("users.quota < 0")
		if len(internalIDs) > 0 {
			query = query.Where("users.id NOT IN ?", internalIDs)
		}
		if err := query.Order("users.quota ASC").Scan(&rows).Error; err != nil {
			return nil, err
		}
		items = append(items, rows...)
	}
	if scope != BusinessMarketDomestic {
		rows := make([]BusinessNegativeWalletItem, 0)
		query := DB.Table("user_wallets").
			Select("user_wallets.user_id AS user_id, users.username AS username, user_wallets.market AS market, user_wallets.quota AS quota").
			Joins("LEFT JOIN users ON users.id = user_wallets.user_id").
			Where("user_wallets.market IN ? AND user_wallets.quota < 0", []string{WalletMarketGlobal, WalletMarketEnterprise})
		if scope != BusinessMarketConsolidated {
			query = query.Where("user_wallets.market = ?", scope)
		}
		if len(internalIDs) > 0 {
			query = query.Where("user_wallets.user_id NOT IN ?", internalIDs)
		}
		if err := query.Order("user_wallets.quota ASC").Scan(&rows).Error; err != nil {
			return nil, err
		}
		items = append(items, rows...)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Market != items[j].Market {
			return items[i].Market < items[j].Market
		}
		if items[i].Quota != items[j].Quota {
			return items[i].Quota < items[j].Quota
		}
		return items[i].UserID < items[j].UserID
	})
	return items, nil
}

func businessNetQuotaExpr() string {
	return fmt.Sprintf("COALESCE(SUM(CASE WHEN type = %d THEN quota WHEN type = %d THEN -quota ELSE 0 END), 0)", LogTypeConsume, LogTypeRefund)
}

func businessConsumeCountExpr() string {
	return fmt.Sprintf("COALESCE(SUM(CASE WHEN type = %d THEN 1 ELSE 0 END), 0)", LogTypeConsume)
}

func businessModelBreakdown(start, end int64, scope string) ([]BusinessBreakdownItem, error) {
	rows := []struct {
		Key   string
		Count int64
		Quota int64
	}{}
	query := applyBusinessLogMarketScope(LOG_DB.Model(&Log{}).Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}), scope)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	netExpr := businessNetQuotaExpr()
	countExpr := businessConsumeCountExpr()
	if err := query.Select("model_name AS key, " + countExpr + " AS count, " + netExpr + " AS quota").
		Group("model_name").
		Order(netExpr + " DESC").
		Limit(10).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]BusinessBreakdownItem, 0, len(rows))
	for _, row := range rows {
		label := strings.TrimSpace(row.Key)
		if label == "" {
			label = "未标记模型"
		}
		items = append(items, BusinessBreakdownItem{
			Key:   row.Key,
			Label: label,
			Count: row.Count,
			Quota: row.Quota,
		})
	}
	return items, nil
}

func businessChannelBreakdown(start, end int64, scope string) ([]BusinessBreakdownItem, error) {
	rows := []struct {
		Key   int
		Count int64
		Quota int64
	}{}
	query := applyBusinessLogMarketScope(LOG_DB.Model(&Log{}).Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}), scope)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	netExpr := businessNetQuotaExpr()
	countExpr := businessConsumeCountExpr()
	if err := query.Select("channel_id AS key, " + countExpr + " AS count, " + netExpr + " AS quota").
		Group("channel_id").
		Order(netExpr + " DESC").
		Limit(10).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]BusinessBreakdownItem, 0, len(rows))
	for _, row := range rows {
		label := fmt.Sprintf("渠道 %d", row.Key)
		if row.Key == 0 {
			label = "未标记渠道"
		}
		items = append(items, BusinessBreakdownItem{
			Key:   fmt.Sprintf("%d", row.Key),
			Label: label,
			Count: row.Count,
			Quota: row.Quota,
		})
	}
	return items, nil
}

func businessPaymentBreakdown(start, end int64, rate float64, requestedScope ...string) ([]BusinessBreakdownItem, error) {
	scope := BusinessMarketConsolidated
	if len(requestedScope) > 0 {
		scope = requestedScope[0]
	}
	if scope == BusinessMarketGlobal {
		return businessGlobalPaymentBreakdown(start, end, rate)
	}
	items := []BusinessBreakdownItem{}
	topupRows := []struct {
		PaymentMethod string
		Count         int64
		Money         float64
	}{}
	topupQuery := businessTopUpsQuery(start, end)
	if scope == BusinessMarketEnterprise {
		topupQuery = topupQuery.Where("product_type = ?", TopUpProductTypeEnterpriseCredit)
	}
	if scope == BusinessMarketDomestic {
		topupQuery = topupQuery.Where("(product_type IS NULL OR product_type NOT IN ?)", []string{"global_credit", TopUpProductTypeEnterpriseCredit}).
			Where("NOT EXISTS (SELECT 1 FROM payment_transactions WHERE payment_transactions.top_up_id = top_ups.id AND payment_transactions.market = ?)", BusinessMarketGlobal)
	}
	if err := topupQuery.Select("payment_method, COUNT(*) AS count, COALESCE(SUM(money), 0) AS money").
		Group("payment_method").Scan(&topupRows).Error; err != nil {
		return nil, err
	}
	for _, row := range topupRows {
		cny, usd := splitTopUpAnalyticsAmount(row.PaymentMethod, row.Money)
		key := firstNonEmptyAnalyticsString(row.PaymentMethod, "legacy")
		items = append(items, BusinessBreakdownItem{
			Key:                  "topup:" + key,
			Label:                "充值 · " + key,
			Count:                row.Count,
			AmountCNY:            cny,
			AmountUSD:            usd,
			RevenueCNYEquivalent: cny + usd*rate,
		})
	}
	subRows := []struct {
		PaymentMethod string
		Count         int64
		Money         float64
	}{}
	subQuery := DB.Model(&SubscriptionOrder{}).Where("status = ?", common.TopUpStatusSuccess)
	if scope == BusinessMarketEnterprise {
		subQuery = subQuery.Where("1 = 0")
	}
	if start > 0 {
		subQuery = subQuery.Where("complete_time >= ?", start)
	}
	if end > 0 {
		subQuery = subQuery.Where("complete_time <= ?", end)
	}
	if err := subQuery.Select("payment_method, COUNT(*) AS count, COALESCE(SUM(money), 0) AS money").
		Group("payment_method").Scan(&subRows).Error; err != nil {
		return nil, err
	}
	for _, row := range subRows {
		cny, usd := splitSubscriptionAnalyticsAmount(row.PaymentMethod, row.Money)
		key := firstNonEmptyAnalyticsString(row.PaymentMethod, "legacy")
		items = append(items, BusinessBreakdownItem{
			Key:                  "subscription:" + key,
			Label:                "订阅 · " + key,
			Count:                row.Count,
			AmountCNY:            cny,
			AmountUSD:            usd,
			RevenueCNYEquivalent: cny + usd*rate,
		})
	}
	if (scope == BusinessMarketEnterprise || scope == BusinessMarketGlobal || scope == BusinessMarketConsolidated) &&
		DB != nil && DB.Migrator().HasTable(&BeefTVMembershipOrder{}) {
		btRows := []struct {
			PaymentMethod string
			Currency      string
			Count         int64
			AmountMinor   int64
		}{}
		btQuery := DB.Model(&BeefTVMembershipOrder{}).Where("status = ?", common.TopUpStatusSuccess)
		if scope == BusinessMarketGlobal {
			btQuery = btQuery.Where("UPPER(TRIM(currency)) = 'USD'")
		} else if scope == BusinessMarketEnterprise {
			btQuery = btQuery.Where("COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') = 'CNY'")
		}
		if start > 0 {
			btQuery = btQuery.Where("complete_time >= ?", start)
		}
		if end > 0 {
			btQuery = btQuery.Where("complete_time <= ?", end)
		}
		if err := btQuery.Select("payment_method, COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') AS currency, COUNT(*) AS count, COALESCE(SUM(amount_fen), 0) AS amount_minor").
			Group("payment_method, COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY')").Scan(&btRows).Error; err != nil {
			return nil, err
		}
		for _, row := range btRows {
			amount := float64(row.AmountMinor) / 100.0
			key := firstNonEmptyAnalyticsString(row.PaymentMethod, "other")
			var cny, usd float64
			if row.Currency == "USD" {
				usd = amount
			} else {
				cny = amount
			}
			items = append(items, BusinessBreakdownItem{
				Key:                  "beeftv_membership:" + key,
				Label:                "会员 · " + key,
				Count:                row.Count,
				AmountCNY:            cny,
				AmountUSD:            usd,
				RevenueCNYEquivalent: cny + usd*rate,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].RevenueCNYEquivalent > items[j].RevenueCNYEquivalent
	})
	return items, nil
}

func businessGlobalPaymentBreakdown(start, end int64, rate float64) ([]BusinessBreakdownItem, error) {
	rows := []struct {
		Provider string
		Count    int64
		MoneyCNY float64
		MoneyUSD float64
	}{}
	query := DB.Model(&PaymentTransaction{}).
		Where("market = ?", BusinessMarketGlobal).
		Where("status IN ?", []string{PaymentStatusPaid, PaymentStatusPartiallyRefunded, PaymentStatusRefunded})
	if start > 0 {
		query = query.Where("paid_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("paid_at <= ?", end)
	}
	if err := query.Select(
		"provider, COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_currency = 'CNY' THEN payment_amount_minor - refund_amount_minor ELSE 0 END), 0) / 100.0 AS money_cny, " +
			"COALESCE(SUM(CASE WHEN payment_currency = 'USD' THEN payment_amount_minor - refund_amount_minor ELSE 0 END), 0) / 100.0 AS money_usd",
	).Group("provider").Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]BusinessBreakdownItem, 0, len(rows))
	for _, row := range rows {
		provider := firstNonEmptyAnalyticsString(row.Provider, "unknown")
		items = append(items, BusinessBreakdownItem{
			Key:                  "global:" + provider,
			Label:                "海外充值 · " + provider,
			Count:                row.Count,
			AmountCNY:            row.MoneyCNY,
			AmountUSD:            row.MoneyUSD,
			RevenueCNYEquivalent: row.MoneyCNY + row.MoneyUSD*rate,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].RevenueCNYEquivalent > items[j].RevenueCNYEquivalent })
	return items, nil
}

func businessProductBreakdown(start, end int64, rate float64, requestedScope ...string) ([]BusinessBreakdownItem, error) {
	scope := BusinessMarketConsolidated
	if len(requestedScope) > 0 {
		scope = requestedScope[0]
	}
	if scope == BusinessMarketGlobal {
		return businessGlobalProductBreakdown(start, end, rate)
	}
	rows := []struct {
		ProductType string
		Count       int64
		MoneyCNY    float64
		MoneyUSD    float64
	}{}
	query := businessTopUpsQuery(start, end)
	if scope == BusinessMarketEnterprise {
		query = query.Where("product_type = ?", TopUpProductTypeEnterpriseCredit)
	}
	if scope == BusinessMarketDomestic {
		query = query.Where("(product_type IS NULL OR product_type NOT IN ?)", []string{"global_credit", TopUpProductTypeEnterpriseCredit}).
			Where("NOT EXISTS (SELECT 1 FROM payment_transactions WHERE payment_transactions.top_up_id = top_ups.id AND payment_transactions.market = ?)", BusinessMarketGlobal)
	}
	err := query.Select(
		"product_type, COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_method IN ('stripe','infini','waffo','paypal','anyway') THEN money ELSE 0 END), 0) AS money_usd, " +
			"COALESCE(SUM(CASE WHEN payment_method NOT IN ('stripe','infini','waffo','paypal','anyway','creem') OR payment_method IS NULL OR payment_method = '' THEN money ELSE 0 END), 0) AS money_cny",
	).Group("product_type").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	items := make([]BusinessBreakdownItem, 0, len(rows)+1)
	for _, row := range rows {
		key := firstNonEmptyAnalyticsString(row.ProductType, "wallet")
		label := "余额充值"
		if key != "wallet" {
			label = key
		}
		items = append(items, BusinessBreakdownItem{
			Key:                  key,
			Label:                label,
			Count:                row.Count,
			AmountCNY:            row.MoneyCNY,
			AmountUSD:            row.MoneyUSD,
			RevenueCNYEquivalent: row.MoneyCNY + row.MoneyUSD*rate,
		})
	}
	sub, err := businessSubscriptionsBetween(start, end, scope)
	if err != nil {
		return nil, err
	}
	items = append(items, BusinessBreakdownItem{
		Key:                  "subscription",
		Label:                "会员订阅",
		Count:                sub.Count,
		AmountCNY:            sub.MoneyCNY,
		AmountUSD:            sub.MoneyUSD,
		RevenueCNYEquivalent: sub.MoneyCNY + sub.MoneyUSD*rate,
	})
	sort.Slice(items, func(i, j int) bool {
		return items[i].RevenueCNYEquivalent > items[j].RevenueCNYEquivalent
	})
	return items, nil
}

func businessGlobalProductBreakdown(start, end int64, rate float64) ([]BusinessBreakdownItem, error) {
	rows := []struct {
		ProductID string
		Count     int64
		MoneyCNY  float64
		MoneyUSD  float64
	}{}
	query := DB.Model(&PaymentTransaction{}).
		Where("market = ?", BusinessMarketGlobal).
		Where("status IN ?", []string{PaymentStatusPaid, PaymentStatusPartiallyRefunded, PaymentStatusRefunded})
	if start > 0 {
		query = query.Where("paid_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("paid_at <= ?", end)
	}
	if err := query.Select(
		"product_id, COUNT(*) AS count, " +
			"COALESCE(SUM(CASE WHEN payment_currency = 'CNY' THEN payment_amount_minor - refund_amount_minor ELSE 0 END), 0) / 100.0 AS money_cny, " +
			"COALESCE(SUM(CASE WHEN payment_currency = 'USD' THEN payment_amount_minor - refund_amount_minor ELSE 0 END), 0) / 100.0 AS money_usd",
	).Group("product_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]BusinessBreakdownItem, 0, len(rows))
	for _, row := range rows {
		productID := firstNonEmptyAnalyticsString(row.ProductID, "global_credit")
		items = append(items, BusinessBreakdownItem{
			Key:                  productID,
			Label:                productID,
			Count:                row.Count,
			AmountCNY:            row.MoneyCNY,
			AmountUSD:            row.MoneyUSD,
			RevenueCNYEquivalent: row.MoneyCNY + row.MoneyUSD*rate,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].RevenueCNYEquivalent > items[j].RevenueCNYEquivalent })
	return items, nil
}

func businessShortfallBreakdown(start, end int64, scope string, internalUserIDs map[int]struct{}) ([]BusinessShortfallItem, error) {
	rows := []struct {
		UserID    int
		Username  string
		ModelName string
		Market    string
		Quota     int64
		Other     string
	}{}
	query := applyBusinessLogMarketScope(LOG_DB.Model(&Log{}).Where("type = ?", LogTypeConsume), scope)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	if err := query.Select("user_id, username, model_name, market, quota, other").Scan(&rows).Error; err != nil {
		return nil, err
	}
	type aggregateKey struct {
		Market    string
		ModelName string
		UserID    int
		Username  string
	}
	aggregates := map[aggregateKey]*BusinessShortfallItem{}
	for _, row := range rows {
		if businessUserIsInternal(row.UserID, internalUserIDs) {
			continue
		}
		_, _, shortfall, _ := classifyBusinessLogQuota(row.Quota, row.Other)
		if shortfall <= 0 {
			continue
		}
		market := strings.TrimSpace(row.Market)
		if market == "" {
			market = BusinessMarketDomestic
		}
		key := aggregateKey{Market: market, ModelName: row.ModelName, UserID: row.UserID, Username: row.Username}
		item := aggregates[key]
		if item == nil {
			item = &BusinessShortfallItem{
				Market: market, ModelName: row.ModelName, UserID: row.UserID, Username: row.Username,
				Reason: "settlement_overrun",
			}
			aggregates[key] = item
		}
		item.RequestCount++
		item.Quota += shortfall
	}
	items := make([]BusinessShortfallItem, 0, len(aggregates))
	for _, item := range aggregates {
		items = append(items, *item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Quota == items[j].Quota {
			return items[i].RequestCount > items[j].RequestCount
		}
		return items[i].Quota > items[j].Quota
	})
	if len(items) > 20 {
		items = items[:20]
	}
	return items, nil
}

func businessCostBreakdown(startDate, endDate string, affiliateWithdrawals businessAffiliateWithdrawalAmounts) ([]BusinessCostBreakdown, error) {
	rows := []struct {
		Category  string
		Source    string
		Direction string
		Count     int64
		AmountCNY float64
	}{}
	query := DB.Model(&BusinessCostEntry{}).Where("status IN ?", realizedBusinessCostStatuses())
	if startDate != "" {
		query = query.Where("date >= ?", startDate)
	}
	if endDate != "" {
		query = query.Where("date <= ?", endDate)
	}
	if err := query.Select("category, source, direction, COUNT(*) AS count, COALESCE(SUM(amount_cny), 0) AS amount_cny").
		Group("category, source, direction").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]BusinessCostBreakdown, 0, len(rows)+1)
	for _, row := range rows {
		direction := NormalizeBusinessCostDirection(row.Direction)
		if direction == BusinessCostDirectionExpense && isAffiliateWithdrawalEvidenceCost(row.Category, row.Source) {
			continue
		}
		category := strings.TrimSpace(row.Category)
		if category == "" {
			category = "未分类"
		}
		source := strings.TrimSpace(row.Source)
		if source == "" {
			source = "未标记来源"
		}
		items = append(items, BusinessCostBreakdown{
			Key:       direction + ":" + category + ":" + source,
			Category:  category,
			Source:    source,
			Direction: direction,
			Count:     row.Count,
			AmountCNY: row.AmountCNY,
		})
	}
	if affiliateWithdrawals.TotalCount > 0 {
		items = append(items, BusinessCostBreakdown{
			Key:       BusinessCostDirectionExpense + ":" + businessAffiliateWithdrawalCostCategory + ":" + businessAffiliateWithdrawalCostSource,
			Category:  businessAffiliateWithdrawalCostCategory,
			Source:    businessAffiliateWithdrawalCostSource,
			Direction: BusinessCostDirectionExpense,
			Count:     affiliateWithdrawals.TotalCount,
			AmountCNY: affiliateWithdrawals.TotalCost,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].AmountCNY > items[j].AmountCNY
	})
	if len(items) > 20 {
		items = items[:20]
	}
	return items, nil
}

type businessCashAmounts struct {
	CostByDate   map[string]float64
	IncomeByDate map[string]float64
	TotalCost    float64
	TotalIncome  float64
}

type businessAffiliateWithdrawalAmounts struct {
	CostByDate map[string]float64
	TotalCost  float64
	TotalCount int64
}

func businessCashAmountsByDate(startDate, endDate string) (businessCashAmounts, error) {
	costByDate, totalCost, err := businessAmountByDate(startDate, endDate, BusinessCostDirectionExpense)
	if err != nil {
		return businessCashAmounts{}, err
	}
	incomeByDate, totalIncome, err := businessAmountByDate(startDate, endDate, BusinessCostDirectionIncome)
	if err != nil {
		return businessCashAmounts{}, err
	}
	return businessCashAmounts{
		CostByDate:   costByDate,
		IncomeByDate: incomeByDate,
		TotalCost:    totalCost,
		TotalIncome:  totalIncome,
	}, nil
}

func businessAmountByDate(startDate, endDate string, direction string) (map[string]float64, float64, error) {
	rows := []struct {
		Date      string
		Category  string
		Source    string
		Direction string
		AmountCNY float64
	}{}
	query := DB.Model(&BusinessCostEntry{}).Where("status IN ?", realizedBusinessCostStatuses())
	if direction == BusinessCostDirectionIncome {
		query = query.Where("direction = ?", BusinessCostDirectionIncome)
	} else {
		query = query.Where("(direction = ? OR direction = '' OR direction IS NULL)", BusinessCostDirectionExpense)
	}
	if startDate != "" {
		query = query.Where("date >= ?", startDate)
	}
	if endDate != "" {
		query = query.Where("date <= ?", endDate)
	}
	if err := query.Select("date, category, source, direction, amount_cny").Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	result := map[string]float64{}
	total := 0.0
	for _, row := range rows {
		if direction != BusinessCostDirectionIncome && isAffiliateWithdrawalEvidenceCost(row.Category, row.Source) {
			continue
		}
		result[row.Date] += row.AmountCNY
		total += row.AmountCNY
	}
	return result, total, nil
}

func businessAffiliateWithdrawalAmountsBetween(start, end int64, loc *time.Location, usdCNYRate float64) (businessAffiliateWithdrawalAmounts, error) {
	if loc == nil {
		loc = time.Local
	}
	if usdCNYRate <= 0 || !isFiniteFloat(usdCNYRate) {
		usdCNYRate = businessUSDExchangeRate()
	}
	rows := []struct {
		Amount    int64
		CreatedAt int64
		Market    string
	}{}
	query := DB.Model(&AffiliateWithdrawal{}).
		Where("status = ?", AffiliateWithdrawalStatusCompleted)
	if start > 0 {
		query = query.Where("created_at >= ?", start)
	}
	if end > 0 {
		query = query.Where("created_at <= ?", end)
	}
	if err := query.Select("amount, created_at, market").Scan(&rows).Error; err != nil {
		return businessAffiliateWithdrawalAmounts{}, err
	}
	result := businessAffiliateWithdrawalAmounts{
		CostByDate: make(map[string]float64),
		TotalCount: int64(len(rows)),
	}
	for _, row := range rows {
		date := time.Unix(row.CreatedAt, 0).In(loc).Format("2006-01-02")
		units := quotaToUSD(row.Amount)
		amountCNY := units
		if NormalizeAffiliateMarket(row.Market) == WalletMarketGlobal {
			amountCNY = units * usdCNYRate
		}
		result.CostByDate[date] += amountCNY
		result.TotalCost += amountCNY
	}
	return result, nil
}

func businessAffiliateSummary(usdCNYRate float64) (BusinessAffiliate, error) {
	var invited int64
	if err := DB.Model(&User{}).Where("inviter_id > 0").Count(&invited).Error; err != nil {
		return BusinessAffiliate{}, err
	}
	domestic, err := businessAffiliateMarketSummary(WalletMarketDomestic, usdCNYRate)
	if err != nil {
		return BusinessAffiliate{}, err
	}
	global, err := businessAffiliateMarketSummary(WalletMarketGlobal, usdCNYRate)
	if err != nil {
		return BusinessAffiliate{}, err
	}
	enterprise, err := businessAffiliateMarketSummary(WalletMarketEnterprise, usdCNYRate)
	if err != nil {
		return BusinessAffiliate{}, err
	}
	return BusinessAffiliate{
		InvitedUsers:             invited,
		CurrentRewardQuota:       domestic.CurrentRewardQuota,
		HistoricalRewardQuota:    domestic.HistoricalRewardQuota,
		TransferredQuota:         domestic.TransferredQuota,
		WithdrawnQuota:           domestic.WithdrawnQuota,
		TransferredUSDEquivalent: domestic.TransferredUSDEquivalent,
		WithdrawnUSDEquivalent:   domestic.WithdrawnUSDEquivalent,
		Markets: map[string]BusinessAffiliateMarket{
			WalletMarketDomestic:   domestic,
			WalletMarketGlobal:     global,
			WalletMarketEnterprise: enterprise,
		},
	}, nil
}

func businessAffiliateMarketSummary(market string, usdCNYRate float64) (BusinessAffiliateMarket, error) {
	market = NormalizeAffiliateMarket(market)
	summary := BusinessAffiliateMarket{
		Market:   market,
		Currency: AffiliateCurrencyForMarket(market),
	}
	if !IsOverseasAffiliateMarket(market) {
		var quotaRow struct {
			Current    int64
			Historical int64
		}
		if err := DB.Model(&User{}).
			Select("COALESCE(SUM(aff_quota), 0) AS current, COALESCE(SUM(aff_history), 0) AS historical").
			Scan(&quotaRow).Error; err != nil {
			return BusinessAffiliateMarket{}, err
		}
		summary.CurrentRewardQuota = quotaRow.Current
		summary.HistoricalRewardQuota = quotaRow.Historical
	} else {
		var walletRow struct {
			Current    int64
			Historical int64
		}
		if err := DB.Model(&AffiliateWallet{}).
			Where("market = ?", market).
			Select("COALESCE(SUM(aff_quota), 0) AS current, COALESCE(SUM(aff_history), 0) AS historical").
			Scan(&walletRow).Error; err != nil {
			return BusinessAffiliateMarket{}, err
		}
		summary.CurrentRewardQuota = walletRow.Current
		summary.HistoricalRewardQuota = walletRow.Historical
	}
	transferQuery := DB.Model(&AffiliateTransfer{})
	withdrawalQuery := DB.Model(&AffiliateWithdrawal{}).Where("status = ?", AffiliateWithdrawalStatusCompleted)
	if IsOverseasAffiliateMarket(market) {
		transferQuery = transferQuery.Where("market = ?", market)
		withdrawalQuery = withdrawalQuery.Where("market = ?", market)
	} else {
		transferQuery = transferQuery.Where("market = ? OR market = ? OR market IS NULL", WalletMarketDomestic, "")
		withdrawalQuery = withdrawalQuery.Where("market = ? OR market = ? OR market IS NULL", WalletMarketDomestic, "")
	}
	if err := transferQuery.Select("COALESCE(SUM(amount), 0)").Scan(&summary.TransferredQuota).Error; err != nil {
		return BusinessAffiliateMarket{}, err
	}
	if err := withdrawalQuery.Select("COALESCE(SUM(amount), 0)").Scan(&summary.WithdrawnQuota).Error; err != nil {
		return BusinessAffiliateMarket{}, err
	}
	summary.TransferredUSDEquivalent = quotaToUSD(summary.TransferredQuota)
	summary.WithdrawnUSDEquivalent = quotaToUSD(summary.WithdrawnQuota)
	if market == WalletMarketEnterprise {
		if usdCNYRate <= 0 || !isFiniteFloat(usdCNYRate) {
			usdCNYRate = businessUSDExchangeRate()
		}
		summary.TransferredUSDEquivalent /= usdCNYRate
		summary.WithdrawnUSDEquivalent /= usdCNYRate
	}
	return summary, nil
}

func businessDataQuality(start, end int64, startDate, endDate string) (BusinessDataQuality, error) {
	var trafficCount int64
	if err := DB.Model(&AnalyticsEvent{}).
		Where("created_at >= ? AND created_at <= ?", start, end).
		Where("event_type IN ?", []string{
			AnalyticsEventPageView,
			AnalyticsEventClick,
			AnalyticsEventEntryView,
			AnalyticsEventEntryClick,
			AnalyticsEventExperienceView,
			AnalyticsEventExperienceStart,
			AnalyticsEventExperienceSuccess,
			AnalyticsEventExperienceFailure,
			AnalyticsEventExperienceCancelled,
		}).
		Count(&trafficCount).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var registerCount int64
	if err := DB.Model(&AnalyticsEvent{}).
		Where("created_at >= ? AND created_at <= ?", start, end).
		Where("event_type = ?", AnalyticsEventRegister).
		Count(&registerCount).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var attributionCount int64
	if err := DB.Model(&AnalyticsUserAttribution{}).Count(&attributionCount).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var costCount int64
	costQuery := DB.Model(&BusinessCostEntry{}).Where("status IN ?", realizedBusinessCostStatuses())
	if startDate != "" {
		costQuery = costQuery.Where("date >= ?", startDate)
	}
	if endDate != "" {
		costQuery = costQuery.Where("date <= ?", endDate)
	}
	if err := costQuery.Count(&costCount).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var withdrawalCount int64
	withdrawalQuery := DB.Model(&AffiliateWithdrawal{}).
		Where("status = ?", AffiliateWithdrawalStatusCompleted)
	if start > 0 {
		withdrawalQuery = withdrawalQuery.Where("created_at >= ?", start)
	}
	if end > 0 {
		withdrawalQuery = withdrawalQuery.Where("created_at <= ?", end)
	}
	if err := withdrawalQuery.Count(&withdrawalCount).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var firstEvent struct {
		FirstAt int64
	}
	if err := DB.Model(&AnalyticsEvent{}).
		Select("COALESCE(MIN(created_at), 0) AS first_at").
		Scan(&firstEvent).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var latestCost struct {
		LatestAt int64
	}
	if err := DB.Model(&BusinessCostEntry{}).
		Where("external_source IN ?", []string{businessLarkSourceCostCenter, businessLarkSourceCashEvent}).
		Select("COALESCE(MAX(updated_at), 0) AS latest_at").
		Scan(&latestCost).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	var latestWithdrawal struct {
		LatestAt int64
	}
	if err := DB.Model(&AffiliateWithdrawal{}).
		Where("status = ?", AffiliateWithdrawalStatusCompleted).
		Select("COALESCE(MAX(updated_at), 0) AS latest_at").
		Scan(&latestWithdrawal).Error; err != nil {
		return BusinessDataQuality{}, err
	}
	if latestWithdrawal.LatestAt > latestCost.LatestAt {
		latestCost.LatestAt = latestWithdrawal.LatestAt
	}
	return BusinessDataQuality{
		TrafficAvailable:      trafficCount > 0,
		RegisterAvailable:     registerCount > 0,
		AttributionAvailable:  attributionCount > 0,
		CostAvailable:         costCount > 0 || withdrawalCount > 0,
		TrafficNote:           "M1 埋点上线后可用；历史 Nginx 日志不作为正式漏斗数据源",
		RegisterNote:          "仅统计 M1 服务端注册事件；历史用户表没有 created_at，不能准确回填",
		AttributionNote:       "注册后按 visitor/session/source 归因；缺 source 时归为 direct",
		CostNote:              "成本来自飞书成本中心、手工现金事件和已完成返佣提现；汇总排除返佣/提现凭证行以避免重复计算，经营成本只计 confirmed/reimbursed/settled",
		AnalyticsFirstEventAt: firstEvent.FirstAt,
		CostLatestUpdatedAt:   latestCost.LatestAt,
	}, nil
}

func businessEntryKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return "unknown"
	}
	return key
}

func businessEntryLabel(key, label string) string {
	label = strings.TrimSpace(label)
	if label != "" {
		return label
	}
	switch businessEntryKey(key) {
	case analyticsEntryOnlineExperience:
		return "在线体验"
	case analyticsEntryTopUp:
		return "账户充值"
	case analyticsEntryMembership:
		return "会员订阅"
	case analyticsEntryDocs:
		return "文档"
	case analyticsEntryAPIKey:
		return "API Key"
	case analyticsEntryPricing:
		return "价格页"
	case analyticsEntryConsole:
		return "控制台"
	case analyticsEntryHome:
		return "首页"
	default:
		return businessEntryKey(key)
	}
}

func businessExperienceAnalytics(dateRange BusinessDateRange) (BusinessExperience, error) {
	rate := businessUSDExchangeRate()
	rows := []struct {
		Id         int
		EventType  string
		EventKey   string
		EventLabel string
		SessionID  string
		VisitorID  string
		AmountCNY  float64
		AmountUSD  float64
		CreatedAt  int64
	}{}
	eventTypes := []string{
		AnalyticsEventEntryView,
		AnalyticsEventEntryClick,
		AnalyticsEventExperienceView,
		AnalyticsEventExperienceStart,
		AnalyticsEventExperienceSuccess,
		AnalyticsEventExperienceFailure,
		AnalyticsEventExperienceCancelled,
		AnalyticsEventRegister,
		AnalyticsEventTopUp,
		AnalyticsEventSubscription,
	}
	if err := DB.Model(&AnalyticsEvent{}).
		Select("id, event_type, event_key, event_label, session_id, visitor_id, amount_cny, amount_usd, created_at").
		Where("created_at >= ? AND created_at <= ?", dateRange.StartTimestamp, dateRange.EndTimestamp).
		Where("event_type IN ?", eventTypes).
		Order("created_at ASC, id ASC").
		Scan(&rows).Error; err != nil {
		return BusinessExperience{}, err
	}

	entries := map[string]*BusinessEntryPointAnalytics{}
	sessionClickedEntries := map[string]map[string]struct{}{}

	getEntry := func(key, label string) *BusinessEntryPointAnalytics {
		key = businessEntryKey(key)
		if entries[key] == nil {
			entries[key] = &BusinessEntryPointAnalytics{
				Key:   key,
				Label: businessEntryLabel(key, label),
			}
		}
		if strings.TrimSpace(label) != "" {
			entries[key].Label = strings.TrimSpace(label)
		}
		return entries[key]
	}
	sessionKey := func(sessionID, visitorID string) string {
		sessionID = strings.TrimSpace(sessionID)
		if sessionID != "" {
			return "s:" + sessionID
		}
		visitorID = strings.TrimSpace(visitorID)
		if visitorID != "" {
			return "v:" + visitorID
		}
		return ""
	}
	markClicked := func(session, key string) {
		if session == "" || key == "" {
			return
		}
		if sessionClickedEntries[session] == nil {
			sessionClickedEntries[session] = map[string]struct{}{}
		}
		sessionClickedEntries[session][key] = struct{}{}
	}
	creditClickedEntries := func(session string, apply func(*BusinessEntryPointAnalytics)) {
		clicked := sessionClickedEntries[session]
		for key := range clicked {
			apply(getEntry(key, ""))
		}
	}

	for _, row := range rows {
		key := businessEntryKey(row.EventKey)
		label := strings.TrimSpace(row.EventLabel)
		session := sessionKey(row.SessionID, row.VisitorID)
		switch row.EventType {
		case AnalyticsEventEntryView:
			getEntry(key, label).Impressions++
		case AnalyticsEventEntryClick:
			entry := getEntry(key, label)
			entry.Clicks++
			markClicked(session, key)
		case AnalyticsEventExperienceView:
			getEntry(analyticsEntryOnlineExperience, label).Impressions++
		case AnalyticsEventExperienceStart:
			getEntry(analyticsEntryOnlineExperience, label).Starts++
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				if entry.Key != analyticsEntryOnlineExperience {
					entry.Starts++
				}
			})
		case AnalyticsEventExperienceSuccess:
			getEntry(analyticsEntryOnlineExperience, label).Successes++
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				if entry.Key != analyticsEntryOnlineExperience {
					entry.Successes++
				}
			})
		case AnalyticsEventExperienceFailure:
			getEntry(analyticsEntryOnlineExperience, label).Failures++
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				if entry.Key != analyticsEntryOnlineExperience {
					entry.Failures++
				}
			})
		case AnalyticsEventExperienceCancelled:
			getEntry(analyticsEntryOnlineExperience, label).Cancellations++
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				if entry.Key != analyticsEntryOnlineExperience {
					entry.Cancellations++
				}
			})
		case AnalyticsEventRegister:
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				entry.Registrations++
			})
		case AnalyticsEventTopUp:
			revenue := row.AmountCNY + row.AmountUSD*rate
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				entry.TopUps++
				entry.RevenueCNYEquivalent += revenue
			})
		case AnalyticsEventSubscription:
			revenue := row.AmountCNY + row.AmountUSD*rate
			creditClickedEntries(session, func(entry *BusinessEntryPointAnalytics) {
				entry.Subscriptions++
				entry.RevenueCNYEquivalent += revenue
			})
		}
	}

	items := make([]BusinessEntryPointAnalytics, 0, len(entries))
	for _, entry := range entries {
		if entry.Impressions > 0 {
			entry.ClickThroughRate = float64(entry.Clicks) / float64(entry.Impressions)
		}
		if entry.Clicks > 0 {
			entry.StartRate = float64(entry.Starts) / float64(entry.Clicks)
			entry.PaidConversionRate = float64(entry.TopUps+entry.Subscriptions) / float64(entry.Clicks)
		}
		if entry.Starts > 0 {
			entry.SuccessRate = float64(entry.Successes) / float64(entry.Starts)
		}
		items = append(items, *entry)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].RevenueCNYEquivalent != items[j].RevenueCNYEquivalent {
			return items[i].RevenueCNYEquivalent > items[j].RevenueCNYEquivalent
		}
		if items[i].Clicks != items[j].Clicks {
			return items[i].Clicks > items[j].Clicks
		}
		return items[i].Key < items[j].Key
	})

	online := getEntry(analyticsEntryOnlineExperience, "")
	funnelDefs := []struct {
		key   string
		label string
		count int64
	}{
		{"online_experience_impression", "在线体验曝光", online.Impressions},
		{"online_experience_click", "在线体验点击", online.Clicks},
		{AnalyticsEventExperienceStart, "开始对话", online.Starts},
		{AnalyticsEventExperienceSuccess, "成功返回", online.Successes},
		{AnalyticsEventExperienceFailure, "失败/超时", online.Failures},
	}
	funnel := make([]BusinessExperienceStep, 0, len(funnelDefs))
	var previous int64
	for _, def := range funnelDefs {
		rateFromPrevious := 0.0
		rateBase := previous
		if def.key == AnalyticsEventExperienceFailure {
			rateBase = online.Starts
		}
		if rateBase > 0 {
			rateFromPrevious = float64(def.count) / float64(rateBase)
		}
		funnel = append(funnel, BusinessExperienceStep{
			Key:                    def.key,
			Label:                  def.label,
			Count:                  def.count,
			ConversionFromPrevious: rateFromPrevious,
		})
		previous = def.count
	}

	return BusinessExperience{
		Funnel:  funnel,
		Entries: items,
	}, nil
}

func businessSourceROI(dateRange BusinessDateRange) ([]BusinessSourceROI, error) {
	rate := businessUSDExchangeRate()
	firstPaidAtByUser, err := businessFirstPaidAtByUser(dateRange)
	if err != nil {
		return nil, err
	}
	rows := []struct {
		UserID         int
		Source         string
		Medium         string
		Campaign       string
		AdID           string
		Path           string
		Referrer       string
		EventType      string
		FirstCreatedAt int64
		Count          int64
		AmountCNY      float64
		AmountUSD      float64
	}{}
	if err := DB.Model(&AnalyticsEvent{}).
		Select("user_id, source, medium, campaign, ad_id, path, referrer, event_type, MIN(created_at) AS first_created_at, COUNT(*) AS count, COALESCE(SUM(amount_cny), 0) AS amount_cny, COALESCE(SUM(amount_usd), 0) AS amount_usd").
		Where("created_at >= ? AND created_at <= ?", dateRange.StartTimestamp, dateRange.EndTimestamp).
		Group("user_id, source, medium, campaign, ad_id, path, referrer, event_type").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := map[string]*BusinessSourceROI{}
	paidUsers := map[string]map[int]struct{}{}
	firstPaidUsers := map[string]map[int]struct{}{}
	firstPaidSourceByUser := map[int]string{}
	get := func(source, medium, campaign, adID, path, referrer string) (string, *BusinessSourceROI) {
		meta := businessSourceROIMetadataForEvent(source, medium, campaign, adID, path, referrer)
		if result[meta.Key] == nil {
			result[meta.Key] = &BusinessSourceROI{
				Source:         meta.Source,
				SourceCategory: meta.Category,
				Medium:         meta.Medium,
				Campaign:       meta.Campaign,
				AdID:           meta.AdID,
			}
		}
		item := result[meta.Key]
		item.RawSources = appendUniqueBusinessSource(item.RawSources, meta.RawSource)
		return meta.Key, item
	}
	for _, row := range rows {
		key, item := get(row.Source, row.Medium, row.Campaign, row.AdID, row.Path, row.Referrer)
		switch row.EventType {
		case AnalyticsEventClick, AnalyticsEventEntryClick:
			item.Clicks += row.Count
		case AnalyticsEventPageView:
			item.Visits += row.Count
		case AnalyticsEventRegister:
			item.Registrations += row.Count
		case AnalyticsEventFirstSuccessfulRequest:
			item.FirstSuccessfulRequests += row.Count
		case AnalyticsEventTopUp:
			item.TopUps += row.Count
		case AnalyticsEventSubscription:
			item.Subscriptions += row.Count
		}
		if (row.EventType == AnalyticsEventTopUp || row.EventType == AnalyticsEventSubscription) && row.UserID > 0 {
			if paidUsers[key] == nil {
				paidUsers[key] = map[int]struct{}{}
			}
			paidUsers[key][row.UserID] = struct{}{}
			if firstPaidAt, ok := firstPaidAtByUser[row.UserID]; ok && row.FirstCreatedAt == firstPaidAt {
				if firstPaidUsers[key] == nil {
					firstPaidUsers[key] = map[int]struct{}{}
				}
				firstPaidUsers[key][row.UserID] = struct{}{}
				firstPaidSourceByUser[row.UserID] = key
			}
		}
		item.RevenueCNYEquivalent += row.AmountCNY + row.AmountUSD*rate
	}
	cohortRevenueBySource, err := businessCohortRevenueBySource(firstPaidSourceByUser, rate)
	if err != nil {
		return nil, err
	}
	costRows := []struct {
		Source   string
		Category string
		Sum      float64
	}{}
	costQuery := DB.Model(&BusinessCostEntry{}).
		Where("status IN ?", realizedBusinessCostStatuses()).
		Where("(direction = ? OR direction = '' OR direction IS NULL)", BusinessCostDirectionExpense)
	if dateRange.StartDate != "" {
		costQuery = costQuery.Where("date >= ?", dateRange.StartDate)
	}
	if dateRange.EndDate != "" {
		costQuery = costQuery.Where("date <= ?", dateRange.EndDate)
	}
	if err := costQuery.Select("source, category, COALESCE(SUM(amount_cny), 0) AS sum").Group("source, category").Scan(&costRows).Error; err != nil {
		return nil, err
	}
	for _, row := range costRows {
		if isAffiliateWithdrawalEvidenceCost(row.Category, row.Source) {
			continue
		}
		if strings.TrimSpace(row.Source) == "" || !isBusinessSourceROICostCategory(row.Category) {
			continue
		}
		matchingKeys := businessSourceROICostKeys(result, row.Source)
		if len(matchingKeys) == 1 {
			item := result[matchingKeys[0]]
			item.CostCNY += row.Sum
			item.RawSources = appendUniqueBusinessSource(item.RawSources, row.Source)
		} else if len(matchingKeys) > 1 {
			var totalVisits int64
			for _, key := range matchingKeys {
				totalVisits += result[key].Visits
			}
			for _, key := range matchingKeys {
				item := result[key]
				weight := 1 / float64(len(matchingKeys))
				if totalVisits > 0 {
					weight = float64(item.Visits) / float64(totalVisits)
				}
				item.CostCNY += row.Sum * weight
				item.CostEstimated = true
				item.RawSources = appendUniqueBusinessSource(item.RawSources, row.Source)
			}
		}
	}
	items := make([]BusinessSourceROI, 0, len(result))
	for key, item := range result {
		item.PaidUsers = int64(len(paidUsers[key]))
		item.FirstPaidUsers = int64(len(firstPaidUsers[key]))
		item.GrossProfitCNY = item.RevenueCNYEquivalent - item.CostCNY
		paid := item.PaidUsers
		if item.Visits > 0 {
			item.VisitRegistrationRate = float64(item.Registrations) / float64(item.Visits)
			item.VisitPaidRate = float64(paid) / float64(item.Visits)
			item.RevenuePerVisitCNY = item.RevenueCNYEquivalent / float64(item.Visits)
		}
		if item.Registrations > 0 {
			item.RegistrationPaidRate = float64(paid) / float64(item.Registrations)
		}
		if item.FirstPaidUsers > 0 {
			item.CAC = item.CostCNY / float64(item.FirstPaidUsers)
			item.CohortLTVToDateCNY = cohortRevenueBySource[key] / float64(item.FirstPaidUsers)
		}
		sort.Strings(item.RawSources)
		items = append(items, *item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].RevenueCNYEquivalent != items[j].RevenueCNYEquivalent {
			return items[i].RevenueCNYEquivalent > items[j].RevenueCNYEquivalent
		}
		if items[i].Visits != items[j].Visits {
			return items[i].Visits > items[j].Visits
		}
		return items[i].Source < items[j].Source
	})
	return items, nil
}

func businessFirstPaidAtByUser(dateRange BusinessDateRange) (map[int]int64, error) {
	rows := []struct {
		UserID      int
		FirstPaidAt int64
	}{}
	err := DB.Model(&AnalyticsEvent{}).
		Select("user_id, MIN(created_at) AS first_paid_at").
		Where("user_id > 0 AND event_type IN ?", []string{AnalyticsEventTopUp, AnalyticsEventSubscription}).
		Group("user_id").
		Having("MIN(created_at) >= ? AND MIN(created_at) <= ?", dateRange.StartTimestamp, dateRange.EndTimestamp).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make(map[int]int64, len(rows))
	for _, row := range rows {
		result[row.UserID] = row.FirstPaidAt
	}
	return result, nil
}

func businessCohortRevenueBySource(userSource map[int]string, rate float64) (map[string]float64, error) {
	result := map[string]float64{}
	if len(userSource) == 0 {
		return result, nil
	}
	userIDs := make([]int, 0, len(userSource))
	for userID := range userSource {
		userIDs = append(userIDs, userID)
	}
	const batchSize = 500
	for start := 0; start < len(userIDs); start += batchSize {
		end := start + batchSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		rows := []struct {
			UserID    int
			AmountCNY float64
			AmountUSD float64
		}{}
		if err := DB.Model(&AnalyticsEvent{}).
			Select("user_id, COALESCE(SUM(amount_cny), 0) AS amount_cny, COALESCE(SUM(amount_usd), 0) AS amount_usd").
			Where("user_id IN ? AND event_type IN ?", userIDs[start:end], []string{AnalyticsEventTopUp, AnalyticsEventSubscription}).
			Group("user_id").
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			result[userSource[row.UserID]] += row.AmountCNY + row.AmountUSD*rate
		}
	}
	return result, nil
}

func businessSourceROICostKeys(items map[string]*BusinessSourceROI, source string) []string {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil
	}
	exact := make([]string, 0, 1)
	for key, item := range items {
		labels := []string{
			item.Campaign,
			item.AdID,
			strings.TrimSpace(item.Source + " / " + item.Campaign),
			strings.TrimSpace(item.Source + " / " + item.AdID),
		}
		for _, label := range labels {
			if label != "" && strings.EqualFold(source, label) {
				exact = append(exact, key)
				break
			}
		}
	}
	if len(exact) > 0 {
		return exact
	}
	baseSource := businessSourceROIMetadataFor(source).Source
	for key, item := range items {
		if item.Source == baseSource {
			exact = append(exact, key)
		}
	}
	return exact
}

type businessSourceROIMetadata struct {
	Key       string
	Source    string
	Category  string
	Medium    string
	Campaign  string
	AdID      string
	RawSource string
}

func businessSourceROIMetadataFor(source string) businessSourceROIMetadata {
	return businessSourceROIMetadataForEvent(source, "", "", "", "", "")
}

func businessSourceROIMetadataForEvent(source, medium, campaign, adID, path, referrer string) businessSourceROIMetadata {
	raw := NormalizeAnalyticsSource(source)
	host := businessSourceROIHost(raw)
	var meta businessSourceROIMetadata
	if host == "" || host == "direct" || host == "(direct)" || host == "none" || host == "unknown" || host == "未标记来源" {
		meta = businessDirectSourceROIMetadata(raw, medium, campaign, adID, path, referrer)
	} else {
		switch {
		case businessHostMatches(host, "accounts.google.com"):
			meta = businessSourceROIMetadata{Source: "Google OAuth", Category: businessSourceCategorySystem, RawSource: raw}
		case isBusinessPaymentReturnHost(host):
			meta = businessSourceROIMetadata{Source: "支付回跳", Category: businessSourceCategorySystem, RawSource: raw}
		case isBusinessTwitterHost(host):
			meta = businessSourceROIMetadata{Source: "X/Twitter", Category: businessSourceCategorySocial, RawSource: raw}
		case host == "gemini" || businessHostMatches(host, "gemini.google.com"):
			meta = businessSourceROIMetadata{Source: "Gemini", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "claude" || businessHostMatches(host, "claude.ai"):
			meta = businessSourceROIMetadata{Source: "Claude", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "copilot" || businessHostMatches(host, "copilot.microsoft.com"):
			meta = businessSourceROIMetadata{Source: "Microsoft Copilot", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "grok" || businessHostMatches(host, "grok.com"):
			meta = businessSourceROIMetadata{Source: "Grok", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "poe" || businessHostMatches(host, "poe.com"):
			meta = businessSourceROIMetadata{Source: "Poe", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "you.com" || businessHostMatches(host, "you.com"):
			meta = businessSourceROIMetadata{Source: "You.com", Category: businessSourceCategorySearch, RawSource: raw}
		case isBusinessGoogleSearchHost(host):
			meta = businessSourceROIMetadata{Source: "Google Search", Category: businessSourceCategorySearch, RawSource: raw}
		case isBusinessBingSearchHost(host):
			meta = businessSourceROIMetadata{Source: "Bing/MSN", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "perplexity" || businessHostMatches(host, "perplexity.ai"):
			meta = businessSourceROIMetadata{Source: "Perplexity", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "chatgpt" || businessHostMatches(host, "chatgpt.com") || businessHostMatches(host, "chat.openai.com"):
			meta = businessSourceROIMetadata{Source: "ChatGPT", Category: businessSourceCategorySearch, RawSource: raw}
		case host == "doubao" || host == "豆包" || businessHostMatches(host, "doubao.com"):
			meta = businessSourceROIMetadata{Source: "豆包", Category: businessSourceCategorySearch, RawSource: raw}
		case isBusinessInternalHost(host):
			meta = businessSourceROIMetadata{Source: "内部/本地", Category: businessSourceCategoryInternal, RawSource: raw}
		case businessHostMatches(host, "feishu.cn") || businessHostMatches(host, "larksuite.com"):
			meta = businessSourceROIMetadata{Source: "Feishu/Lark", Category: businessSourceCategoryReferral, RawSource: raw}
		default:
			meta = businessSourceROIMetadata{Source: canonicalBusinessSourceName(raw, host), Category: businessSourceCategoryReferral, RawSource: raw}
		}
	}
	meta.Medium = strings.TrimSpace(medium)
	meta.Campaign = strings.TrimSpace(campaign)
	meta.AdID = strings.TrimSpace(adID)
	meta.Key = businessSourceROIKey(meta.Source, meta.Campaign, meta.AdID)
	return meta
}

func businessDirectSourceROIMetadata(raw, medium, campaign, adID, path, referrer string) businessSourceROIMetadata {
	if value := strings.TrimSpace(campaign); value != "" {
		return businessSourceROIMetadata{
			Source:    "direct / campaign:" + value,
			Category:  businessSourceCategoryUnknown,
			RawSource: businessDirectRawSource(raw, medium, campaign, adID, path, referrer),
		}
	}
	label, category := businessDirectLandingLabel(path)
	return businessSourceROIMetadata{
		Source:    "direct / " + label,
		Category:  category,
		RawSource: businessDirectRawSource(raw, medium, campaign, adID, path, referrer),
	}
}

func businessSourceROIKey(source, campaign, adID string) string {
	return strings.Join([]string{strings.TrimSpace(source), strings.TrimSpace(campaign), strings.TrimSpace(adID)}, "\x00")
}

func businessDirectLandingLabel(path string) (string, string) {
	normalized := businessAnalyticsPathOnly(path)
	switch {
	case normalized == "":
		return "未知入口", businessSourceCategoryUnknown
	case normalized == "/":
		return "首页", businessSourceCategoryUnknown
	case strings.HasPrefix(normalized, "/chat"):
		return "在线体验", businessSourceCategoryUnknown
	case strings.HasPrefix(normalized, "/pricing") || strings.HasPrefix(normalized, "/price"):
		return "价格页", businessSourceCategoryUnknown
	case strings.HasPrefix(normalized, "/answers"):
		return "GEO 答案页", businessSourceCategorySearch
	case strings.HasPrefix(normalized, "/topup") ||
		strings.HasPrefix(normalized, "/payment") ||
		strings.HasPrefix(normalized, "/pay") ||
		strings.HasPrefix(normalized, "/subscription") ||
		strings.HasPrefix(normalized, "/console/topup") ||
		strings.HasPrefix(normalized, "/console/subscription"):
		return "充值/订阅", businessSourceCategoryUnknown
	case strings.HasPrefix(normalized, "/docs") ||
		strings.HasPrefix(normalized, "/doc") ||
		strings.HasPrefix(normalized, "/api-docs"):
		return "文档", businessSourceCategoryUnknown
	case strings.HasPrefix(normalized, "/oauth"):
		return "登录回调", businessSourceCategorySystem
	case strings.HasPrefix(normalized, "/login") ||
		strings.HasPrefix(normalized, "/register"):
		return "登录/注册", businessSourceCategoryUnknown
	case strings.HasPrefix(normalized, "/console") ||
		strings.HasPrefix(normalized, "/dashboard") ||
		strings.HasPrefix(normalized, "/token") ||
		strings.HasPrefix(normalized, "/log"):
		return "控制台", businessSourceCategoryInternal
	default:
		return "其他落地页", businessSourceCategoryUnknown
	}
}

func businessAnalyticsPathOnly(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if strings.Contains(path, "://") {
		if parsed, err := url.Parse(path); err == nil {
			path = parsed.Path
		}
	}
	if value, _, ok := strings.Cut(path, "?"); ok {
		path = value
	}
	if value, _, ok := strings.Cut(path, "#"); ok {
		path = value
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return strings.ToLower(path)
}

func businessDirectRawSource(raw, medium, campaign, adID, path, referrer string) string {
	parts := []string{NormalizeAnalyticsSource(raw)}
	if value := strings.TrimSpace(medium); value != "" {
		parts = append(parts, "medium="+value)
	}
	if value := strings.TrimSpace(campaign); value != "" {
		parts = append(parts, "campaign="+value)
	}
	if value := strings.TrimSpace(adID); value != "" {
		parts = append(parts, "ad_id="+value)
	}
	if value := businessAnalyticsPathOnly(path); value != "" {
		parts = append(parts, "path="+value)
	}
	if value := strings.TrimSpace(referrer); value != "" {
		parts = append(parts, "referrer="+value)
	}
	return strings.Join(parts, " | ")
}

func businessSourceROIHost(source string) string {
	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		return ""
	}
	if strings.Contains(source, "://") {
		if parsed, err := url.Parse(source); err == nil && parsed.Hostname() != "" {
			source = parsed.Hostname()
		}
	}
	if value, _, ok := strings.Cut(source, "/"); ok {
		source = value
	}
	if value, _, ok := strings.Cut(source, "?"); ok {
		source = value
	}
	if value, _, ok := strings.Cut(source, "#"); ok {
		source = value
	}
	source = strings.TrimSuffix(source, ".")
	source = strings.TrimPrefix(source, "www.")
	return source
}

func canonicalBusinessSourceName(raw, host string) string {
	if host == "" {
		return raw
	}
	return host
}

func businessHostMatches(host string, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func isBusinessPaymentReturnHost(host string) bool {
	paymentDomains := []string{
		"ikunpay.com",
		"stripe.com",
		"paypal.com",
		"alipay.com",
		"tenpay.com",
		"pay.weixin.qq.com",
		"creem.io",
	}
	for _, domain := range paymentDomains {
		if businessHostMatches(host, domain) {
			return true
		}
	}
	return false
}

func isBusinessTwitterHost(host string) bool {
	switch host {
	case "t.co", "x", "x.com", "twitter", "twitter.com", "mobile.twitter.com", "com.twitter.android", "com.twitter.ios":
		return true
	default:
		return false
	}
}

func isBusinessGoogleSearchHost(host string) bool {
	return host == "google" || host == "google.com" || strings.HasPrefix(host, "google.") || strings.Contains(host, ".google.")
}

func isBusinessBingSearchHost(host string) bool {
	return host == "bing" || businessHostMatches(host, "bing.com") || businessHostMatches(host, "msn.cn")
}

func isBusinessInternalHost(host string) bool {
	return host == "localhost" ||
		host == "127.0.0.1" ||
		host == "::1" ||
		businessHostMatches(host, "beefapi.com")
}

func appendUniqueBusinessSource(sources []string, source string) []string {
	source = NormalizeAnalyticsSource(source)
	for _, current := range sources {
		if current == source {
			return sources
		}
	}
	return append(sources, source)
}

func isBusinessSourceROICostCategory(category string) bool {
	normalized := strings.ToLower(strings.TrimSpace(category))
	if normalized == "" {
		return false
	}
	blockedKeywords := []string{
		"model", "server", "vps", "infra", "cloud",
		"模型", "服务器", "基础设施", "云", "供应商", "采购", "测试", "工具",
	}
	for _, keyword := range blockedKeywords {
		if strings.Contains(normalized, keyword) {
			return false
		}
	}
	allowedKeywords := []string{
		"ad", "ads", "advert", "campaign", "marketing", "promo", "promotion",
		"affiliate", "referral", "cpc", "sem", "seo", "channel",
		"广告", "投放", "推广", "营销", "获客", "渠道费用", "代理", "分佣", "返佣", "联盟",
	}
	for _, keyword := range allowedKeywords {
		if strings.Contains(normalized, keyword) {
			return true
		}
	}
	return false
}

func isAffiliateWithdrawalEvidenceCost(category, source string) bool {
	category = strings.TrimSpace(category)
	source = strings.TrimSpace(source)
	if category == "代理分佣" {
		return true
	}
	if strings.Contains(source, "代理分佣") ||
		strings.Contains(source, "提现") {
		return true
	}
	return category == "人工服务" && strings.Contains(source, "分佣")
}

func realizedBusinessCostStatuses() []string {
	return []string{
		BusinessCostStatusConfirmed,
		BusinessCostStatusReimbursed,
		BusinessCostStatusSettled,
	}
}
