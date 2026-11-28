package controller

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

type adminRiskReviewActionRequest struct {
	Action        string `json:"action"`
	ReasonSummary string `json:"reason_summary"`
	ExpiresAt     string `json:"expires_at"`
}

type adminRiskModerationKeyRequest struct {
	APIKey string `json:"api_key"`
	Clear  bool   `json:"clear"`
}

func AdminGetRiskModerationProvider(c *gin.Context) {
	common.ApiSuccess(c, gin.H{
		"configured": service.OpenAIModerationProviderConfigured(),
		"base_url":   strings.TrimRight(strings.TrimSpace(setting.RiskControlOpenAIModerationBaseURL), "/"),
		"model":      setting.RiskControlOpenAIModerationModel,
		"timeout_ms": setting.RiskControlOpenAIModerationTimeoutMs,
	})
}

func AdminUpdateRiskModerationAPIKey(c *gin.Context) {
	var req adminRiskModerationKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	value := strings.TrimSpace(req.APIKey)
	if req.Clear {
		value = ""
	} else if value == "" {
		common.ApiErrorMsg(c, "请输入 OpenAI Platform API Key")
		return
	}
	if err := model.UpdateOption("RiskControlOpenAIModerationAPIKey", value); err != nil {
		common.ApiError(c, err)
		return
	}
	AdminGetRiskModerationProvider(c)
}

func AdminTestRiskModerationProvider(c *gin.Context) {
	resp, err := service.TestOpenAIModerationProvider(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	common.ApiSuccess(c, gin.H{
		"id":           resp.Id,
		"model":        resp.Model,
		"result_count": len(resp.Results),
		"flagged":      len(resp.Results) > 0 && resp.Results[0].Flagged,
	})
}

func AdminListRiskEvents(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	filter, err := riskEventAuditFilterFromQuery(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items, total, summary, err := model.ListRiskEventAudit(filter, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"page":      pageInfo.GetPage(),
		"page_size": pageInfo.GetPageSize(),
		"total":     total,
		"items":     items,
		"summary":   summary,
	})
}

func AdminListRiskReviewItems(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	filter, err := riskReviewItemFilterFromQuery(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items, total, err := model.ListRiskReviewItems(filter, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func AdminGetRiskReviewItem(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid review item id")
		return
	}
	item, err := model.GetRiskReviewItemDetailById(id, 20)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if item == nil {
		common.ApiErrorMsg(c, "risk review item not found")
		return
	}
	common.ApiSuccess(c, item)
}

func AdminApplyRiskReviewAction(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid review item id")
		return
	}

	var req adminRiskReviewActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	action := strings.TrimSpace(req.Action)
	if (action == service.RiskReviewAdminActionDisableUserNotify ||
		action == service.RiskReviewAdminActionDisableUserSixHoursNotify) &&
		c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorMsg(c, "仅 root 可停用账号并发送通知")
		return
	}
	expiresAt, err := parseOptionalRiskActionTime(req.ExpiresAt)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	actor := fmt.Sprintf("admin:%d", c.GetInt("id"))
	if err := service.ApplyRiskReviewAction(c, service.RiskReviewActionParams{
		ReviewItemID:  id,
		Action:        action,
		Actor:         actor,
		ReasonSummary: strings.TrimSpace(req.ReasonSummary),
		ExpiresAt:     expiresAt,
	}); err != nil {
		common.ApiError(c, err)
		return
	}

	item, err := model.GetRiskReviewItemById(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, item)
}

func riskReviewItemFilterFromQuery(c *gin.Context) (model.RiskReviewItemFilter, error) {
	filter := model.RiskReviewItemFilter{
		Provider: strings.TrimSpace(c.Query("provider")),
		Signal:   strings.TrimSpace(c.Query("signal")),
		Status:   strings.TrimSpace(c.Query("status")),
	}
	if rawUserID := strings.TrimSpace(c.Query("user_id")); rawUserID != "" {
		userID, err := strconv.Atoi(rawUserID)
		if err != nil || userID <= 0 {
			return filter, fmt.Errorf("invalid user_id")
		}
		filter.UserId = userID
	}
	return filter, nil
}

func riskEventAuditFilterFromQuery(c *gin.Context) (model.RiskEventAuditFilter, error) {
	filter := model.RiskEventAuditFilter{
		Provider:     strings.TrimSpace(c.Query("provider")),
		Source:       strings.TrimSpace(c.Query("source")),
		Signal:       strings.TrimSpace(c.Query("signal")),
		PolicyFamily: strings.TrimSpace(c.Query("policy_family")),
		RequestId:    strings.TrimSpace(c.Query("request_id")),
	}
	if len(filter.Provider) > 32 {
		return filter, fmt.Errorf("invalid provider")
	}
	if len(filter.Source) > 64 {
		return filter, fmt.Errorf("invalid source")
	}
	if len(filter.Signal) > 64 {
		return filter, fmt.Errorf("invalid signal")
	}
	if len(filter.PolicyFamily) > 64 {
		return filter, fmt.Errorf("invalid policy_family")
	}
	if len(filter.RequestId) > 64 {
		return filter, fmt.Errorf("invalid request_id")
	}

	if rawUserID := strings.TrimSpace(c.Query("user_id")); rawUserID != "" {
		userID, err := strconv.Atoi(rawUserID)
		if err != nil || userID <= 0 {
			return filter, fmt.Errorf("invalid user_id")
		}
		filter.UserId = userID
	}
	if rawChannelID := strings.TrimSpace(c.Query("channel_id")); rawChannelID != "" {
		channelID, err := strconv.Atoi(rawChannelID)
		if err != nil || channelID <= 0 {
			return filter, fmt.Errorf("invalid channel_id")
		}
		filter.ChannelId = channelID
	}
	if rawWhitelisted := strings.TrimSpace(c.Query("risk_whitelisted")); rawWhitelisted != "" {
		switch rawWhitelisted {
		case "true":
			value := true
			filter.RiskWhitelisted = &value
		case "false":
			value := false
			filter.RiskWhitelisted = &value
		default:
			return filter, fmt.Errorf("invalid risk_whitelisted")
		}
	}

	if rawSince := strings.TrimSpace(c.Query("since")); rawSince != "" {
		since, err := time.Parse(time.RFC3339, rawSince)
		if err != nil {
			return filter, fmt.Errorf("invalid since")
		}
		filter.Since = &since
	} else if rawSinceDays := strings.TrimSpace(c.Query("since_days")); rawSinceDays != "" {
		sinceDays, err := strconv.Atoi(rawSinceDays)
		if err != nil || sinceDays < 0 || sinceDays > 365 {
			return filter, fmt.Errorf("invalid since_days")
		}
		if sinceDays > 0 {
			since := time.Now().Add(-time.Duration(sinceDays) * 24 * time.Hour)
			filter.Since = &since
		}
	}
	if rawUntil := strings.TrimSpace(c.Query("until")); rawUntil != "" {
		until, err := time.Parse(time.RFC3339, rawUntil)
		if err != nil {
			return filter, fmt.Errorf("invalid until")
		}
		filter.Until = &until
	}
	if filter.Since != nil && filter.Until != nil && filter.Since.After(*filter.Until) {
		return filter, fmt.Errorf("since must not be after until")
	}

	return filter, nil
}

func parseOptionalRiskActionTime(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("invalid expires_at")
	}
	return &parsed, nil
}
