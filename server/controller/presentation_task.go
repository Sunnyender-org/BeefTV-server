package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type createPresentationJobRequest struct {
	SessionID         string   `json:"session_id"`
	MessageID         string   `json:"message_id"`
	Topic             string   `json:"topic"`
	Audience          string   `json:"audience"`
	Language          string   `json:"language"`
	SlideCount        int      `json:"slide_count"`
	TemplateID        string   `json:"template_id"`
	SourceArtifactIDs []string `json:"source_artifact_ids"`
}

var presentationJobSlots = make(chan struct{}, 4)

var acquirePresentationJobSlot = func() bool {
	select {
	case presentationJobSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

var releasePresentationJobSlot = func() {
	select {
	case <-presentationJobSlots:
	default:
	}
}

var startPresentationJob = func(taskID string) {
	go func() {
		defer releasePresentationJobSlot()
		defer func() {
			if recovered := recover(); recovered != nil {
				recoverCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = service.FailPresentationTaskByID(recoverCtx, taskID, "worker_panic", fmt.Sprintf("PPT worker panic: %v", recovered))
			}
		}()
		timeoutSeconds := presentationJobTimeoutSeconds(taskID)
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
		defer cancel()
		if err := service.RunPresentationJob(ctx, taskID); err != nil {
			failCtx, failCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer failCancel()
			_ = service.FailPresentationTaskByID(failCtx, taskID, "presentation_worker_failed", err.Error())
		}
	}()
}

func presentationJobTimeoutSeconds(taskID string) int64 {
	if task, exists, err := model.GetByOnlyTaskId(taskID); err == nil && exists {
		if timeout := service.PresentationTaskTimeoutSeconds(task); timeout > 0 {
			return timeout
		}
	}
	return service.PresentationDefaultTimeoutSecs
}

func CreatePresentationJob(c *gin.Context) {
	var request createPresentationJobRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorMsg(c, "参数格式错误")
		return
	}
	userID := c.GetInt("id")
	request.SessionID = strings.TrimSpace(request.SessionID)
	request.MessageID = strings.TrimSpace(request.MessageID)
	request.Topic = strings.TrimSpace(request.Topic)
	request.Audience = strings.TrimSpace(request.Audience)
	request.Language = strings.TrimSpace(request.Language)
	request.TemplateID = strings.TrimSpace(request.TemplateID)
	if request.Topic == "" {
		common.ApiErrorMsg(c, "PPT 主题不能为空")
		return
	}
	request.SourceArtifactIDs = cleanSourceArtifactIDs(request.SourceArtifactIDs)
	input := service.PresentationJobInput{
		UserID:            userID,
		SessionID:         request.SessionID,
		MessageID:         request.MessageID,
		Topic:             request.Topic,
		Audience:          request.Audience,
		Language:          request.Language,
		SlideCount:        request.SlideCount,
		TemplateID:        request.TemplateID,
		SourceArtifactIDs: request.SourceArtifactIDs,
		TimeoutSeconds:    service.PresentationDefaultTimeoutSecs,
	}
	idempotencyKey := c.GetHeader("Idempotency-Key")
	if idempotencyKey == "" {
		// Headerless clients still create a new job per request. Keep this generated
		// key stable within the request so storage, wallet, Task and dispatch claim
		// share the same atomic submit path. Cross-request retries need a client key.
		idempotencyKey = common.GetUUID()
	}
	if err := service.ValidateOnlineExperienceIdempotencyKey(idempotencyKey); err != nil {
		respondPresentationSubmitError(c, err)
		return
	}
	if replay, err := service.ReplayPresentationJob(userID, idempotencyKey, input); err == nil {
		startPendingPresentationReplay(c, replay)
		respondPresentationJobAccepted(c, replay.Task, replay.Artifact.PublicID)
		return
	} else if !errors.Is(err, service.ErrPresentationJobNotFound) {
		respondPresentationSubmitError(c, err)
		return
	}
	if request.SessionID != "" {
		if _, err := model.GetChatSessionByPublicID(userID, request.SessionID); err != nil {
			common.ApiErrorMsg(c, "会话不存在")
			return
		}
	}
	for _, artifactID := range request.SourceArtifactIDs {
		if _, err := model.GetArtifactByPublicID(userID, artifactID); err != nil {
			common.ApiErrorMsg(c, "来源文件不存在")
			return
		}
	}
	if !acquirePresentationJobSlot() {
		// A racing request may have committed the owner/key record between the
		// initial replay read and this capacity check. Return that durable winner
		// instead of spuriously rejecting an otherwise valid replay.
		if replay, replayErr := service.ReplayPresentationJob(userID, idempotencyKey, input); replayErr == nil {
			respondPresentationJobAccepted(c, replay.Task, replay.Artifact.PublicID)
			return
		}
		common.ApiErrorMsg(c, "PPT 任务繁忙，请稍后重试")
		return
	}
	quota := service.CalculatePresentationQuota(request.SlideCount)
	result, submitErr := service.SubmitPresentationJobIdempotent(c.Request.Context(), service.PresentationJobSubmitCommand{
		UserID:         userID,
		IdempotencyKey: idempotencyKey,
		Input:          input,
		Quota:          quota,
	})
	if submitErr != nil {
		releasePresentationJobSlot()
		respondPresentationSubmitError(c, submitErr)
		return
	}
	claimed, claimErr := service.ClaimPresentationJobDispatch(c.Request.Context(), userID, result.Task.TaskID)
	if claimErr != nil {
		releasePresentationJobSlot()
		common.ApiError(c, claimErr)
		return
	}
	if claimed {
		startPresentationJob(result.Task.TaskID)
	} else {
		releasePresentationJobSlot()
	}
	respondPresentationJobAccepted(c, result.Task, result.Artifact.PublicID)
}

func respondPresentationJobAccepted(c *gin.Context, task *model.Task, artifactID string) {
	if task == nil {
		common.ApiErrorMsg(c, "PPT 任务提交失败，请稍后重试")
		return
	}
	common.ApiSuccess(c, gin.H{
		"task_id":     task.TaskID,
		"status":      mapOnlineTaskStatus(task.Status),
		"poll_url":    "/api/online/tasks/" + task.TaskID,
		"artifact_id": strings.TrimSpace(artifactID),
	})
}

func startPendingPresentationReplay(c *gin.Context, result *service.PresentationJobSubmitResult) {
	if result == nil || result.Task == nil {
		return
	}
	pending, err := service.PresentationJobDispatchPending(result.Task.UserId, result.Task.TaskID)
	if err != nil || !pending || !acquirePresentationJobSlot() {
		return
	}
	claimed, err := service.ClaimPresentationJobDispatch(c.Request.Context(), result.Task.UserId, result.Task.TaskID)
	if err != nil || !claimed {
		releasePresentationJobSlot()
		return
	}
	startPresentationJob(result.Task.TaskID)
}

func respondPresentationSubmitError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrOnlineExperienceInvalidIdempotency):
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "IDEMPOTENCY_KEY_INVALID", "message": "请使用有效的幂等键后重试。"},
		})
	case errors.Is(err, service.ErrPresentationIdempotencyConflict):
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"error":   gin.H{"code": "IDEMPOTENCY_CONFLICT", "message": "该幂等键已用于其他请求，请更换后重试。"},
		})
	case errors.Is(err, service.ErrPresentationInsufficientQuota), errors.Is(err, model.ErrInsufficientWalletQuota):
		respondPresentationInsufficientQuota(c)
	case errors.Is(err, service.ErrArtifactStorageCapExceeded):
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"error":   gin.H{"code": "STORAGE_QUOTA_EXCEEDED", "message": "在线文件空间已满，请删除不需要的文件后重试。"},
		})
	default:
		common.SysError("presentation durable submit failed")
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"error":   gin.H{"code": "PRESENTATION_SUBMIT_FAILED", "message": "PPT 任务提交失败，请稍后重试。"},
		})
	}
}

func respondPresentationInsufficientQuota(c *gin.Context) {
	c.JSON(http.StatusForbidden, gin.H{
		"error": types.OpenAIError{
			Message: "余额不足，无法生成 PPT。",
			Type:    string(types.ErrorTypeNewAPIError),
			Code:    "insufficient_quota",
		},
	})
}

func GetPresentationJob(c *gin.Context) {
	GetOnlineTask(c)
}

func cleanSourceArtifactIDs(ids []string) []string {
	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cleaned = append(cleaned, id)
	}
	return cleaned
}
