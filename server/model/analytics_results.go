package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// RecordAnalyticsResult projects a successful server operation into analytics.
// It never participates in the operation's transaction or changes its result.
// Identities are digested so token/order/run identifiers are not exposed in the
// journey. The unique event_id makes retries safe across all supported DBs.
func RecordAnalyticsResult(eventType, operationID string, ctx AnalyticsRequestContext) {
	if DB == nil || ctx.UserID <= 0 || strings.TrimSpace(operationID) == "" {
		return
	}
	label := ""
	switch eventType {
	case AnalyticsEventAPIKeyCreated:
		label = "API Key 创建成功"
	case AnalyticsEventCheckoutCreated:
		label = "订单创建成功"
	case AnalyticsEventModelSuccess:
		label = "模型调用成功"
	default:
		return
	}
	market := strings.TrimSpace(ctx.Market)
	if market != "global" && market != "domestic" && market != "enterprise" {
		return // unknown market is not inferred from a user or resource group
	}
	identity := common.GetJsonString([]any{market, ctx.UserID, operationID})
	digest := sha256.Sum256([]byte(identity))
	now := time.Now()
	event := &AnalyticsEvent{
		EventID:   eventType + ":" + hex.EncodeToString(digest[:]),
		EventType: eventType, EventKey: eventType, EventLabel: label,
		UserID: ctx.UserID, VisitorID: ctx.VisitorID, SessionID: ctx.SessionID,
		Market: market, EntryHost: ctx.EntryHost, Source: ctx.Source,
		Medium: ctx.Medium, Campaign: ctx.Campaign, AdID: ctx.AdID,
		Path: ctx.Path, CreatedAt: now.Unix(), OccurredAtMS: now.UnixMilli(),
		MetadataText: `{"terminal":true,"server_verified":true,"result":"success"}`,
	}
	if eventType == AnalyticsEventCheckoutCreated {
		event.OrderType = "topup"
		event.OrderID = operationID // internal join only; excluded from journey projections
	}
	if err := RecordAnalyticsEvent(event); err != nil {
		common.SysError("analytics result projection failed: " + err.Error())
	}
}
