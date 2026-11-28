package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// The provider posts its own task record here. Callback bodies are small
// (task id, status, result URL, usage), and nothing in them can move money.
const maxVideoCallbackBodyBytes = 64 << 10

// VideoCallback accepts per-task signed webhook callbacks from video/image
// providers (Volcengine, BytePlus, Kling, Vidu, Hailuo/MiniMax, fal.ai, etc.).
//
// It is necessarily unauthenticated: the provider cannot hold a session. The
// signed task URL is therefore the credential, and the body is used only to
// attach a missing upstream task id or wake the authoritative poller early.
func VideoCallback(c *gin.Context) {
	taskID := strings.TrimSpace(c.Param("task_id"))
	attempt := 0
	if raw := c.Query("attempt"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		attempt = value
	}
	if !service.VerifyVideoCallbackAttemptSignature(taskID, attempt, strings.TrimSpace(c.Query("sig"))) {
		// Never reveal whether the task exists to an unsigned caller.
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "unknown task"})
		return
	}
	body, ok := readBoundedCallbackBody(c)
	if !ok {
		return
	}
	event, err := service.ParseProviderCallbackPayload(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "callback requires the upstream task id"})
		return
	}
	if event.Challenge != "" && event.UpstreamID == "" {
		c.JSON(http.StatusOK, gin.H{"challenge": event.Challenge})
		return
	}
	if event.UpstreamID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "callback requires the upstream task id"})
		return
	}
	handleTaskCallbackAcceptance(c, taskID, attempt, event)
}

// ProviderCallback accepts static account/SubApp-level webhooks (such as
// Tencent Cloud VOD NotificationUrl) signed by provider route.
func ProviderCallback(c *gin.Context) {
	provider := strings.ToLower(strings.TrimSpace(c.Param("provider")))
	if !service.VerifyProviderCallbackRouteSignature(provider, strings.TrimSpace(c.Query("sig"))) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "unknown task"})
		return
	}
	body, ok := readBoundedCallbackBody(c)
	if !ok {
		return
	}
	event, err := service.ParseProviderCallbackPayload(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid callback body"})
		return
	}
	if event.Challenge != "" && event.UpstreamID == "" {
		c.JSON(http.StatusOK, gin.H{"challenge": event.Challenge})
		return
	}
	if event.UpstreamID == "" {
		if event.EventType != "" && !service.IsActionableProviderCallbackEventType(event.EventType) {
			c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "callback requires the upstream task id"})
		return
	}
	if taskID, attempt, ok := service.ParseSignedTaskCallbackContext(event.SessionContext); ok {
		handleTaskCallbackAcceptance(c, taskID, attempt, event)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	ctx = model.WithVideoCallbackStatus(ctx, event.Status)
	task, woke, err := service.WakeProviderCallbackByUpstreamID(ctx, provider, event.UpstreamID)
	if err != nil {
		common.SysError("provider callback failed for " + provider + ": " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "callback could not be recorded"})
		return
	}
	if woke {
		c.JSON(http.StatusOK, gin.H{"success": true, "task_id": task.TaskID, "woke": true})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true})
}

// GetProviderCallbackURLs returns signed static webhook URLs for account/SubApp
// callback configuration (such as Tencent Cloud VOD NotificationUrl). Restricted
// to RootAuth; signed URLs are never logged to stdout.
func GetProviderCallbackURLs(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	vodURL := service.ProviderCallbackURL("vod")
	mpsURL := service.ProviderCallbackURL("mps")
	if vodURL == "" || mpsURL == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "provider callback URLs require a configured server address and stable signing secret",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"vod": vodURL,
			"mps": mpsURL,
		},
	})
}

func readBoundedCallbackBody(c *gin.Context) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxVideoCallbackBodyBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unreadable callback body"})
		return nil, false
	}
	if len(body) > maxVideoCallbackBodyBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "message": "callback body too large"})
		return nil, false
	}
	return body, true
}

func handleTaskCallbackAcceptance(c *gin.Context, taskID string, attempt int, event service.ProviderCallbackEvent) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	ctx = model.WithVideoCallbackAttempt(ctx, attempt)
	ctx = model.WithVideoCallbackStatus(ctx, event.Status)
	task, attached, err := service.AcceptVideoCallbackTask(ctx, taskID, event.UpstreamID)
	switch {
	case err == nil:
		if task.Status == model.TaskStatusFailure && task.PrivateData.BillingState == model.TaskBillingRefunded && task.FailReason == model.VideoResultUnavailableRefundedMessage {
			if lateErr := model.RecordLateVideoCallback(ctx, task.ID, event.UpstreamID, event.Status); lateErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "callback could not be recorded"})
				return
			}
			c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true, "status": "failed"})
			return
		}
		if attached {
			common.SysLog("video callback attached task=" + task.TaskID + " upstream=" + strings.TrimSpace(event.UpstreamID) + " status=" + strings.TrimSpace(event.Status))
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "task_id": task.TaskID, "status": task.Status.ToVideoStatus()})
	case errors.Is(err, model.ErrVideoCallbackTaskNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "unknown task"})
	case errors.Is(err, model.ErrVideoTaskNotAwaitingAcceptance):
		common.SysError("video callback for a task that no longer awaits acceptance: " + taskID)
		if lateErr := model.RecordLateVideoCallback(ctx, task.ID, event.UpstreamID, event.Status); lateErr != nil {
			common.SysError("video late callback could not be recorded for task " + taskID)
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "ignored": true})
	case errors.Is(err, model.ErrVideoCallbackIdentityMismatch):
		common.SysError("video callback identity mismatch for task " + taskID)
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "upstream identity mismatch"})
	default:
		common.SysError("video callback failed for task " + taskID + ": " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "callback could not be recorded"})
	}
}
