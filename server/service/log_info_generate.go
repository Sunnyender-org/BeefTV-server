package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const codexResponsesWebSocketLogFieldsContextKey = "codex_responses_websocket_log_fields"

var codexResponsesWebSocketAllowedLogFields = map[string]struct{}{
	"downstream_websocket": {}, "ws_mode": {}, "ws_canary_allowed": {},
	"upstream_transport_policy": {}, "upstream_transport": {}, "codex_transport": {}, "upstream_session_state": {}, "upstream_session_close_status": {},
	"request_body_bytes": {}, "ws_frame_bytes_bucket": {}, "has_previous_response_id": {}, "previous_response_id_present": {},
	"is_compact": {}, "execution_session_id_present": {}, "billing_usage_seen": {}, "usage_input_tokens": {},
	"usage_output_tokens": {}, "usage_cached_input_tokens": {}, "terminal_event": {}, "terminal_completed": {}, "terminal_usage_seen": {},
}

func AttachCodexResponsesWebSocketLogFields(ctx *gin.Context, fields map[string]interface{}) {
	if ctx == nil || len(fields) == 0 {
		return
	}
	current := map[string]interface{}{}
	if value, ok := ctx.Get(codexResponsesWebSocketLogFieldsContextKey); ok {
		if existing, ok := value.(map[string]interface{}); ok {
			for key, value := range existing {
				if _, allowed := codexResponsesWebSocketAllowedLogFields[key]; allowed {
					current[key] = value
				}
			}
		}
	}
	for key, value := range fields {
		if strings.TrimSpace(key) == "" || value == nil {
			continue
		}
		if _, allowed := codexResponsesWebSocketAllowedLogFields[key]; allowed {
			current[key] = value
		}
	}
	if len(current) > 0 {
		ctx.Set(codexResponsesWebSocketLogFieldsContextKey, current)
	}
}

func appendRequestPath(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if other == nil {
		return
	}
	if ctx != nil && ctx.Request != nil && ctx.Request.URL != nil {
		if path := ctx.Request.URL.Path; path != "" {
			other["request_path"] = path
			return
		}
	}
	if relayInfo != nil && relayInfo.RequestURLPath != "" {
		path := relayInfo.RequestURLPath
		if idx := strings.Index(path, "?"); idx != -1 {
			path = path[:idx]
		}
		other["request_path"] = path
	}
}

func GenerateTextOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelRatio, groupRatio, completionRatio float64,
	cacheTokens int, cacheRatio float64, modelPrice float64, userGroupRatio float64) map[string]interface{} {
	other := make(map[string]interface{})
	other["model_ratio"] = modelRatio
	other["group_ratio"] = groupRatio
	other["completion_ratio"] = completionRatio
	other["cache_tokens"] = cacheTokens
	other["cache_ratio"] = cacheRatio
	other["model_price"] = modelPrice
	other["user_group_ratio"] = userGroupRatio
	other["frt"] = float64(relayInfo.FirstResponseTime.UnixMilli() - relayInfo.StartTime.UnixMilli())
	if relayInfo.ReasoningEffort != "" {
		other["reasoning_effort"] = relayInfo.ReasoningEffort
	}
	if relayInfo.IsModelMapped {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = relayInfo.UpstreamModelName
	}
	if requestedModel := strings.TrimSpace(common.GetContextKeyString(ctx, constant.ContextKeyWorkBuddyRequestedModel)); requestedModel != "" {
		other["requested_model"] = requestedModel
	}

	isSystemPromptOverwritten := common.GetContextKeyBool(ctx, constant.ContextKeySystemPromptOverride)
	if isSystemPromptOverwritten {
		other["is_system_prompt_overwritten"] = true
	}

	adminInfo := make(map[string]interface{})
	adminInfo["use_channel"] = ctx.GetStringSlice("use_channel")
	isMultiKey := common.GetContextKeyBool(ctx, constant.ContextKeyChannelIsMultiKey)
	if isMultiKey {
		adminInfo["is_multi_key"] = true
		adminInfo["multi_key_index"] = common.GetContextKeyInt(ctx, constant.ContextKeyChannelMultiKeyIndex)
	}

	isLocalCountTokens := common.GetContextKeyBool(ctx, constant.ContextKeyLocalCountTokens)
	if isLocalCountTokens {
		adminInfo["local_count_tokens"] = isLocalCountTokens
	}

	AppendChannelAffinityAdminInfo(ctx, adminInfo)
	if execPool := strings.TrimSpace(common.GetContextKeyString(ctx, constant.ContextKeyExecPool)); execPool != "" {
		adminInfo["exec_pool"] = execPool
	}

	other["admin_info"] = adminInfo
	appendRequestPath(ctx, relayInfo, other)
	appendRequestConversionChain(relayInfo, other)
	appendFinalRequestFormat(relayInfo, other)
	appendBillingInfo(relayInfo, other)
	appendParamOverrideInfo(relayInfo, other)
	appendStreamStatus(relayInfo, other)
	AppendResponsesStreamEvidence(ctx, other)
	AppendRetryDiagnostics(relayInfo, other)
	return other
}

func appendParamOverrideInfo(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil || len(relayInfo.ParamOverrideAudit) == 0 {
		return
	}
	other["po"] = relayInfo.ParamOverrideAudit
}

func appendStreamStatus(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil || !relayInfo.IsStream || relayInfo.StreamStatus == nil {
		return
	}
	ss := relayInfo.StreamStatus
	status := "ok"
	if ss.EndReason == relaycommon.StreamEndReasonClientGone && !ss.HasErrors() {
		status = "client_gone"
	} else if !ss.IsNormalEnd() || ss.HasErrors() {
		status = "error"
	}
	streamInfo := map[string]interface{}{
		"status":     status,
		"end_reason": string(ss.EndReason),
	}
	if ss.EndError != nil {
		streamInfo["end_error"] = ss.EndError.Error()
	}
	if ss.ReceivedChunks > 0 {
		streamInfo["received_chunks"] = ss.ReceivedChunks
	}
	if !ss.FirstChunkAt.IsZero() {
		streamInfo["first_chunk_at"] = ss.FirstChunkAt.UnixMilli()
	}
	if !ss.LastChunkAt.IsZero() {
		streamInfo["last_chunk_at"] = ss.LastChunkAt.UnixMilli()
	}
	if !ss.CompletedAt.IsZero() {
		streamInfo["completed_at"] = ss.CompletedAt.UnixMilli()
	}
	if ss.StreamingTimeout > 0 {
		streamInfo["streaming_timeout_ms"] = ss.StreamingTimeout.Milliseconds()
	}
	streamInfo["ping_enabled"] = ss.PingEnabled
	if ss.PingEnabled && ss.PingInterval > 0 {
		streamInfo["ping_interval_ms"] = ss.PingInterval.Milliseconds()
	}
	if ss.ErrorCount > 0 {
		streamInfo["error_count"] = ss.ErrorCount
		messages := make([]string, 0, len(ss.Errors))
		for _, e := range ss.Errors {
			messages = append(messages, e.Message)
		}
		streamInfo["errors"] = messages
	}
	other["stream_status"] = streamInfo
}

func AppendResponsesStreamEvidence(ctx *gin.Context, other map[string]interface{}) {
	if other == nil || ctx == nil {
		return
	}
	if compaction, ok := ctx.Get(relaycommon.ResponsesCompactionEvidenceKey); ok && compaction != nil {
		other["responses_compaction"] = compaction
	}
	evidence, ok := GetResponsesStreamEvidence(ctx)
	if !ok {
		return
	}
	fields := evidence.ToLogFields()
	if len(fields) == 0 {
		return
	}
	other["responses_stream_evidence"] = fields
}

func AppendCodexResponsesWebSocketLogFields(ctx *gin.Context, other map[string]interface{}) {
	if ctx == nil || other == nil {
		return
	}
	value, ok := ctx.Get(codexResponsesWebSocketLogFieldsContextKey)
	if !ok {
		return
	}
	fields, ok := value.(map[string]interface{})
	if !ok || len(fields) == 0 {
		return
	}
	cleaned := make(map[string]interface{}, len(fields))
	for key, value := range fields {
		if strings.TrimSpace(key) == "" || value == nil {
			continue
		}
		cleaned[key] = value
	}
	if len(cleaned) > 0 {
		other["codex_responses_websocket"] = cleaned
	}
}

func AppendRetryDiagnostics(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil || relayInfo.LastError == nil {
		return
	}
	fields := retryPrimaryCauseLogFields(relayInfo.LastError, relayInfo.RetryIndex)
	if len(fields) == 0 {
		return
	}
	other["retry_diagnostics"] = fields
}

func appendBillingInfo(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil {
		return
	}
	// billing_source: "wallet" / "subscription" / "composite"
	billingSource := relayInfo.BillingSource
	if billingSource == "" {
		billingSource = BillingSourceWallet
	}
	other["billing_source"] = billingSource
	other["billing_observed"] = true
	if relayInfo.TeamID > 0 {
		other["team_id"] = relayInfo.TeamID
		if relayInfo.TeamPublicID != "" {
			other["team_public_id"] = relayInfo.TeamPublicID
		}
	}
	if relayInfo.BillingShortfallQuota > 0 {
		other["billing_shortfall_quota"] = relayInfo.BillingShortfallQuota
	}
	if relayInfo.UserSetting.BillingPreference != "" {
		other["billing_preference"] = relayInfo.UserSetting.BillingPreference
	}
	if relayInfo.CursorPreConsumeEstimateVersion != "" {
		other["cursor_preconsume_estimate_version"] = relayInfo.CursorPreConsumeEstimateVersion
		other["cursor_preconsume_base_quota"] = relayInfo.CursorPreConsumeBaseQuota
		other["cursor_preconsume_estimated_quota"] = relayInfo.CursorPreConsumeEstimatedQuota
		other["cursor_preconsume_multiplier"] = relayInfo.CursorPreConsumeMultiplier
		if relayInfo.CursorPreConsumeMinimumEquivalentTokens > 0 {
			other["cursor_preconsume_minimum_equivalent_tokens"] = relayInfo.CursorPreConsumeMinimumEquivalentTokens
		}
	}

	walletDeducted := relayInfo.WalletPreConsumed + relayInfo.WalletPostDelta
	if relayInfo.WalletPreConsumed == 0 && (billingSource == BillingSourceWallet || billingSource == BillingSourceTeam) && relayInfo.FinalPreConsumedQuota > 0 {
		walletDeducted = int64(relayInfo.FinalPreConsumedQuota) + relayInfo.WalletPostDelta
	}
	if walletDeducted < 0 {
		walletDeducted = 0
	}

	if billingSource == BillingSourceTeam {
		other["subscription_consumed"] = 0
		other["wallet_quota_deducted"] = 0
		other["team_quota_deducted"] = walletDeducted
		return
	}

	// composite(月卡 fallback): expose both segments so ops/users can see monthly-card vs wallet split.
	if billingSource == BillingSourceComposite {
		other["wallet_pre_consumed"] = relayInfo.WalletPreConsumed
		if relayInfo.WalletPostDelta != 0 {
			other["wallet_post_delta"] = relayInfo.WalletPostDelta
		}
	}
	if billingSource == BillingSourceWallet {
		other["subscription_consumed"] = 0
		other["wallet_quota_deducted"] = walletDeducted
		return
	}
	if billingSource == BillingSourceSubscription || billingSource == BillingSourceComposite {
		if len(relayInfo.SubscriptionAllocations) > 0 {
			allocations := make([]map[string]interface{}, 0, len(relayInfo.SubscriptionAllocations))
			for _, allocation := range relayInfo.SubscriptionAllocations {
				if allocation.PreConsumed == 0 && allocation.SettledAmount == 0 && allocation.AppliedDelta == 0 {
					continue
				}
				entry := map[string]interface{}{
					"subscription_id": allocation.SubscriptionId,
					"period_epoch":    allocation.PeriodEpoch,
					"pre_consumed":    allocation.PreConsumed,
					"settled_amount":  allocation.SettledAmount,
					"applied_delta":   allocation.AppliedDelta,
				}
				if allocation.AbsorbedAmount > 0 {
					entry["absorbed_amount"] = allocation.AbsorbedAmount
				}
				if allocation.AbsorbedReason != "" {
					entry["absorbed_reason"] = allocation.AbsorbedReason
				}
				allocations = append(allocations, entry)
			}
			if len(allocations) > 0 {
				other["subscription_allocations"] = allocations
			}
		}
		if relayInfo.SubscriptionId != 0 {
			other["subscription_id"] = relayInfo.SubscriptionId
		}
		if relayInfo.SubscriptionPreConsumed > 0 {
			other["subscription_pre_consumed"] = relayInfo.SubscriptionPreConsumed
		}
		// post_delta: settlement delta applied after actual usage is known (can be negative for refund)
		if relayInfo.SubscriptionPostDelta != 0 {
			other["subscription_post_delta"] = relayInfo.SubscriptionPostDelta
		}
		if relayInfo.SubscriptionPlanId != 0 {
			other["subscription_plan_id"] = relayInfo.SubscriptionPlanId
		}
		if relayInfo.SubscriptionPlanTitle != "" {
			other["subscription_plan_title"] = relayInfo.SubscriptionPlanTitle
		}
		// Compute "this request" subscription consumed + remaining
		consumed := relayInfo.SubscriptionPreConsumed + relayInfo.SubscriptionPostDelta
		usedFinal := relayInfo.SubscriptionAmountUsedAfterPreConsume + relayInfo.SubscriptionPostDelta
		if consumed < 0 {
			consumed = 0
		}
		if usedFinal < 0 {
			usedFinal = 0
		}
		if relayInfo.SubscriptionAmountTotal > 0 {
			remain := relayInfo.SubscriptionAmountTotal - usedFinal
			if remain < 0 {
				remain = 0
			}
			other["subscription_total"] = relayInfo.SubscriptionAmountTotal
			other["subscription_used"] = usedFinal
			other["subscription_remain"] = remain
		}
		if consumed > 0 {
			other["subscription_consumed"] = consumed
		} else {
			other["subscription_consumed"] = 0
		}
		// Wallet deduction: 0 for a pure subscription request; the net wallet
		// movement (pre-consume + settle delta) for composite.
		if billingSource == BillingSourceComposite {
			other["wallet_quota_deducted"] = walletDeducted
		} else {
			other["wallet_quota_deducted"] = 0
		}
	}
}

func appendRequestConversionChain(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil {
		return
	}
	if len(relayInfo.RequestConversionChain) == 0 {
		return
	}
	chain := make([]string, 0, len(relayInfo.RequestConversionChain))
	for _, f := range relayInfo.RequestConversionChain {
		switch f {
		case types.RelayFormatOpenAI:
			chain = append(chain, "OpenAI Compatible")
		case types.RelayFormatClaude:
			chain = append(chain, "Claude Messages")
		case types.RelayFormatGemini:
			chain = append(chain, "Google Gemini")
		case types.RelayFormatOpenAIResponses:
			chain = append(chain, "OpenAI Responses")
		default:
			chain = append(chain, string(f))
		}
	}
	if len(chain) == 0 {
		return
	}
	other["request_conversion"] = chain
	if relayInfo.ChannelType == constant.ChannelTypeCodex || strings.Contains(strings.ToLower(relayInfo.OriginModelName), "gpt") || strings.Contains(strings.ToLower(relayInfo.OriginModelName), "codex") {
		other["agent_chain"] = map[string]interface{}{
			"channel_type":     relayInfo.ChannelType,
			"api_type":         relayInfo.ApiType,
			"relay_mode":       relayInfo.RelayMode,
			"relay_format":     relayInfo.RelayFormat,
			"final_format":     relayInfo.GetFinalRequestRelayFormat(),
			"request_path":     relayInfo.RequestURLPath,
			"is_stream":        relayInfo.IsStream,
			"disable_ping":     relayInfo.DisablePing,
			"reasoning_effort": relayInfo.ReasoningEffort,
		}
	}
}

func appendFinalRequestFormat(relayInfo *relaycommon.RelayInfo, other map[string]interface{}) {
	if relayInfo == nil || other == nil {
		return
	}
	if relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		// claude indicates the final upstream request format is Claude Messages.
		// Frontend log rendering uses this to keep the original Claude input display.
		other["claude"] = true
	}
}

func GenerateWssOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.RealtimeUsage, modelRatio, groupRatio, completionRatio, audioRatio, audioCompletionRatio, modelPrice, userGroupRatio float64) map[string]interface{} {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, 0, 0.0, modelPrice, userGroupRatio)
	info["ws"] = true
	info["audio_input"] = usage.InputTokenDetails.AudioTokens
	info["audio_output"] = usage.OutputTokenDetails.AudioTokens
	info["text_input"] = usage.InputTokenDetails.TextTokens
	info["text_output"] = usage.OutputTokenDetails.TextTokens
	info["audio_ratio"] = audioRatio
	info["audio_completion_ratio"] = audioCompletionRatio
	return info
}

func GenerateAudioOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, modelRatio, groupRatio, completionRatio, audioRatio, audioCompletionRatio, modelPrice, userGroupRatio float64) map[string]interface{} {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, 0, 0.0, modelPrice, userGroupRatio)
	info["audio"] = true
	info["audio_input"] = usage.PromptTokensDetails.AudioTokens
	info["audio_output"] = usage.CompletionTokenDetails.AudioTokens
	info["text_input"] = usage.PromptTokensDetails.TextTokens
	info["text_output"] = usage.CompletionTokenDetails.TextTokens
	info["audio_ratio"] = audioRatio
	info["audio_completion_ratio"] = audioCompletionRatio
	return info
}

func GenerateClaudeOtherInfo(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, modelRatio, groupRatio, completionRatio float64,
	cacheTokens int, cacheRatio float64,
	cacheCreationTokens int, cacheCreationRatio float64,
	cacheCreationTokens5m int, cacheCreationRatio5m float64,
	cacheCreationTokens1h int, cacheCreationRatio1h float64,
	modelPrice float64, userGroupRatio float64) map[string]interface{} {
	info := GenerateTextOtherInfo(ctx, relayInfo, modelRatio, groupRatio, completionRatio, cacheTokens, cacheRatio, modelPrice, userGroupRatio)
	info["claude"] = true
	info["cache_creation_tokens"] = cacheCreationTokens
	info["cache_creation_ratio"] = cacheCreationRatio
	if cacheCreationTokens5m != 0 {
		info["cache_creation_tokens_5m"] = cacheCreationTokens5m
		info["cache_creation_ratio_5m"] = cacheCreationRatio5m
	}
	if cacheCreationTokens1h != 0 {
		info["cache_creation_tokens_1h"] = cacheCreationTokens1h
		info["cache_creation_ratio_1h"] = cacheCreationRatio1h
	}
	return info
}

func GenerateMjOtherInfo(relayInfo *relaycommon.RelayInfo, priceData types.PriceData) map[string]interface{} {
	other := make(map[string]interface{})
	other["model_price"] = priceData.ModelPrice
	other["group_ratio"] = priceData.GroupRatioInfo.GroupRatio
	if priceData.GroupRatioInfo.HasSpecialRatio {
		other["user_group_ratio"] = priceData.GroupRatioInfo.GroupSpecialRatio
	}
	appendRequestPath(nil, relayInfo, other)
	appendBillingInfo(relayInfo, other)
	return other
}
