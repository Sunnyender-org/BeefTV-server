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
