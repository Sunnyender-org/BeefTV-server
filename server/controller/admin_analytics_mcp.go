package controller

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	AdminAnalyticsMCPServerName    = "beeftv-analytics"
	AdminAnalyticsMCPServerVersion = "1.0.0"
	AdminAnalyticsMCPMaxBodyBytes  = 64 << 10
	adminAnalyticsMCPQueryTimeout  = 15 * time.Second
	adminAnalyticsMCPMaxPage       = 100000
)

// noStoreResponseWriter guarantees Cache-Control: no-store, no-transform even
// though go-sdk's StreamableHTTPHandler sets Cache-Control: no-cache, no-transform.
type noStoreResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *noStoreResponseWriter) enforceHeaders() {
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}

func (w *noStoreResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.enforceHeaders()
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStoreResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.enforceHeaders()
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *noStoreResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func resolveAnalyticsDateRange(rangeKey, startDate, endDate, tzName string, maxDays int) (model.BusinessDateRange, *time.Location, error) {
	tz := strings.TrimSpace(tzName)
	if tz == "" {
		tz = defaultBusinessTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return model.BusinessDateRange{}, nil, fmt.Errorf("invalid timezone %q", tz)
	}
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	startText := strings.TrimSpace(startDate)
	endText := strings.TrimSpace(endDate)
	rk := strings.ToLower(strings.TrimSpace(rangeKey))

	var startDay, endDay time.Time
	if startText != "" || endText != "" || rk == "custom" {
		if startText == "" || endText == "" {
			return model.BusinessDateRange{}, nil, errors.New("start_date and end_date must both be provided (YYYY-MM-DD)")
		}
		startDay, err = time.ParseInLocation("2006-01-02", startText, loc)
		if err != nil {
			return model.BusinessDateRange{}, nil, errors.New("start_date must be YYYY-MM-DD")
		}
		endDay, err = time.ParseInLocation("2006-01-02", endText, loc)
		if err != nil {
			return model.BusinessDateRange{}, nil, errors.New("end_date must be YYYY-MM-DD")
		}
	} else {
		switch rk {
		case "today", "1d":
			startDay, endDay = today, today
		case "yesterday":
			y := today.AddDate(0, 0, -1)
			startDay, endDay = y, y
		case "3d":
			startDay, endDay = today.AddDate(0, 0, -2), today
		case "14d":
			startDay, endDay = today.AddDate(0, 0, -13), today
		case "30d":
			startDay, endDay = today.AddDate(0, 0, -29), today
		case "90d":
			startDay, endDay = today.AddDate(0, 0, -89), today
		case "this_month":
			startDay = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc)
			endDay = today
		case "last_month":
			firstThisMonth := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, loc)
			startDay = firstThisMonth.AddDate(0, -1, 0)
			endDay = firstThisMonth.AddDate(0, 0, -1)
		case "", "7d":
			startDay, endDay = today.AddDate(0, 0, -6), today
		default:
			return model.BusinessDateRange{}, nil, fmt.Errorf("unsupported range %q (use today, yesterday, 3d, 7d, 14d, 30d, 90d, this_month, last_month, or provide start_date/end_date)", rangeKey)
		}
	}

	if endDay.Before(startDay) {
		return model.BusinessDateRange{}, nil, errors.New("end_date must be on or after start_date")
	}
	days := int(math.Round(endDay.Sub(startDay).Hours()/24)) + 1
	if maxDays > 0 && days > maxDays {
		return model.BusinessDateRange{}, nil, fmt.Errorf("date range spans %d days, exceeding maximum %d days", days, maxDays)
	}
	return model.BusinessDateRange{
		StartDate:      startDay.Format("2006-01-02"),
		EndDate:        endDay.Format("2006-01-02"),
		StartTimestamp: startDay.Unix(),
		EndTimestamp:   endDay.AddDate(0, 0, 1).Add(-time.Second).Unix(),
		Timezone:       tz,
	}, loc, nil
}

func resolveAnalyticsMarket(raw string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(raw))
	if m == "" {
		return model.WalletMarketEnterprise, nil
	}
	switch m {
	case model.WalletMarketEnterprise, model.WalletMarketDomestic, model.WalletMarketGlobal, "all":
		return m, nil
	case model.BusinessMarketConsolidated:
		return "all", nil
	default:
		return "", fmt.Errorf("invalid market %q (use enterprise, domestic, global, or all)", raw)
	}
}

func validateAnalyticsPage(page int) (int, error) {
	if page <= 0 {
		return 1, nil
	}
	if page > adminAnalyticsMCPMaxPage {
		return 0, fmt.Errorf("page %d exceeds maximum %d", page, adminAnalyticsMCPMaxPage)
	}
	return page, nil
}

func auditAnalyticsMCPTool[In any, Out any](toolName string, fn func(context.Context, In) (Out, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		start := time.Now()
		caller := middleware.AdminAnalyticsMCPCallerFromContext(ctx)
		if caller == "" {
			caller = "unknown"
		}
		clientIP := middleware.AdminAnalyticsMCPClientIPFromContext(ctx)
		qctx, cancel := context.WithTimeout(ctx, adminAnalyticsMCPQueryTimeout)
		defer cancel()

		out, err := fn(qctx, input)
		durMS := time.Since(start).Milliseconds()
		if err != nil {
			common.SysLog(fmt.Sprintf("[analytics-mcp] caller=%q ip=%s tool=%s duration_ms=%d ok=false err=%q", caller, clientIP, toolName, durMS, err.Error()))
			var zero Out
			return nil, zero, err
		}
		common.SysLog(fmt.Sprintf("[analytics-mcp] caller=%q ip=%s tool=%s duration_ms=%d ok=true", caller, clientIP, toolName, durMS))
		return nil, out, nil
	}
}

// NewAdminAnalyticsMCPHandler constructs a stateless Streamable HTTP MCP server
// exposing read-only BeefTV business, usage, task, billing, and operator data.
func NewAdminAnalyticsMCPHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    AdminAnalyticsMCPServerName,
		Version: AdminAnalyticsMCPServerVersion,
	}, nil)
	registerAdminAnalyticsMCPTools(server)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, AdminAnalyticsMCPMaxBodyBytes)
		}
		nw := &noStoreResponseWriter{ResponseWriter: w}
		nw.enforceHeaders()
		handler.ServeHTTP(nw, r)
	})
}

func registerAdminAnalyticsMCPTools(server *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_model_usage_timeseries",
		Description: "Get per-model consumption ranking (CNY/USD amount, quota, requests, tokens, share %) and hourly or daily time series from quota_data. Replaces the legacy Model Data Analysis chart.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("get_model_usage_timeseries", analyticsMCPModelUsageTimeseries))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_user_usage_ranking",
		Description: "Rank users by consumption, request count, or tokens over a date range, including username, display_name, email, top model, current enterprise balance, and optional daily series for top users.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("get_user_usage_ranking", analyticsMCPUserUsageRanking))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_business_summary",
		Description: "Get the canonical Business Review summary: revenue (CNY/USD), top-up/subscription orders, consumed quota, customer vs internal traffic, gross profit, daily series, model/channel/payment rankings, shortfalls, negative wallets, and affiliate totals.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("get_business_summary", analyticsMCPBusinessSummary))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_business_overview_details",
		Description: "Get detailed Business Review analytics sections: conversion funnel, user growth/retention, subscription renewals, and campaign activities. Use sections to fetch only what is needed.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("get_business_overview_details", analyticsMCPBusinessDetails))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_business_journey",
		Description: "Inspect user acquisition-to-payment journey, dropoff insights, or a single user/visitor event timeline (cursor-paginated).",
		Annotations: ro,
	}, auditAnalyticsMCPTool("get_business_journey", analyticsMCPBusinessJourney))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "query_usage_logs",
		Description: "Query usage/error/refund/topup logs, aggregate usage stats (quota/RPM/TPM), or top error breakdown grouped by model, channel, and error message.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("query_usage_logs", analyticsMCPQueryUsageLogs))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "query_media_tasks",
		Description: "Analyze async video/image/audio generation tasks: summary by status/platform/channel, top failure reasons, average duration, optional paginated task rows, exact task_id lookup, and optional real-time video health snapshot.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("query_media_tasks", analyticsMCPQueryMediaTasks))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "query_topups",
		Description: "Analyze top-up orders with separated CNY and USD totals, breakdown by status/payment_method/product_type, daily revenue series, and optional paginated order rows with username, email, and trade_no.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("query_topups", analyticsMCPQueryTopUps))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "query_users_and_channels",
		Description: "Inspect user accounts (with balances, usage, email, inviter, keys count) and channel runtime health/models/usage. Never returns passwords, access tokens, or upstream API keys.",
		Annotations: ro,
	}, auditAnalyticsMCPTool("query_users_and_channels", analyticsMCPQueryUsersAndChannels))
}

// --- Tool 1: get_model_usage_timeseries ---

type analyticsModelTimeseriesInput struct {
	Range       string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate   string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive)"`
	EndDate     string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive)"`
	Timezone    string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	Granularity string `json:"granularity,omitempty" jsonschema:"bucket granularity: hour (max 31d) or day (max 365d). Defaults to hour for <= 7 days, otherwise day"`
	ModelName   string `json:"model_name,omitempty" jsonschema:"optional exact model_name filter"`
	Username    string `json:"username,omitempty" jsonschema:"optional exact username filter"`
	Market      string `json:"market,omitempty" jsonschema:"market filter: enterprise (default, CNY), domestic, global (USD), or all"`
	TopN        int    `json:"top_n,omitempty" jsonschema:"max ranked models to keep before grouping remainder into other (default 20, max 100)"`
}

type analyticsModelTimeseriesOutput struct {
	Range model.BusinessDateRange          `json:"range"`
	Data  model.AnalyticsModelSeriesResult `json:"data"`
}

func analyticsMCPModelUsageTimeseries(ctx context.Context, in analyticsModelTimeseriesInput) (analyticsModelTimeseriesOutput, error) {
	market, err := resolveAnalyticsMarket(in.Market)
	if err != nil {
		return analyticsModelTimeseriesOutput{}, err
	}
	granularity := strings.ToLower(strings.TrimSpace(in.Granularity))
	maxDays := 365
	if granularity == "hour" {
		maxDays = 31
	}
	dr, loc, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, maxDays)
	if err != nil {
		return analyticsModelTimeseriesOutput{}, err
	}
	days := int(math.Round(float64(dr.EndTimestamp-dr.StartTimestamp+1) / 86400))
	if granularity == "" {
		if days <= 7 {
			granularity = "hour"
		} else {
			granularity = "day"
		}
	}
	if granularity != "hour" && granularity != "day" {
		return analyticsModelTimeseriesOutput{}, errors.New("granularity must be 'hour' or 'day'")
	}
	if granularity == "hour" && days > 31 {
		return analyticsModelTimeseriesOutput{}, errors.New("hourly granularity supports at most 31 days; use granularity='day' for longer ranges")
	}
	data, err := model.QueryAnalyticsModelSeries(ctx, model.AnalyticsModelSeriesParams{
		StartTimestamp: dr.StartTimestamp,
		EndTimestamp:   dr.EndTimestamp,
		Timezone:       loc,
		Granularity:    granularity,
		ModelName:      strings.TrimSpace(in.ModelName),
		Username:       strings.TrimSpace(in.Username),
		Market:         market,
		TopN:           in.TopN,
	})
	if err != nil {
		return analyticsModelTimeseriesOutput{}, err
	}
	return analyticsModelTimeseriesOutput{Range: dr, Data: data}, nil
}

// --- Tool 2: get_user_usage_ranking ---

type analyticsUserRankingInput struct {
	Range            string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate        string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 180d)"`
	EndDate          string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 180d)"`
	Timezone         string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	ModelName        string `json:"model_name,omitempty" jsonschema:"optional exact model_name filter"`
	Market           string `json:"market,omitempty" jsonschema:"market filter: enterprise (default, CNY), domestic, global (USD), or all"`
	SortBy           string `json:"sort_by,omitempty" jsonschema:"sort axis: quota (default), requests, or tokens"`
	Limit            int    `json:"limit,omitempty" jsonschema:"max users returned (default 30, max 200)"`
	IncludeDailyTopN int    `json:"include_daily_top_n,omitempty" jsonschema:"include daily consumption series for the top N users (0-10, default 0)"`
}

type analyticsUserRankingOutput struct {
	Range model.BusinessDateRange          `json:"range"`
	Data  model.AnalyticsUserRankingResult `json:"data"`
}

func analyticsMCPUserUsageRanking(ctx context.Context, in analyticsUserRankingInput) (analyticsUserRankingOutput, error) {
	market, err := resolveAnalyticsMarket(in.Market)
	if err != nil {
		return analyticsUserRankingOutput{}, err
	}
	dr, loc, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 180)
	if err != nil {
		return analyticsUserRankingOutput{}, err
	}
	sortBy := strings.ToLower(strings.TrimSpace(in.SortBy))
	if sortBy == "" {
		sortBy = "quota"
	}
	if sortBy != "quota" && sortBy != "requests" && sortBy != "tokens" {
		return analyticsUserRankingOutput{}, errors.New("sort_by must be quota, requests, or tokens")
	}
	data, err := model.QueryAnalyticsUserRanking(ctx, model.AnalyticsUserRankingParams{
		StartTimestamp:   dr.StartTimestamp,
		EndTimestamp:     dr.EndTimestamp,
		Timezone:         loc,
		ModelName:        strings.TrimSpace(in.ModelName),
		Market:           market,
		SortBy:           sortBy,
		Limit:            in.Limit,
		IncludeDailyTopN: in.IncludeDailyTopN,
	})
	if err != nil {
		return analyticsUserRankingOutput{}, err
	}
	return analyticsUserRankingOutput{Range: dr, Data: data}, nil
}

// --- Tool 3: get_business_summary ---

type analyticsBusinessSummaryInput struct {
	Range     string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 90d)"`
	EndDate   string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 90d)"`
	Timezone  string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	Market    string `json:"market,omitempty" jsonschema:"market scope: enterprise (default for BeefTV), consolidated, domestic, or global"`
}

func analyticsMCPBusinessSummary(ctx context.Context, in analyticsBusinessSummaryInput) (model.BusinessSummaryResponse, error) {
	if err := ctx.Err(); err != nil {
		return model.BusinessSummaryResponse{}, err
	}
	dr, loc, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 90)
	if err != nil {
		return model.BusinessSummaryResponse{}, err
	}
	rawMarket := strings.TrimSpace(in.Market)
	if rawMarket == "" {
		rawMarket = model.BusinessMarketEnterprise
	}
	market, valid := model.NormalizeBusinessMarketScope(rawMarket)
	if !valid {
		return model.BusinessSummaryResponse{}, fmt.Errorf("invalid market %q (use enterprise, consolidated, domestic, or global)", in.Market)
	}
	return model.BuildBusinessSummary(dr, loc, market)
}

// --- Tool 4: get_business_overview_details ---

type analyticsBusinessDetailsInput struct {
	Range        string   `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate    string   `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 90d)"`
	EndDate      string   `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 90d)"`
	Timezone     string   `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	Sections     []string `json:"sections,omitempty" jsonschema:"sections to include: funnel, users, renewals, activities. Defaults to [funnel, users]"`
	ActivityType string   `json:"activity_type,omitempty" jsonschema:"optional activity_type filter when sections includes activities"`
	ActivityKey  string   `json:"activity_key,omitempty" jsonschema:"optional activity_key filter when sections includes activities"`
}

type analyticsBusinessDetailsOutput struct {
	Range      model.BusinessDateRange              `json:"range"`
	Funnel     *model.BusinessFunnelResponse        `json:"funnel,omitempty"`
	Users      *model.BusinessUserAnalyticsResponse `json:"users,omitempty"`
	Renewals   *model.BusinessRenewalResponse       `json:"renewals,omitempty"`
	Activities *model.BusinessActivitiesResponse    `json:"activities,omitempty"`
}

func analyticsMCPBusinessDetails(ctx context.Context, in analyticsBusinessDetailsInput) (analyticsBusinessDetailsOutput, error) {
	dr, loc, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 90)
	if err != nil {
		return analyticsBusinessDetailsOutput{}, err
	}
	sections := in.Sections
	if len(sections) == 0 {
		sections = []string{"funnel", "users"}
	}
	out := analyticsBusinessDetailsOutput{Range: dr}
	for _, raw := range sections {
		if err := ctx.Err(); err != nil {
			return analyticsBusinessDetailsOutput{}, err
		}
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "funnel":
			v, err := model.BuildBusinessFunnel(dr)
			if err != nil {
				return analyticsBusinessDetailsOutput{}, err
			}
			out.Funnel = &v
		case "users":
			v, err := model.BuildBusinessUserAnalytics(dr, loc)
			if err != nil {
				return analyticsBusinessDetailsOutput{}, err
			}
			out.Users = &v
		case "renewals":
			v, err := model.BuildBusinessRenewalAnalytics(dr, loc)
			if err != nil {
				return analyticsBusinessDetailsOutput{}, err
			}
			out.Renewals = &v
		case "activities":
			v, err := model.BuildBusinessActivities(dr, loc, model.BusinessActivityFilter{
				ActivityType: strings.TrimSpace(in.ActivityType),
				ActivityKey:  strings.TrimSpace(in.ActivityKey),
			})
			if err != nil {
				return analyticsBusinessDetailsOutput{}, err
			}
			out.Activities = &v
		default:
			return analyticsBusinessDetailsOutput{}, fmt.Errorf("unknown section %q (use funnel, users, renewals, activities)", raw)
		}
	}
	return out, nil
}

// --- Tool 5: get_business_journey ---

type analyticsBusinessJourneyInput struct {
	Mode            string `json:"mode,omitempty" jsonschema:"query mode: summary (default), insights, or timeline"`
	Range           string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate       string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 90d)"`
	EndDate         string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 90d)"`
	Timezone        string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	Market          string `json:"market,omitempty" jsonschema:"market scope: enterprise (default), domestic, global, consolidated"`
	Source          string `json:"source,omitempty" jsonschema:"optional UTM/acquisition source filter"`
	Campaign        string `json:"campaign,omitempty" jsonschema:"optional campaign filter"`
	View            string `json:"view,omitempty" jsonschema:"view mode: visitors (default) or users"`
	Segment         string `json:"segment,omitempty" jsonschema:"segment: all (default), anonymous, registered, paid, registered_no_success, success_unpaid, failed, stalled"`
	Search          string `json:"search,omitempty" jsonschema:"optional keyword search"`
	Funnel          string `json:"funnel,omitempty" jsonschema:"funnel type: activation (default), registration, payment, or checkout"`
	Cohort          string `json:"cohort,omitempty" jsonschema:"cohort type: register (default) or visit"`
	IncludeInternal bool   `json:"include_internal,omitempty" jsonschema:"include internal accounts (default false)"`
	UserID          int    `json:"user_id,omitempty" jsonschema:"for timeline mode: provide either user_id or visitor_id (not both)"`
	VisitorID       string `json:"visitor_id,omitempty" jsonschema:"for timeline mode: provide either visitor_id or user_id (not both)"`
	Cursor          string `json:"cursor,omitempty" jsonschema:"pagination cursor returned by timeline mode (timeline mode uses cursor instead of page)"`
	Page            int    `json:"page,omitempty" jsonschema:"page number >= 1 for summary/insights mode (default 1, max 100000; not used in timeline mode)"`
	Limit           int    `json:"limit,omitempty" jsonschema:"items per page (default 20, max 100)"`
}

type analyticsBusinessJourneyOutput struct {
	Mode     string                         `json:"mode"`
	Range    model.BusinessDateRange        `json:"range"`
	Summary  *model.BusinessJourneyResponse `json:"summary,omitempty"`
	Insights *model.BusinessJourneyInsights `json:"insights,omitempty"`
	Timeline *model.BusinessJourneyTimeline `json:"timeline,omitempty"`
}

func analyticsMCPBusinessJourney(ctx context.Context, in analyticsBusinessJourneyInput) (analyticsBusinessJourneyOutput, error) {
	if err := ctx.Err(); err != nil {
		return analyticsBusinessJourneyOutput{}, err
	}
	dr, loc, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 90)
	if err != nil {
		return analyticsBusinessJourneyOutput{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "summary"
	}
	market := strings.TrimSpace(in.Market)
	if market == "" {
		market = model.BusinessMarketEnterprise
	}
	view := strings.TrimSpace(in.View)
	if view == "" {
		view = "visitors"
	}
	segment := strings.TrimSpace(in.Segment)
	if segment == "" {
		segment = "all"
	}
	switch segment {
	case "all", "anonymous", "registered", "paid", "registered_no_success", "success_unpaid", "failed", "stalled":
	default:
		return analyticsBusinessJourneyOutput{}, fmt.Errorf("invalid segment %q", segment)
	}
	funnel := strings.TrimSpace(in.Funnel)
	if funnel == "" {
		funnel = "activation"
	}
	cohort := strings.TrimSpace(in.Cohort)
	if cohort == "" {
		cohort = "register"
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	page, err := validateAnalyticsPage(in.Page)
	if err != nil {
		return analyticsBusinessJourneyOutput{}, err
	}

	q := model.BusinessJourneyQuery{
		Source:          strings.TrimSpace(in.Source),
		Campaign:        strings.TrimSpace(in.Campaign),
		DateRange:       dr,
		Market:          market,
		View:            view,
		Segment:         segment,
		Search:          strings.TrimSpace(in.Search),
		Funnel:          funnel,
		Cohort:          cohort,
		Limit:           limit,
		Offset:          (page - 1) * limit,
		IncludeInternal: in.IncludeInternal,
	}

	out := analyticsBusinessJourneyOutput{Mode: mode, Range: dr}
	switch mode {
	case "summary":
		v, err := model.BuildBusinessJourney(q)
		if err != nil {
			return analyticsBusinessJourneyOutput{}, err
		}
		out.Summary = &v
	case "insights":
		v, err := model.BuildBusinessJourneyInsights(q, loc, time.Now().Unix())
		if err != nil {
			return analyticsBusinessJourneyOutput{}, err
		}
		out.Insights = &v
	case "timeline":
		if in.Page > 1 {
			return analyticsBusinessJourneyOutput{}, errors.New("timeline mode uses cursor pagination; pass cursor instead of page")
		}
		visitorID := strings.TrimSpace(in.VisitorID)
		if (in.UserID <= 0 && visitorID == "") || (in.UserID > 0 && visitorID != "") {
			return analyticsBusinessJourneyOutput{}, errors.New("timeline mode requires exactly one of user_id or visitor_id")
		}
		v, err := model.BuildBusinessJourneyTimelineQuery(model.BusinessJourneyTimelineQuery{
			DateRange:       dr,
			Market:          market,
			UserID:          in.UserID,
			VisitorID:       visitorID,
			Cursor:          strings.TrimSpace(in.Cursor),
			Limit:           limit,
			IncludeInternal: in.IncludeInternal,
		})
		if err != nil {
			return analyticsBusinessJourneyOutput{}, err
		}
		out.Timeline = &v
	default:
		return analyticsBusinessJourneyOutput{}, fmt.Errorf("unknown mode %q (use summary, insights, or timeline)", mode)
	}
	return out, nil
}

// --- Tool 6: query_usage_logs ---

type analyticsUsageLogsInput struct {
	Mode      string `json:"mode,omitempty" jsonschema:"query mode: stat (default, consume+refund quota/RPM/TPM), list, or error_breakdown"`
	Range     string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 90d)"`
	EndDate   string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 90d)"`
	Timezone  string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	LogType   string `json:"log_type,omitempty" jsonschema:"log type filter for list mode: all (default), topup, consume, manage, system, error, refund"`
	ModelName string `json:"model_name,omitempty" jsonschema:"optional model_name filter"`
	Username  string `json:"username,omitempty" jsonschema:"optional exact username filter"`
	TokenName string `json:"token_name,omitempty" jsonschema:"optional exact token_name filter (stat/list modes)"`
	ChannelID int    `json:"channel_id,omitempty" jsonschema:"optional numeric channel_id filter"`
	Group     string `json:"group,omitempty" jsonschema:"optional group filter"`
	RequestID string `json:"request_id,omitempty" jsonschema:"optional request_id filter (list mode)"`
	Market    string `json:"market,omitempty" jsonschema:"market filter: enterprise (default, CNY), domestic, global (USD), or all"`
	Page      int    `json:"page,omitempty" jsonschema:"page number >= 1 for list mode (default 1, max 100000)"`
	PageSize  int    `json:"page_size,omitempty" jsonschema:"rows per page for list/error_breakdown mode (default 30, max 100)"`
}

type analyticsLogRow struct {
	ID               int     `json:"id"`
	UserID           int     `json:"user_id"`
	Username         string  `json:"username"`
	CreatedAt        int64   `json:"created_at"`
	Type             int     `json:"type"`
	TypeLabel        string  `json:"type_label"`
	ModelName        string  `json:"model_name,omitempty"`
	ChannelID        int     `json:"channel_id,omitempty"`
	ChannelName      string  `json:"channel_name,omitempty"`
	TokenID          int     `json:"token_id,omitempty"`
	TokenName        string  `json:"token_name,omitempty"`
	Group            string  `json:"group,omitempty"`
	Quota            int     `json:"quota"`
	Amount           float64 `json:"amount"`
	PromptTokens     int     `json:"prompt_tokens,omitempty"`
	CompletionTokens int     `json:"completion_tokens,omitempty"`
	UseTime          int     `json:"use_time,omitempty"`
	IsStream         bool    `json:"is_stream,omitempty"`
	IP               string  `json:"ip,omitempty"`
	RequestID        string  `json:"request_id,omitempty"`
	Market           string  `json:"market,omitempty"`
	BillingCurrency  string  `json:"billing_currency,omitempty"`
	Content          string  `json:"content,omitempty"`
	Other            string  `json:"other,omitempty"`
}

type analyticsUsageLogsOutput struct {
	Mode           string                               `json:"mode"`
	Market         string                               `json:"market"`
	Currency       string                               `json:"currency"`
	Range          model.BusinessDateRange              `json:"range"`
	Stat           *model.Stat                          `json:"stat,omitempty"`
	StatAmount     float64                              `json:"stat_amount,omitempty"`
	Total          int64                                `json:"total,omitempty"`
	Page           int                                  `json:"page,omitempty"`
	PageSize       int                                  `json:"page_size,omitempty"`
	Items          []analyticsLogRow                    `json:"items,omitempty"`
	ErrorBreakdown *model.AnalyticsErrorBreakdownResult `json:"error_breakdown,omitempty"`
}

func parseAnalyticsLogType(raw string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all", "0":
		return model.LogTypeUnknown, nil
	case "topup", "1":
		return model.LogTypeTopup, nil
	case "consume", "2":
		return model.LogTypeConsume, nil
	case "manage", "3":
		return model.LogTypeManage, nil
	case "system", "4":
		return model.LogTypeSystem, nil
	case "error", "5":
		return model.LogTypeError, nil
	case "refund", "6":
		return model.LogTypeRefund, nil
	default:
		return 0, fmt.Errorf("invalid log_type %q (use all, topup, consume, manage, system, error, refund)", raw)
	}
}

func analyticsLogTypeLabel(t int) string {
	switch t {
	case model.LogTypeTopup:
		return "topup"
	case model.LogTypeConsume:
		return "consume"
	case model.LogTypeManage:
		return "manage"
	case model.LogTypeSystem:
		return "system"
	case model.LogTypeError:
		return "error"
	case model.LogTypeRefund:
		return "refund"
	default:
		return "unknown"
	}
}

func analyticsCurrencyForMarketCtrl(market string) string {
	switch market {
	case model.WalletMarketEnterprise, model.WalletMarketDomestic:
		return "CNY"
	case model.WalletMarketGlobal:
		return "USD"
	default:
		return "MIXED"
	}
}

func analyticsMCPQueryUsageLogs(ctx context.Context, in analyticsUsageLogsInput) (analyticsUsageLogsOutput, error) {
	market, err := resolveAnalyticsMarket(in.Market)
	if err != nil {
		return analyticsUsageLogsOutput{}, err
	}
	dr, _, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 90)
	if err != nil {
		return analyticsUsageLogsOutput{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "stat"
	}
	logType, err := parseAnalyticsLogType(in.LogType)
	if err != nil {
		return analyticsUsageLogsOutput{}, err
	}
	page, err := validateAnalyticsPage(in.Page)
	if err != nil {
		return analyticsUsageLogsOutput{}, err
	}
	pageSize := in.PageSize
	if pageSize <= 0 {
		pageSize = 30
	}
	if pageSize > 100 {
		pageSize = 100
	}
	queryMarket := market
	if queryMarket == "all" {
		queryMarket = ""
	}

	out := analyticsUsageLogsOutput{
		Mode:     mode,
		Market:   market,
		Currency: analyticsCurrencyForMarketCtrl(market),
		Range:    dr,
	}
	switch mode {
	case "stat":
		if logType != model.LogTypeUnknown && logType != model.LogTypeConsume && logType != model.LogTypeRefund {
			return analyticsUsageLogsOutput{}, errors.New("stat mode aggregates consume and refund logs only; use mode='error_breakdown' or mode='list' for other log types")
		}
		stat, err := model.SumUsedQuota(logType, dr.StartTimestamp, dr.EndTimestamp, strings.TrimSpace(in.ModelName), strings.TrimSpace(in.Username), strings.TrimSpace(in.TokenName), in.ChannelID, strings.TrimSpace(in.Group), queryMarket)
		if err != nil {
			return analyticsUsageLogsOutput{}, err
		}
		out.Stat = &stat
		out.StatAmount = model.AnalyticsQuotaToAmount(int64(stat.Quota))
	case "list":
		offset := (page - 1) * pageSize
		logs, total, err := model.GetAllLogs(logType, dr.StartTimestamp, dr.EndTimestamp, strings.TrimSpace(in.ModelName), strings.TrimSpace(in.Username), strings.TrimSpace(in.TokenName), offset, pageSize, in.ChannelID, strings.TrimSpace(in.Group), strings.TrimSpace(in.RequestID), false, queryMarket)
		if err != nil {
			return analyticsUsageLogsOutput{}, err
		}
		out.Total = total
		out.Page = page
		out.PageSize = pageSize
		out.Items = make([]analyticsLogRow, 0, len(logs))
		for _, l := range logs {
			out.Items = append(out.Items, analyticsLogRow{
				ID:               l.Id,
				UserID:           l.UserId,
				Username:         l.Username,
				CreatedAt:        l.CreatedAt,
				Type:             l.Type,
				TypeLabel:        analyticsLogTypeLabel(l.Type),
				ModelName:        l.ModelName,
				ChannelID:        l.ChannelId,
				ChannelName:      l.ChannelName,
				TokenID:          l.TokenId,
				TokenName:        l.TokenName,
				Group:            l.Group,
				Quota:            l.Quota,
				Amount:           model.AnalyticsQuotaToAmount(int64(l.Quota)),
				PromptTokens:     l.PromptTokens,
				CompletionTokens: l.CompletionTokens,
				UseTime:          l.UseTime,
				IsStream:         l.IsStream,
				IP:               l.Ip,
				RequestID:        l.RequestId,
				Market:           l.Market,
				BillingCurrency:  l.BillingCurrency,
				Content:          model.TruncateAnalyticsRunes(l.Content, 1000),
				Other:            model.TruncateAnalyticsRunes(l.Other, 2000),
			})
		}
	case "error_breakdown":
		if logType != model.LogTypeUnknown && logType != model.LogTypeError {
			return analyticsUsageLogsOutput{}, errors.New("error_breakdown mode only analyzes error logs; omit log_type or set log_type='error'")
		}
		bd, err := model.QueryAnalyticsErrorBreakdown(ctx, model.AnalyticsErrorBreakdownParams{
			StartTimestamp: dr.StartTimestamp,
			EndTimestamp:   dr.EndTimestamp,
			ModelName:      strings.TrimSpace(in.ModelName),
			Username:       strings.TrimSpace(in.Username),
			ChannelID:      in.ChannelID,
			Group:          strings.TrimSpace(in.Group),
			Market:         market,
			Limit:          pageSize,
		})
		if err != nil {
			return analyticsUsageLogsOutput{}, err
		}
		out.ErrorBreakdown = &bd
	default:
		return analyticsUsageLogsOutput{}, fmt.Errorf("unknown mode %q (use stat, list, or error_breakdown)", mode)
	}
	return out, nil
}

// --- Tool 7: query_media_tasks ---

type analyticsMediaTasksInput struct {
	Range         string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate     string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 90d)"`
	EndDate       string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 90d)"`
	Timezone      string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	Platform      string `json:"platform,omitempty" jsonschema:"optional platform filter (e.g. doubao, vod, fal, kling, sora, vidu)"`
	Status        string `json:"status,omitempty" jsonschema:"optional status filter: SUCCESS, FAILURE, IN_PROGRESS, QUEUED, SUBMITTED, NOT_START"`
	ModelName     string `json:"model_name,omitempty" jsonschema:"optional model name substring filter"`
	Username      string `json:"username,omitempty" jsonschema:"optional exact username filter"`
	ChannelID     int    `json:"channel_id,omitempty" jsonschema:"optional numeric channel_id filter"`
	TaskID        string `json:"task_id,omitempty" jsonschema:"optional exact task_id lookup"`
	Action        string `json:"action,omitempty" jsonschema:"optional task action filter"`
	Market        string `json:"market,omitempty" jsonschema:"market filter: enterprise (default, CNY), domestic, global (USD), or all"`
	IncludeItems  bool   `json:"include_items,omitempty" jsonschema:"also return paginated individual task rows (default false; auto-enabled when task_id is set)"`
	IncludeHealth bool   `json:"include_health,omitempty" jsonschema:"also return real-time video polling health snapshot (default false)"`
	Page          int    `json:"page,omitempty" jsonschema:"page number >= 1 when include_items=true (default 1, max 100000)"`
	PageSize      int    `json:"page_size,omitempty" jsonschema:"rows per page when include_items=true (default 30, max 100)"`
}

// analyticsSafeTaskRow strictly avoids PrivateData.Key and signed internal tokens.
type analyticsSafeTaskRow struct {
	ID                int64   `json:"id"`
	TaskID            string  `json:"task_id"`
	Platform          string  `json:"platform"`
	UserID            int     `json:"user_id"`
	Username          string  `json:"username,omitempty"`
	Group             string  `json:"group,omitempty"`
	ChannelID         int     `json:"channel_id"`
	Action            string  `json:"action,omitempty"`
	OriginModelName   string  `json:"origin_model_name,omitempty"`
	UpstreamModelName string  `json:"upstream_model_name,omitempty"`
	Status            string  `json:"status"`
	Progress          string  `json:"progress,omitempty"`
	Quota             int     `json:"quota"`
	Amount            float64 `json:"amount"`
	FailReason        string  `json:"fail_reason,omitempty"`
	FailureErrorCode  string  `json:"failure_error_code,omitempty"`
	DeliveryState     string  `json:"delivery_state,omitempty"`
	SubmitTime        int64   `json:"submit_time,omitempty"`
	StartTime         int64   `json:"start_time,omitempty"`
	FinishTime        int64   `json:"finish_time,omitempty"`
	DurationSec       int64   `json:"duration_sec,omitempty"`
	CreatedAt         int64   `json:"created_at"`
}

type analyticsVideoHealthSnapshot struct {
	Health      model.VideoHealth          `json:"health"`
	Channels    []model.VideoChannelHealth `json:"channels"`
	PollMetrics any                        `json:"poll_metrics_last_hour"`
	Warnings    []string                   `json:"warnings,omitempty"`
}

type analyticsMediaTasksOutput struct {
	Range       *model.BusinessDateRange         `json:"range,omitempty"`
	Summary     model.AnalyticsTaskSummaryResult `json:"summary"`
	TotalItems  int64                            `json:"total_items,omitempty"`
	Page        int                              `json:"page,omitempty"`
	PageSize    int                              `json:"page_size,omitempty"`
	Items       []analyticsSafeTaskRow           `json:"items,omitempty"`
	VideoHealth *analyticsVideoHealthSnapshot    `json:"video_health,omitempty"`
}

func analyticsMCPQueryMediaTasks(ctx context.Context, in analyticsMediaTasksInput) (analyticsMediaTasksOutput, error) {
	market, err := resolveAnalyticsMarket(in.Market)
	if err != nil {
		return analyticsMediaTasksOutput{}, err
	}
	if in.ChannelID < 0 {
		return analyticsMediaTasksOutput{}, errors.New("channel_id must be >= 0")
	}

	taskID := strings.TrimSpace(in.TaskID)
	var rangePtr *model.BusinessDateRange
	var startTS, endTS int64
	if taskID == "" || in.Range != "" || in.StartDate != "" || in.EndDate != "" {
		dr, _, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 90)
		if err != nil {
			return analyticsMediaTasksOutput{}, err
		}
		rangePtr = &dr
		startTS, endTS = dr.StartTimestamp, dr.EndTimestamp
	}

	filter := model.AnalyticsTaskFilterParams{
		StartTimestamp: startTS,
		EndTimestamp:   endTS,
		Platform:       constant.TaskPlatform(strings.TrimSpace(in.Platform)),
		Status:         strings.TrimSpace(in.Status),
		ModelName:      strings.TrimSpace(in.ModelName),
		Username:       strings.TrimSpace(in.Username),
		ChannelID:      in.ChannelID,
		TaskID:         taskID,
		Action:         strings.TrimSpace(in.Action),
		Market:         market,
	}

	summary, err := model.QueryAnalyticsTaskSummary(ctx, filter)
	if err != nil {
		return analyticsMediaTasksOutput{}, err
	}

	out := analyticsMediaTasksOutput{Range: rangePtr, Summary: summary}
	if in.IncludeItems || taskID != "" {
		page, err := validateAnalyticsPage(in.Page)
		if err != nil {
			return analyticsMediaTasksOutput{}, err
		}
		pageSize := in.PageSize
		if pageSize <= 0 {
			pageSize = 30
		}
		if pageSize > 100 {
			pageSize = 100
		}

		items, total, err := model.QueryAnalyticsTaskItems(ctx, filter, page, pageSize)
		if err != nil {
			return analyticsMediaTasksOutput{}, err
		}

		// Hydrate usernames in batch (propagate errors).
		userIDs := make([]int, 0, len(items))
		seen := make(map[int]struct{}, len(items))
		for _, item := range items {
			if item.UserId > 0 {
				if _, ok := seen[item.UserId]; !ok {
					seen[item.UserId] = struct{}{}
					userIDs = append(userIDs, item.UserId)
				}
			}
		}
		usernames := make(map[int]string, len(userIDs))
		if len(userIDs) > 0 && model.DB != nil {
			var urows []struct {
				Id       int
				Username string
			}
			if err := model.DB.WithContext(ctx).Unscoped().Table("users").Select("id, username").Where("id IN ?", userIDs).Find(&urows).Error; err != nil {
				return analyticsMediaTasksOutput{}, err
			}
			for _, u := range urows {
				usernames[u.Id] = u.Username
			}
		}

		out.TotalItems = total
		out.Page = page
		out.PageSize = pageSize
		out.Items = make([]analyticsSafeTaskRow, 0, len(items))
		for _, item := range items {
			var dur int64
			if item.FinishTime > item.SubmitTime && item.SubmitTime > 0 {
				dur = item.FinishTime - item.SubmitTime
			}
			out.Items = append(out.Items, analyticsSafeTaskRow{
				ID:                item.ID,
				TaskID:            item.TaskID,
				Platform:          string(item.Platform),
				UserID:            item.UserId,
				Username:          usernames[item.UserId],
				Group:             item.Group,
				ChannelID:         item.ChannelId,
				Action:            item.Action,
				OriginModelName:   item.Properties.OriginModelName,
				UpstreamModelName: item.Properties.UpstreamModelName,
				Status:            string(item.Status),
				Progress:          item.Progress,
				Quota:             item.Quota,
				Amount:            model.AnalyticsQuotaToAmount(int64(item.Quota)),
				FailReason:        model.TruncateAnalyticsRunes(item.FailReason, 500),
				FailureErrorCode:  item.PrivateData.FailureErrorCode,
				DeliveryState:     item.PrivateData.VideoDeliveryState,
				SubmitTime:        item.SubmitTime,
				StartTime:         item.StartTime,
				FinishTime:        item.FinishTime,
				DurationSec:       dur,
				CreatedAt:         item.CreatedAt,
			})
		}
	}

	if in.IncludeHealth {
		hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		h, err := model.ReadVideoHealth(hctx, time.Now())
		if err != nil {
			return analyticsMediaTasksOutput{}, fmt.Errorf("read video health: %w", err)
		}
		ch, err := model.ReadVideoChannelHealth(hctx)
		if err != nil {
			return analyticsMediaTasksOutput{}, fmt.Errorf("read video channel health: %w", err)
		}
		out.VideoHealth = &analyticsVideoHealthSnapshot{
			Health:      h,
			Channels:    ch,
			PollMetrics: service.VideoPollMetricSnapshot(time.Now()),
			Warnings:    service.VideoHealthWarnings(h),
		}
	}
	return out, nil
}

// --- Tool 8: query_topups ---

type analyticsTopUpsInput struct {
	Range         string `json:"range,omitempty" jsonschema:"preset range: today, yesterday, 3d, 7d (default), 14d, 30d, 90d, this_month, last_month"`
	StartDate     string `json:"start_date,omitempty" jsonschema:"custom start date YYYY-MM-DD (inclusive, max 180d)"`
	EndDate       string `json:"end_date,omitempty" jsonschema:"custom end date YYYY-MM-DD (inclusive, max 180d)"`
	Timezone      string `json:"timezone,omitempty" jsonschema:"IANA timezone, default Asia/Shanghai"`
	Status        string `json:"status,omitempty" jsonschema:"optional status filter: success, pending, failed"`
	PaymentMethod string `json:"payment_method,omitempty" jsonschema:"optional payment_method filter (e.g. alipay, wxpay, anyway, stripe)"`
	ProductType   string `json:"product_type,omitempty" jsonschema:"optional product_type filter (e.g. enterprise_credit)"`
	Username      string `json:"username,omitempty" jsonschema:"optional exact username filter"`
	Keyword       string `json:"keyword,omitempty" jsonschema:"optional search keyword matching trade_no, username, email, display_name, or user_id"`
	Market        string `json:"market,omitempty" jsonschema:"market filter: enterprise (default), domestic, global, or all"`
	IncludeItems  bool   `json:"include_items,omitempty" jsonschema:"also return paginated individual orders (default false unless keyword or username is specified)"`
	Page          int    `json:"page,omitempty" jsonschema:"page number >= 1 (default 1, max 100000)"`
	PageSize      int    `json:"page_size,omitempty" jsonschema:"orders per page (default 30, max 100)"`
}

type analyticsTopUpsOutput struct {
	Range model.BusinessDateRange    `json:"range"`
	Data  model.AnalyticsTopUpResult `json:"data"`
}

func analyticsMCPQueryTopUps(ctx context.Context, in analyticsTopUpsInput) (analyticsTopUpsOutput, error) {
	market, err := resolveAnalyticsMarket(in.Market)
	if err != nil {
		return analyticsTopUpsOutput{}, err
	}
	dr, loc, err := resolveAnalyticsDateRange(in.Range, in.StartDate, in.EndDate, in.Timezone, 180)
	if err != nil {
		return analyticsTopUpsOutput{}, err
	}
	includeItems := in.IncludeItems || strings.TrimSpace(in.Keyword) != "" || strings.TrimSpace(in.Username) != ""
	data, err := model.QueryAnalyticsTopUps(ctx, model.AnalyticsTopUpParams{
		StartTimestamp: dr.StartTimestamp,
		EndTimestamp:   dr.EndTimestamp,
		Timezone:       loc,
		Status:         strings.TrimSpace(in.Status),
		PaymentMethod:  strings.TrimSpace(in.PaymentMethod),
		ProductType:    strings.TrimSpace(in.ProductType),
		Keyword:        strings.TrimSpace(in.Keyword),
		Username:       strings.TrimSpace(in.Username),
		Market:         market,
		Page:           in.Page,
		PageSize:       in.PageSize,
		IncludeItems:   includeItems,
	})
	if err != nil {
		return analyticsTopUpsOutput{}, err
	}
	return analyticsTopUpsOutput{Range: dr, Data: data}, nil
}

// --- Tool 9: query_users_and_channels ---

type analyticsUsersChannelsInput struct {
	Target        string `json:"target,omitempty" jsonschema:"what to query: users (default), channels, or both"`
	Keyword       string `json:"keyword,omitempty" jsonschema:"optional search keyword (user id/username/email/display_name/remark or channel id/name/tag)"`
	Group         string `json:"group,omitempty" jsonschema:"optional exact group filter"`
	Market        string `json:"market,omitempty" jsonschema:"optional user market filter: all (default), enterprise, domestic, global"`
	SortBy        string `json:"sort_by,omitempty" jsonschema:"user sort order: id (default), enterprise_used, enterprise_balance, used_quota, quota"`
	ChannelStatus string `json:"channel_status,omitempty" jsonschema:"optional channel status filter: enabled (1), manual_disabled (2), auto_disabled (3)"`
	ModelName     string `json:"model_name,omitempty" jsonschema:"optional model name substring filter for channels"`
	Page          int    `json:"page,omitempty" jsonschema:"user list page >= 1 (default 1, max 100000)"`
	PageSize      int    `json:"page_size,omitempty" jsonschema:"max users/channels returned (default 30, max 100 for users / 200 for channels)"`
}

type analyticsUsersChannelsOutput struct {
	Users    *model.AnalyticsUserQueryResult    `json:"users,omitempty"`
	Channels *model.AnalyticsChannelQueryResult `json:"channels,omitempty"`
}

func parseChannelStatusFilter(raw string) (*int, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return nil, nil
	}
	var v int
	switch s {
	case "enabled", "1":
		v = common.ChannelStatusEnabled
	case "manual_disabled", "disabled", "2":
		v = common.ChannelStatusManuallyDisabled
	case "auto_disabled", "3":
		v = common.ChannelStatusAutoDisabled
	default:
		n, err := strconv.Atoi(s)
		if err != nil {
			return nil, fmt.Errorf("invalid channel_status %q (use enabled, manual_disabled, auto_disabled)", raw)
		}
		v = n
	}
	return &v, nil
}

func analyticsMCPQueryUsersAndChannels(ctx context.Context, in analyticsUsersChannelsInput) (analyticsUsersChannelsOutput, error) {
	target := strings.ToLower(strings.TrimSpace(in.Target))
	if target == "" {
		target = "users"
	}
	if target != "users" && target != "channels" && target != "both" {
		return analyticsUsersChannelsOutput{}, fmt.Errorf("invalid target %q (use users, channels, or both)", target)
	}
	out := analyticsUsersChannelsOutput{}
	if target == "users" || target == "both" {
		u, err := model.QueryAnalyticsUsers(ctx, model.AnalyticsUserQueryParams{
			Keyword:  strings.TrimSpace(in.Keyword),
			Group:    strings.TrimSpace(in.Group),
			Market:   strings.TrimSpace(in.Market),
			SortBy:   strings.ToLower(strings.TrimSpace(in.SortBy)),
			Page:     in.Page,
			PageSize: in.PageSize,
		})
		if err != nil {
			return analyticsUsersChannelsOutput{}, err
		}
		out.Users = &u
	}
	if target == "channels" || target == "both" {
		statusPtr, err := parseChannelStatusFilter(in.ChannelStatus)
		if err != nil {
			return analyticsUsersChannelsOutput{}, err
		}
		c, err := model.QueryAnalyticsChannels(ctx, model.AnalyticsChannelQueryParams{
			Keyword: strings.TrimSpace(in.Keyword),
			Status:  statusPtr,
			Group:   strings.TrimSpace(in.Group),
			Model:   strings.TrimSpace(in.ModelName),
			Limit:   in.PageSize,
		})
		if err != nil {
			return analyticsUsersChannelsOutput{}, err
		}
		out.Channels = &c
	}
	return out, nil
}
