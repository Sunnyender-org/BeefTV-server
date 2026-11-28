package ratio_setting

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// PricebookBinding says which token/channel groups are billed by one managed
// pricebook, and which group newly provisioned managed tokens are placed in.
//
// Before this existed the CNY pricebook group was the compile-time constant
// "workbuddy" and roughly twenty call sites compared against it directly, so
// renaming the group, running two group names side by side during a
// migration, or adding a second region meant a code change and a release.
// The defaults below reproduce that historical behaviour exactly; operators
// change it through the PricebookBindings option without redeploying.
type PricebookBinding struct {
	ID             string   `json:"id"`
	Currency       string   `json:"currency"`
	Groups         []string `json:"groups"`
	ProvisionGroup string   `json:"provision_group"`
	ManagedCatalog bool     `json:"managed_catalog"`
}

const PricebookBindingsOptionKey = "PricebookBindings"

const (
	PricebookCurrencyCNY = "CNY"
	PricebookCurrencyUSD = "USD"
)

func defaultPricebookBindings() []PricebookBinding {
	return []PricebookBinding{
		{ID: WorkBuddyCNYPricebookID, Currency: PricebookCurrencyCNY, Groups: []string{WorkBuddyCNYPricebookGroup}, ProvisionGroup: WorkBuddyCNYPricebookGroup, ManagedCatalog: true},
		{ID: GlobalUSDPricebookID, Currency: PricebookCurrencyUSD, Groups: []string{GlobalUSDPricebookGroup}, ProvisionGroup: GlobalUSDPricebookGroup},
	}
}

var (
	pricebookBindingsMu sync.RWMutex
	pricebookBindings   = defaultPricebookBindings()
)

func normalizeGroupName(group string) string {
	return strings.TrimSpace(group)
}

// ParsePricebookBindings validates the option JSON. The CNY and USD pricebooks
// must both be present exactly once, every binding needs at least one group, the
// provision group must be one of its groups, and no group may belong to two
// pricebooks (a request's group decides which price it pays; ambiguity is a bug).
func ParsePricebookBindings(raw string) ([]PricebookBinding, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" || raw == "{}" {
		return defaultPricebookBindings(), nil
	}
	var bindings []PricebookBinding
	if err := json.Unmarshal([]byte(raw), &bindings); err != nil {
		return nil, fmt.Errorf("pricebook bindings must be a JSON array: %w", err)
	}
	seenID := map[string]struct{}{}
	seenGroup := map[string]string{}
	for index := range bindings {
		binding := &bindings[index]
		binding.ID = strings.TrimSpace(binding.ID)
		binding.Currency = strings.ToUpper(strings.TrimSpace(binding.Currency))
		binding.ProvisionGroup = normalizeGroupName(binding.ProvisionGroup)
		if binding.ID == "" {
			return nil, fmt.Errorf("pricebook binding %d has no id", index)
		}
		if _, dup := seenID[binding.ID]; dup {
			return nil, fmt.Errorf("pricebook %s is bound twice", binding.ID)
		}
		seenID[binding.ID] = struct{}{}
		if binding.Currency != PricebookCurrencyCNY && binding.Currency != PricebookCurrencyUSD {
			return nil, fmt.Errorf("pricebook %s currency must be CNY or USD", binding.ID)
		}
		groups := make([]string, 0, len(binding.Groups))
		for _, group := range binding.Groups {
			group = normalizeGroupName(group)
			if group == "" {
				continue
			}
			if owner, taken := seenGroup[group]; taken {
				return nil, fmt.Errorf("group %s is bound to both %s and %s", group, owner, binding.ID)
			}
			seenGroup[group] = binding.ID
			groups = append(groups, group)
		}
		if len(groups) == 0 {
			return nil, fmt.Errorf("pricebook %s has no groups", binding.ID)
		}
		sort.Strings(groups)
		binding.Groups = groups
		if binding.ProvisionGroup == "" {
			binding.ProvisionGroup = groups[0]
		}
		if !containsGroup(groups, binding.ProvisionGroup) {
			return nil, fmt.Errorf("pricebook %s provision group %s is not one of its groups", binding.ID, binding.ProvisionGroup)
		}
	}
	if _, ok := seenID[WorkBuddyCNYPricebookID]; !ok {
		return nil, fmt.Errorf("pricebook bindings must include %s", WorkBuddyCNYPricebookID)
	}
	if _, ok := seenID[GlobalUSDPricebookID]; !ok {
		return nil, fmt.Errorf("pricebook bindings must include %s", GlobalUSDPricebookID)
	}
	return bindings, nil
}

func UpdatePricebookBindings(raw string) error {
	bindings, err := ParsePricebookBindings(raw)
	if err != nil {
		return err
	}
	pricebookBindingsMu.Lock()
	pricebookBindings = bindings
	pricebookBindingsMu.Unlock()
	return nil
}

func PricebookBindingsJSON() string {
	pricebookBindingsMu.RLock()
	defer pricebookBindingsMu.RUnlock()
	data, err := json.Marshal(pricebookBindings)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func GetPricebookBindingsCopy() []PricebookBinding {
	pricebookBindingsMu.RLock()
	defer pricebookBindingsMu.RUnlock()
	out := make([]PricebookBinding, len(pricebookBindings))
	for index, binding := range pricebookBindings {
		groups := make([]string, len(binding.Groups))
		copy(groups, binding.Groups)
		binding.Groups = groups
		out[index] = binding
	}
	return out
}

func pricebookBindingByID(id string) (PricebookBinding, bool) {
	pricebookBindingsMu.RLock()
	defer pricebookBindingsMu.RUnlock()
	for _, binding := range pricebookBindings {
		if binding.ID == id {
			return binding, true
		}
	}
	return PricebookBinding{}, false
}

func containsGroup(groups []string, group string) bool {
	for _, item := range groups {
		if item == group {
			return true
		}
	}
	return false
}

// PricebookIDForGroup returns the managed pricebook that bills requests from
// this group, or "" when the group is billed by the ordinary ratio tables.
func PricebookIDForGroup(group string) string {
	group = normalizeGroupName(group)
	pricebookBindingsMu.RLock()
	defer pricebookBindingsMu.RUnlock()
	for _, binding := range pricebookBindings {
		if containsGroup(binding.Groups, group) {
			return binding.ID
		}
	}
	return ""
}

// IsCNYPricebookGroup replaces every former `group == WorkBuddyCNYPricebookGroup`.
func IsCNYPricebookGroup(group string) bool {
	return PricebookIDForGroup(group) == WorkBuddyCNYPricebookID
}

func IsUSDPricebookGroup(group string) bool {
	return PricebookIDForGroup(group) == GlobalUSDPricebookID
}

// CNYPricebookGroups are all groups currently billed by the CNY pricebook, in
// stable order. During a rename both the old and the new name are listed.
func CNYPricebookGroups() []string {
	binding, ok := pricebookBindingByID(WorkBuddyCNYPricebookID)
	if !ok {
		return []string{WorkBuddyCNYPricebookGroup}
	}
	groups := make([]string, len(binding.Groups))
	copy(groups, binding.Groups)
	return groups
}

// CNYProvisionGroup is the group newly ensured managed tokens are placed in.
func CNYProvisionGroup() string {
	binding, ok := pricebookBindingByID(WorkBuddyCNYPricebookID)
	if !ok || binding.ProvisionGroup == "" {
		return WorkBuddyCNYPricebookGroup
	}
	return binding.ProvisionGroup
}
