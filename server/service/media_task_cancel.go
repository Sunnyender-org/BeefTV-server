package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var (
	ErrMediaTaskBatchCancelUnsupported = errors.New("batch media task cannot be cancelled via single-task endpoint")
	ErrMediaTaskSubmissionNotReady     = errors.New("media task submission has no cancellable task yet")
)

// LoadOwnedManagedVideoTask resolves the caller-owned VideoSubmission and Task
// using the single shared ownership, token, market, batch, and model-allowlist
// checks used by both read projection and cancellation.
func LoadOwnedManagedVideoTask(ctx context.Context, caller MediaTaskCaller, ref, kind string) (*model.VideoSubmission, *model.Task, string, error) {
	return loadOwnedManagedVideoTask(ctx, caller, ref, kind)
}

func loadOwnedManagedVideoTask(ctx context.Context, caller MediaTaskCaller, ref, kind string) (*model.VideoSubmission, *model.Task, string, error) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) || model.DB == nil {
		return nil, nil, "", ErrMediaTaskNotFound
	}
	db := model.DB.WithContext(ctx)
	foundRow, _, err := FindManagedVideoSubmission(ctx, caller, ref)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		foundRow, err = FindManagedVideoSubmissionByTaskID(ctx, caller, ref)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, "", ErrMediaTaskNotFound
	}
	if err != nil {
		return nil, nil, "", err
	}
	row := *foundRow
	var batches int64
	if err := db.Model(&model.VideoBatch{}).Where("submission_id = ?", row.ID).Count(&batches).Error; err != nil {
		return nil, nil, "", err
	}
	if row.RequestedCount > 1 || batches > 0 {
		return &row, nil, kind, ErrMediaTaskBatchCancelUnsupported
	}
	var task model.Task
	err = db.Omit("data").Where("task_id = ? AND user_id = ?", row.PublicTaskID, caller.UserID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		resolvedKind := kind
		if resolvedKind == "" {
			resolvedKind = "video"
		}
		return &row, nil, resolvedKind, ErrMediaTaskSubmissionNotReady
	}
	if err != nil {
		return nil, nil, "", err
	}
	isAudioTask := task.Platform == constant.TaskPlatformManagedAudio || (task.Platform == constant.TaskPlatformArkSeedAudio && task.Action != "video_translation")
	resolvedKind := kind
	if resolvedKind == "" {
		switch {
		case constant.IsMediaUpscalePlatform(task.Platform):
			resolvedKind = "upscale"
		case isAudioTask:
			resolvedKind = "audio"
		default:
			resolvedKind = "video"
		}
	}
	allowed, checkErr := ManagedTaskTokenAllowed(caller, task.PrivateData.TokenId)
	if checkErr != nil {
		return nil, nil, "", checkErr
	}
	if !allowed || task.PrivateData.WalletMarket != caller.Market || task.ResultHidden() ||
		constant.Is3DTaskPlatform(task.Platform) ||
		!model.IsVideoTaskPlatform(task.Platform) ||
		constant.IsMediaUpscalePlatform(task.Platform) != (resolvedKind == "upscale") ||
		isAudioTask != (resolvedKind == "audio") ||
		task.PrivateData.ImageRecovery != nil ||
		(row.TaskID > 0 && task.ID != row.TaskID) ||
		(task.PrivateData.VideoSubmissionID != "" && task.PrivateData.VideoSubmissionID != row.ID) ||
		!modelAllowedByToken(caller.ModelLimited, caller.AllowedModels, seedanceTaskModelName(&task)) {
		return nil, nil, "", ErrMediaTaskNotFound
	}
	return &row, &task, resolvedKind, nil
}

// CancelQueuedManagedVideoPlan atomically cancels and refunds a parked
// undispatched VideoSubmitPlan row and publishes its terminal log and lease cleanup.
func CancelQueuedManagedVideoPlan(ctx context.Context, task *model.Task, reason string) (bool, error) {
	if task == nil || task.ID <= 0 {
		return false, nil
	}
	updated, result, err := model.CancelQueuedVideoSubmitPlan(ctx, task.ID, reason)
	if err != nil || !result.Won {
		return false, err
	}
	RecordTaskBillingCommit(ctx, &updated, result, reason)
	ReleaseTaskReferenceVideos(ctx, &updated)
	NotifyMediaWebhookWorker()
	*task = updated
	return true, nil
}

// FinalizeCancelledManagedVideoTask settles an upstream-confirmed cancelled
// task as FAILURE with a full reservation refund. It never refunds a task that
// has already reached SUCCESS, preserves Task.Data, and insulates settlement
// from client disconnects after upstream cancellation has already succeeded.
func FinalizeCancelledManagedVideoTask(ctx context.Context, task *model.Task, reason string) (won bool, alreadyCompleted bool, err error) {
	if task == nil || task.ID <= 0 || model.DB == nil {
		return false, false, ErrMediaTaskNotFound
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "video task cancelled"
	}
	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	var fresh model.Task
	if err := model.DB.WithContext(finCtx).Where("id = ? AND user_id = ?", task.ID, task.UserId).First(&fresh).Error; err != nil {
		return false, false, err
	}
	if fresh.Status == model.TaskStatusSuccess {
		return false, true, nil
	}
	if fresh.Status == model.TaskStatusFailure {
		*task = fresh
		return true, false, nil
	}
	from := fresh.Status
	fresh.Status = model.TaskStatusFailure
	fresh.Progress = "100%"
	fresh.FinishTime = common.GetTimestamp()
	fresh.FailReason = reason
	ok, err := FinalizeTaskBilling(finCtx, &fresh, from, 0, reason)
	if err != nil {
		return false, false, err
	}
	if ok {
		NotifyMediaWebhookWorker()
		*task = fresh
		return true, false, nil
	}
	var latest model.Task
	if err := model.DB.WithContext(finCtx).Omit("data").Where("id = ? AND user_id = ?", task.ID, task.UserId).First(&latest).Error; err != nil {
		return false, false, err
	}
	if latest.Status == model.TaskStatusSuccess {
		return false, true, nil
	}
	if latest.Status == model.TaskStatusFailure {
		*task = latest
		return true, false, nil
	}
	return false, false, nil
}

// CancelQueuedManagedSeedanceTask cancels a queued native Ark/Doubao Seedance
// task via the upstream DELETE endpoint and confirms terminal cancellation
// before refunding. Unlike DeleteOwnedSeedanceVideo, it keeps the receipt
// visible (Properties.Deleted stays false) so callers can read the refund state.
func CancelQueuedManagedSeedanceTask(ctx context.Context, task *model.Task) (cancelled bool, completed bool, notCancellable bool, err error) {
	if task == nil || task.Properties.VideoProvider == "laoli" {
		return false, false, true, nil
	}
	nativeStatus, fetchErr := fetchSeedanceNativeStatus(ctx, task)
	if fetchErr != nil {
		return false, false, false, fetchErr
	}
	switch nativeStatus {
	case "succeeded":
		return false, true, false, nil
	case "running":
		return false, false, true, nil
	case "queued", "pending":
		if delErr := deleteSeedanceUpstreamRecord(ctx, task, false); delErr != nil {
			if errors.Is(delErr, errSeedanceVideoRunning) {
				return false, false, true, nil
			}
			if errors.Is(delErr, errSeedanceVideoCompleted) {
				return false, true, false, nil
			}
			return false, false, false, delErr
		}
		confirmed, confirmErr := fetchSeedanceNativeStatus(ctx, task)
		if confirmErr != nil {
			return false, false, false, confirmErr
		}
		switch confirmed {
		case "cancelled", "failed", "expired":
			won, alreadyDone, finErr := FinalizeCancelledManagedVideoTask(ctx, task, "video task "+confirmed)
			return won, alreadyDone, false, finErr
		case "succeeded":
			return false, true, false, nil
		case "running":
			return false, false, true, nil
		default:
			return false, false, false, errSeedanceVideoUnconfirmed
		}
	case "failed", "expired", "cancelled":
		won, alreadyDone, finErr := FinalizeCancelledManagedVideoTask(ctx, task, "video task "+nativeStatus)
		return won, alreadyDone, false, finErr
	default:
		return false, false, false, errSeedanceVideoUnconfirmed
	}
}
