package controller

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"time"
)

func GetVideoHealth(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	h, err := model.ReadVideoHealth(ctx, time.Now())
	c.Header("Cache-Control", "no-store")
	if err != nil {
		c.JSON(503, gin.H{"success": false, "message": "Video health is temporarily unavailable."})
		return
	}
	channels, err := model.ReadVideoChannelHealth(ctx)
	if err != nil {
		c.JSON(503, gin.H{"success": false, "message": "Video health is temporarily unavailable."})
		return
	}
	c.JSON(200, gin.H{"success": true, "data": h, "channels": channels, "poll_metrics_last_hour_this_process": service.VideoPollMetricSnapshot(time.Now()), "due_delay_bucket_upper_ms": []any{1000, 5000, 15000, 30000, 60000, 300000, "+Inf"}, "warnings": service.VideoHealthWarnings(h)})
}

func TestVideoHealthNotification(c *gin.Context) {
	id := common.GetUUID()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if err := service.SendVideoHealthNotice(ctx, "BeefAPI 视频告警测试", "测试标识："+id+"\n本消息用于验证视频异常和恢复通知链路，不代表真实故障。"); err != nil {
		c.JSON(502, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(200, gin.H{"success": true, "test_id": id, "accepted_by_feishu": true})
}
