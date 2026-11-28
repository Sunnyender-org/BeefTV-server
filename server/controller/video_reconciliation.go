package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ReconcileVideoTask(c *gin.Context) {
	var req struct {
		TaskID     string `json:"task_id"`
		UpstreamID string `json:"upstream_task_id"`
		Reason     string `json:"reason"`
		Action     string `json:"action"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Reason) < 10 || len(req.Reason) > 1000 || strings.TrimSpace(req.TaskID) == "" || len(req.TaskID) > 191 || len(req.UpstreamID) > 191 || (req.Action != "attach" && req.Action != "confirm_failure" && req.Action != "retry_delivery" && req.Action != "refund_unresolved") {
		c.JSON(400, gin.H{"success": false, "message": "Provide task_id, action (attach, confirm_failure, retry_delivery or refund_unresolved), and 10–1000 characters of evidence or an approved refund decision."})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if req.Action == "refund_unresolved" {
		task, result, err := model.RefundUnresolvedVideoTask(ctx, req.TaskID, req.UpstreamID, req.Reason, c.GetInt("id"))
		if err != nil {
			c.JSON(409, gin.H{"success": false, "message": err.Error()})
			return
		}
		service.RecordTaskBillingCommit(ctx, &task, result, model.VideoResultUnavailableRefundedMessage)
		c.JSON(200, gin.H{"success": true, "task_id": task.TaskID, "status": task.Status.ToVideoStatus(), "billing_state": task.PrivateData.BillingState, "refunded_quota": -result.AppliedDelta})
		return
	}
	if req.Action == "retry_delivery" {
		state, err := model.RetryFailedVideoDelivery(model.DB.WithContext(ctx), strings.TrimSpace(req.TaskID))
		if err != nil {
			c.JSON(409, gin.H{"success": false, "message": "Video delivery cannot be retried; verify the source host and task state."})
			return
		}
		model.RecordLog(c.GetInt("id"), model.LogTypeSystem, fmt.Sprintf("Retry video delivery task=%s state=%s", strings.TrimSpace(req.TaskID), state))
		c.JSON(200, gin.H{"success": true, "task_id": strings.TrimSpace(req.TaskID), "delivery_status": state})
		return
	}
	task, result, err := model.ReconcileVideoTask(ctx, strings.TrimSpace(req.TaskID), strings.TrimSpace(req.UpstreamID), req.Reason, c.GetInt("id"), req.Action == "confirm_failure")
	if err != nil {
		c.JSON(409, gin.H{"success": false, "message": err.Error()})
		return
	}
	service.RecordTaskBillingCommit(ctx, &task, result, "operator-confirmed video reconciliation")
	c.JSON(200, gin.H{"success": true, "task_id": task.TaskID, "status": task.Status.ToVideoStatus()})
}
