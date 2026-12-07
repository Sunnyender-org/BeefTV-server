package model

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestKeyUsageIsolationPaginationAndTotals(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &UsageBillingReceipt{}, &Task{})
	rows := []*Log{
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 100000, CreatedAt: 100, RequestId: "a", ModelName: "opus"},
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 50000, CreatedAt: 101, RequestId: "b", ModelName: "opus", Other: `{"usage_receipt_state":"provisional"}`},
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeError, CreatedAt: 102, RequestId: "c", ModelName: "astra", Other: `{"admin_info":{"key":"secret"}}`},
		{UserId: 1, TokenId: 11, Market: "global", Type: LogTypeConsume, Quota: 999999, CreatedAt: 103},
		{UserId: 2, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 999999, CreatedAt: 103},
		{UserId: 1, TokenId: 10, Market: "domestic", Type: LogTypeConsume, Quota: 999999, CreatedAt: 103},
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 999999, CreatedAt: 104, Other: `{"usage_deferred":true}`},
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 999999, CreatedAt: 200},
	}
	require.NoError(t, LOG_DB.Create(rows).Error)
	f := KeyUsageFilter{UserID: 1, TokenID: 10, Market: "global", Start: 100, End: 200, Limit: 2}
	page, next, err := GetKeyUsagePage(context.Background(), f)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.NotEmpty(t, next)
	require.Nil(t, page[0].Amount)
	require.Equal(t, "unknown", page[0].BillingStatus)
	require.Equal(t, "pending", page[1].BillingStatus)
	require.Equal(t, "0.100000", *page[1].ReservedAmount)
	require.Nil(t, page[1].Amount)
	f.Before = rows[1].Id
	tail, cursor, err := GetKeyUsagePage(context.Background(), f)
	require.NoError(t, err)
	require.Empty(t, cursor)
	require.Len(t, tail, 1)
	require.Equal(t, "0.200000", *tail[0].Amount)
	sum, err := GetKeyUsageSummary(context.Background(), f)
	require.NoError(t, err)
	require.Equal(t, "0.200000", sum.SettledAmount)
	require.Equal(t, "0.100000", sum.PendingAmount)
	require.Equal(t, 3, sum.Records)
	require.Equal(t, 1, sum.UnknownRecords)
	raw, err := common.Marshal(page)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "secret")
	require.NotContains(t, string(raw), "user_id")
	require.NotContains(t, string(raw), "channel")
	f.RequestID = "a"
	f.Before = 0
	found, _, err := GetKeyUsagePage(context.Background(), f)
	require.NoError(t, err)
	require.Len(t, found, 1)
	f.RequestID = "missing"
	found, _, err = GetKeyUsagePage(context.Background(), f)
	require.NoError(t, err)
	require.Empty(t, found)
}

func TestKeyUsageReceiptFundingRequestAndTaskRefund(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &Task{}, &UsageBillingReceipt{})
	key := UsageReceiptBillingKey("cursor_turn", "receipt")
	require.NoError(t, DB.Create(&UsageBillingReceipt{Provider: "cursor_turn", ReceiptId: "receipt", Fingerprint: "f", RequestId: "final", FundingRequestId: "first", UserId: 1, TokenId: 10, WalletMarket: "global"}).Error)
	rows := []*Log{
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 100000, CreatedAt: 100, RequestId: "final", BillingKey: &key, Other: `{"usage_receipt_state":"final"}`},
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeConsume, Quota: 200000, CreatedAt: 101, RequestId: "video", Other: `{"is_task":true}`},
		{UserId: 1, TokenId: 10, Market: "global", Type: LogTypeRefund, Quota: 200000, CreatedAt: 102, RequestId: "video", Other: `{"task_id":"task-1","actual_quota":0}`},
	}
	require.NoError(t, LOG_DB.Create(rows).Error)
	f := KeyUsageFilter{UserID: 1, TokenID: 10, Market: "global", Start: 1, End: 200, Limit: 100, RequestID: "first"}
	records, _, err := GetKeyUsagePage(context.Background(), f)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "final", records[0].RequestID)
	f.RequestID = ""
	sum, err := GetKeyUsageSummary(context.Background(), f)
	require.NoError(t, err)
	require.Equal(t, 2, sum.Records)
	require.Equal(t, "0.200000", sum.SettledAmount)
	require.Equal(t, "0.400000", sum.RefundedAmount)
	f.RequestID = "video"
	records, _, err = GetKeyUsagePage(context.Background(), f)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "refunded", records[0].BillingStatus)
	require.Equal(t, "0.000000", *records[0].Amount)
}

func TestKeyUsageSummaryScansBeyondOneBatch(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{})
	var logs []*Log
	for i := 0; i < 520; i++ {
		logs = append(logs, &Log{UserId: 1, TokenId: 1, Market: "global", Type: LogTypeConsume, Quota: 1, CreatedAt: 100})
	}
	require.NoError(t, LOG_DB.CreateInBatches(logs, 100).Error)
	sum, err := GetKeyUsageSummary(context.Background(), KeyUsageFilter{UserID: 1, TokenID: 1, Market: "global", Start: 1, End: 200})
	require.NoError(t, err)
	require.Equal(t, 520, sum.Records)
	require.Equal(t, "0.001040", sum.SettledAmount)
}

func TestKeyUsageEstimatedMeasurementIsNotPendingSettlement(t *testing.T) {
	record, settled, pending, _ := projectKeyUsage(&Log{Type: LogTypeConsume, Quota: 250000, Other: `{"usage_estimated":true}`})
	require.Equal(t, "settled", record.BillingStatus)
	require.True(t, record.UsageEstimated)
	require.EqualValues(t, 250000, settled)
	require.Zero(t, pending)
}

func TestKeyUsageCacheWriteProjection(t *testing.T) {
	for _, tc := range []struct {
		other string
		want  int64
	}{
		{`{"cache_write_tokens":0,"cache_creation_tokens":99}`, 0},
		{`{"cache_write_tokens":42,"cache_creation_tokens":99}`, 42},
		{`{"cache_creation_tokens_5m":30}`, 30},
		{`{"cache_creation_tokens_1h":50}`, 50},
		{`{"cache_creation_tokens":10,"cache_creation_tokens_5m":30,"cache_creation_tokens_1h":50}`, 80},
		{`{"cache_creation_tokens":100,"cache_creation_tokens_5m":30,"cache_creation_tokens_1h":50}`, 100},
	} {
		record, _, _, _ := projectKeyUsage(&Log{Type: LogTypeConsume, Other: tc.other})
		require.NotNil(t, record.CacheWriteTokens)
		require.Equal(t, tc.want, *record.CacheWriteTokens)
	}
	record, _, _, _ := projectKeyUsage(&Log{Type: LogTypeConsume, Other: `{}`})
	require.Nil(t, record.CacheWriteTokens)
}

func TestKeyUsageVideoTokensOutputBackfillAndFailClosed(t *testing.T) {
	settledTokenLog := &Log{
		Type:  LogTypeConsume,
		Quota: 108900,
		Other: `{"is_task":true,"task_usage_state":"completed","video_second_billing":{"billing_mode":"video_tokens","total_tokens":108900,"resolution":"720p","output_seconds":5}}`,
	}
	rec, _, _, _ := projectKeyUsage(settledTokenLog)
	require.Equal(t, "settled", rec.BillingStatus)
	require.Equal(t, 108900, rec.OutputTokens)

	refundedLog := &Log{
		Type:  LogTypeConsume,
		Quota: 0,
		Other: `{"is_task":true,"task_usage_state":"failed","task_reserved_quota":108900,"task_adjustment_quota":-108900,"video_second_billing":{"billing_mode":"video_tokens","total_tokens":108900}}`,
	}
	recRefund, _, _, _ := projectKeyUsage(refundedLog)
	require.Equal(t, "refunded", recRefund.BillingStatus)
	require.Zero(t, recRefund.OutputTokens)

	pendingLog := &Log{
		Type:  LogTypeConsume,
		Quota: 108900,
		Other: `{"is_task":true,"task_usage_state":"pending","video_second_billing":{"billing_mode":"video_tokens","total_tokens":108900}}`,
	}
	recPending, _, _, _ := projectKeyUsage(pendingLog)
	require.Equal(t, "pending", recPending.BillingStatus)
	require.Zero(t, recPending.OutputTokens)

	secondsLog := &Log{
		Type:  LogTypeConsume,
		Quota: 500000,
		Other: `{"is_task":true,"task_usage_state":"completed","video_second_billing":{"billing_mode":"video_seconds","total_seconds":10,"output_seconds":5}}`,
	}
	recSeconds, _, _, _ := projectKeyUsage(secondsLog)
	require.Equal(t, "settled", recSeconds.BillingStatus)
	require.Zero(t, recSeconds.OutputTokens)

	rawRefund, _, _, _ := projectKeyUsage(&Log{
		Type:  LogTypeRefund,
		Quota: 108900,
		Other: `{"video_second_billing":{"billing_mode":"video_tokens","total_tokens":108900}}`,
	})
	require.Zero(t, rawRefund.OutputTokens)
}

func referenceKeyUsageSummary(t *testing.T, f KeyUsageFilter) *KeyUsageSummary {
	t.Helper()
	tx, err := keyUsageQuery(context.Background(), f)
	require.NoError(t, err)
	var all []*Log
	require.NoError(t, tx.Order("logs.id ASC").Find(&all).Error)
	for start := 0; start < len(all); start += keyUsageSummaryBatchSize {
		end := min(start+keyUsageSummaryBatchSize, len(all))
		require.NoError(t, projectTaskUsageLogs(all[start:end]))
	}
	var total keyUsageAccumulator
	models, days := map[string]*keyUsageAccumulator{}, map[string]*keyUsageAccumulator{}
	modelOrder, dayOrder := []string{}, []string{}
	for _, log := range all {
		r, settled, pending, refunded := projectKeyUsage(log)
		unknown := 0
		if r.BillingStatus == "unknown" {
			unknown = 1
		}
		total.addDelta(settled, pending, refunded, 1, unknown)
		day := time.Unix(log.CreatedAt, 0).UTC().Format("2006-01-02")
		if models[r.Model] == nil {
			models[r.Model] = &keyUsageAccumulator{}
			modelOrder = append(modelOrder, r.Model)
		}
		if days[day] == nil {
			days[day] = &keyUsageAccumulator{}
			dayOrder = append(dayOrder, day)
		}
		models[r.Model].addDelta(settled, pending, refunded, 1, unknown)
		days[day].addDelta(settled, pending, refunded, 1, unknown)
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
	return result
}

func TestKeyUsageSummaryParityAcrossReceiptTypesAndBatches(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &Task{}, &UsageBillingReceipt{})
	const day1 int64 = 1795478400          // exact UTC midnight
	const day1End int64 = day1 + 86399     // last second of day 1
	const day2 int64 = day1 + 86400        // first second of day 2
	const day3 int64 = day1 + 2*86400 + 42 // day 3

	tasks := []Task{
		{TaskID: "vid-done", UserId: 10, ChannelId: 50, Group: "企业", Quota: 40000, Status: TaskStatusSuccess,
			PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 2, FundingRequestID: "req-vid-done", BillingState: TaskBillingSettled}},
		{TaskID: "vid-fail", UserId: 10, ChannelId: 50, Group: "企业", Quota: 0, Status: TaskStatusFailure,
			PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 2, FundingRequestID: "req-vid-fail", BillingState: TaskBillingRefunded}},
		{TaskID: "vid-pend", UserId: 10, ChannelId: 50, Group: "企业", Quota: 100000, Status: TaskStatusInProgress,
			PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 2, FundingRequestID: "req-vid-pend"}},
		{TaskID: "legacy-done", UserId: 10, ChannelId: 50, Group: "企业", Quota: 30000, Status: TaskStatusSuccess,
			PrivateData: TaskPrivateData{WalletMarket: WalletMarketEnterprise, TokenId: 2, FundingRequestID: "req-legacy-done", BillingState: TaskBillingSettled}},
	}
	require.NoError(t, DB.Create(&tasks).Error)

	strPtr := func(s string) *string { return &s }
	rows := []*Log{
		// Ordinary consume rows across days and models (including final receipt state and empty model)
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 120000, CreatedAt: day1, RequestId: "plain-1", ModelName: "gpt-5", Other: ""},
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 80000, CreatedAt: day1End, RequestId: "plain-2", ModelName: "gpt-5", Other: `{"usage_receipt_state":"final","usage_estimated":true}`},
		{UserId: 10, TokenId: 2, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 15000, CreatedAt: day2, RequestId: "plain-3", ModelName: "", Other: `{}`},
		// Provisional receipts (compact and spaced JSON)
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 50000, CreatedAt: day1 + 10, RequestId: "prov-1", ModelName: "opus", Other: `{"usage_receipt_state":"provisional"}`},
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 25000, CreatedAt: day2 + 10, RequestId: "prov-2", ModelName: "opus", Other: `{"usage_receipt_state" : "provisional"}`},
		// Direct refund and ordinary error
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeRefund, Quota: 10000, CreatedAt: day2 + 20, RequestId: "refund-1", ModelName: "gpt-5", Other: `{}`},
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeError, Quota: 0, CreatedAt: day2 + 30, RequestId: "err-plain", ModelName: "gpt-5", Other: `{"user_message":"timeout"}`},
		// Video submission: completed with accept + terminal refund (children hidden)
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 100000, CreatedAt: day1 + 50, RequestId: "req-vid-done", ModelName: "seedance-2.0", BillingKey: strPtr("video-reserve:vid-done"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-done"}`},
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 0, CreatedAt: day1 + 51, RequestId: "req-vid-done", ModelName: "seedance-2.0", BillingKey: strPtr("video-accept:vid-done"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-done"}`},
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeRefund, Quota: 60000, CreatedAt: day1 + 52, RequestId: "req-vid-done", ModelName: "seedance-2.0", BillingKey: strPtr("video-terminal:vid-done"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-done"}`},
		// Video submission: failed with suppressed same-request error row
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 100000, CreatedAt: day2 + 50, RequestId: "req-vid-fail", ModelName: "seedance-2.0", BillingKey: strPtr("video-reserve:vid-fail"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-fail"}`},
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeRefund, Quota: 100000, CreatedAt: day2 + 51, RequestId: "req-vid-fail", ModelName: "seedance-2.0", BillingKey: strPtr("video-terminal:vid-fail"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-fail"}`},
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeError, Quota: 0, CreatedAt: day2 + 50, RequestId: "req-vid-fail", ModelName: "seedance-2.0", Other: `{}`},
		// Video submission: pending
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 100000, CreatedAt: day3, RequestId: "req-vid-pend", ModelName: "seedance-2.0", BillingKey: strPtr("video-reserve:vid-pend"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-pend"}`},
		// Video submission: pruned task settled via terminal refund adjustment
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 90000, CreatedAt: day3 + 10, RequestId: "req-vid-pruned", ModelName: "seedance-2.0", BillingKey: strPtr("video-reserve:vid-pruned"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-pruned"}`},
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeRefund, Quota: 20000, CreatedAt: day3 + 11, RequestId: "req-vid-pruned", ModelName: "seedance-2.0", BillingKey: strPtr("video-terminal:vid-pruned"), Other: `{"is_task":true,"video_submission":true,"task_id":"vid-pruned"}`},
		// Legacy task with task_id + actual_quota adjustment (adjustment excluded)
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 70000, CreatedAt: day1 + 60, RequestId: "req-legacy-done", ModelName: "seedance-2.0", Other: `{"is_task":true}`},
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeRefund, Quota: 40000, CreatedAt: day1 + 61, RequestId: "req-legacy-done", ModelName: "seedance-2.0", Other: `{"task_id":"legacy-done","actual_quota":30000}`},
		// Orphan task (no Task row, no adjustment -> unknown)
		{UserId: 10, TokenId: 2, ChannelId: 50, Group: "企业", Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 50000, CreatedAt: day3 + 20, RequestId: "req-orphan-task", ModelName: "seedance-2.0", Other: `{"is_task":true}`},
		// Direct pre-projected task_usage_state / task_reserved_quota
		{UserId: 10, TokenId: 2, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 30000, CreatedAt: day3 + 30, RequestId: "req-synth", ModelName: "seedance-2.0", Other: `{"task_usage_state":"completed","task_reserved_quota":50000,"task_adjustment_quota":-20000}`},
		// Excluded rows: deferred, another user, another market, out-of-window
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 999999, CreatedAt: day1 + 5, RequestId: "deferred", ModelName: "gpt-5", Other: `{"usage_deferred":true}`},
		{UserId: 99, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 999999, CreatedAt: day1 + 5, RequestId: "other-user", ModelName: "gpt-5"},
		{UserId: 10, TokenId: 1, Market: WalletMarketGlobal, Type: LogTypeConsume, Quota: 999999, CreatedAt: day1 + 5, RequestId: "other-market", ModelName: "gpt-5"},
		{UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume, Quota: 999999, CreatedAt: day3 + 86400, RequestId: "out-of-window", ModelName: "gpt-5"},
	}
	// Exceed keyUsageSummaryBatchSize (250) for special rows to verify batched PK fetch.
	for i := 0; i < 265; i++ {
		rows = append(rows, &Log{
			UserId: 10, TokenId: 1, Market: WalletMarketEnterprise, Type: LogTypeConsume,
			Quota: 1000, CreatedAt: day2 + int64(i), RequestId: fmt.Sprintf("prov-batch-%d", i),
			ModelName: "opus", Other: `{"usage_receipt_state":"provisional"}`,
		})
	}
	require.NoError(t, LOG_DB.CreateInBatches(rows, 100).Error)

	f := KeyUsageFilter{UserID: 10, Market: WalletMarketEnterprise, Start: day1, End: day3 + 1000}
	want := referenceKeyUsageSummary(t, f)
	got, err := GetKeyUsageSummary(context.Background(), f)
	require.NoError(t, err)
	require.Equal(t, want, got)
	// Also verify token-scoped and model-scoped filters match identically.
	for _, sub := range []KeyUsageFilter{
		{UserID: 10, TokenID: 2, Market: WalletMarketEnterprise, Start: day1, End: day3 + 1000},
		{UserID: 10, Market: WalletMarketEnterprise, Model: "seedance-2.0", Start: day1, End: day3 + 1000},
	} {
		wantSub := referenceKeyUsageSummary(t, sub)
		gotSub, err := GetKeyUsageSummary(context.Background(), sub)
		require.NoError(t, err)
		require.Equal(t, wantSub, gotSub)
	}
}

func TestKeyUsageSummaryUTCDayBoundaries(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &Task{}, &UsageBillingReceipt{})
	timestamps := []int64{-86401, -86400, -1, 1, 86399, 86400}
	rows := make([]*Log, 0, len(timestamps))
	for i, ts := range timestamps {
		rows = append(rows, &Log{
			UserId: 7, TokenId: 1, Market: WalletMarketGlobal, Type: LogTypeConsume,
			Quota: 50000, CreatedAt: ts, RequestId: fmt.Sprintf("ts-%d", i), ModelName: "opus",
		})
	}
	require.NoError(t, LOG_DB.Create(&rows).Error)
	// Bypass GORM's CreatedAt auto-population to test literal epoch 0 as well.
	require.NoError(t, LOG_DB.Model(&Log{}).Where("id = ?", rows[3].Id).UpdateColumn("created_at", 0).Error)
	f := KeyUsageFilter{UserID: 7, TokenID: 1, Market: WalletMarketGlobal}
	want := referenceKeyUsageSummary(t, f)
	got, err := GetKeyUsageSummary(context.Background(), f)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Len(t, got.Daily, 4)
	require.Equal(t, []string{"1969-12-30", "1969-12-31", "1970-01-01", "1970-01-02"}, []string{
		got.Daily[0].Date, got.Daily[1].Date, got.Daily[2].Date, got.Daily[3].Date,
	})
}

func TestKeyUsageSummaryEmptyResult(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &Log{}, &Task{}, &UsageBillingReceipt{})
	got, err := GetKeyUsageSummary(context.Background(), KeyUsageFilter{UserID: 77, Market: WalletMarketEnterprise, Start: 1000, End: 2000})
	require.NoError(t, err)
	require.Equal(t, "0.000000", got.SettledAmount)
	require.Equal(t, "0.000000", got.PendingAmount)
	require.Equal(t, "0.000000", got.RefundedAmount)
	require.Zero(t, got.Records)
	require.Zero(t, got.UnknownRecords)
	require.Empty(t, got.ByModel)
	require.Empty(t, got.Daily)
}

func TestKeyUsageUTCDayExprUsesLogDBDialector(t *testing.T) {
	origUsingMySQL := common.UsingMySQL
	t.Cleanup(func() { common.UsingMySQL = origUsingMySQL })

	// Main DB is PostgreSQL/SQLite (UsingMySQL=false), while LOG_DB is MySQL.
	common.UsingMySQL = false
	mysqlTx := &gorm.DB{Config: &gorm.Config{Dialector: mysql.Dialector{}}}
	require.Contains(t, keyUsageUTCDayExpr(mysqlTx), " DIV 86400")
	require.NotContains(t, keyUsageUTCDayExpr(mysqlTx), " / 86400")

	// Main DB is MySQL (UsingMySQL=true), while LOG_DB is PostgreSQL or SQLite.
	common.UsingMySQL = true
	pgTx := &gorm.DB{Config: &gorm.Config{Dialector: postgres.Dialector{}}}
	require.Contains(t, keyUsageUTCDayExpr(pgTx), " / 86400")
	require.NotContains(t, keyUsageUTCDayExpr(pgTx), " DIV 86400")

	sqliteTx := &gorm.DB{Config: &gorm.Config{Dialector: sqlite.Dialector{}}}
	require.Contains(t, keyUsageUTCDayExpr(sqliteTx), " / 86400")
	require.NotContains(t, keyUsageUTCDayExpr(sqliteTx), " DIV 86400")
}
