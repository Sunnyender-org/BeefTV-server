package performance_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestApplyEnvDefaultsAndSyncToCommon(t *testing.T) {
	prevSetting := performanceSetting
	prevCommon := common.GetRelayIngressLimitConfig()
	t.Cleanup(func() {
		performanceSetting = prevSetting
		common.SetRelayIngressLimitConfig(prevCommon)
	})

	t.Setenv("MEDIA_IMAGE_ASYNC_CONCURRENCY", "640")
	t.Setenv("VIDEO_INFLIGHT_GLOBAL_LIMIT", "420")
	t.Setenv("VIDEO_INFLIGHT_PER_USER", "25")

	ApplyEnvDefaults()

	require.Equal(t, 640, performanceSetting.ManagedImageAsyncConcurrency)
	// ImageReceiptSpoolSlots automatically rises to stay >= ManagedImageAsyncConcurrency.
	require.Equal(t, 640, performanceSetting.ImageReceiptSpoolSlots)
	require.Equal(t, 420, performanceSetting.VideoInflightGlobalLimit)
	require.Equal(t, 25, performanceSetting.VideoInflightPerUserLimit)

	synced := common.GetRelayIngressLimitConfig()
	require.Equal(t, 640, synced.ManagedImageAsyncConcurrency)
	require.Equal(t, 640, synced.ImageReceiptSpoolSlots)
	require.Equal(t, 420, synced.VideoInflightGlobalLimit)
	require.Equal(t, 25, synced.VideoInflightPerUserLimit)
	require.True(t, synced.UserConcurrencyEnabled)
	require.Equal(t, 50, synced.DefaultMaxConcurrentPerUser)
	require.Equal(t, 200, synced.RatePerSecond)
	require.Equal(t, 600, synced.Burst)
	require.Equal(t, 1000, synced.MaxConcurrentPerIP)

	// Live Admin update overrides seeded env defaults via UpdateAndSync.
	performanceSetting.ManagedImageAsyncConcurrency = 1200
	performanceSetting.RelayDefaultMaxConcurrentPerUser = 80
	UpdateAndSync()

	afterAdmin := common.GetRelayIngressLimitConfig()
	require.Equal(t, 1200, afterAdmin.ManagedImageAsyncConcurrency)
	require.Equal(t, 80, afterAdmin.DefaultMaxConcurrentPerUser)
}
