package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

// The overseas "Vs official" column is driven by the USD reference table. It used
// to be code-only, so a newly priced model showed no discount until a deploy.
func TestBuildGlobalUSDPublicPriceRowUsesConfiguredReference(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	previous, had := common.OptionMap[model.OfficialUSDPriceReferencesOptionKey]
	common.OptionMap[model.OfficialUSDPriceReferencesOptionKey] = `{
		"gemini-3.7-flash": {"input_usd": 0.75, "output_usd": 3.75, "cache_read_usd": 0.075, "source": "https://ai.google.dev/gemini-api/docs/pricing"},
		"MiniMax-M3": {"input_usd": 0.3, "output_usd": 1.2, "source": "https://platform.minimax.io/docs/guides/pricing-paygo"}
	}`
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if had {
			common.OptionMap[model.OfficialUSDPriceReferencesOptionKey] = previous
		} else {
			delete(common.OptionMap, model.OfficialUSDPriceReferencesOptionKey)
		}
	})

	row := buildGlobalUSDPublicPriceRow("gemini-3.7-flash", ratio_setting.GlobalUSDModelPrice{
		Mode:      ratio_setting.GlobalUSDPriceModeToken,
		InputUSD:  0.375,
		OutputUSD: 1.87,
	})
	require.Equal(t, "https://ai.google.dev/gemini-api/docs/pricing", row.OfficialSource)
	require.Equal(t, 0.5, row.OfficialPriceRatios["Input"])
	// 1.87 / 3.75: the English page rounds this up to "0.5×" for display.
	require.InDelta(t, 0.5, row.OfficialPriceRatios["Output"], 0.002)

	// A configured model with no built-in entry shows the discount too.
	minimax := buildGlobalUSDPublicPriceRow("MiniMax-M3", ratio_setting.GlobalUSDModelPrice{
		Mode:      ratio_setting.GlobalUSDPriceModeToken,
		InputUSD:  0.2,
		OutputUSD: 0.8,
	})
	require.InDelta(t, 0.2/0.3, minimax.OfficialPriceRatios["Input"], 1e-9)

	// Built-in references keep working while the option is present.
	claude := buildGlobalUSDPublicPriceRow("claude-opus-5", ratio_setting.GlobalUSDModelPrice{
		Mode:      ratio_setting.GlobalUSDPriceModeToken,
		InputUSD:  2,
		OutputUSD: 10,
	})
	require.Equal(t, 0.4, claude.OfficialPriceRatios["Input"])
}

func TestBuildGlobalUSDPublicPriceRowWithoutReferenceKeepsColumnEmpty(t *testing.T) {
	row := buildGlobalUSDPublicPriceRow("some-unreferenced-model", ratio_setting.GlobalUSDModelPrice{
		Mode:     ratio_setting.GlobalUSDPriceModeToken,
		InputUSD: 1,
	})
	require.Empty(t, row.OfficialPriceRatios)
	require.Empty(t, row.OfficialSource)
}
