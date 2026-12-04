package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGlobalUSDPricebookIsIndependentAndResolvesTokenPrice(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })

	raw := `{"gpt-test":{"mode":"token","input_usd":2.5,"output_usd":10,"cache_read_usd":0.25}}`
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(raw))

	resolved, ok := ResolveGlobalUSDModelPrice("gpt-test")
	require.True(t, ok)
	require.False(t, resolved.UsePrice)
	require.InDelta(t, 1.25, resolved.ModelRatio, 0.000001)
	require.InDelta(t, 4, resolved.CompletionRatio, 0.000001)
	require.InDelta(t, 0.1, resolved.CacheRatio, 0.000001)
	require.InDelta(t, 1.0, resolved.ImageRatio, 0.000001)
	require.NotEmpty(t, GlobalUSDPricebookVersion())
}

func TestGlobalUSDPricebookResolvesPerRequestPrice(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })

	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{"image-test":{"mode":"per_request","per_request_usd":0.08}}`))
	resolved, ok := ResolveGlobalUSDModelPrice("image-test")
	require.True(t, ok)
	require.True(t, resolved.UsePrice)
	require.InDelta(t, 0.08, resolved.ModelPrice, 0.000001)
}

func TestGlobalUSDPricebookRejectsAmbiguousOrInvalidPricesWithoutMutation(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{"kept":{"mode":"token","input_usd":1,"output_usd":2}}`))

	for _, invalid := range []string{
		`{"bad":{"mode":"token","input_usd":0,"output_usd":2}}`,
		`{"bad":{"mode":"per_request","per_request_usd":1,"input_usd":1}}`,
		`{"bad":{"mode":"per_request","per_request_usd":1,"cache_read_usd":0.1}}`,
		`{"bad":{"mode":"token","input_usd":1,"output_usd":2,"audio_output_usd":3}}`,
		`{"bad":{"mode":"unknown","input_usd":1}}`,
	} {
		require.Error(t, UpdateGlobalUSDPricebookByJSONString(invalid))
		_, ok := GetGlobalUSDModelPrice("kept")
		require.True(t, ok, "invalid update must not erase the active pricebook")
	}
}

func TestGlobalUSDCachePricesPreserveExplicitZeroAndIndependentRatios(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{"cached":{"mode":"token","input_usd":1,"output_usd":1,"cache_read_usd":0.133333,"cache_write_usd":1.5},"free":{"mode":"token","input_usd":2,"output_usd":3,"cache_read_usd":0,"cache_write_usd":0}}`))
	cached, ok := ResolveGlobalUSDModelPrice("cached")
	require.True(t, ok)
	require.InDelta(t, 0.133333, cached.CacheRatio, 0.000001)
	require.Equal(t, 1.5, cached.CacheCreationRatio)
	free, ok := GetGlobalUSDModelPrice("free")
	require.True(t, ok)
	require.NotNil(t, free.CacheReadUSD)
	require.NotNil(t, free.CacheWriteUSD)
	require.Zero(t, *free.CacheReadUSD)
	require.Zero(t, *free.CacheWriteUSD)
	require.Contains(t, GlobalUSDPricebook2JSONString(), `"cache_write_usd":0`)
}

func TestGlobalUSDMultiplierMetadataRoundTrip(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(`{"m":{"mode":"token","input_usd":0.75,"output_usd":4.5,"cache_read_usd":0.075,"cache_write_usd":0,"pricing_multiplier":0.3,"reference_version":"2026-09-05","reference_key":"m"}}`))
	p, ok := GetGlobalUSDModelPrice("m")
	require.True(t, ok)
	require.Equal(t, .3, *p.PricingMultiplier)
	require.Equal(t, "m", p.ReferenceKey)
	require.Error(t, UpdateGlobalUSDPricebookByJSONString(`{"m":{"mode":"token","input_usd":1,"output_usd":1,"pricing_multiplier":0}}`))
}
