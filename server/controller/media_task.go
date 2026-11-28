package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
)

func GetMediaTask(c *gin.Context) {
	kind := c.Query("media_type")
	if kind != "" && kind != "image" && kind != "video" && kind != "upscale" && kind != "audio" {
		c.JSON(400, gin.H{"error": gin.H{"code": "unsupported_media_type", "category": "input", "message": "This media task type is not supported."}})
		return
	}
	var out dto.MediaTaskProjection
	var err error
	out, err = service.ResolveManagedTask(c.Request.Context(), service.MediaTaskCallerFromContext(c), service.MediaTaskRefFromContext(c), kind)
	c.Header("Cache-Control", "no-store")
	c.Header(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	if err != nil {
		if errors.Is(err, service.ErrMediaTaskAmbiguous) {
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "ambiguous_media_type", "category": "input", "message": "Multiple media tasks share this task_ref. Specify media_type=image, video, upscale, or audio."}})
			return
		}
		status := http.StatusServiceUnavailable
		code := "media_task_unavailable"
		message := "The original attempt could not be checked. Keep its reference; do not resubmit."
		if errors.Is(err, service.ErrMediaTaskNotFound) {
			status = 404
			code = "media_task_not_found"
			message = "This query did not establish the original attempt. Keep its reference; do not resubmit."
		}
		c.JSON(status, gin.H{"error": gin.H{"code": code, "category": "unknown", "message": message}})
		return
	}
	c.JSON(200, out)
}
