package dto_test

import (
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
