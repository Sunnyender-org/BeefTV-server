package dto_test

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceChannelSettingPreservesExplicitEmptyOperations(t *testing.T) {
	payload, err := common.Marshal(dto.ChannelSettings{
		OnlineImageOperations: []string{},
	})

	require.NoError(t, err)
	require.Contains(t, string(payload), `"online_image_operations":[]`)

	var decoded dto.ChannelSettings
	require.NoError(t, common.Unmarshal(payload, &decoded))
	require.NotNil(t, decoded.OnlineImageOperations)
	require.Empty(t, decoded.OnlineImageOperations)
}

func TestCodexChannelSettingPreservesPerAccountConcurrency(t *testing.T) {
	payload, err := common.Marshal(dto.ChannelSettings{CodexMaxConcurrent: 12})
	require.NoError(t, err)
	require.Contains(t, string(payload), `"codex_max_concurrent":12`)

	var decoded dto.ChannelSettings
	require.NoError(t, common.Unmarshal(payload, &decoded))
	require.Equal(t, 12, decoded.CodexMaxConcurrent)
}

func TestCursorNativeRuntimeProfileDefaultsToSDKAndAllowsSand(t *testing.T) {
	require.Equal(t, dto.CursorNativeRuntimeProfileSDK, (dto.ChannelSettings{}).ResolveCursorNativeRuntimeProfile())
	require.Equal(t, dto.CursorNativeRuntimeProfileSand, (dto.ChannelSettings{CursorNativeRuntimeProfile: dto.CursorNativeRuntimeProfileSand}).ResolveCursorNativeRuntimeProfile())
	require.Equal(t, dto.CursorNativeRuntimeProfileSDK, (dto.ChannelSettings{CursorNativeRuntimeProfile: "unknown"}).ResolveCursorNativeRuntimeProfile())
}

func TestSeedanceArkAssetModeDefaultsToAlwaysAndAllowsPrivacyFallback(t *testing.T) {
	require.Equal(t, dto.SeedanceArkAssetModeAlways, (dto.ChannelSettings{}).ResolveSeedanceArkAssetMode())
	require.Equal(t, dto.SeedanceArkAssetModeAlways, (dto.ChannelSettings{SeedanceArkAssetMode: dto.SeedanceArkAssetModeAlways}).ResolveSeedanceArkAssetMode())
	require.Equal(t, dto.SeedanceArkAssetModePrivacyFallback, (dto.ChannelSettings{SeedanceArkAssetMode: dto.SeedanceArkAssetModePrivacyFallback}).ResolveSeedanceArkAssetMode())
	require.Equal(t, dto.SeedanceArkAssetModePrivacyFallback, (dto.ChannelSettings{SeedanceArkAssetMode: " PRIVACY_FALLBACK "}).ResolveSeedanceArkAssetMode())
	require.Equal(t, dto.SeedanceArkAssetModeAlways, (dto.ChannelSettings{SeedanceArkAssetMode: "unknown"}).ResolveSeedanceArkAssetMode())

	payload, err := common.Marshal(dto.ChannelSettings{SeedanceArkAssetMode: dto.SeedanceArkAssetModePrivacyFallback})
	require.NoError(t, err)
	require.Contains(t, string(payload), `"seedance_ark_asset_mode":"privacy_fallback"`)

	var decoded dto.ChannelSettings
	require.NoError(t, common.Unmarshal(payload, &decoded))
	require.Equal(t, dto.SeedanceArkAssetModePrivacyFallback, decoded.SeedanceArkAssetMode)
	require.Equal(t, dto.SeedanceArkAssetModePrivacyFallback, decoded.ResolveSeedanceArkAssetMode())
}

func TestMPSUpscaleSettingsPerModelMarkupValidation(t *testing.T) {
	var nilSettings *dto.MPSUpscaleSettings
	m, ok := nilSettings.EffectiveMarkup()
	require.True(t, ok)
	require.Equal(t, 1.0, m)
	m, ok = nilSettings.EffectiveMarkupForModel("tencent-video-enhance-anime")
	require.True(t, ok)
	require.Equal(t, 1.0, m)

	s := &dto.MPSUpscaleSettings{
		Markup: 1.5,
		ModelMarkups: map[string]float64{
			"tencent-video-enhance-anime": 2.0,
			"video-subtitle-erase-mega":   1.25,
		},
	}
	base, ok := s.EffectiveMarkup()
	require.True(t, ok)
	require.Equal(t, 1.5, base)

	anime, ok := s.EffectiveMarkupForModel("tencent-video-enhance-anime")
	require.True(t, ok)
	require.Equal(t, 2.0, anime)

	mega, ok := s.EffectiveMarkupForModel(" video-subtitle-erase-mega ")
	require.True(t, ok)
	require.Equal(t, 1.25, mega)

	fallback, ok := s.EffectiveMarkupForModel("video-privacy-protect")
	require.True(t, ok)
	require.Equal(t, 1.5, fallback)

	for _, bad := range []*dto.MPSUpscaleSettings{
		{Markup: 0.9},
		{Markup: 10.1},
		{Markup: math.NaN()},
		{Markup: math.Inf(1)},
		{ModelMarkups: map[string]float64{"": 2.0}},
		{ModelMarkups: map[string]float64{" tencent-video-enhance-real": 2.0}},
		{ModelMarkups: map[string]float64{"tencent-video-enhance-real": 0}},
		{ModelMarkups: map[string]float64{"tencent-video-enhance-real": 0.99}},
		{ModelMarkups: map[string]float64{"tencent-video-enhance-real": 10.01}},
		{ModelMarkups: map[string]float64{"tencent-video-enhance-real": math.NaN()}},
		{ModelMarkups: map[string]float64{"tencent-video-enhance-real": math.Inf(-1)}},
	} {
		_, valid := bad.EffectiveMarkup()
		require.False(t, valid, "expected invalid settings: %+v", bad)
		_, valid = bad.EffectiveMarkupForModel("tencent-video-enhance-real")
		require.False(t, valid, "expected invalid settings for model: %+v", bad)
	}
}
