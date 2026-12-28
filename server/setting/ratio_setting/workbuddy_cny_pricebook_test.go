package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkBuddyCNYPricebookResolvesExactTokenPrices(t *testing.T) {
	previous := WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(previous)) })

	require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(
		`{"gpt-test":{"input_cny":6,"output_cny":40,"cache_read_cny":1.2,"cache_write_cny":8}}`,
	))
	resolved, ok := ResolveWorkBuddyCNYModelPrice("gpt-test")
	require.True(t, ok)
	require.InDelta(t, 3, resolved.ModelRatio, 0.000001)
	require.InDelta(t, 40.0/6.0, resolved.CompletionRatio, 0.000001)
	require.InDelta(t, 0.2, resolved.CacheRatio, 0.000001)
	require.InDelta(t, 8.0/6.0, resolved.CacheCreationRatio, 0.000001)
	require.InDelta(t, 1, resolved.ImageRatio, 0.000001)
	require.InDelta(t, 1, resolved.AudioRatio, 0.000001)

	require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(
		`{"coze-2-2-turbo-261215":{"input_cny":3,"output_cny":15,"audio_input_cny":45,"cache_read_cny":0.15,"cache_write_cny":0}}`,
	))
	cozeResolved, ok := ResolveWorkBuddyCNYModelPrice("coze-2-2-turbo-261215")
	require.True(t, ok)
	require.InDelta(t, 1.5, cozeResolved.ModelRatio, 0.000001)
	require.InDelta(t, 5.0, cozeResolved.CompletionRatio, 0.000001)
	require.InDelta(t, 0.05, cozeResolved.CacheRatio, 0.000001)
	require.InDelta(t, 15.0, cozeResolved.AudioRatio, 0.000001)
	require.True(t, WorkBuddyCNYPricebookEnabled())
	require.NotEmpty(t, WorkBuddyCNYPricebookVersion())
}

func TestWorkBuddyCNYPricebookResolvesExactFixedPrice(t *testing.T) {
	previous := WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(previous)) })

	require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(
		`{"gpt-image-2":{"input_cny":0,"output_cny":0,"fixed_cny":0.36}}`,
	))
	resolved, ok := ResolveWorkBuddyCNYModelPrice("gpt-image-2")
	require.True(t, ok)
	require.True(t, resolved.UsePrice)
	require.InDelta(t, 0.36, resolved.ModelPrice, 0.000001)
}

func TestWorkBuddyCNYPricebookRejectsInvalidPricesWithoutMutation(t *testing.T) {
	previous := WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	require.NoError(t, UpdateWorkBuddyCNYPricebookByJSONString(`{"kept":{"input_cny":2,"output_cny":8,"cache_read_cny":0,"cache_write_cny":0}}`))

	for _, invalid := range []string{
		`null`,
		`{"bad":{"input_cny":0,"output_cny":1,"cache_read_cny":0,"cache_write_cny":0}}`,
		`{"bad":{"input_cny":1,"output_cny":-1,"cache_read_cny":0,"cache_write_cny":0}}`,
		`{"bad":{"input_cny":1,"output_cny":1,"cache_read_cny":-1}}`,
		`{"bad":{"input_cny":1,"output_cny":1,"audio_input_cny":0,"cache_read_cny":0,"cache_write_cny":0}}`,
		`{"bad":{"input_cny":1,"output_cny":1,"audio_input_cny":-5,"cache_read_cny":0,"cache_write_cny":0}}`,
		`{"bad":{"input_cny":1,"output_cny":1}}`,
		`{"bad":{"input_cny":1,"output_cny":0,"fixed_cny":0.36}}`,
		`{"bad":{"input_cny":0,"output_cny":0,"fixed_cny":0}}`,
	} {
		require.Error(t, UpdateWorkBuddyCNYPricebookByJSONString(invalid))
		_, ok := GetWorkBuddyCNYPricebookCopy()["kept"]
		require.True(t, ok, "invalid update must not erase the active pricebook")
	}
}

func TestWorkBuddyRoutesOnlyRequireTheWorkBuddyGroup(t *testing.T) {
	require.Equal(t, map[string]string{
		"midjourney-v8.2":                WorkBuddyCNYPricebookGroup,
		Wan3VideoModel:                   "wan",
		Wan3VideoPrimeModel:              "wan",
		HappyWanVideoModel:               "wan",
		HappyWanVideoPrimeModel:          "wan",
		"tencent-og-image2":              WorkBuddyCNYPricebookGroup,
		"tencent-og-image2.5-flare":      WorkBuddyCNYPricebookGroup,
		"tencent-og-image2.5-sunburst":   WorkBuddyCNYPricebookGroup,
		"tencent-og-image2.6-flare":      WorkBuddyCNYPricebookGroup,
		"tencent-og-image2.6-sunburst":   WorkBuddyCNYPricebookGroup,
		"claude-sonnet-5":                WorkBuddyCNYPricebookGroup,
		"claude-opus-5":                  WorkBuddyCNYPricebookGroup,
		"claude-fable-5":                 WorkBuddyCNYPricebookGroup,
		"gpt-5.6-terra":                  WorkBuddyCNYPricebookGroup,
		"gpt-5.6-sol":                    WorkBuddyCNYPricebookGroup,
		"gpt-image-2":                    WorkBuddyCNYPricebookGroup,
		"gpt-image-2.5-sunburst":         WorkBuddyCNYPricebookGroup,
		"gpt-image-2.5-flare":            WorkBuddyCNYPricebookGroup,
		"gpt-image-2.6-sunburst":         WorkBuddyCNYPricebookGroup,
		"gpt-image-2.6-flare":            WorkBuddyCNYPricebookGroup,
		"gpt-image-2-firefly":            WorkBuddyCNYPricebookGroup,
		"nano-banana-2":                  WorkBuddyCNYPricebookGroup,
		"nano-banana-3":                  WorkBuddyCNYPricebookGroup,
		"nano-banana-pro":                WorkBuddyCNYPricebookGroup,
		"remove-bg":                      WorkBuddyCNYPricebookGroup,
		"aurora-upscaler-creative":       WorkBuddyCNYPricebookGroup,
		"aurora-upscaler-precise":        WorkBuddyCNYPricebookGroup,
		"grok-4.6":                       WorkBuddyCNYPricebookGroup,
		"grok-4.7":                       WorkBuddyCNYPricebookGroup,
		"grok-4.7-build-fast":            WorkBuddyCNYPricebookGroup,
		"grok-imagine-video":             WorkBuddyCNYPricebookGroup,
		"grok-imagine-video-1.5":         WorkBuddyCNYPricebookGroup,
		TokenBoxVideoModel:               TokenBoxVideoGroup,
		WhatsTokenSeedanceMiniModel:      "seedance",
		"dola-seedream-5-5-261028":       WorkBuddyCNYPricebookGroup,
		"dola-seedream-5-0-pro-260628":   WorkBuddyCNYPricebookGroup,
		"dola-seedream-5-0-flash-260915": WorkBuddyCNYPricebookGroup,
		"seedream-5-0-260128":            WorkBuddyCNYPricebookGroup,
		"seedream-5-0-lite-260128":       WorkBuddyCNYPricebookGroup,
		"seedream-4-5-251128":            WorkBuddyCNYPricebookGroup,
		"seedream-4-0-250828":            WorkBuddyCNYPricebookGroup,
	}, GetWorkBuddyCurrentRouteGroups())
	require.True(t, WorkBuddyRouteAllowsChannel("default", "anything", nil))
	require.True(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, "claude-opus-5", []string{"workbuddy"}))
	require.True(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, "claude-opus-5", []string{"claude max", "workbuddy"}))
	require.False(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, "claude-opus-5", []string{"claude-vip"}))
	require.True(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, "gpt-5.5", []string{"workbuddy"}), "legacy models stay routable during rollout")
	require.False(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, "unknown", []string{"workbuddy"}))
	// Seedance must come from the TokenBox channel; a channel that only joined
	// the workbuddy group (for example the TokenSpace one) is not eligible.
	require.True(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, TokenBoxVideoModel, []string{"workbuddy", "seedance"}))
	require.False(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, TokenBoxVideoModel, []string{"workbuddy"}))
	require.False(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, TokenBoxVideoModel, []string{"seedance"}))
	require.False(t, WorkBuddyRouteAllowsChannel(WorkBuddyCNYPricebookGroup, TokenBoxVideoModel, []string{"workbuddy", "seedance-tokenspace"}))
	for modelName, sourceGroup := range map[string]string{
		"gpt-5.5": WorkBuddyCNYPricebookGroup, "grok-4.5": WorkBuddyCNYPricebookGroup,
	} {
		required, ok := WorkBuddyRequiredSourceGroup(modelName)
		require.True(t, ok)
		require.Equal(t, sourceGroup, required)
	}
}

func TestLeonardoNanoModelsHaveDefaultPerRequestPrices(t *testing.T) {
	prices := GetDefaultModelPriceMap()
	require.InDelta(t, 0.03, prices["nano-banana-2"], 0.000001)
	require.InDelta(t, 0.06, prices["nano-banana-pro"], 0.000001)
	require.InDelta(t, 0.02, prices["remove-bg"], 0.000001)
	require.InDelta(t, 0.03, prices["aurora-upscaler-creative"], 0.000001)
	require.InDelta(t, 0.02, prices["aurora-upscaler-precise"], 0.000001)
}
