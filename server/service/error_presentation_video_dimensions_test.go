package service

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVideoMediaConstraintsAreLocalizedAndKeepDiagnostics(t *testing.T) {
	for _, tc := range []struct{ host, raw, want string }{
		{"beefapi.com", `{"error":{"code":"400","message":"素材转换失败: Height must be between 300px and 6000px.","type":"api_error"}}`, "参考素材高度"},
		{"global.beefapi.com", "素材转换失败: Width must be between 300px and 6000px.", "reference media width"},
		{"beefapi.com", "素材转换失败: Duration must be between 1.8s and 30.2s.", "1.8–30.2 秒"},
	} {
		c := presentationCtx(t, tc.host)
		err := upstreamError(tc.raw, "api_error", "400", http.StatusBadRequest)
		PresentRelayErrorForUser(c, err)
		require.Contains(t, err.Error(), tc.want)
		require.Contains(t, err.Error(), "req-test-1")
		require.NotContains(t, err.Error(), `{"error"`)
		require.Contains(t, err.RawError(), tc.raw)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
		message, translated := VideoProviderErrorMessage(c, []byte(tc.raw), VideoProviderErrorContext{})
		require.True(t, translated)
		require.Contains(t, message, tc.want)
	}
}
