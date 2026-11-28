package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func restoreLongContextPriceTier(t *testing.T) {
	t.Helper()
	previous := LongContextPriceTier2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateLongContextPriceTierByJSONString(previous))
	})
}

func TestLongContextPriceTierDefaultsFollowOpenAIStandardRule(t *testing.T) {
	for _, model := range []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-6-astra"} {
		tier, ok := ResolveLongContextPriceTier(model)
		require.True(t, ok, model)
		require.Equal(t, LongContextPriceTier{ThresholdTokens: 272000, InputRatio: 2, OutputRatio: 1.5, CacheRatio: 2}, tier)
		require.False(t, tier.Applies(272000), "threshold itself stays on the base tier")
		require.True(t, tier.Applies(272001))
	}
	for _, model := range []string{"gpt-4o", "gpt-5.5", "gpt-5.4-mini"} {
		_, ok := ResolveLongContextPriceTier(model)
		require.False(t, ok, model)
	}
}

func TestLongContextPriceTierResolvesCompactAlias(t *testing.T) {
	tier, ok := ResolveLongContextPriceTier(WithCompactModelSuffix("gpt-6-astra"))
	require.True(t, ok)
	require.Equal(t, 272000, tier.ThresholdTokens)
}

func TestUpdateLongContextPriceTierRejectsInvalidRules(t *testing.T) {
	restoreLongContextPriceTier(t)
	for name, raw := range map[string]string{
		"not an object":       `[]`,
		"zero threshold":      `{"m":{"threshold_tokens":0,"input_ratio":2,"output_ratio":1.5,"cache_ratio":2}}`,
		"zero ratio":          `{"m":{"threshold_tokens":1,"input_ratio":0,"output_ratio":1.5,"cache_ratio":2}}`,
		"whitespace model":    `{" m":{"threshold_tokens":1,"input_ratio":2,"output_ratio":1.5,"cache_ratio":2}}`,
		"absurd multiplier":   `{"m":{"threshold_tokens":1,"input_ratio":101,"output_ratio":1.5,"cache_ratio":2}}`,
		"missing cache_ratio": `{"m":{"threshold_tokens":1,"input_ratio":2,"output_ratio":1.5}}`,
	} {
		require.Error(t, UpdateLongContextPriceTierByJSONString(raw), name)
	}
	tier, ok := ResolveLongContextPriceTier("gpt-6-astra")
	require.True(t, ok, "a rejected update must not clear the existing rules")
	require.Equal(t, 272000, tier.ThresholdTokens)
}

func TestUpdateLongContextPriceTierReplacesRules(t *testing.T) {
	restoreLongContextPriceTier(t)
	require.NoError(t, UpdateLongContextPriceTierByJSONString(
		`{"claude-opus-4-6":{"threshold_tokens":200000,"input_ratio":2,"output_ratio":1.5,"cache_ratio":2}}`,
	))
	_, ok := ResolveLongContextPriceTier("gpt-6-astra")
	require.False(t, ok)
	tier, ok := ResolveLongContextPriceTier("claude-opus-4-6")
	require.True(t, ok)
	require.Equal(t, 200000, tier.ThresholdTokens)

	require.NoError(t, UpdateLongContextPriceTierByJSONString(""), "a blank option row is ignored")
	_, ok = ResolveLongContextPriceTier("claude-opus-4-6")
	require.True(t, ok)

	require.NoError(t, UpdateLongContextPriceTierByJSONString("{}"), "an empty table means no rules")
	require.Empty(t, GetLongContextPriceTierCopy())
}

func TestLongContextCacheCreationRatioValidation(t *testing.T) {
	for _, value := range []float64{0, -1, 101} {
		tier := LongContextPriceTier{ThresholdTokens: 272000, InputRatio: 2, OutputRatio: 2, CacheRatio: 3, CacheCreationRatio: &value}
		require.Error(t, validateLongContextPriceTier("gpt-6.1-sol", tier))
	}
	parsed, err := ParseLongContextPriceTier(`{"gpt-6.1-sol":{"threshold_tokens":272000,"input_ratio":2,"output_ratio":2,"cache_ratio":3,"cache_creation_ratio":2}}`)
	require.NoError(t, err)
	require.Equal(t, 2.0, parsed["gpt-6.1-sol"].EffectiveCacheCreationRatio())
}
