package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type adminRecordAffiliateRefundFactRequest struct {
	RefundAmount   float64 `json:"refund_amount"`
	Reason         string  `json:"reason"`
	IdempotencyKey string  `json:"idempotency_key"`
}

// AdminRecordAffiliateRefundFact records an already-completed refund for
// enterprise Epay and global Anyway orders. It does not send a provider refund
// and does not change the user's regular wallet.
func AdminRecordAffiliateRefundFact(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "无权操作",
		})
		return
	}

	tradeNo := strings.TrimSpace(c.Param("trade_no"))
	if tradeNo == "" {
		common.ApiErrorMsg(c, "未提供订单号")
		return
	}

	var req adminRecordAffiliateRefundFactRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}

	result, err := model.RecordAdminAffiliateRefundFact(
		c.GetInt("id"),
		tradeNo,
		req.RefundAmount,
		req.Reason,
		req.IdempotencyKey,
	)
	if errors.Is(err, model.ErrAffiliateAdminRefundIdempotencyConflict) {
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
