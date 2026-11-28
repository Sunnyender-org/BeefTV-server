package ratio_setting

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSeedancePriceTableIsSharedButNotMutable(t *testing.T) {
	tiers := SeedancePriceTiers("doubao-seedance-2-0-260128")
	require.Len(t, tiers, 4)
	tiers[0].TextRatio = 999
	ratio, err := SeedanceTokenPriceRatio("doubao-seedance-2-0-260128", "", false)
	require.NoError(t, err)
	require.Equal(t, 1.0, ratio)
	ratio, err = SeedanceTokenPriceRatio("doubao-seedance-2-0-260128", "4K", true)
	require.NoError(t, err)
	require.InDelta(t, 16.0/46, ratio, 1e-9)
	_, err = SeedanceTokenPriceRatio("doubao-seedance-2-0-mini-260615", "1080p", false)
	require.Error(t, err)
	require.Empty(t, SeedancePriceTiers("unrelated-model"))
	require.Empty(t, SeedancePriceTiers("seedance-2.0"))
	require.Len(t, SeedancePriceTiersForDisplay("seedance-2.0"), 4)
	require.Equal(t, "720p", SeedancePriceTiersForDisplay("seedance-2.0")[1].Resolution)
	ratio, err = SeedanceTokenPriceRatio("seedance-2.0", "1080p", false)
	require.NoError(t, err)
	require.Equal(t, 1.0, ratio)
}
