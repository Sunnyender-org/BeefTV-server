package model

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// KeyUsageFilter is always constrained by the authenticated owner, key and market.
type KeyUsageFilter struct {
	UserID, TokenID          int
	Market, Model, RequestID string
	Start, End               int64
	Before                   int
	Limit                    int
}

type KeyUsageRecord struct {
	UsageEstimated   bool    `json:"usage_estimated"`
	ID               string  `json:"id"`
	RequestID        string  `json:"request_id"`
	CreatedAt        int64   `json:"created_at"`
	Model            string  `json:"model"`
	Result           string  `json:"result"`
	BillingStatus    string  `json:"billing_status"`
	Amount           *string `json:"amount"`
	ReservedAmount   *string `json:"reserved_amount"`
	RefundedAmount   *string `json:"refunded_amount"`
	InputTokens      int     `json:"input_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	CacheReadTokens  *int64  `json:"cache_read_tokens"`
	CacheWriteTokens *int64  `json:"cache_write_tokens"`
	PricebookID      string  `json:"pricebook_id,omitempty"`
	PricingVersion   string  `json:"pricing_version,omitempty"`
}

type KeyUsageTotals struct {
	SettledAmount  string `json:"settled_amount"`
	PendingAmount  string `json:"pending_amount"`
	RefundedAmount string `json:"refunded_amount"`
	Records        int    `json:"records"`
	UnknownRecords int    `json:"unknown_records"`
}

type KeyUsageBucket struct {
	KeyUsageTotals
	Model string `json:"model,omitempty"`
	Date  string `json:"date,omitempty"`
}

type KeyUsageSummary struct {
	KeyUsageTotals
	Currency  string           `json:"currency"`
	StartTime int64            `json:"start_time"`
	EndTime   int64            `json:"end_time"`
	ByModel   []KeyUsageBucket `json:"by_model"`
	Daily     []KeyUsageBucket `json:"daily"`
}

func usageAmount(quota int64) string {
	return decimal.NewFromInt(quota).Div(decimal.NewFromFloat(common.QuotaPerUnit)).StringFixed(6)
}

func keyUsageQuery(ctx context.Context, f KeyUsageFilter) (*gorm.DB, error) {
	tx := LOG_DB.WithContext(ctx).Model(&Log{}).Where("logs.user_id = ? AND logs.market = ?", f.UserID, f.Market).
		Where("logs.type IN ?", []int{LogTypeConsume, LogTypeRefund, LogTypeError})
	if f.TokenID > 0 {
		tx = tx.Where("logs.token_id = ?", f.TokenID)
	}
	if f.Start != 0 {
		tx = tx.Where("logs.created_at >= ?", f.Start)
	}
	if f.End != 0 {
		tx = tx.Where("logs.created_at < ?", f.End)
	}
	if f.Model != "" {
		tx = tx.Where("logs.model_name = ?", f.Model)
	}
	if f.RequestID != "" {
		// Receipt-backed turns may settle under a later HTTP request. Resolve the
		// original funding request against the same owner and key, never all receipts.
		var receipts []UsageBillingReceipt
		err := DB.WithContext(ctx).Where("user_id = ? AND token_id = ? AND wallet_market = ?", f.UserID, f.TokenID, f.Market).
			Where("request_id = ? OR funding_request_id = ?", f.RequestID, f.RequestID).Find(&receipts).Error
		if err != nil {
			return nil, err
		}
		keys := []string{}
		for _, r := range receipts {
			keys = append(keys, UsageReceiptBillingKey(r.Provider, r.ReceiptId))
		}
		if len(keys) > 0 {
			tx = tx.Where("logs.request_id = ? OR logs.billing_key IN ?", f.RequestID, keys)
		} else {
			tx = tx.Where("logs.request_id = ?", f.RequestID)
		}
	}
	return excludeTaskAdjustmentsForUser(excludeDeferredCursorHarnessUsage(tx, false), f.UserID), nil
}

func GetKeyUsagePage(ctx context.Context, f KeyUsageFilter) ([]KeyUsageRecord, string, error) {
	tx, err := keyUsageQuery(ctx, f)
	if err != nil {
		return nil, "", err
	}
	if f.Before > 0 {
		tx = tx.Where("logs.id < ?", f.Before)
	}
	var logs []*Log
	if err = tx.Order("logs.id DESC").Limit(f.Limit + 1).Find(&logs).Error; err != nil {
		return nil, "", err
	}
	next := ""
	if len(logs) > f.Limit {
		logs = logs[:f.Limit]
		next = strconv.Itoa(logs[len(logs)-1].Id)
	}
	if err = projectTaskUsageLogs(logs); err != nil {
		return nil, "", err
	}
	result := make([]KeyUsageRecord, 0, len(logs))
	for _, log := range logs {
		record, _, _, _ := projectKeyUsage(log)
		result = append(result, record)
	}
	return result, next, nil
}

// Project the existing journal/receipt view without exposing operator metadata.
// Error-only evidence cannot establish either a zero charge or a refund.
func projectKeyUsage(log *Log) (KeyUsageRecord, int64, int64, int64) {
	other, _ := common.StrToMap(log.Other)
	r := KeyUsageRecord{UsageEstimated: other["usage_estimated"] == true, ID: "usage_" + strconv.Itoa(log.Id), RequestID: log.RequestId, CreatedAt: log.CreatedAt,
		Model: log.ModelName, Result: "unknown", BillingStatus: "unknown", InputTokens: log.PromptTokens,
		OutputTokens: log.CompletionTokens, PricebookID: log.PricebookID, PricingVersion: log.PricingVersion}
	if value, ok := other["cache_tokens"]; ok {
		n := int64FromInterface(value, 0)
		r.CacheReadTokens = &n
	}
	if value, ok := other["cache_write_tokens"]; ok {
		n := int64FromInterface(value, 0)
		r.CacheWriteTokens = &n
	} else {
		combined, hasCombined := other["cache_creation_tokens"]
		short, hasShort := other["cache_creation_tokens_5m"]
		long, hasLong := other["cache_creation_tokens_1h"]
		if hasCombined || hasShort || hasLong {
			// Match the settlement writer: the combined bucket can exceed the split.
			n := max(int64FromInterface(combined, 0), int64FromInterface(short, 0)+int64FromInterface(long, 0))
			r.CacheWriteTokens = &n
		}
	}
	var settled, pending, refunded int64
	switch log.Type {
	case LogTypeError:
		r.Result = "failed"
	case LogTypeRefund:
		r.BillingStatus = "refunded"
		refunded = int64(log.Quota)
		amount := usageAmount(-refunded)
		r.Amount = &amount
		refund := usageAmount(refunded)
		r.RefundedAmount = &refund
		settled = -refunded
	case LogTypeConsume:
		// Keep GetKeyUsageSummary's special_id CASE mask in sync if new Other
		// keys affect settled/pending/refunded/unknown classification here.
		state, _ := other["task_usage_state"].(string)
		isPending := state == "pending" || other["usage_receipt_state"] == UsageBillingReceiptStateProvisional
		isUnknown := (other["is_task"] == true || other["video_submission"] == true) && state == ""
		if isUnknown {
			break
		}
		if isPending {
			r.BillingStatus = "pending"
			pending = int64(log.Quota)
			amount := usageAmount(pending)
			r.ReservedAmount = &amount
		} else {
			r.BillingStatus = "settled"
			settled = int64(log.Quota)
			amount := usageAmount(settled)
			r.Amount = &amount
		}
		if state == "completed" {
			r.Result = "completed"
		}
		if state == "failed" {
			r.Result = "failed"
		}
		if reserved, ok := other["task_reserved_quota"]; ok {
			amount := usageAmount(int64FromInterface(reserved, 0))
			r.ReservedAmount = &amount
			if !isPending {
				delta := int64FromInterface(other["task_adjustment_quota"], 0)
				if delta < 0 {
					refunded = -delta
					amount := usageAmount(refunded)
					r.RefundedAmount = &amount
				}
				if settled == 0 && refunded > 0 {
					r.BillingStatus = "refunded"
				}
			}
		}
		if r.OutputTokens == 0 && r.BillingStatus == "settled" && r.Result != "failed" {
			if tokens := videoTokenBillingTotalTokens(other["video_second_billing"]); tokens > 0 {
				r.OutputTokens = tokens
			}
		}
	}
	return r, settled, pending, refunded
}

const keyUsageSummaryBatchSize = 250

type keyUsageSummaryRow struct {
	ModelName   string `gorm:"column:model_name"`
	UTCDay      int64  `gorm:"column:utc_day"`
	Type        int    `gorm:"column:type"`
	SpecialID   int    `gorm:"column:special_id"`
	TotalQuota  int64  `gorm:"column:total_quota"`
	RecordCount int    `gorm:"column:record_count"`
}

func isMySQLDialect(tx *gorm.DB) bool {
	if tx != nil && tx.Config != nil && tx.Dialector != nil {
		return tx.Dialector.Name() == common.DatabaseTypeMySQL
	}
	return common.UsingMySQL
}

func keyUsageUTCDayExpr(tx *gorm.DB) string {
	createdAt := "COALESCE(logs.created_at, 0)"
	if isMySQLDialect(tx) {
		return "CASE WHEN " + createdAt + " >= 0 THEN " + createdAt + " DIV 86400 ELSE (" + createdAt + " - 86399) DIV 86400 END"
	}
	return "CASE WHEN " + createdAt + " >= 0 THEN " + createdAt + " / 86400 ELSE (" + createdAt + " - 86399) / 86400 END"
}

type keyUsageAccumulator struct {
	settled, pending, refunded int64
	records, unknown           int
}

func (a *keyUsageAccumulator) addDelta(settled, pending, refunded int64, records, unknown int) {
	a.settled += settled
	a.pending += pending
	a.refunded += refunded
	a.records += records
	a.unknown += unknown
}

func (a keyUsageAccumulator) totals() KeyUsageTotals {
	return KeyUsageTotals{usageAmount(a.settled), usageAmount(a.pending), usageAmount(a.refunded), a.records, a.unknown}
}

func GetKeyUsageSummary(ctx context.Context, f KeyUsageFilter) (*KeyUsageSummary, error) {
	tx, err := keyUsageQuery(ctx, f)
	if err != nil {
		return nil, err
	}
	// Aggregate ordinary consume/refund/error rows in a single SQL pass.
	// Only consume rows that can trigger task projection or non-settled receipt
	// classification in projectTaskUsageLogs/projectKeyUsage emit their row ID
	// so they can be fetched by primary key and projected with identical logic.
	selectExpr := `COALESCE(logs.model_name, '') AS model_name, ` +
		keyUsageUTCDayExpr(tx) + ` AS utc_day, ` +
		`logs.type AS type, ` +
		`CASE WHEN logs.type = ? AND logs.other IS NOT NULL AND (` +
		`logs.other LIKE ? OR logs.other LIKE ? OR logs.other LIKE ? OR logs.other LIKE ? OR (logs.other LIKE ? AND logs.other LIKE ?)` +
		`) THEN logs.id ELSE 0 END AS special_id, ` +
		`COALESCE(SUM(logs.quota), 0) AS total_quota, ` +
		`COUNT(*) AS record_count`
	var rows []keyUsageSummaryRow
	err = tx.Select(
		selectExpr,
		LogTypeConsume,
		`%"is_task"%`,
		`%"video_submission"%`,
		`%"task_usage_state"%`,
		`%"task_reserved_quota"%`,
		`%"usage_receipt_state"%`,
		`%"`+UsageBillingReceiptStateProvisional+`"%`,
	).Group("1, 2, 3, 4").Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	var total keyUsageAccumulator
	models, days := map[string]*keyUsageAccumulator{}, map[string]*keyUsageAccumulator{}
	modelOrder, dayOrder := []string{}, []string{}
	addBucket := func(modelName, day string, settled, pending, refunded int64, records, unknown int) {
		total.addDelta(settled, pending, refunded, records, unknown)
		if models[modelName] == nil {
			models[modelName] = &keyUsageAccumulator{}
			modelOrder = append(modelOrder, modelName)
		}
		if days[day] == nil {
			days[day] = &keyUsageAccumulator{}
			dayOrder = append(dayOrder, day)
		}
		models[modelName].addDelta(settled, pending, refunded, records, unknown)
		days[day].addDelta(settled, pending, refunded, records, unknown)
	}

	var specialIDs []int
	for _, row := range rows {
		if row.SpecialID > 0 {
			specialIDs = append(specialIDs, row.SpecialID)
			continue
		}
		day := time.Unix(row.UTCDay*86400, 0).UTC().Format("2006-01-02")
		switch row.Type {
		case LogTypeConsume:
			addBucket(row.ModelName, day, row.TotalQuota, 0, 0, row.RecordCount, 0)
		case LogTypeRefund:
			addBucket(row.ModelName, day, -row.TotalQuota, 0, row.TotalQuota, row.RecordCount, 0)
		case LogTypeError:
			addBucket(row.ModelName, day, 0, 0, 0, row.RecordCount, row.RecordCount)
		}
	}

	slices.Sort(specialIDs)
	for start := 0; start < len(specialIDs); start += keyUsageSummaryBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(start+keyUsageSummaryBatchSize, len(specialIDs))
		var specialLogs []*Log
		if err := LOG_DB.WithContext(ctx).Where("id IN ?", specialIDs[start:end]).Order("id ASC").Find(&specialLogs).Error; err != nil {
			return nil, err
		}
		if err := projectTaskUsageLogs(specialLogs); err != nil {
			return nil, err
		}
		for _, log := range specialLogs {
			r, settled, pending, refunded := projectKeyUsage(log)
			unknown := 0
			if r.BillingStatus == "unknown" {
				unknown = 1
			}
			day := time.Unix(log.CreatedAt, 0).UTC().Format("2006-01-02")
			addBucket(r.Model, day, settled, pending, refunded, 1, unknown)
		}
	}

	slices.Sort(modelOrder)
	slices.Sort(dayOrder)
	result := &KeyUsageSummary{KeyUsageTotals: total.totals(), Currency: "USD", StartTime: f.Start, EndTime: f.End, ByModel: []KeyUsageBucket{}, Daily: []KeyUsageBucket{}}
	for _, name := range modelOrder {
		result.ByModel = append(result.ByModel, KeyUsageBucket{KeyUsageTotals: models[name].totals(), Model: name})
	}
	for _, day := range dayOrder {
		result.Daily = append(result.Daily, KeyUsageBucket{KeyUsageTotals: days[day].totals(), Date: day})
	}
	return result, nil
}
