package operation_setting

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const defaultSubscriptionBonusCampaignKey = "2026-06-membership-push"

var subscriptionBonusCampaignKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

type SubscriptionBonusPlanGrant struct {
	PlanId  int   `json:"plan_id"`
	Bonus   int64 `json:"bonus"`
	Enabled bool  `json:"enabled"`
}

type SubscriptionBonusSetting struct {
	Enabled bool `json:"enabled"`

	ExistingActiveGrantEnabled bool   `json:"existing_active_grant_enabled"`
	ExistingActiveCampaignKey  string `json:"existing_active_campaign_key"`
	ExistingActiveBonus        int64  `json:"existing_active_bonus"`

	NewPurchaseGrantEnabled bool                         `json:"new_purchase_grant_enabled"`
	NewPurchasePlanGrants   []SubscriptionBonusPlanGrant `json:"new_purchase_plan_grants"`
}

var subscriptionBonusSetting = SubscriptionBonusSetting{
	Enabled:                    false,
	ExistingActiveGrantEnabled: false,
	ExistingActiveCampaignKey:  defaultSubscriptionBonusCampaignKey,
	ExistingActiveBonus:        BalanceAmountToQuota(10),
	NewPurchaseGrantEnabled:    false,
	NewPurchasePlanGrants:      []SubscriptionBonusPlanGrant{},
}

func init() {
	config.GlobalConfig.Register("subscription_bonus_setting", &subscriptionBonusSetting)
}

func GetSubscriptionBonusSetting() *SubscriptionBonusSetting {
	return &subscriptionBonusSetting
}

func BalanceAmountToQuota(amount float64) int64 {
	if amount <= 0 || common.QuotaPerUnit <= 0 {
		return 0
	}
	return int64(amount * common.QuotaPerUnit)
}

func (s *SubscriptionBonusSetting) NormalizedCampaignKey() string {
	key := strings.TrimSpace(s.ExistingActiveCampaignKey)
	if key == "" {
		return defaultSubscriptionBonusCampaignKey
	}
	return key
}

func (s *SubscriptionBonusSetting) EnabledPlanGrants() []SubscriptionBonusPlanGrant {
	if s == nil || len(s.NewPurchasePlanGrants) == 0 {
		return nil
	}
	grants := make([]SubscriptionBonusPlanGrant, 0, len(s.NewPurchasePlanGrants))
	for _, grant := range s.NewPurchasePlanGrants {
		if grant.Enabled && grant.PlanId > 0 && grant.Bonus > 0 {
			grants = append(grants, grant)
		}
	}
	sort.Slice(grants, func(i, j int) bool { return grants[i].PlanId < grants[j].PlanId })
	return grants
}

func (s *SubscriptionBonusSetting) BonusForPlan(planId int) int64 {
	if s == nil || !s.Enabled || !s.NewPurchaseGrantEnabled || planId <= 0 {
		return 0
	}
	for _, grant := range s.NewPurchasePlanGrants {
		if grant.Enabled && grant.PlanId == planId && grant.Bonus > 0 {
			return grant.Bonus
		}
	}
	return 0
}

func ValidateSubscriptionBonusCampaignKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("会员赠送活动 key 不能为空")
	}
	if len(key) > 80 {
		return fmt.Errorf("会员赠送活动 key 不能超过 80 个字符")
	}
	if !subscriptionBonusCampaignKeyPattern.MatchString(key) {
		return fmt.Errorf("会员赠送活动 key 只能包含字母、数字、点、下划线、冒号和短横线")
	}
	return nil
}

func ValidateSubscriptionBonusPlanGrants(grants []SubscriptionBonusPlanGrant) error {
	seen := map[int]struct{}{}
	for i, grant := range grants {
		if !grant.Enabled {
			continue
		}
		if grant.PlanId <= 0 {
			return fmt.Errorf("第 %d 行会员计划 ID 必须大于 0", i+1)
		}
		if grant.Bonus <= 0 {
			return fmt.Errorf("第 %d 行赠送额度必须大于 0", i+1)
		}
		if _, ok := seen[grant.PlanId]; ok {
			return fmt.Errorf("会员计划 #%d 重复配置", grant.PlanId)
		}
		seen[grant.PlanId] = struct{}{}
	}
	return nil
}

func HasPositiveSubscriptionBonusPlanGrant(grants []SubscriptionBonusPlanGrant) bool {
	for _, grant := range grants {
		if grant.Enabled && grant.PlanId > 0 && grant.Bonus > 0 {
			return true
		}
	}
	return false
}
