package controller

import (
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// RollbackAllPromotions 清零所有已发放的消费返利（admin-only，无二次确认）。
//
// 前端必须在调用此接口前做 Popconfirm 二次确认。调用成功后返回：
//
//	{ success: true, data: { affected_users, revoked_quota } }
func RollbackAllPromotions(c *gin.Context) {
	affected, revoked, err := model.RollbackAllPromotionGrants()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.SysLog(fmt.Sprintf(
		"admin rolled back promotion grants: affected_users=%d revoked_quota=%d",
		affected, revoked))
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"affected_users": affected,
			"revoked_quota":  revoked,
		},
	})
}

// GetPromotionStats 返回全局返利发放统计（admin-only）。
//
// 返回内容：
//   - total_granted_quota: 累计发放总额（所有周期）
//   - granted_users: 实际拿到返利的 distinct 用户数
//   - claim_rows: promotion_claims 总行数
//   - active_users: 进入过结算流程的 distinct 用户
//   - tier_breakdown: 按当前停留档位（last_tier）分组的人数与额度
//   - period_breakdown: 按周期分组（仅有发放记录的周期），最多 12 条
//   - tiers: 当前活动配置的阶梯（用于前端把 tier_breakdown 与具体阈值/返利对齐）
func GetPromotionStats(c *gin.Context) {
	summary, err := model.GetPromotionStatsSummary()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	setting := operation_setting.GetPromotionSetting()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"total_granted_quota": summary.TotalGrantedQuota,
			"granted_users":       summary.GrantedUsers,
			"claim_rows":          summary.ClaimRows,
			"active_users":        summary.ActiveUsers,
			"tier_breakdown":      summary.TierBreakdown,
			"period_breakdown":    summary.PeriodBreakdown,
			"tiers":               setting.SortedTiers(),
			"quota_per_unit":      common.QuotaPerUnit,
		},
	})
}

func GetSubscriptionBonusStats(c *gin.Context) {
	summary, err := model.GetSubscriptionBonusStatsSummary()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"total_granted_quota": summary.TotalGrantedQuota,
			"granted_claims":      summary.GrantedClaims,
			"granted_users":       summary.GrantedUsers,
			"by_type":             summary.ByType,
			"quota_per_unit":      common.QuotaPerUnit,
		},
	})
}

func ListSubscriptionBonusClaimRecords(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	records, total, err := model.ListSubscriptionBonusClaimRecords(pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items":          records,
			"total":          total,
			"page":           pageInfo.GetPage(),
			"size":           pageInfo.GetPageSize(),
			"quota_per_unit": common.QuotaPerUnit,
		},
	})
}

func GrantExistingActiveSubscriptionBonus(c *gin.Context) {
	summary, err := model.GrantExistingActiveSubscriptionBonuses()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.SysLog(fmt.Sprintf(
		"admin granted existing-active subscription bonus: scanned_users=%d granted_users=%d skipped_users=%d granted_quota=%d",
		summary.ScannedUsers, summary.GrantedUsers, summary.SkippedUsers, summary.GrantedQuota))
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"scanned_users":  summary.ScannedUsers,
			"granted_users":  summary.GrantedUsers,
			"skipped_users":  summary.SkippedUsers,
			"granted_quota":  summary.GrantedQuota,
			"quota_per_unit": common.QuotaPerUnit,
		},
	})
}

// GetPromotionStatus 返回当前用户的消费返利活动进度。
//
// 返回内容包含活动配置（开关、阶梯）、本周期消费基数、已发返利、下一档差额等，
// 前端可据此渲染进度条与阶梯列表。
func GetPromotionStatus(c *gin.Context) {
	setting := operation_setting.GetPromotionSetting()
	tiers := setting.SortedTiers()

	userId := c.GetInt("id")
	now := time.Now()
	inWindow := setting.InWindow(now.Unix())

	resp := gin.H{
		"enabled":    setting.Enabled,
		"in_window":  inWindow,
		"start_at":   setting.StartAt,
		"end_at":     setting.EndAt,
		"tiers":      tiers,
		"period_key": "",
	}

	if !setting.Enabled {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
		return
	}

	periodKey, periodStart, periodEnd := model.CurrentPromotionPeriodKey(now)
	resp["period_key"] = periodKey
	resp["period_start"] = periodStart
	resp["period_end"] = periodEnd

	// 读取当前周期的 claim（不存在则按 0 返回，不做写入）
	claim, err := model.GetOrCreatePromotionClaim(userId, periodKey, periodStart, periodEnd)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	// 为了让展示更实时，用日志最新总消费算一个"预估自费基数"
	totalConsumed, err := model.SumUserConsumeSince(userId, periodStart, periodEnd)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	candidate := totalConsumed - claim.GrantedQuota
	if candidate < 0 {
		candidate = 0
	}
	liveBase := claim.ConsumedBase
	if candidate > liveBase {
		liveBase = candidate
	}

	currentTier := model.PickTier(tiers, liveBase)
	var nextTier *operation_setting.PromotionTier
	if currentTier+1 < len(tiers) {
		t := tiers[currentTier+1]
		nextTier = &t
	}
	remainingToNext := int64(0)
	if nextTier != nil {
		remainingToNext = nextTier.Threshold - liveBase
		if remainingToNext < 0 {
			remainingToNext = 0
		}
	}

	resp["consumed_base"] = liveBase
	resp["granted_quota"] = claim.GrantedQuota
	resp["current_tier"] = currentTier
	resp["next_tier"] = nextTier
	resp["remaining_to_next"] = remainingToNext
	resp["total_consumed"] = totalConsumed

	// 历史周期
	history, _ := model.GetPromotionClaimsForUser(userId, 8)
	resp["history"] = history

	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}
