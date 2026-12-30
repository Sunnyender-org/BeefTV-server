package ratio_setting

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEnterprisePricebookInvoiceReferenceBounds(t *testing.T) {
	for _, tc := range []struct {
		usdCNY, reserveUSD float64
		valid              bool
	}{
		{7.2, 2, true}, {5, 100, true}, {10, 0.01, true},
		{4, 2, false}, {11, 2, false}, {7.2, 0, false}, {7.2, 101, false},
	} {
		raw := fmt.Sprintf(`{"h3":{"video_pricing":{"mode":"seconds","rates":{"480p":{"output":1,"reference_video":0}},"fal_reference":{"usd_cny":%g,"reserve_usd":%g}}}}`, tc.usdCNY, tc.reserveUSD)
		_, err := ParseEnterpriseCNYPricebook(raw)
		if tc.valid {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
}

func TestUpdateEnterpriseCNYPricebookResilientKeepsValidEntries(t *testing.T) {
	previous := EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, UpdateEnterpriseCNYPricebook(previous)) })

	// Valid entry + malformed entry (missing cache_read_cny / cache_write_cny, matching the 2026-12-29 outage).
	mixed := `{
		"good-model":{"input_cny":1,"output_cny":2,"cache_read_cny":0,"cache_write_cny":0},
		"bad-audio":{"input_cny":20,"output_cny":0},
		"bad-json":"not-an-object"
	}`

	// Strict write validation must still reject the entire payload.
	_, strictErr := ParseEnterpriseCNYPricebook(mixed)
	require.Error(t, strictErr)

	// Resilient startup load must keep valid entries and report skipped ones.
	skipped, err := UpdateEnterpriseCNYPricebookResilient(mixed)
	require.NoError(t, err)
	require.Contains(t, skipped, "bad-audio")
	require.Contains(t, skipped, "bad-json")
	require.NotContains(t, skipped, "good-model")
	loaded := EnterpriseCNYPricebookCopy()
	require.Contains(t, loaded, "good-model")
	require.NotContains(t, loaded, "bad-audio")
	require.NotContains(t, loaded, "bad-json")

	// When zero valid entries exist (all invalid), the previous valid map is preserved.
	skippedAllInvalid, err := UpdateEnterpriseCNYPricebookResilient(`{"only-bad":{"input_cny":20,"output_cny":0}}`)
	require.Error(t, err)
	require.Contains(t, skippedAllInvalid, "only-bad")
	require.Contains(t, EnterpriseCNYPricebookCopy(), "good-model")

	// Corrupt outer JSON must also preserve the previous valid map.
	_, err = UpdateEnterpriseCNYPricebookResilient(`null`)
	require.Error(t, err)
	require.Contains(t, EnterpriseCNYPricebookCopy(), "good-model")
}

func TestTieredStandardImagePricebookLookupFallback(t *testing.T) {
	prevCNY := EnterpriseCNYPricebookJSON()
	prevUSD := GlobalUSDPricebook2JSONString()
	prevGroups := GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateEnterpriseCNYPricebook(prevCNY))
		require.NoError(t, UpdateGlobalUSDPricebookByJSONString(prevUSD))
		require.NoError(t, UpdateGroupRatioByJSONString(prevGroups))
	})

	require.NoError(t, UpdateGroupRatioByJSONString(`{"企业":1,"global":1}`))
	require.NoError(t, UpdateEnterpriseCNYPricebook(`{
		"qwen-image-3.5/standard/1K":{"fixed_cny":0.08},
		"qwen-image-3.5/standard/2K":{"fixed_cny":0.16},
		"qwen-image-3.5/reference":{"fixed_cny":0.05}
	}`))
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{
		"qwen-image-3.5/standard/1K":{"mode":"per_request","per_request_usd":0.012,"pricing_mode":"manual"},
		"qwen-image-3.5/standard/2K":{"mode":"per_request","per_request_usd":0.024,"pricing_mode":"manual"},
		"qwen-image-3.5/reference":{"mode":"per_request","per_request_usd":0.008,"pricing_mode":"manual"}
	}`))

	p, ok := EnterpriseCNYModelPriceFor("qwen-image-3.5")
	require.True(t, ok)
	require.NotNil(t, p.FixedCNY)
	require.InDelta(t, 0.08, *p.FixedCNY, 1e-9)

	resolved, ok, _, _ := ResolveEnterpriseCNYPriceSnapshot("qwen-image-3.5")
	require.True(t, ok)
	require.True(t, resolved.UsePrice)
	require.InDelta(t, 0.08, resolved.ModelPrice, 1e-9)

	group, eligible := EnterprisePricedModelSourceGroup("qwen-image-3.5")
	require.True(t, eligible)
	require.Equal(t, EnterpriseBillingGroup, group)

	usd, ok := GetGlobalUSDModelPrice("qwen-image-3.5")
	require.True(t, ok)
	require.Equal(t, GlobalUSDPriceModeRequest, usd.Mode)
	require.InDelta(t, 0.012, usd.PerRequestUSD, 1e-9)

	// ImagePrices exposes both 1K and 2K output tiers + reference fee for billing & UI.
	cnyTable := ImagePrices("qwen-image-3.5", EnterpriseCNYPricebookID)
	require.NotNil(t, cnyTable)
	require.Equal(t, "area_1k_2k", cnyTable.TierMode)
	require.InDelta(t, 0.08, cnyTable.Output["standard"]["1K"], 1e-9)
	require.InDelta(t, 0.16, cnyTable.Output["standard"]["2K"], 1e-9)
	require.NotNil(t, cnyTable.Reference)
	require.InDelta(t, 0.05, *cnyTable.Reference, 1e-9)

	// Guard: incomplete 2K-only config (missing canonical 1K tier) fails closed.
	require.NoError(t, UpdateEnterpriseCNYPricebook(`{"qwen-image-3.5/standard/2K":{"fixed_cny":0.16}}`))
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{"qwen-image-3.5/standard/2K":{"mode":"per_request","per_request_usd":0.024,"pricing_mode":"manual"}}`))
	_, ok = EnterpriseCNYModelPriceFor("qwen-image-3.5")
	require.False(t, ok)
	_, ok = GetGlobalUSDModelPrice("qwen-image-3.5")
	require.False(t, ok)

	// Guard: qualified sub-keys must not falsely match nested sub-keys.
	_, ok = EnterpriseCNYModelPriceFor("qwen-image-3.5/nonexistent")
	require.False(t, ok)
	_, ok = GetGlobalUSDModelPrice("qwen-image-3.5/nonexistent")
	require.False(t, ok)

	// Guard: dedicated image families with explicit ImageDefaultPriceKey must NOT
	// fall back to another tier when their canonical default key is absent.
	require.NoError(t, UpdateEnterpriseCNYPricebook(`{
		"dola-seedream-5-5-261028/standard/1K":{"fixed_cny":0.0135628},
		"nano-banana-3/standard/2K":{"fixed_cny":0.70}
	}`))
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{
		"dola-seedream-5-5-261028/standard/1K":{"mode":"per_request","per_request_usd":0.03,"pricing_mode":"manual"},
		"nano-banana-3/standard/2K":{"mode":"per_request","per_request_usd":0.10,"pricing_mode":"manual"}
	}`))
	_, ok = EnterpriseCNYModelPriceFor("dola-seedream-5-5-261028")
	require.False(t, ok)
	_, ok, _, _ = ResolveEnterpriseCNYPriceSnapshot("dola-seedream-5-5-261028")
	require.False(t, ok)
	_, ok = GetGlobalUSDModelPrice("dola-seedream-5-5-261028")
	require.False(t, ok)
	_, ok = EnterpriseCNYModelPriceFor("nano-banana-3")
	require.False(t, ok)
	_, ok = GetGlobalUSDModelPrice("nano-banana-3")
	require.False(t, ok)
}
