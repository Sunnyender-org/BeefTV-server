package controller

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type supplyPackOrder struct {
	Kind        topUpPackKind
	Setting     operation_setting.SupplyPackSetting
	PayAmount   int64
	GrantAmount int64
}

type supplyPackEligibility struct {
	Kind                  topUpPackKind
	Setting               operation_setting.SupplyPackSetting
	Active                bool
	Available             bool
	Visible               bool
	UnavailableReason     string
	HasActiveSubscription bool
	NewUserEligible       bool
	Purchased             bool
	HasPendingOrder       bool
}

type topUpPackKind string

const (
	topUpPackKindSupply  topUpPackKind = "supply_pack"
	topUpPackKindNewUser topUpPackKind = "new_user_pack"
)

func normalizeTopupStorageAmount(amount int64) int64 {
	if operation_setting.GetQuotaDisplayType() != operation_setting.QuotaDisplayTypeTokens {
		return amount
	}
	normalized := decimal.NewFromInt(amount).Div(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	if normalized < 1 {
		return 1
	}
	return normalized
}

func topUpPackSetting(kind topUpPackKind) operation_setting.SupplyPackSetting {
	if kind == topUpPackKindNewUser {
		return operation_setting.GetNewUserPackSetting().Normalized()
	}
	return operation_setting.GetSupplyPackSetting().Normalized()
}

func topUpPackDisplayName(kind topUpPackKind) string {
	if kind == topUpPackKindNewUser {
		return "新人福利包"
	}
	return "补给包"
}

func topUpPackUnavailable(kind topUpPackKind, text string) string {
	if kind == topUpPackKindNewUser {
		return "新人福利包" + text
	}
	return "补给包" + text
}

func evaluateTopUpPack(userId int, kind topUpPackKind) supplyPackEligibility {
	now := common.GetTimestamp()
	setting := topUpPackSetting(kind)
	state := supplyPackEligibility{
		Kind:      kind,
		Setting:   setting,
		Active:    setting.ActiveAt(now),
		Available: setting.ActiveAt(now),
		Visible:   setting.ActiveAt(now),
	}
	if !setting.Enabled {
		state.Visible = false
		state.UnavailableReason = topUpPackUnavailable(kind, "未启用")
		return state
	}
	if !state.Active {
		state.Visible = false
		if setting.StartAt > 0 && now < setting.StartAt {
			state.UnavailableReason = topUpPackUnavailable(kind, "暂未开始")
		} else if setting.EndAt > 0 && now > setting.EndAt {
			state.UnavailableReason = topUpPackUnavailable(kind, "已结束")
		} else {
			state.UnavailableReason = topUpPackUnavailable(kind, "暂不可购买")
		}
		return state
	}
	if setting.PayAmount <= 0 || setting.GrantAmount <= 0 {
		state.Available = false
		state.UnavailableReason = topUpPackUnavailable(kind, "金额配置错误")
		return state
	}
	if setting.PayAmount > MaxSingleTopupAmount || setting.GrantAmount > MaxSingleTopupAmount {
		state.Available = false
		state.UnavailableReason = fmt.Sprintf("%s额度不能超过 %d", topUpPackDisplayName(kind), MaxSingleTopupAmount)
		return state
	}
	if setting.OnlySubscription {
		hasActive, err := model.HasActiveUserSubscription(userId)
		if err != nil {
			state.Available = false
			state.UnavailableReason = "会员状态检查失败"
			return state
		}
		state.HasActiveSubscription = hasActive
		if !hasActive {
			state.Available = false
			state.UnavailableReason = "仅会员可购买"
			return state
		}
	}
	windowStart := setting.WindowStartAt(now)
	successCount, err := model.CountSuccessfulSupplyPackTopUps(userId, setting.Key, windowStart)
	if err != nil {
		state.Available = false
		state.UnavailableReason = "限购状态检查失败"
		return state
	}
	if successCount > 0 {
		state.Purchased = true
		state.Available = false
		if kind == topUpPackKindNewUser {
			state.Visible = false
			state.UnavailableReason = "新人福利包已购买"
			return state
		}
		switch setting.LimitPeriod {
		case operation_setting.SupplyPackLimitWeekly:
			state.UnavailableReason = "本周已购买"
		case operation_setting.SupplyPackLimitMonthly:
			state.UnavailableReason = "本月已购买"
		default:
			state.UnavailableReason = "该补给包已购买"
		}
		return state
	}
	if kind == topUpPackKindNewUser {
		paidCount, err := model.CountSuccessfulTopUpsByUser(userId)
		if err != nil {
			state.Available = false
			state.UnavailableReason = "新人状态检查失败"
			return state
		}
		state.NewUserEligible = paidCount == 0
		if paidCount > 0 {
			state.Available = false
			state.Visible = false
			state.UnavailableReason = "新人福利包仅限未充值新人购买"
			return state
		}
	} else {
		state.NewUserEligible = true
	}
	pendingSince := now - setting.PendingOrderTTLSeconds
	if err := model.ExpireSupplyPackPendingTopUps(userId, setting.Key, pendingSince); err != nil {
		state.Available = false
		state.UnavailableReason = "待支付订单检查失败"
		return state
	}
	pendingCount, err := model.CountOpenSupplyPackTopUps(userId, setting.Key, pendingSince)
	if err != nil {
		state.Available = false
		state.UnavailableReason = "待支付订单检查失败"
		return state
	}
	if pendingCount > 0 {
		state.HasPendingOrder = true
		state.Available = false
		state.UnavailableReason = fmt.Sprintf("已有待支付%s订单", topUpPackDisplayName(kind))
	}
	return state
}

func evaluateSupplyPack(userId int) supplyPackEligibility {
	return evaluateTopUpPack(userId, topUpPackKindSupply)
}

func resolveSupplyPackOrder(userId int) (*supplyPackOrder, string) {
	return resolveTopUpPackOrder(userId, topUpPackKindSupply)
}

func resolveTopUpPackOrder(userId int, kind topUpPackKind) (*supplyPackOrder, string) {
	state := evaluateTopUpPack(userId, kind)
	if !state.Available {
		if state.UnavailableReason != "" {
			return nil, state.UnavailableReason
		}
		return nil, topUpPackUnavailable(kind, "暂不可购买")
	}
	return &supplyPackOrder{
		Kind:        kind,
		Setting:     state.Setting,
		PayAmount:   state.Setting.PayAmount,
		GrantAmount: state.Setting.GrantAmount,
	}, ""
}

func resolveRequestedTopUpPackOrder(userId int, supplyPack bool, newUserPack bool) (*supplyPackOrder, string) {
	if supplyPack && newUserPack {
		return nil, "不能同时选择多个充值包"
	}
	if newUserPack {
		return resolveTopUpPackOrder(userId, topUpPackKindNewUser)
	}
	if supplyPack {
		return resolveTopUpPackOrder(userId, topUpPackKindSupply)
	}
	return nil, ""
}

func applySupplyPackTopUpFields(topUp *model.TopUp, order *supplyPackOrder) {
	if topUp == nil || order == nil {
		return
	}
	topUp.Amount = normalizeTopupStorageAmount(order.GrantAmount)
	topUp.ProductType = model.TopUpProductTypeSupplyPack
	topUp.ProductKey = order.Setting.Key
	topUp.ProductName = order.Setting.Name
	topUp.ProductPayAmount = normalizeTopupStorageAmount(order.PayAmount)
}

func buildSupplyPackInfo(userId int) gin.H {
	return buildTopUpPackInfo(evaluateSupplyPack(userId))
}

func buildNewUserPackInfo(userId int) gin.H {
	return buildTopUpPackInfo(evaluateTopUpPack(userId, topUpPackKindNewUser))
}

func GetNewUserPackPreview(c *gin.Context) {
	info := buildNewUserPackInfo(0)
	info["preview_only"] = true
	common.ApiSuccess(c, info)
}

func buildTopUpPackInfo(state supplyPackEligibility) gin.H {
	setting := state.Setting
	return gin.H{
		"kind":                    string(state.Kind),
		"enabled":                 setting.Enabled,
		"active":                  state.Active,
		"visible":                 state.Visible,
		"available":               state.Available,
		"unavailable_reason":      state.UnavailableReason,
		"key":                     setting.Key,
		"name":                    setting.Name,
		"badge":                   setting.Badge,
		"description":             setting.Description,
		"pay_amount":              setting.PayAmount,
		"grant_amount":            setting.GrantAmount,
		"only_subscription":       setting.OnlySubscription,
		"limit_period":            setting.LimitPeriod,
		"start_at":                setting.StartAt,
		"end_at":                  setting.EndAt,
		"has_active_subscription": state.HasActiveSubscription,
		"new_user_eligible":       state.NewUserEligible,
		"purchased":               state.Purchased,
		"has_pending_order":       state.HasPendingOrder,
	}
}
