package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

const analyticsMaxPage = 100000

// AnalyticsQuotaToAmount converts internal quota units to currency units
// (CNY for enterprise/domestic markets, USD for global market).
func AnalyticsQuotaToAmount(quota int64) float64 {
	if common.QuotaPerUnit <= 0 {
		return 0
	}
	return math.Round((float64(quota)/common.QuotaPerUnit)*10000) / 10000
}

// TruncateAnalyticsRunes truncates s to at most maxRunes valid UTF-8 runes.
func TruncateAnalyticsRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx] + "...(truncated)"
		}
		count++
	}
	return s
}

func analyticsCurrencyForMarket(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case WalletMarketEnterprise, WalletMarketDomestic:
		return "CNY"
	case WalletMarketGlobal:
		return "USD"
	default:
		return "MIXED"
	}
}

func quotedDBGroupCol() string {
	if common.UsingPostgreSQL {
		return `"group"`
	}
	return "`group`"
}

func applyAnalyticsMarketColumn(query *gorm.DB, column, market string) *gorm.DB {
	m := strings.ToLower(strings.TrimSpace(market))
	if m == "" || m == "all" || m == BusinessMarketConsolidated {
		return query
	}
	if m == WalletMarketDomestic {
		return query.Where("("+column+" = ? OR "+column+" = '' OR "+column+" IS NULL)", WalletMarketDomestic)
	}
	return query.Where(column+" = ?", m)
}

func analyticsLogDB() *gorm.DB {
	if LOG_DB != nil {
		return LOG_DB
	}
	return DB
}

func clampAnalyticsPage(page int) (int, error) {
	if page <= 0 {
		return 1, nil
	}
	if page > analyticsMaxPage {
		return 0, fmt.Errorf("page %d exceeds maximum %d", page, analyticsMaxPage)
	}
	return page, nil
}

// --- 1. Model usage timeseries (quota_data) ---

type AnalyticsModelSeriesParams struct {
	StartTimestamp int64
	EndTimestamp   int64
	Timezone       *time.Location
	Granularity    string // "hour" or "day"
	ModelName      string
	Username       string
	Market         string
	TopN           int
}

type AnalyticsModelTotals struct {
	Requests int64   `json:"requests"`
	Quota    int64   `json:"quota"`
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Tokens   int64   `json:"tokens"`
}

type AnalyticsModelRankItem struct {
	ModelName string  `json:"model_name"`
	Requests  int64   `json:"requests"`
	Quota     int64   `json:"quota"`
	Amount    float64 `json:"amount"`
	Tokens    int64   `json:"tokens"`
	SharePct  float64 `json:"share_pct"`
}

type AnalyticsModelBucketModel struct {
	ModelName string  `json:"model_name"`
	Requests  int64   `json:"requests"`
	Quota     int64   `json:"quota"`
	Amount    float64 `json:"amount"`
	Tokens    int64   `json:"tokens"`
}

type AnalyticsModelBucket struct {
	BucketTime string                      `json:"bucket_time"`
	Timestamp  int64                       `json:"timestamp"`
	Requests   int64                       `json:"requests"`
	Quota      int64                       `json:"quota"`
	Amount     float64                     `json:"amount"`
	Tokens     int64                       `json:"tokens"`
	Models     []AnalyticsModelBucketModel `json:"models,omitempty"`
}

type AnalyticsModelSeriesResult struct {
	Market      string                   `json:"market"`
	Currency    string                   `json:"currency"`
	Granularity string                   `json:"granularity"`
	Timezone    string                   `json:"timezone"`
	Totals      AnalyticsModelTotals     `json:"totals"`
	ByModel     []AnalyticsModelRankItem `json:"by_model"`
	Timeseries  []AnalyticsModelBucket   `json:"timeseries"`
}

func QueryAnalyticsModelSeries(ctx context.Context, params AnalyticsModelSeriesParams) (AnalyticsModelSeriesResult, error) {
	if DB == nil {
		return AnalyticsModelSeriesResult{}, errors.New("database unavailable")
	}
	loc := params.Timezone
	if loc == nil {
		loc = time.UTC
	}
	granularity := params.Granularity
	if granularity != "hour" && granularity != "day" {
		granularity = "day"
	}
	topN := params.TopN
	if topN <= 0 {
		topN = 20
	}
	if topN > 100 {
		topN = 100
	}
	currency := analyticsCurrencyForMarket(params.Market)

	type rawRow struct {
		ModelName string
		CreatedAt int64
		Count     int64
		Quota     int64
		TokenUsed int64
	}
	query := DB.WithContext(ctx).Table("quota_data").
		Select("model_name, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used").
		Where("created_at >= ? AND created_at <= ?", params.StartTimestamp, params.EndTimestamp)
	if params.ModelName != "" {
		query = query.Where("model_name = ?", params.ModelName)
	}
	if params.Username != "" {
		query = query.Where("username = ?", params.Username)
	}
	query = applyAnalyticsMarketColumn(query, "market", params.Market)

	var rows []rawRow
	if err := query.Group("model_name, created_at").Find(&rows).Error; err != nil {
		return AnalyticsModelSeriesResult{}, err
	}

	totals := AnalyticsModelTotals{Currency: currency}
	modelTotals := make(map[string]*AnalyticsModelRankItem)
	type bucketAgg struct {
		ts     int64
		label  string
		reqs   int64
		quota  int64
		tokens int64
		models map[string]*AnalyticsModelBucketModel
	}
	buckets := make(map[int64]*bucketAgg)

	for _, r := range rows {
		totals.Requests += r.Count
		totals.Quota += r.Quota
		totals.Tokens += r.TokenUsed

		mAgg, ok := modelTotals[r.ModelName]
		if !ok {
			mAgg = &AnalyticsModelRankItem{ModelName: r.ModelName}
			modelTotals[r.ModelName] = mAgg
		}
		mAgg.Requests += r.Count
		mAgg.Quota += r.Quota
		mAgg.Tokens += r.TokenUsed

		t := time.Unix(r.CreatedAt, 0).In(loc)
		var bucketStart time.Time
		var label string
		if granularity == "hour" {
			bucketStart = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
			label = bucketStart.Format("2006-01-02 15:00")
		} else {
			bucketStart = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
			label = bucketStart.Format("2006-01-02")
		}
		bTS := bucketStart.Unix()
		b, ok := buckets[bTS]
		if !ok {
			b = &bucketAgg{
				ts:     bTS,
				label:  label,
				models: make(map[string]*AnalyticsModelBucketModel),
			}
			buckets[bTS] = b
		}
		b.reqs += r.Count
		b.quota += r.Quota
		b.tokens += r.TokenUsed
		bm, ok := b.models[r.ModelName]
		if !ok {
			bm = &AnalyticsModelBucketModel{ModelName: r.ModelName}
			b.models[r.ModelName] = bm
		}
		bm.Requests += r.Count
		bm.Quota += r.Quota
		bm.Tokens += r.TokenUsed
	}
	totals.Amount = AnalyticsQuotaToAmount(totals.Quota)

	byModel := make([]AnalyticsModelRankItem, 0, len(modelTotals))
	for _, item := range modelTotals {
		item.Amount = AnalyticsQuotaToAmount(item.Quota)
		if totals.Quota > 0 {
			item.SharePct = math.Round((float64(item.Quota)*100/float64(totals.Quota))*100) / 100
		}
		byModel = append(byModel, *item)
	}
	sort.Slice(byModel, func(i, j int) bool {
		if byModel[i].Quota != byModel[j].Quota {
			return byModel[i].Quota > byModel[j].Quota
		}
		if byModel[i].Requests != byModel[j].Requests {
			return byModel[i].Requests > byModel[j].Requests
		}
		return byModel[i].ModelName < byModel[j].ModelName
	})
	if len(byModel) > topN {
		byModel = byModel[:topN]
	}

	topModelSet := make(map[string]struct{}, len(byModel))
	for _, item := range byModel {
		topModelSet[item.ModelName] = struct{}{}
	}

	bucketKeys := make([]int64, 0, len(buckets))
	for k := range buckets {
		bucketKeys = append(bucketKeys, k)
	}
	sort.Slice(bucketKeys, func(i, j int) bool { return bucketKeys[i] < bucketKeys[j] })

	series := make([]AnalyticsModelBucket, 0, len(bucketKeys))
	for _, k := range bucketKeys {
		b := buckets[k]
		outModels := make([]AnalyticsModelBucketModel, 0, len(b.models))
		var otherReqs, otherQuota, otherTokens int64
		for _, bm := range b.models {
			if _, keep := topModelSet[bm.ModelName]; keep {
				bm.Amount = AnalyticsQuotaToAmount(bm.Quota)
				outModels = append(outModels, *bm)
			} else {
				otherReqs += bm.Requests
				otherQuota += bm.Quota
				otherTokens += bm.Tokens
			}
		}
		sort.Slice(outModels, func(i, j int) bool {
			if outModels[i].Quota != outModels[j].Quota {
				return outModels[i].Quota > outModels[j].Quota
			}
			return outModels[i].ModelName < outModels[j].ModelName
		})
		if otherReqs > 0 || otherQuota > 0 {
			outModels = append(outModels, AnalyticsModelBucketModel{
				ModelName: "other",
				Requests:  otherReqs,
				Quota:     otherQuota,
				Amount:    AnalyticsQuotaToAmount(otherQuota),
				Tokens:    otherTokens,
			})
		}
		series = append(series, AnalyticsModelBucket{
			BucketTime: b.label,
			Timestamp:  b.ts,
			Requests:   b.reqs,
			Quota:      b.quota,
			Amount:     AnalyticsQuotaToAmount(b.quota),
			Tokens:     b.tokens,
			Models:     outModels,
		})
	}

	return AnalyticsModelSeriesResult{
		Market:      params.Market,
		Currency:    currency,
		Granularity: granularity,
		Timezone:    loc.String(),
		Totals:      totals,
		ByModel:     byModel,
		Timeseries:  series,
	}, nil
}

// --- 2. User usage ranking (SQL-aggregated quota_data + hydrated users/wallets) ---

type AnalyticsUserRankingParams struct {
	StartTimestamp   int64
	EndTimestamp     int64
	Timezone         *time.Location
	ModelName        string
	Market           string
	SortBy           string // "quota", "requests", "tokens"
	Limit            int
	IncludeDailyTopN int
}

type AnalyticsUserDailyPoint struct {
	Date     string  `json:"date"`
	Requests int64   `json:"requests"`
	Quota    int64   `json:"quota"`
	Amount   float64 `json:"amount"`
	Tokens   int64   `json:"tokens"`
}

type AnalyticsUserRankItem struct {
	UserID               int                       `json:"user_id"`
	Username             string                    `json:"username"`
	DisplayName          string                    `json:"display_name,omitempty"`
	Email                string                    `json:"email,omitempty"`
	Group                string                    `json:"group,omitempty"`
	Requests             int64                     `json:"requests"`
	Quota                int64                     `json:"quota"`
	Amount               float64                   `json:"amount"`
	Tokens               int64                     `json:"tokens"`
	SharePct             float64                   `json:"share_pct"`
	TopModel             string                    `json:"top_model,omitempty"`
	EnterpriseBalanceCNY float64                   `json:"enterprise_balance_cny"`
	EnterpriseUsedCNY    float64                   `json:"enterprise_used_cny"`
	DomesticBalanceCNY   float64                   `json:"domestic_balance_cny"`
	DailySeries          []AnalyticsUserDailyPoint `json:"daily_series,omitempty"`
}

type AnalyticsUserRankingResult struct {
	Market     string                  `json:"market"`
	Currency   string                  `json:"currency"`
	Totals     AnalyticsModelTotals    `json:"totals"`
	TotalUsers int64                   `json:"total_users"`
	Users      []AnalyticsUserRankItem `json:"users"`
}

func QueryAnalyticsUserRanking(ctx context.Context, params AnalyticsUserRankingParams) (AnalyticsUserRankingResult, error) {
	if DB == nil {
		return AnalyticsUserRankingResult{}, errors.New("database unavailable")
	}
	loc := params.Timezone
	if loc == nil {
		loc = time.UTC
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}
	dailyTopN := params.IncludeDailyTopN
	if dailyTopN < 0 {
		dailyTopN = 0
	}
	if dailyTopN > 10 {
		dailyTopN = 10
	}
	currency := analyticsCurrencyForMarket(params.Market)

	base := DB.WithContext(ctx).Table("quota_data").
		Where("created_at >= ? AND created_at <= ?", params.StartTimestamp, params.EndTimestamp)
	if params.ModelName != "" {
		base = base.Where("model_name = ?", params.ModelName)
	}
	base = applyAnalyticsMarketColumn(base, "market", params.Market)

	// 1) Aggregate totals & distinct user count directly in SQL.
	var totalRow struct {
		Requests   int64
		Quota      int64
		Tokens     int64
		TotalUsers int64
	}
	if err := base.Session(&gorm.Session{}).
		Select("coalesce(sum(count),0) as requests, coalesce(sum(quota),0) as quota, coalesce(sum(token_used),0) as tokens, count(distinct case when user_id > 0 then cast(user_id as text) else username end) as total_users").
		Scan(&totalRow).Error; err != nil {
		return AnalyticsUserRankingResult{}, err
	}

	totals := AnalyticsModelTotals{
		Requests: totalRow.Requests,
		Quota:    totalRow.Quota,
		Amount:   AnalyticsQuotaToAmount(totalRow.Quota),
		Currency: currency,
		Tokens:   totalRow.Tokens,
	}
	if totalRow.TotalUsers == 0 {
		return AnalyticsUserRankingResult{
			Market:     params.Market,
			Currency:   currency,
			Totals:     totals,
			TotalUsers: 0,
			Users:      []AnalyticsUserRankItem{},
		}, nil
	}

	// 2) Ranked top-N users directly in SQL (bounded by LIMIT <= 200).
	orderClause := "quota DESC, requests DESC, user_id ASC"
	switch params.SortBy {
	case "requests":
		orderClause = "requests DESC, quota DESC, user_id ASC"
	case "tokens":
		orderClause = "tokens DESC, quota DESC, user_id ASC"
	}
	type rankRow struct {
		UserID   int
		Username string
		Requests int64
		Quota    int64
		Tokens   int64
	}
	var ranked []rankRow
	if err := base.Session(&gorm.Session{}).
		Select("user_id, max(username) as username, sum(count) as requests, sum(quota) as quota, sum(token_used) as tokens").
		Group("user_id").
		Order(orderClause).
		Limit(limit).
		Scan(&ranked).Error; err != nil {
		return AnalyticsUserRankingResult{}, err
	}

	userIDs := make([]int, 0, len(ranked))
	for _, r := range ranked {
		if r.UserID > 0 {
			userIDs = append(userIDs, r.UserID)
		}
	}

	// 3) Top model per ranked user (only for <= 200 user_ids).
	topModelByUser := make(map[int]string, len(userIDs))
	if len(userIDs) > 0 {
		type umRow struct {
			UserID    int
			ModelName string
			Quota     int64
		}
		var umRows []umRow
		if err := base.Session(&gorm.Session{}).
			Where("user_id IN ?", userIDs).
			Select("user_id, model_name, sum(quota) as quota").
			Group("user_id, model_name").
			Scan(&umRows).Error; err != nil {
			return AnalyticsUserRankingResult{}, err
		}
		bestQuota := make(map[int]int64, len(userIDs))
		for _, r := range umRows {
			prev, exists := bestQuota[r.UserID]
			if !exists || r.Quota > prev || (r.Quota == prev && r.ModelName < topModelByUser[r.UserID]) {
				bestQuota[r.UserID] = r.Quota
				topModelByUser[r.UserID] = r.ModelName
			}
		}
	}

	// 4) Optional daily trend ONLY for the top <= 10 user_ids.
	dailyByUser := make(map[int]map[string]*AnalyticsUserDailyPoint)
	if dailyTopN > 0 && len(userIDs) > 0 {
		topIDs := userIDs
		if len(topIDs) > dailyTopN {
			topIDs = topIDs[:dailyTopN]
		}
		type dailyRow struct {
			UserID    int
			CreatedAt int64
			Count     int64
			Quota     int64
			TokenUsed int64
		}
		var dRows []dailyRow
		if err := base.Session(&gorm.Session{}).
			Where("user_id IN ?", topIDs).
			Select("user_id, created_at, sum(count) as count, sum(quota) as quota, sum(token_used) as token_used").
			Group("user_id, created_at").
			Scan(&dRows).Error; err != nil {
			return AnalyticsUserRankingResult{}, err
		}
		for _, r := range dRows {
			day := time.Unix(r.CreatedAt, 0).In(loc).Format("2006-01-02")
			dm := dailyByUser[r.UserID]
			if dm == nil {
				dm = make(map[string]*AnalyticsUserDailyPoint)
				dailyByUser[r.UserID] = dm
			}
			dp := dm[day]
			if dp == nil {
				dp = &AnalyticsUserDailyPoint{Date: day}
				dm[day] = dp
			}
			dp.Requests += r.Count
			dp.Quota += r.Quota
			dp.Tokens += r.TokenUsed
		}
	}

	// 5) Hydrate user profiles & wallet balances in one batch (never swallow DB errors).
	viewByID := make(map[int]*AdminUserView, len(userIDs))
	if len(userIDs) > 0 {
		var users []*User
		if err := DB.WithContext(ctx).Omit("password", "access_token").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return AnalyticsUserRankingResult{}, err
		}
		if len(users) > 0 {
			views, err := BuildAdminUserViews(users)
			if err != nil {
				return AnalyticsUserRankingResult{}, err
			}
			for _, v := range views {
				if v != nil {
					viewByID[v.Id] = v
				}
			}
		}
	}

	out := make([]AnalyticsUserRankItem, 0, len(ranked))
	for idx, r := range ranked {
		item := AnalyticsUserRankItem{
			UserID:   r.UserID,
			Username: r.Username,
			Requests: r.Requests,
			Quota:    r.Quota,
			Amount:   AnalyticsQuotaToAmount(r.Quota),
			Tokens:   r.Tokens,
			TopModel: topModelByUser[r.UserID],
		}
		if totals.Quota > 0 {
			item.SharePct = math.Round((float64(item.Quota)*100/float64(totals.Quota))*100) / 100
		}
		if v, ok := viewByID[item.UserID]; ok {
			if item.Username == "" {
				item.Username = v.Username
			}
			item.DisplayName = v.DisplayName
			item.Email = v.Email
			item.Group = v.Group
			item.EnterpriseBalanceCNY = AnalyticsQuotaToAmount(int64(v.EnterpriseWallet.Quota))
			item.EnterpriseUsedCNY = AnalyticsQuotaToAmount(int64(v.EnterpriseWallet.UsedQuota))
			item.DomesticBalanceCNY = AnalyticsQuotaToAmount(int64(v.DomesticWallet.Quota))
		}
		if dailyTopN > 0 && idx < dailyTopN {
			if dm := dailyByUser[item.UserID]; len(dm) > 0 {
				days := make([]string, 0, len(dm))
				for d := range dm {
					days = append(days, d)
				}
				sort.Strings(days)
				series := make([]AnalyticsUserDailyPoint, 0, len(days))
				for _, d := range days {
					dp := dm[d]
					dp.Amount = AnalyticsQuotaToAmount(dp.Quota)
					series = append(series, *dp)
				}
				item.DailySeries = series
			}
		}
		out = append(out, item)
	}

	return AnalyticsUserRankingResult{
		Market:     params.Market,
		Currency:   currency,
		Totals:     totals,
		TotalUsers: totalRow.TotalUsers,
		Users:      out,
	}, nil
}

// --- 3. Error logs breakdown ---

type AnalyticsErrorBreakdownParams struct {
	StartTimestamp int64
	EndTimestamp   int64
	ModelName      string
	Username       string
	ChannelID      int
	Group          string
	Market         string
	Limit          int
}

type AnalyticsErrorGroup struct {
	ModelName     string `json:"model_name"`
	ChannelID     int    `json:"channel_id"`
	ChannelName   string `json:"channel_name,omitempty"`
	ErrorMessage  string `json:"error_message"`
	Count         int64  `json:"count"`
	AffectedUsers int64  `json:"affected_users"`
	FirstSeen     int64  `json:"first_seen"`
	LastSeen      int64  `json:"last_seen"`
}

type AnalyticsErrorBreakdownResult struct {
	TotalErrors int64                 `json:"total_errors"`
	Groups      []AnalyticsErrorGroup `json:"groups"`
}

func QueryAnalyticsErrorBreakdown(ctx context.Context, params AnalyticsErrorBreakdownParams) (AnalyticsErrorBreakdownResult, error) {
	db := analyticsLogDB()
	if db == nil {
		return AnalyticsErrorBreakdownResult{}, errors.New("log database unavailable")
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}

	base := db.WithContext(ctx).Table("logs").Where("type = ?", LogTypeError)
	if params.StartTimestamp > 0 {
		base = base.Where("created_at >= ?", params.StartTimestamp)
	}
	if params.EndTimestamp > 0 {
		base = base.Where("created_at <= ?", params.EndTimestamp)
	}
	if params.ModelName != "" {
		base = base.Where("model_name = ?", params.ModelName)
	}
	if params.Username != "" {
		base = base.Where("username = ?", params.Username)
	}
	if params.ChannelID > 0 {
		base = base.Where("channel_id = ?", params.ChannelID)
	}
	if params.Group != "" {
		base = base.Where(quotedLogGroupCol()+" = ?", params.Group)
	}
	base = applyAnalyticsMarketColumn(base, "market", params.Market)

	var totalErrors int64
	if err := base.Session(&gorm.Session{}).Count(&totalErrors).Error; err != nil {
		return AnalyticsErrorBreakdownResult{}, err
	}
	if totalErrors == 0 {
		return AnalyticsErrorBreakdownResult{TotalErrors: 0, Groups: []AnalyticsErrorGroup{}}, nil
	}

	type groupRow struct {
		ModelName     string
		ChannelID     int
		Content       string
		Cnt           int64
		AffectedUsers int64
		FirstSeen     int64
		LastSeen      int64
	}
	var rows []groupRow
	err := base.Session(&gorm.Session{}).
		Select("model_name, channel_id, content, count(*) as cnt, count(distinct user_id) as affected_users, min(created_at) as first_seen, max(created_at) as last_seen").
		Group("model_name, channel_id, content").
		Order("cnt DESC, last_seen DESC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return AnalyticsErrorBreakdownResult{}, err
	}

	channelNames, err := loadAnalyticsChannelNames(ctx)
	if err != nil {
		return AnalyticsErrorBreakdownResult{}, err
	}
	groups := make([]AnalyticsErrorGroup, 0, len(rows))
	for _, r := range rows {
		groups = append(groups, AnalyticsErrorGroup{
			ModelName:     r.ModelName,
			ChannelID:     r.ChannelID,
			ChannelName:   channelNames[r.ChannelID],
			ErrorMessage:  TruncateAnalyticsRunes(r.Content, 500),
			Count:         r.Cnt,
			AffectedUsers: r.AffectedUsers,
			FirstSeen:     r.FirstSeen,
			LastSeen:      r.LastSeen,
		})
	}
	return AnalyticsErrorBreakdownResult{
		TotalErrors: totalErrors,
		Groups:      groups,
	}, nil
}

func loadAnalyticsChannelNames(ctx context.Context) (map[int]string, error) {
	out := make(map[int]string)
	if DB == nil {
		return out, errors.New("database unavailable")
	}
	var rows []struct {
		Id   int
		Name string
	}
	if err := DB.WithContext(ctx).Table("channels").Select("id, name").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.Id] = r.Name
	}
	return out, nil
}

// --- 4. Media tasks summary & safe context-aware item query ---

type AnalyticsTaskFilterParams struct {
	StartTimestamp int64
	EndTimestamp   int64
	Platform       constant.TaskPlatform
	Status         string
	ModelName      string
	Username       string
	ChannelID      int
	TaskID         string
	Action         string
	Market         string
}

type AnalyticsTaskCountBucket struct {
	Key            string  `json:"key"`
	Label          string  `json:"label,omitempty"`
	Count          int64   `json:"count"`
	SuccessCount   int64   `json:"success_count,omitempty"`
	FailureCount   int64   `json:"failure_count,omitempty"`
	Quota          int64   `json:"quota"`
	Amount         float64 `json:"amount"`
	AvgDurationSec float64 `json:"avg_duration_sec,omitempty"`
}

type AnalyticsTaskFailReason struct {
	FailReason  string `json:"fail_reason"`
	Platform    string `json:"platform,omitempty"`
	ChannelID   int    `json:"channel_id,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
	Count       int64  `json:"count"`
}

type AnalyticsTaskSummaryResult struct {
	Market         string                     `json:"market"`
	Currency       string                     `json:"currency"`
	TotalTasks     int64                      `json:"total_tasks"`
	SuccessTasks   int64                      `json:"success_tasks"`
	FailureTasks   int64                      `json:"failure_tasks"`
	InFlightTasks  int64                      `json:"in_flight_tasks"`
	SuccessRatePct float64                    `json:"success_rate_pct"`
	TotalQuota     int64                      `json:"total_quota"`
	TotalAmount    float64                    `json:"total_amount"`
	AvgDurationSec float64                    `json:"avg_duration_sec"`
	ByStatus       []AnalyticsTaskCountBucket `json:"by_status"`
	ByPlatform     []AnalyticsTaskCountBucket `json:"by_platform"`
	ByChannel      []AnalyticsTaskCountBucket `json:"by_channel"`
	TopFailReasons []AnalyticsTaskFailReason  `json:"top_fail_reasons"`
}

// applyAnalyticsTaskFilters filters tasks strictly on indexed/non-secret columns.
// Unlike applySyncTaskQueryParams, it NEVER runs LIKE over private_data JSON,
// preventing any credential-exfiltration oracle against TaskPrivateData.Key.
func applyAnalyticsTaskFilters(ctx context.Context, query *gorm.DB, params AnalyticsTaskFilterParams) (*gorm.DB, bool, error) {
	if params.TaskID != "" {
		query = query.Where("task_id = ?", params.TaskID)
	}
	if params.ChannelID > 0 {
		query = query.Where("channel_id = ?", params.ChannelID)
	}
	if params.Platform != "" {
		query = query.Where("platform = ?", params.Platform)
	}
	if params.Status != "" {
		query = query.Where("status = ?", params.Status)
	}
	if params.Action != "" {
		query = query.Where("action = ?", params.Action)
	}
	if params.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", params.StartTimestamp)
	}
	if params.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", params.EndTimestamp)
	}
	query = applyAnalyticsMarketColumn(query, "site_market", params.Market)

	if params.ModelName != "" {
		pattern := "%" + escapeLikeLiteral(params.ModelName) + "%"
		query = query.Where("LOWER("+taskJSONTextExpr("properties")+") LIKE LOWER(?) ESCAPE '!'", pattern)
	}
	if params.Username != "" {
		var u User
		if err := DB.WithContext(ctx).Unscoped().Select("id").Where("username = ?", params.Username).First(&u).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return query, true, nil
			}
			return nil, false, err
		}
		query = query.Where("user_id = ?", u.Id)
	}
	return query, false, nil
}

func QueryAnalyticsTaskSummary(ctx context.Context, params AnalyticsTaskFilterParams) (AnalyticsTaskSummaryResult, error) {
	if DB == nil {
		return AnalyticsTaskSummaryResult{}, errors.New("database unavailable")
	}
	currency := analyticsCurrencyForMarket(params.Market)
	res := AnalyticsTaskSummaryResult{
		Market:         params.Market,
		Currency:       currency,
		ByStatus:       []AnalyticsTaskCountBucket{},
		ByPlatform:     []AnalyticsTaskCountBucket{},
		ByChannel:      []AnalyticsTaskCountBucket{},
		TopFailReasons: []AnalyticsTaskFailReason{},
	}

	base, empty, err := applyAnalyticsTaskFilters(ctx, DB.WithContext(ctx).Model(&Task{}), params)
	if err != nil {
		return AnalyticsTaskSummaryResult{}, err
	}
	if empty {
		return res, nil
	}

	type statusAgg struct {
		Status   string
		Cnt      int64
		Quota    int64
		DurSum   float64
		DurCount int64
	}
	var statusRows []statusAgg
	if err := base.Session(&gorm.Session{}).
		Select("status, count(*) as cnt, coalesce(sum(quota),0) as quota, coalesce(sum(case when finish_time > submit_time and submit_time > 0 then finish_time - submit_time else 0 end),0) as dur_sum, sum(case when finish_time > submit_time and submit_time > 0 then 1 else 0 end) as dur_count").
		Group("status").
		Order("cnt DESC").
		Scan(&statusRows).Error; err != nil {
		return AnalyticsTaskSummaryResult{}, err
	}

	var totalDurSum float64
	var totalDurCount int64
	for _, r := range statusRows {
		res.TotalTasks += r.Cnt
		res.TotalQuota += r.Quota
		totalDurSum += r.DurSum
		totalDurCount += r.DurCount
		switch TaskStatus(r.Status) {
		case TaskStatusSuccess:
			res.SuccessTasks += r.Cnt
		case TaskStatusFailure:
			res.FailureTasks += r.Cnt
		case TaskStatusInProgress, TaskStatusQueued, TaskStatusSubmitted, TaskStatusNotStart:
			res.InFlightTasks += r.Cnt
		}
		var avgDur float64
		if r.DurCount > 0 {
			avgDur = math.Round((r.DurSum/float64(r.DurCount))*100) / 100
		}
		res.ByStatus = append(res.ByStatus, AnalyticsTaskCountBucket{
			Key:            r.Status,
			Count:          r.Cnt,
			Quota:          r.Quota,
			Amount:         AnalyticsQuotaToAmount(r.Quota),
			AvgDurationSec: avgDur,
		})
	}
	res.TotalAmount = AnalyticsQuotaToAmount(res.TotalQuota)
	if finished := res.SuccessTasks + res.FailureTasks; finished > 0 {
		res.SuccessRatePct = math.Round((float64(res.SuccessTasks)*100/float64(finished))*100) / 100
	}
	if totalDurCount > 0 {
		res.AvgDurationSec = math.Round((totalDurSum/float64(totalDurCount))*100) / 100
	}
	if res.TotalTasks == 0 {
		return res, nil
	}

	type dimAgg struct {
		Key        string
		Cnt        int64
		SuccessCnt int64
		FailureCnt int64
		Quota      int64
		DurSum     float64
		DurCount   int64
	}
	var platRows []dimAgg
	if err := base.Session(&gorm.Session{}).
		Select("platform as key, count(*) as cnt, sum(case when status = 'SUCCESS' then 1 else 0 end) as success_cnt, sum(case when status = 'FAILURE' then 1 else 0 end) as failure_cnt, coalesce(sum(quota),0) as quota, coalesce(sum(case when finish_time > submit_time and submit_time > 0 then finish_time - submit_time else 0 end),0) as dur_sum, sum(case when finish_time > submit_time and submit_time > 0 then 1 else 0 end) as dur_count").
		Group("platform").
		Order("cnt DESC").
		Limit(30).
		Scan(&platRows).Error; err != nil {
		return AnalyticsTaskSummaryResult{}, err
	}
	for _, r := range platRows {
		var avgDur float64
		if r.DurCount > 0 {
			avgDur = math.Round((r.DurSum/float64(r.DurCount))*100) / 100
		}
		res.ByPlatform = append(res.ByPlatform, AnalyticsTaskCountBucket{
			Key:            r.Key,
			Count:          r.Cnt,
			SuccessCount:   r.SuccessCnt,
			FailureCount:   r.FailureCnt,
			Quota:          r.Quota,
			Amount:         AnalyticsQuotaToAmount(r.Quota),
			AvgDurationSec: avgDur,
		})
	}

	channelNames, err := loadAnalyticsChannelNames(ctx)
	if err != nil {
		return AnalyticsTaskSummaryResult{}, err
	}
	type chAgg struct {
		ChannelID  int
		Cnt        int64
		SuccessCnt int64
		FailureCnt int64
		Quota      int64
	}
	var chRows []chAgg
	if err := base.Session(&gorm.Session{}).
		Select("channel_id, count(*) as cnt, sum(case when status = 'SUCCESS' then 1 else 0 end) as success_cnt, sum(case when status = 'FAILURE' then 1 else 0 end) as failure_cnt, coalesce(sum(quota),0) as quota").
		Group("channel_id").
		Order("cnt DESC").
		Limit(30).
		Scan(&chRows).Error; err != nil {
		return AnalyticsTaskSummaryResult{}, err
	}
	for _, r := range chRows {
		res.ByChannel = append(res.ByChannel, AnalyticsTaskCountBucket{
			Key:          strconv.Itoa(r.ChannelID),
			Label:        channelNames[r.ChannelID],
			Count:        r.Cnt,
			SuccessCount: r.SuccessCnt,
			FailureCount: r.FailureCnt,
			Quota:        r.Quota,
			Amount:       AnalyticsQuotaToAmount(r.Quota),
		})
	}

	type failRow struct {
		FailReason string
		Platform   string
		ChannelID  int
		Cnt        int64
	}
	var failRows []failRow
	if err := base.Session(&gorm.Session{}).
		Where("status = ?", TaskStatusFailure).
		Select("fail_reason, platform, channel_id, count(*) as cnt").
		Group("fail_reason, platform, channel_id").
		Order("cnt DESC").
		Limit(30).
		Scan(&failRows).Error; err != nil {
		return AnalyticsTaskSummaryResult{}, err
	}
	for _, r := range failRows {
		res.TopFailReasons = append(res.TopFailReasons, AnalyticsTaskFailReason{
			FailReason:  TruncateAnalyticsRunes(r.FailReason, 400),
			Platform:    r.Platform,
			ChannelID:   r.ChannelID,
			ChannelName: channelNames[r.ChannelID],
			Count:       r.Cnt,
		})
	}

	return res, nil
}

func QueryAnalyticsTaskItems(ctx context.Context, params AnalyticsTaskFilterParams, page, pageSize int) ([]*Task, int64, error) {
	if DB == nil {
		return nil, 0, errors.New("database unavailable")
	}
	p, err := clampAnalyticsPage(page)
	if err != nil {
		return nil, 0, err
	}
	if pageSize <= 0 {
		pageSize = 30
	}
	if pageSize > 100 {
		pageSize = 100
	}
	base, empty, err := applyAnalyticsTaskFilters(ctx, DB.WithContext(ctx).Model(&Task{}), params)
	if err != nil {
		return nil, 0, err
	}
	if empty {
		return []*Task{}, 0, nil
	}
	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []*Task{}, 0, nil
	}
	var items []*Task
	offset := (p - 1) * pageSize
	if err := base.Session(&gorm.Session{}).Order("id DESC").Offset(offset).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// --- 5. Top-ups filtered query + currency-separated summary ---

type AnalyticsTopUpParams struct {
	StartTimestamp int64
	EndTimestamp   int64
	Timezone       *time.Location
	Status         string
	PaymentMethod  string
	ProductType    string
	Keyword        string
	Username       string
	Market         string
	Page           int
	PageSize       int
	IncludeItems   bool
}

type AnalyticsTopUpBreakdown struct {
	Status        string  `json:"status"`
	PaymentMethod string  `json:"payment_method"`
	ProductType   string  `json:"product_type"`
	Count         int64   `json:"count"`
	MoneyCNY      float64 `json:"money_cny"`
	MoneyUSD      float64 `json:"money_usd"`
	CreditedQuota int64   `json:"credited_quota"`
	BonusQuota    int64   `json:"bonus_quota"`
}

type AnalyticsTopUpDailyPoint struct {
	Date            string  `json:"date"`
	SuccessCount    int64   `json:"success_count"`
	SuccessMoneyCNY float64 `json:"success_money_cny"`
	SuccessMoneyUSD float64 `json:"success_money_usd"`
	TotalCount      int64   `json:"total_count"`
}

type AnalyticsTopUpItem struct {
	ID              int     `json:"id"`
	UserID          int     `json:"user_id"`
	Username        string  `json:"username,omitempty"`
	Email           string  `json:"email,omitempty"`
	TradeNo         string  `json:"trade_no"`
	Money           float64 `json:"money"`
	Amount          int64   `json:"amount"`
	PaymentCurrency string  `json:"payment_currency,omitempty"`
	CreditCurrency  string  `json:"credit_currency,omitempty"`
	CreditAmount    string  `json:"credit_amount,omitempty"`
	PaymentMethod   string  `json:"payment_method"`
	Status          string  `json:"status"`
	ProductType     string  `json:"product_type,omitempty"`
	ProductName     string  `json:"product_name,omitempty"`
	BonusQuota      int64   `json:"bonus_quota,omitempty"`
	BonusCNY        float64 `json:"bonus_cny,omitempty"`
	CreateTime      int64   `json:"create_time"`
	CompleteTime    int64   `json:"complete_time"`
}

type AnalyticsTopUpResult struct {
	Market          string                     `json:"market"`
	TotalOrders     int64                      `json:"total_orders"`
	SuccessOrders   int64                      `json:"success_orders"`
	SuccessMoneyCNY float64                    `json:"success_money_cny"`
	SuccessMoneyUSD float64                    `json:"success_money_usd"`
	SuccessBonusCNY float64                    `json:"success_bonus_cny"`
	Breakdowns      []AnalyticsTopUpBreakdown  `json:"breakdowns"`
	Daily           []AnalyticsTopUpDailyPoint `json:"daily"`
	Page            int                        `json:"page"`
	PageSize        int                        `json:"page_size"`
	Items           []AnalyticsTopUpItem       `json:"items,omitempty"`
}

func isUSDPaymentMethod(method string) bool {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "stripe", "infini", "waffo", "paypal", "anyway", "creem":
		return true
	default:
		return false
	}
}

func QueryAnalyticsTopUps(ctx context.Context, params AnalyticsTopUpParams) (AnalyticsTopUpResult, error) {
	if DB == nil {
		return AnalyticsTopUpResult{}, errors.New("database unavailable")
	}
	loc := params.Timezone
	if loc == nil {
		loc = time.UTC
	}
	page, err := clampAnalyticsPage(params.Page)
	if err != nil {
		return AnalyticsTopUpResult{}, err
	}
	pageSize := params.PageSize
	if pageSize <= 0 {
		pageSize = 30
	}
	if pageSize > 100 {
		pageSize = 100
	}

	base := DB.WithContext(ctx).Model(&TopUp{})
	if params.StartTimestamp > 0 {
		base = base.Where("create_time >= ?", params.StartTimestamp)
	}
	if params.EndTimestamp > 0 {
		base = base.Where("create_time <= ?", params.EndTimestamp)
	}
	if params.Status != "" {
		base = base.Where("status = ?", params.Status)
	}
	if params.PaymentMethod != "" {
		base = base.Where("payment_method = ?", params.PaymentMethod)
	}
	if params.ProductType != "" {
		base = base.Where("product_type = ?", params.ProductType)
	}
	m := strings.ToLower(strings.TrimSpace(params.Market))
	if m != "" && m != "all" && m != BusinessMarketConsolidated {
		base = scopeUserTopUpMarket(base, m)
	}
	if params.Username != "" {
		var u User
		if err := DB.WithContext(ctx).Unscoped().Select("id").Where("username = ?", params.Username).First(&u).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return AnalyticsTopUpResult{
					Market:     params.Market,
					Breakdowns: []AnalyticsTopUpBreakdown{},
					Daily:      []AnalyticsTopUpDailyPoint{},
					Page:       page,
					PageSize:   pageSize,
					Items:      []AnalyticsTopUpItem{},
				}, nil
			}
			return AnalyticsTopUpResult{}, err
		}
		base = base.Where("user_id = ?", u.Id)
	}
	if kw := strings.TrimSpace(params.Keyword); kw != "" {
		pattern := "%" + escapeLikeLiteral(kw) + "%"
		userSubquery := DB.WithContext(ctx).Unscoped().Model(&User{}).Select("id").
			Where("LOWER(username) LIKE LOWER(?) ESCAPE '!' OR LOWER(email) LIKE LOWER(?) ESCAPE '!' OR LOWER(display_name) LIKE LOWER(?) ESCAPE '!'", pattern, pattern, pattern)
		if uid, err := strconv.Atoi(kw); err == nil && uid > 0 {
			base = base.Where("LOWER(trade_no) LIKE LOWER(?) ESCAPE '!' OR user_id = ? OR user_id IN (?)", pattern, uid, userSubquery)
		} else {
			base = base.Where("LOWER(trade_no) LIKE LOWER(?) ESCAPE '!' OR user_id IN (?)", pattern, userSubquery)
		}
	}

	// Use the exact currency & unit classification from SumAllTopUpsBetween.
	type bRaw struct {
		Status         string
		PaymentMethod  string
		ProductType    string
		Count          int64
		MoneyCNY       float64
		MoneyUSD       float64
		YuanAmount     int64
		DirectQuotaAmt int64
		BonusQuota     int64
	}
	var bRawRows []bRaw
	err = base.Session(&gorm.Session{}).
		Select(
			"status, payment_method, product_type, count(*) as count, " +
				"coalesce(sum(case when payment_method IN ('stripe','infini','waffo','paypal','anyway','creem') then money else 0 end),0) as money_usd, " +
				"coalesce(sum(case when payment_method NOT IN ('stripe','infini','waffo','paypal','anyway','creem') OR payment_method IS NULL OR payment_method = '' then money else 0 end),0) as money_cny, " +
				"coalesce(sum(case when product_type = 'global_credit' OR product_key = 'enterprise-card-credit' then 0 else amount end),0) as yuan_amount, " +
				"coalesce(sum(case when product_type = 'global_credit' OR product_key = 'enterprise-card-credit' then amount else 0 end),0) as direct_quota_amt, " +
				"coalesce(sum(bonus_quota),0) as bonus_quota",
		).
		Group("status, payment_method, product_type").
		Order("count DESC").
		Scan(&bRawRows).Error
	if err != nil {
		return AnalyticsTopUpResult{}, err
	}

	res := AnalyticsTopUpResult{
		Market:     params.Market,
		Breakdowns: make([]AnalyticsTopUpBreakdown, 0, len(bRawRows)),
		Daily:      []AnalyticsTopUpDailyPoint{},
		Page:       page,
		PageSize:   pageSize,
	}
	for _, r := range bRawRows {
		item := AnalyticsTopUpBreakdown{
			Status:        r.Status,
			PaymentMethod: r.PaymentMethod,
			ProductType:   r.ProductType,
			Count:         r.Count,
			MoneyCNY:      math.Round(r.MoneyCNY*100) / 100,
			MoneyUSD:      math.Round(r.MoneyUSD*100) / 100,
			CreditedQuota: int64(float64(r.YuanAmount)*common.QuotaPerUnit) + r.DirectQuotaAmt,
			BonusQuota:    r.BonusQuota,
		}
		res.Breakdowns = append(res.Breakdowns, item)
		res.TotalOrders += item.Count
		if item.Status == common.TopUpStatusSuccess {
			res.SuccessOrders += item.Count
			res.SuccessMoneyCNY += r.MoneyCNY
			res.SuccessMoneyUSD += r.MoneyUSD
			res.SuccessBonusCNY += AnalyticsQuotaToAmount(item.BonusQuota)
		}
	}
	res.SuccessMoneyCNY = math.Round(res.SuccessMoneyCNY*100) / 100
	res.SuccessMoneyUSD = math.Round(res.SuccessMoneyUSD*100) / 100
	res.SuccessBonusCNY = math.Round(res.SuccessBonusCNY*10000) / 10000

	// Daily trend in caller timezone (propagate errors).
	var dailySrc []struct {
		CreateTime    int64
		Status        string
		PaymentMethod string
		Money         float64
	}
	if err := base.Session(&gorm.Session{}).Select("create_time, status, payment_method, money").Find(&dailySrc).Error; err != nil {
		return AnalyticsTopUpResult{}, err
	}
	byDay := make(map[string]*AnalyticsTopUpDailyPoint)
	for _, r := range dailySrc {
		day := time.Unix(r.CreateTime, 0).In(loc).Format("2006-01-02")
		dp, ok := byDay[day]
		if !ok {
			dp = &AnalyticsTopUpDailyPoint{Date: day}
			byDay[day] = dp
		}
		dp.TotalCount++
		if r.Status == common.TopUpStatusSuccess {
			dp.SuccessCount++
			if isUSDPaymentMethod(r.PaymentMethod) {
				dp.SuccessMoneyUSD += r.Money
			} else {
				dp.SuccessMoneyCNY += r.Money
			}
		}
	}
	days := make([]string, 0, len(byDay))
	for d := range byDay {
		days = append(days, d)
	}
	sort.Strings(days)
	for _, d := range days {
		dp := byDay[d]
		dp.SuccessMoneyCNY = math.Round(dp.SuccessMoneyCNY*100) / 100
		dp.SuccessMoneyUSD = math.Round(dp.SuccessMoneyUSD*100) / 100
		res.Daily = append(res.Daily, *dp)
	}

	if params.IncludeItems {
		var rows []*TopUp
		offset := (page - 1) * pageSize
		if err := base.Session(&gorm.Session{}).Order("id DESC").Offset(offset).Limit(pageSize).Find(&rows).Error; err != nil {
			return AnalyticsTopUpResult{}, err
		}
		PopulateEnterpriseCardTopUpDetails(rows)
		PopulateTopUpUsers(rows)
		res.Items = make([]AnalyticsTopUpItem, 0, len(rows))
		for _, r := range rows {
			res.Items = append(res.Items, AnalyticsTopUpItem{
				ID:              r.Id,
				UserID:          r.UserId,
				Username:        r.Username,
				Email:           r.Email,
				TradeNo:         r.TradeNo,
				Money:           r.Money,
				Amount:          r.Amount,
				PaymentCurrency: r.PaymentCurrency,
				CreditCurrency:  r.CreditCurrency,
				CreditAmount:    r.CreditAmount,
				PaymentMethod:   r.PaymentMethod,
				Status:          r.Status,
				ProductType:     r.ProductType,
				ProductName:     r.ProductName,
				BonusQuota:      r.BonusQuota,
				BonusCNY:        AnalyticsQuotaToAmount(r.BonusQuota),
				CreateTime:      r.CreateTime,
				CompleteTime:    r.CompleteTime,
			})
		}
	}

	return res, nil
}

// --- 6. Safe Users & Channels lookup (strictly excluding secrets) ---

type AnalyticsUserQueryParams struct {
	Keyword  string
	Group    string
	Market   string
	SortBy   string // "id", "enterprise_used", "enterprise_balance", "used_quota", "quota"
	Page     int
	PageSize int
}

type AnalyticsSafeUser struct {
	ID                   int      `json:"id"`
	Username             string   `json:"username"`
	DisplayName          string   `json:"display_name,omitempty"`
	Email                string   `json:"email,omitempty"`
	Role                 int      `json:"role"`
	Status               int      `json:"status"`
	Group                string   `json:"group"`
	EnterpriseQuota      int      `json:"enterprise_quota"`
	EnterpriseBalanceCNY float64  `json:"enterprise_balance_cny"`
	EnterpriseUsedQuota  int      `json:"enterprise_used_quota"`
	EnterpriseUsedCNY    float64  `json:"enterprise_used_cny"`
	EnterpriseRequests   int      `json:"enterprise_requests"`
	DomesticQuota        int      `json:"domestic_quota"`
	DomesticUsedQuota    int      `json:"domestic_used_quota"`
	DomesticRequests     int      `json:"domestic_requests"`
	GlobalQuota          int      `json:"global_quota"`
	GlobalUsedQuota      int      `json:"global_used_quota"`
	InviterID            int      `json:"inviter_id,omitempty"`
	AffCode              string   `json:"aff_code,omitempty"`
	AffCount             int      `json:"aff_count,omitempty"`
	AffQuota             int      `json:"aff_quota,omitempty"`
	AffHistoryQuota      int      `json:"aff_history_quota,omitempty"`
	RegisterIP           string   `json:"register_ip,omitempty"`
	SignupMarket         string   `json:"signup_market,omitempty"`
	SignupEntryHost      string   `json:"signup_entry_host,omitempty"`
	Markets              []string `json:"markets,omitempty"`
	EnterpriseKeyCount   int64    `json:"enterprise_key_count"`
	Remark               string   `json:"remark,omitempty"`
}

type AnalyticsUserQueryResult struct {
	Total    int64               `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
	Users    []AnalyticsSafeUser `json:"users"`
}

func QueryAnalyticsUsers(ctx context.Context, params AnalyticsUserQueryParams) (AnalyticsUserQueryResult, error) {
	if DB == nil {
		return AnalyticsUserQueryResult{}, errors.New("database unavailable")
	}
	page, err := clampAnalyticsPage(params.Page)
	if err != nil {
		return AnalyticsUserQueryResult{}, err
	}
	pageSize := params.PageSize
	if pageSize <= 0 {
		pageSize = 30
	}
	if pageSize > 100 {
		pageSize = 100
	}

	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	switch sortBy {
	case "", "id", "enterprise_used", "enterprise_balance", "used_quota", "quota":
	default:
		return AnalyticsUserQueryResult{}, fmt.Errorf("invalid sort_by %q (use id, enterprise_used, enterprise_balance, used_quota, or quota)", params.SortBy)
	}

	query := scopeAdminUsersByMarket(DB.WithContext(ctx).Model(&User{}), params.Market)
	if params.Group != "" {
		query = query.Where("users."+quotedDBGroupCol()+" = ?", params.Group)
	}
	if kw := strings.TrimSpace(params.Keyword); kw != "" {
		pattern := "%" + escapeLikeLiteral(kw) + "%"
		if uid, err := strconv.Atoi(kw); err == nil && uid > 0 {
			query = query.Where("users.id = ? OR LOWER(users.username) LIKE LOWER(?) ESCAPE '!' OR LOWER(users.email) LIKE LOWER(?) ESCAPE '!' OR LOWER(users.display_name) LIKE LOWER(?) ESCAPE '!' OR LOWER(users.remark) LIKE LOWER(?) ESCAPE '!'", uid, pattern, pattern, pattern, pattern)
		} else {
			query = query.Where("LOWER(users.username) LIKE LOWER(?) ESCAPE '!' OR LOWER(users.email) LIKE LOWER(?) ESCAPE '!' OR LOWER(users.display_name) LIKE LOWER(?) ESCAPE '!' OR LOWER(users.remark) LIKE LOWER(?) ESCAPE '!'", pattern, pattern, pattern, pattern)
		}
	}

	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return AnalyticsUserQueryResult{}, err
	}

	var users []*User
	offset := (page - 1) * pageSize
	if sortBy == "enterprise_used" || sortBy == "enterprise_balance" {
		col := "coalesce(uw.used_quota, 0)"
		if sortBy == "enterprise_balance" {
			col = "coalesce(uw.quota, 0)"
		}
		err := query.Session(&gorm.Session{}).
			Omit("password", "access_token").
			Joins("LEFT JOIN user_wallets uw ON uw.user_id = users.id AND uw.market = ?", WalletMarketEnterprise).
			Order(col + " DESC, users.id DESC").
			Offset(offset).Limit(pageSize).
			Find(&users).Error
		if err != nil {
			return AnalyticsUserQueryResult{}, err
		}
	} else {
		orderClause := "users.id DESC"
		switch sortBy {
		case "used_quota":
			orderClause = "users.used_quota DESC, users.id DESC"
		case "quota":
			orderClause = "users.quota DESC, users.id DESC"
		}
		if err := query.Session(&gorm.Session{}).Omit("password", "access_token").Order(orderClause).Offset(offset).Limit(pageSize).Find(&users).Error; err != nil {
			return AnalyticsUserQueryResult{}, err
		}
	}

	views, err := BuildAdminUserViews(users)
	if err != nil {
		return AnalyticsUserQueryResult{}, err
	}
	out := make([]AnalyticsSafeUser, 0, len(views))
	for _, v := range views {
		if v == nil {
			continue
		}
		out = append(out, AnalyticsSafeUser{
			ID:                   v.Id,
			Username:             v.Username,
			DisplayName:          v.DisplayName,
			Email:                v.Email,
			Role:                 v.Role,
			Status:               v.Status,
			Group:                v.Group,
			EnterpriseQuota:      v.EnterpriseWallet.Quota,
			EnterpriseBalanceCNY: AnalyticsQuotaToAmount(int64(v.EnterpriseWallet.Quota)),
			EnterpriseUsedQuota:  v.EnterpriseWallet.UsedQuota,
			EnterpriseUsedCNY:    AnalyticsQuotaToAmount(int64(v.EnterpriseWallet.UsedQuota)),
			EnterpriseRequests:   v.EnterpriseWallet.RequestCount,
			DomesticQuota:        v.DomesticWallet.Quota,
			DomesticUsedQuota:    v.DomesticWallet.UsedQuota,
			DomesticRequests:     v.DomesticWallet.RequestCount,
			GlobalQuota:          v.GlobalWallet.Quota,
			GlobalUsedQuota:      v.GlobalWallet.UsedQuota,
			InviterID:            v.InviterId,
			AffCode:              v.AffCode,
			AffCount:             v.AffCount,
			AffQuota:             v.AffQuota,
			AffHistoryQuota:      v.AffHistoryQuota,
			RegisterIP:           v.RegisterIp,
			SignupMarket:         v.SignupMarket,
			SignupEntryHost:      v.SignupEntryHost,
			Markets:              v.Markets,
			EnterpriseKeyCount:   v.EnterpriseKeyCount,
			Remark:               v.Remark,
		})
	}
	return AnalyticsUserQueryResult{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Users:    out,
	}, nil
}

type AnalyticsChannelQueryParams struct {
	Keyword string
	Status  *int
	Group   string
	Model   string
	Limit   int
}

// AnalyticsSafeChannel deliberately omits Key, Keys, HeaderOverride, Setting,
// ParamOverride, Other, and OtherInfo so upstream credentials are never exposed.
type AnalyticsSafeChannel struct {
	ID                     int      `json:"id"`
	Name                   string   `json:"name"`
	Type                   int      `json:"type"`
	Status                 int      `json:"status"`
	Group                  string   `json:"group"`
	Tag                    string   `json:"tag,omitempty"`
	Models                 []string `json:"models"`
	Priority               int64    `json:"priority"`
	Weight                 uint     `json:"weight"`
	ResponseTimeMS         int      `json:"response_time_ms"`
	TestTime               int64    `json:"test_time"`
	CreatedTime            int64    `json:"created_time"`
	Balance                float64  `json:"balance"`
	BalanceUpdatedTime     int64    `json:"balance_updated_time"`
	UsedQuota              int64    `json:"used_quota"`
	UsedQuotaEnterprise    int64    `json:"used_quota_enterprise"`
	UsedQuotaEnterpriseCNY float64  `json:"used_quota_enterprise_cny"`
	UsedQuotaGlobal        int64    `json:"used_quota_global"`
	AutoBan                int      `json:"auto_ban"`
	CooldownUntil          int64    `json:"cooldown_until,omitempty"`
	IsMultiKey             bool     `json:"is_multi_key,omitempty"`
	MultiKeySize           int      `json:"multi_key_size,omitempty"`
	Remark                 string   `json:"remark,omitempty"`
}

type AnalyticsChannelQueryResult struct {
	Total    int64                  `json:"total"`
	Channels []AnalyticsSafeChannel `json:"channels"`
}

func QueryAnalyticsChannels(ctx context.Context, params AnalyticsChannelQueryParams) (AnalyticsChannelQueryResult, error) {
	if DB == nil {
		return AnalyticsChannelQueryResult{}, errors.New("database unavailable")
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	groupCol := quotedDBGroupCol()
	cols := []string{
		"id", "name", "type", "status", groupCol, "tag", "models",
		"priority", "weight", "response_time", "test_time", "created_time",
		"balance", "balance_updated_time", "used_quota", "used_quota_enterprise",
		"used_quota_global", "auto_ban", "cooldown_until", "remark", "channel_info",
	}
	query := DB.WithContext(ctx).Model(&Channel{}).Select(cols)
	if params.Status != nil {
		query = query.Where("status = ?", *params.Status)
	}
	if kw := strings.TrimSpace(params.Keyword); kw != "" {
		pattern := "%" + escapeLikeLiteral(kw) + "%"
		if cid, err := strconv.Atoi(kw); err == nil && cid > 0 {
			query = query.Where("id = ? OR LOWER(name) LIKE LOWER(?) ESCAPE '!' OR LOWER(tag) LIKE LOWER(?) ESCAPE '!'", cid, pattern, pattern)
		} else {
			query = query.Where("LOWER(name) LIKE LOWER(?) ESCAPE '!' OR LOWER(tag) LIKE LOWER(?) ESCAPE '!'", pattern, pattern)
		}
	}
	if g := strings.TrimSpace(params.Group); g != "" {
		pattern := "%," + escapeLikeLiteral(g) + ",%"
		query = query.Where("(',' || LOWER("+groupCol+") || ',') LIKE LOWER(?) ESCAPE '!'", pattern)
	}
	if m := strings.TrimSpace(params.Model); m != "" {
		pattern := "%" + escapeLikeLiteral(m) + "%"
		query = query.Where("LOWER(models) LIKE LOWER(?) ESCAPE '!'", pattern)
	}

	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return AnalyticsChannelQueryResult{}, err
	}
	var rows []*Channel
	if err := query.Session(&gorm.Session{}).Order("status ASC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return AnalyticsChannelQueryResult{}, err
	}

	out := make([]AnalyticsSafeChannel, 0, len(rows))
	for _, ch := range rows {
		var modelList []string
		for _, m := range strings.Split(ch.Models, ",") {
			if s := strings.TrimSpace(m); s != "" {
				modelList = append(modelList, s)
			}
		}
		var priority int64
		if ch.Priority != nil {
			priority = *ch.Priority
		}
		var weight uint
		if ch.Weight != nil {
			weight = *ch.Weight
		}
		var autoBan int
		if ch.AutoBan != nil {
			autoBan = *ch.AutoBan
		}
		var tag, remark string
		if ch.Tag != nil {
			tag = *ch.Tag
		}
		if ch.Remark != nil {
			remark = *ch.Remark
		}
		out = append(out, AnalyticsSafeChannel{
			ID:                     ch.Id,
			Name:                   ch.Name,
			Type:                   ch.Type,
			Status:                 ch.Status,
			Group:                  ch.Group,
			Tag:                    tag,
			Models:                 modelList,
			Priority:               priority,
			Weight:                 weight,
			ResponseTimeMS:         ch.ResponseTime,
			TestTime:               ch.TestTime,
			CreatedTime:            ch.CreatedTime,
			Balance:                ch.Balance,
			BalanceUpdatedTime:     ch.BalanceUpdatedTime,
			UsedQuota:              ch.UsedQuota,
			UsedQuotaEnterprise:    ch.UsedQuotaEnterprise,
			UsedQuotaEnterpriseCNY: AnalyticsQuotaToAmount(ch.UsedQuotaEnterprise),
			UsedQuotaGlobal:        ch.UsedQuotaGlobal,
			AutoBan:                autoBan,
			CooldownUntil:          ch.CooldownUntil,
			IsMultiKey:             ch.ChannelInfo.IsMultiKey,
			MultiKeySize:           ch.ChannelInfo.MultiKeySize,
			Remark:                 remark,
		})
	}
	return AnalyticsChannelQueryResult{
		Total:    total,
		Channels: out,
	}, nil
}
