package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/dto"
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
