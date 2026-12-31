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
	"github.com/QuantumNous/new-api/i18n"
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

func requireBeefTVMembershipSite(c *gin.Context) bool {
	site := middleware.GetSiteContext(c)
	if site.Market == service.SiteMarketEnterprise {
		return true
	}
	if site.Market == service.SiteMarketGlobal && site.Brand == "beeftv" {
		return true
	}
	c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "message": "Not found"})
	return false
}

func isBeefTVEnglishSite(c *gin.Context) bool {
	site := middleware.GetSiteContext(c)
	if site.Market == service.SiteMarketGlobal {
		return true
	}
	if site.Market == service.SiteMarketEnterprise {
		return false
	}
	return i18n.GetLangFromContext(c) == i18n.LangEn
}

func isBeefTVEnglishCopy(c *gin.Context) bool {
	if explicit := i18n.ExplicitLocaleFromContext(c); explicit != "" {
		return explicit == i18n.LangEn
	}
	return isBeefTVEnglishSite(c)
}

func beefTVSiteMsg(c *gin.Context, zh, en string) string {
	if isBeefTVEnglishCopy(c) {
		return en
	}
	return zh
}

func beefTVDomainErrorMessageEn(err error) (string, bool) {
	switch {
	case errors.Is(err, model.ErrBeefTVPlanNotFound):
		return "Membership plan not found or not available.", true
	case errors.Is(err, model.ErrBeefTVPlanNotPurchasable):
		return "This plan does not require a purchase.", true
	case errors.Is(err, model.ErrBeefTVInvalidBillingCycle):
		return "Unsupported billing cycle. Please choose monthly or yearly.", true
	case errors.Is(err, model.ErrBeefTVInvalidSeatCount):
		return "Invalid seat count.", true
	case errors.Is(err, model.ErrBeefTVInvalidInput):
		return "Invalid request parameters.", true
	case errors.Is(err, model.ErrBeefTVStudioRequired):
		return "A Studio plan is required for this action.", true
	case errors.Is(err, model.ErrBeefTVMembershipOrderNotFound):
		return "Membership order not found.", true
	case errors.Is(err, model.ErrBeefTVMembershipOrderStatusInvalid):
		return "This membership order cannot be settled in its current status.", true
	case errors.Is(err, model.ErrBeefTVMembershipOrderAmountMismatch):
		return "Paid amount does not match the order total.", true
	case errors.Is(err, model.ErrBeefTVMembershipOrderConflict):
		return "This team already has a pending membership order. Please complete payment or wait for it to expire.", true
	case errors.Is(err, model.ErrBeefTVTeamNotFound):
		return "Team not found.", true
	case errors.Is(err, model.ErrBeefTVTeamInactive):
		return "This team is inactive.", true
	case errors.Is(err, model.ErrBeefTVTeamPermissionDenied):
		return "You do not have permission to perform this team action.", true
	case errors.Is(err, model.ErrBeefTVTeamMemberNotFound):
		return "You are not an active member of this team.", true
	case errors.Is(err, model.ErrBeefTVTeamModelExcluded):
		return "This model is not enabled for your team. Please contact your team admin.", true
	case errors.Is(err, model.ErrBeefTVTeamMemberRevoked):
		return "This member has been revoked from the team and cannot rejoin.", true
	case errors.Is(err, model.ErrBeefTVTeamMemberFrozen):
		return "Your team access is paused. Please contact your team admin.", true
	case errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient):
		return "Team shared balance is insufficient. Please ask your team admin to top up.", true
	case errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded):
		return "You have reached your spend limit in this team. Please ask your team admin to increase it.", true
	case errors.Is(err, model.ErrBeefTVTeamSeatFull):
		return "No cloud sync seats remaining. Please free up a seat or add more seats.", true
	case errors.Is(err, model.ErrBeefTVTeamCloudSyncRequired):
		return "This team does not have an active Studio plan for cloud sync seats.", true
	case errors.Is(err, model.ErrBeefTVTeamMemberCapReached):
		return "This team has reached the maximum member limit (100).", true
	case errors.Is(err, model.ErrBeefTVUserOwnedTeamCapReached):
		return "Each account can create up to 5 teams.", true
	case errors.Is(err, model.ErrBeefTVTeamAlreadyMember):
		return "You are already a member of this team.", true
	case errors.Is(err, model.ErrBeefTVTeamInviteInvalid):
		return "This team invite link is invalid, revoked, or expired.", true
	case errors.Is(err, model.ErrBeefTVTeamCannotModifyOwner):
		return "You cannot remove, suspend, revoke, or demote the team owner.", true
	case errors.Is(err, model.ErrBeefTVTeamInvalidName):
		return "Team name must be between 1 and 60 characters.", true
	case errors.Is(err, model.ErrBeefTVTeamInvalidLimit):
		return "Invalid member spend limit.", true
	case errors.Is(err, model.ErrBeefTVTeamInvalidTransfer):
		return "Invalid transfer amount.", true
	case errors.Is(err, model.ErrInsufficientWalletQuota):
		return "Insufficient wallet balance.", true
	default:
		return "", false
	}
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
		errors.Is(err, model.ErrBeefTVTeamMemberRevoked),
		errors.Is(err, model.ErrBeefTVTeamInactive),
		errors.Is(err, model.ErrBeefTVTeamCannotModifyOwner):
		status = http.StatusForbidden
	case errors.Is(err, model.ErrInsufficientWalletQuota),
		errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient),
		errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded),
		errors.Is(err, model.ErrBeefTVStudioRequired),
		errors.Is(err, model.ErrBeefTVTeamCloudSyncRequired):
		status = http.StatusPaymentRequired
	case errors.Is(err, model.ErrBeefTVTeamSeatFull),
		errors.Is(err, model.ErrBeefTVTeamMemberCapReached),
		errors.Is(err, model.ErrBeefTVUserOwnedTeamCapReached),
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
	msg := err.Error()
	if isBeefTVEnglishCopy(c) {
		if en, ok := beefTVDomainErrorMessageEn(err); ok {
			msg = en
		} else if status == http.StatusInternalServerError {
			msg = "Request failed. Please try again later."
		}
	}
	c.JSON(status, gin.H{
		"success": false,
		"message": msg,
	})
}

// parseCNYDecimalToQuota safely converts a JSON string or number representing currency
// into integer quota units without float drift.
func parseCNYDecimalToQuota(raw json.RawMessage, allowZero bool) (int64, bool, error) {
	return parseDecimalToQuotaForSite(raw, allowZero, false)
}

func parseDecimalToQuotaForSite(raw json.RawMessage, allowZero bool, isEn bool) (int64, bool, error) {
	msg := func(zh, en string) string {
		if isEn {
			return en
		}
		return zh
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false, nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, true, errors.New(msg("金额格式不正确", "Invalid amount format."))
		}
		trimmed = strings.TrimSpace(s)
		if trimmed == "" {
			return 0, false, nil
		}
	}
	d, err := decimal.NewFromString(trimmed)
	if err != nil {
		return 0, true, errors.New(msg("金额格式不正确，请输入有效数字", "Invalid amount format. Please enter a valid number."))
	}
	if d.IsNegative() || (!allowZero && d.IsZero()) {
		if allowZero {
			return 0, true, errors.New(msg("金额不能为负数", "Amount cannot be negative."))
		}
		return 0, true, errors.New(msg("金额必须大于 0", "Amount must be greater than 0."))
	}
	if d.Exponent() < -4 {
		return 0, true, errors.New(msg("金额最多支持 4 位小数", "Amount supports up to 4 decimal places."))
	}
	unit := common.QuotaPerUnit
	if unit <= 0 {
		unit = 500000
	}
	qDec := d.Mul(decimal.NewFromFloat(unit)).Round(0)
	if !qDec.IsInteger() || qDec.GreaterThan(decimal.NewFromInt(model.BeefTVMaxSingleTransferQuota)) || qDec.GreaterThan(decimal.NewFromInt(math.MaxInt)) {
		return 0, true, errors.New(msg("金额超出允许范围", "Amount exceeds the allowed limit."))
	}
	q := qDec.IntPart()
	if !allowZero && q <= 0 {
		return 0, true, errors.New(msg("金额过小，无法换算为有效额度", "Amount is too small to convert to valid credits."))
	}
	return q, true, nil
}

func buildBeefTVPlanViews(plans []model.BeefTVMembershipPlan) []gin.H {
	out := make([]gin.H, 0, len(plans))
	for _, p := range plans {
		out = append(out, gin.H{
			"code":                         p.Code,
			"name":                         p.Name,
			"description":                  p.Description,
			"scope":                        p.Scope,
			"monthly_price_fen":            p.MonthlyPriceFen,
			"yearly_price_fen":             p.YearlyPriceFen,
			"extra_seat_monthly_fen":       p.ExtraSeatMonthlyFen,
			"extra_seat_yearly_fen":        p.ExtraSeatYearlyFen,
			"monthly_price_usd_cents":      p.MonthlyPriceUSDCents,
			"yearly_price_usd_cents":       p.YearlyPriceUSDCents,
			"extra_seat_monthly_usd_cents": p.ExtraSeatMonthlyUSDCents,
			"extra_seat_yearly_usd_cents":  p.ExtraSeatYearlyUSDCents,
			"storage_limit_bytes":          p.StorageLimitBytes,
			"monthly_download_bytes":       p.MonthlyDownloadBytes,
			"version_history_days":         p.VersionHistoryDays,
			"included_seats":               p.IncludedSeats,
			"max_seats":                    p.MaxSeats,
			"monthly_bonus_quota":          p.MonthlyBonusQuota,
			"web_access_enabled":           p.WebAccessEnabled,
			"monthly_cloud_export_minutes": p.MonthlyCloudExportMinutes,
			"features":                     p.Features(),
			"enabled":                      p.Enabled,
			"sort_order":                   p.SortOrder,
		})
	}
	return out
}

func formatBeefTVQuotaCNY(quota int64) string {
	if common.QuotaPerUnit <= 0 {
		return ""
	}
	return decimal.NewFromInt(quota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		StringFixed(2)
}

func isActiveBeefTVTeamManager(m model.BeefTVTeamMember) bool {
	return m.Status == model.BeefTVTeamMemberStatusActive &&
		(m.Role == model.BeefTVTeamRoleOwner || m.Role == model.BeefTVTeamRoleAdmin)
}

// buildBeefTVTeamPayload is the single role-scoped team view builder shared by
// /v1/beeftv/connection, OAuth token delivery, and /api/beeftv/teams/:id so
// regular members and frozen admins never receive exact team cash balance fields.
func buildBeefTVTeamPayload(team model.BeefTVTeam, includeFinancials bool, seatUsed *int64, memberCount *int64) gin.H {
	teamPayload := gin.H{
		"id":               team.PublicID,
		"name":             team.Name,
		"status":           team.Status,
		"pool_has_balance": team.Quota > 0,
		"created_at":       team.CreatedAt,
	}
	if includeFinancials {
		teamPayload["owner_user_id"] = team.OwnerUserID
		teamPayload["quota"] = team.Quota
		teamPayload["used_quota"] = team.UsedQuota
		teamPayload["request_count"] = team.RequestCount
		if seatUsed != nil {
			teamPayload["seat_used"] = *seatUsed
			teamPayload["cloud_sync_seat_used"] = *seatUsed
		}
		if memberCount != nil {
			teamPayload["member_count"] = *memberCount
		}
		if cny := formatBeefTVQuotaCNY(team.Quota); cny != "" {
			teamPayload["balance_cny"] = cny
		}
	}
	return teamPayload
}

func projectBeefTVMemberSelf(m model.BeefTVTeamMember, now time.Time) gin.H {
	rem, hasLimit := m.EffectiveRemainingLimit(now)
	monthUsed := m.EffectiveMonthUsed(now)
	out := gin.H{
		"user_id":               m.UserID,
		"role":                  m.Role,
		"status":                m.Status,
		"limit_mode":            m.LimitMode,
		"spend_limit_quota":     m.SpendLimitQuota,
		"excluded_models":       m.ExcludedModels,
		"storage_limit_bytes":   m.StorageLimitBytes,
		"cloud_sync_enabled":    m.CloudSyncEnabled,
		"total_used_quota":      m.TotalUsedQuota,
		"month_used_quota":      monthUsed,
		"usage_month":           model.BeefTVBillingMonthCST(now),
		"has_limit":             hasLimit,
		"remaining_limit_quota": rem,
		"request_count":         m.RequestCount,
		"joined_at":             m.JoinedAt,
	}
	if common.QuotaPerUnit > 0 {
		out["month_used_cny"] = formatBeefTVQuotaCNY(monthUsed)
		out["total_used_cny"] = formatBeefTVQuotaCNY(m.TotalUsedQuota)
		if hasLimit {
			out["spend_limit_cny"] = formatBeefTVQuotaCNY(m.SpendLimitQuota)
			out["remaining_limit_cny"] = formatBeefTVQuotaCNY(rem)
		}
	}
	return out
}

// projectBeefTVTeamSummary enforces strict role-based data visibility:
// regular members and frozen admins NEVER receive the exact team cash balance or other members' data.
func projectBeefTVTeamSummary(s model.BeefTVTeamSummary, now time.Time) gin.H {
	seatUsed := s.CloudSyncSeatUsed
	memberCount := s.MemberCount
	teamPayload := buildBeefTVTeamPayload(s.Team, isActiveBeefTVTeamManager(s.Member), &seatUsed, &memberCount)
	teamPayload["member_cap"] = model.EffectiveTeamMemberCap(s.Membership)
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
	if !requireBeefTVMembershipSite(c) {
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
	site := middleware.GetSiteContext(c)
	isGlobal := site.Market == service.SiteMarketGlobal
	walletMarket := model.WalletMarketEnterprise
	currency := "CNY"
	if isGlobal {
		walletMarket = model.WalletMarketGlobal
		currency = "USD"
	}
	wallet, err := model.GetUserWalletForMarket(userID, walletMarket)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	teams, err := listProjectedUserBeefTVTeams(userID, now)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	orders, _ := model.ListUserBeefTVMembershipOrdersForCurrency(userID, 15, currency)
	planViews := buildBeefTVPlanViews(plans)
	orderViews := projectBeefTVMembershipOrdersForMarket(orders, site.Market)
	if isGlobal {
		if personal != nil {
			personalCopy := *personal
			personalCopy.PlanName = service.LocalizePlanNameForMarket(site.Market, personalCopy.PlanCode, personalCopy.PlanName)
			personal = &personalCopy
		}
		for _, pv := range planViews {
			code, _ := pv["code"].(string)
			name, _ := pv["name"].(string)
			desc, _ := pv["description"].(string)
			pv["name"] = service.LocalizePlanNameForMarket(site.Market, code, name)
			pv["description"] = service.LocalizePlanDescriptionForMarket(site.Market, code, desc)
			if feats, ok := pv["features"].([]string); ok {
				pv["features"] = service.LocalizePlanFeaturesForMarket(site.Market, code, feats)
			}
		}
		for _, tv := range teams {
			if eff, ok := tv["membership"].(*model.EffectiveBeefTVMembership); ok && eff != nil {
				effCopy := *eff
				effCopy.PlanName = service.LocalizePlanNameForMarket(site.Market, effCopy.PlanCode, effCopy.PlanName)
				tv["membership"] = &effCopy
			}
		}
	}
	common.ApiSuccess(c, gin.H{
		"plans":               planViews,
		"personal_membership": personal,
		"cloud_sync":          service.GetPersonalCloudSyncSummaryForWeb(c.Request.Context(), userID),
		"teams":               teams,
		"wallet_quota":        wallet.Quota,
		"quota_per_unit":      common.QuotaPerUnit,
		"currency":            currency,
		"billing_month":       model.BeefTVBillingMonthCST(now),
		"payment_methods":     availableBeefTVMembershipPaymentMethodsForSite(userID, site),
		"membership_orders":   orderViews,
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
	if !requireBeefTVMembershipSite(c) {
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

type beefTVCreateTeamRequest struct {
	Name string `json:"name"`
}

// CreateBeefTVTeam lets any signed-in user freely create a shared-wallet team
// (up to 5 owned teams per account, up to 100 members per team; team cloud space is optional).
func CreateBeefTVTeam(c *gin.Context) {
	if !requireBeefTVEnterpriseSite(c) {
		return
	}
	userID := c.GetInt("id")
	var req beefTVCreateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "请求参数格式错误", "Invalid request parameters.")})
		return
	}
	now := time.Now()
	team, err := model.CreateBeefTVTeamForUser(userID, req.Name, now)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	member, mErr := model.GetBeefTVTeamMember(team.ID, userID)
	if mErr != nil {
		common.ApiError(c, mErr)
		return
	}
	effPlan, pErr := model.ResolveEffectiveTeamMembership(team.ID, now.Unix())
	if pErr != nil {
		common.ApiError(c, pErr)
		return
	}
	recordEnterpriseManageLogWithOther(userID,
		fmt.Sprintf("免费创建团队「%s」（%s）", team.Name, team.PublicID),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "create_team",
			"team_public_id": team.PublicID,
			"team_name":      team.Name,
		},
	)
	seatUsed := int64(0)
	memberCount := int64(1)
	teamPayload := buildBeefTVTeamPayload(*team, true, &seatUsed, &memberCount)
	teamPayload["member_cap"] = model.EffectiveTeamMemberCap(effPlan)
	common.ApiSuccess(c, gin.H{
		"team":           teamPayload,
		"my_role":        member.Role,
		"my_member":      projectBeefTVMemberSelf(*member, now),
		"membership":     effPlan,
		"quota_per_unit": common.QuotaPerUnit,
	})
}

func GetBeefTVTeamDetail(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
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
	if err != nil || (member.Status != model.BeefTVTeamMemberStatusActive && member.Status != model.BeefTVTeamMemberStatusFrozen) {
		writeBeefTVDomainError(c, model.ErrBeefTVTeamMemberNotFound)
		return
	}
	effPlan, err := model.ResolveEffectiveTeamMembership(team.ID, now.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}

	isManager := isActiveBeefTVTeamManager(*member)
	teamPayload := buildBeefTVTeamPayload(*team, isManager, nil, nil)
	teamPayload["member_cap"] = model.EffectiveTeamMemberCap(effPlan)
	cloudSyncSummary := service.GetTeamCloudSyncSummaryForWeb(c.Request.Context(), team, effPlan)
	hasActiveSeat := member.Status == model.BeefTVTeamMemberStatusActive && member.CloudSyncEnabled
	if !isManager && !hasActiveSeat {
		cloudSyncSummary.StorageUsedBytes = 0
		cloudSyncSummary.BlobCount = 0
		cloudSyncSummary.CanvasCount = 0
		cloudSyncSummary.TrashCanvasCount = 0
		cloudSyncSummary.MonthlyDownloadUsedBytes = 0
	}
	teamCurrency := "CNY"
	if middleware.GetSiteContext(c).Market == service.SiteMarketGlobal {
		teamCurrency = "USD"
	}
	resp := gin.H{
		"team":           teamPayload,
		"my_role":        member.Role,
		"my_member":      projectBeefTVMemberSelf(*member, now),
		"membership":     effPlan,
		"cloud_sync":     cloudSyncSummary,
		"quota_per_unit": common.QuotaPerUnit,
		"currency":       teamCurrency,
		"billing_month":  model.BeefTVBillingMonthCST(now),
	}

	if isManager {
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
		var cloudSyncSeatUsed int64
		for _, mv := range members {
			if mv.CloudSyncEnabled {
				cloudSyncSeatUsed++
			}
		}
		teamPayload["member_count"] = len(members)
		teamPayload["seat_used"] = cloudSyncSeatUsed
		teamPayload["cloud_sync_seat_used"] = cloudSyncSeatUsed
		resp["members"] = members
		resp["invites"] = invites
	}
	common.ApiSuccess(c, resp)
}

// GetBeefTVTeamUsageLogs returns role-scoped team-billed model usage logs:
// active Owner/Admin can view all members or filter by member_user_id;
// regular members (and frozen admins) only ever see their own calls in this team.
func GetBeefTVTeamUsageLogs(c *gin.Context) {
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
	if err != nil || (member.Status != model.BeefTVTeamMemberStatusActive && member.Status != model.BeefTVTeamMemberStatusFrozen) {
		writeBeefTVDomainError(c, model.ErrBeefTVTeamMemberNotFound)
		return
	}
	canViewAll := isActiveBeefTVTeamManager(*member)
	if rawDays, requested := c.GetQuery("summary_days"); requested {
		if !canViewAll {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "仅团队所有者和管理员可查看团队概览"})
			return
		}
		days, err := strconv.Atoi(rawDays)
		if err != nil || (days != 7 && days != 30) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请选择近 7 天或近 30 天"})
			return
		}
		start, buckets, err := model.SummarizeBeefTVTeamUsage(team.ID, days, time.Now())
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, gin.H{"start_timestamp": start, "buckets": buckets, "quota_per_unit": common.QuotaPerUnit})
		return
	}
	filterUserID := userID
	if canViewAll {
		filterUserID = 0
		if rawUID := strings.TrimSpace(c.Query("member_user_id")); rawUID != "" {
			parsedUID, parseErr := strconv.Atoi(rawUID)
			if parseErr != nil || parsedUID <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的成员筛选 ID"})
				return
			}
			filterUserID = parsedUID
		}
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
	modelName := strings.TrimSpace(c.Query("model_name"))
	startTS, _ := strconv.ParseInt(strings.TrimSpace(c.Query("start_timestamp")), 10, 64)
	endTS, _ := strconv.ParseInt(strings.TrimSpace(c.Query("end_timestamp")), 10, 64)

	logs, total, netQuota, err := model.ListBeefTVTeamUsageLogs(team.ID, filterUserID, modelName, startTS, endTS, page, pageSize)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	userIDSet := make(map[int]struct{}, len(logs))
	userIDs := make([]int, 0, len(logs))
	for _, entry := range logs {
		if entry != nil && entry.UserId > 0 {
			if _, seen := userIDSet[entry.UserId]; !seen {
				userIDSet[entry.UserId] = struct{}{}
				userIDs = append(userIDs, entry.UserId)
			}
		}
	}
	displayByID := make(map[int]string, len(userIDs))
	if len(userIDs) > 0 {
		var users []model.User
		if uErr := model.DB.Select("id", "username", "display_name").Where("id IN ?", userIDs).Find(&users).Error; uErr == nil {
			for _, u := range users {
				name := strings.TrimSpace(u.DisplayName)
				if name == "" {
					name = strings.TrimSpace(u.Username)
				}
				displayByID[u.Id] = name
			}
		}
	}

	items := make([]gin.H, 0, len(logs))
	for _, entry := range logs {
		if entry == nil {
			continue
		}
		displayName := displayByID[entry.UserId]
		if displayName == "" {
			displayName = entry.Username
		}
		items = append(items, gin.H{
			"id":                entry.Id,
			"user_id":           entry.UserId,
			"username":          entry.Username,
			"display_name":      displayName,
			"created_at":        entry.CreatedAt,
			"type":              entry.Type,
			"model_name":        entry.ModelName,
			"quota":             entry.Quota,
			"amount_cny":        formatBeefTVQuotaCNY(int64(entry.Quota)),
			"prompt_tokens":     entry.PromptTokens,
			"completion_tokens": entry.CompletionTokens,
			"use_time":          entry.UseTime,
			"content":           entry.Content,
			"token_name":        entry.TokenName,
			"request_id":        entry.RequestId,
		})
	}
	common.ApiSuccess(c, gin.H{
		"items":                items,
		"total":                total,
		"page":                 page,
		"page_size":            pageSize,
		"net_quota":            netQuota,
		"net_cny":              formatBeefTVQuotaCNY(netQuota),
		"can_view_all_members": canViewAll,
		"quota_per_unit":       common.QuotaPerUnit,
		"currency":             "CNY",
	})
}

type beefTVUpdateTeamRequest struct {
	Name string `json:"name"`
}

func UpdateBeefTVTeam(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVUpdateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "请求参数格式错误", "Invalid request parameters.")})
		return
	}
	team, err := model.UpdateBeefTVTeamName(publicID, userID, req.Name)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(userID,
		fmt.Sprintf("修改团队名称为「%s」（%s）", team.Name, team.PublicID),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "rename_team",
			"team_public_id": team.PublicID,
			"team_name":      team.Name,
		},
	)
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
	if parsed, present, pErr := parseDecimalToQuotaForSite(req.AmountCNY, false, isBeefTVEnglishSite(c)); pErr != nil {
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
	dirLabel := "个人转入团队"
	if strings.TrimSpace(req.Direction) == "to_personal" {
		dirLabel = "团队转回个人"
	}
	transferCNY := 0.0
	if common.QuotaPerUnit > 0 {
		transferCNY = float64(amountQuota) / common.QuotaPerUnit
	}
	noteSuffix := ""
	if trimmedNote := strings.TrimSpace(req.Note); trimmedNote != "" {
		noteSuffix = "，备注=" + trimmedNote
	}
	recordEnterpriseManageLogWithOther(userID,
		fmt.Sprintf("团队算力划拨：%s ¥%.2f（团队「%s」%s%s）",
			dirLabel, transferCNY, team.Name, team.PublicID, noteSuffix),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "wallet_transfer",
			"direction":      strings.TrimSpace(req.Direction),
			"amount_cny":     fmt.Sprintf("%.2f", transferCNY),
			"team_public_id": team.PublicID,
			"team_name":      team.Name,
		},
	)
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
	CloudSyncEnabled  bool            `json:"cloud_sync_enabled"`
	MaxUses           int             `json:"max_uses"`
	ExpiresHours      int             `json:"expires_hours"`
	Note              string          `json:"note"`
}

func CreateBeefTVTeamInvite(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	var req beefTVCreateInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "请求参数格式错误", "Invalid request parameters.")})
		return
	}
	var limitQuota int64
	if parsed, present, pErr := parseDecimalToQuotaForSite(req.SpendLimitCNY, true, isBeefTVEnglishSite(c)); pErr != nil {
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
		CloudSyncEnabled:  req.CloudSyncEnabled,
		MaxUses:           req.MaxUses,
		ExpiresHours:      req.ExpiresHours,
		Note:              req.Note,
	}, time.Now())
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(userID,
		fmt.Sprintf("创建团队邀请（%s，角色=%s，云同步席位=%v，云空间上限=%s，最多可用 %d 次）",
			publicID, invite.Role, invite.CloudSyncEnabled, formatCloudStorageOverrideLabel(invite.StorageLimitBytes), invite.MaxUses),
		map[string]interface{}{
			"category":           logCategoryBeefTVTeam,
			"action":             "create_invite",
			"team_public_id":     publicID,
			"invite_id":          invite.ID,
			"role":               invite.Role,
			"cloud_sync_enabled": invite.CloudSyncEnabled,
		},
	)
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{
		"invite":      invite,
		"invite_code": rawCode,
	})
}

func ListBeefTVTeamInvites(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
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
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	inviteID, err := strconv.Atoi(c.Param("invite_id"))
	if err != nil || inviteID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "无效的邀请记录 ID", "Invalid invite ID.")})
		return
	}
	if err := model.RevokeBeefTVTeamInvite(publicID, userID, inviteID); err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(userID,
		fmt.Sprintf("撤销团队邀请 #%d（%s）", inviteID, publicID),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "revoke_invite",
			"team_public_id": publicID,
			"invite_id":      inviteID,
		},
	)
	common.ApiSuccess(c, gin.H{"revoked": true})
}

type beefTVAcceptInviteRequest struct {
	InviteCode string `json:"invite_code"`
}

func AcceptBeefTVTeamInvite(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	var req beefTVAcceptInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "请求参数格式错误", "Invalid request parameters.")})
		return
	}
	now := time.Now()
	team, member, err := model.AcceptBeefTVTeamInvite(req.InviteCode, userID, now)
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(userID,
		fmt.Sprintf("通过邀请加入团队「%s」（%s，角色=%s）", team.Name, team.PublicID, member.Role),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "accept_invite",
			"team_public_id": team.PublicID,
			"team_name":      team.Name,
			"role":           member.Role,
		},
	)
	common.ApiSuccess(c, gin.H{
		"team": gin.H{
			"id":               team.PublicID,
			"name":             team.Name,
			"status":           team.Status,
			"pool_has_balance": team.Quota > 0,
		},
		"seat_assigned": member.CloudSyncEnabled,
		"my_member":     projectBeefTVMemberSelf(*member, now),
	})
}

type beefTVUpdateMemberRequest struct {
	ConfirmRevocation bool            `json:"confirm_revocation"`
	Role              *string         `json:"role"`
	Status            *string         `json:"status"`
	LimitMode         *string         `json:"limit_mode"`
	SpendLimitCNY     json.RawMessage `json:"spend_limit_cny"`
	SpendLimitQuota   *int64          `json:"spend_limit_quota"`
	ExcludedModels    *[]string       `json:"excluded_models"`
	StorageLimitBytes *int64          `json:"storage_limit_bytes"`
	CloudSyncEnabled  *bool           `json:"cloud_sync_enabled"`
}

func UpdateBeefTVTeamMember(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "无效的成员 ID", "Invalid member ID.")})
		return
	}
	var req beefTVUpdateMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "请求参数格式错误", "Invalid request parameters.")})
		return
	}
	spendLimitQuota := req.SpendLimitQuota
	if parsed, present, pErr := parseDecimalToQuotaForSite(req.SpendLimitCNY, true, isBeefTVEnglishSite(c)); pErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": pErr.Error()})
		return
	} else if present {
		v := parsed
		spendLimitQuota = &v
	}
	updated, err := model.UpdateBeefTVTeamMember(model.BeefTVUpdateMemberParams{
		ConfirmRevocation: req.ConfirmRevocation,
		TeamPublicID:      publicID,
		ActorUserID:       userID,
		TargetUserID:      targetUserID,
		Role:              req.Role,
		Status:            req.Status,
		LimitMode:         req.LimitMode,
		SpendLimitQuota:   spendLimitQuota,
		ExcludedModels:    req.ExcludedModels,
		StorageLimitBytes: req.StorageLimitBytes,
		CloudSyncEnabled:  req.CloudSyncEnabled,
	})
	if err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(targetUserID,
		fmt.Sprintf("团队管理员 #%d 调整成员 #%d 在团队 %s 的设置（角色=%s，状态=%s，消费限额模式=%s，云同步席位=%v，云空间上限=%s）",
			userID, targetUserID, publicID, updated.Role, updated.Status, updated.LimitMode, updated.CloudSyncEnabled, formatCloudStorageOverrideLabel(updated.StorageLimitBytes)),
		map[string]interface{}{
			"category":            logCategoryBeefTVTeam,
			"action":              "update_member",
			"actor_user_id":       userID,
			"target_user_id":      targetUserID,
			"team_public_id":      publicID,
			"role":                updated.Role,
			"status":              updated.Status,
			"limit_mode":          updated.LimitMode,
			"cloud_sync_enabled":  updated.CloudSyncEnabled,
			"excluded_models":     updated.ExcludedModels,
			"storage_limit_bytes": updated.StorageLimitBytes,
		},
	)
	common.ApiSuccess(c, gin.H{"member": updated})
}

func RemoveBeefTVTeamMember(c *gin.Context) {
	if !requireBeefTVMembershipSite(c) {
		return
	}
	userID := c.GetInt("id")
	publicID := strings.TrimSpace(c.Param("public_id"))
	targetUserID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": beefTVSiteMsg(c, "无效的成员 ID", "Invalid member ID.")})
		return
	}
	if err := model.RemoveBeefTVTeamMember(publicID, userID, targetUserID); err != nil {
		writeBeefTVDomainError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(targetUserID,
		fmt.Sprintf("团队管理员 #%d 将成员 #%d 移出团队 %s", userID, targetUserID, publicID),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "remove_member",
			"actor_user_id":  userID,
			"target_user_id": targetUserID,
			"team_public_id": publicID,
		},
	)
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
	recordEnterpriseManageLogWithOther(actorID,
		fmt.Sprintf("超级管理员 #%d 调整 BeefTV 会员套餐 %s（月价 ¥%.2f / 年价 ¥%.2f，云空间 %s，月流量 %s，含 %d 席）",
			actorID, plan.Code, float64(plan.MonthlyPriceFen)/100.0, float64(plan.YearlyPriceFen)/100.0,
			formatCloudBytesHuman(plan.StorageLimitBytes), formatCloudBytesHuman(plan.MonthlyDownloadBytes), plan.IncludedSeats),
		map[string]interface{}{
			"category":               logCategoryBeefTVMembership,
			"action":                 "admin_update_plan",
			"actor_user_id":          actorID,
			"plan_code":              plan.Code,
			"storage_limit_bytes":    plan.StorageLimitBytes,
			"monthly_download_bytes": plan.MonthlyDownloadBytes,
		},
	)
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
	grantDetail := fmt.Sprintf("超级管理员 #%d 手动开通 BeefTV %s（天数=%d，归属=%s", actorID, params.PlanCode, params.DurationDays, params.OwnerType)
	grantOther := map[string]interface{}{
		"category":      logCategoryBeefTVMembership,
		"action":        "admin_grant_membership",
		"actor_user_id": actorID,
		"plan_code":     params.PlanCode,
		"duration_days": params.DurationDays,
		"owner_type":    params.OwnerType,
	}
	if res != nil && res.Team != nil {
		grantDetail += fmt.Sprintf("，团队「%s」%s", res.Team.Name, res.Team.PublicID)
		grantOther["team_public_id"] = res.Team.PublicID
		grantOther["team_name"] = res.Team.Name
	}
	if res != nil && res.Membership != nil && res.Membership.StorageLimitBytes > 0 {
		grantDetail += fmt.Sprintf("，云空间 %s / 月流量 %s",
			formatCloudBytesHuman(res.Membership.StorageLimitBytes),
			formatCloudBytesHuman(res.Membership.MonthlyDownloadBytes))
		grantOther["storage_limit_bytes"] = res.Membership.StorageLimitBytes
	}
	if note := strings.TrimSpace(params.Note); note != "" {
		grantDetail += "，备注=" + note
	}
	grantDetail += "）"
	recordEnterpriseManageLogWithOther(logTarget, grantDetail, grantOther)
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
			"id":                   s.Team.PublicID,
			"name":                 s.Team.Name,
			"status":               s.Team.Status,
			"owner_user_id":        s.Team.OwnerUserID,
			"member_count":         s.MemberCount,
			"seat_used":            s.CloudSyncSeatUsed,
			"cloud_sync_seat_used": s.CloudSyncSeatUsed,
			"created_at":           s.Team.CreatedAt,
		}
		if canManage {
			teamObj["quota"] = s.Team.Quota
			teamObj["used_quota"] = s.Team.UsedQuota
			if cny := formatBeefTVQuotaCNY(s.Team.Quota); cny != "" {
				teamObj["balance_cny"] = cny
			}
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
	CloudSyncEnabled  bool            `json:"cloud_sync_enabled"`
}

func writeBeefTVAdminMemberError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrBeefTVTeamMemberNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "该用户不是该团队的有效成员"})
	case errors.Is(err, model.ErrBeefTVTeamAlreadyMember):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "该用户已经是该团队成员"})
	case errors.Is(err, model.ErrBeefTVStudioRequired), errors.Is(err, model.ErrBeefTVTeamCloudSyncRequired):
		c.JSON(http.StatusPaymentRequired, gin.H{"success": false, "message": "目标团队尚未开通团队云空间（Studio）或已过期，暂无法分配云同步席位"})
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
		CloudSyncEnabled:  req.CloudSyncEnabled,
	}, time.Now())
	if err != nil {
		writeBeefTVAdminMemberError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(req.UserID,
		fmt.Sprintf("管理员 #%d 将用户 #%d 加入团队「%s」（%s，角色=%s，云同步席位=%v，云空间上限=%s）",
			actorID, req.UserID, team.Name, team.PublicID, member.Role, member.CloudSyncEnabled, formatCloudStorageOverrideLabel(member.StorageLimitBytes)),
		map[string]interface{}{
			"category":            logCategoryBeefTVTeam,
			"action":              "admin_add_member",
			"actor_user_id":       actorID,
			"target_user_id":      req.UserID,
			"team_public_id":      team.PublicID,
			"team_name":           team.Name,
			"role":                member.Role,
			"cloud_sync_enabled":  member.CloudSyncEnabled,
			"storage_limit_bytes": member.StorageLimitBytes,
		},
	)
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
	updated, err := model.AdminUpdateBeefTVTeamMemberFull(actorRole, publicID, targetUserID, req.Role, req.Status, req.LimitMode, spendLimitQuota, req.StorageLimitBytes, req.CloudSyncEnabled)
	if err != nil {
		writeBeefTVAdminMemberError(c, err)
		return
	}
	recordEnterpriseManageLogWithOther(targetUserID,
		fmt.Sprintf("管理员 #%d 调整用户 #%d 在团队 %s 的成员设置（角色=%s，状态=%s，消费限额模式=%s，云同步席位=%v，云空间上限=%s）",
			actorID, targetUserID, publicID, updated.Role, updated.Status, updated.LimitMode, updated.CloudSyncEnabled, formatCloudStorageOverrideLabel(updated.StorageLimitBytes)),
		map[string]interface{}{
			"category":            logCategoryBeefTVTeam,
			"action":              "admin_update_member",
			"actor_user_id":       actorID,
			"target_user_id":      targetUserID,
			"team_public_id":      publicID,
			"role":                updated.Role,
			"status":              updated.Status,
			"limit_mode":          updated.LimitMode,
			"cloud_sync_enabled":  updated.CloudSyncEnabled,
			"storage_limit_bytes": updated.StorageLimitBytes,
		},
	)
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
	recordEnterpriseManageLogWithOther(targetUserID,
		fmt.Sprintf("管理员 #%d 将用户 #%d 移出团队 %s", actorID, targetUserID, publicID),
		map[string]interface{}{
			"category":       logCategoryBeefTVTeam,
			"action":         "admin_remove_member",
			"actor_user_id":  actorID,
			"target_user_id": targetUserID,
			"team_public_id": publicID,
		},
	)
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
	var cloudSyncSeatUsed int64
	for _, mv := range members {
		if mv.CloudSyncEnabled {
			cloudSyncSeatUsed++
		}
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
			"member_count":               len(members),
			"seat_used":                  cloudSyncSeatUsed,
			"cloud_sync_seat_used":       cloudSyncSeatUsed,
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
	recordEnterpriseManageLogWithOther(actorID,
		fmt.Sprintf("超级管理员 #%d 调整团队「%s」（%s，状态=%s，团队云空间覆盖=%s）",
			actorID, updated.Name, updated.PublicID, updated.Status, formatCloudStorageOverrideLabel(updated.CustomStorageLimitBytes)),
		map[string]interface{}{
			"category":                   logCategoryBeefTVCloudSync,
			"action":                     "admin_update_team_space",
			"actor_user_id":              actorID,
			"team_public_id":             updated.PublicID,
			"team_name":                  updated.Name,
			"status":                     updated.Status,
			"custom_storage_limit_bytes": updated.CustomStorageLimitBytes,
		},
	)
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
	recordEnterpriseManageLogWithOther(targetUserID,
		fmt.Sprintf("超级管理员 #%d 调整用户 #%d 个人云空间上限覆盖为 %s（备注=%s）",
			actorID, targetUserID, formatCloudStorageOverrideLabel(saved.CustomStorageLimitBytes), saved.Note),
		map[string]interface{}{
			"category":                   logCategoryBeefTVCloudSync,
			"action":                     "admin_override_personal_space",
			"space_type":                 "personal",
			"actor_user_id":              actorID,
			"target_user_id":             targetUserID,
			"custom_storage_limit_bytes": saved.CustomStorageLimitBytes,
		},
	)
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
	recordEnterpriseManageLogWithOther(actorID,
		fmt.Sprintf("超级管理员 #%d 更新云同步运行配置", actorID),
		map[string]interface{}{
			"category":      logCategoryBeefTVCloudSync,
			"action":        "admin_update_config",
			"actor_user_id": actorID,
		},
	)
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
	recordEnterpriseManageLogWithOther(actorID,
		fmt.Sprintf("超级管理员 #%d 手动执行全站云同步回收站清理（清理画布 %d 个，素材 %d 个，释放 %s）",
			actorID, res.PurgedTrashCanvases, res.DeletedCOSBlobs, formatCloudBytesHuman(res.FreedBytes)),
		map[string]interface{}{
			"category":        logCategoryBeefTVCloudSync,
			"action":          "admin_gc",
			"actor_user_id":   actorID,
			"purged_canvases": res.PurgedTrashCanvases,
			"freed_blobs":     res.DeletedCOSBlobs,
			"freed_bytes":     res.FreedBytes,
		},
	)
	common.ApiSuccess(c, res)
}
