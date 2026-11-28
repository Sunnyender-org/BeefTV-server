package controller

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ---- Shared types ----

type SubscriptionPlanDTO struct {
	Plan                                model.SubscriptionPlan `json:"plan"`
	NewPurchaseBonusQuota               int64                  `json:"new_purchase_bonus_quota,omitempty"`
	NewUserDiscountAvailable            bool                   `json:"new_user_discount_available,omitempty"`
	NewUserDiscount                     float64                `json:"new_user_discount,omitempty"`
	NewUserDiscountPriceAmount          float64                `json:"new_user_discount_price_amount,omitempty"`
	NewUserDiscountBasePrice            float64                `json:"new_user_discount_base_price_amount,omitempty"`
	NewUserDiscountQuarterlyPriceAmount float64                `json:"new_user_discount_quarterly_price_amount,omitempty"`
	NewUserDiscountQuarterlyBasePrice   float64                `json:"new_user_discount_quarterly_base_price_amount,omitempty"`
	NewUserDiscountExpiresAt            int64                  `json:"new_user_discount_expires_at,omitempty"`
	RenewalAvailable                    bool                   `json:"renewal_available,omitempty"`
	RenewalDiscount                     float64                `json:"renewal_discount,omitempty"`
	RenewalPriceAmount                  float64                `json:"renewal_price_amount,omitempty"`
	RenewalBasePrice                    float64                `json:"renewal_base_price_amount,omitempty"`
	RenewalEndTime                      int64                  `json:"renewal_subscription_end_time,omitempty"`
	QuarterlyDiscount                   float64                `json:"quarterly_discount,omitempty"`
	QuarterlyPriceAmount                float64                `json:"quarterly_price_amount,omitempty"`
	QuarterlyBasePrice                  float64                `json:"quarterly_base_price_amount,omitempty"`
}

func toSubscriptionPlanDTO(plan model.SubscriptionPlan, setting *operation_setting.SubscriptionBonusSetting) SubscriptionPlanDTO {
	dto := SubscriptionPlanDTO{
		Plan:                 plan,
		QuarterlyDiscount:    plan.NormalizedQuarterlyDiscount(),
		QuarterlyPriceAmount: model.CalculateSubscriptionQuarterlyPrice(&plan),
		QuarterlyBasePrice:   model.RoundSubscriptionMoney(plan.PriceAmount * model.SubscriptionQuarterlyDurationMultiplier),
	}
	if setting != nil {
		dto.NewPurchaseBonusQuota = setting.BonusForPlan(plan.Id)
	}
	return dto
}

func enrichSubscriptionPlanRenewalDTO(dto *SubscriptionPlanDTO, userId int) {
	if dto == nil || userId <= 0 || dto.Plan.Id <= 0 {
		return
	}
	sub, err := model.GetActiveUserSubscriptionOfPlan(userId, dto.Plan.Id)
	if err != nil || sub == nil {
		return
	}
	dto.RenewalAvailable = true
	dto.RenewalDiscount = dto.Plan.NormalizedRenewalDiscount()
	dto.RenewalPriceAmount = model.CalculateSubscriptionRenewalPrice(&dto.Plan)
	dto.RenewalBasePrice = dto.Plan.PriceAmount
	dto.RenewalEndTime = sub.EndTime
}

func enrichSubscriptionPlanNewUserDiscountDTO(dto *SubscriptionPlanDTO, state newUserSubscriptionDiscountState) {
	if dto == nil || !state.Available || dto.RenewalAvailable {
		return
	}
	dto.NewUserDiscountAvailable = true
	dto.NewUserDiscount = state.Discount
	dto.NewUserDiscountBasePrice = dto.Plan.PriceAmount
	dto.NewUserDiscountPriceAmount = model.RoundSubscriptionMoney(dto.Plan.PriceAmount * state.Discount)
	dto.NewUserDiscountQuarterlyBasePrice = dto.QuarterlyBasePrice
	dto.NewUserDiscountQuarterlyPriceAmount = model.RoundSubscriptionMoney(dto.QuarterlyPriceAmount * state.Discount)
	dto.NewUserDiscountExpiresAt = state.ExpiresAt
}

type BillingPreferenceRequest struct {
	BillingPreference        string `json:"billing_preference"`
	SubscriptionConsumeOrder string `json:"subscription_consume_order"`
}

type SubscriptionDailyRefreshRequest struct {
	SubscriptionId int `json:"subscription_id"`
}

type adminSubscriptionActionRequest struct {
	ForceClawback bool `json:"force_clawback"`
}

func getAdminSubscriptionActionOptions(c *gin.Context) model.AdminSubscriptionActionOptions {
	force := strings.EqualFold(strings.TrimSpace(c.Query("force_clawback")), "true") ||
		strings.TrimSpace(c.Query("force_clawback")) == "1"
	if !force && c.Request != nil && c.Request.ContentLength > 0 {
		var req adminSubscriptionActionRequest
		if err := c.ShouldBindJSON(&req); err == nil && req.ForceClawback {
			force = true
		}
	}
	return model.AdminSubscriptionActionOptions{ForceClawback: force}
}

// ---- User APIs ----

func GetSubscriptionPlans(c *gin.Context) {
	var plans []model.SubscriptionPlan
	if err := model.DB.Where("enabled = ?", true).Order("sort_order desc, id desc").Find(&plans).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	result := make([]SubscriptionPlanDTO, 0, len(plans))
	bonusSetting := operation_setting.GetSubscriptionBonusSetting()
	userId := c.GetInt("id")
	newUserDiscount, err := evaluateNewUserSubscriptionDiscount(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	for _, p := range plans {
		dto := toSubscriptionPlanDTO(p, bonusSetting)
		enrichSubscriptionPlanRenewalDTO(&dto, userId)
		enrichSubscriptionPlanNewUserDiscountDTO(&dto, newUserDiscount)
		result = append(result, dto)
	}
	common.ApiSuccess(c, result)
}

func GetSubscriptionSelf(c *gin.Context) {
	userId := c.GetInt("id")
	settingMap, _ := model.GetUserSetting(userId, false)
	pref := common.NormalizeBillingPreference(settingMap.BillingPreference)
	consumeOrder := common.NormalizeSubscriptionConsumeOrder(settingMap.SubscriptionConsumeOrder)

	// Get all subscriptions (including expired)
	allSubscriptions, err := model.GetAllUserSubscriptions(userId)
	if err != nil {
		allSubscriptions = []model.SubscriptionSummary{}
	}

	// Get active subscriptions for backward compatibility
	activeSubscriptions, err := model.GetAllActiveUserSubscriptions(userId)
	if err != nil {
		activeSubscriptions = []model.SubscriptionSummary{}
	}

	common.ApiSuccess(c, gin.H{
		"billing_preference":         pref,
		"subscription_consume_order": consumeOrder,
		"subscriptions":              activeSubscriptions, // all active subscriptions
		"all_subscriptions":          allSubscriptions,    // all subscriptions including expired
	})
}

func UpdateSubscriptionPreference(c *gin.Context) {
	userId := c.GetInt("id")
	var req BillingPreferenceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}

	user, err := model.GetUserById(userId, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	current := user.GetSetting()

	// Partial update: only fields explicitly present in the request body
	// get rewritten. Frontend always PUTs one preference at a time
	// (billing_preference OR subscription_consume_order), so the other
	// must not be silently reset.
	if strings.TrimSpace(req.BillingPreference) != "" {
		current.BillingPreference = common.NormalizeBillingPreference(req.BillingPreference)
	}
	if strings.TrimSpace(req.SubscriptionConsumeOrder) != "" {
		current.SubscriptionConsumeOrder = common.NormalizeSubscriptionConsumeOrder(req.SubscriptionConsumeOrder)
	}

	// Settings-only write: see model.UpdateUserSetting. Routing this through the
	// generic Update would also carry the caller's user snapshot into the row.
	if err := model.UpdateUserSetting(user.Id, current); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"billing_preference":         current.BillingPreference,
		"subscription_consume_order": current.SubscriptionConsumeOrder,
	})
}

func ClaimSubscriptionDailyRefresh(c *gin.Context) {
	userId := c.GetInt("id")
	var req SubscriptionDailyRefreshRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.SubscriptionId <= 0 {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	result, err := model.ClaimSubscriptionDailyRefresh(userId, req.SubscriptionId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

// ---- Admin APIs ----

func AdminListSubscriptionPlans(c *gin.Context) {
	var plans []model.SubscriptionPlan
	if err := model.DB.Order("sort_order desc, id desc").Find(&plans).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	result := make([]SubscriptionPlanDTO, 0, len(plans))
	bonusSetting := operation_setting.GetSubscriptionBonusSetting()
	for _, p := range plans {
		result = append(result, toSubscriptionPlanDTO(p, bonusSetting))
	}
	common.ApiSuccess(c, result)
}

type AdminUpsertSubscriptionPlanRequest struct {
	Plan model.SubscriptionPlan `json:"plan"`
}

func AdminCreateSubscriptionPlan(c *gin.Context) {
	var req AdminUpsertSubscriptionPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	req.Plan.Id = 0
	if strings.TrimSpace(req.Plan.Title) == "" {
		common.ApiErrorMsg(c, "套餐标题不能为空")
		return
	}
	if req.Plan.PriceAmount < 0 {
		common.ApiErrorMsg(c, "价格不能为负数")
		return
	}
	if req.Plan.PriceAmount > 9999 {
		common.ApiErrorMsg(c, "价格不能超过9999")
		return
	}
	if req.Plan.RenewalDiscount <= 0 {
		req.Plan.RenewalDiscount = 1
	}
	if req.Plan.RenewalDiscount > 1 {
		common.ApiErrorMsg(c, "续费折扣不能大于1")
		return
	}
	if req.Plan.QuarterlyDiscount <= 0 {
		req.Plan.QuarterlyDiscount = 0.9
	}
	if req.Plan.QuarterlyDiscount > 1 {
		common.ApiErrorMsg(c, "季卡折扣不能大于1")
		return
	}
	if req.Plan.Currency == "" {
		req.Plan.Currency = "USD"
	}
	req.Plan.Currency = "USD"
	if req.Plan.DurationUnit == "" {
		req.Plan.DurationUnit = model.SubscriptionDurationMonth
	}
	if req.Plan.DurationValue <= 0 && req.Plan.DurationUnit != model.SubscriptionDurationCustom {
		req.Plan.DurationValue = 1
	}
	if req.Plan.MaxPurchasePerUser < 0 {
		common.ApiErrorMsg(c, "购买上限不能为负数")
		return
	}
	if req.Plan.TotalAmount < 0 {
		common.ApiErrorMsg(c, "总额度不能为负数")
		return
	}
	req.Plan.UpgradeGroup = strings.TrimSpace(req.Plan.UpgradeGroup)
	if req.Plan.UpgradeGroup != "" {
		if _, ok := ratio_setting.GetGroupRatioCopy()[req.Plan.UpgradeGroup]; !ok {
			common.ApiErrorMsg(c, "升级分组不存在")
			return
		}
	}
	req.Plan.QuotaResetPeriod = model.NormalizeResetPeriod(req.Plan.QuotaResetPeriod)
	if req.Plan.QuotaResetPeriod == model.SubscriptionResetCustom && req.Plan.QuotaResetCustomSeconds <= 0 {
		common.ApiErrorMsg(c, "自定义重置周期需大于0秒")
		return
	}
	if req.Plan.DailyRefreshLimit < 0 {
		common.ApiErrorMsg(c, "刷新次数不能为负数")
		return
	}
	if req.Plan.DailyRefreshValidDays < 0 {
		common.ApiErrorMsg(c, "刷新有效天数不能为负数")
		return
	}
	if req.Plan.DailyRefreshValidFrom < 0 || req.Plan.DailyRefreshValidUntil < 0 {
		common.ApiErrorMsg(c, "刷新有效期时间不能为负数")
		return
	}
	if req.Plan.DailyRefreshValidFrom > 0 && req.Plan.DailyRefreshValidUntil > 0 && req.Plan.DailyRefreshValidUntil <= req.Plan.DailyRefreshValidFrom {
		common.ApiErrorMsg(c, "刷新结束时间必须晚于开始时间")
		return
	}
	if req.Plan.DailyRefreshAmount < 0 {
		common.ApiErrorMsg(c, "刷新额度不能为负数")
		return
	}
	if req.Plan.DailyRefreshEnabled && req.Plan.DailyRefreshLimit <= 0 {
		req.Plan.DailyRefreshLimit = 1
	}
	req.Plan.DailyRefreshAmount = 0
	err := model.DB.Create(&req.Plan).Error
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(req.Plan.Id)
	common.ApiSuccess(c, req.Plan)
}

func AdminUpdateSubscriptionPlan(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	if id <= 0 {
		common.ApiErrorMsg(c, "无效的ID")
		return
	}
	var req AdminUpsertSubscriptionPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	if strings.TrimSpace(req.Plan.Title) == "" {
		common.ApiErrorMsg(c, "套餐标题不能为空")
		return
	}
	if req.Plan.PriceAmount < 0 {
		common.ApiErrorMsg(c, "价格不能为负数")
		return
	}
	if req.Plan.PriceAmount > 9999 {
		common.ApiErrorMsg(c, "价格不能超过9999")
		return
	}
	if req.Plan.RenewalDiscount <= 0 {
		req.Plan.RenewalDiscount = 1
	}
	if req.Plan.RenewalDiscount > 1 {
		common.ApiErrorMsg(c, "续费折扣不能大于1")
		return
	}
	if req.Plan.QuarterlyDiscount <= 0 {
		req.Plan.QuarterlyDiscount = 0.9
	}
	if req.Plan.QuarterlyDiscount > 1 {
		common.ApiErrorMsg(c, "季卡折扣不能大于1")
		return
	}
	req.Plan.Id = id
	if req.Plan.Currency == "" {
		req.Plan.Currency = "USD"
	}
	req.Plan.Currency = "USD"
	if req.Plan.DurationUnit == "" {
		req.Plan.DurationUnit = model.SubscriptionDurationMonth
	}
	if req.Plan.DurationValue <= 0 && req.Plan.DurationUnit != model.SubscriptionDurationCustom {
		req.Plan.DurationValue = 1
	}
	if req.Plan.MaxPurchasePerUser < 0 {
		common.ApiErrorMsg(c, "购买上限不能为负数")
		return
	}
	if req.Plan.TotalAmount < 0 {
		common.ApiErrorMsg(c, "总额度不能为负数")
		return
	}
	req.Plan.UpgradeGroup = strings.TrimSpace(req.Plan.UpgradeGroup)
	if req.Plan.UpgradeGroup != "" {
		if _, ok := ratio_setting.GetGroupRatioCopy()[req.Plan.UpgradeGroup]; !ok {
			common.ApiErrorMsg(c, "升级分组不存在")
			return
		}
	}
	req.Plan.QuotaResetPeriod = model.NormalizeResetPeriod(req.Plan.QuotaResetPeriod)
	if req.Plan.QuotaResetPeriod == model.SubscriptionResetCustom && req.Plan.QuotaResetCustomSeconds <= 0 {
		common.ApiErrorMsg(c, "自定义重置周期需大于0秒")
		return
	}
	if req.Plan.DailyRefreshLimit < 0 {
		common.ApiErrorMsg(c, "刷新次数不能为负数")
		return
	}
	if req.Plan.DailyRefreshValidDays < 0 {
		common.ApiErrorMsg(c, "刷新有效天数不能为负数")
		return
	}
	if req.Plan.DailyRefreshValidFrom < 0 || req.Plan.DailyRefreshValidUntil < 0 {
		common.ApiErrorMsg(c, "刷新有效期时间不能为负数")
		return
	}
	if req.Plan.DailyRefreshValidFrom > 0 && req.Plan.DailyRefreshValidUntil > 0 && req.Plan.DailyRefreshValidUntil <= req.Plan.DailyRefreshValidFrom {
		common.ApiErrorMsg(c, "刷新结束时间必须晚于开始时间")
		return
	}
	if req.Plan.DailyRefreshAmount < 0 {
		common.ApiErrorMsg(c, "刷新额度不能为负数")
		return
	}
	if req.Plan.DailyRefreshEnabled && req.Plan.DailyRefreshLimit <= 0 {
		req.Plan.DailyRefreshLimit = 1
	}
	req.Plan.DailyRefreshAmount = 0

	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// update plan (allow zero values updates with map)
		updateMap := map[string]interface{}{
			"title":                      req.Plan.Title,
			"subtitle":                   req.Plan.Subtitle,
			"price_amount":               req.Plan.PriceAmount,
			"currency":                   req.Plan.Currency,
			"renewal_discount":           req.Plan.RenewalDiscount,
			"quarterly_discount":         req.Plan.QuarterlyDiscount,
			"duration_unit":              req.Plan.DurationUnit,
			"duration_value":             req.Plan.DurationValue,
			"custom_seconds":             req.Plan.CustomSeconds,
			"enabled":                    req.Plan.Enabled,
			"sort_order":                 req.Plan.SortOrder,
			"stripe_price_id":            req.Plan.StripePriceId,
			"creem_product_id":           req.Plan.CreemProductId,
			"max_purchase_per_user":      req.Plan.MaxPurchasePerUser,
			"total_amount":               req.Plan.TotalAmount,
			"upgrade_group":              req.Plan.UpgradeGroup,
			"quota_reset_period":         req.Plan.QuotaResetPeriod,
			"quota_reset_custom_seconds": req.Plan.QuotaResetCustomSeconds,
			"daily_refresh_enabled":      req.Plan.DailyRefreshEnabled,
			"daily_refresh_limit":        req.Plan.DailyRefreshLimit,
			"daily_refresh_valid_days":   req.Plan.DailyRefreshValidDays,
			"daily_refresh_valid_from":   req.Plan.DailyRefreshValidFrom,
			"daily_refresh_valid_until":  req.Plan.DailyRefreshValidUntil,
			"daily_refresh_amount":       req.Plan.DailyRefreshAmount,
			"updated_at":                 common.GetTimestamp(),
		}
		if err := tx.Model(&model.SubscriptionPlan{}).Where("id = ?", id).Updates(updateMap).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(id)
	common.ApiSuccess(c, nil)
}

type AdminUpdateSubscriptionPlanStatusRequest struct {
	Enabled *bool `json:"enabled"`
}

func AdminUpdateSubscriptionPlanStatus(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	if id <= 0 {
		common.ApiErrorMsg(c, "无效的ID")
		return
	}
	var req AdminUpdateSubscriptionPlanStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	if err := model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", id).Update("enabled", *req.Enabled).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(id)
	common.ApiSuccess(c, nil)
}

type AdminBindSubscriptionRequest struct {
	UserId       int    `json:"user_id"`
	PlanId       int    `json:"plan_id"`
	BillingCycle string `json:"billing_cycle"`
}

func AdminBindSubscription(c *gin.Context) {
	var req AdminBindSubscriptionRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.UserId <= 0 || req.PlanId <= 0 {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	msg, err := model.AdminBindSubscriptionWithBillingCycle(req.UserId, req.PlanId, req.BillingCycle, "")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if msg != "" {
		common.ApiSuccess(c, gin.H{"message": msg})
		return
	}
	common.ApiSuccess(c, nil)
}

// ---- Admin: user subscription management ----

// AdminListAllUserSubscriptions powers the cross-user 月卡复盘 admin
// table. Differs from AdminListUserSubscriptions (which lists subs for
// ONE user) — this one supports pagination + filters + an opt-in
// "include consumed totals" flag.
func AdminListAllUserSubscriptions(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("page_size"))
	daysLt, _ := strconv.Atoi(c.Query("days_remaining_lt"))
	planId, _ := strconv.Atoi(c.Query("plan_id"))
	includeConsumed := c.Query("include_consumed") == "true"
	sortDesc := c.Query("sort_desc") == "true"

	params := model.AdminFetchUserSubscriptionsParams{
		Status:          c.Query("status"),
		PlanId:          planId,
		UsernameKeyword: c.Query("keyword"),
		DaysRemainingLt: daysLt,
		IncludeConsumed: includeConsumed,
		SortBy:          c.Query("sort_by"),
		SortDesc:        sortDesc,
		Page:            page,
		PageSize:        pageSize,
	}
	rows, total, err := model.AdminFetchUserSubscriptions(params)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize <= 0 {
		params.PageSize = 20
	}
	common.ApiSuccess(c, gin.H{
		"items":     rows,
		"total":     total,
		"page":      params.Page,
		"page_size": params.PageSize,
	})
}

func AdminListUserSubscriptions(c *gin.Context) {
	userId, _ := strconv.Atoi(c.Param("id"))
	if userId <= 0 {
		common.ApiErrorMsg(c, "无效的用户ID")
		return
	}
	subs, err := model.GetAllUserSubscriptions(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, subs)
}

type AdminCreateUserSubscriptionRequest struct {
	PlanId       int    `json:"plan_id"`
	BillingCycle string `json:"billing_cycle"`
}

// AdminCreateUserSubscription creates a new user subscription from a plan (no payment).
func AdminCreateUserSubscription(c *gin.Context) {
	userId, _ := strconv.Atoi(c.Param("id"))
	if userId <= 0 {
		common.ApiErrorMsg(c, "无效的用户ID")
		return
	}
	var req AdminCreateUserSubscriptionRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanId <= 0 {
		common.ApiErrorMsg(c, "参数错误")
		return
	}
	msg, err := model.AdminBindSubscriptionWithBillingCycle(userId, req.PlanId, req.BillingCycle, "")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if msg != "" {
		common.ApiSuccess(c, gin.H{"message": msg})
		return
	}
	common.ApiSuccess(c, nil)
}

// AdminInvalidateUserSubscription cancels a user subscription immediately.
func AdminInvalidateUserSubscription(c *gin.Context) {
	subId, _ := strconv.Atoi(c.Param("id"))
	if subId <= 0 {
		common.ApiErrorMsg(c, "无效的订阅ID")
		return
	}
	result, err := model.AdminInvalidateUserSubscription(subId, getAdminSubscriptionActionOptions(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

// AdminDeleteUserSubscription hard-deletes a user subscription.
func AdminDeleteUserSubscription(c *gin.Context) {
	subId, _ := strconv.Atoi(c.Param("id"))
	if subId <= 0 {
		common.ApiErrorMsg(c, "无效的订阅ID")
		return
	}
	result, err := model.AdminDeleteUserSubscription(subId, getAdminSubscriptionActionOptions(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
