package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const managedImageTaskContextKey = "managed_media_task"
const ManagedMediaDispatchedContextKey = "managed_media_dispatched"

// Attach the existing synchronous billing execution to one Task before send.
// This transaction never acquires or settles money: the original relay billing
// session remains authoritative. VOD keeps its existing atomic funding owner.
func PrepareManagedImageTask(c *gin.Context, info *relaycommon.RelayInfo) error {
	if c.GetString(MediaTaskRefContextKey) == "" || IsDurableSyncImage(info) {
		return nil
	}
	if _, exists := c.Get(managedImageTaskContextKey); exists {
		return nil
	}
	id := c.GetString("image_submission_id")
	if id == "" || model.DB == nil {
		return errors.New("media claim is unavailable")
	}
	task := model.InitTask(constant.TaskPlatformSyncImage, info)
	task.Status = model.TaskStatusSubmitting
	task.Action = constant.GptImageActionGenerate
	if info.RelayMode == relayconstant.RelayModeImagesEdits {
		task.Action = constant.GptImageActionEdit
	}
	task.PrivateData.Key = ""
	task.PrivateData.TokenId = info.TokenId
	task.PrivateData.MediaProtocol = ManagedMediaProtocolV1
	upstreamModel := strings.TrimSpace(info.UpstreamModelName)
	if upstreamModel == "" {
		upstreamModel = info.OriginModelName
	}
	// Persist direct-delivery eligibility atomically with the task claim so a
	// transient audit-update failure after receipt publication never strands a
	// settled direct-delivery task in media_delivery_pending.
	task.PrivateData.DirectImageDelivery = ShouldUseDirectImageDelivery(c, info) ||
		(!directImageRequestDisallowed(c, info) &&
			DirectImageDeliveryRequested(c) &&
			info.ApiType == constant.APITypeVolcEngine &&
			dto.SeedreamFamily(upstreamModel) != "")
	task.Quota = info.FinalPreConsumedQuota
	task.PrivateData.OriginalReservedQuota = int64(info.FinalPreConsumedQuota)
	task.PrivateData.WalletPreConsumed = info.WalletPreConsumed
	task.PrivateData.SubscriptionPreConsumed = info.SubscriptionPreConsumed
	task.PrivateData.SubscriptionId = info.SubscriptionId
	task.PrivateData.BillingSource = info.BillingSource
	err := model.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		r := tx.Model(&model.ImageSubmission{}).Where("id = ? AND task_id = ? AND response_code = ? AND media_protocol = ?", id, "", 0, ManagedMediaProtocolV1).Update("task_id", task.TaskID)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("media claim already has an execution")
		}
		return tx.Create(task).Error
	})
	if err == nil {
		c.Set(managedImageTaskContextKey, task)
	}
	return err
}

// The persisted flag is consumed once, before invoking an adapter. A process
// crash after it is consumed is unknown and never permission for another create.
func MarkManagedImageDispatched(c *gin.Context) error {
	value, exists := c.Get(managedImageTaskContextKey)
	if !exists {
		return nil
	}
	task, ok := value.(*model.Task)
	if !ok {
		return errors.New("invalid media task")
	}
	err := model.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		// A write before reads serializes SQLite owners as well as row-locking DBs.
		if err := tx.Model(&model.ImageSubmission{}).Where("id = ? AND task_id = ?", c.GetString("image_submission_id"), task.TaskID).Update("task_id", task.TaskID).Error; err != nil {
			return err
		}
		var current model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, task.ID).Error; err != nil {
			return err
		}
		if current.Status != model.TaskStatusSubmitting || current.PrivateData.MediaDispatchStarted {
			return errors.New("media create was already dispatched")
		}
		current.PrivateData.MediaDispatchStarted = true
		current.PrivateData.MediaDispatchStartedAt = time.Now().Unix()
		if err := tx.Model(&model.Task{}).Where("id = ? AND status = ?", current.ID, model.TaskStatusSubmitting).Update("private_data", current.PrivateData).Error; err != nil {
			return err
		}
		*task = current
		return nil
	})
	if err == nil {
		c.Set(ManagedMediaDispatchedContextKey, true)
	}
	return err
}

func RecordManagedImageAudit(c *gin.Context, info *relaycommon.RelayInfo, result SyncImageTaskResult) bool {
	value, exists := c.Get(managedImageTaskContextKey)
	if !exists {
		return false
	}
	task, ok := value.(*model.Task)
	if !ok {
		return true
	}
	task.Status = model.TaskStatusSuccess
	task.Progress = "100%"
	task.FinishTime = common.GetTimestamp()
	task.Quota = result.Quota
	if result.Err != nil {
		task.Quota = 0
		task.Status = model.TaskStatusFailure
		if c.GetBool(ImageResultUnknownKey) {
			task.Status = model.TaskStatusReconciling
			task.Progress = "0%"
			task.FinishTime = 0
			task.Quota = info.FinalPreConsumedQuota
		}
		reason, failCode := syncImageFailReasonWithInfo(info, result.Err)
		task.FailReason = reason
		if failCode != "" && task.Status == model.TaskStatusFailure {
			task.PrivateData.FailureErrorCode = failCode
		}
	}
	if info.Billing != nil {
		if refunded, ok := info.Billing.(interface{ IsRefunded() bool }); ok && refunded.IsRefunded() {
			task.PrivateData.BillingState = model.TaskBillingRefunded
			task.Quota = 0
		} else if info.Billing.IsSettled() {
			task.PrivateData.BillingState = model.TaskBillingSettled
		}
	}
	task.PrivateData.BillingShortfallQuota = info.BillingShortfallQuota
	task.PrivateData.DirectImageDelivery = info.DirectImageDelivery && result.Err == nil
	task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
	task.PrivateData.UpstreamRequestID = result.UpstreamRequestID
	if result.UpstreamTaskID != "" || result.UpstreamRequestID != "" || len(result.Attempts) > 0 {
		task.Data, _ = common.Marshal(map[string]any{"upstream_task_id": result.UpstreamTaskID, "upstream_request_id": result.UpstreamRequestID, "attempts": result.Attempts})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := model.DB.WithContext(ctx).Model(&model.Task{}).Where("id = ? AND status = ?", task.ID, model.TaskStatusSubmitting).Select("status", "progress", "finish_time", "quota", "fail_reason", "private_data", "data").Updates(task).Error; err != nil {
		common.SysLog("managed image task result projection pending")
	}
	return true
}
