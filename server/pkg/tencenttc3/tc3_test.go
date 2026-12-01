package tencenttc3

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSignDeterministicVector(t *testing.T) {
	fixedTime := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	auth, ts := Sign(
		"AKIDfixture123",
		"secretFixtureKey32Chars123456789",
		"wsa",
		"SearchPro",
		"wsa.tencentcloudapi.com",
		[]byte(`{"Cnt":10,"Mode":0,"Query":"BeefTV"}`),
		fixedTime,
	)
	require.Equal(t, "1796094000", ts)
	require.Equal(
		t,
		"TC3-HMAC-SHA256 Credential=AKIDfixture123/2026-12-01/wsa/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=785adf00a5e783a7260106d55e0761cbcb7b23306d8d039064bf277f3fccbdcf",
		auth,
	)
}

func TestValidateOrigin(t *testing.T) {
	valid := []string{
		"https://wsa.tencentcloudapi.com",
		"https://wsa.tencentcloudapi.com/",
		"http://127.0.0.1:18080",
		"http://localhost:18080/",
		"http://[::1]:18080",
	}
	for _, raw := range valid {
		u, err := ValidateOrigin(raw)
		require.NoError(t, err, "expected valid origin: %q", raw)
		require.NotEmpty(t, u.Host)
	}

	invalid := []string{
		"",
		"http://wsa.tencentcloudapi.com",
		"https://wsa.tencentcloudapi.com/SearchPro",
		"https://wsa.tencentcloudapi.com/?foo=bar",
		"https://wsa.tencentcloudapi.com/#frag",
		"https://user:pass@wsa.tencentcloudapi.com",
		"ftp://wsa.tencentcloudapi.com",
	}
	for _, raw := range invalid {
		_, err := ValidateOrigin(raw)
		require.Error(t, err, "expected rejected origin: %q", raw)
	}
}
