package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func requireAdminCanManageTargetUser(c *gin.Context, targetUserID int) (*model.User, bool) {
	if targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的用户 ID"})
		return nil, false
	}
	target, err := model.GetUserById(targetUserID, false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "目标用户不存在"})
			return nil, false
		}
		common.ApiError(c, err)
		return nil, false
	}
	if !canManageTargetRole(c.GetInt("role"), target.Role) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "无权操作同级或更高级别用户"})
		return nil, false
	}
	return target, true
}

func requireBeefTVEnterpriseSite(c *gin.Context) bool {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "message": "Not found"})
		return false
	}
	return true
}

func recordEnterpriseManageLog(userID int, content string) {
	if model.LOG_DB == nil || userID <= 0 || strings.TrimSpace(content) == "" {
		return
	}
	model.RecordLogForMarket(userID, model.LogTypeManage, content, model.WalletMarketEnterprise)
}

func writeBeefTVDomainError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, model.ErrBeefTVTeamNotFound),
		errors.Is(err, model.ErrBeefTVPlanNotFound):
		status = http.StatusNotFound
	case errors.Is(err, model.ErrBeefTVTeamPermissionDenied),
		errors.Is(err, model.ErrBeefTVTeamMemberNotFound),
		errors.Is(err, model.ErrBeefTVTeamMemberFrozen),
		errors.Is(err, model.ErrBeefTVTeamInactive),
		errors.Is(err, model.ErrBeefTVTeamCannotModifyOwner):
		status = http.StatusForbidden
	case errors.Is(err, model.ErrInsufficientWalletQuota),
		errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient),
		errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded),
		errors.Is(err, model.ErrBeefTVStudioRequired):
		status = http.StatusPaymentRequired
	case errors.Is(err, model.ErrBeefTVTeamSeatFull),
		errors.Is(err, model.ErrBeefTVTeamAlreadyMember),
		errors.Is(err, model.ErrBeefTVMembershipOrderConflict):
		status = http.StatusConflict
	case errors.Is(err, model.ErrBeefTVPlanNotPurchasable),
		errors.Is(err, model.ErrBeefTVInvalidBillingCycle),
		errors.Is(err, model.ErrBeefTVInvalidSeatCount),
		errors.Is(err, model.ErrBeefTVInvalidInput),
		errors.Is(err, model.ErrBeefTVTeamInviteInvalid),
		errors.Is(err, model.ErrBeefTVTeamInvalidName),
		errors.Is(err, model.ErrBeefTVTeamInvalidLimit),
		errors.Is(err, model.ErrBeefTVTeamInvalidTransfer):
		status = http.StatusBadRequest
	default:
		status = http.StatusInternalServerError
	}
	c.JSON(status, gin.H{
		"success": false,
		"message": err.Error(),
	})
}

// parseCNYDecimalToQuota safely converts a JSON string or number representing CNY
// into integer quota units without float drift.
func parseCNYDecimalToQuota(raw json.RawMessage, allowZero bool) (int64, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, true, errors.New("金额格式不正确")
		}
		trimmed = strings.TrimSpace(s)
		if trimmed == "" {
			return 0, false, nil
		}
	}
	d, err := decimal.NewFromString(trimmed)
	if err != nil {
		return 0, true, errors.New("金额格式不正确，请输入有效数字")
	}
	if d.IsNegative() || (!allowZero && d.IsZero()) {
		if allowZero {
			return 0, true, errors.New("金额不能为负数")
		}
		return 0, true, errors.New("金额必须大于 0")
	}
	if d.Exponent() < -4 {
		return 0, true, errors.New("金额最多支持 4 位小数")
	}
	unit := common.QuotaPerUnit
	if unit <= 0 {
		unit = 500000
	}
	qDec := d.Mul(decimal.NewFromFloat(unit)).Round(0)
	if !qDec.IsInteger() || qDec.GreaterThan(decimal.NewFromInt(model.BeefTVMaxSingleTransferQuota)) || qDec.GreaterThan(decimal.NewFromInt(math.MaxInt)) {
		return 0, true, errors.New("金额超出允许范围")
	}
	q := qDec.IntPart()
	if !allowZero && q <= 0 {
		return 0, true, errors.New("金额过小，无法换算为有效额度")
	}
	return q, true, nil
}

func buildBeefTVPlanViews(plans []model.BeefTVMembershipPlan) []gin.H {
	out := make([]gin.H, 0, len(plans))
	for _, p := range plans {
		out = append(out, gin.H{
			"code":                   p.Code,
			"name":                   p.Name,
			"description":            p.Description,
			"scope":                  p.Scope,
			"monthly_price_fen":      p.MonthlyPriceFen,
			"yearly_price_fen":       p.YearlyPriceFen,
			"extra_seat_monthly_fen": p.ExtraSeatMonthlyFen,
			"extra_seat_yearly_fen":  p.ExtraSeatYearlyFen,
			"storage_limit_bytes":    p.StorageLimitBytes,
			"monthly_download_bytes": p.MonthlyDownloadBytes,
			"version_history_days":   p.VersionHistoryDays,
			"included_seats":         p.IncludedSeats,
			"max_seats":              p.MaxSeats,
			"monthly_bonus_quota":    p.MonthlyBonusQuota,
			"features":               p.Features(),
			"enabled":                p.Enabled,
			"sort_order":             p.SortOrder,
		})
	}
	return out
}

func projectBeefTVMemberSelf(m model.BeefTVTeamMember, now time.Time) gin.H {
	rem, hasLimit := m.EffectiveRemainingLimit(now)
	return gin.H{
		"user_id":               m.UserID,
		"role":                  m.Role,
		"status":                m.Status,
		"limit_mode":            m.LimitMode,
		"spend_limit_quota":     m.SpendLimitQuota,
		"storage_limit_bytes":   m.StorageLimitBytes,
		"total_used_quota":      m.TotalUsedQuota,
		"month_used_quota":      m.EffectiveMonthUsed(now),
		"usage_month":           model.BeefTVBillingMonthCST(now),
		"has_limit":             hasLimit,
		"remaining_limit_quota": rem,
		"request_count":         m.RequestCount,
		"joined_at":             m.JoinedAt,
	}
}

// projectBeefTVTeamSummary enforces strict role-based data visibility:
// regular members and frozen admins NEVER receive the exact team cash balance or other members' data.
func projectBeefTVTeamSummary(s model.BeefTVTeamSummary, now time.Time) gin.H {
	isManager := s.Member.Status == model.BeefTVTeamMemberStatusActive &&
		(s.Member.Role == model.BeefTVTeamRoleOwner || s.Member.Role == model.BeefTVTeamRoleAdmin)
	teamPayload := gin.H{
		"id":               s.Team.PublicID,
		"name":             s.Team.Name,
		"status":           s.Team.Status,
		"pool_has_balance": s.Team.Quota > 0,
		"created_at":       s.Team.CreatedAt,
	}
	if isManager {
		teamPayload["owner_user_id"] = s.Team.OwnerUserID
		teamPayload["quota"] = s.Team.Quota
		teamPayload["used_quota"] = s.Team.UsedQuota
		teamPayload["request_count"] = s.Team.RequestCount
		teamPayload["seat_used"] = s.SeatUsed
	}
	return gin.H{
		"team":       teamPayload,
		"my_role":    s.Member.Role,
		"my_member":  projectBeefTVMemberSelf(s.Member, now),
		"membership": s.Membership,
	}
}

func listProjectedUserBeefTVTeams(userID int, now time.Time) ([]gin.H, error) {
	summaries, err := model.ListUserBeefTVTeams(userID, now)
	if err != nil {
		return nil, err
	}
	out := make([]gin.H, 0, len(summaries))
	for _, s := range summaries {
		out = append(out, projectBeefTVTeamSummary(s, now))
	}
	return out, nil
}

// GetBeefTVMembership returns available BeefTV plans, the user's effective personal plan,
// personal enterprise wallet balance, and role-scoped team summaries.
func GetBeefTVMembership(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	now := time.Now()
	plans, err := model.ListBeefTVMembershipPlans(false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	personal, err := model.ResolveEffectiveUserMembership(userID, now.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	wallet, err := model.GetUserWalletForMarket(userID, model.WalletMarketEnterprise)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	teams, err := listProjectedUserBeefTVTeams(userID, now)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	orders, _ := model.ListUserBeefTVMembershipOrders(userID, 15)
	common.ApiSuccess(c, gin.H{
		"plans":               buildBeefTVPlanViews(plans),
		"personal_membership": personal,
		"cloud_sync":          service.GetPersonalCloudSyncSummaryForWeb(c.Request.Context(), userID),
		"teams":               teams,
		"wallet_quota":        wallet.Quota,
		"quota_per_unit":      common.QuotaPerUnit,
		"currency":            "CNY",
		"billing_month":       model.BeefTVBillingMonthCST(now),
		"payment_methods":     availableBeefTVMembershipPaymentMethods(userID),
		"membership_orders":   projectBeefTVMembershipOrders(orders),
	})
}

func SubscribeBeefTVMembership(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	c.JSON(http.StatusGone, gin.H{
		"success": false,
		"message": "云同步会员已改为微信支付或支付宝独立扫码结算，不再从个人算力余额扣款，请通过会员页直接扫码开通",
	})
}

func ListBeefTVTeams(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	teams, err := listProjectedUserBeefTVTeams(userID, time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"teams":          teams,
		"quota_per_unit": common.QuotaPerUnit,
	})
}

func GetBeefTVTeamDetail(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	now := time.Now()

	team, err := model.GetBeefTVTeamByPublicID(publicID)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	member, err := model.GetBeefTVTeamMember(team.ID, userID)
	if err != nil || member.Status == model.BeefTVTeamMemberStatusRemoved {
		writeBeefTVDomainError(c, model.ErrBeefTVTeamMemberNotFound)
		return
	}
	effPlan, err := model.ResolveEffectiveTeamMembership(team.ID, now.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}

	isManager := member.Status == model.BeefTVTeamMemberStatusActive &&
		(member.Role == model.BeefTVTeamRoleOwner || member.Role == model.BeefTVTeamRoleAdmin)
	teamPayload := gin.H{
		"id":               team.PublicID,
		"name":             team.Name,
		"status":           team.Status,
		"pool_has_balance": team.Quota > 0,
		"created_at":       team.CreatedAt,
	}
	resp := gin.H{
		"team":           teamPayload,
		"my_role":        member.Role,
		"my_member":      projectBeefTVMemberSelf(*member, now),
		"membership":     effPlan,
		"cloud_sync":     service.GetTeamCloudSyncSummaryForWeb(c.Request.Context(), team, effPlan),
		"quota_per_unit": common.QuotaPerUnit,
		"currency":       "CNY",
		"billing_month":  model.BeefTVBillingMonthCST(now),
	}

	if isManager {
		teamPayload["owner_user_id"] = team.OwnerUserID
		teamPayload["quota"] = team.Quota
		teamPayload["used_quota"] = team.UsedQuota
		teamPayload["request_count"] = team.RequestCount
		members, mErr := model.ListBeefTVTeamMemberViews(team.ID, now)
		if mErr != nil {
			common.ApiError(c, mErr)
			return
		}
		invites, iErr := model.ListBeefTVTeamInvites(team.ID)
		if iErr != nil {
			common.ApiError(c, iErr)
			return
		}
		teamPayload["seat_used"] = len(members)
		resp["members"] = members
		resp["invites"] = invites
	}
	common.ApiSuccess(c, resp)
}

type beefTVUpdateTeamRequest struct {
	Name string `json:"name"`
}

func UpdateBeefTVTeam(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVUpdateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	team, err := model.UpdateBeefTVTeamName(publicID, userID, req.Name)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":     team.PublicID,
			"name":   team.Name,
			"status": team.Status,
		},
	})
}

type beefTVWalletTransferRequest struct {
	Direction   string          `json:"direction"` // "to_team" or "to_personal"
	AmountCNY   json.RawMessage `json:"amount_cny"`
	AmountQuota *int64          `json:"amount_quota"`
	Note        string          `json:"note"`
	RequestID   string          `json:"request_id"`
}

func TransferBeefTVTeamWallet(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVWalletTransferRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	var amountQuota int64
	if parsed, present, pErr := parseCNYDecimalToQuota(req.AmountCNY, false); pErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": pErr.Error()})
		return
	} else if present {
		amountQuota = parsed
	} else if req.AmountQuota != nil {
		amountQuota = *req.AmountQuota
	}
	if amountQuota <= 0 {
		writeBeefTVDomainError(c, model.ErrBeefTVTeamInvalidTransfer)
		return
	}
	team, ledger, err := model.TransferBeefTVTeamWallet(publicID, userID, req.Direction, amountQuota, req.Note, req.RequestID, time.Now())
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	_ = model.InvalidateUserCache(userID)
	var walletQuota int
	if wallet, wErr := model.GetUserWalletForMarket(userID, model.WalletMarketEnterprise); wErr == nil {
		walletQuota = wallet.Quota
	}
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":         team.PublicID,
			"name":       team.Name,
			"quota":      team.Quota,
			"used_quota": team.UsedQuota,
		},
		"ledger":         ledger,
		"wallet_quota":   walletQuota,
		"quota_per_unit": common.QuotaPerUnit,
	})
}

func AddBeefTVTeamSeats(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	c.JSON(http.StatusGone, gin.H{
		"success": false,
		"message": "团队席位扩容已改为微信支付或支付宝独立扫码结算，不再从个人算力余额扣款，请通过增购席位扫码支付",
	})
}

func ListBeefTVTeamLedger(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	team, err := model.GetBeefTVTeamByPublicID(publicID)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	member, err := model.GetBeefTVTeamMember(team.ID, userID)
	if err != nil || member.Status != model.BeefTVTeamMemberStatusActive || (member.Role != model.BeefTVTeamRoleOwner && member.Role != model.BeefTVTeamRoleAdmin) {
		writeBeefTVDomainError(c, model.ErrBeefTVTeamPermissionDenied)
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	items, total, err := model.ListBeefTVTeamLedger(team.ID, page, pageSize)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":          items,
		"total":          total,
		"page":           page,
		"page_size":      pageSize,
		"quota_per_unit": common.QuotaPerUnit,
	})
}

type beefTVCreateInviteRequest struct {
	Role              string          `json:"role"`
	LimitMode         string          `json:"limit_mode"`
	SpendLimitCNY     json.RawMessage `json:"spend_limit_cny"`
	SpendLimitQuota   *int64          `json:"spend_limit_quota"`
	StorageLimitBytes *int64          `json:"storage_limit_bytes"`
	MaxUses           int             `json:"max_uses"`
	ExpiresHours      int             `json:"expires_hours"`
	Note              string          `json:"note"`
}

func CreateBeefTVTeamInvite(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVCreateInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	var limitQuota int64
	if parsed, present, pErr := parseCNYDecimalToQuota(req.SpendLimitCNY, true); pErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": pErr.Error()})
		return
	} else if present {
		limitQuota = parsed
	} else if req.SpendLimitQuota != nil {
		limitQuota = *req.SpendLimitQuota
	}
	var storageLimitBytes int64
	if req.StorageLimitBytes != nil {
		storageLimitBytes = *req.StorageLimitBytes
	}
	invite, rawCode, err := model.CreateBeefTVTeamInvite(model.BeefTVCreateInviteParams{
		TeamPublicID:      publicID,
		ActorUserID:       userID,
		Role:              req.Role,
		LimitMode:         req.LimitMode,
		SpendLimitQuota:   limitQuota,
		StorageLimitBytes: storageLimitBytes,
		MaxUses:           req.MaxUses,
		ExpiresHours:      req.ExpiresHours,
		Note:              req.Note,
	}, time.Now())
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{
		"invite":      invite,
		"invite_code": rawCode,
	})
}

func ListBeefTVTeamInvites(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	team, err := model.GetBeefTVTeamByPublicID(publicID)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	member, err := model.GetBeefTVTeamMember(team.ID, userID)
	if err != nil || member.Status != model.BeefTVTeamMemberStatusActive || (member.Role != model.BeefTVTeamRoleOwner && member.Role != model.BeefTVTeamRoleAdmin) {
		writeBeefTVDomainError(c, model.ErrBeefTVTeamPermissionDenied)
		return
	}
	invites, err := model.ListBeefTVTeamInvites(team.ID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"invites": invites})
}

func RevokeBeefTVTeamInvite(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	inviteID, err := strconv.Atoi(c.Param("invite_id"))
	if err != nil || inviteID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的邀请记录 ID"})
		return
	}
	if err := model.RevokeBeefTVTeamInvite(publicID, userID, inviteID); err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"revoked": true})
}

type beefTVAcceptInviteRequest struct {
	InviteCode string `json:"invite_code"`
}

func AcceptBeefTVTeamInvite(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	var req beefTVAcceptInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	now := time.Now()
	team, member, err := model.AcceptBeefTVTeamInvite(req.InviteCode, userID, now)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":               team.PublicID,
			"name":             team.Name,
			"status":           team.Status,
			"pool_has_balance": team.Quota > 0,
		},
		"my_member": projectBeefTVMemberSelf(*member, now),
	})
}

type beefTVUpdateMemberRequest struct {
	Role              *string         `json:"role"`
	Status            *string         `json:"status"`
	LimitMode         *string         `json:"limit_mode"`
	SpendLimitCNY     json.RawMessage `json:"spend_limit_cny"`
	SpendLimitQuota   *int64          `json:"spend_limit_quota"`
	StorageLimitBytes *int64          `json:"storage_limit_bytes"`
}

func UpdateBeefTVTeamMember(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的成员 ID"})
		return
	}
	var req beefTVUpdateMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	spendLimitQuota := req.SpendLimitQuota
	if parsed, present, pErr := parseCNYDecimalToQuota(req.SpendLimitCNY, true); pErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": pErr.Error()})
		return
	} else if present {
		v := parsed
		spendLimitQuota = &v
	}
	updated, err := model.UpdateBeefTVTeamMember(model.BeefTVUpdateMemberParams{
		TeamPublicID:      publicID,
		ActorUserID:       userID,
		TargetUserID:      targetUserID,
		Role:              req.Role,
		Status:            req.Status,
		LimitMode:         req.LimitMode,
		SpendLimitQuota:   spendLimitQuota,
		StorageLimitBytes: req.StorageLimitBytes,
	})
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"member": updated})
}

func RemoveBeefTVTeamMember(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的成员 ID"})
		return
	}
	if err := model.RemoveBeefTVTeamMember(publicID, userID, targetUserID); err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"removed": true})
}

// Root Admin endpoints: live-tune membership plans and manually grant memberships.
// Protected by RootAuth() and enterpriseAdminControlRoute, callable from both
// beeftv.cn and the primary admin console.
func AdminListBeefTVPlans(c *gin.Context) {
	plans, err := model.ListBeefTVMembershipPlans(true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"plans": buildBeefTVPlanViews(plans)})
}

func AdminUpdateBeefTVPlan(c *gin.Context) {
	actorID := c.GetInt("id")
	code := strings.TrimSpace(c.Param("code"))
	var input model.BeefTVPlanUpdateInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	plan, err := model.UpdateBeefTVMembershipPlan(code, input)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLog(actorID, fmt.Sprintf("超级管理员 #%d 调整 BeefTV 会员套餐 %s 配置", actorID, plan.Code))
	common.ApiSuccess(c, gin.H{"plan": buildBeefTVPlanViews([]model.BeefTVMembershipPlan{*plan})[0]})
}

func AdminGrantBeefTVMembership(c *gin.Context) {
	actorID := c.GetInt("id")
	var params model.BeefTVAdminGrantParams
	if err := c.ShouldBindJSON(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	res, err := model.AdminGrantBeefTVMembership(params, time.Now())
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	logTarget := params.UserID
	if logTarget <= 0 {
		logTarget = actorID
	}
	recordEnterpriseManageLog(logTarget, fmt.Sprintf("超级管理员 #%d 手动开通 BeefTV %s（天数=%d，owner_type=%s，备注=%s）", actorID, params.PlanCode, params.DurationDays, params.OwnerType, strings.TrimSpace(params.Note)))
	common.ApiSuccess(c, gin.H{
		"membership": res.Membership,
		"team":       res.Team,
	})
}

// AdminListBeefTVTeams lists/searches BeefTV teams manageable by the acting admin.
func AdminListBeefTVTeams(c *gin.Context) {
	actorRole := c.GetInt("role")
	keyword := strings.TrimSpace(c.Query("keyword"))
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 100 {
		pageSize = 100
	}
	items, total, err := model.ListAllBeefTVTeamsForAdmin(actorRole, keyword, page, pageSize, time.Now())
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":          items,
		"total":          total,
		"page":           page,
		"page_size":      pageSize,
		"quota_per_unit": common.QuotaPerUnit,
	})
}

// AdminGetUserBeefTVOverview returns a target user's personal BeefTV membership and team
// memberships for /console/user management. Teams owned by equal/higher-privilege accounts
// have cash balances redacted and are flagged can_manage=false for non-Root admins.
func AdminGetUserBeefTVOverview(c *gin.Context) {
	myRole := c.GetInt("role")
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的用户 ID"})
		return
	}
	if _, ok := requireAdminCanManageTargetUser(c, targetUserID); !ok {
		return
	}
	now := time.Now()
	personal, err := model.ResolveEffectiveUserMembership(targetUserID, now.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	summaries, err := model.ListUserBeefTVTeams(targetUserID, now)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	// Resolve team owner roles in one batch so non-Root admins cannot see balances of
	// or attempt mutations on teams owned by Root or equal-level Admins.
	ownerRoles := make(map[int]int, len(summaries))
	if myRole != common.RoleRootUser && len(summaries) > 0 {
		ownerIDs := make([]int, 0, len(summaries))
		for _, s := range summaries {
			ownerIDs = append(ownerIDs, s.Team.OwnerUserID)
		}
		var owners []model.User
		if err := model.DB.Select("id", "role").Where("id IN ?", ownerIDs).Find(&owners).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for _, u := range owners {
			ownerRoles[u.Id] = u.Role
		}
	}

	teams := make([]gin.H, 0, len(summaries))
	for _, s := range summaries {
		canManage := myRole == common.RoleRootUser
		if !canManage {
			if ownerRole, ok := ownerRoles[s.Team.OwnerUserID]; ok {
				canManage = canManageTargetRole(myRole, ownerRole)
			}
		}
		teamObj := gin.H{
			"id":            s.Team.PublicID,
			"name":          s.Team.Name,
			"status":        s.Team.Status,
			"owner_user_id": s.Team.OwnerUserID,
			"seat_used":     s.SeatUsed,
			"created_at":    s.Team.CreatedAt,
		}
		if canManage {
			teamObj["quota"] = s.Team.Quota
			teamObj["used_quota"] = s.Team.UsedQuota
		}
		teams = append(teams, gin.H{
			"team":       teamObj,
			"member":     projectBeefTVMemberSelf(s.Member, now),
			"membership": s.Membership,
			"can_manage": canManage,
		})
	}
	plans, _ := model.ListBeefTVMembershipPlans(false)
	common.ApiSuccess(c, gin.H{
		"user_id":             targetUserID,
		"personal_membership": personal,
		"cloud_sync":          service.GetPersonalCloudSyncSummaryForWeb(c.Request.Context(), targetUserID),
		"teams":               teams,
		"plans":               buildBeefTVPlanViews(plans),
		"quota_per_unit":      common.QuotaPerUnit,
		"billing_month":       model.BeefTVBillingMonthCST(now),
	})
}

type beefTVAdminAddMemberRequest struct {
	UserID            int             `json:"user_id"`
	Role              string          `json:"role"`
	LimitMode         string          `json:"limit_mode"`
	SpendLimitCNY     json.RawMessage `json:"spend_limit_cny"`
	SpendLimitQuota   *int64          `json:"spend_limit_quota"`
	StorageLimitBytes *int64          `json:"storage_limit_bytes"`
}

func writeBeefTVAdminMemberError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrBeefTVTeamMemberNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "该用户不是该团队的有效成员"})
	case errors.Is(err, model.ErrBeefTVTeamAlreadyMember):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "该用户已经是该团队成员"})
	case errors.Is(err, model.ErrBeefTVStudioRequired):
		c.JSON(http.StatusPaymentRequired, gin.H{"success": false, "message": "目标团队的 Studio 会员尚未生效或已过期，暂无法加入成员"})
	default:
		writeBeefTVDomainError(c, err)
	}
}

func AdminAddBeefTVTeamMember(c *gin.Context) {
	actorID := c.GetInt("id")
	actorRole := c.GetInt("role")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVAdminAddMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	if _, ok := requireAdminCanManageTargetUser(c, req.UserID); !ok {
		return
	}
	var limitQuota int64
	if parsed, present, pErr := parseCNYDecimalToQuota(req.SpendLimitCNY, true); pErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": pErr.Error()})
		return
	} else if present {
		limitQuota = parsed
	} else if req.SpendLimitQuota != nil {
		limitQuota = *req.SpendLimitQuota
	}
	var storageLimitBytes int64
	if req.StorageLimitBytes != nil {
		storageLimitBytes = *req.StorageLimitBytes
	}
	team, member, err := model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:         actorRole,
		TeamPublicID:      publicID,
		TargetUserID:      req.UserID,
		Role:              req.Role,
		LimitMode:         req.LimitMode,
		SpendLimitQuota:   limitQuota,
		StorageLimitBytes: storageLimitBytes,
	}, time.Now())
	if err != nil {
		writeBeefTVAdminMemberError(c, err)
		return
	}
	recordEnterpriseManageLog(req.UserID, fmt.Sprintf("管理员 #%d 将用户 #%d 加入团队 %s（%s，角色=%s）", actorID, req.UserID, team.Name, team.PublicID, member.Role))
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":   team.PublicID,
			"name": team.Name,
		},
		"member": projectBeefTVMemberSelf(*member, time.Now()),
	})
}

func AdminUpdateBeefTVTeamMember(c *gin.Context) {
	actorID := c.GetInt("id")
	actorRole := c.GetInt("role")
	publicID := strings.TrimSpace(c.Param("public_id"))
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的成员 ID"})
		return
	}
	if _, ok := requireAdminCanManageTargetUser(c, targetUserID); !ok {
		return
	}
	var req beefTVUpdateMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	spendLimitQuota := req.SpendLimitQuota
	if parsed, present, pErr := parseCNYDecimalToQuota(req.SpendLimitCNY, true); pErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": pErr.Error()})
		return
	} else if present {
		v := parsed
		spendLimitQuota = &v
	}
	updated, err := model.AdminUpdateBeefTVTeamMemberWithStorage(actorRole, publicID, targetUserID, req.Role, req.Status, req.LimitMode, spendLimitQuota, req.StorageLimitBytes)
	if err != nil {
		writeBeefTVAdminMemberError(c, err)
		return
	}
	recordEnterpriseManageLog(targetUserID, fmt.Sprintf("管理员 #%d 调整用户 #%d 在团队 %s 的成员设置（角色=%s，状态=%s，限额模式=%s）", actorID, targetUserID, publicID, updated.Role, updated.Status, updated.LimitMode))
	common.ApiSuccess(c, gin.H{"member": projectBeefTVMemberSelf(*updated, time.Now())})
}

func AdminRemoveBeefTVTeamMember(c *gin.Context) {
	actorID := c.GetInt("id")
	actorRole := c.GetInt("role")
	publicID := strings.TrimSpace(c.Param("public_id"))
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的成员 ID"})
		return
	}
	if _, ok := requireAdminCanManageTargetUser(c, targetUserID); !ok {
		return
	}
	if err := model.AdminRemoveBeefTVTeamMember(actorRole, publicID, targetUserID); err != nil {
		writeBeefTVAdminMemberError(c, err)
		return
	}
	recordEnterpriseManageLog(targetUserID, fmt.Sprintf("管理员 #%d 将用户 #%d 移出团队 %s", actorID, targetUserID, publicID))
	common.ApiSuccess(c, gin.H{"removed": true})
}

// AdminGetBeefTVTeamDetail returns full Studio team metadata, members, cloud sync storage, and download stats.
func AdminGetBeefTVTeamDetail(c *gin.Context) {
	myRole := c.GetInt("role")
	publicID := strings.TrimSpace(c.Param("public_id"))
	now := time.Now()
	team, err := model.GetBeefTVTeamByPublicID(publicID)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	if myRole != common.RoleRootUser {
		owner, uErr := model.GetUserById(team.OwnerUserID, false)
		if uErr != nil || !canManageTargetRole(myRole, owner.Role) {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "无权查看或管理该团队"})
			return
		}
	}
	effPlan, err := model.ResolveEffectiveTeamMembership(team.ID, now.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	members, err := model.ListBeefTVTeamMemberViews(team.ID, now)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	invites, err := model.ListBeefTVTeamInvites(team.ID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":                         team.PublicID,
			"name":                       team.Name,
			"status":                     team.Status,
			"owner_user_id":              team.OwnerUserID,
			"quota":                      team.Quota,
			"used_quota":                 team.UsedQuota,
			"request_count":              team.RequestCount,
			"custom_storage_limit_bytes": team.CustomStorageLimitBytes,
			"seat_used":                  len(members),
			"created_at":                 team.CreatedAt,
		},
		"membership":     effPlan,
		"cloud_sync":     service.GetTeamCloudSyncSummaryForWeb(c.Request.Context(), team, effPlan),
		"members":        members,
		"invites":        invites,
		"quota_per_unit": common.QuotaPerUnit,
		"billing_month":  model.BeefTVBillingMonthCST(now),
	})
}

type beefTVAdminUpdateTeamRequest struct {
	Name                    *string `json:"name"`
	Status                  *string `json:"status"`
	CustomStorageLimitBytes *int64  `json:"custom_storage_limit_bytes"`
}

func AdminUpdateBeefTVTeam(c *gin.Context) {
	actorID := c.GetInt("id")
	actorRole := c.GetInt("role")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVAdminUpdateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	updated, err := model.AdminUpdateBeefTVTeam(actorRole, publicID, req.Name, req.Status, req.CustomStorageLimitBytes)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLog(actorID, fmt.Sprintf("超级管理员 #%d 调整团队 %s（status=%s，custom_storage_bytes=%d）", actorID, updated.PublicID, updated.Status, updated.CustomStorageLimitBytes))
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":                         updated.PublicID,
			"name":                       updated.Name,
			"status":                     updated.Status,
			"custom_storage_limit_bytes": updated.CustomStorageLimitBytes,
		},
	})
}

type beefTVAdminUserCloudSyncOverrideRequest struct {
	CustomStorageLimitBytes int64  `json:"custom_storage_limit_bytes"`
	Note                    string `json:"note"`
}

func AdminSetUserCloudSyncOverride(c *gin.Context) {
	actorID := c.GetInt("id")
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的用户 ID"})
		return
	}
	var req beefTVAdminUserCloudSyncOverrideRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	saved, err := model.UpsertCloudSyncUserOverride(targetUserID, req.CustomStorageLimitBytes, req.Note)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLog(targetUserID, fmt.Sprintf("超级管理员 #%d 调整用户 #%d 个人云空间上限覆盖为 %d 字节（备注=%s）", actorID, targetUserID, saved.CustomStorageLimitBytes, saved.Note))
	common.ApiSuccess(c, gin.H{
		"override":   saved,
		"cloud_sync": service.GetPersonalCloudSyncSummaryForWeb(c.Request.Context(), targetUserID),
	})
}

func AdminGetCloudSyncOverview(c *gin.Context) {
	overview, err := service.GetAdminCloudSyncOverview(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

func AdminUpdateCloudSyncConfig(c *gin.Context) {
	actorID := c.GetInt("id")
	var req service.AdminUpdateCloudSyncConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	if err := service.UpdateAdminCloudSyncConfig(req); err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLog(actorID, fmt.Sprintf("超级管理员 #%d 更新云同步运行配置", actorID))
	overview, err := service.GetAdminCloudSyncOverview(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

func AdminRunCloudSyncGC(c *gin.Context) {
	actorID := c.GetInt("id")
	res, err := service.CleanupCloudSyncStorage(c.Request.Context(), time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordEnterpriseManageLog(actorID, fmt.Sprintf("超级管理员 #%d 手动执行全站云同步回收站清理（画布=%d，素材=%d，释放=%d 字节）", actorID, res.PurgedTrashCanvases, res.DeletedCOSBlobs, res.FreedBytes))
	common.ApiSuccess(c, res)
}
