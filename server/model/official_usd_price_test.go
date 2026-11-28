package model

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestOfficialUSDReferencesHaveIndependentFullCacheFacts(t *testing.T) {
	p := OfficialUSDPriceReferences()
	require.Equal(t, 2.5, p["gpt-5.4"].Input)
	require.Equal(t, .25, *p["gpt-5.4"].CacheRead)
	require.Zero(t, *p["gpt-5.4"].CacheWrite)
	require.Equal(t, .25, *p["claude-fable-5-1"].CacheRead)
	require.Equal(t, p["claude-opus-4-6"], p["claude-opus-4.6"])
	require.NotContains(t, p, "auto")
	require.Equal(t, .44, p["deepseek-v4-flash"].Input)
	require.Equal(t, 1.32, p["deepseek-v4-pro"].Input)
	require.Contains(t, p["deepseek-v4-pro"].Source, "docs.byteplus.com")
	require.NotContains(t, p, "deepseek-v4-pro:peak")
	require.Nil(t, p["gpt-image-2.5-sunburst"].PerRequest)
	require.Nil(t, p["gpt-image-2.5-flare"].PerRequest)
	require.Equal(t, 0.211, *p["gpt-image-2"].PerRequest)
	require.Equal(t, 2.0, p["gemini-3.1-pro"].Input)
	require.Equal(t, 12.0, p["gemini-3.1-pro"].Output)
	require.Equal(t, 0.2, *p["gemini-3.1-pro"].CacheRead)
	require.Zero(t, *p["gemini-3.1-pro"].CacheWrite)
	require.Contains(t, p["gemini-3.1-pro"].Source, "ai.google.dev/gemini-api/docs/pricing")
}
