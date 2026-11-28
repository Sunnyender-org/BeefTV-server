package ratio_setting

import (
	"strings"
	"testing"
)

func resetPricebookBindings(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		pricebookBindingsMu.Lock()
		pricebookBindings = defaultPricebookBindings()
		pricebookBindingsMu.Unlock()
	})
}

func TestPricebookBindingsDefaultsReproduceTheHistoricalConstants(t *testing.T) {
	resetPricebookBindings(t)
	if !IsCNYPricebookGroup("workbuddy") || IsCNYPricebookGroup("bflabs") || IsCNYPricebookGroup("global") {
		t.Fatalf("default CNY membership is wrong")
	}
	if !IsUSDPricebookGroup("global") {
		t.Fatalf("default USD membership is wrong")
	}
	if got := CNYProvisionGroup(); got != "workbuddy" {
		t.Fatalf("default provision group = %q", got)
	}
	if got := PricebookIDForGroup("default"); got != "" {
		t.Fatalf("ordinary group must not map to a pricebook, got %q", got)
	}
	if got, ok := WorkBuddyRequiredSourceGroup("gpt-image-2"); !ok || got != "workbuddy" {
		t.Fatalf("self-sourced route must resolve to the provision group, got %q %v", got, ok)
	}
	if got, ok := WorkBuddyRequiredSourceGroup(TokenBoxVideoModel); !ok || got != TokenBoxVideoGroup {
		t.Fatalf("seedance keeps its TokenBox source group, got %q", got)
	}
}

func TestPricebookBindingsRenameRunsBothNamesThenDropsTheOld(t *testing.T) {
	resetPricebookBindings(t)
	both := `[{"id":"workbuddy_cny_v1","currency":"CNY","groups":["bflabs","workbuddy"],"provision_group":"bflabs","managed_catalog":true},{"id":"global_usd_v1","currency":"USD","groups":["global"]}]`
	if err := UpdatePricebookBindings(both); err != nil {
		t.Fatalf("update: %v", err)
	}
	if !IsCNYPricebookGroup("workbuddy") || !IsCNYPricebookGroup("bflabs") {
		t.Fatalf("both names must bill by the CNY pricebook during the rename")
	}
	if got := CNYProvisionGroup(); got != "bflabs" {
		t.Fatalf("new tokens must land in bflabs, got %q", got)
	}
	if got := strings.Join(CNYPricebookGroups(), ","); got != "bflabs,workbuddy" {
		t.Fatalf("groups = %q", got)
	}
	if !IsTokenBoxVideoRoute("bflabs", TokenBoxVideoModel) || !IsTokenBoxVideoRoute("workbuddy", TokenBoxVideoModel) {
		t.Fatalf("per-second video billing must follow the pricebook membership, not a name")
	}
	if !UsesDomesticVideoPriceLadder("bflabs") {
		t.Fatalf("domestic video ladder must follow the pricebook membership")
	}
	// A channel that only carries the old name still serves a request using the new name for self-sourced models:
	// the reconcile step adds the new name; until then the route must not be considered allowed.
	if WorkBuddyRouteAllowsChannel("bflabs", "gpt-image-2", []string{"workbuddy"}) {
		t.Fatalf("channel without the using group must not be allowed")
	}
	if !WorkBuddyRouteAllowsChannel("bflabs", "gpt-image-2", []string{"workbuddy", "bflabs"}) {
		t.Fatalf("channel carrying the using group must be allowed for a self-sourced model")
	}
	if WorkBuddyRouteAllowsChannel("bflabs", TokenBoxVideoModel, []string{"bflabs"}) {
		t.Fatalf("seedance still requires the TokenBox source group on the channel")
	}
	if !WorkBuddyRouteAllowsChannel("bflabs", TokenBoxVideoModel, []string{"bflabs", TokenBoxVideoGroup}) {
		t.Fatalf("seedance with both groups must be allowed")
	}

	only := `[{"id":"workbuddy_cny_v1","currency":"CNY","groups":["bflabs"],"managed_catalog":true},{"id":"global_usd_v1","currency":"USD","groups":["global"]}]`
	if err := UpdatePricebookBindings(only); err != nil {
		t.Fatalf("update: %v", err)
	}
	if IsCNYPricebookGroup("workbuddy") {
		t.Fatalf("old name must stop billing by the CNY pricebook once dropped")
	}
	if got := CNYProvisionGroup(); got != "bflabs" {
		t.Fatalf("provision group defaults to the only group, got %q", got)
	}
}

func TestPricebookBindingsRejectAmbiguousOrIncompleteConfigs(t *testing.T) {
	resetPricebookBindings(t)
	cases := map[string]string{
		"group in two pricebooks":  `[{"id":"workbuddy_cny_v1","currency":"CNY","groups":["shared"]},{"id":"global_usd_v1","currency":"USD","groups":["shared"]}]`,
		"provision outside groups": `[{"id":"workbuddy_cny_v1","currency":"CNY","groups":["bflabs"],"provision_group":"workbuddy"},{"id":"global_usd_v1","currency":"USD","groups":["global"]}]`,
		"missing usd pricebook":    `[{"id":"workbuddy_cny_v1","currency":"CNY","groups":["bflabs"]}]`,
		"empty groups":             `[{"id":"workbuddy_cny_v1","currency":"CNY","groups":[]},{"id":"global_usd_v1","currency":"USD","groups":["global"]}]`,
		"bad currency":             `[{"id":"workbuddy_cny_v1","currency":"EUR","groups":["bflabs"]},{"id":"global_usd_v1","currency":"USD","groups":["global"]}]`,
		"not an array":             `{"id":"x"}`,
	}
	for name, raw := range cases {
		if _, err := ParsePricebookBindings(raw); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
	if err := UpdatePricebookBindings(`[{"id":"workbuddy_cny_v1","currency":"CNY","groups":["shared"]},{"id":"global_usd_v1","currency":"USD","groups":["shared"]}]`); err == nil {
		t.Fatalf("invalid config must not be applied")
	}
	if !IsCNYPricebookGroup("workbuddy") {
		t.Fatalf("a rejected update must leave the previous bindings in place")
	}
	if _, err := ParsePricebookBindings(""); err != nil {
		t.Fatalf("empty option falls back to defaults: %v", err)
	}
}
