package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

func recordSuccessfulAnalyticsOperation(c *gin.Context, eventType, operationID, path string) {
	ctx := analyticsContextFromRequest(c)
	ctx.UserID = c.GetInt("id") // authenticated controller identity
	ctx.Path = path
	model.RecordAnalyticsResult(eventType, operationID, ctx)
}

// Called only after the relay's final attempt returned no error. This does not
// inspect consume logs: tool boundaries and abandoned provisional settlements
// can create those rows without ever completing an operation.
func recordRelayAnalyticsSuccess(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil || info.IsChannelTest || info.UserId <= 0 ||
		info.FailedUsage != nil || info.IsBillingDeferredUntilTerminalUsage() ||
		c.GetBool("cursor_agent_v1_usage_pending") || c.GetBool("analytics_usage_incomplete") ||
		c.GetBool("analytics_terminal_rejected") {
		return
	}
	if info.IsStream && (!c.GetBool("analytics_terminal_success") || !c.GetBool("analytics_output_observed") || info.StreamStatus == nil ||
		!info.StreamStatus.IsNormalEnd() || info.StreamStatus.EndError != nil || info.StreamStatus.HasErrors()) {
		return
	}
	// Text generation needs an explicit terminal marker even for JSON responses;
	// a parsed 200 may contain only a pending tool call or incomplete output.
	switch info.RelayMode {
	case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions,
		relayconstant.RelayModeResponses, relayconstant.RelayModeGemini, relayconstant.RelayModeRealtime:
		if !c.GetBool("analytics_terminal_success") || !c.GetBool("analytics_output_observed") {
			return
		}
	case relayconstant.RelayModeEmbeddings, relayconstant.RelayModeRerank,
		relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits,
		relayconstant.RelayModeAudioSpeech, relayconstant.RelayModeAudioTranscription,
		relayconstant.RelayModeAudioTranslation, relayconstant.RelayModeWebSearch:
		// Synchronous handlers validate their own non-text response.
	default:
		return // unknown, utility and async submission calls are not generation success
	}
	operationID := c.GetString("analytics_operation_id")
	if operationID == "" {
		operationID = common.GetContextKeyString(c, common.RequestIdKey)
	}
	if operationID == "" {
		operationID = info.RequestId
	}
	if info.UsageReceiptId != "" {
		// Check the actual durable receipt, rather than a log's final flag.
		// The final attempt/terminal checks above exclude sweep-finalized floors.
		if model.DB == nil {
			return
		}
		var receipt model.UsageBillingReceipt
		if err := model.DB.Where("provider = ? AND receipt_id = ? AND user_id = ? AND state = ?",
			info.UsageReceiptProvider, info.UsageReceiptId, info.UserId, model.UsageBillingReceiptStateFinal).
			First(&receipt).Error; err != nil {
			return
		}
		operationID = info.UsageReceiptProvider + ":" + info.UsageReceiptId
	}
	if operationID == "" {
		return
	} // no random fallback: missing identity is unknown
	market := c.GetString("market")
	if market == "" {
		market = info.WalletMarket
	}
	path := info.RequestURLPath
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	model.RecordAnalyticsResult(model.AnalyticsEventModelSuccess, operationID, model.AnalyticsRequestContext{
		UserID: info.UserId, Market: market, EntryHost: c.GetString("entry_host"), Path: path,
	})
}
