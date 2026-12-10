package model

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	BusinessActivityTypeNewUserRegisterQuota = "new_user_register_quota"
	BusinessActivityTypeManualExperience     = "manual_experience_quota"
	BusinessActivityTypeSupplyPack           = "supply_pack"
	BusinessActivityTypeNewUserPack          = "new_user_pack"
	BusinessActivityTypeTopupBonus           = "topup_bonus"
	BusinessActivityTypeSubscriptionBonus    = "subscription_bonus"
	BusinessActivityTypePromotionCashback    = "promotion_cashback"

	businessActivityStatusAvailable   = "available"
	businessActivityStatusEstimated   = "estimated"
	businessActivityStatusUnavailable = "unavailable"
)

var newUserExperienceQuotaPattern = regexp.MustCompile(`获得\s*([0-9]+(?:\.[0-9]+)?)\s*(?:美元|块钱)体验额度`)

type BusinessActivityFilter struct {
	ActivityType string
	ActivityKey  string
}

type BusinessActivitiesResponse struct {
	Range       BusinessDateRange            `json:"range"`
	Totals      BusinessActivityTotals       `json:"totals"`
	Series      []BusinessActivityDailyPoint `json:"series"`
	Activities  []BusinessActivitySummary    `json:"activities"`
	Selected    *BusinessActivitySummary     `json:"selected,omitempty"`
	DataQuality BusinessActivityDataQuality  `json:"data_quality"`
}

type BusinessActivityTotals struct {
	ActivityCount          int64   `json:"activity_count"`
	ParticipantUsers       int64   `json:"participant_users"`
	PaidUsers              int64   `json:"paid_users"`
	Orders                 int64   `json:"orders"`
	RevenueCNYEquivalent   float64 `json:"revenue_cny_equivalent"`
	AmountCNY              float64 `json:"amount_cny"`
	AmountUSD              float64 `json:"amount_usd"`
	GrantedQuota           int64   `json:"granted_quota"`
	GrantedUSDEquivalent   float64 `json:"granted_usd_equivalent"`
	GrantCostCNYEquivalent float64 `json:"grant_cost_cny_equivalent"`
	ConsumedQuota          int64   `json:"consumed_quota"`
	ConsumedUSDEquivalent  float64 `json:"consumed_usd_equivalent"`
	ConsumedAvailable      bool    `json:"consumed_available"`
	GrossProfitCNY         float64 `json:"gross_profit_cny"`
}

type BusinessActivityDailyPoint struct {
	Date                   string  `json:"date"`
	ParticipantUsers       int64   `json:"participant_users"`
	PaidUsers              int64   `json:"paid_users"`
	Orders                 int64   `json:"orders"`
	RevenueCNYEquivalent   float64 `json:"revenue_cny_equivalent"`
	GrantedQuota           int64   `json:"granted_quota"`
	GrantedUSDEquivalent   float64 `json:"granted_usd_equivalent"`
	GrantCostCNYEquivalent float64 `json:"grant_cost_cny_equivalent"`
	GrossProfitCNY         float64 `json:"gross_profit_cny"`
}

type BusinessActivitySummary struct {
	Key                    string  `json:"key"`
	Type                   string  `json:"type"`
	ActivityKey            string  `json:"activity_key"`
	Label                  string  `json:"label"`
	Status                 string  `json:"status"`
	DataStatus             string  `json:"data_status"`
	ParticipantUsers       int64   `json:"participant_users"`
	PaidUsers              int64   `json:"paid_users"`
	Orders                 int64   `json:"orders"`
	RevenueCNYEquivalent   float64 `json:"revenue_cny_equivalent"`
	AmountCNY              float64 `json:"amount_cny"`
	AmountUSD              float64 `json:"amount_usd"`
	GrantedQuota           int64   `json:"granted_quota"`
	GrantedUSDEquivalent   float64 `json:"granted_usd_equivalent"`
	GrantCostCNYEquivalent float64 `json:"grant_cost_cny_equivalent"`
	ConsumedQuota          int64   `json:"consumed_quota"`
	ConsumedUSDEquivalent  float64 `json:"consumed_usd_equivalent"`
	ConsumedAvailable      bool    `json:"consumed_available"`
	GrossProfitCNY         float64 `json:"gross_profit_cny"`
	Note                   string  `json:"note"`
}

type BusinessActivityDataQuality struct {
	StructuredAvailable          bool                      `json:"structured_available"`
	NewUserRegisterAvailable     bool                      `json:"new_user_register_available"`
	ManualExperienceAvailable    bool                      `json:"manual_experience_available"`
	ConsumptionAttribution       bool                      `json:"consumption_attribution_available"`
	GrantCostNote                string                    `json:"grant_cost_note"`
	ConsumptionAttributionNote   string                    `json:"consumption_attribution_note"`
	NewUserRegisterNote          string                    `json:"new_user_register_note"`
	ManualExperienceNote         string                    `json:"manual_experience_note"`
	ActivitySourceQualityDetails []BusinessActivityQuality `json:"activity_source_quality_details"`
}

type BusinessActivityQuality struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"`
	Note   string `json:"note"`
}

type businessActivityEvent struct {
	Key           string
	Type          string
	ActivityKey   string
	Label         string
	UserID        int
	OccurredAt    int64
	Paid          bool
	Order         bool
	AmountCNY     float64
	AmountUSD     float64
	GrantedQuota  int64
	ConsumedQuota int64
	Note          string
}

type businessActivityAccumulator struct {
	dateRange     BusinessDateRange
	loc           *time.Location
	rate          float64
	items         map[string]*BusinessActivitySummary
	dayPoints     map[string]*BusinessActivityDailyPoint
	itemUsers     map[string]map[int]struct{}
	itemPaidUsers map[string]map[int]struct{}
	totalUsers    map[int]struct{}
	totalPaid     map[int]struct{}
	dayUsers      map[string]map[int]struct{}
	dayPaid       map[string]map[int]struct{}
	order         []string
}

func BuildBusinessActivities(dateRange BusinessDateRange, loc *time.Location, filter BusinessActivityFilter) (BusinessActivitiesResponse, error) {
	if loc == nil {
		loc = time.Local
	}
	rate := businessUSDExchangeRate()
	events, err := businessActivityEvents(dateRange)
	if err != nil {
		return BusinessActivitiesResponse{}, err
	}

	all := newBusinessActivityAccumulator(dateRange, loc, rate)
	for _, item := range businessActivityCatalog() {
		all.addCatalog(item)
	}
	for _, event := range events {
		all.addEvent(event)
	}

	active := all
	if filter.ActivityType != "" || filter.ActivityKey != "" {
		selected := newBusinessActivityAccumulator(dateRange, loc, rate)
		for _, item := range businessActivityCatalog() {
			if businessActivitySummaryMatches(item, filter) {
				selected.addCatalog(item)
			}
		}
		for _, event := range events {
			if businessActivityEventMatches(event, filter) {
				selected.addEvent(event)
			}
		}
		active = selected
	}

	activities := all.summaries()
	var selected *BusinessActivitySummary
	if filter.ActivityType != "" || filter.ActivityKey != "" {
		for i := range activities {
			if businessActivitySummaryMatches(activities[i], filter) {
				copy := activities[i]
				selected = &copy
				break
			}
		}
	}

	return BusinessActivitiesResponse{
		Range:       dateRange,
		Totals:      active.totals(),
		Series:      active.series(),
		Activities:  activities,
		Selected:    selected,
		DataQuality: businessActivityDataQuality(),
	}, nil
}

func businessActivityCatalog() []BusinessActivitySummary {
	catalog := []BusinessActivitySummary{
		{
			Key:         BusinessActivityTypeNewUserRegisterQuota + ":default",
			Type:        BusinessActivityTypeNewUserRegisterQuota,
			ActivityKey: "default",
			Label:       "新用户注册额度",
			Status:      businessActivityStatusUnavailable,
			DataStatus:  businessActivityStatusUnavailable,
			Note:        "历史新用户注册赠送只写入用户初始额度和系统日志，未写结构化活动流水；后续补活动流水后可精确统计。",
		},
		{
			Key:         BusinessActivityTypeManualExperience + ":default",
			Type:        BusinessActivityTypeManualExperience,
			ActivityKey: "default",
			Label:       "新用户体验额度数据分析",
			Status:      businessActivityStatusEstimated,
			DataStatus:  businessActivityStatusEstimated,
			Note:        "按系统日志中的“新用户体验额度已到账”解析发放人数和额度；这是日志估算，不是订单流水。",
		},
		{
			Key:         BusinessActivityTypeTopupBonus + ":default",
			Type:        BusinessActivityTypeTopupBonus,
			ActivityKey: "default",
			Label:       "大额充值赠送",
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        "按 top_ups.bonus_quota 统计成功充值触发的赠送额度。",
		},
		{
			Key:         BusinessActivityTypeSubscriptionBonus + ":new_purchase",
			Type:        BusinessActivityTypeSubscriptionBonus,
			ActivityKey: "new_purchase",
			Label:       "会员赠送 · 新购会员",
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        "按 subscription_bonus_claims 的 new_purchase 记录统计，能关联订阅订单时计入订阅收入。",
		},
		{
			Key:         BusinessActivityTypePromotionCashback + ":all",
			Type:        BusinessActivityTypePromotionCashback,
			ActivityKey: "all",
			Label:       "消费返利",
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        "按 promotion_claims 已发返利统计；活动带来的后续复购需等活动流水和 cohort 归因补齐。",
		},
	}

	supplyPackSetting := operation_setting.GetSupplyPackSetting().Normalized()
	if supplyPackSetting.Key != "" {
		catalog = append(catalog, BusinessActivitySummary{
			Key:         businessActivityKey(BusinessActivityTypeSupplyPack, supplyPackSetting.Key),
			Type:        BusinessActivityTypeSupplyPack,
			ActivityKey: supplyPackSetting.Key,
			Label:       firstNonEmptyAnalyticsString(supplyPackSetting.Name, "补给包"),
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        "按 top_ups 的 supply_pack product_key 统计成功福利包订单。",
		})
	}
	newUserPackSetting := operation_setting.GetNewUserPackSetting().Normalized()
	if newUserPackSetting.Key != "" {
		catalog = append(catalog, BusinessActivitySummary{
			Key:         businessActivityKey(BusinessActivityTypeNewUserPack, newUserPackSetting.Key),
			Type:        BusinessActivityTypeNewUserPack,
			ActivityKey: newUserPackSetting.Key,
			Label:       firstNonEmptyAnalyticsString(newUserPackSetting.Name, "新人福利包"),
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        "按 top_ups 的新人福利包 product_key 统计成功订单。",
		})
	}
	subscriptionSetting := operation_setting.GetSubscriptionBonusSetting()
	if subscriptionSetting != nil {
		campaignKey := subscriptionSetting.NormalizedCampaignKey()
		catalog = append(catalog, BusinessActivitySummary{
			Key:         businessActivityKey(BusinessActivityTypeSubscriptionBonus, "existing_active:"+campaignKey),
			Type:        BusinessActivityTypeSubscriptionBonus,
			ActivityKey: "existing_active:" + campaignKey,
			Label:       "会员赠送 · 老会员补发",
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        "按 subscription_bonus_claims 的 existing_active 记录统计；这类活动通常只有赠送成本，没有直接订单收入。",
		})
	}
	return catalog
}

func businessActivityEvents(dateRange BusinessDateRange) ([]businessActivityEvent, error) {
	events := make([]businessActivityEvent, 0)
	supplyEvents, err := businessSupplyPackActivityEvents(dateRange)
	if err != nil {
		return nil, err
	}
	events = append(events, supplyEvents...)
	topupBonusEvents, err := businessTopupBonusActivityEvents(dateRange)
	if err != nil {
		return nil, err
	}
	events = append(events, topupBonusEvents...)
	subscriptionEvents, err := businessSubscriptionBonusActivityEvents(dateRange)
	if err != nil {
		return nil, err
	}
	events = append(events, subscriptionEvents...)
	promotionEvents, err := businessPromotionCashbackActivityEvents(dateRange)
	if err != nil {
		return nil, err
	}
	events = append(events, promotionEvents...)
	manualExperienceEvents, err := businessManualExperienceActivityEvents(dateRange)
	if err != nil {
		return nil, err
	}
	events = append(events, manualExperienceEvents...)
	return events, nil
}

func businessSupplyPackActivityEvents(dateRange BusinessDateRange) ([]businessActivityEvent, error) {
	rows := []struct {
		UserID        int
		ProductKey    string
		ProductName   string
		PaymentMethod string
		Amount        int64
		Money         float64
		CompleteTime  int64
	}{}
	query := DB.Model(&TopUp{}).
		Select("user_id, product_key, product_name, payment_method, amount, money, complete_time").
		Where("product_type = ? AND status = ?", TopUpProductTypeSupplyPack, common.TopUpStatusSuccess)
	if dateRange.StartTimestamp > 0 {
		query = query.Where("complete_time >= ?", dateRange.StartTimestamp)
	}
	if dateRange.EndTimestamp > 0 {
		query = query.Where("complete_time <= ?", dateRange.EndTimestamp)
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	newUserPackKey := operation_setting.GetNewUserPackSetting().Normalized().Key
	events := make([]businessActivityEvent, 0, len(rows))
	for _, row := range rows {
		activityType := BusinessActivityTypeSupplyPack
		defaultLabel := "补给包"
		if row.ProductKey != "" && row.ProductKey == newUserPackKey {
			activityType = BusinessActivityTypeNewUserPack
			defaultLabel = "新人福利包"
		}
		activityKey := firstNonEmptyAnalyticsString(row.ProductKey, "legacy")
		cny, usd := splitTopUpAnalyticsAmount(row.PaymentMethod, row.Money)
		events = append(events, businessActivityEvent{
			Key:          businessActivityKey(activityType, activityKey),
			Type:         activityType,
			ActivityKey:  activityKey,
			Label:        firstNonEmptyAnalyticsString(row.ProductName, defaultLabel),
			UserID:       row.UserID,
			OccurredAt:   row.CompleteTime,
			Paid:         true,
			Order:        true,
			AmountCNY:    cny,
			AmountUSD:    usd,
			GrantedQuota: businessAmountUnitsToQuota(row.Amount),
			Note:         "福利包成功订单",
		})
	}
	return events, nil
}

func businessTopupBonusActivityEvents(dateRange BusinessDateRange) ([]businessActivityEvent, error) {
	rows := []struct {
		UserID        int
		PaymentMethod string
		Money         float64
		BonusQuota    int64
		CompleteTime  int64
	}{}
	query := DB.Model(&TopUp{}).
		Select("user_id, payment_method, money, bonus_quota, complete_time").
		Where("status = ? AND bonus_quota > 0", common.TopUpStatusSuccess)
	if dateRange.StartTimestamp > 0 {
		query = query.Where("complete_time >= ?", dateRange.StartTimestamp)
	}
	if dateRange.EndTimestamp > 0 {
		query = query.Where("complete_time <= ?", dateRange.EndTimestamp)
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	events := make([]businessActivityEvent, 0, len(rows))
	for _, row := range rows {
		cny, usd := splitTopUpAnalyticsAmount(row.PaymentMethod, row.Money)
		events = append(events, businessActivityEvent{
			Key:          BusinessActivityTypeTopupBonus + ":default",
			Type:         BusinessActivityTypeTopupBonus,
			ActivityKey:  "default",
			Label:        "大额充值赠送",
			UserID:       row.UserID,
			OccurredAt:   row.CompleteTime,
			Paid:         true,
			Order:        true,
			AmountCNY:    cny,
			AmountUSD:    usd,
			GrantedQuota: row.BonusQuota,
			Note:         "成功充值触发赠送",
		})
	}
	return events, nil
}

func businessSubscriptionBonusActivityEvents(dateRange BusinessDateRange) ([]businessActivityEvent, error) {
	claims := []SubscriptionBonusClaim{}
	query := DB.Model(&SubscriptionBonusClaim{}).
		Where("status = ?", subscriptionBonusClaimStatusGranted)
	if dateRange.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", dateRange.StartTimestamp)
	}
	if dateRange.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", dateRange.EndTimestamp)
	}
	if err := query.Find(&claims).Error; err != nil {
		return nil, err
	}
	orderByTradeNo, err := subscriptionOrdersForBonusClaims(claims)
	if err != nil {
		return nil, err
	}
	events := make([]businessActivityEvent, 0, len(claims))
	for _, claim := range claims {
		activityKey := "existing_active:" + firstNonEmptyAnalyticsString(claim.CampaignKey, "default")
		label := "会员赠送 · 老会员补发"
		note := "会员赠送权益发放"
		var amountCNY float64
		var amountUSD float64
		paid := false
		order := false
		if claim.ClaimType == SubscriptionBonusClaimTypeNewPurchase {
			activityKey = "new_purchase"
			label = "会员赠送 · 新购会员"
			note = "新购会员触发赠送"
			if subscriptionOrder, ok := orderByTradeNo[subscriptionTradeNoFromSourceKey(claim.SourceKey)]; ok {
				amountCNY, amountUSD = splitSubscriptionAnalyticsAmount(subscriptionOrder.PaymentMethod, subscriptionOrder.Money)
				paid = true
				order = true
			}
		}
		events = append(events, businessActivityEvent{
			Key:          businessActivityKey(BusinessActivityTypeSubscriptionBonus, activityKey),
			Type:         BusinessActivityTypeSubscriptionBonus,
			ActivityKey:  activityKey,
			Label:        label,
			UserID:       claim.UserId,
			OccurredAt:   claim.CreatedAt,
			Paid:         paid,
			Order:        order,
			AmountCNY:    amountCNY,
			AmountUSD:    amountUSD,
			GrantedQuota: claim.GrantedQuota,
			Note:         note,
		})
	}
	return events, nil
}

func businessPromotionCashbackActivityEvents(dateRange BusinessDateRange) ([]businessActivityEvent, error) {
	claims := []PromotionClaim{}
	query := DB.Model(&PromotionClaim{}).Where("granted_quota > 0")
	if dateRange.StartTimestamp > 0 && dateRange.EndTimestamp > 0 {
		query = query.Where(
			"(last_settled_at >= ? AND last_settled_at <= ?) OR (last_settled_at = 0 AND updated_at >= ? AND updated_at <= ?)",
			dateRange.StartTimestamp, dateRange.EndTimestamp, dateRange.StartTimestamp, dateRange.EndTimestamp,
		)
	}
	if err := query.Find(&claims).Error; err != nil {
		return nil, err
	}
	events := make([]businessActivityEvent, 0, len(claims))
	for _, claim := range claims {
		events = append(events, businessActivityEvent{
			Key:          BusinessActivityTypePromotionCashback + ":all",
			Type:         BusinessActivityTypePromotionCashback,
			ActivityKey:  "all",
			Label:        "消费返利",
			UserID:       claim.UserId,
			OccurredAt:   firstNonZeroInt64(claim.LastSettledAt, claim.UpdatedAt, claim.PeriodEnd),
			GrantedQuota: claim.GrantedQuota,
			Note:         "消费返利已发额度",
		})
	}
	return events, nil
}

func businessManualExperienceActivityEvents(dateRange BusinessDateRange) ([]businessActivityEvent, error) {
	rows := []Log{}
	query := LOG_DB.Model(&Log{}).
		Where("type = ? AND content LIKE ?", LogTypeSystem, "%新用户体验额度已到账%")
	if dateRange.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", dateRange.StartTimestamp)
	}
	if dateRange.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", dateRange.EndTimestamp)
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UserId != rows[j].UserId {
			return rows[i].UserId < rows[j].UserId
		}
		return rows[i].CreatedAt < rows[j].CreatedAt
	})
	events := make([]businessActivityEvent, 0, len(rows))
	for index, row := range rows {
		quota := parseNewUserExperienceQuota(row.Content)
		if quota <= 0 {
			continue
		}
		windowEnd := dateRange.EndTimestamp
		if windowEnd <= 0 {
			windowEnd = common.GetTimestamp()
		}
		if nextGrantAt := nextManualExperienceGrantAt(rows, index); nextGrantAt > 0 && nextGrantAt <= windowEnd {
			windowEnd = nextGrantAt - 1
		}
		consumedQuota, err := sumBusinessConsumedQuotaForUser(row.UserId, row.CreatedAt, windowEnd)
		if err != nil {
			return nil, err
		}
		events = append(events, businessActivityEvent{
			Key:           BusinessActivityTypeManualExperience + ":default",
			Type:          BusinessActivityTypeManualExperience,
			ActivityKey:   "default",
			Label:         "新用户体验额度数据分析",
			UserID:        row.UserId,
			OccurredAt:    row.CreatedAt,
			GrantedQuota:  quota,
			ConsumedQuota: consumedQuota,
			Note:          "来自系统日志解析的手工发放体验额度；领取后消耗为 cohort 观察，不代表精确消耗该笔赠送额度。",
		})
	}
	return events, nil
}

func parseNewUserExperienceQuota(content string) int64 {
	match := newUserExperienceQuotaPattern.FindStringSubmatch(content)
	if len(match) < 2 || common.QuotaPerUnit <= 0 {
		return 0
	}
	amountUSD, err := strconv.ParseFloat(match[1], 64)
	if err != nil || amountUSD <= 0 {
		return 0
	}
	return int64(math.Round(amountUSD * common.QuotaPerUnit))
}

func nextManualExperienceGrantAt(rows []Log, index int) int64 {
	if index < 0 || index >= len(rows) {
		return 0
	}
	userID := rows[index].UserId
	for i := index + 1; i < len(rows); i++ {
		if rows[i].UserId != userID {
			return 0
		}
		if rows[i].CreatedAt > rows[index].CreatedAt {
			return rows[i].CreatedAt
		}
	}
	return 0
}

func sumBusinessConsumedQuotaForUser(userID int, startTimestamp int64, endTimestamp int64) (int64, error) {
	if userID <= 0 || startTimestamp <= 0 || endTimestamp <= 0 || endTimestamp < startTimestamp {
		return 0, nil
	}
	var total int64
	err := LOG_DB.Model(&Log{}).
		Where("user_id = ? AND type IN ? AND created_at >= ? AND created_at <= ?", userID, []int{LogTypeConsume, LogTypeRefund}, startTimestamp, endTimestamp).
		Select(businessNetQuotaExpr()).
		Scan(&total).Error
	return total, err
}

func subscriptionOrdersForBonusClaims(claims []SubscriptionBonusClaim) (map[string]SubscriptionOrder, error) {
	tradeNos := make([]string, 0)
	seen := map[string]struct{}{}
	for _, claim := range claims {
		if claim.ClaimType != SubscriptionBonusClaimTypeNewPurchase {
			continue
		}
		tradeNo := subscriptionTradeNoFromSourceKey(claim.SourceKey)
		if tradeNo == "" {
			continue
		}
		if _, ok := seen[tradeNo]; ok {
			continue
		}
		seen[tradeNo] = struct{}{}
		tradeNos = append(tradeNos, tradeNo)
	}
	result := map[string]SubscriptionOrder{}
	if len(tradeNos) == 0 {
		return result, nil
	}
	var orders []SubscriptionOrder
	if err := DB.Where("trade_no IN ?", tradeNos).Find(&orders).Error; err != nil {
		return nil, err
	}
	for _, order := range orders {
		result[order.TradeNo] = order
	}
	return result, nil
}

func subscriptionTradeNoFromSourceKey(sourceKey string) string {
	return strings.TrimPrefix(strings.TrimSpace(sourceKey), "subscription_order:")
}

func newBusinessActivityAccumulator(dateRange BusinessDateRange, loc *time.Location, rate float64) *businessActivityAccumulator {
	acc := &businessActivityAccumulator{
		dateRange:     dateRange,
		loc:           loc,
		rate:          rate,
		items:         map[string]*BusinessActivitySummary{},
		dayPoints:     map[string]*BusinessActivityDailyPoint{},
		itemUsers:     map[string]map[int]struct{}{},
		itemPaidUsers: map[string]map[int]struct{}{},
		totalUsers:    map[int]struct{}{},
		totalPaid:     map[int]struct{}{},
		dayUsers:      map[string]map[int]struct{}{},
		dayPaid:       map[string]map[int]struct{}{},
		order:         []string{},
	}
	startDay, err := time.ParseInLocation("2006-01-02", dateRange.StartDate, loc)
	if err != nil {
		return acc
	}
	endDay, err := time.ParseInLocation("2006-01-02", dateRange.EndDate, loc)
	if err != nil {
		return acc
	}
	for day := startDay; !day.After(endDay); day = day.AddDate(0, 0, 1) {
		date := day.Format("2006-01-02")
		acc.dayPoints[date] = &BusinessActivityDailyPoint{Date: date}
		acc.dayUsers[date] = map[int]struct{}{}
		acc.dayPaid[date] = map[int]struct{}{}
	}
	return acc
}

func (acc *businessActivityAccumulator) addCatalog(item BusinessActivitySummary) {
	if strings.TrimSpace(item.Key) == "" {
		return
	}
	if _, ok := acc.items[item.Key]; ok {
		return
	}
	copy := item
	copy.GrantedUSDEquivalent = quotaToUSD(copy.GrantedQuota)
	copy.GrantCostCNYEquivalent = businessGrantedQuotaCostCNY(copy.GrantedQuota)
	copy.GrossProfitCNY = copy.RevenueCNYEquivalent - copy.GrantCostCNYEquivalent
	acc.items[item.Key] = &copy
	acc.order = append(acc.order, item.Key)
}

func (acc *businessActivityAccumulator) addEvent(event businessActivityEvent) {
	if strings.TrimSpace(event.Key) == "" {
		return
	}
	if acc.items[event.Key] == nil {
		acc.addCatalog(BusinessActivitySummary{
			Key:         event.Key,
			Type:        event.Type,
			ActivityKey: event.ActivityKey,
			Label:       event.Label,
			Status:      businessActivityStatusAvailable,
			DataStatus:  businessActivityStatusAvailable,
			Note:        event.Note,
		})
	}
	item := acc.items[event.Key]
	if item.Status != businessActivityStatusEstimated {
		item.Status = businessActivityStatusAvailable
	}
	if item.DataStatus != businessActivityStatusEstimated {
		item.DataStatus = businessActivityStatusAvailable
	}
	item.Type = firstNonEmptyAnalyticsString(item.Type, event.Type)
	item.ActivityKey = firstNonEmptyAnalyticsString(item.ActivityKey, event.ActivityKey)
	item.Label = firstNonEmptyAnalyticsString(item.Label, event.Label)
	item.Note = firstNonEmptyAnalyticsString(item.Note, event.Note)
	if event.UserID > 0 {
		acc.userSet(acc.itemUsers, event.Key)[event.UserID] = struct{}{}
		acc.totalUsers[event.UserID] = struct{}{}
	}
	if event.Paid && event.UserID > 0 {
		acc.userSet(acc.itemPaidUsers, event.Key)[event.UserID] = struct{}{}
		acc.totalPaid[event.UserID] = struct{}{}
	}
	if event.Order {
		item.Orders++
	}
	item.AmountCNY += event.AmountCNY
	item.AmountUSD += event.AmountUSD
	item.RevenueCNYEquivalent += event.AmountCNY + event.AmountUSD*acc.rate
	item.GrantedQuota += event.GrantedQuota
	item.GrantedUSDEquivalent = quotaToUSD(item.GrantedQuota)
	item.GrantCostCNYEquivalent = businessGrantedQuotaCostCNY(item.GrantedQuota)
	if event.ConsumedQuota > 0 {
		item.ConsumedQuota += event.ConsumedQuota
		item.ConsumedAvailable = true
	}
	item.GrossProfitCNY = item.RevenueCNYEquivalent - item.GrantCostCNYEquivalent

	date := time.Unix(event.OccurredAt, 0).In(acc.loc).Format("2006-01-02")
	point := acc.dayPoints[date]
	if point == nil {
		return
	}
	if event.UserID > 0 {
		acc.dayUsers[date][event.UserID] = struct{}{}
	}
	if event.Paid && event.UserID > 0 {
		acc.dayPaid[date][event.UserID] = struct{}{}
	}
	if event.Order {
		point.Orders++
	}
	point.RevenueCNYEquivalent += event.AmountCNY + event.AmountUSD*acc.rate
	point.GrantedQuota += event.GrantedQuota
	point.GrantedUSDEquivalent = quotaToUSD(point.GrantedQuota)
	point.GrantCostCNYEquivalent = businessGrantedQuotaCostCNY(point.GrantedQuota)
	point.GrossProfitCNY = point.RevenueCNYEquivalent - point.GrantCostCNYEquivalent
}

func (acc *businessActivityAccumulator) userSet(sets map[string]map[int]struct{}, key string) map[int]struct{} {
	if sets[key] == nil {
		sets[key] = map[int]struct{}{}
	}
	return sets[key]
}

func (acc *businessActivityAccumulator) summaries() []BusinessActivitySummary {
	items := make([]BusinessActivitySummary, 0, len(acc.items))
	for _, key := range acc.order {
		item := acc.finalizedItem(key)
		if item.Key != "" {
			items = append(items, item)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Status != items[j].Status {
			return businessActivityStatusRank(items[i].Status) < businessActivityStatusRank(items[j].Status)
		}
		left := items[i].RevenueCNYEquivalent + items[i].GrantCostCNYEquivalent
		right := items[j].RevenueCNYEquivalent + items[j].GrantCostCNYEquivalent
		if left != right {
			return left > right
		}
		return items[i].Label < items[j].Label
	})
	return items
}

func (acc *businessActivityAccumulator) finalizedItem(key string) BusinessActivitySummary {
	item := acc.items[key]
	if item == nil {
		return BusinessActivitySummary{}
	}
	copy := *item
	copy.ParticipantUsers = int64(len(acc.itemUsers[key]))
	copy.PaidUsers = int64(len(acc.itemPaidUsers[key]))
	copy.GrantedUSDEquivalent = quotaToUSD(copy.GrantedQuota)
	copy.GrantCostCNYEquivalent = businessGrantedQuotaCostCNY(copy.GrantedQuota)
	copy.ConsumedUSDEquivalent = quotaToUSD(copy.ConsumedQuota)
	copy.GrossProfitCNY = copy.RevenueCNYEquivalent - copy.GrantCostCNYEquivalent
	return copy
}

func (acc *businessActivityAccumulator) series() []BusinessActivityDailyPoint {
	points := make([]BusinessActivityDailyPoint, 0, len(acc.dayPoints))
	for date, point := range acc.dayPoints {
		copy := *point
		copy.ParticipantUsers = int64(len(acc.dayUsers[date]))
		copy.PaidUsers = int64(len(acc.dayPaid[date]))
		copy.GrantedUSDEquivalent = quotaToUSD(copy.GrantedQuota)
		copy.GrantCostCNYEquivalent = businessGrantedQuotaCostCNY(copy.GrantedQuota)
		copy.GrossProfitCNY = copy.RevenueCNYEquivalent - copy.GrantCostCNYEquivalent
		points = append(points, copy)
	}
	sort.Slice(points, func(i, j int) bool {
		return points[i].Date < points[j].Date
	})
	return points
}

func (acc *businessActivityAccumulator) totals() BusinessActivityTotals {
	var totals BusinessActivityTotals
	for _, item := range acc.summaries() {
		if item.Status == businessActivityStatusUnavailable {
			continue
		}
		if item.Orders == 0 && item.GrantedQuota == 0 && item.RevenueCNYEquivalent == 0 {
			continue
		}
		totals.ActivityCount++
		totals.Orders += item.Orders
		totals.AmountCNY += item.AmountCNY
		totals.AmountUSD += item.AmountUSD
		totals.RevenueCNYEquivalent += item.RevenueCNYEquivalent
		totals.GrantedQuota += item.GrantedQuota
	}
	totals.ParticipantUsers = int64(len(acc.totalUsers))
	totals.PaidUsers = int64(len(acc.totalPaid))
	totals.GrantedUSDEquivalent = quotaToUSD(totals.GrantedQuota)
	totals.GrantCostCNYEquivalent = businessGrantedQuotaCostCNY(totals.GrantedQuota)
	for _, item := range acc.summaries() {
		if item.Status == businessActivityStatusUnavailable {
			continue
		}
		if item.ConsumedAvailable {
			totals.ConsumedAvailable = true
		}
		totals.ConsumedQuota += item.ConsumedQuota
	}
	totals.ConsumedUSDEquivalent = quotaToUSD(totals.ConsumedQuota)
	totals.GrossProfitCNY = totals.RevenueCNYEquivalent - totals.GrantCostCNYEquivalent
	return totals
}

func businessGrantedQuotaCostCNY(quota int64) float64 {
	return quotaToUSD(quota)
}

func businessActivityDataQuality() BusinessActivityDataQuality {
	grantCostNote := "赠送额度成本 = 已发放美元额度 × 1 元/美元额度；这里按平台充值口径 1 人民币 = 1 美元额度记账，不使用 USD 汇率，也不代表用户已经实际消耗的模型/API 成本。"
	if common.IsDedicatedBeefTVServer() {
		grantCostNote = "赠送额度成本按已发放的人民币额度（CNY）记账，不代表用户已经实际消耗的模型/API 上游成本。"
	}
	return BusinessActivityDataQuality{
		StructuredAvailable:        true,
		NewUserRegisterAvailable:   false,
		ManualExperienceAvailable:  true,
		ConsumptionAttribution:     false,
		GrantCostNote:              grantCostNote,
		ConsumptionAttributionNote: "当前日志能区分钱包/订阅消耗，但不能精确追踪某一笔活动赠送额度是否已被消耗；后续需活动流水和消耗归因。",
		NewUserRegisterNote:        "新用户注册默认额度历史上没有结构化活动流水，不从用户表或日志倒推精确值。",
		ManualExperienceNote:       "新用户体验额度按系统日志解析发放人数和额度；当前缺少来源、备注和幂等流水，因此标记为日志估算。",
		ActivitySourceQualityDetails: []BusinessActivityQuality{
			{Key: BusinessActivityTypeSupplyPack, Label: "福利包/新人福利包", Status: businessActivityStatusAvailable, Note: "来自 top_ups 的 product_type/product_key 成功订单。"},
			{Key: BusinessActivityTypeTopupBonus, Label: "大额充值赠送", Status: businessActivityStatusAvailable, Note: "来自 top_ups.bonus_quota。"},
			{Key: BusinessActivityTypeSubscriptionBonus, Label: "会员赠送", Status: businessActivityStatusAvailable, Note: "来自 subscription_bonus_claims；新购会员尽量关联订阅订单收入。"},
			{Key: BusinessActivityTypePromotionCashback, Label: "消费返利", Status: businessActivityStatusAvailable, Note: "来自 promotion_claims 已发额度。"},
			{Key: BusinessActivityTypeNewUserRegisterQuota, Label: "新用户注册额度", Status: businessActivityStatusUnavailable, Note: "缺历史结构化活动流水。"},
			{Key: BusinessActivityTypeManualExperience, Label: "新用户体验额度数据分析", Status: businessActivityStatusEstimated, Note: "来自系统日志解析；缺活动来源和正式发放流水。"},
		},
	}
}

func businessActivityStatusRank(status string) int {
	switch status {
	case businessActivityStatusAvailable:
		return 0
	case businessActivityStatusEstimated:
		return 1
	default:
		return 2
	}
}

func businessActivitySummaryMatches(item BusinessActivitySummary, filter BusinessActivityFilter) bool {
	if filter.ActivityType != "" && item.Type != filter.ActivityType {
		return false
	}
	if filter.ActivityKey != "" && item.Key != filter.ActivityKey && item.ActivityKey != filter.ActivityKey {
		return false
	}
	return true
}

func businessActivityEventMatches(event businessActivityEvent, filter BusinessActivityFilter) bool {
	if filter.ActivityType != "" && event.Type != filter.ActivityType {
		return false
	}
	if filter.ActivityKey != "" && event.Key != filter.ActivityKey && event.ActivityKey != filter.ActivityKey {
		return false
	}
	return true
}

func businessActivityKey(activityType string, activityKey string) string {
	return activityType + ":" + firstNonEmptyAnalyticsString(activityKey, "default")
}

func businessAmountUnitsToQuota(amount int64) int64 {
	if amount <= 0 || common.QuotaPerUnit <= 0 {
		return 0
	}
	return int64(float64(amount) * common.QuotaPerUnit)
}
