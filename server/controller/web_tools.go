package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const webToolRequestBodyLimit = 64 * 1024

type webToolBillingLease struct {
	userID           int
	tokenID          int
	tokenKey         string
	tokenName        string
	walletMarket     string
	teamID           int
	teamPublicID     string
	teamBillingMonth string
	usingGroup       string
	quota            int
	priceCNY         float64
	reserved         bool
}

func writeWebToolError(c *gin.Context, status int, errType, code, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
			"code":    code,
		},
	})
}

func decodeWebToolJSON(c *gin.Context, dst any) error {
	if c.Request == nil || c.Request.Body == nil {
		return errors.New("request body is required")
	}
	limited := io.LimitReader(c.Request.Body, webToolRequestBodyLimit+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return errors.New("failed to read request body")
	}
	if len(raw) > webToolRequestBodyLimit {
		return errors.New("request body too large")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("request body is required")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("invalid json body")
	}
	return nil
}

func ensureEnterpriseWebToolMarket(c *gin.Context) bool {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		writeWebToolError(c, http.StatusNotFound, "invalid_request_error", "not_found", "Not found")
		return false
	}
	if scope := strings.TrimSpace(c.GetString("token_site_scope")); scope != "" && scope != model.WalletMarketEnterprise {
		writeWebToolError(c, http.StatusForbidden, "permission_error", "key_site_mismatch", "当前 API Key 仅限所属站点使用")
		return false
	}
	return true
}

func checkWebToolModelAllowed(c *gin.Context, modelName string) bool {
	if model.TeamModelExcluded(common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels), modelName) {
		return false
	}
	limited, allow := service.TokenModelAllowlist(c)
	if !limited {
		return true
	}
	return allow[modelName]
}

func reserveWebToolBilling(c *gin.Context, priceCNY float64) (*webToolBillingLease, int, string, string) {
	lease := &webToolBillingLease{
		userID:       c.GetInt("id"),
		tokenID:      c.GetInt("token_id"),
		tokenKey:     c.GetString("token_key"),
		tokenName:    c.GetString("token_name"),
		walletMarket: model.WalletMarketEnterprise,
		teamID:       common.GetContextKeyInt(c, constant.ContextKeyTeamId),
		teamPublicID: common.GetContextKeyString(c, constant.ContextKeyTeamPublicId),
		usingGroup:   common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		quota:        service.WebToolsQuotaForCNY(priceCNY),
		priceCNY:     priceCNY,
	}
	if lease.userID <= 0 {
		return nil, http.StatusUnauthorized, "unauthorized", "鉴权失败，请重新登录或检查 API Key"
	}
	if lease.teamID > 0 {
		bm, err := model.ReserveWebToolTeamQuota(lease.teamID, lease.userID, lease.tokenID, lease.tokenKey, lease.quota, time.Now())
		if err != nil {
			if errors.Is(err, model.ErrBeefTVTeamMemberFrozen) ||
				errors.Is(err, model.ErrBeefTVTeamInactive) ||
				errors.Is(err, model.ErrBeefTVTeamMemberNotFound) ||
				errors.Is(err, model.ErrBeefTVTeamNotFound) {
				return nil, http.StatusForbidden, "access_denied", err.Error()
			}
			if errors.Is(err, model.ErrTokenQuotaInsufficient) {
				return nil, http.StatusPaymentRequired, "insufficient_user_quota", "当前 API Key 可用额度不足"
			}
			if errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient) || errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded) {
				return nil, http.StatusPaymentRequired, "insufficient_user_quota", err.Error()
			}
			common.SysError(fmt.Sprintf("web tools team preconsume failed user=%d team=%d token=%d err=%v", lease.userID, lease.teamID, lease.tokenID, err))
			return nil, http.StatusInternalServerError, "billing_error", "额度预扣失败，请稍后重试"
		}
		lease.teamBillingMonth = bm
		lease.reserved = true
		return lease, 0, "", ""
	}
	if lease.quota <= 0 {
		return lease, 0, "", ""
	}
	if err := model.ReserveWebToolQuota(lease.userID, lease.tokenID, lease.tokenKey, lease.walletMarket, lease.quota); err != nil {
		if errors.Is(err, model.ErrTokenQuotaInsufficient) {
			return nil, http.StatusPaymentRequired, "insufficient_user_quota", "当前 API Key 可用额度不足"
		}
		if errors.Is(err, model.ErrInsufficientWalletQuota) {
			return nil, http.StatusPaymentRequired, "insufficient_user_quota", "账户余额不足，请先充值后再使用"
		}
		common.SysError(fmt.Sprintf("web tools preconsume failed user=%d token=%d market=%s err=%v", lease.userID, lease.tokenID, lease.walletMarket, err))
		return nil, http.StatusInternalServerError, "billing_error", "额度预扣失败，请稍后重试"
	}
	lease.reserved = true
	return lease, 0, "", ""
}

func (l *webToolBillingLease) refund(reason string) {
	if l == nil || !l.reserved {
		return
	}
	l.reserved = false
	if l.teamID > 0 {
		if err := model.RefundWebToolTeamQuota(l.teamID, l.userID, l.tokenID, l.tokenKey, l.teamBillingMonth, l.quota, time.Now()); err != nil {
			common.SysError(fmt.Sprintf("web tools team refund failed user=%d team=%d token=%d quota=%d reason=%s err=%v", l.userID, l.teamID, l.tokenID, l.quota, reason, err))
		}
		return
	}
	if l.quota <= 0 {
		return
	}
	if err := model.RefundWebToolQuota(l.userID, l.tokenID, l.tokenKey, l.walletMarket, l.quota); err != nil {
		common.SysError(fmt.Sprintf("web tools refund failed user=%d token=%d market=%s quota=%d reason=%s err=%v", l.userID, l.tokenID, l.walletMarket, l.quota, reason, err))
	}
}

func (l *webToolBillingLease) settle(c *gin.Context, modelName, content, upstreamProvider string, started time.Time, other map[string]any) {
	if l == nil {
		return
	}
	l.reserved = false
	if l.teamID <= 0 {
		model.UpdateUserUsedQuotaAndRequestCountForMarket(l.userID, l.walletMarket, l.quota)
	}
	if other == nil {
		other = map[string]any{}
	}
	other["model_price"] = l.priceCNY
	other["group_ratio"] = 1.0
	other["billing_currency"] = "CNY"
	if l.teamID > 0 {
		other["billing_source"] = service.BillingSourceTeam
		other["team_id"] = l.teamID
		if l.teamPublicID != "" {
			other["team_public_id"] = l.teamPublicID
		}
		other["team_quota_deducted"] = l.quota
	}
	service.AttachAdminMetadataToOther(c, other)
	// Keep internal upstream provider strictly inside admin_info so customer-facing
	// /api/log/self responses strip it automatically via formatUserLogs.
	if upstreamProvider != "" {
		adminInfo, ok := other["admin_info"].(map[string]any)
		if !ok || adminInfo == nil {
			adminInfo = map[string]any{}
		}
		adminInfo["upstream_provider"] = upstreamProvider
		other["admin_info"] = adminInfo
	}

	useSec := int(time.Since(started).Seconds())
	model.RecordConsumeLog(c, l.userID, model.RecordConsumeLogParams{
		ModelName:      modelName,
		TokenName:      l.tokenName,
		Quota:          l.quota,
		Content:        content,
		TokenId:        l.tokenID,
		UseTimeSeconds: useSec,
		Group:          l.usingGroup,
		Other:          other,
	})
}

// ToolWebSearch handles POST /v1/tools/search (Enterprise / BeefTV CNY wallet only).
func ToolWebSearch(c *gin.Context) {
	started := time.Now()
	if !ensureEnterpriseWebToolMarket(c) {
		return
	}
	var req service.WebToolSearchRequest
	if err := decodeWebToolJSON(c, &req); err != nil {
		writeWebToolError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	normalized, err := service.NormalizeWebToolSearchRequest(req)
	if err != nil {
		writeWebToolError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	if !service.WebToolsSearchConfigured() {
		writeWebToolError(c, http.StatusServiceUnavailable, "service_unavailable", "web_search_not_configured", "联网搜索服务尚未配置，请稍后再试")
		return
	}
	if !checkWebToolModelAllowed(c, service.WebSearchModelName) {
		writeWebToolError(c, http.StatusForbidden, "permission_error", "model_not_allowed", "当前 API Key 未开放联网搜索权限")
		return
	}

	priceCNY := service.WebToolsSearchPriceCNY()
	lease, errStatus, errCode, errMsg := reserveWebToolBilling(c, priceCNY)
	if errStatus != 0 {
		writeWebToolError(c, errStatus, "billing_error", errCode, errMsg)
		return
	}
	defer lease.refund("aborted")

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	resp, err := service.ExecuteWebToolSearchNormalized(ctx, normalized)
	if err != nil {
		lease.refund("upstream_error")
		if errors.Is(err, service.ErrWebToolNotConfigured) {
			writeWebToolError(c, http.StatusServiceUnavailable, "service_unavailable", "web_search_not_configured", "联网搜索服务尚未配置，请稍后再试")
			return
		}
		if errors.Is(err, service.ErrWebToolRateLimited) {
			writeWebToolError(c, http.StatusTooManyRequests, "rate_limit_error", "web_search_rate_limited", "联网搜索请求过于频繁，未扣除费用，请稍后重试")
			return
		}
		writeWebToolError(c, http.StatusBadGateway, "upstream_error", "web_search_upstream_failed", "联网搜索上游暂时不可用，未扣除费用，请稍后重试")
		return
	}

	// Empty search results are not billed (matches DeepSeek & industry convention).
	if len(resp.Results) == 0 {
		lease.refund("empty_results")
		c.JSON(http.StatusOK, resp)
		return
	}

	lease.settle(c, service.WebSearchModelName, fmt.Sprintf("联网搜索（返回 %d 条）", len(resp.Results)), resp.Provider, started, map[string]any{
		"tool_type":    "web_search",
		"result_count": len(resp.Results),
	})
	c.JSON(http.StatusOK, resp)
}

// ToolWebFetch handles POST /v1/tools/fetch (Enterprise / BeefTV CNY wallet only).
func ToolWebFetch(c *gin.Context) {
	started := time.Now()
	if !ensureEnterpriseWebToolMarket(c) {
		return
	}
	var req service.WebToolFetchRequest
	if err := decodeWebToolJSON(c, &req); err != nil {
		writeWebToolError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	if !service.WebToolsFetchConfigured() {
		writeWebToolError(c, http.StatusServiceUnavailable, "service_unavailable", "web_fetch_not_configured", "网页读取服务尚未配置，请稍后再试")
		return
	}
	if !checkWebToolModelAllowed(c, service.WebFetchModelName) {
		writeWebToolError(c, http.StatusForbidden, "permission_error", "model_not_allowed", "当前 API Key 未开放网页读取权限")
		return
	}
	normalizedURL, err := service.ValidateWebToolFetchURL(c.Request.Context(), req.URL)
	if err != nil {
		writeWebToolError(c, http.StatusBadRequest, "invalid_request_error", "invalid_fetch_url", "目标链接无效或不允许访问内网地址")
		return
	}

	priceCNY := service.WebToolsFetchPriceCNY()
	lease, errStatus, errCode, errMsg := reserveWebToolBilling(c, priceCNY)
	if errStatus != 0 {
		writeWebToolError(c, errStatus, "billing_error", errCode, errMsg)
		return
	}
	defer lease.refund("aborted")

	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	resp, err := service.ExecuteWebToolFetchValidated(ctx, normalizedURL)
	if err != nil {
		lease.refund("upstream_error")
		if errors.Is(err, service.ErrWebToolNotConfigured) {
			writeWebToolError(c, http.StatusServiceUnavailable, "service_unavailable", "web_fetch_not_configured", "网页读取服务尚未配置，请稍后再试")
			return
		}
		if errors.Is(err, service.ErrWebToolRateLimited) {
			writeWebToolError(c, http.StatusTooManyRequests, "rate_limit_error", "web_fetch_rate_limited", "网页读取请求过于频繁，未扣除费用，请稍后重试")
			return
		}
		writeWebToolError(c, http.StatusBadGateway, "upstream_error", "web_fetch_upstream_failed", "网页读取失败，未扣除费用，请稍后重试")
		return
	}

	contentChars := utf8.RuneCountInString(resp.Content)
	lease.settle(c, service.WebFetchModelName, fmt.Sprintf("网页读取（%d 字）", contentChars), resp.Provider, started, map[string]any{
		"tool_type":     "web_fetch",
		"content_chars": contentChars,
	})
	c.JSON(http.StatusOK, resp)
}
