package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setOfficialUSDReferenceOption writes the option the way the dashboard does and
// restores the previous value afterwards.
func setOfficialUSDReferenceOption(t *testing.T, raw string) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	previous, had := common.OptionMap[OfficialUSDPriceReferencesOptionKey]
	if raw == "" {
		delete(common.OptionMap, OfficialUSDPriceReferencesOptionKey)
	} else {
		common.OptionMap[OfficialUSDPriceReferencesOptionKey] = raw
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if had {
			common.OptionMap[OfficialUSDPriceReferencesOptionKey] = previous
		} else {
			delete(common.OptionMap, OfficialUSDPriceReferencesOptionKey)
		}
	})
}

func TestOfficialUSDPriceReferencesFallBackToBuiltinTable(t *testing.T) {
	setOfficialUSDReferenceOption(t, "")

	prices := OfficialUSDPriceReferences()
	require.Equal(t, 2.0, prices["gemini-3.1-pro"].Input)
	require.Empty(t, OfficialUSDReferenceOverrideNames())
}

func TestOfficialUSDPriceReferencesAcceptAdministratorEntries(t *testing.T) {
	setOfficialUSDReferenceOption(t, `{
		"gemini-3.7-flash": {"input_usd": 0.75, "output_usd": 3.75, "cache_read_usd": 0.075, "source": "https://ai.google.dev/gemini-api/docs/pricing"},
		"MiniMax-M3": {"input_usd": 0.3, "output_usd": 1.2, "source": "https://platform.minimax.io/docs/guides/pricing-paygo"},
		"gpt-image-2": {"input_usd": 8, "output_usd": 30, "per_request_usd": 0.25, "unit": "image", "source": "https://developers.openai.com/api/docs/pricing"},
		"kimi-k2.7-code": {"per_request_usd": 0.1, "unit": "second", "source": "https://example.com/kimi"}
	}`)

	prices := OfficialUSDPriceReferences()
	// New models are reachable without shipping code.
	require.Equal(t, 0.75, prices["gemini-3.7-flash"].Input)
	require.Equal(t, 0.075, *prices["gemini-3.7-flash"].CacheRead)
	require.Equal(t, 0.3, prices["MiniMax-M3"].Input)
	// An entry with the same name overwrites the built-in reference.
	require.Equal(t, 0.25, *prices["gpt-image-2"].PerRequest)
	require.Equal(t, OfficialPriceUnitImage, prices["gpt-image-2"].Unit)
	require.Equal(t, 0.1, *prices["kimi-k2.7-code"].PerRequest)
	require.Equal(t, OfficialPriceUnitSecond, prices["kimi-k2.7-code"].Unit)
	// Untouched built-in entries survive.
	require.Equal(t, 5.0, prices["claude-opus-5"].Input)
	require.Equal(t, 1.32, prices["deepseek-v4-pro"].Input)

	assert.Equal(t,
		[]string{"MiniMax-M3", "gemini-3.7-flash", "gpt-image-2", "kimi-k2.7-code"},
		OfficialUSDReferenceOverrideNames(),
	)
}

func TestOfficialUSDPriceReferencesIgnoreBrokenOptionInsteadOfBlankingTable(t *testing.T) {
	setOfficialUSDReferenceOption(t, `{"gemini-3.1-pro": {"input_usd": -1}}`)

	prices := OfficialUSDPriceReferences()
	// A rejected option must not remove the reviewed built-in facts.
	require.Equal(t, 2.0, prices["gemini-3.1-pro"].Input)
	require.Empty(t, OfficialUSDReferenceOverrideNames())
}

func TestParseOfficialUSDPriceReferencesRejectsIncompleteEntries(t *testing.T) {
	cases := map[string]string{
		"missing source":    `{"a": {"input_usd": 1, "output_usd": 2}}`,
		"negative input":    `{"a": {"input_usd": -1, "source": "https://example.com"}}`,
		"no price at all":   `{"a": {"source": "https://example.com"}}`,
		"per request unit":  `{"a": {"per_request_usd": 1, "source": "https://example.com"}}`,
		"unknown unit":      `{"a": {"per_request_usd": 1, "unit": "token", "source": "https://example.com"}}`,
		"blank model name":  `{" ": {"input_usd": 1, "source": "https://example.com"}}`,
		"padded model":      `{" a ": {"input_usd": 1, "source": "https://example.com"}}`,
		"not an object":     `[]`,
		"broken json":       `{"a":`,
		"zero per request":  `{"a": {"per_request_usd": 0, "unit": "image", "source": "https://example.com"}}`,
		"bad video shape":   `{"a": {"per_request_usd": 1, "unit": "second", "source": "https://example.com", "video_shape": {"resolution_multipliers": {"480p": 0}}}}`,
		"no video shape at": `{"a": {"per_request_usd": 1, "unit": "second", "source": "https://example.com", "video_shape": {}}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseOfficialUSDPriceReferences(raw)
			require.Error(t, err)
			require.Error(t, ValidateOfficialUSDPriceReferencesJSON(raw))
		})
	}
}

func TestParseOfficialUSDPriceReferencesAcceptsEmptyAndValidVideoShape(t *testing.T) {
	parsed, err := ParseOfficialUSDPriceReferences("")
	require.NoError(t, err)
	require.Empty(t, parsed)

	raw := `{"grok-imagine-video-2": {"per_request_usd": 0.06, "unit": "second", "source": "https://docs.x.ai/developers/pricing", "video_shape": {"resolution_multipliers": {"480p": 1, "720p": 1.4}, "input_image_ratio": 0.04, "input_video_second_ratio": 0.2}}}`
	parsed, err = ParseOfficialUSDPriceReferences(raw)
	require.NoError(t, err)
	require.Equal(t, 1.4, parsed["grok-imagine-video-2"].VideoShape.ResolutionMultipliers["720p"])
}

func TestDefaultOfficialUSDPriceReferencesJSONStringIsWritableBack(t *testing.T) {
	seed := DefaultOfficialUSDPriceReferencesJSONString()
	require.NotEqual(t, "{}", seed)
	parsed, err := ParseOfficialUSDPriceReferences(seed)
	require.NoError(t, err)
	require.Equal(t, 2.0, parsed["gemini-3.1-pro"].Input)
	require.Contains(t, parsed, "deepseek-v4-pro")
}
