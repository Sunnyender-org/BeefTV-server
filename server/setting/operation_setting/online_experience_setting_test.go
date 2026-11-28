package operation_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceSettingUsesExistingRuntimeConfigRegistry(t *testing.T) {
	registered := config.GlobalConfig.Get("online_experience_setting")
	_, ok := registered.(*OnlineExperienceSetting)
	require.True(t, ok)
	previous := GetOnlineExperienceSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, updateOnlineExperienceRegisteredSetting(previous))
	})

	require.NoError(t, config.UpdateConfigFromMap(registered, map[string]string{
		"mode":               OnlineExperienceModeCanary,
		"canary_percent":     "25",
		"allowlist_user_ids": "[42,7]",
		"rollout_version":    "registry-update",
	}))
	RefreshOnlineExperienceSettingSnapshot()

	snapshot := GetOnlineExperienceSettingSnapshot()
	require.Equal(t, OnlineExperienceModeCanary, snapshot.Mode)
	require.Equal(t, 25, snapshot.CanaryPercent)
	require.Equal(t, []int{42, 7}, snapshot.AllowlistUserIDs)
	require.Equal(t, "registry-update", snapshot.RolloutVersion)
	snapshot.AllowlistUserIDs[0] = 999
	require.Equal(t, []int{42, 7}, GetOnlineExperienceSettingSnapshot().AllowlistUserIDs)
}

func updateOnlineExperienceRegisteredSetting(next OnlineExperienceSetting) error {
	allowlist, err := config.ConfigToMap(&next)
	if err != nil {
		return err
	}
	if err := config.UpdateConfigFromMap(config.GlobalConfig.Get("online_experience_setting"), allowlist); err != nil {
		return err
	}
	RefreshOnlineExperienceSettingSnapshot()
	return nil
}
