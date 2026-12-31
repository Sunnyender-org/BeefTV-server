package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestModelPriceAvailabilityUsesGlobalPricebookForGlobalGroup(t *testing.T) {
	previous := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"global-only":{"mode":"token","input_usd":2,"output_usd":8}}`))

	require.True(t, modelHasConfiguredPriceForGroup("global-only", ratio_setting.GlobalUSDPricebookGroup, false))
	require.False(t, modelHasConfiguredPriceForGroup("missing", ratio_setting.GlobalUSDPricebookGroup, false))
	require.True(t, modelHasConfiguredPriceForGroup("missing", ratio_setting.GlobalUSDPricebookGroup, true))
}

func TestGlobalUSDPricebookPricingExcludesMissingAndNonGlobalModels(t *testing.T) {
	previous := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"priced":{"mode":"token","input_usd":3,"output_usd":9},
		"no-global-channel":{"mode":"per_request","per_request_usd":0.1}
	}`))

	got := globalUSDPricebookPricing([]model.Pricing{
		{ModelName: "priced", EnableGroup: []string{"global"}},
		{ModelName: "missing", EnableGroup: []string{"global"}},
		{ModelName: "no-global-channel", EnableGroup: []string{"domestic"}},
	})
	require.Len(t, got, 1)
	require.Equal(t, "priced", got[0].ModelName)
	require.InDelta(t, 1.5, got[0].ModelRatio, 0.000001)
	require.InDelta(t, 3, got[0].CompletionRatio, 0.000001)
	require.Equal(t, []string{"global"}, got[0].EnableGroup)
	require.NotEmpty(t, got[0].PricingVersion)
}

func TestGlobalAdminPricingUsesLiveMembershipIncludingUnpricedModels(t *testing.T) {
	cached := []model.Pricing{
		{ModelName: "removed", EnableGroup: []string{"global"}},
		{ModelName: "moved", EnableGroup: []string{"domestic"}},
	}
	got := globalAdminPricingInventory(cached, []string{"moved", "new-unpriced"})
	require.Len(t, got, 2)
	require.Equal(t, "moved", got[0].ModelName)
	require.Equal(t, "new-unpriced", got[1].ModelName)
	require.Equal(t, []string{"global"}, got[0].EnableGroup)
	require.Equal(t, []string{"domestic"}, cached[1].EnableGroup)
	require.Empty(t, globalAdminPricingInventory(cached, nil))
}

func TestGemini31ProPublicRowUsesGoogleOfficialReference(t *testing.T) {
	cache := 0.1
	row := buildGlobalUSDPublicPriceRow("gemini-3.1-pro", ratio_setting.GlobalUSDModelPrice{Mode: "token", InputUSD: 1, OutputUSD: 6, CacheReadUSD: &cache})
	require.InDelta(t, 0.5, row.OfficialPriceRatios["Input"], 1e-9)
	require.InDelta(t, 0.5, row.OfficialPriceRatios["Output"], 1e-9)
	require.InDelta(t, 0.5, row.OfficialPriceRatios["Cache read"], 1e-9)
	require.Contains(t, row.OfficialSource, "ai.google.dev/gemini-api/docs/pricing")
}

func TestPublicOfficialComparisonUsesChargedPricesNotSavedMultiplier(t *testing.T) {
	cache := 0.666667
	write := 0.5
	misleading := .5
	row := buildGlobalUSDPublicPriceRow("gpt-5.4", ratio_setting.GlobalUSDModelPrice{Mode: "token", InputUSD: 1.25, OutputUSD: 7.5, CacheReadUSD: &cache, CacheWriteUSD: &write, PricingMultiplier: &misleading})
	require.Equal(t, .5, row.OfficialPriceRatios["Input"])
	require.InDelta(t, 2.666668, row.OfficialPriceRatios["Cache read"], .000001)
	require.NotEmpty(t, row.OfficialComparisonNote)
	require.Empty(t, buildGlobalUSDPublicPriceRow("unknown", ratio_setting.GlobalUSDModelPrice{Mode: "token", InputUSD: 1, OutputUSD: 2}).OfficialPriceRatios)
}

func TestPublicPriceRowExpandsVideoPerSecondTable(t *testing.T) {
	video := buildGlobalUSDPublicPriceRow("grok-imagine-video-1.5", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 0.08})
	require.InDelta(t, 0.08, video.PerSecondUSD["480p"], 1e-9)
	require.InDelta(t, 0.14, video.PerSecondUSD["720p"], 1e-9)
	require.InDelta(t, 0.25, video.PerSecondUSD["1080p"], 1e-9)
	require.NotNil(t, video.ReferenceImageUSD)
	require.InDelta(t, 0.01, *video.ReferenceImageUSD, 1e-9)
	require.Equal(t, "second", video.Unit)
	require.InDelta(t, 1, video.OfficialPriceRatios["Per second"], 1e-9)
	require.NotEmpty(t, video.OfficialSource)

	image := buildGlobalUSDPublicPriceRow("gpt-image-2", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 0.15})
	require.Empty(t, image.PerSecondUSD)
	require.Nil(t, image.ReferenceImageUSD)
	require.Equal(t, "image", image.Unit)
	require.InDelta(t, 0.15/0.211, image.OfficialPriceRatios["Per image"], 1e-9)
	require.Empty(t, image.OfficialComparisonNote)

	for _, name := range []string{"gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "midjourney-v8.2"} {
		row := buildGlobalUSDPublicPriceRow(name, ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 0.7})
		require.Equal(t, "image", row.Unit)
		require.Empty(t, row.OfficialPriceRatios)
	}

	unknown := buildGlobalUSDPublicPriceRow("some-image-model", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 1})
	require.Equal(t, "image", unknown.Unit)
	require.Empty(t, unknown.OfficialPriceRatios)
	other := buildGlobalUSDPublicPriceRow("mystery-task", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 1})
	require.Equal(t, "request", other.Unit)
}

func TestMidjourneyGlobalPublicPriceUnit(t *testing.T) {
	row := buildGlobalUSDPublicPriceRow("midjourney-v8.2", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: .05972218126050668})
	require.Equal(t, "image", row.Unit)
	require.InDelta(t, .05972218126050668, row.PerRequestUSD, 1e-12)
	require.Contains(t, row.PricingNote, "four images")
}

func TestWan3GlobalPublicPriceTiers(t *testing.T) {
	row := buildGlobalUSDPublicPriceRow("wan3.0-video", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: .0425})
	require.Equal(t, "second", row.Unit)
	require.InDelta(t, .0425, row.PerSecondUSD["480p"], 1e-9)
	require.InDelta(t, .085, row.PerSecondUSD["720p"], 1e-9)
	require.InDelta(t, .17, row.PerSecondUSD["1080p"], 1e-9)
	require.InDelta(t, .85, row.OfficialPriceRatios["Per second"], 1e-9)
	require.Contains(t, row.PricingNote, "reference video seconds")
}

func TestHappyWanGlobalPublicPriceMode(t *testing.T) {
	row := buildGlobalUSDPublicPriceRow("happywan", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 0.05})
	require.Equal(t, "second", row.Unit)
	require.Equal(t, "combined_seconds", row.VideoPricingMode)

	prime := buildGlobalUSDPublicPriceRow("happywan-prime", ratio_setting.GlobalUSDModelPrice{Mode: "per_request", PerRequestUSD: 0.1})
	require.Equal(t, "second", prime.Unit)
	require.Equal(t, "seconds", prime.VideoPricingMode)
	require.NotEmpty(t, prime.VideoInputPerSecondUSD)
}
