package ratio_setting

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"strings"
)

const EnterpriseModelGroupsOptionKey = "EnterpriseModelGroups"

// EnterpriseBillingGroup is the ability group operators edit. When the CNY
// pricebook is on, that group plus a saved price decides enterprise access.
// EnterpriseModelGroups remains only for installs that have not turned the
// pricebook on.
const EnterpriseBillingGroup = "企业"

var enterpriseModelGroups = types.NewRWMap[string, string]()

// One source group per public enterprise model keeps routing and its existing
// domestic price together. Wallet ownership always remains enterprise.
func ParseEnterpriseModelGroups(value string) (map[string]string, error) {
	var groups map[string]string
	if err := common.UnmarshalJsonStr(value, &groups); err != nil {
		return nil, err
	}
	if groups == nil || len(groups) > 512 {
		return nil, fmt.Errorf("enterprise catalog must be an object of at most 512 models")
	}
	for model, group := range groups {
		if strings.TrimSpace(model) != model || model == "" || len(model) > 191 || strings.TrimSpace(group) != group || group == "" || len(group) > 64 {
			return nil, fmt.Errorf("invalid enterprise model or source group")
		}
		switch strings.ToLower(group) {
		case "global", "enterprise", "auto", "all":
			return nil, fmt.Errorf("enterprise models require a concrete CNY source group")
		}
	}
	return groups, nil
}
func UpdateEnterpriseModelGroups(value string) error {
	if _, err := ParseEnterpriseModelGroups(value); err != nil {
		return err
	}
	return types.LoadFromJsonString(enterpriseModelGroups, value)
}
func EnterpriseModelGroupsJSON() string {
	v, _ := common.Marshal(enterpriseModelGroups.ReadAll())
	return string(v)
}
func EnterpriseModelGroupsCopy() map[string]string { return enterpriseModelGroups.ReadAll() }
func EnterpriseModelSourceGroup(model string) (string, bool) {
	group, ok := enterpriseModelGroups.Get(model)
	return group, ok && !IsUSDPricebookGroup(group)
}

// Price eligibility is shared by catalog, normal submission and task continuation.
func EnterprisePricedModelSourceGroup(model string) (string, bool) {
	if EnterpriseCNYPricebookEnabled() {
		if !ContainsGroupRatio(EnterpriseBillingGroup) {
			return "", false
		}
		if IsSelfHostedVideoDepthModel(model) {
			return EnterpriseBillingGroup, true
		}
		if _, ok := Hy3DForModel(model); ok {
			return EnterpriseBillingGroup, true
		}
		if _, ok := TokenHubPrevisPricingFor(model); ok {
			return EnterpriseBillingGroup, true
		}
		price, priced := EnterpriseCNYModelPriceFor(model)
		if !priced {
			if spec, ok := FalUpscaleForModel(model); ok && spec.SelfHosted {
				return EnterpriseBillingGroup, true
			}
			return "", false
		}
		if price.VideoPricing != nil {
			if ValidateSelfHostedUpscaleVideoPricing(model, price) {
				return EnterpriseBillingGroup, true
			}
			if _, ok := ResolveEnterpriseVideoModel(model); !ok {
				return "", false
			}
		}
		return EnterpriseBillingGroup, true
	}
	group, ok := EnterpriseModelSourceGroup(model)
	// The source must remain a registered group; its multiplier does not price an exact enterprise book.
	if !ok || !ContainsGroupRatio(group) {
		return "", false
	}
	if _, ok := ResolveVideoModel(model, group); ok {
		return group, true
	}
	if IsCNYPricebookGroup(group) && WorkBuddyCNYPricebookEnabled() {
		_, ok := ResolveWorkBuddyCNYModelPrice(model)
		return group, ok
	}
	_, _, ok = GetModelRatioOrPrice(model)
	return group, ok
}
