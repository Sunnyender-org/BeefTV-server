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

func TestGlobalUSDPricebookVideoModeAndResilientParse(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })

	raw := `{
		"seedance-2.0-fast":{"mode":"video","video_pricing":{"mode":"tokens","rates":{"480p":{"output":3.0864,"reference_video":1.8352},"720p":{"output":2.7778,"reference_video":1.6516}}}},
		"kling-4.5-preview":{"mode":"video","video_pricing":{"mode":"kling_v4_seconds","rates":{"480p":{"output":0.065},"1080p":{"output":0.22}}}},
		"bad-entry":{"mode":"unknown","input_usd":1}
	}`
	skipped, err := UpdateGlobalUSDPricebookResilient(raw)
	require.NoError(t, err)
	require.Len(t, skipped, 1)
	require.Contains(t, skipped, "bad-entry")

	_, ok := ResolveGlobalUSDModelPrice("seedance-2.0-fast")
	require.False(t, ok, "video mode must not resolve as token/per-request price")

	sdSpec, ok := ResolveGlobalUSDVideoModel("seedance-2.0-fast")
	require.True(t, ok)
	require.Equal(t, "tokens", sdSpec.Pricing.Mode)
	require.InDelta(t, 3.0864, sdSpec.Pricing.Rates["480p"].Output, 1e-6)
	require.InDelta(t, 1.8352, sdSpec.Pricing.Rates["480p"].Input, 1e-6)

	spec, ok := ResolveGlobalUSDVideoModel("kling-4.5-preview")
	require.True(t, ok)
	require.Equal(t, "kling_v4_seconds", spec.Pricing.Mode)
	require.InDelta(t, 0.065, spec.Pricing.Rates["480p"].Output, 1e-6)
	require.InDelta(t, 0.22, spec.Pricing.Rates["1080p"].Output, 1e-6)
}

func TestGlobalUSDMarketResolversForTools(t *testing.T) {
	previous := GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateGlobalUSDPricebookByJSONString(previous)) })

	raw := `{
		"flashvsr-plus-beeftv":{"mode":"video","video_pricing":{"mode":"seconds","rates":{"1080p":{"output":0.01},"2k":{"output":0.015},"4k":{"output":0.025}}}},
		"seedvr2-beeftv":{"mode":"per_request","per_request_usd":0.015},
		"video-depth-anything-small-beeftv":{"mode":"per_request","per_request_usd":0.004},
		"hy-3d-3.6-flash":{"mode":"per_request","per_request_usd":0.02},
		"seed-audio-1.5":{"mode":"per_request","per_request_usd":0.18},
		"tencent-video-enhance-real":{"mode":"per_request","per_request_usd":0.18},
		"wand-vega-previs-1.0-lite":{"mode":"token","input_usd":0.15,"output_usd":0.75,"cache_read_usd":0.015,"cache_write_usd":0.3,"render_usd_per_min":0.05}
	}`
	require.NoError(t, UpdateGlobalUSDPricebookByJSONString(raw))

	cost, tier, err := FalUpscaleSelfHostedCostForMarket(FlashVSRPlusBeefTV, "global", 1920, 1080, 1, 10)
	require.NoError(t, err)
	require.Equal(t, "1080p", tier)
	require.InDelta(t, 0.10, cost, 1e-6)

	imgPrice, ok := FalUpscaleSelfHostedImagePriceForMarket(SeedVR2BeefTV, "global")
	require.True(t, ok)
	require.InDelta(t, 0.015, imgPrice, 1e-6)

	depthCost, depthRate, err := VideoDepthCostForMarket(VideoDepthSmallBeefTV, "global", 5)
	require.NoError(t, err)
	require.InDelta(t, 0.004, depthRate, 1e-6)
	require.InDelta(t, 0.02, depthCost, 1e-6)

	creditUSD, ok := Hy3DCreditPriceForMarket(Hy3DFlashModel, "global")
	require.True(t, ok)
	require.InDelta(t, 0.02, creditUSD, 1e-6)

	saRate, err := ResolveSeedAudioRateForMarket(SeedAudio15, "global", false, 6.78)
	require.NoError(t, err)
	require.InDelta(t, 0.18, saRate, 1e-6)

	scale, ok := MPSGlobalUSDScaleForModel(MPSEnhanceReal)
	require.True(t, ok)
	require.Greater(t, scale, 0.0)
	require.Less(t, scale, 1.0)
	mpsUSD, err := MPSVideoSellUSD(1.0, scale, 60)
	require.NoError(t, err)
	require.Greater(t, mpsUSD, 0.0)

	previs, ok := TokenHubPrevisPricingForMarket(WandVegaPrevisLiteModel, "global")
	require.True(t, ok)
	require.InDelta(t, 0.15, previs.InputCNYPerM, 1e-6)
	require.InDelta(t, 0.05, previs.RenderCNYPerMin, 1e-6)
	require.InDelta(t, 0.25, previs.ReserveCNY, 1e-6)
}
