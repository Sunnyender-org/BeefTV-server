package controller

// Internal admin endpoint to fire all 4 transactional email templates at a
// target address. Used for manual QA after Slice A-D — visually verify the
// rendered output across QQ Mail / Gmail / Outlook etc. Root-only.
//
// Sample data is deliberately realistic (中文 tier names, plausible amounts,
// future expiry date) so the rendered email looks like a real one rather
// than an obvious placeholder.

import (
	"strings"

	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type emailPreviewRequest struct {
	To []string `json:"to"`
}

func PreviewTransactionalEmails(c *gin.Context) {
	var req emailPreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.To) == 0 {
		c.JSON(200, gin.H{
			"success": false,
			"message": "请在 body 提供 to: [email,...]",
		})
		return
	}
	// De-dupe + trim
	seen := map[string]bool{}
	targets := make([]string, 0, len(req.To))
	for _, raw := range req.To {
		addr := strings.TrimSpace(raw)
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		targets = append(targets, addr)
	}
	if len(targets) == 0 {
		c.JSON(200, gin.H{"success": false, "message": "no valid recipient"})
		return
	}

	// Fire all 4 templates per target. Senders are async (gopool.Go) so this
	// returns immediately.
	for _, to := range targets {
		// A — 注册欢迎
		service.SendWelcomeEmail(to)
		// B — 充值到账(模拟 ¥100 -> $14 到账,新余额 $48.50)
		service.SendTopUpSuccessEmail(to, "100.00", "14", "TEST20260524001", "48.50")
		// C — 订阅激活(精选会员,$5/天)
		service.SendSubscriptionSuccessEmail(to, "精选会员", "$5.00")
		// D — 到期提醒(精选会员,3 天后到期)
		service.SendExpiryReminderEmail(to, "精选会员", "2026-05-27", "3")
	}

	c.JSON(200, gin.H{
		"success":    true,
		"message":    "已派发(异步)",
		"recipients": targets,
		"templates":  []string{"welcome", "topup", "subscription", "expiry"},
	})
}
