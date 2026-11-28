package ratio_setting

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSeedreamCNYRoutes(t *testing.T) {
	for _, name := range []string{"dola-seedream-5-5-261028", "dola-seedream-5-0-pro-260628", "dola-seedream-5-0-flash-260915", "seedream-5-0-260128", "seedream-5-0-lite-260128", "seedream-4-5-251128", "seedream-4-0-250828"} {
		require.True(t, WorkBuddyRouteAllowsChannel("workbuddy", name, []string{"workbuddy"}), name)
		require.False(t, WorkBuddyRouteAllowsChannel("workbuddy", name, []string{"default"}), name)
	}
}
