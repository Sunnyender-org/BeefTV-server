package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type rechargeDiscountGrantRequest struct {
	UserIDs []int `json:"user_ids"`
}

func GetSelfRechargeDiscount(c *gin.Context) {
	respondRechargeDiscount(c, c.GetInt("id"), false)
}

func MarkSelfRechargeDiscountSeen(c *gin.Context) {
	status, err := model.MarkUserRechargeDiscountSeen(c.GetInt("id"))
	if err != nil {
		writeRechargeDiscountError(c, err)
		return
	}
	writeRechargeDiscountStatus(c, status, false)
}

func GetUserRechargeDiscounts(c *gin.Context) {
	ids, err := parseRechargeDiscountUserIDsQuery(c.Query("user_ids"))
	if err != nil {
		writeRechargeDiscountError(c, err)
		return
	}
	statuses, err := model.GetUserRechargeDiscountStatuses(ids)
	if err != nil {
		writeRechargeDiscountError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": statuses})
}

func GrantUserRechargeDiscounts(c *gin.Context) {
	var req rechargeDiscountGrantRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request"})
		return
	}
	statuses, err := model.GrantUserRechargeDiscounts(req.UserIDs, c.GetInt("id"), c.GetInt("role"))
	if err != nil {
		writeRechargeDiscountError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": statuses})
}

func respondRechargeDiscount(c *gin.Context, userID int, includeUserID bool) {
	status, err := model.GetUserRechargeDiscountStatus(userID)
	if err != nil {
		writeRechargeDiscountError(c, err)
		return
	}
	writeRechargeDiscountStatus(c, status, includeUserID)
}

func writeRechargeDiscountStatus(c *gin.Context, status model.UserRechargeDiscountStatus, includeUserID bool) {
	if !includeUserID {
		status.UserID = 0
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": status})
}

func parseRechargeDiscountUserIDsQuery(raw string) ([]int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, model.ErrRechargeDiscountEmptyBatch
	}
	parts := strings.Split(raw, ",")
	ids := make([]int, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		id, err := strconv.Atoi(part)
		if err != nil {
			return nil, model.ErrRechargeDiscountInvalidUser
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func writeRechargeDiscountError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrRechargeDiscountForbidden):
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": err.Error()})
	case errors.Is(err, model.ErrRechargeDiscountEmptyBatch),
		errors.Is(err, model.ErrRechargeDiscountBatchTooLarge),
		errors.Is(err, model.ErrRechargeDiscountInvalidUser),
		errors.Is(err, model.ErrRechargeDiscountUserNotFound):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
	default:
		common.ApiError(c, err)
	}
}
