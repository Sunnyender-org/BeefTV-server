package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// writeVideoSubmissionLog reuses the unique BillingKey in the existing log
// database. A response loss between log insertion and acknowledgment can be
// retried without more money movement or duplicate history; no second financial
// ledger is introduced.
func writeVideoSubmissionLog(row *model.VideoSubmission, task *model.Task, key, content string, kind, quota int) error {
	if constant.Is3DTaskPlatform(task.Platform) {
		content = strings.Replace(content, "视频任务", "3D生成任务", 1)
	} else if constant.IsMediaUpscalePlatform(task.Platform) {
		content = strings.Replace(content, "视频任务", "超分任务", 1)
	} else if task.Platform == constant.TaskPlatformMPSSubtitleErase {
		label := "去字幕任务"
		switch taskModelName(task) {
		case "video-watermark-erase":
			label = "去水印任务"
		case "video-privacy-protect":
			label = "隐私保护任务"
		}
		content = strings.Replace(content, "视频任务", label, 1)
	}
	other := taskBillingOther(task, quota)
	if bc := task.PrivateData.BillingContext; bc != nil && bc.VideoSecondBilling != nil {
		switch bc.VideoSecondBilling["billing_mode"] {
		case "fal_invoice":
			content += "（按供应商账单计费）"
		case "video_tokens":
			content += "（按 Token 计费）"
		case TokenHub3DBillingMode:
			content += "（按积分计费）"
		case ArkSeed3DBillingMode:
			content += "（按 Token 计费）"
		case TokenHubPrevisBillingMode:
			content += "（按 Token 与渲染计费）"
		case SelfHostedUpscaleBillingMode:
			if bc.VideoSecondBilling["media_type"] == "image" {
				content += "（按张计费）"
			} else {
				content += "（按秒计费）"
			}
		default:
			content += "（按秒计费）"
		}
	}
	other["task_id"] = task.TaskID
	other["funding_request_id"] = task.PrivateData.FundingRequestID
	other["video_submission"] = true
	other["is_task"] = true
	return model.RecordTaskBillingLogOnce(model.RecordTaskBillingLogParams{
		UserId: task.UserId, LogType: kind, Content: content,
		ChannelId: task.ChannelId, ModelName: taskModelName(task), Quota: quota,
		TokenId: task.PrivateData.TokenId, Group: task.Group, Other: other,
		Market: row.Market, RequestID: row.RequestID, SubmittedAt: task.SubmitTime,
	}, key+task.TaskID)
}

// PublishVideoSubmissionLogs publishes whatever a submission still owes its log
// history. A batch publishes per item so one item's receipt can never stand in
// for another's; a single-video submission keeps its original one-task path.
func PublishVideoSubmissionLogs(ctx context.Context, submissionID string) error {
	var row model.VideoSubmission
	if err := model.DB.WithContext(ctx).First(&row, "id = ?", submissionID).Error; err != nil {
		return err
	}
	if row.TaskID == 0 {
		return nil
	}
	if _, items, err := model.GetVideoBatchBySubmission(ctx, submissionID); err == nil && len(items) > 0 {
		return publishVideoBatchLogs(ctx, &row, items)
	}
	var task model.Task
	if err := model.DB.WithContext(ctx).First(&task, row.TaskID).Error; err != nil {
		return err
	}
	version := row.LogVersion
	deliveryRefunded := task.Status == model.TaskStatusFailure &&
		task.PrivateData.BillingState == model.TaskBillingRefunded &&
		task.PrivateData.VideoDeliveryState == "failed"
	if deliveryRefunded {
		version = 4
	} else if (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) && !task.FalUpscaleInvoicePending() {
		version = 3
	}
	if version <= row.PublishedLogVersion {
		return nil
	}
	write := func(key, content string, kind, quota int) error {
		return writeVideoSubmissionLog(&row, &task, key, content, kind, quota)
	}
	if err := write("video-reserve:", "视频任务预扣", model.LogTypeConsume, row.ReservedQuota); err != nil {
		return err
	}
	if row.LogVersion >= 2 && row.AcceptedQuota != row.ReservedQuota {
		delta := row.AcceptedQuota - row.ReservedQuota
		kind := model.LogTypeConsume
		if delta < 0 {
			kind = model.LogTypeRefund
			delta = -delta
		}
		if err := write("video-accept:", "视频任务提交额度调整", kind, delta); err != nil {
			return err
		}
	}
	if version == 3 && task.PrivateData.BillingAppliedDelta != 0 {
		delta := int(task.PrivateData.BillingAppliedDelta)
		kind := model.LogTypeConsume
		if delta < 0 {
			kind = model.LogTypeRefund
			delta = -delta
		}
		if err := write("video-terminal:", "视频任务最终费用调整", kind, delta); err != nil {
			return err
		}
	}
	if version == 4 {
		refundQuota := 0
		if row.PublishedLogVersion >= 3 {
			if task.PrivateData.BillingAppliedDelta < 0 {
				refundQuota = int(-task.PrivateData.BillingAppliedDelta)
			}
		} else if row.LogVersion >= 2 {
			refundQuota = row.AcceptedQuota
		} else {
			refundQuota = row.ReservedQuota
		}
		if refundQuota > 0 {
			if err := write("video-delivery-refund:", "视频任务交付失败退款", model.LogTypeRefund, refundQuota); err != nil {
				return err
			}
		}
	}
	return model.DB.WithContext(ctx).Model(&model.VideoSubmission{}).Where("id = ? AND published_log_version < ?", row.ID, version).Update("published_log_version", version).Error
}

// publishVideoBatchLogs walks the batch items independently. Each item reads its
// own task, writes its own reserve/acceptance/terminal entries and advances only
// its own progress, so a later item is never hidden behind an earlier receipt.
func publishVideoBatchLogs(ctx context.Context, row *model.VideoSubmission, items []model.VideoBatchItem) error {
	for _, item := range items {
		var task model.Task
		if err := model.DB.WithContext(ctx).First(&task, item.TaskID).Error; err != nil {
			return err
		}
		version := 1
		switch {
		case (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) && !task.FalUpscaleInvoicePending():
			version = 3
		case task.Status != model.TaskStatusSubmitting:
			// Acceptance moved the task out of the reserved state.
			version = 2
		}
		if version <= item.PublishedLogVersion {
			continue
		}
		reserved := int(task.PrivateData.OriginalReservedQuota)
		if err := writeVideoSubmissionLog(row, &task, "video-reserve:", "视频任务预扣", model.LogTypeConsume, reserved); err != nil {
			return err
		}
		if version >= 2 && task.Quota != reserved {
			delta, kind := task.Quota-reserved, model.LogTypeConsume
			if delta < 0 {
				kind, delta = model.LogTypeRefund, -delta
			}
			if err := writeVideoSubmissionLog(row, &task, "video-accept:", "视频任务提交额度调整", kind, delta); err != nil {
				return err
			}
		}
		if version == 3 && task.PrivateData.BillingAppliedDelta != 0 {
			delta, kind := int(task.PrivateData.BillingAppliedDelta), model.LogTypeConsume
			if delta < 0 {
				kind, delta = model.LogTypeRefund, -delta
			}
			if err := writeVideoSubmissionLog(row, &task, "video-terminal:", "视频任务最终费用调整", kind, delta); err != nil {
				return err
			}
		}
		if err := model.MarkVideoBatchItemLogPublished(ctx, item.ID, version); err != nil {
			return err
		}
	}
	// The submission-level counter is what the recovery scan reads first. Leaving
	// it behind would keep every finished batch in that scan forever and crowd out
	// the rows that still owe entries.
	var pending int64
	if err := model.DB.WithContext(ctx).Model(&model.VideoBatchItem{}).
		Where("batch_id IN (SELECT id FROM video_batches WHERE submission_id = ?) AND published_log_version < ?", row.ID, 3).
		Count(&pending).Error; err != nil {
		return err
	}
	if pending == 0 {
		return model.DB.WithContext(ctx).Model(&model.VideoSubmission{}).
			Where("id = ? AND published_log_version < ?", row.ID, 3).
			Update("published_log_version", 3).Error
	}
	return nil
}

// RecoverVideoSubmissionLogs walks the submissions that still owe log entries.
// Batch items carry their own progress, so a submission whose primary task looks
// settled can still owe a receipt for a later item; that backlog is found by
// joining the items instead of trusting the submission counter.
func RecoverVideoSubmissionLogs(ctx context.Context) error {
	ids := make([]string, 0, 100)
	seen := make(map[string]bool, 100)
	collect := func(query *gorm.DB) error {
		var rows []string
		if err := query.Limit(100).Find(&rows).Error; err != nil {
			return err
		}
		for _, id := range rows {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		return nil
	}
	terminalSQL, terminalArgs := model.TaskTerminalLogReadySQL("t")
	deliveryRefundSQL, deliveryRefundArgs := model.TaskDeliveryRefundLogReadySQL("t")
	if err := collect(model.DB.WithContext(ctx).Table("video_submissions AS s").
		Joins("JOIN tasks t ON t.id = s.task_id").Select("s.id").
		Where("s.task_id > 0 AND s.log_version > s.published_log_version").
		Order("s.created_at")); err != nil {
		return err
	}
	terminalArgsWithVer := append([]any{3}, terminalArgs...)
	if err := collect(model.DB.WithContext(ctx).Table("video_submissions AS s").
		Joins("JOIN tasks t ON t.id = s.task_id").Select("s.id").
		Where("s.task_id > 0 AND s.published_log_version < ? AND "+terminalSQL, terminalArgsWithVer...).
		Order("s.created_at")); err != nil {
		return err
	}
	deliveryArgsWithVer := append([]any{4}, deliveryRefundArgs...)
	if err := collect(model.DB.WithContext(ctx).Table("tasks AS t").
		Joins("JOIN video_submissions s ON s.task_id = t.id").Select("s.id").
		Where("s.task_id > 0 AND s.published_log_version < ? AND "+deliveryRefundSQL, deliveryArgsWithVer...).
		Order("s.created_at")); err != nil {
		return err
	}
	batchArgs := append(append([]any{3}, terminalArgs...))
	if err := collect(model.DB.WithContext(ctx).Table("video_submissions AS s").
		Joins("JOIN video_batches b ON b.submission_id = s.id").
		Joins("JOIN video_batch_items i ON i.batch_id = b.id").
		Joins("JOIN tasks t ON t.id = i.task_id").
		Where("i.published_log_version < ? AND "+terminalSQL, batchArgs...).
		Distinct("s.id")); err != nil {
		return err
	}
	for _, id := range ids {
		if err := PublishVideoSubmissionLogs(ctx, id); err != nil {
			return fmt.Errorf("video submission log recovery: %w", err)
		}
	}
	return nil
}
