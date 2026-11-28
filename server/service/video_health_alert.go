package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

type videoHealthSignal struct {
	kind           string
	level          int
	grace          time.Duration
	immediateLevel int
	// repeat re-sends a signal that stays at its acknowledged level. Without it
	// the first acknowledgement silences every later incident of the same kind.
	repeat time.Duration
}

func videoHealthImpact(count int64) int {
	switch {
	case count >= 20:
		return 3
	case count >= 5:
		return 2
	case count > 0:
		return 1
	default:
		return 0
	}
}

func unresolvedVideoHealthLevel(h model.VideoHealth) int {
	// Wait for delayed acceptance/callbacks before asking an operator to act.
	// Use submission age, not monitor uptime, so restarts cannot reset the wait.
	waitSeconds := int64(10 * 60)
	if deadline := model.VideoReconcileDeadlineSeconds(); deadline > 0 {
		waitSeconds = min(waitSeconds, int64(deadline)/2)
	}
	level := videoHealthImpact(h.UnresolvedSubmissions)
	if h.UnresolvedSubmissions < 5 && h.OldestUnresolvedAgeSeconds < waitSeconds {
		level = 0
	}
	// One stranded submission is already an incident, and its age is what makes
	// it page even when a previous incident of this kind was acknowledged.
	if h.UnresolvedSubmissions > 0 && h.OldestUnresolvedAgeSeconds >= 15*60 {
		level = max(level, 2)
	}
	if h.UnresolvedSubmissions > 0 && h.OldestUnresolvedAgeSeconds >= 86400 {
		level = max(level, 3)
	}
	return level
}

func videoHealthSignals(h model.VideoHealth) []videoHealthSignal {
	poll := 0
	if h.OldestPollOverdueSeconds >= 120 {
		poll = videoHealthImpact(max(h.PollsDue, 1))
	}
	reconcile := unresolvedVideoHealthLevel(h)
	// A task that reached the provider but never finishes holds the same money
	// and has no deadline to expire it, so it escalates too.
	if h.StalledInFlight > 0 {
		reconcile = max(reconcile, 2)
	}
	if h.OldestStalledAgeSeconds >= 86400 {
		reconcile = max(reconcile, 3)
	}
	delivery, deliveryGrace := 0, 2*time.Minute
	if h.OldestSavingAgeSeconds >= model.VideoDeliveryAlertAgeSeconds {
		delivery = 1
	}
	if h.SavingFailed > 0 {
		delivery, deliveryGrace = 1+videoHealthImpact(h.SavingFailed), 0
	}
	// A customer's money is held until this clears, so it keeps reminding while
	// it lasts; the volume signals stay quiet after their first escalation.
	// Reminders belong to the signals that hold a customer's money: an
	// unresolved submission, or a task the provider never closed. A merely
	// long-running generation is neither, so it stays a single notification.
	reconcileRepeat := time.Duration(0)
	if h.UnresolvedSubmissions > 0 || h.StalledInFlight > 0 {
		reconcileRepeat = 30 * time.Minute
	}
	return []videoHealthSignal{
		{"submission_cleanup_pending", videoHealthImpact(h.UnfundedSubmissionBacklog), 2 * time.Minute, 0, 0},
		{"poll_backlog", poll, 2 * time.Minute, 0, 0},
		{"repeated_query_errors", videoHealthImpact(h.PollsWithConsecutiveErrors), 2 * time.Minute, 0, 0},
		{"reconciliation_required", reconcile, 0, 0, reconcileRepeat},
		{"delivery_delayed_or_failed", delivery, deliveryGrace, 2, 0},
		{"billing_log_pending", videoHealthImpact(h.BillingLogBacklog), 5 * time.Minute, 0, 0},
	}
}

func notifyVideoHealth(ctx context.Context, h model.VideoHealth, now time.Time, send func(context.Context, string, string) error) error {
	var claims []model.VideoHealthNoticeClaim
	observeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, signal := range videoHealthSignals(h) {
		claim, err := model.ObserveVideoHealthNotice(observeCtx, model.VideoHealthNoticeObservation{Kind: signal.kind, Level: signal.level, ObservedAt: h.ObservedAt, Grace: signal.grace, ImmediateLevel: signal.immediateLevel, RepeatAfter: signal.repeat}, now.Unix())
		if err != nil {
			return err
		}
		if claim != nil {
			claims = append(claims, *claim)
		}
	}
	if len(claims) == 0 {
		return nil
	}
	title, body := videoHealthNoticeText(h, claims)
	sendCtx, sendCancel := context.WithTimeout(ctx, 5*time.Second)
	err := send(sendCtx, title, body)
	sendCancel()
	delivered := err == nil
	// A timed-out send must not prevent recording its bounded retry delay.
	ackCtx, ackCancel := context.WithTimeout(ctx, 5*time.Second)
	defer ackCancel()
	for _, claim := range claims {
		if ackErr := model.FinishVideoHealthNotice(ackCtx, claim, now.Unix(), delivered); ackErr != nil && err == nil {
			err = ackErr
		}
	}
	return err
}

func videoHealthNoticeText(h model.VideoHealth, claims []model.VideoHealthNoticeClaim) (string, string) {
	title := "BeefAPI 视频告警已恢复"
	var parts []string
	showQueryFailures := false
	for _, c := range claims {
		if c.Level == 0 {
			parts = append(parts, "已恢复："+videoHealthWarningLabels([]string{c.Kind})[0]+"。")
			continue
		}
		title = "BeefAPI 视频需要处理"
		switch c.Kind {
		case "delivery_delayed_or_failed":
			if h.SavingFailed > 0 {
				lines := []string{fmt.Sprintf("视频副本保存失败：%d 条视频已生成，但平台副本尚未保存。", h.SavingFailed)}
				for _, task := range h.SavingFailureExamples {
					reason := "转存未完成（" + task.Reason + "）"
					switch task.Reason {
					case "invalid_source":
						reason = "原视频来源未通过校验（invalid_source）"
					case "source_invalid":
						reason = "原媒体源响应异常或类型不匹配（source_invalid）"
					case "invalid_transfer":
						reason = "转存请求参数或节点协议不匹配（invalid_transfer）"
					case "source_fetch_failed":
						reason = "拉取原媒体源失败（source_fetch_failed）"
					case "cos_put_failed", "cos_stream_failed":
						reason = "写入对象存储失败（" + task.Reason + "）"
					case "transfer_retry":
						reason = "转存重试后仍未保存（transfer_retry）"
					}
					lines = append(lines, fmt.Sprintf("• %s｜渠道 %d｜%s", task.TaskID, task.ChannelID, reason))
				}
				lines = append(lines, "处理：按原任务核对用户是否已取回视频，再恢复原片保存；不要重新生成或重复扣费。")
				parts = append(parts, strings.Join(lines, "\n"))
			} else {
				parts = append(parts, fmt.Sprintf("视频保存持续延迟：保存中 %d 条，最久 %d 秒。请检查转存服务和上游下载。", h.Saving, h.OldestSavingAgeSeconds))
			}
		case "poll_backlog":
			parts = append(parts, fmt.Sprintf("状态查询持续积压：%d 条已到查询时间，最久逾期 %d 秒。请检查上游查询和调度。", h.PollsDue, h.OldestPollOverdueSeconds))
		case "repeated_query_errors":
			showQueryFailures = true
			parts = append(parts, fmt.Sprintf("上游状态查询持续失败：%d 条任务连续失败至少 5 次。请检查渠道可用性。", h.PollsWithConsecutiveErrors))
		case "reconciliation_required":
			if unresolvedVideoHealthLevel(h) > 0 {
				line := fmt.Sprintf("视频受理待核对：%d 条提交尚未确认供应商是否受理。", h.UnresolvedSubmissions)
				if h.OldestUnresolvedAgeSeconds > 0 {
					line += fmt.Sprintf(" 最久已等待 %d 分钟。", h.OldestUnresolvedAgeSeconds/60)
				}
				if model.VideoReconcileDeadlineSeconds() > 0 {
					line += " 超过核对期限仍无供应商回执的会自动全额退款。"
				}
				for _, task := range h.UnresolvedSubmissionExamples {
					line += fmt.Sprintf("\n• %s｜渠道 %d", task.TaskID, task.ChannelID)
				}
				line += "\n处理：打开后台任务列表（/console/task），按任务号核对供应商记录，再恢复或退款；请勿重复生成。"
				parts = append(parts, line)
			}
			if h.StalledInFlight > 0 {
				showQueryFailures = true
				parts = append(parts, fmt.Sprintf("视频长时间未结束：%d 条在途任务已超过 %d 小时（最久 %d 小时）。若含已拿到供应商任务号的任务，请核查供应商侧状态；勿仅按等待时长推断失败。",
					h.StalledInFlight, model.VideoStalledTaskAgeSeconds()/3600, h.OldestStalledAgeSeconds/3600))
			}
		case "submission_cleanup_pending":
			parts = append(parts, fmt.Sprintf("提交记录清理异常：%d 条未创建视频任务、未扣费的提交记录仍未收尾。请检查提交清理服务；无需核对供应商或退款。", h.UnfundedSubmissionBacklog))
		case "billing_log_pending":
			parts = append(parts, fmt.Sprintf("费用记录持续未写入：%d 条。请检查日志库与补记任务，勿再次扣费。", h.BillingLogBacklog))
		}
	}
	if showQueryFailures && len(h.QueryFailureExamples) > 0 {
		lines := []string{"原任务查询异常："}
		for _, task := range h.QueryFailureExamples {
			reason := task.Reason
			if reason == "" {
				reason = "供应商状态查询未成功，请核对原任务。"
			}
			lines = append(lines, fmt.Sprintf("• %s｜渠道 %d｜HTTP %d｜%s｜%s", task.TaskID, task.ChannelID, task.HTTPCode, task.ErrorCode, reason))
		}
		lines = append(lines, "处理：检查供应商账号和查询接口，按原任务号恢复结果；确认任务失败后再退款，请勿重复生成。")
		parts = append(parts, strings.Join(lines, "\n"))
	}
	return title, strings.Join(parts, "\n\n")
}
