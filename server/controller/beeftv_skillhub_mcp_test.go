package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMCPHandlersAllowPublicHostBehindLoopbackProxy(t *testing.T) {
	t.Setenv("BEEFTV_SKILLHUB_WEB_URL", "https://beeftv.cn")
	payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"probe","version":"1.0"}}}`)

	for _, tc := range []struct {
		name    string
		handler http.Handler
		wantStr string
	}{
		{
			name:    "skillhub-mcp",
			handler: NewSkillHubMCPHandler(),
			wantStr: `"websiteUrl":"https://beeftv.cn/skills"`,
		},
		{
			name:    "public-mcp",
			handler: NewPublicMCPHandler(),
			wantStr: `"name":"beefapi-public"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Real loopback httptest.NewServer populates http.LocalAddrContextKey so
			// go-sdk's localhost Host protection is genuinely exercised.
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)

			req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(payload))
			require.NoError(t, err)
			req.Host = "beeftv.cn"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")

			resp, err := srv.Client().Do(req)
			require.NoError(t, err)
			t.Cleanup(func() { _ = resp.Body.Close() })
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", string(body))
			require.Contains(t, string(body), tc.wantStr)
		})
	}
}
