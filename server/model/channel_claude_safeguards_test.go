package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestChannelClaudeSafeguardsValidationAndRoundTrip(t *testing.T) {
	for _, typ := range []int{1, 14, 60} {
		c := &Channel{Type: typ, Setting: common.GetPointer(`{"claude_code_safeguards_enabled":true}`)}
		err := c.ValidateSettings()
		if typ != 14 {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		settings := c.GetSetting()
		require.True(t, settings.ClaudeCodeSafeguardsEnabled)
		settings.ClaudeCodeSafeguardsEnabled = false
		c.SetSetting(settings)
		require.NoError(t, c.ValidateSettings())
		require.False(t, c.GetSetting().ClaudeCodeSafeguardsEnabled)
	}
}
