package model

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	TopUpProductTypeBeefTVMembership = "beeftv_membership"

	AdminPaymentOrderTypeAll        = "all"
	AdminPaymentOrderTypeTopup      = "topup"
	AdminPaymentOrderTypeMembership = "membership"
)

// NormalizeAdminPaymentOrderType validates and normalizes the admin payment
// order category filter ("", "all", "topup", "membership").
func NormalizeAdminPaymentOrderType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", AdminPaymentOrderTypeAll:
		return AdminPaymentOrderTypeAll, true
	case AdminPaymentOrderTypeTopup:
		return AdminPaymentOrderTypeTopup, true
	case AdminPaymentOrderTypeMembership:
		return AdminPaymentOrderTypeMembership, true
	default:
		return "", false
	}
}

func formatAdminMembershipOrderProductName(o BeefTVMembershipOrder) string {
	planLabel := strings.TrimSpace(o.PlanName)
	if planLabel == "" {
		planLabel = strings.TrimSpace(o.PlanCode)
	}
	if planLabel == "" {
		planLabel = "BeefTV 会员"
	}
	parts := []string{planLabel}
	if strings.TrimSpace(o.Action) == BeefTVMembershipOrderActionAddSeats {
		seats := o.AddSeats
		if seats <= 0 {
			seats = 1
		}
		parts = append(parts, fmt.Sprintf("增购 %d 席位", seats))
	} else {
		parts = append(parts, billingCycleDisplayCN(o.BillingCycle))
	}
	if teamName := strings.TrimSpace(o.TeamName); teamName != "" {
		parts = append(parts, teamName)
	}
	return strings.Join(parts, " · ")
}

func projectBeefTVMembershipOrderAsTopUp(o BeefTVMembershipOrder) *TopUp {
	currency := strings.ToUpper(strings.TrimSpace(o.Currency))
	if currency == "" {
		currency = "CNY"
	}
	return &TopUp{
		OrderKey:        fmt.Sprintf("%s:%d", AdminPaymentOrderTypeMembership, o.ID),
		OrderSource:     AdminPaymentOrderTypeMembership,
		Id:              o.ID,
		UserId:          o.UserID,
		Amount:          0,
		Money:           float64(o.AmountFen) / 100.0,
		PaymentCurrency: currency,
		TradeNo:         o.TradeNo,
		PaymentMethod:   o.PaymentMethod,
		ProviderTradeNo: o.ProviderTradeNo,
		CreateTime:      o.CreateTime,
		CompleteTime:    o.CompleteTime,
		Status:          o.Status,
		ProductType:     TopUpProductTypeBeefTVMembership,
		ProductKey:      o.PlanCode,
		ProductName:     formatAdminMembershipOrderProductName(o),
		EntryHost:       o.EntryHost,
	}
}

func stampAdminTopUpOrderIdentity(r *TopUp) {
	if r == nil {
		return
	}
	r.OrderSource = AdminPaymentOrderTypeTopup
	r.OrderKey = fmt.Sprintf("%s:%d", AdminPaymentOrderTypeTopup, r.Id)
}

func adminPaymentUserIDSubQuery(tx *gorm.DB, like string) *gorm.DB {
	return tx.Session(&gorm.Session{NewDB: true}).
		Unscoped().
		Model(&User{}).
		Select("id").
		Where("LOWER(username) LIKE LOWER(?) OR LOWER(email) LIKE LOWER(?) OR LOWER(display_name) LIKE LOWER(?)", like, like, like)
}

func applyAdminTopUpKeyword(tx *gorm.DB, query *gorm.DB, keyword string) *gorm.DB {
	trimmed := strings.TrimSpace(keyword)
	if trimmed == "" {
		return query
	}
	like := "%" + trimmed + "%"
	userSubQuery := adminPaymentUserIDSubQuery(tx, like)
	if keywordInt, convErr := strconv.Atoi(trimmed); convErr == nil && keywordInt > 0 {
		return query.Where("LOWER(trade_no) LIKE LOWER(?) OR user_id = ? OR user_id IN (?)", like, keywordInt, userSubQuery)
	}
	return query.Where("LOWER(trade_no) LIKE LOWER(?) OR user_id IN (?)", like, userSubQuery)
}

func applyAdminMembershipOrderKeyword(tx *gorm.DB, query *gorm.DB, keyword string) *gorm.DB {
	trimmed := strings.TrimSpace(keyword)
	if trimmed == "" {
		return query
	}
	like := "%" + trimmed + "%"
	userSubQuery := adminPaymentUserIDSubQuery(tx, like)
	if keywordInt, convErr := strconv.Atoi(trimmed); convErr == nil && keywordInt > 0 {
		return query.Where(
			"LOWER(trade_no) LIKE LOWER(?) OR LOWER(team_name) LIKE LOWER(?) OR LOWER(plan_name) LIKE LOWER(?) OR user_id = ? OR user_id IN (?)",
			like, like, like, keywordInt, userSubQuery,
		)
	}
	return query.Where(
		"LOWER(trade_no) LIKE LOWER(?) OR LOWER(team_name) LIKE LOWER(?) OR LOWER(plan_name) LIKE LOWER(?) OR user_id IN (?)",
		like, like, like, userSubQuery,
	)
}

func scopeAdminMembershipOrderMarket(query *gorm.DB, market string) *gorm.DB {
	switch market {
	case WalletMarketGlobal:
		return query.Where("UPPER(TRIM(currency)) = 'USD'")
	case WalletMarketEnterprise:
		return query.Where("COALESCE(NULLIF(UPPER(TRIM(currency)), ''), 'CNY') = 'CNY'")
	default:
		return query
	}
}

func buildAdminPaymentOrdersUnionKeysQuery(tx *gorm.DB, market, keyword string, pageInfo *common.PageInfo) *gorm.DB {
	topupKeysQ := applyAdminTopUpKeyword(tx, scopeUserTopUpMarket(tx.Model(&TopUp{}), market), keyword).
		Select("0 AS source, id AS row_id, create_time")
	memKeysQ := applyAdminMembershipOrderKeyword(tx, scopeAdminMembershipOrderMarket(tx.Model(&BeefTVMembershipOrder{}), market), keyword).
		Select("1 AS source, id AS row_id, create_time")
	return tx.Raw(
		"SELECT source, row_id, create_time FROM ("+
			"SELECT source, row_id, create_time FROM (?) AS t_orders "+
			"UNION ALL "+
			"SELECT source, row_id, create_time FROM (?) AS m_orders"+
			") AS unified_orders ORDER BY create_time DESC, source ASC, row_id DESC LIMIT ? OFFSET ?",
		topupKeysQ, memKeysQ, pageInfo.GetPageSize(), pageInfo.GetStartIdx(),
	)
}

// ListAdminPaymentOrders returns the unified admin payment orders feed combining
// compute wallet top-ups (top_ups) and standalone BeefTV membership / cloud-sync
// / seat-expansion cash orders (beeftv_membership_orders) with SQL-level count,
// search, market scoping, and chronological pagination.
func ListAdminPaymentOrders(keyword, market, orderType string, pageInfo *common.PageInfo) ([]*TopUp, int64, error) {
	normalizedType, ok := NormalizeAdminPaymentOrderType(orderType)
	if !ok {
		normalizedType = AdminPaymentOrderTypeAll
	}
	includeTopups := normalizedType != AdminPaymentOrderTypeMembership
	includeMemberships := normalizedType != AdminPaymentOrderTypeTopup &&
		(market == "" || market == WalletMarketEnterprise || market == WalletMarketGlobal) &&
		DB != nil && DB.Migrator().HasTable(&BeefTVMembershipOrder{})

	if !includeTopups && !includeMemberships {
		return []*TopUp{}, 0, nil
	}
	if includeTopups && !includeMemberships {
		var total int64
		q := applyAdminTopUpKeyword(DB, scopeUserTopUpMarket(DB.Model(&TopUp{}), market), keyword)
		if err := q.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		if total == 0 {
			return []*TopUp{}, 0, nil
		}
		var rows []*TopUp
		if err := q.Order("create_time DESC, id DESC").
			Limit(pageInfo.GetPageSize()).
			Offset(pageInfo.GetStartIdx()).
			Find(&rows).Error; err != nil {
			return nil, 0, err
		}
		for _, r := range rows {
			stampAdminTopUpOrderIdentity(r)
		}
		return rows, total, nil
	}
	if !includeTopups && includeMemberships {
		var total int64
		q := applyAdminMembershipOrderKeyword(DB, scopeAdminMembershipOrderMarket(DB.Model(&BeefTVMembershipOrder{}), market), keyword)
		if err := q.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		if total == 0 {
			return []*TopUp{}, 0, nil
		}
		var rows []BeefTVMembershipOrder
		if err := q.Order("create_time DESC, id DESC").
			Limit(pageInfo.GetPageSize()).
			Offset(pageInfo.GetStartIdx()).
			Find(&rows).Error; err != nil {
			return nil, 0, err
		}
		out := make([]*TopUp, 0, len(rows))
		for _, o := range rows {
			out = append(out, projectBeefTVMembershipOrderAsTopUp(o))
		}
		return out, total, nil
	}

	// Unified SQL path: count both sources and paginate by (create_time DESC, source ASC, id DESC)
	// via a narrow 3-column ANSI-compatible UNION ALL subquery, then batch-hydrate only this page.
	topupBase := applyAdminTopUpKeyword(DB, scopeUserTopUpMarket(DB.Model(&TopUp{}), market), keyword)
	memBase := applyAdminMembershipOrderKeyword(DB, scopeAdminMembershipOrderMarket(DB.Model(&BeefTVMembershipOrder{}), market), keyword)

	var topupTotal int64
	if err := topupBase.Count(&topupTotal).Error; err != nil {
		return nil, 0, err
	}
	var memTotal int64
	if err := memBase.Count(&memTotal).Error; err != nil {
		return nil, 0, err
	}
	total := topupTotal + memTotal
	if total == 0 {
		return []*TopUp{}, 0, nil
	}

	type unifiedKey struct {
		Source     int   `gorm:"column:source"`
		RowID      int   `gorm:"column:row_id"`
		CreateTime int64 `gorm:"column:create_time"`
	}
	var keys []unifiedKey
	err := buildAdminPaymentOrdersUnionKeysQuery(DB, market, keyword, pageInfo).Scan(&keys).Error
	if err != nil {
		return nil, 0, err
	}
	if len(keys) == 0 {
		return []*TopUp{}, total, nil
	}

	var topupIDs []int
	var memIDs []int
	for _, k := range keys {
		if k.Source == 0 {
			topupIDs = append(topupIDs, k.RowID)
		} else {
			memIDs = append(memIDs, k.RowID)
		}
	}

	topupMap := make(map[int]*TopUp, len(topupIDs))
	if len(topupIDs) > 0 {
		var tRows []*TopUp
		if err := DB.Where("id IN ?", topupIDs).Find(&tRows).Error; err != nil {
			return nil, 0, err
		}
		for _, r := range tRows {
			stampAdminTopUpOrderIdentity(r)
			topupMap[r.Id] = r
		}
	}
	memMap := make(map[int]*TopUp, len(memIDs))
	if len(memIDs) > 0 {
		var mRows []BeefTVMembershipOrder
		if err := DB.Where("id IN ?", memIDs).Find(&mRows).Error; err != nil {
			return nil, 0, err
		}
		for _, r := range mRows {
			memMap[r.ID] = projectBeefTVMembershipOrderAsTopUp(r)
		}
	}

	out := make([]*TopUp, 0, len(keys))
	for _, k := range keys {
		if k.Source == 0 {
			if r, ok := topupMap[k.RowID]; ok {
				out = append(out, r)
			}
		} else {
			if r, ok := memMap[k.RowID]; ok {
				out = append(out, r)
			}
		}
	}
	return out, total, nil
}
