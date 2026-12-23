package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Billing-key ranges are the btree-sargable form of a `prefix:` match.
// `LIKE 'video-reserve:%'` is not indexable on PostgreSQL without a
// varchar_pattern_ops index; the next ASCII character after ':' is ';'.
const (
	videoAcceptBillingKeyMin         = "video-accept:"
	videoAcceptBillingKeyMax         = "video-accept;"
	videoTerminalBillingKeyMin       = "video-terminal:"
	videoTerminalBillingKeyMax       = "video-terminal;"
	videoDeliveryRefundBillingKeyMin = "video-delivery-refund:"
	videoDeliveryRefundBillingKeyMax = "video-delivery-refund;"
	videoReserveBillingKeyMin        = "video-reserve:"
	videoReserveBillingKeyMax        = "video-reserve;"
)

// Only the console request view folds adjustment rows. The stored journal and
// statistics queries continue to use their original amounts and row identities.
//
// Hide children by typed identity. Do not correlate JSON blobs against the full
// log table: `other LIKE '%"is_task":true%'` cannot use an index.
func excludeTaskAdjustments(tx *gorm.DB) *gorm.DB {
	return excludeTaskAdjustmentsForUser(tx, 0)
}

func excludeTaskAdjustmentsForUser(tx *gorm.DB, userID int) *gorm.DB {
	// Legacy task settlement rows carry task_id plus actual_quota. They are not
	// receipts; projectTaskUsageLogs still reads them after the page is loaded.
	tx = tx.Where(`NOT (logs.type IN ? AND logs.other LIKE ? AND logs.other LIKE ? AND logs.request_id <> '')`,
		[]int{LogTypeConsume, LogTypeRefund}, `%"task_id":%`, `%"actual_quota":%`)
	// Video journals keep reserve / accept / terminal / delivery-refund as separate
	// rows. Only video-reserve:* is a receipt. NULL billing_key must stay visible:
	// SQL inequality on NULL is unknown and would otherwise drop ordinary usage.
	tx = tx.Where(`(logs.billing_key IS NULL OR NOT ((logs.billing_key >= ? AND logs.billing_key < ?) OR (logs.billing_key >= ? AND logs.billing_key < ?) OR (logs.billing_key >= ? AND logs.billing_key < ?)))`,
		videoAcceptBillingKeyMin, videoAcceptBillingKeyMax,
		videoTerminalBillingKeyMin, videoTerminalBillingKeyMax,
		videoDeliveryRefundBillingKeyMin, videoDeliveryRefundBillingKeyMax)
	// Failed submissions also write a same-request error row with empty other.
	// Single-user queries materialize the user's reserve-key set via IN; admin
	// queries use EXISTS so PostgreSQL can hash the reserve-key SubPlan once
	// instead of re-scanning all video-reserve rows per error row.
	// Do not LIKE-scan the log table.
	if userID > 0 {
		return tx.Where(`NOT (logs.type = ? AND logs.user_id = ? AND logs.request_id <> '' AND logs.request_id IN (SELECT reservation.request_id FROM logs AS reservation WHERE reservation.user_id = ? AND reservation.request_id <> '' AND reservation.billing_key >= ? AND reservation.billing_key < ?))`,
			LogTypeError, userID, userID, videoReserveBillingKeyMin, videoReserveBillingKeyMax)
	}
	return tx.Where(`NOT (logs.type = ? AND logs.request_id <> '' AND EXISTS (SELECT 1 FROM logs AS reservation WHERE reservation.request_id = logs.request_id AND reservation.user_id = logs.user_id AND reservation.billing_key >= ? AND reservation.billing_key < ?))`,
		LogTypeError, videoReserveBillingKeyMin, videoReserveBillingKeyMax)
}

func projectTaskUsageLogs(logs []*Log) error {
	return projectTaskUsageLogsWithMode(logs, true)
}

func projectTaskUsageLogsForAdmin(logs []*Log) error {
	return projectTaskUsageLogsWithMode(logs, false)
}

func projectTaskUsageLogsWithMode(logs []*Log, customerFacing bool) error {
	// One bounded batch per page, avoiding one task-table scan per row.
	cast := "CAST(private_data AS TEXT)"
	if common.UsingMySQL {
		cast = "CAST(private_data AS CHAR)"
	}
	clauses := []string{}
	args := []interface{}{}
	for _, log := range logs {
		other, _ := common.StrToMap(log.Other)
		if log.Type != LogTypeConsume || (other["is_task"] != true && other["video_submission"] != true) || log.RequestId == "" {
			continue
		}
		if taskID, ok := other["task_id"].(string); other["video_submission"] == true && ok && taskID != "" {
			// The reserve belongs to the first channel; a journaled face
			// fallback changes the task's channel. Check that history below.
			clauses = append(clauses, "(user_id = ? AND task_id = ?)")
			args = append(args, log.UserId, taskID)
		} else {
			clauses = append(clauses, "(user_id = ? AND channel_id = ? AND "+cast+" LIKE ? ESCAPE '!')")
			args = append(args, log.UserId, log.ChannelId, "%"+escapeLikeLiteral(log.RequestId)+"%")
		}
	}
	if len(clauses) == 0 {
		return nil
	}
	var tasks []Task
	if err := DB.Where(strings.Join(clauses, " OR "), args...).Find(&tasks).Error; err != nil {
		return err
	}

	for _, log := range logs {
		other, err := common.StrToMap(log.Other)
		if err != nil || log.Type != LogTypeConsume || (other["is_task"] != true && other["video_submission"] != true) || log.RequestId == "" {
			continue
		}
		var task *Task
		for i := range tasks {
			candidate := &tasks[i]
			identityMatches := candidate.PrivateData.FundingRequestID == log.RequestId
			// New submission journals carry the public task ID. Some adapters
			// use that ID, rather than the HTTP request ID, for funding.
			if taskID, ok := other["task_id"].(string); other["video_submission"] == true && ok && taskID != "" {
				identityMatches = candidate.TaskID == taskID
			}
			channelMatches := candidate.ChannelId == log.ChannelId
			if other["video_submission"] == true && candidate.PrivateData.VideoSubmissionID != "" && candidate.PrivateData.VideoSubmitAttempt >= 1 && candidate.PrivateData.VideoFaceFallback != nil {
				channelMatches = channelMatches || candidate.PrivateData.VideoFaceFallback.ChannelID == log.ChannelId
			}
			if candidate.UserId == log.UserId && channelMatches && identityMatches && candidate.Group == log.Group && candidate.PrivateData.TokenId == log.TokenId && taskUsageMarket(candidate.PrivateData.WalletMarket) == taskUsageMarket(log.Market) {
				if task != nil {
					task = nil
					break
				} // Ambiguous legacy identity: retain the journal row.
				task = candidate
			}
		}
		if task == nil {
			// A task may have been pruned while its journal is retained. The
			// reservation plus committed adjustments still gives the paid net.
			var adjustments []Log
			query := LOG_DB.Where("user_id = ? AND token_id = ? AND request_id = ? AND market = ?", log.UserId, log.TokenId, log.RequestId, log.Market)
			publicTask, _ := other["task_id"].(string)
			typedReserve := other["video_submission"] == true && publicTask != "" && log.BillingKey != nil && *log.BillingKey == "video-reserve:"+publicTask
			if typedReserve {
				query = query.Where("channel_id = ? OR billing_key IN ?", log.ChannelId, []string{"video-accept:" + publicTask, "video-terminal:" + publicTask, "video-delivery-refund:" + publicTask})
			} else {
				query = query.Where("channel_id = ?", log.ChannelId)
			}
			if err := query.Where("other LIKE ? AND (other LIKE ? OR other LIKE ?)", `%"task_id":%`, `%"actual_quota":%`, `%"video_submission":true%`).Where("id <> ?", log.Id).Order("id asc").Find(&adjustments).Error; err != nil {
				return err
			}
			net := log.Quota
			finalChannel := log.ChannelId
			prunedTokens := 0
			otherChanged := false
			if customerFacing {
				otherChanged = sanitizeOtherVideoSecondBilling(other)
			}
			for _, adjustment := range adjustments {
				detail, _ := common.StrToMap(adjustment.Other)
				if expected, ok := other["task_id"].(string); ok && expected != "" && detail["task_id"] != expected {
					continue
				}
				if adjustment.Group != log.Group || detail["task_id"] == nil {
					continue
				}
				if adjustment.Type == LogTypeRefund {
					net -= adjustment.Quota
				} else if adjustment.Type == LogTypeConsume {
					net += adjustment.Quota
				} else {
					continue
				}
				if typedReserve && adjustment.BillingKey != nil && (*adjustment.BillingKey == "video-accept:"+publicTask || *adjustment.BillingKey == "video-terminal:"+publicTask || *adjustment.BillingKey == "video-delivery-refund:"+publicTask) {
					finalChannel = adjustment.ChannelId
				}
				other["task_id"] = detail["task_id"]
				other["actual_total_tokens"] = detail["actual_total_tokens"]
				if tokens := videoTokenBillingTotalTokens(detail["video_second_billing"]); tokens > 0 {
					prunedTokens = tokens
				} else if tokens := positiveIntFromAny(detail["actual_total_tokens"]); tokens > 0 {
					prunedTokens = tokens
				}
				if rawSB, exists := detail["video_second_billing"]; exists {
					if customerFacing {
						if sbMap, ok := rawSB.(map[string]any); ok {
							if sb := sanitizeVideoSecondBilling(sbMap); sb != nil {
								other["video_second_billing"] = sb
							} else {
								delete(other, "video_second_billing")
							}
						} else {
							delete(other, "video_second_billing")
						}
					} else {
						other["video_second_billing"] = rawSB
					}
				}
				if customerFacing && positiveAnyFloat(detail["billing_shortfall_quota"]) {
					delete(other, "video_second_billing")
				}
				other["task_usage_state"] = "settled"
			}
			if other["task_usage_state"] != nil {
				other["task_reserved_quota"] = log.Quota
				other["task_adjustment_quota"] = net - log.Quota
				log.Quota = net
				if net > 0 && log.CompletionTokens == 0 && prunedTokens > 0 {
					log.CompletionTokens = prunedTokens
				}
				projectTaskUsageChannel(log, other, finalChannel, nil)
				log.Other = common.MapToJsonStr(other)
			} else if otherChanged {
				log.Other = common.MapToJsonStr(other)
			}
			continue
		}
		reserved := log.Quota
		projectTaskUsageChannel(log, other, task.ChannelId, VideoFallbackHistory(task))
		if !customerFacing {
			if pool := strings.TrimSpace(task.PrivateData.ExecPool); pool != "" {
				admin, _ := other["admin_info"].(map[string]interface{})
				if admin == nil {
					admin = map[string]interface{}{}
				}
				admin["exec_pool"] = pool
				other["admin_info"] = admin
			}
		}
		other["task_id"] = task.TaskID
		if official := OfficialVideoTaskID(task); official != "" {
			other["official_task_id"] = official
		}
		if customerFacing {
			if sb := PublicTaskVideoSecondBilling(task); sb != nil {
				other["video_second_billing"] = sb
			} else {
				delete(other, "video_second_billing")
			}
		} else if bc := task.PrivateData.BillingContext; bc != nil && len(bc.VideoSecondBilling) > 0 {
			other["video_second_billing"] = bc.VideoSecondBilling
		} else if sb := PublicTaskVideoSecondBilling(task); sb != nil {
			other["video_second_billing"] = sb
		}
		other["task_usage_state"] = "pending"
		other["task_delivery_state"] = task.PrivateData.VideoDeliveryState
		other["task_reserved_quota"] = reserved
		// Only a submission that is genuinely awaiting provider confirmation is
		// going to be refunded at the deadline. A healthy generation projects as
		// pending too (its reservation is still held), and promising it a refund
		// time would be a lie.
		if task.PrivateData.UpstreamTaskID == "" && (task.Status == TaskStatusSubmitting || task.Status == TaskStatusReconciling) {
			if deadline := VideoTaskReconcileDeadline(task); deadline > 0 {
				other["task_reconcile_deadline"] = deadline
			}
		}
		if task.PrivateData.BillingState == TaskBillingSettled || task.PrivateData.BillingState == TaskBillingRefunded {
			other["task_usage_state"] = "completed"
			if task.Status == TaskStatusFailure {
				other["task_usage_state"] = "failed"
			}
			// The stored delta is only the latest transition (a settled task may
			// subsequently be refunded). Show the cumulative paid adjustment.
			other["billing_shortfall_quota"] = task.PrivateData.BillingShortfallQuota
			log.Quota = task.Quota - int(task.PrivateData.BillingShortfallQuota)
			other["task_adjustment_quota"] = log.Quota - reserved
			if tokens := SettledTaskCompletionTokens(task, other); tokens > 0 {
				log.CompletionTokens = tokens
			}
			if task.FinishTime > task.SubmitTime {
				log.UseTime = int(task.FinishTime - task.SubmitTime)
			}
		}
		log.Other = common.MapToJsonStr(other)
	}
	return nil
}

// Operator metadata is read-only and formatUserLogs removes admin_info. The
// stored reserve/adjustment journal and channel statistics are not rewritten.
func projectTaskUsageChannel(log *Log, other map[string]interface{}, finalChannel int, history []VideoFaceFallback) {
	if finalChannel == log.ChannelId {
		return
	}
	admin, _ := other["admin_info"].(map[string]interface{})
	if admin == nil {
		admin = map[string]interface{}{}
	}
	channels := []int{log.ChannelId}
	if len(history) > 0 && history[0].ChannelID == log.ChannelId {
		for _, attempt := range history[1:] {
			channels = append(channels, attempt.ChannelID)
		}
	}
	admin["use_channel"] = append(channels, finalChannel)
	// These describe the first attempt, not the final channel's key/affinity.
	delete(admin, "is_multi_key")
	delete(admin, "multi_key_index")
	delete(admin, "channel_affinity")
	other["admin_info"] = admin
	log.ChannelId = finalChannel
}

func taskUsageMarket(market string) string {
	if market == "" {
		return WalletMarketDomestic
	}
	return market
}
