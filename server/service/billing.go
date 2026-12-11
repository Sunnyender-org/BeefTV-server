package service

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const failedRelayEstimateReason = "terminal_usage_unavailable_after_semantic_output"

type failedRelayBillingRecorder interface {
	RecordObservedSettlement(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage)
	RecordEstimatedSettlement(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, quota int)
}

type modelFailedRelayBillingRecorder struct{}

func (modelFailedRelayBillingRecorder) RecordObservedSettlement(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	PostTextConsumeQuota(ctx, info, usage, []string{"请求未完成，按已返回的用量结算"})
}

func (modelFailedRelayBillingRecorder) RecordEstimatedSettlement(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, quota int) {
	channelID := relayChannelID(relayInfo)
	if !isEnterpriseTeamRelay(relayInfo) {
		model.UpdateUserUsedQuotaAndRequestCountForMarket(relayInfo.UserId, relayInfo.WalletMarket, quota)
	}
	model.UpdateChannelUsedQuota(channelID, relayInfo.WalletMarket, quota)

	other := map[string]interface{}{
		"usage_estimated":       true,
		"usage_estimate_reason": failedRelayEstimateReason,
		"terminal_usage_seen":   false,
	}
	appendBillingInfo(relayInfo, other)
	appendRequestPath(ctx, relayInfo, other)
	AttachAdminMetadataToOther(ctx, other)

	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:      channelID,
		ModelName:      relayInfo.OriginModelName,
		TokenName:      ctx.GetString("token_name"),
		Quota:          quota,
		Content:        "上游已产生有效输出但未返回终态 usage，按请求预估额度结算",
		TokenId:        relayInfo.TokenId,
		UseTimeSeconds: int(time.Since(relayInfo.StartTime).Seconds()),
		IsStream:       relayInfo.IsStream,
		Group:          relayInfo.UsingGroup,
		Other:          other,
	})
}

func relayChannelID(relayInfo *relaycommon.RelayInfo) int {
	if relayInfo == nil || relayInfo.ChannelMeta == nil {
		return 0
	}
	return relayInfo.ChannelId
}

const (
	BillingSourceWallet       = "wallet"
	BillingSourceSubscription = "subscription"
	// BillingSourceComposite means the request was billed from BOTH the subscription (monthly-card)
	// bucket and the wallet bucket: the subscription segment is consumed first, the wallet covers
	// the overflow. Only set when both segments are non-zero; pure single-bucket requests keep
	// reporting "wallet" / "subscription" for backward compatibility.
	BillingSourceComposite = "composite"
	// BillingSourceTeam means the request was strictly billed from a BeefTV team shared pool
	// on beeftv.cn (enterprise market) and never falls back to the caller's personal wallet.
	BillingSourceTeam = "team"
)

func isEnterpriseTeamRelay(relayInfo *relaycommon.RelayInfo) bool {
	return relayInfo != nil &&
		relayInfo.WalletMarket == model.WalletMarketEnterprise &&
		relayInfo.TeamID > 0
}

func hasSubscriptionBillingAttribution(relayInfo *relaycommon.RelayInfo) bool {
	return relayInfo != nil &&
		(relayInfo.SubscriptionId != 0 || len(relayInfo.SubscriptionAllocations) > 0)
}

// PreConsumeBilling 根据用户计费偏好创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	session, apiErr := NewBillingSession(c, relayInfo, preConsumedQuota)
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	return nil
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	if relayInfo.Billing != nil {
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		delta := actualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后补扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后返还扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(-delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费与实际消耗一致，无需调整：%s（按次计费）",
				logger.FormatQuota(actualQuota),
			))
		}

		if err := relayInfo.Billing.Settle(actualQuota); err != nil {
			return err
		}

		if actualQuota != 0 {
			PublishQuotaSettlementAlert(buildRelaySettlementAlertEvent(relayInfo, actualQuota))
		}
		return nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := actualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta != 0 {
		return PostConsumeQuota(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true)
	}
	if actualQuota > 0 {
		PublishQuotaSettlementAlert(buildRelaySettlementAlertEvent(relayInfo, actualQuota))
	}
	return nil
}

func buildRelaySettlementAlertEvent(relayInfo *relaycommon.RelayInfo, actualQuota int) model.QuotaSettlementEvent {
	if relayInfo == nil {
		return model.QuotaSettlementEvent{}
	}
	settingCopy := relayInfo.UserSetting
	source := relayInfo.BillingSource
	if source == "" {
		source = BillingSourceWallet
	}

	isPooled := false
	if bs, ok := relayInfo.Billing.(*BillingSession); ok && bs != nil {
		if _, pooled := bs.funding.(*PooledFunding); pooled {
			isPooled = true
		}
	}

	var walletAfter *int
	if isPooled {
		after := relayInfo.UserQuota
		walletAfter = &after
	} else if relayInfo.UserQuota > 0 && source != BillingSourceSubscription && source != BillingSourceTeam {
		walletConsumed := relayInfo.WalletPreConsumed + relayInfo.WalletPostDelta
		if walletConsumed == 0 && source == BillingSourceWallet && actualQuota > 0 {
			walletConsumed = int64(actualQuota)
		}
		after := relayInfo.UserQuota - int(walletConsumed)
		walletAfter = &after
	}

	var subSnapshot *model.SubscriptionSettlementSnapshot
	if hasSubscriptionBillingAttribution(relayInfo) && relayInfo.SubscriptionAmountTotal > 0 {
		usedAfter := relayInfo.SubscriptionAmountUsedAfterPreConsume
		if !isPooled {
			usedAfter += relayInfo.SubscriptionPostDelta
		}
		subConsumed := relayInfo.SubscriptionPreConsumed + relayInfo.SubscriptionPostDelta
		if subConsumed > 0 {
			subID := relayInfo.SubscriptionId
			if bs, ok := relayInfo.Billing.(*BillingSession); ok && bs != nil {
				if pf, pooled := bs.funding.(*PooledFunding); pooled && pf.alertAnchorSubId > 0 {
					subID = pf.alertAnchorSubId
				}
			}
			if subID <= 0 {
				for _, alloc := range relayInfo.SubscriptionAllocations {
					if alloc.SubscriptionId > subID {
						subID = alloc.SubscriptionId
					}
				}
			}
			subSnapshot = &model.SubscriptionSettlementSnapshot{
				SubscriptionID: subID,
				Pooled:         isPooled,
				AmountTotal:    relayInfo.SubscriptionAmountTotal,
				UsedAfter:      usedAfter,
				Consumed:       subConsumed,
			}
		}
	}

	return model.QuotaSettlementEvent{
		UserID:        relayInfo.UserId,
		UserEmail:     relayInfo.UserEmail,
		UserSetting:   &settingCopy,
		Market:        relayInfo.WalletMarket,
		SiteBrand:     relayInfo.SiteBrand,
		BillingSource: source,
		WalletAfter:   walletAfter,
		Subscription:  subSnapshot,
	}
}

// FinalizeFailedRelayBilling prevents a billable request from becoming free
// when the upstream has already emitted semantic output but its terminal usage
// event cannot be recovered. It returns true when the failure has been claimed
// by this policy, in which case callers must not refund the billing session.
// Relays that do not opt into terminal draining, and failures before semantic
// output, preserve the existing refund behavior.
func FinalizeFailedRelayBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) bool {
	return finalizeFailedRelayBilling(ctx, relayInfo, modelFailedRelayBillingRecorder{})
}

func finalizeFailedRelayBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, recorder failedRelayBillingRecorder) bool {
	if relayInfo == nil || relayInfo.Billing == nil {
		return false
	}
	if refunded, ok := relayInfo.Billing.(interface{ IsRefunded() bool }); ok && refunded.IsRefunded() {
		return true
	}
	if !relayInfo.ContinueUpstreamAfterClientDisconnect ||
		!relayInfo.HasUpstreamSemanticOutput() {
		return false
	}
	if relayInfo.Billing.IsSettled() {
		return true
	}
	if !relayInfo.TryBeginFailedBillingFinalization() {
		return true
	}
	if relayInfo.FailedUsage != nil {
		recorder.RecordObservedSettlement(ctx, relayInfo, relayInfo.FailedUsage)
		return true
	}
	if relayInfo.IsBillingDeferredUntilTerminalUsage() {
		if err := SettleBilling(ctx, relayInfo, 0); err != nil {
			logger.LogError(ctx, fmt.Sprintf(
				"failed to defer billing after interrupted tool turn: userId=%d, channelId=%d, model=%s, error=%s",
				relayInfo.UserId, relayChannelID(relayInfo), relayInfo.OriginModelName, err.Error(),
			))
			return true
		}
		logger.LogInfo(ctx, fmt.Sprintf(
			"deferred billing after interrupted tool turn: userId=%d, channelId=%d, model=%s",
			relayInfo.UserId, relayChannelID(relayInfo), relayInfo.OriginModelName,
		))
		return true
	}

	estimatedQuota := relayInfo.PriceData.QuotaToPreConsume
	if relayInfo.FinalPreConsumedQuota > estimatedQuota {
		estimatedQuota = relayInfo.FinalPreConsumedQuota
	}
	if preConsumed := relayInfo.Billing.GetPreConsumedQuota(); preConsumed > estimatedQuota {
		estimatedQuota = preConsumed
	}
	if estimatedQuota < 0 {
		estimatedQuota = 0
	}

	if err := SettleBilling(ctx, relayInfo, estimatedQuota); err != nil {
		logger.LogError(ctx, fmt.Sprintf(
			"failed to commit estimated quota after semantic relay failure: userId=%d, channelId=%d, model=%s, quota=%d, error=%s",
			relayInfo.UserId, relayChannelID(relayInfo), relayInfo.OriginModelName, estimatedQuota, err.Error(),
		))
		return true
	}

	recorder.RecordEstimatedSettlement(ctx, relayInfo, estimatedQuota)
	logger.LogInfo(ctx, fmt.Sprintf(
		"committed estimated quota after semantic relay failure: userId=%d, channelId=%d, model=%s, quota=%d",
		relayInfo.UserId, relayChannelID(relayInfo), relayInfo.OriginModelName, estimatedQuota,
	))
	return true
}
