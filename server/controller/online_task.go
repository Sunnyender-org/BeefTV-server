package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	gptimage "github.com/QuantumNous/new-api/relay/channel/gpt_image"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type onlineTaskResponse struct {
	TaskID         string `json:"task_id"`
	Type           string `json:"type"`
	Status         string `json:"status"`
	Progress       string `json:"progress"`
	ArtifactID     string `json:"artifact_id"`
	ErrorCode      string `json:"error_code"`
	ErrorMessage   string `json:"error_message"`
	UpdatedAt      int64  `json:"updated_at"`
	ArchiveStatus  string `json:"archive_status,omitempty"`
	EstimatedQuota *int64 `json:"estimated_quota,omitempty"`
	SettledQuota   *int64 `json:"settled_quota,omitempty"`
	// ReconcileDeadline is when an unconfirmed submission stops waiting and the
	// reservation is returned.
	ReconcileDeadline int64 `json:"reconcile_deadline,omitempty"`
}

type onlineTaskArtifactFailure struct {
	code    string
	message string
	err     error
}

func (e *onlineTaskArtifactFailure) Error() string {
	if e == nil {
		return ""
	}
	if e.err != nil {
		return e.err.Error()
	}
	return e.message
}

func newOnlineTaskArtifactFailure(code string, message string, err error) error {
	return &onlineTaskArtifactFailure{
		code:    strings.TrimSpace(code),
		message: strings.TrimSpace(message),
		err:     err,
	}
}

func mapOnlineTaskStatus(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "success"
	case model.TaskStatusFailure:
		return "failure"
	case model.TaskStatusInProgress:
		return "in_progress"
	case model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusNotStart, model.TaskStatusSubmitting:
		return "queued"
	case model.TaskStatusReconciling:
		// Submitted, but the provider never confirmed it. Not "unknown": the
		// customer is told what is happening and when the money comes back.
		return "reconciling"
	default:
		return "unknown"
	}
}

func onlineExperienceTaskResponseForSite(c *gin.Context, snapshot *service.OnlineExperienceTaskSnapshot) onlineTaskResponse {
	response := onlineExperienceTaskResponse(snapshot)
	if snapshot != nil && snapshot.Task != nil {
		response.ErrorMessage = service.TaskFailReasonForSite(c, response.ErrorMessage, snapshot.Task.ChannelId)
	}
	return response
}

func onlineExperienceTaskResponse(snapshot *service.OnlineExperienceTaskSnapshot) onlineTaskResponse {
	if snapshot == nil || snapshot.Task == nil || snapshot.Operation == nil || snapshot.Artifact == nil {
		return onlineTaskResponse{}
	}

	status := mapOnlineTaskStatus(snapshot.Task.Status)
	artifactID := snapshot.Artifact.PublicID
	errorCode := snapshot.Operation.ErrorCode
	errorMessage := safeOnlineTaskErrorMessage(errorCode, snapshot.Operation.ErrorMessage)

	// A closed task is never still "under review". The refund's projection onto
	// the operation row is best-effort by design, so the copy is derived from
	// the task's own terminal state instead of trusting that write.
	if snapshot.Task.Status == model.TaskStatusFailure && errorCode == "video_submission_unknown" {
		errorCode = "video_reconcile_refunded"
		errorMessage = safeOnlineTaskErrorMessage(errorCode, "")
	}

	if snapshot.Operation.CancelRequestedAt > 0 && snapshot.Operation.DispatchPhase != model.OnlineTaskDispatchPhaseTerminal {
		status = "cancelling"
		artifactID = ""
		errorCode = ""
		errorMessage = ""
	}
	if snapshot.Operation.DispatchPhase == model.OnlineTaskDispatchPhaseTerminal && errorCode == "cancelled" {
		status = "cancelled"
		artifactID = ""
		errorMessage = "任务已取消。"
	}
	if snapshot.Artifact.Status == model.ArtifactStatusDeleted {
		artifactID = ""
	}
	if snapshot.Artifact.Status == model.ArtifactStatusFailed {
		artifactID = ""
		if snapshot.Task.Status == model.TaskStatusSuccess && !service.IsOnlineExperienceVideoOperation(snapshot.Operation.Operation) {
			status = "failure"
			errorCode = "artifact_unavailable"
			errorMessage = "图片产物不可用，请重试。"
		}
	}
	// A terminal success is only user-visible when the fixed placeholder
	// Artifact is already ready. This renderer is shared by GET and cancel so
	// both endpoints expose exactly the same lifecycle truth.
	if snapshot.Task.Status == model.TaskStatusSuccess && snapshot.Artifact.Status == model.ArtifactStatusUploading {
		status = "in_progress"
		artifactID = ""
	}

	response := onlineTaskResponse{
		TaskID:       snapshot.Task.TaskID,
		Type:         snapshot.Operation.Operation,
		Status:       status,
		Progress:     snapshot.Task.Progress,
		ArtifactID:   artifactID,
		ErrorCode:    errorCode,
		ErrorMessage: errorMessage,
		UpdatedAt:    snapshot.Operation.UpdatedAt,
	}
	if service.IsOnlineExperienceVideoOperation(snapshot.Operation.Operation) {
		response.ArchiveStatus = snapshot.Artifact.Status
		if snapshot.Task.Status == model.TaskStatusSubmitting || snapshot.Task.Status == model.TaskStatusReconciling {
			response.ReconcileDeadline = model.VideoTaskReconcileDeadline(snapshot.Task)
		}
		if snapshot.Artifact.Status == model.ArtifactStatusFailed && snapshot.Task.Status == model.TaskStatusSuccess {
			response.Status = "in_progress"
		}
		if snapshot.Task.Quota > 0 {
			quota := int64(snapshot.Task.Quota)
			response.EstimatedQuota = &quota
			if snapshot.Task.Status == model.TaskStatusSuccess && snapshot.Artifact.Status == model.ArtifactStatusReady {
				response.SettledQuota = &quota
			}
		}
	}
	return response
}

func taskErrorFields(task *model.Task) (string, string) {
	if task == nil {
		return "", ""
	}
	var data map[string]any
	if len(task.Data) > 0 && common.Unmarshal(task.Data, &data) == nil {
		code, _ := data["error_code"].(string)
		message, _ := data["error_message"].(string)
		if code != "" || message != "" {
			return code, safeOnlineTaskErrorMessage(code, message)
		}
	}
	if task.Status == model.TaskStatusFailure && strings.TrimSpace(task.FailReason) != "" {
		return "upstream_failed", safeOnlineTaskErrorMessage("upstream_failed", task.FailReason)
	}
	return "", ""
}

func safeOnlineTaskErrorMessage(code string, message string) string {
	switch strings.TrimSpace(code) {
	case service.OnlineImageResultUnknownCode:
		return service.SafeOnlineImageUnknownMessage(message)
	case "archive_pending":
		return "视频已生成，正在保存作品，请稍后查看。"
	case "video_submission_unknown":
		return "视频提交结果正在核对，请勿重复提交。"
	case "video_reconcile_refunded":
		return "供应商未在核对期限内确认受理，已全额退款。"
	case "cancelled":
		return "任务已取消。"
	case "invalid_topic":
		if strings.TrimSpace(message) != "" {
			return message
		}
	case "artifact_too_large", "artifact_storage_failed", "storage_failed", "storage_quota_exceeded",
		"worker_timeout", "source_unavailable", "channel_unavailable", "dispatch_exhausted":
		if strings.TrimSpace(message) != "" {
			return message
		}
	}
	if strings.TrimSpace(message) == "" {
		return ""
	}
	return "任务处理失败，请稍后重试。"
}

func markOnlineTaskArtifactFailure(ctx context.Context, task *model.Task, code string, message string) error {
	if task == nil {
		return nil
	}
	oldStatus := task.Status
	if oldStatus == model.TaskStatusFailure {
		return nil
	}
	previous := *task
	data := make(map[string]any)
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &data); err != nil || data == nil {
			data = make(map[string]any)
		}
	}
	safeMessage := safeOnlineTaskErrorMessage(code, message)
	if strings.TrimSpace(safeMessage) == "" {
		safeMessage = "文件保存失败，请稍后重试。"
	}
	data["error_code"] = strings.TrimSpace(code)
	data["error_message"] = safeMessage
	payload, err := common.Marshal(data)
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	task.Status = model.TaskStatusFailure
	task.Progress = "100%"
	task.FailReason = safeMessage
	task.Data = payload
	task.FinishTime = now
	task.UpdatedAt = now
	if onlineTaskRefundAllowed(task) {
		_, err := service.FinalizeTaskBilling(ctx, task, oldStatus, 0, strings.TrimSpace(code)+": "+strings.TrimSpace(message))
		if err != nil {
			*task = previous
		}
		return err
	}
	_, err = task.UpdateWithStatus(oldStatus)
	return err
}

func onlineTaskRefundAllowed(task *model.Task) bool {
	if task == nil {
		return false
	}
	if task.PrivateData.BillingContext == nil {
		return false
	}
	return task.PrivateData.BillingContext.PreConsumed
}

func ensureOnlineTaskArtifact(c *gin.Context, task *model.Task) (string, error) {
	if task == nil || task.Status != model.TaskStatusSuccess {
		return "", nil
	}
	if artifact, err := model.GetFirstReadyArtifactByTaskID(task.UserId, task.TaskID); err == nil {
		return artifact.PublicID, nil
	} else if err != nil && err != gorm.ErrRecordNotFound {
		return "", err
	}
	if task.Platform != constant.TaskPlatformGptImage {
		return "", nil
	}
	data, err := parseImageJobData(task)
	if err != nil || strings.TrimSpace(data.ProxyToken) == "" {
		return "", nil
	}
	body, _, err := gptimage.LookupImage(data.ProxyToken)
	if err != nil {
		return "", newOnlineTaskArtifactFailure("storage_failed", "图片结果保存失败，请稍后重试。", err)
	}
	artifactID := model.GenerateArtifactID()
	filename := fmt.Sprintf("%s.png", artifactID)
	storageKey, err := service.BuildArtifactStorageKey(task.UserId, artifactID, filename)
	if err != nil {
		return "", newOnlineTaskArtifactFailure("storage_failed", "文件保存失败，请稍后重试。", err)
	}
	stored, err := service.GetArtifactObjectStore().Put(c.Request.Context(), storageKey, bytes.NewReader(body), "image/png")
	if err != nil {
		return "", newOnlineTaskArtifactFailure("storage_failed", "文件保存失败，请稍后重试。", err)
	}
	artifact, err := service.CreateArtifactAccountingActualBytes(&model.Artifact{
		PublicID:        artifactID,
		UserId:          task.UserId,
		SessionPublicID: data.SessionID,
		MessagePublicID: data.MessageID,
		TaskID:          task.TaskID,
		ParentPublicID:  data.SourceArtifactID,
		Type:            model.ArtifactTypeImage,
		MimeType:        "image/png",
		Filename:        filename,
		StorageKey:      stored.Key,
		SizeBytes:       stored.SizeBytes,
		Status:          model.ArtifactStatusReady,
	})
	if err != nil {
		service.DeleteArtifactObjectBestEffort(c.Request.Context(), stored.Key, "online task artifact metadata create failure")
		return "", newOnlineTaskArtifactFailure("storage_failed", "文件保存失败，请稍后重试。", err)
	}
	return artifact.PublicID, nil
}

func GetOnlineTask(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User")
	taskID := strings.TrimSpace(c.Param("task_id"))
	task, exists, err := model.GetByTaskId(c.GetInt("id"), taskID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !exists || !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) {
		common.ApiErrorMsg(c, "任务不存在")
		return
	}

	durableSnapshot, durableErr := service.GetOnlineExperienceTaskSnapshot(c.GetInt("id"), taskID)
	if durableErr == nil {
		if service.IsOnlineExperienceVideoOperation(durableSnapshot.Operation.Operation) {
			_ = service.ArchiveOnlineExperienceVideoIfNeeded(c.Request.Context(), durableSnapshot)
			if refreshed, refreshErr := service.GetOnlineExperienceTaskSnapshot(c.GetInt("id"), taskID); refreshErr == nil {
				durableSnapshot = refreshed
			}
		}
		common.ApiSuccess(c, onlineExperienceTaskResponseForSite(c, durableSnapshot))
		return
	}
	if !errors.Is(durableErr, service.ErrOnlineExperienceTaskNotFound) {
		if task.Platform == constant.TaskPlatformOnlineImage || service.IsOnlineExperienceVideoOperation(task.Action) {
			common.SysError("load online task durable snapshot failed")
			common.ApiErrorMsg(c, "任务状态暂不可用，请稍后重试。")
			return
		}
	}

	if task.Platform == constant.TaskPlatformOnlineImage {
		common.SysError("load online task durable snapshot failed")
		common.ApiErrorMsg(c, "任务状态暂不可用，请稍后重试。")
		return
	}

	// Legacy type-59 tasks keep their compatibility materialization path until
	// Stage 2C migrates them to the durable worker. New online tasks have
	// already returned above and never execute this mutating fallback.

	artifactID := ""
	var artifactErr error
	if task.Platform == constant.TaskPlatformPresentation {
		var artifact model.Artifact
		query := model.DB.Where("user_id = ? AND task_id = ? AND status NOT IN ?", task.UserId, task.TaskID,
			[]string{model.ArtifactStatusFailed, model.ArtifactStatusDeleted}).
			Order("id ASC").Limit(1).Find(&artifact)
		if query.Error != nil {
			common.ApiError(c, query.Error)
			return
		}
		if query.RowsAffected == 1 {
			artifactID = artifact.PublicID
		}
	}
	if artifactID == "" {
		artifactID, artifactErr = ensureOnlineTaskArtifact(c, task)
	}
	if artifactErr != nil {
		var artifactFailure *onlineTaskArtifactFailure
		if errors.As(artifactErr, &artifactFailure) {
			if err := markOnlineTaskArtifactFailure(c.Request.Context(), task, artifactFailure.code, artifactFailure.message); err != nil {
				common.ApiError(c, err)
				return
			}
			artifactID = ""
		} else {
			common.ApiError(c, artifactErr)
			return
		}
	}
	errorCode, errorMessage := taskErrorFields(task)
	errorMessage = service.TaskFailReasonForSite(c, errorMessage, task.ChannelId)
	status := mapOnlineTaskStatus(task.Status)
	if task.Platform == constant.TaskPlatformPresentation && errorCode == "cancelled" {
		status = "cancelled"
		artifactID = ""
	}
	common.ApiSuccess(c, onlineTaskResponse{
		TaskID:       task.TaskID,
		Type:         task.Action,
		Status:       status,
		Progress:     task.Progress,
		ArtifactID:   artifactID,
		ErrorCode:    errorCode,
		ErrorMessage: errorMessage,
		UpdatedAt:    task.UpdatedAt,
	})
}

func ListOnlineExperienceTasks(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User")
	pageInfo := common.GetPageQuery(c)
	snapshots, total, err := service.ListOnlineExperienceTaskSnapshots(c.GetInt("id"), pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.SysError("list online tasks failed")
		common.ApiErrorMsg(c, "任务状态暂不可用，请稍后重试。")
		return
	}
	items := make([]onlineTaskResponse, 0, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot != nil && service.IsOnlineExperienceVideoOperation(snapshot.Operation.Operation) {
			_ = service.ArchiveOnlineExperienceVideoIfNeeded(c.Request.Context(), snapshot)
			if refreshed, refreshErr := service.GetOnlineExperienceTaskSnapshot(c.GetInt("id"), snapshot.Task.TaskID); refreshErr == nil {
				snapshot = refreshed
			}
		}
		items = append(items, onlineExperienceTaskResponseForSite(c, snapshot))
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func CancelOnlineExperienceTask(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User")
	taskID := strings.TrimSpace(c.Param("task_id"))
	task, exists, taskErr := model.GetByTaskId(c.GetInt("id"), taskID)
	if taskErr != nil {
		common.SysError("load cancellable online task failed")
		common.ApiErrorMsg(c, "任务取消失败，请稍后重试。")
		return
	}
	if exists && !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) {
		common.ApiErrorMsg(c, "任务不存在")
		return
	}
	if exists && task.Platform == constant.TaskPlatformPresentation {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "PRESENTATION_CANCEL_UNSUPPORTED",
				"message": "PPT 已在后台生成，当前不能取消；完成后可删除产物。",
			},
		})
		return
	}
	snapshot, err := service.CancelOnlineExperienceTask(c.Request.Context(), c.GetInt("id"), taskID)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceTaskNotFound) {
			common.ApiErrorMsg(c, "任务不存在")
			return
		}
		if errors.Is(err, service.ErrOnlineExperienceVideoCancelUnsupported) {
			c.JSON(http.StatusConflict, gin.H{
				"success": false,
				"error": gin.H{
					"code":    "VIDEO_CANCEL_UNSUPPORTED",
					"message": "视频已在后台生成，当前不能取消。",
				},
			})
			return
		}
		common.SysError("cancel online task failed")
		common.ApiErrorMsg(c, "任务取消失败，请稍后重试。")
		return
	}
	common.ApiSuccess(c, onlineExperienceTaskResponseForSite(c, snapshot))
}
