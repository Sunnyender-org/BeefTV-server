package operation_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubscriptionPoolRolloutModes(t *testing.T) {
	previousMode := quotaSetting.SubscriptionPoolMode
	previousAllowlist := append([]int(nil), quotaSetting.SubscriptionPoolAllowlistUserIds...)
	t.Cleanup(func() {
		quotaSetting.SubscriptionPoolMode = previousMode
		quotaSetting.SubscriptionPoolAllowlistUserIds = previousAllowlist
	})

	quotaSetting.SubscriptionPoolMode = "off"
	quotaSetting.SubscriptionPoolAllowlistUserIds = []int{11}
	require.False(t, IsSubscriptionPoolEnabledForUser(11))

	quotaSetting.SubscriptionPoolMode = "canary"
	require.True(t, IsSubscriptionPoolEnabledForUser(11))
	require.False(t, IsSubscriptionPoolEnabledForUser(12))

	quotaSetting.SubscriptionPoolMode = "on"
	require.True(t, IsSubscriptionPoolEnabledForUser(12))
}
