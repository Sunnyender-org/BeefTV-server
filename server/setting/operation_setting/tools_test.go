package operation_setting

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEffectiveToolUSDToCNYRate(t *testing.T) {
	oldFX := USDExchangeRate
	t.Cleanup(func() { USDExchangeRate = oldFX })

	USDExchangeRate = 7.15
	require.InDelta(t, 7.15, EffectiveToolUSDToCNYRate(), 1e-9)

	for _, bad := range []float64{0, -1.5, math.NaN(), math.Inf(1), math.Inf(-1)} {
		USDExchangeRate = bad
		require.InDelta(t, defaultToolUSDToCNYRate, EffectiveToolUSDToCNYRate(), 1e-9)
	}
}

func TestBuiltInToolPricingForMarket(t *testing.T) {
	oldFX := USDExchangeRate
	t.Cleanup(func() { USDExchangeRate = oldFX })
	USDExchangeRate = 7.3

	// Enterprise CNY wallets bill web_search at $60/1000 * FX regardless of model/context size.
	require.InDelta(t, 438.0, GetWebSearchPricePerThousandForMarket("enterprise", "deepseek-v4.1-flash", "medium"), 1e-9)
	require.InDelta(t, 438.0, GetWebSearchPricePerThousandForMarket("enterprise", "gpt-5", "low"), 1e-9)
	require.InDelta(t, 438.0, GetWebSearchPricePerThousandForMarket(" ENTERPRISE ", "o3-mini", "high"), 1e-9)

	// Non-enterprise markets preserve legacy USD pricing.
	require.InDelta(t, WebSearchPrice, GetWebSearchPricePerThousandForMarket("", "gpt-5", "high"), 1e-9)
	require.InDelta(t, WebSearchPriceHigh, GetWebSearchPricePerThousandForMarket("domestic", "deepseek-v4.1-flash", "medium"), 1e-9)
	require.InDelta(t, WebSearchPrice, GetWebSearchPricePerThousandForMarket("global", "o4-mini", "low"), 1e-9)

	// Other USD-denominated built-in tools also convert to CNY on enterprise wallets.
	require.InDelta(t, ClaudeWebSearchPrice*7.3, GetClaudeWebSearchPricePerThousandForMarket("enterprise"), 1e-9)
	require.InDelta(t, ClaudeWebSearchPrice, GetClaudeWebSearchPricePerThousandForMarket("domestic"), 1e-9)

	require.InDelta(t, FileSearchPrice*7.3, GetFileSearchPricePerThousandForMarket("enterprise"), 1e-9)
	require.InDelta(t, FileSearchPrice, GetFileSearchPricePerThousandForMarket(""), 1e-9)

	require.InDelta(t, GPTImage1High1024x1024*7.3, GetGPTImage1PriceOnceCallForMarket("enterprise", "high", "1024x1024"), 1e-9)
	require.InDelta(t, GPTImage1Medium1024x1536*7.3, GetGPTImage1PriceOnceCallForMarket("enterprise", "medium", "1024x1536"), 1e-9)
	require.InDelta(t, GPTImage1Low1024x1024, GetGPTImage1PriceOnceCallForMarket("global", "low", "1024x1024"), 1e-9)

	require.InDelta(t, Gemini25FlashProductionInputAudioPrice*7.3, GetGeminiInputAudioPricePerMillionTokensForMarket("enterprise", "gemini-2.5-flash"), 1e-9)
	require.InDelta(t, Gemini25FlashNativeAudioInputAudioPrice*7.3, GetGeminiInputAudioPricePerMillionTokensForMarket("enterprise", "gemini-2.5-flash-preview-native-audio-dialog"), 1e-9)
	require.InDelta(t, Gemini25FlashProductionInputAudioPrice, GetGeminiInputAudioPricePerMillionTokensForMarket("global", "gemini-2.5-flash"), 1e-9)
	require.Zero(t, GetGeminiInputAudioPricePerMillionTokensForMarket("enterprise", "deepseek-v4.1-flash"))

	// Changing FX updates enterprise CNY prices dynamically.
	USDExchangeRate = 7.5
	require.InDelta(t, 450.0, GetWebSearchPricePerThousandForMarket("enterprise", "deepseek-v4.1-flash", "medium"), 1e-9)
	require.InDelta(t, 75.0, GetClaudeWebSearchPricePerThousandForMarket("enterprise"), 1e-9)
	require.InDelta(t, 18.75, GetFileSearchPricePerThousandForMarket("enterprise"), 1e-9)
	require.InDelta(t, GPTImage1High1024x1024*7.5, GetGPTImage1PriceOnceCallForMarket("enterprise", "high", "1024x1024"), 1e-9)
	require.InDelta(t, Gemini25FlashProductionInputAudioPrice*7.5, GetGeminiInputAudioPricePerMillionTokensForMarket("enterprise", "gemini-2.5-flash"), 1e-9)
}
