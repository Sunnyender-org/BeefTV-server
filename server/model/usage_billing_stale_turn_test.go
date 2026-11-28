package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFinalizeStaleProvisionalCursorTurnReceiptsClosesAbandonedTurn(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{}, &Log{})
	stale := UsageBillingReceipt{
		Provider:    UsageReceiptProviderCursorTurn,
		ReceiptId:   "cursor-agent-v1:turn:stale",
		Fingerprint: "owner",
		RequestId:   "A",
		UserId:      1,
		Quota:       1587,
		State:       UsageBillingReceiptStateProvisional,
		UpdatedAt:   time.Now().Add(-2 * time.Hour).Unix(),
	}
	fresh := stale
	fresh.ReceiptId = "cursor-agent-v1:turn:fresh"
	fresh.UpdatedAt = time.Now().Unix()
	otherProvider := stale
	otherProvider.Provider = "cursor-agent-v1"
	otherProvider.ReceiptId = "cursor-agent-v1:not-turn"
	require.NoError(t, db.Create(&stale).Error)
	require.NoError(t, db.Create(&fresh).Error)
	require.NoError(t, db.Create(&otherProvider).Error)
	require.NoError(t, db.Model(&stale).Update("updated_at", stale.UpdatedAt).Error)

	billingKey := UsageReceiptBillingKey(stale.Provider, stale.ReceiptId)
	require.NoError(t, db.Create(&Log{
		UserId:     1,
		Type:       LogTypeConsume,
		Content:    "Cursor 工具回合等待结果，按预估额度暂记",
		Quota:      1587,
		BillingKey: &billingKey,
		Other:      `{"usage_receipt_state":"provisional","usage_estimated":true,"usage_estimate_reason":"cursor_tool_result_pending"}`,
	}).Error)

	closed, err := FinalizeStaleProvisionalCursorTurnReceipts(time.Now().Add(-time.Hour).Unix(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, closed)

	var got UsageBillingReceipt
	require.NoError(t, db.Where("receipt_id = ?", stale.ReceiptId).First(&got).Error)
	require.Equal(t, UsageBillingReceiptStateFinal, got.State)
	require.EqualValues(t, 1587, got.Quota)

	got = UsageBillingReceipt{}
	require.NoError(t, db.Where("receipt_id = ?", fresh.ReceiptId).First(&got).Error)
	require.Equal(t, UsageBillingReceiptStateProvisional, got.State)
	got = UsageBillingReceipt{}
	require.NoError(t, db.Where("receipt_id = ?", otherProvider.ReceiptId).First(&got).Error)
	require.Equal(t, UsageBillingReceiptStateProvisional, got.State)

	var log Log
	require.NoError(t, db.Where("billing_key = ?", billingKey).First(&log).Error)
	require.Equal(t, "本轮未完成，按预估结算", log.Content)
	require.Contains(t, log.Other, `"usage_estimate_reason":"cursor_turn_abandoned"`)
	require.Contains(t, log.Other, `"usage_receipt_state":"final"`)
}

func TestUsageReceiptBillingKeyMatchesSettlementIdentity(t *testing.T) {
	require.Equal(t,
		UsageReceiptBillingKey("cursor-agent-v1-turn", "cursor-agent-v1:turn:abc"),
		UsageReceiptBillingKey("cursor-agent-v1-turn", "cursor-agent-v1:turn:abc"),
	)
	require.NotEqual(t,
		UsageReceiptBillingKey("cursor-agent-v1-turn", "cursor-agent-v1:turn:abc"),
		UsageReceiptBillingKey("cursor-agent-v1", "cursor-agent-v1:turn:abc"),
	)
}
