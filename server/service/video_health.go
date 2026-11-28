package service

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Thresholds are operational warnings, not a customer SLA. Delivery and task
// time are separate so a provider backlog is not mistaken for a CF failure.
func VideoHealthWarnings(h model.VideoHealth) []string {
	var warnings []string
	for _, signal := range videoHealthSignals(h) {
		if signal.level > 0 {
			warnings = append(warnings, signal.kind)
		}
	}
	return warnings
}

func RunVideoHealthMonitor(ctx context.Context) {
	ticker := time.NewTimer(0)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			ticker.Reset(time.Minute)
			// Unfunded cleanup may wait for admission/funding. Its timeout must
			// not consume or abort the existing task recovery budget.
			cleanupCtx, cleanupCancel := context.WithTimeout(ctx, 5*time.Second)
			closed, cleanupErr := model.CloseStaleUnfundedVideoSubmissions(cleanupCtx, now.Add(-10*time.Minute).Unix())
			cleanupCancel()
			if cleanupErr != nil {
				common.SysLog("video_submission_unfunded_cleanup_failed")
			} else if closed > 0 {
				common.SysLog(fmt.Sprintf("video_submission_unfunded_closed count=%d", closed))
			}
			pruneCtx, pruneCancel := context.WithTimeout(ctx, 5*time.Second)
			pruned, pruneErr := model.PruneTerminalVideoSubmitPlanPayloads(pruneCtx, now.Add(-model.VideoSubmitPlanPayloadRetention).Unix(), 200)
			pruneCancel()
			if pruneErr != nil {
				common.SysLog("video_submit_plan_payload_prune_failed")
			} else if pruned > 0 {
				common.SysLog(fmt.Sprintf("video_submit_plan_payload_pruned count=%d", pruned))
			}
			readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := RecoverVideoSubmissions(readCtx); err != nil {
				common.SysLog("video_submission_recovery_failed")
			}
			// Expire what can never be reconciled before reading health, so the
			// metric and the alert describe the state after the sweep.
			sweepCtx, sweepCancel := context.WithTimeout(ctx, 30*time.Second)
			if err := ResolveUnconfirmedVideoSubmissions(sweepCtx); err != nil {
				common.SysLog("video_reconcile_deadline_failed")
			}
			sweepCancel()
			h, err := model.ReadVideoHealth(readCtx, now)
			cancel()
			if err != nil {
				common.SysLog("video_health_read_failed")
				continue
			}
			b, _ := common.Marshal(map[string]any{"health": h, "poll_metrics": VideoPollMetricSnapshot(now)})
			common.SysLog("video_health " + string(b))
			if common.GetEnvOrDefaultBool("VIDEO_HEALTH_NOTIFY_ENABLED", false) {
				if err := notifyVideoHealth(ctx, h, time.Now(), SendVideoHealthNotice); err != nil {
					common.SysLog("video_health_notice_failed")
				}
			}
		}
	}
}

func StartVideoHealthMonitor() func() {
	// The same predicate gates every customer-facing refund deadline, so the
	// monitor and the promise cannot drift apart.
	if !model.VideoReconcileSweepEnabled() {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); RunVideoHealthMonitor(ctx) }()
	return func() { cancel(); <-done }
}

func videoHealthWarningLabels(codes []string) []string {
	labels := map[string]string{"submission_cleanup_pending": "提交记录清理异常", "poll_backlog": "状态查询积压", "repeated_query_errors": "上游状态连续查询失败", "reconciliation_required": "任务需要核对", "delivery_delayed_or_failed": "视频保存延迟或失败", "billing_log_pending": "费用记录尚未写入"}
	result := make([]string, 0, len(codes))
	for _, code := range codes {
		result = append(result, labels[code])
	}
	return result
}
