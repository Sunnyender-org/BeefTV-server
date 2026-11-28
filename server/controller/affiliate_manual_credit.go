package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type adminCreateAffiliateManualCreditRequest struct {
	Quota          int64  `json:"quota"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
	Market         string `json:"market"`
}

type adminReverseAffiliateManualCreditRequest struct {
	Reason string `json:"reason"`
}

func affiliateManualCreditTarget(
	c *gin.Context,
	targetUserId int,
	rootOnly bool,
) (*model.User, bool) {
	myRole := c.GetInt("role")
	if myRole < common.RoleAdminUser {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "无权操作",
		})
		return nil, false
	}
	if rootOnly && myRole != common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return nil, false
	}

	target, err := model.GetUserById(targetUserId, false)
	if err != nil {
		common.ApiError(c, err)
		return nil, false
	}
	if myRole <= target.Role && myRole != common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return nil, false
	}
	return target, true
}

// AdminCreateAffiliateManualCredit records a positive manual affiliate
// commission credit. Amount conversion is intentionally completed by the
// administrator UI; the API accepts only the canonical integer quota.
func AdminCreateAffiliateManualCredit(c *gin.Context) {
	targetUserId, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetUserId <= 0 {
		common.ApiErrorMsg(c, "无效用户")
		return
	}
	if _, ok := affiliateManualCreditTarget(c, targetUserId, false); !ok {
		return
	}

	var req adminCreateAffiliateManualCreditRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if trimmedMarket := strings.ToLower(strings.TrimSpace(req.Market)); trimmedMarket != "" && trimmedMarket != model.WalletMarketDomestic {
		common.ApiErrorMsg(c, "人工补记只用于国内邀请收益")
		return
	}

	result, err := model.CreateAffiliateManualCredit(
		targetUserId,
		c.GetInt("id"),
		req.Quota,
		req.Reason,
		req.IdempotencyKey,
	)
	if errors.Is(err, model.ErrAffiliateManualCreditIdempotencyConflict) {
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
	common.ApiSuccess(c, result)
}

// AdminListAffiliateManualCredits returns the target user's auditable manual
// commission credit ledger.
func AdminListAffiliateManualCredits(c *gin.Context) {
	targetUserId, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetUserId <= 0 {
		common.ApiErrorMsg(c, "无效用户")
		return
	}
	if _, ok := affiliateManualCreditTarget(c, targetUserId, false); !ok {
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}
	credits, total, err := model.ListAffiliateManualCredits(
		targetUserId,
		(page-1)*size,
		size,
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items": credits,
		"total": total,
		"page":  page,
		"size":  size,
	})
}

// AdminReverseAffiliateManualCredit is root-only and reverses exactly one
// granted ledger entry. It cannot perform an arbitrary or partial deduction.
func AdminReverseAffiliateManualCredit(c *gin.Context) {
	targetUserId, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetUserId <= 0 {
		common.ApiErrorMsg(c, "无效用户")
		return
	}
	if _, ok := affiliateManualCreditTarget(c, targetUserId, true); !ok {
		return
	}
	creditId, err := strconv.Atoi(c.Param("credit_id"))
	if err != nil || creditId <= 0 {
		common.ApiErrorMsg(c, "无效返佣补记流水")
		return
	}

	var req adminReverseAffiliateManualCreditRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	result, err := model.ReverseAffiliateManualCredit(
		targetUserId,
		creditId,
		c.GetInt("id"),
		req.Reason,
	)
	if errors.Is(err, model.ErrAffiliateManualCreditReverseStateConflict) {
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
	common.ApiSuccess(c, result)
}
