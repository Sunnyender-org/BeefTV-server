package model

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestUpdateOptionMapEnterprisePricebookResilientLoadPath(t *testing.T) {
	previous := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, updateOptionMap(ratio_setting.EnterpriseCNYPricebookOptionKey, previous))
	})

	mixed := `{
		"good-model":{"input_cny":1,"output_cny":2,"cache_read_cny":0,"cache_write_cny":0},
		"bad-audio":{"input_cny":20,"output_cny":0},
		"bad-type":"oops"
	}`
	require.NoError(t, updateOptionMap(ratio_setting.EnterpriseCNYPricebookOptionKey, mixed))

	loaded := ratio_setting.EnterpriseCNYPricebookCopy()
	require.Contains(t, loaded, "good-model")
	require.NotContains(t, loaded, "bad-audio")
	require.NotContains(t, loaded, "bad-type")

	// Corrupt outer JSON must return an error and leave the previous valid in-memory pricebook intact.
	require.Error(t, updateOptionMap(ratio_setting.EnterpriseCNYPricebookOptionKey, `null`))
	require.Contains(t, ratio_setting.EnterpriseCNYPricebookCopy(), "good-model")
}
