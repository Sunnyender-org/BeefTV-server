package controller

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestPublicMCPMarketIsolationAcrossSharedHandler(t *testing.T) {
	oldGlobal, oldDomestic := globalPublicPricebookBuilder, publicPricingSnapshotBuilder
	globalPublicPricebookBuilder = func() GlobalUSDPublicPricebook {
		return GlobalUSDPublicPricebook{ID: "global_usd_v1", Version: "usd-fixture", Rows: []GlobalUSDPublicPriceRow{{ModelName: "claude-fable-5", Mode: "token", InputUSD: 2, OutputUSD: 4}, {ModelName: "image-test", Mode: "per_request", Unit: "image", PerRequestUSD: 0.5}, {ModelName: "video-test", Mode: "per_request", Unit: "second", PerRequestUSD: 0.1}}}
	}
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot { return publicMCPTestSnapshot() }
	t.Cleanup(func() { globalPublicPricebookBuilder = oldGlobal; publicPricingSnapshotBuilder = oldDomestic })
	handler := NewPublicMCPHandler()
	connect := func(host string) *mcp.ClientSession {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Host = host
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 80}))
			handler.ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		client := mcp.NewClient(&mcp.Implementation{Name: "market-test", Version: "1"}, nil)
		session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
		require.NoError(t, err)
		t.Cleanup(func() { session.Close() })
		return session
	}
	// Simulate the public reverse-proxy address in the loopback HTTP fixture; production SDK checks stay enabled.
	global, domestic := connect("global.beefapi.com"), connect("beefapi.com")
	require.Equal(t, globalDiscoveryOrigin, global.InitializeResult().ServerInfo.WebsiteURL)
	call := func(s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
		r, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		require.NotEmpty(t, r.Content)
		return r.Content[0].(*mcp.TextContent).Text, r.IsError
	}
	for i := 0; i < 2; i++ {
		text, bad := call(global, "estimate_request_cost", map[string]any{"model_name": "claude-fable-5", "group": "global", "input_tokens": 1000000, "output_tokens": 500000})
		require.False(t, bad)
		require.Contains(t, text, `"total_usd":4`)
		require.NotContains(t, text, "total_cny")
		text, bad = call(domestic, "get_model_pricing", map[string]any{"model_name": "claude-fable-5"})
		require.False(t, bad)
		require.Contains(t, text, "input_cny")
		require.NotContains(t, text, "usd-fixture")
	}
	for _, args := range []map[string]any{{"model_name": "claude-fable-5", "group": "domestic"}, {"model_name": "claude-fable-5", "cache_read_tokens": 1}, {"model_name": "video-test", "requests": 10}, {"model_name": "image-test", "input_tokens": 1}, {"model_name": "claude-fable-5", "audio_input_tokens": 1}} {
		if _, ok := args["group"]; !ok {
			args["group"] = "global"
		}
		_, bad := call(global, "estimate_request_cost", args)
		require.True(t, bad, args)
	}
	text, bad := call(global, "estimate_request_cost", map[string]any{"model_name": "image-test", "group": "global", "requests": 2})
	require.False(t, bad)
	require.Contains(t, text, `"total_usd":1`)
	for _, name := range []string{"get_integration_guide", "check_public_service_status", "search_models"} {
		text, bad := call(global, name, map[string]any{})
		require.False(t, bad)
		require.NotContains(t, text, "https://beefapi.com")
		require.NotContains(t, text, "CNY")
	}
	for _, name := range []string{"get_model_pricing", "compare_groups"} {
		text, bad := call(global, name, map[string]any{"model_name": "claude-fable-5"})
		require.False(t, bad)
		require.Contains(t, text, "usd-fixture")
		require.NotContains(t, text, "cny")
	}
	listed, err := global.ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, listed.Tools, 6)
}

func TestGlobalMetadataAndPricingAliasesUseUSD(t *testing.T) {
	old := globalPublicPricebookBuilder
	globalPublicPricebookBuilder = func() GlobalUSDPublicPricebook {
		return GlobalUSDPublicPricebook{ID: "global_usd_v1", Rows: []GlobalUSDPublicPriceRow{}}
	}
	t.Cleanup(func() { globalPublicPricebookBuilder = old })
	engine := gin.New()
	engine.GET("/card", GetPublicMCPServerCard)
	engine.GET("/plugin", GetPublicAiPluginManifest)
	engine.GET("/pricing", GetPublicPricingSnapshot)
	for _, path := range []string{"/card", "/plugin", "/pricing"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "global.beefapi.com"
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, 200, out.Code)
		require.NotContains(t, out.Body.String(), "https://beefapi.com")
		require.NotContains(t, out.Body.String(), "CNY")
		if path == "/card" {
			require.Contains(t, out.Body.String(), `"websiteUrl":"https://global.beefapi.com"`)
		}
	}
}
