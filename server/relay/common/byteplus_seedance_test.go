package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBytePlusArkHostIsExact(t *testing.T) {
	require.True(t, IsBytePlusArkBaseURL("https://ark.ap-southeast.bytepluses.com"))
	require.True(t, IsBytePlusArkBaseURL("https://ARK.AP-SOUTHEAST.BYTEPLUSES.COM/api/v3"))
	for _, host := range []string{"https://ark.ap-southeast.bytepluses.com.attacker.test", "https://attacker.test/ark.ap-southeast.bytepluses.com", "https://ark.cn-beijing.volces.com", "://invalid"} {
		require.False(t, IsBytePlusArkBaseURL(host), host)
	}
}
