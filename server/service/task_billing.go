package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// LogTaskConsumption 记录任务消费日志和统计信息（仅记录，不涉及实际扣费）。
// 实际扣费已由 BillingSession（PreConsumeBilling + SettleBilling）完成。
func LogTaskConsumption(c *gin.Context, info *relaycommon.RelayInfo) {
	tokenName := c.GetString("token_name")
	logContent := fmt.Sprintf("操作 %s", info.Action)
	// 支持任务仅按次计费
	if !ratio_setting.IsTokenBoxVideoRoute(info.UsingGroup, info.OriginModelName) && common.StringsContains(constant.TaskPricePatches, info.OriginModelName) {
		logContent = fmt.Sprintf("%s，按次计费", logContent)
	} else {
		if len(info.PriceData.OtherRatios) > 0 {
			var contents []string
			for key, ra := range info.PriceData.OtherRatios {
				if 1.0 != ra {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, ra))
				}
			}
			if len(contents) > 0 {
				logContent = fmt.Sprintf("%s, 计算参数：%s", logContent, strings.Join(contents, ", "))
			}
		}
	}
	other := make(map[string]interface{})
	other["is_task"] = true
	if details, ok := c.Get("video_second_billing"); ok {
		other["video_second_billing"] = details
	}
	other["request_path"] = c.Request.URL.Path
	other["model_price"] = info.PriceData.ModelPrice
	if info.PriceData.ModelRatio > 0 {
		other["model_ratio"] = info.PriceData.ModelRatio
	}
	other["group_ratio"] = info.PriceData.GroupRatioInfo.GroupRatio
	if info.PriceData.GroupRatioInfo.HasSpecialRatio {
		other["user_group_ratio"] = info.PriceData.GroupRatioInfo.GroupSpecialRatio
	}
	if info.IsModelMapped {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = info.UpstreamModelName
	}
	if c != nil {
		if execPool := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyExecPool)); execPool != "" {
			adminInfo, _ := other["admin_info"].(map[string]interface{})
			if adminInfo == nil {
				adminInfo = make(map[string]interface{})
			}
			adminInfo["exec_pool"] = execPool
			other["admin_info"] = adminInfo
		}
	}
	appendBillingInfo(info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId,
		ModelName: info.OriginModelName,
		TokenName: tokenName,
		Quota:     info.PriceData.Quota,
		Content:   logContent,
		TokenId:   info.TokenId,
		Group:     info.UsingGroup,
		Other:     other,
	})
	if !isEnterpriseTeamRelay(info) {
		model.UpdateUserUsedQuotaAndRequestCountForMarket(info.UserId, info.WalletMarket, info.PriceData.Quota)
	}
	model.UpdateChannelUsedQuota(info.ChannelId, info.WalletMarket, info.PriceData.Quota)
}

// ---------------------------------------------------------------------------
// 异步任务计费辅助函数
// ---------------------------------------------------------------------------

// taskBillingOther 从 task 的 BillingContext 构建日志 Other 字段。
func taskBillingOther(task *model.Task, logQuota int) map[string]interface{} {
	other := make(map[string]interface{})
	if bc := task.PrivateData.BillingContext; bc != nil {
		if bc.VideoSecondBilling != nil {
			other["video_second_billing"] = bc.VideoSecondBilling
		} else if sb := model.PublicTaskVideoSecondBilling(task); sb != nil {
			other["video_second_billing"] = sb
		}
		other["pricebook_id"] = bc.PricebookID
		other["pricing_version"] = bc.PricingVersion
		other["billing_currency"] = bc.BillingCurrency
		other["model_price"] = bc.ModelPrice
		if bc.ModelRatio > 0 {
			other["model_ratio"] = bc.ModelRatio
		}
		other["group_ratio"] = bc.GroupRatio
		if len(bc.OtherRatios) > 0 {
			for k, v := range bc.OtherRatios {
				other[k] = v
			}
		}
	}
	props := task.Properties
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = props.UpstreamModelName
	}
	appendTaskBillingInfo(task, logQuota, other)
	return other
}

func appendTaskBillingInfo(task *model.Task, logQuota int, other map[string]interface{}) {
	if task == nil || other == nil {
		return
	}
	billingSource := task.PrivateData.BillingSource
	if billingSource == "" {
		billingSource = BillingSourceWallet
	}
	other["billing_source"] = billingSource
	other["billing_observed"] = true
	if task.PrivateData.TeamID > 0 {
		other["team_id"] = task.PrivateData.TeamID
		if task.PrivateData.TeamPublicID != "" {
			other["team_public_id"] = task.PrivateData.TeamPublicID
		}
	}
	if task.PrivateData.SubscriptionId > 0 {
		other["subscription_id"] = task.PrivateData.SubscriptionId
	}
	if task.PrivateData.SubscriptionPreConsumed > 0 {
		other["subscription_pre_consumed"] = task.PrivateData.SubscriptionPreConsumed
	}
	if task.PrivateData.WalletPreConsumed > 0 {
		other["wallet_pre_consumed"] = task.PrivateData.WalletPreConsumed
	}
	if task.PrivateData.BillingShortfallQuota > 0 {
		other["billing_shortfall_quota"] = task.PrivateData.BillingShortfallQuota
	}
	if pool := strings.TrimSpace(task.PrivateData.ExecPool); pool != "" {
		adminInfo, _ := other["admin_info"].(map[string]interface{})
		if adminInfo == nil {
			adminInfo = make(map[string]interface{})
		}
		adminInfo["exec_pool"] = pool
		other["admin_info"] = adminInfo
	}

	if logQuota < 0 {
		logQuota = -logQuota
	}
	switch billingSource {
	case BillingSourceTeam:
		other["subscription_consumed"] = int64(0)
		other["wallet_quota_deducted"] = int64(0)
		other["team_quota_deducted"] = int64(logQuota)
	case BillingSourceSubscription:
		other["subscription_consumed"] = int64(logQuota)
		other["wallet_quota_deducted"] = int64(0)
	case BillingSourceComposite:
		subscriptionConsumed := task.PrivateData.SubscriptionPreConsumed
		if subscriptionConsumed > int64(logQuota) {
			subscriptionConsumed = int64(logQuota)
		}
		walletDeducted := int64(logQuota) - subscriptionConsumed
		if walletDeducted < 0 {
			walletDeducted = 0
		}
		other["subscription_consumed"] = subscriptionConsumed
		other["wallet_quota_deducted"] = walletDeducted
	default:
		other["subscription_consumed"] = int64(0)
		other["wallet_quota_deducted"] = int64(logQuota)
	}
}

// taskModelName 从 BillingContext 或 Properties 中获取模型名称。
func taskModelName(task *model.Task) string {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		return bc.OriginModelName
	}
	return task.Properties.OriginModelName
}

// FinalizeTaskBilling owns the task terminal CAS and financial changes. Logs
// and usage statistics are projections emitted only after that transaction
// commits; failures are returned to the worker instead of reporting a refund.
func FinalizeTaskBilling(ctx context.Context, task *model.Task, fromStatus model.TaskStatus, actualQuota int, reason string) (bool, error) {
	if task == nil {
		return false, fmt.Errorf("task is nil")
	}
	refund := task.Status == model.TaskStatusFailure
	result, err := model.CompleteTaskBillingContext(ctx, task, fromStatus, actualQuota, refund)
	if err != nil {
		return false, err
	}
	RecordTaskBillingCommit(ctx, task, result, reason)
	if result.Won {
		// One position of a batch never releases media its siblings still read.
		ReleaseTaskReferenceVideos(ctx, task)
	}
	return result.Won, nil
}

// RecordTaskBillingCommit projects an already committed transition. Callers
// joining artifact/idempotency transactions must not invoke it before commit.
func RecordTaskBillingCommit(ctx context.Context, task *model.Task, result model.TaskBillingResult, reason string) {
	refund := task.Status == model.TaskStatusFailure
	if !result.Won {
		return
	}
	if task.Platform == constant.TaskPlatformSyncImage && task.PrivateData.ImageRecovery != nil {
		if err := PublishSyncImageBillingLog(ctx, task); err != nil {
			common.SysLog("sync_image_billing_log_pending")
		}
		return
	}
	if task.PrivateData.VideoSubmissionID != "" {
		if err := PublishVideoSubmissionLogs(ctx, task.PrivateData.VideoSubmissionID); err != nil {
			common.SysLog("video_terminal_log_pending")
		}
		return
	}
	initialUsage := !refund && (task.Platform == constant.TaskPlatformGptImage || task.Platform == constant.TaskPlatformPresentation)
	usageQuota := int(result.AppliedDelta)
	if initialUsage {
		usageQuota = task.Quota
	}
	regularTask := task.Platform != constant.TaskPlatformGptImage && task.Platform != constant.TaskPlatformPresentation
	if (!refund && usageQuota > 0) || (regularTask && usageQuota < 0) {
		count := 0
		if initialUsage {
			count = 1
		}
		if task.PrivateData.BillingSource != BillingSourceTeam && task.PrivateData.TeamID <= 0 {
			model.UpdateUserUsedQuotaAndRequestCountDeltaForMarket(task.UserId, result.Market, usageQuota, count)
		}
		model.UpdateChannelUsedQuota(task.ChannelId, result.Market, usageQuota)
	}
	if regularTask && result.AppliedDelta != 0 && common.DataExportEnabled {
		username, _ := model.GetUsernameById(task.UserId, false)
		model.LogTaskQuotaAdjustment(task.UserId, username, taskModelName(task), int(result.AppliedDelta), task.SubmitTime, result.Market)
	}
	logQuota := int(result.AppliedDelta)
	logType := model.LogTypeConsume
	if result.Delta < 0 {
		logType = model.LogTypeRefund
	}
	if logQuota < 0 {
		logQuota = -logQuota
	}
	if result.Delta == 0 {
		return
	}

	other := taskBillingOther(task, logQuota)
	other["task_id"] = task.TaskID
	other["reason"] = reason
	other["pre_consumed_quota"] = result.BeforeQuota
	other["actual_quota"] = task.Quota
	if regularTask && result.AppliedDelta < 0 {
		other["usage_statistics_adjusted"] = true
	}
	var usage struct {
		Usage struct {
			Total      int `json:"total_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if common.Unmarshal(task.Data, &usage) == nil {
		tokens := usage.Usage.Total
		if tokens == 0 {
			tokens = usage.Usage.Completion
		}
		if tokens > 0 {
			other["actual_total_tokens"] = tokens
		}
	}
	other["funding_applied_delta"] = result.AppliedDelta
	other["billing_requested_delta"] = result.Delta
	other["billing_shortfall_quota"] = task.PrivateData.BillingShortfallQuota
	other["funding_request_id"] = task.PrivateData.FundingRequestID
	if task.PrivateData.SubscriptionPeriodEpoch != nil {
		other["subscription_period_epoch"] = *task.PrivateData.SubscriptionPeriodEpoch
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: task.UserId, LogType: logType, Content: reason,
		ChannelId: task.ChannelId, ModelName: taskModelName(task), Quota: logQuota,
		TokenId: task.PrivateData.TokenId, Group: task.Group, Other: other,
		Market: result.Market, RequestID: task.PrivateData.FundingRequestID,
	})
	return
}

// RefundTaskQuota remains the compatibility entrypoint for existing task
// callers. New workers pass their pre-transition status to FinalizeTaskBilling.
func RefundTaskQuota(ctx context.Context, task *model.Task, reason string) error {
	if task == nil {
		return fmt.Errorf("task is nil")
	}
	if task.Quota == 0 {
		return nil
	}
	fromStatus := task.Status
	previous := *task
	task.Status = model.TaskStatusFailure
	task.Progress = "100%"
	_, err := FinalizeTaskBilling(ctx, task, fromStatus, 0, reason)
	if err != nil {
		*task = previous
	}
	return err
}

func RecalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason string) error {
	if task == nil {
		return fmt.Errorf("task is nil")
	}
	if actualQuota <= 0 {
		return nil
	}
	fromStatus := task.Status
	previous := *task
	task.Status = model.TaskStatusSuccess
	task.Progress = "100%"
	_, err := FinalizeTaskBilling(ctx, task, fromStatus, actualQuota, reason)
	if err != nil {
		*task = previous
	}
	return err
}

// RecalculateTaskQuotaByTokens 根据实际 token 消耗重新计费（异步差额结算）。
// 当任务成功且返回了 totalTokens 时，根据模型倍率和分组倍率重新计算实际扣费额度，
// 与预扣费的差额进行补扣或退还。支持钱包和订阅计费来源。
func taskQuotaByTokens(task *model.Task, totalTokens int) (int, string) {
	if totalTokens <= 0 {
		return task.Quota, ""
	}

	// Polling must use the price captured at submission, including the
	// market's group factor. Looking up today's global maps can reprice an
	// already accepted task or apply domestic rates to a USD wallet.
	bc := task.PrivateData.BillingContext
	effectiveRatio, otherMultiplier, ok := model.TaskTokenEffectiveRatio(bc)
	if !ok {
		return task.Quota, ""
	}
	modelRatio := bc.ModelRatio
	finalGroupRatio := bc.GroupRatio

	// 计算实际应扣费额度: totalTokens * modelRatio * groupRatio * otherMultiplier
	actualQuota := common.QuotaFromFloat(float64(totalTokens) * effectiveRatio)

	reason := fmt.Sprintf("token重算：tokens=%d, modelRatio=%.2f, groupRatio=%.2f, otherMultiplier=%.4f", totalTokens, modelRatio, finalGroupRatio, otherMultiplier)
	return actualQuota, reason
}

func mergeTaskVideoSecondBilling(task *model.Task, receipt map[string]any, actualQuota int) {
	if task == nil || task.PrivateData.BillingContext == nil || len(receipt) == 0 {
		return
	}
	if actualQuota > 0 {
		model.AttachSettledAmount(receipt, actualQuota)
	}
	bcCopy := *task.PrivateData.BillingContext
	merged := make(map[string]any, len(bcCopy.VideoSecondBilling)+len(receipt))
	for k, v := range bcCopy.VideoSecondBilling {
		merged[k] = v
	}
	for k, v := range receipt {
		merged[k] = v
	}
	bcCopy.VideoSecondBilling = merged
	task.PrivateData.BillingContext = &bcCopy
}

func attachVideoTokenBilling(task *model.Task, result *relaycommon.TaskInfo, actualQuota int) {
	if task == nil || result == nil || result.TotalTokens <= 0 || task.PrivateData.BillingContext == nil {
		return
	}
	if !model.IsVideoTaskPlatform(task.Platform) || task.Platform == constant.TaskPlatformManagedAudio || task.Platform == constant.TaskPlatformArkSeedAudio {
		return
	}
	receipt := model.BuildVideoTokenBilling(
		task.PrivateData.BillingContext,
		task.PrivateData.WalletMarket,
		result.BillingResolution,
		result.TotalTokens,
		result.BillableOutputSeconds,
		result.BillableInputSeconds,
	)
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}

func RecalculateTaskQuotaByTokens(ctx context.Context, task *model.Task, totalTokens int) error {
	quota, reason := taskQuotaByTokens(task, totalTokens)
	if reason == "" {
		return nil
	}
	return RecalculateTaskQuota(ctx, task, quota, reason)
}
