package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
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
