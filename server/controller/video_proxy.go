package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// videoProxyError returns a standardized OpenAI-style error response.
func videoProxyError(c *gin.Context, status int, errType, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
		},
	})
}

func VideoProxy(c *gin.Context) {
	taskID := c.Param("task_id")
	if taskID == "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "task_id is required")
		return
	}

	userID := c.GetInt("id")
	// Dashboard sessions use the freshly validated role. API keys retain
	// owner/token isolation even when their owner is an administrator.
	var task *model.Task
	var exists bool
	var err error
	if common.IsDashboardAdminSession(c) {
		task, exists, err = model.GetByOnlyTaskId(taskID)
	} else {
		task, exists, err = model.GetByTaskId(userID, taskID)
	}
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to query task %s: %s", taskID, err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to query task")
		return
	}
	if !exists || (!common.IsDashboardAdminSession(c) && !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market)) {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}
	caller := service.MediaTaskCallerFromContext(c)
	if service.DenySeedanceVideoAccessForCaller(task, caller) {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}

	if task.Status != model.TaskStatusSuccess {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Task is not completed yet, current status: %s", task.Status))
		return
	}
	if task.ResultHidden() {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}
	// Legacy video-content routes must not reopen an upscale media proxy,
	// including explicit delivery=proxy. Keep the original task/key scope.
	if constant.IsMediaUpscalePlatform(task.Platform) || task.Platform == constant.TaskPlatformMPSSubtitleErase || task.Platform == constant.TaskPlatformTokenHub3D {
		if caller.TokenID > 0 {
			allowed, checkErr := service.ManagedTaskTokenAllowed(caller, task.PrivateData.TokenId)
			if checkErr != nil {
				logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to verify task %s ownership: %s", taskID, checkErr.Error()))
				videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to verify task access")
				return
			}
			if !allowed {
				videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
				return
			}
		}
		if caller.ModelLimited && !caller.AllowedModels[task.Properties.OriginModelName] {
			videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
			return
		}
		if task.Platform == constant.TaskPlatformTokenHub3D {
			writeTokenHub3DContent(c, task)
		} else if task.Platform == constant.TaskPlatformMPSSubtitleErase {
			writeMPSSubtitleEraseContent(c, task)
		} else {
			writeFalUpscaleContent(c, task)
		}
		return
	}
	if !task.PrivateData.ExternalVideoOutput && !task.PrivateData.DirectVideoDelivery {
		if err := model.EnsureVideoDelivery(model.DB.WithContext(c.Request.Context()), task); err != nil {
			logger.LogWarn(c.Request.Context(), "Original video backup could not be queued")
		}
	}
	if directURL, directState := service.ResolveDirectVideoDelivery(task); directState != service.DirectVideoStateNone {
		switch directState {
		case service.DirectVideoStateHidden:
			videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		case service.DirectVideoStatePending:
			c.Header("Retry-After", "5")
			videoProxyError(c, http.StatusServiceUnavailable, "video_delivery_pending", "Video is being finalized; retry later")
		case service.DirectVideoStateInvalid:
			videoProxyError(c, http.StatusBadGateway, "video_delivery_failed", "Direct video result URL is invalid and cannot be delivered")
		case service.DirectVideoStateReady:
			c.Header("Cache-Control", "no-store")
			c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceDirect)
			c.Redirect(http.StatusFound, directURL)
		}
		return
	}
	if task.PrivateData.VideoDeliveryState != "" && (task.PrivateData.ResultObjectKey == "" || (c.Query("delivery") == "proxy" && task.PrivateData.VideoDeliveryState != "ready")) {
		if task.PrivateData.VideoDeliveryState == "failed" {
			videoProxyError(c, http.StatusBadGateway, "video_delivery_failed", "Video generated but could not be saved; contact support")
			return
		}
		c.Header("Retry-After", "5")
		videoProxyError(c, http.StatusServiceUnavailable, "video_delivery_pending", "Video is being saved; retry later")
		return
	}
	if strings.TrimSpace(task.PrivateData.ResultObjectKey) != "" {
		if c.Query("delivery") != "proxy" {
			cosURL, err := service.COSVideoDeliveryURL(c.Request.Context(), task)
			if err != nil {
				logger.LogWarn(c.Request.Context(), "Optional domestic video copy unavailable; using original delivery")
			}
			if err == nil && cosURL != "" {
				c.Header("Cache-Control", "no-store")
				c.Redirect(http.StatusFound, cosURL)
				return
			}
		}
		if c.Query("delivery") == "proxy" {
			// The object context bounds reads; a separate write deadline also
			// releases the stream when a connected client stops receiving bytes.
			writer := http.NewResponseController(c.Writer)
			_ = writer.SetWriteDeadline(time.Now().Add(service.ManagedVideoProxyTimeout))
			defer func() { _ = writer.SetWriteDeadline(time.Time{}) }()
			reader, meta, err := service.OpenManagedVideoProxy(c.Request.Context(), task.PrivateData.ResultObjectKey)
			if err != nil {
				if errors.Is(err, service.ErrManagedVideoProxyBusy) {
					c.Header("Retry-After", "5")
					videoProxyError(c, http.StatusServiceUnavailable, "video_delivery_busy", "Video delivery is busy; retry later")
				} else if service.IsManagedVideoObjectMissing(err) {
					logger.LogWarn(c.Request.Context(), fmt.Sprintf("Managed video object expired or missing for task %s", taskID))
					videoProxyError(c, http.StatusGone, "video_expired", "历史视频文件已过期清理，如需长期保存请提前下载或转存")
				} else {
					videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to retrieve managed video")
				}
				return
			}
			defer reader.Close()
			contentType := meta.ContentType
			if contentType == "" || contentType == "application/octet-stream" {
				contentType = "video/mp4"
			}
			c.Header("Cache-Control", "private, no-store")
			c.Header("X-Content-Type-Options", "nosniff")
			c.DataFromReader(http.StatusOK, meta.SizeBytes, contentType, io.LimitReader(reader, meta.SizeBytes), nil)
			logger.LogInfo(c.Request.Context(), fmt.Sprintf("managed video proxy task_id=%s bytes=%d", taskID, c.Writer.Size()))
			return
		}
		deliveryURL, err := service.ManagedVideoClientDeliveryURL(c.Request.Context(), task.PrivateData.ResultObjectKey)
		if err != nil {
			if service.IsManagedVideoObjectMissing(err) {
				logger.LogWarn(c.Request.Context(), fmt.Sprintf("Managed video object expired or missing for task %s", taskID))
				videoProxyError(c, http.StatusGone, "video_expired", "历史视频文件已过期清理，如需长期保存请提前下载或转存")
				return
			}
			logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to create managed video URL for task %s: %s", taskID, err.Error()))
			videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to retrieve managed video")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Redirect(http.StatusFound, deliveryURL)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), service.ManagedVideoProxyTimeout)
	defer cancel()
	resp, err := service.OpenVideoTaskContentRange(ctx, task, c.GetHeader("Range"))
	if err != nil {
		logger.LogWarn(c.Request.Context(), "Original video content could not be retrieved")
		videoProxyError(c, http.StatusBadGateway, "video_delivery_unavailable", "Original video content could not be retrieved; retain the original task")
		return
	}
	defer resp.Body.Close()
	copyVideoProxyHeaders(c.Writer.Header(), resp.Header)

	c.Writer.Header().Set("Cache-Control", "private, no-store")
	c.Writer.Header().Set("X-Content-Type-Options", "nosniff")
	if task.Properties.VideoProvider == "laoli" {
		c.Writer.Header().Set("Cache-Control", "private, no-store")
		for _, h := range []string{"Content-Range", "Accept-Ranges"} {
			if v := resp.Header.Get(h); v != "" {
				c.Writer.Header().Set(h, v)
			}
		}
	}
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err = io.Copy(c.Writer, resp.Body); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to stream video content: %s", err.Error()))
	}
}

func copyVideoProxyHeaders(dst, src http.Header) {
	for key, values := range src {
		canonicalKey := http.CanonicalHeaderKey(key)
		if !isAllowedVideoProxyHeader(canonicalKey) {
			continue
		}
		for _, value := range values {
			dst.Add(canonicalKey, value)
		}
	}
}

func isAllowedVideoProxyHeader(key string) bool {
	switch key {
	case "Accept-Ranges",
		"Content-Length",
		"Content-Range",
		"Content-Type",
		"Etag",
		"Last-Modified":
		return true
	default:
		return false
	}
}
