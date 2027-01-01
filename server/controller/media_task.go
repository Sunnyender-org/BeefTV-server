package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/fal"
	"github.com/QuantumNous/new-api/relay/channel/task/mps"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const mediaTaskNotFoundMessage = "Task not found under this API key. Make sure you use the same API key that submitted the task and pass its task_ref or task_id. Keep its reference; do not resubmit."

func GetMediaTask(c *gin.Context) {
	kind := c.Query("media_type")
	if kind != "" && kind != "image" && kind != "video" && kind != "upscale" && kind != "audio" {
		c.JSON(400, gin.H{"error": gin.H{"code": "unsupported_media_type", "category": "input", "message": "This media task type is not supported."}})
		return
	}
	caller := service.MediaTaskCallerFromContext(c)
	ref := service.MediaTaskRefFromContext(c)
	c.Header("Cache-Control", "no-store")
	c.Header(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	cachedMiss, rateLimited, retryAfter, observedGen := service.CheckMediaTaskNotFoundGuard(caller, ref, kind)
	if rateLimited {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"code": "media_task_poll_rate_limited", "category": service.MediaErrorCategory(http.StatusTooManyRequests), "message": "This missing media task is being polled too frequently. Please wait before retrying."}})
		return
	}
	if cachedMiss {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "media_task_not_found", "category": "unknown", "message": mediaTaskNotFoundMessage}})
		return
	}
	var out dto.MediaTaskProjection
	var err error
	out, err = service.ResolveManagedTask(c.Request.Context(), caller, ref, kind)
	if err != nil {
		if errors.Is(err, service.ErrMediaTaskAmbiguous) {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "ambiguous_media_type", "category": "input", "message": "Multiple media tasks share this task_ref. Specify media_type=image, video, upscale, or audio."}})
			return
		}
		status := http.StatusServiceUnavailable
		code := "media_task_unavailable"
		message := "The original attempt could not be checked. Keep its reference; do not resubmit."
		if errors.Is(err, service.ErrMediaTaskNotFound) {
			service.RecordMediaTaskNotFound(caller, ref, kind, observedGen)
			status = 404
			code = "media_task_not_found"
			message = mediaTaskNotFoundMessage
		}
		c.JSON(status, gin.H{"error": gin.H{"code": code, "category": "unknown", "message": message}})
		return
	}
	service.InvalidateMediaTaskNotFound(caller, ref)
	c.JSON(200, out)
}

func CancelMediaTask(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	ref, ok := service.MediaTaskCancelRefFromContext(c)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "not_found", "category": "input", "message": "Unsupported media task action."}})
		return
	}
	kind := c.Query("media_type")
	if kind != "" && kind != "image" && kind != "video" && kind != "upscale" && kind != "audio" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "unsupported_media_type", "category": "input", "message": "This media task type is not supported."}})
		return
	}
	if kind == "image" {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "Image tasks cannot be cancelled after submission. Keep checking its original status."}})
		return
	}
	caller := service.MediaTaskCallerFromContext(c)
	ctx := c.Request.Context()
	row, task, resolvedKind, err := service.LoadOwnedManagedVideoTask(ctx, caller, ref, kind)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrMediaTaskNotFound):
			if kind == "" {
				if _, imgErr := service.ResolveManagedImageTask(ctx, caller, ref); imgErr == nil {
					c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "Image tasks cannot be cancelled after submission. Keep checking its original status."}})
					return
				}
			}
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "media_task_not_found", "category": "unknown", "message": mediaTaskNotFoundMessage}})
		case errors.Is(err, service.ErrMediaTaskBatchCancelUnsupported):
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "Batch media tasks cannot be cancelled via this endpoint."}})
		case errors.Is(err, service.ErrMediaTaskSubmissionNotReady):
			if row != nil && row.State == "rejected" {
				writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
				return
			}
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "unknown", "message": "This submission is not confirmed yet and cannot be cancelled. Keep checking its original status."}})
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_task_unavailable", "category": "unknown", "message": "The original attempt could not be checked. Keep its reference; do not resubmit."}})
		}
		return
	}

	if task.Status == model.TaskStatusSuccess {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
		return
	}
	if task.Status == model.TaskStatusFailure {
		writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
		return
	}

	// Step 1: Parked in BeefTV's Postgres reservoir (not yet dispatched upstream).
	if task.Status == model.TaskStatusSubmitting && !task.PrivateData.VideoDispatchStarted && !model.TaskHasRecoverableUpstreamIdentity(task) {
		won, cancelErr := service.CancelQueuedManagedVideoPlan(ctx, task, "video task cancelled")
		if cancelErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation could not be completed. Keep checking the original task."}})
			return
		}
		if won {
			writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
			return
		}
		// Lost race with dispatcher or terminal update; reload before deciding.
		_, reloaded, _, reloadErr := service.LoadOwnedManagedVideoTask(ctx, caller, ref, resolvedKind)
		if reloadErr != nil || reloaded == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation could not be confirmed. Keep checking the original task."}})
			return
		}
		task = reloaded
		if task.Status == model.TaskStatusSuccess {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
			return
		}
		if task.Status == model.TaskStatusFailure {
			writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
			return
		}
	}

	// Step 2: Dispatched upstream — require confirmed upstream identity.
	if task.Status == model.TaskStatusSubmitting || task.Status == model.TaskStatusReconciling || task.GetUpstreamTaskID() == "" {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "unknown", "message": "This task cannot currently be cancelled. Keep checking its original status."}})
		return
	}

	// Native Doubao / Volcengine Ark Seedance queued cancellation.
	if task.Platform == model.DoubaoVideoTaskPlatform() && task.Properties.VideoProvider != "laoli" {
		cancelled, completed, notCancellable, cancelErr := service.CancelQueuedManagedSeedanceTask(ctx, task)
		if cancelErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "media_cancel_unknown", "category": "upstream", "message": "Cancellation could not be confirmed. Keep checking the original task."}})
			return
		}
		if completed {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
			return
		}
		if notCancellable {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "This task is already running on the provider and cannot be cancelled."}})
			return
		}
		if cancelled {
			writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
			return
		}
		writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusAccepted)
		return
	}

	ch, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation channel is currently unavailable. Keep checking the original task."}})
		return
	}
	key := task.PrivateData.Key
	if key == "" {
		if ch.ChannelInfo.IsMultiKey {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation credential is unavailable. Keep checking the original task."}})
			return
		}
		key = ch.Key
	}

	cancelCtx, cancelTimeout := context.WithTimeout(ctx, 20*time.Second)
	defer cancelTimeout()

	if constant.IsMPSTaskPlatform(task.Platform) {
		if ch.Type != constant.ChannelTypeTencent {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation channel mismatch. Keep checking the original task."}})
			return
		}
		confirmedCancelled, alreadyCompleted, notCancellable, cancelErr := mps.CancelTaskWithConfirm(cancelCtx, ch.GetBaseURL(), key, task.GetUpstreamTaskID(), ch.GetSetting().Proxy)
		if cancelErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "media_cancel_unknown", "category": "upstream", "message": "Cancellation could not be confirmed. Keep checking the original task."}})
			return
		}
		if alreadyCompleted {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
			return
		}
		if notCancellable {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "This task is already running on the provider and cannot be cancelled."}})
			return
		}
		if confirmedCancelled {
			won, completed, finErr := service.FinalizeCancelledManagedVideoTask(ctx, task, "video task cancelled")
			if finErr != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation was accepted by provider; billing settlement will complete shortly."}})
				return
			}
			if completed {
				c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
				return
			}
			if won {
				writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
				return
			}
		}
		writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusAccepted)
		return
	}

	if ch.Type == constant.ChannelTypeFal {
		originModel := strings.TrimSpace(task.Properties.OriginModelName)
		upstreamModel := strings.TrimSpace(task.Properties.UpstreamModelName)
		if originModel == "" && task.PrivateData.BillingContext != nil {
			originModel = strings.TrimSpace(task.PrivateData.BillingContext.OriginModelName)
		}
		if upstreamModel == "" {
			upstreamModel = originModel
		}
		if upstreamModel == "" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Task model metadata is missing. Keep checking the original task."}})
			return
		}
		var (
			confirmedCancelled bool
			alreadyCompleted   bool
			notCancellable     bool
			cancelErr          error
		)
		if constant.IsMediaUpscalePlatform(task.Platform) {
			upscaleModel := originModel
			if upscaleModel == "" {
				upscaleModel = upstreamModel
			}
			confirmedCancelled, alreadyCompleted, notCancellable, cancelErr = fal.CancelUpscaleWithConfirm(cancelCtx, ch.GetBaseURL(), key, task.GetUpstreamTaskID(), ch.GetSetting().Proxy, upscaleModel)
		} else {
			confirmedCancelled, alreadyCompleted, notCancellable, cancelErr = fal.CancelTask(cancelCtx, ch.GetBaseURL(), key, task.GetUpstreamTaskID(), ch.GetSetting().Proxy, originModel, upstreamModel)
		}
		if cancelErr != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "media_cancel_unknown", "category": "upstream", "message": "Cancellation could not be confirmed. Keep checking the original task."}})
			return
		}
		if alreadyCompleted {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
			return
		}
		if notCancellable {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "This task is already running on the provider and cannot be cancelled."}})
			return
		}
		if confirmedCancelled {
			won, completed, finErr := service.FinalizeCancelledManagedVideoTask(ctx, task, "video task cancelled")
			if finErr != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_cancel_unavailable", "category": "unknown", "message": "Cancellation was accepted by provider; billing settlement will complete shortly."}})
				return
			}
			if completed {
				c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_already_completed", "category": "input", "message": "This task has already completed and cannot be cancelled."}})
				return
			}
			if won {
				writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusOK)
				return
			}
		}
		writeManagedMediaProjection(c, caller, ref, resolvedKind, http.StatusAccepted)
		return
	}

	c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "media_task_not_cancellable", "category": "input", "message": "This provider does not support cancelling tasks after submission. Keep checking its original status."}})
}

func writeManagedMediaProjection(c *gin.Context, caller service.MediaTaskCaller, ref, kind string, statusCode int) {
	out, err := service.ResolveManagedTask(c.Request.Context(), caller, ref, kind)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "media_task_unavailable", "category": "unknown", "message": "The original attempt could not be checked. Keep its reference; do not resubmit."}})
		return
	}
	service.InvalidateMediaTaskNotFound(caller, ref)
	c.JSON(statusCode, out)
}
