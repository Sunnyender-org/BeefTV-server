package service_test

import (
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceRuntimeDefaultConfigurationIsLegacy(t *testing.T) {
	t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", "")
	rollout := operation_setting.GetOnlineExperienceSettingSnapshot()
	require.Equal(t, operation_setting.OnlineExperienceModeOff, rollout.Mode)

	surface, version := service.ResolveOnlineExperienceSurface(42)

	require.Equal(t, service.OnlineExperienceSurfaceLegacy, surface)
	require.Equal(t, operation_setting.DefaultOnlineExperienceRolloutVersion, version)
}

func TestOnlineExperienceRuntimeRolloutModesFailClosed(t *testing.T) {
	t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", "")

	tests := []struct {
		name    string
		setting operation_setting.OnlineExperienceSetting
		userID  int
		want    string
	}{
		{
			name: "off remains legacy even for an allowlisted user",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:             operation_setting.OnlineExperienceModeOff,
				CanaryPercent:    100,
				AllowlistUserIDs: []int{42},
				RolloutVersion:   "rollout-off",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceLegacy,
		},
		{
			name: "on selects v3",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeOn,
				RolloutVersion: "rollout-on",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceV3,
		},
		{
			name: "zero percent canary remains legacy",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeCanary,
				CanaryPercent:  0,
				RolloutVersion: "rollout-canary-zero",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceLegacy,
		},
		{
			name: "full canary selects v3",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeCanary,
				CanaryPercent:  100,
				RolloutVersion: "rollout-canary-full",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceV3,
		},
		{
			name: "canary excludes a user above the percentage",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeCanary,
				CanaryPercent:  50,
				RolloutVersion: "rollout-2026-07",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceLegacy,
		},
		{
			name: "canary includes a user below the percentage",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeCanary,
				CanaryPercent:  50,
				RolloutVersion: "rollout-2026-07",
			},
			userID: 43,
			want:   service.OnlineExperienceSurfaceV3,
		},
		{
			name: "canary allowlist bypasses bucket percentage",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:             operation_setting.OnlineExperienceModeCanary,
				CanaryPercent:    0,
				AllowlistUserIDs: []int{42},
				RolloutVersion:   "rollout-allowlist",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceV3,
		},
		{
			name: "unknown mode fails closed",
			setting: operation_setting.OnlineExperienceSetting{
				Mode:             "typo",
				CanaryPercent:    100,
				AllowlistUserIDs: []int{42},
				RolloutVersion:   "rollout-invalid",
			},
			userID: 42,
			want:   service.OnlineExperienceSurfaceLegacy,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			restoreOnlineExperienceSetting(t, test.setting)

			surface, version := service.ResolveOnlineExperienceSurface(test.userID)

			require.Equal(t, test.want, surface)
			require.Equal(t, test.setting.RolloutVersion, version)
		})
	}
}

func TestOnlineExperienceRuntimeHardOffOverridesOnAndAllowlist(t *testing.T) {
	t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", "true")

	for _, rollout := range []operation_setting.OnlineExperienceSetting{
		{
			Mode:           operation_setting.OnlineExperienceModeOn,
			RolloutVersion: "rollout-hard-off-on",
		},
		{
			Mode:             operation_setting.OnlineExperienceModeCanary,
			CanaryPercent:    0,
			AllowlistUserIDs: []int{42},
			RolloutVersion:   "rollout-hard-off-allowlist",
		},
	} {
		t.Run(rollout.RolloutVersion, func(t *testing.T) {
			restoreOnlineExperienceSetting(t, rollout)

			surface, version := service.ResolveOnlineExperienceSurface(42)

			require.Equal(t, service.OnlineExperienceSurfaceLegacy, surface)
			require.Equal(t, rollout.RolloutVersion, version)
		})
	}
}

func TestOnlineExperienceRuntimeBucketIsStableAndVersioned(t *testing.T) {
	require.Equal(t, 66, service.OnlineExperienceBucket(42, "rollout-2026-07"))
	require.Equal(t, 51, service.OnlineExperienceBucket(42, "rollout-2026-08"))
	require.Equal(t,
		service.OnlineExperienceBucket(42, "rollout-2026-07"),
		service.OnlineExperienceBucket(42, "rollout-2026-07"),
	)
	require.NotEqual(t,
		service.OnlineExperienceBucket(42, "rollout-2026-07"),
		service.OnlineExperienceBucket(43, "rollout-2026-07"),
	)
	require.NotEqual(t,
		service.OnlineExperienceBucket(42, "rollout-2026-07"),
		service.OnlineExperienceBucket(42, "rollout-2026-08"),
	)
}

func restoreOnlineExperienceSetting(t *testing.T, next operation_setting.OnlineExperienceSetting) {
	t.Helper()
	previous := operation_setting.GetOnlineExperienceSettingSnapshot()
	require.NoError(t, applyOnlineExperienceSettingForTest(next))
	t.Cleanup(func() {
		require.NoError(t, applyOnlineExperienceSettingForTest(previous))
	})
}

func applyOnlineExperienceSettingForTest(next operation_setting.OnlineExperienceSetting) error {
	values, err := config.ConfigToMap(&next)
	if err != nil {
		return err
	}
	if err := config.UpdateConfigFromMap(config.GlobalConfig.Get("online_experience_setting"), values); err != nil {
		return err
	}
	operation_setting.RefreshOnlineExperienceSettingSnapshot()
	return nil
}
