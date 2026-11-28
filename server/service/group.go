package service

import (
	"strings"

	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func applySpecialUsableGroups(groups map[string]string, userGroup string) {
	if userGroup == "" || groups == nil {
		return
	}
	specialSettings, ok := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.Get(userGroup)
	if !ok {
		return
	}
	for specialGroup, desc := range specialSettings {
		if strings.HasPrefix(specialGroup, "-:") {
			delete(groups, strings.TrimPrefix(specialGroup, "-:"))
			continue
		}
		if strings.HasPrefix(specialGroup, "+:") {
			groups[strings.TrimPrefix(specialGroup, "+:")] = desc
			continue
		}
		groups[specialGroup] = desc
	}
}

func GetUserUsableGroups(userGroup string) map[string]string {
	groupsCopy := setting.GetUserUsableGroupsCopy()
	if userGroup != "" {
		applySpecialUsableGroups(groupsCopy, userGroup)
		// 如果userGroup不在UserUsableGroups中，返回UserUsableGroups + userGroup
		if _, ok := groupsCopy[userGroup]; !ok {
			groupsCopy[userGroup] = "用户分组"
		}
	}
	return groupsCopy
}

func GroupInUserUsableGroups(userGroup, groupName string) bool {
	_, ok := GetUserUsableGroups(userGroup)[groupName]
	return ok
}

// ConsumerEligibleGroups is the consumer-visible pool: configured public
// groups intersected with the account's special-usable restrictions. It does
// not add an unpublished own group and does not expand to administrator-only
// pools. The global market is pinned to GlobalUserGroup independently of the
// domestic public selector.
func ConsumerEligibleGroups(userGroup, walletMarket string) map[string]string {
	if strings.TrimSpace(walletMarket) == SiteMarketGlobal {
		groups := map[string]string{
			GlobalUserGroup: setting.GetUsableGroupDescription(GlobalUserGroup),
		}
		applySpecialUsableGroups(groups, userGroup)
		if desc, ok := groups[GlobalUserGroup]; ok {
			return map[string]string{GlobalUserGroup: desc}
		}
		return map[string]string{}
	}
	public := setting.GetUserUsableGroupsCopy()
	groups := setting.GetUserUsableGroupsCopy()
	applySpecialUsableGroups(groups, userGroup)
	for name := range groups {
		if _, ok := public[name]; !ok {
			delete(groups, name)
		}
	}
	return groups
}

func GroupIsConsumerEligible(userGroup, walletMarket, groupName string) bool {
	if strings.TrimSpace(groupName) == "" {
		return false
	}
	_, ok := ConsumerEligibleGroups(userGroup, walletMarket)[groupName]
	return ok
}

// GetUserAutoGroup 根据用户分组获取自动分组设置
func GetUserAutoGroup(userGroup string) []string {
	groups := GetUserUsableGroups(userGroup)
	autoGroups := make([]string, 0)
	for _, group := range setting.GetAutoGroups() {
		if _, ok := groups[group]; ok {
			autoGroups = append(autoGroups, group)
		}
	}
	return autoGroups
}

// GetUserGroupRatio 获取用户使用某个分组的倍率
// userGroup 用户分组
// group 需要获取倍率的分组
func GetUserGroupRatio(userGroup, group string) float64 {
	ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group)
	if ok {
		return ratio
	}
	return ratio_setting.GetGroupRatio(group)
}
