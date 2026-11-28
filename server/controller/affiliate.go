package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func requestAffiliateMarket(c *gin.Context) string {
	return model.NormalizeAffiliateMarket(middleware.GetSiteContext(c).Market)
}

func parseAdminAffiliateMarket(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return model.WalletMarketDomestic, true
	}
	market := model.NormalizeAffiliateMarket(trimmed)
	if trimmed != market {
		return "", false
	}
	return market, true
}

// maskEmail 把邮箱打码：首字符可见，本地部剩余替换成 *，域名保留。
//
//	"alice@example.com" → "a****@example.com"
//	"ab@x.com"         → "a*@x.com"
//	"a@x.com"          → "a@x.com"
//	"bad"              → "***" (fallback)
func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	at := strings.LastIndex(email, "@")
	if at <= 0 {
		return "***"
	}
	local := email[:at]
	domain := email[at:]
	if len(local) <= 1 {
		return local + domain
	}
	return string(local[0]) + strings.Repeat("*", len(local)-1) + domain
}

// GetAffiliateSummary 返回当前用户的返佣汇总信息，包含返佣比例与累计统计。
//
// 比例优先级与 RewardInviterForTopup 保持一致：
//
//	user.AffRateOverride (per-user) > common.QuotaForInviterRate (global)
//
// 这样 admin 在用户编辑里设置的覆盖比例，在被邀请人页面会立刻显示出来。
func GetAffiliateSummary(c *gin.Context) {
	id := c.GetInt("id")
	market := requestAffiliateMarket(c)
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	resolved, err := model.ResolveAffiliateRate(id, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	balance, err := model.GetAffiliateBalance(id, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	withdrawnQuota, err := model.GetAffiliateWithdrawnQuotaForMarket(id, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	transferredQuota, err := model.GetAffiliateTransferredQuotaForMarket(id, market)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	inviteCount, err := model.CountInviteesByInviterId(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	inviteBonus := 0
	inviteeBonus := 0
	if !model.IsOverseasAffiliateMarket(market) {
		inviteBonus = common.QuotaForInviter
		inviteeBonus = common.QuotaForInvitee
	}
	firstTopupSummary, _ := model.GetFirstTopupReferralSummary(id, market)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"market":                    market,
			"currency":                  model.AffiliateCurrencyForMarket(market),
			"rate":                      resolved.Rate,
			"rate_overridden":           resolved.Overridden,
			"default_rate":              model.DefaultAffiliateRate(market),
			"invite_bonus":              inviteBonus,
			"invitee_bonus":             inviteeBonus,
			"aff_code":                  user.AffCode,
			"aff_count":                 inviteCount,
			"aff_quota":                 balance.AffQuota,
			"aff_history_quota":         balance.AffHistory,
			"aff_debt_quota":            balance.AffDebt,
			"aff_withdrawn_quota":       withdrawnQuota,
			"aff_transferred_quota":     transferredQuota,
			"first_topup_min_quota":     firstTopupSummary.MinQuota,
			"first_topup_reward_quota":  firstTopupSummary.RewardQuota,
			"first_topup_pending_quota": firstTopupSummary.PendingQuota,
			"first_topup_granted_quota": firstTopupSummary.GrantedQuota,
			"first_topup_pending_count": firstTopupSummary.PendingCount,
			"first_topup_granted_count": firstTopupSummary.GrantedCount,
			"invited_first_topup_reward": firstTopupSummary.AsInvitee,
		},
	})
}

// ListAffiliateInvitees 返回当前用户邀请的用户列表（分页）。
// 邮箱会被打码，避免 inviter 看到被邀请者完整的私人邮箱地址。
func ListAffiliateInvitees(c *gin.Context) {
	id := c.GetInt("id")
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}

	_, _ = model.SettleDueFirstTopupReferralRewardsForUser(id, common.GetTimestamp())

	invitees, total, err := model.ListInviteesByInviterId(id, (page-1)*size, size)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	inviteeIDs := make([]int, 0, len(invitees))
	for _, inv := range invitees {
		inviteeIDs = append(inviteeIDs, inv.Id)
	}
	market := requestAffiliateMarket(c)
	firstTopupMap, _ := model.GetFirstTopupRewardsByInviteeIDs(id, market, inviteeIDs)

	items := make([]gin.H, 0, len(invitees))
	for _, inv := range invitees {
		firstTopupStatus := "waiting"
		var firstTopupRewardQuota, firstTopupEligibleAt, firstTopupGrantedAt int64
		if reward, ok := firstTopupMap[inv.Id]; ok {
			firstTopupStatus = reward.Status
			firstTopupRewardQuota = reward.InviterRewardQuota
			firstTopupEligibleAt = reward.EligibleAt
			firstTopupGrantedAt = reward.GrantedAt
		}
		items = append(items, gin.H{
			"id":                       inv.Id,
			"username":                 inv.Username,
			"display_name":             inv.DisplayName,
			"email_masked":             maskEmail(inv.Email),
			"used_quota":               inv.UsedQuota,
			"request_count":            inv.RequestCount,
			"first_topup_status":       firstTopupStatus,
			"first_topup_reward_quota": firstTopupRewardQuota,
			"first_topup_eligible_at":  firstTopupEligibleAt,
			"first_topup_granted_at":   firstTopupGrantedAt,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items": items,
			"total": total,
			"page":  page,
			"size":  size,
		},
	})
}

// ListAffiliateRewards 返回当前用户收到的返佣 / 邀请奖励日志（分页）。
// 数据源是 logs 表，匹配 "%返佣%" / "%邀请用户%赠送%" 的系统日志。
func ListAffiliateRewards(c *gin.Context) {
	id := c.GetInt("id")
	market := requestAffiliateMarket(c)
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}

	if model.IsOverseasAffiliateMarket(market) {
		ledgers, total, err := model.ListAffiliateLedgers(id, market, (page-1)*size, size)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		items := make([]gin.H, 0, len(ledgers))
		for _, row := range ledgers {
			items = append(items, gin.H{
				"id":         row.Id,
				"created_at": row.CreatedAt,
				"content":    row.Content,
				"kind":       row.Kind,
				"amount":     row.Amount,
			})
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"items": items,
				"total": total,
				"page":  page,
				"size":  size,
			},
		})
		return
	}

	logs, total, err := model.ListAffiliateRewardLogs(id, (page-1)*size, size)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items := make([]gin.H, 0, len(logs))
	for _, lg := range logs {
		items = append(items, gin.H{
			"id":         lg.Id,
			"created_at": lg.CreatedAt,
			"content":    lg.Content,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items": items,
			"total": total,
			"page":  page,
			"size":  size,
		},
	})
}

// ListAffiliateWithdrawals 返回当前用户的邀请收益提现明细。
func ListAffiliateWithdrawals(c *gin.Context) {
	id := c.GetInt("id")
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}

	withdrawals, total, err := model.ListAffiliateWithdrawalsForMarket(id, requestAffiliateMarket(c), (page-1)*size, size)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items := make([]gin.H, 0, len(withdrawals))
	for _, w := range withdrawals {
		items = append(items, gin.H{
			"id":         w.Id,
			"created_at": w.CreatedAt,
			"amount":     w.Amount,
			"status":     w.Status,
			"remark":     w.Remark,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items": items,
			"total": total,
			"page":  page,
			"size":  size,
		},
	})
}

// ListAffiliateTransfers 返回当前用户的邀请收益划转到余额明细。
func ListAffiliateTransfers(c *gin.Context) {
	id := c.GetInt("id")
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}

	transfers, total, err := model.ListAffiliateTransfersForMarket(id, requestAffiliateMarket(c), (page-1)*size, size)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items := make([]gin.H, 0, len(transfers))
	for _, transfer := range transfers {
		items = append(items, gin.H{
			"id":         transfer.Id,
			"created_at": transfer.CreatedAt,
			"amount":     transfer.Amount,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items": items,
			"total": total,
			"page":  page,
			"size":  size,
		},
	})
}

type AdminCreateAffiliateWithdrawalRequest struct {
	Quota          int    `json:"quota" binding:"required"`
	Remark         string `json:"remark"`
	Market         string `json:"market"`
	IdempotencyKey string `json:"idempotency_key"`
}

// AdminCreateAffiliateWithdrawal 记录管理员已线下结算的邀请收益提现。
func AdminCreateAffiliateWithdrawal(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "无权操作",
		})
		return
	}

	targetUserId, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetUserId <= 0 {
		common.ApiErrorMsg(c, "无效用户")
		return
	}

	req := AdminCreateAffiliateWithdrawalRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}

	market, ok := parseAdminAffiliateMarket(req.Market)
	if !ok {
		common.ApiErrorMsg(c, "无效市场")
		return
	}

	withdrawal, err := model.CreateAffiliateWithdrawalForMarketWithKey(targetUserId, c.GetInt("id"), req.Quota, req.Remark, market, req.IdempotencyKey)
	if errors.Is(err, model.ErrAffiliateIdempotencyConflict) {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, withdrawal)
}

type AdminCancelFirstTopupRewardRequest struct {
	Reason string `json:"reason"`
}

func AdminCancelFirstTopupReferralReward(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "无权操作",
		})
		return
	}
	rewardID, err := strconv.Atoi(c.Param("id"))
	if err != nil || rewardID <= 0 {
		common.ApiErrorMsg(c, "无效奖励记录")
		return
	}
	req := AdminCancelFirstTopupRewardRequest{}
	_ = c.ShouldBindJSON(&req)
	updated, err := model.AdminCancelFirstTopupReferralReward(c.GetInt("id"), rewardID, req.Reason)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, updated)
}
