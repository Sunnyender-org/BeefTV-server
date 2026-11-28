package service

import (
	"context"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// VideoReconcileRefundReason is stored as the task's failure reason and in the
// reconciliation audit, so an operator can tell a deadline expiry apart from a
// support-confirmed failure.
const VideoReconcileRefundReason = "Provider did not confirm acceptance before the reconciliation deadline; the reservation was refunded."

// ResolveUnconfirmedVideoSubmissions closes the submissions that never learned a
// provider identity. Two rules:
//
//   - an identity this deployment already recorded but never published is
//     attached, because a reconciling task is excluded from polling and would
//     otherwise never become a delivery;
//   - a submission past the deadline is refunded, because waiting adds nothing:
//     the callback never came, the provider cannot be enumerated and its create
//     call cannot be replayed.
//
// One row that cannot be resolved must not stop the rest, so every failure is
// logged and the sweep continues.
func ResolveUnconfirmedVideoSubmissions(ctx context.Context) error {
	var cursor int64
	for {
		var rows []model.Task
		if err := model.DB.WithContext(ctx).
			Select("id", "task_id", "platform", "private_data", "submit_time").
			Where("status IN ?", []model.TaskStatus{model.TaskStatusSubmitting, model.TaskStatusReconciling}).
			Where("id > ?", cursor).Order("id").Limit(200).Find(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			row := rows[i]
			if model.TaskHasRecoverableUpstreamIdentity(&row) {
				upstreamID := strings.TrimSpace(row.PrivateData.UpstreamTaskID)
				var (
					rescued  model.Task
					attached bool
					err      error
				)
				if row.Platform == constant.TaskPlatformSyncImage {
					rescued, attached, err = model.RescueSyncImageTaskIdentity(ctx, row.TaskID, upstreamID)
				} else {
					rescued, attached, err = RescueVideoTaskIdentity(ctx, row.TaskID, upstreamID)
				}
				switch {
				case err != nil:
					common.SysLog("video_reconcile_rescue_failed task=" + row.TaskID + ": " + err.Error())
				case attached:
					common.SysLog("video reconcile rescue published upstream identity task=" + rescued.TaskID)
				}
				continue
			}
			// The locked model operation rechecks the current attempt and deadline;
			// this snapshot can predate a fallback or dispatch.
			if model.VideoReconcileDeadlineSeconds() <= 0 {
				continue
			}
			task, result, err := model.RefundUnreconciledVideoTask(ctx, row.ID, VideoReconcileRefundReason)
			if err != nil {
				common.SysLog("video_reconcile_refund_failed task=" + row.TaskID + ": " + err.Error())
				continue
			}
			if !result.Won {
				// A callback or an operator moved it between the read and the lock.
				continue
			}
			common.SysLog("video reconcile deadline expired, refunded task=" + task.TaskID)
			RecordTaskBillingCommit(ctx, &task, result, "reconcile deadline expired without provider acceptance")
			// Every other terminal video path releases reference media here; the
			// batch helper releases the shared objects only once no position still
			// needs them. Skipping it would leak the media of every timed-out
			// submission.
			ReleaseTaskReferenceVideos(ctx, &task)
		}
		if len(rows) < 200 {
			return nil
		}
		cursor = rows[len(rows)-1].ID
	}
}
