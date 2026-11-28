package router

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestSkillHubHTTPPublicDiscoveryAndFile(t *testing.T) {
	f := newHubHTTPFixture(t)
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "false")
	result := hubData[service.SkillHubSearchResult](t, f.request("GET", "/search?q=storyboard&target=codex", nil, 0, "", ""), 200)
	require.Len(t, result.Items, 1)
	item := result.Items[0]
	detail := hubData[service.SkillHubDiscoveryRelease](t, f.request("GET", "/skills/"+item.SkillID+"/releases/"+item.ReleaseID+"/discovery?target=codex", nil, 0, "", ""), 200)
	require.Equal(t, item.ReleaseID, detail.Release.ReleaseID)
	require.Equal(t, "supported", detail.Compatibility.Status)
	require.Equal(t, "unverified", detail.Verification)
	response := f.request("GET", "/skills/"+item.SkillID+"/releases/"+item.ReleaseID+"/file?path=SKILL.md", nil, 0, "", "")
	require.Equal(t, 200, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), "name:")
	require.Equal(t, "nosniff", response.Header().Get("X-Content-Type-Options"))
	require.Contains(t, response.Header().Get("Content-Disposition"), "attachment")
	require.Equal(t, 400, f.request("GET", "/search?target=unknown", nil, 0, "", "").Code)
	require.Equal(t, 400, f.request("GET", "/skills/"+item.SkillID+"/releases/"+item.ReleaseID+"/file?path=../SKILL.md", nil, 0, "", "").Code)
}

func TestSkillHubMCPUsesRealSDKTransportAndExactRelease(t *testing.T) {
	f := newHubHTTPFixture(t)
	t.Setenv("BEEFTV_SKILLHUB_ENABLED", "false")
	srv := httptest.NewServer(f.r)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "external-skill-discovery-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + service.SkillHubPrefix + "/mcp"}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close()) })
	listed, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, listed.Tools, 3)
	for _, tool := range listed.Tools {
		require.True(t, tool.Annotations.ReadOnlyHint)
		require.True(t, tool.Annotations.IdempotentHint)
	}
	search, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "skill_search", Arguments: map[string]any{"query": "storyboard", "target": "codex"}})
	require.NoError(t, err)
	require.False(t, search.IsError)
	text := search.Content[0].(*mcp.TextContent).Text
	require.Contains(t, text, "official-storyboard-text-1.0.0")
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "skill_get", Arguments: map[string]any{"skillId": "official-storyboard-text", "releaseId": "official-storyboard-text-1.0.0"}})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Contains(t, result.Content[0].(*mcp.TextContent).Text, "archiveSha256")
	read, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "skill_read_file", Arguments: map[string]any{"skillId": "official-storyboard-text", "releaseId": "official-storyboard-text-1.0.0", "path": "SKILL.md", "limit": 8}})
	require.NoError(t, err)
	require.False(t, read.IsError)
	require.Contains(t, read.Content[0].(*mcp.TextContent).Text, `"eof":false`)
	missing, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "skill_get", Arguments: map[string]any{"skillId": "official-storyboard-text", "releaseId": "unknown"}})
	require.NoError(t, err)
	require.True(t, missing.IsError)
	require.Nil(t, missing.StructuredContent, "failure must not carry an empty successful release")
	require.Contains(t, missing.Content[0].(*mcp.TextContent).Text, "not_found")
	traversal, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "skill_read_file", Arguments: map[string]any{"skillId": "official-storyboard-text", "releaseId": "official-storyboard-text-1.0.0", "path": "../SKILL.md"}})
	require.NoError(t, err)
	require.True(t, traversal.IsError)
	require.Contains(t, traversal.Content[0].(*mcp.TextContent).Text, "invalid_file_path")
	req := httptest.NewRequest(http.MethodPost, "https://beeftv.app"+service.SkillHubPrefix+"/mcp", bytes.NewBufferString(strings.Repeat("x", (64<<10)+1)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	require.NotEqual(t, 200, w.Code)
	require.NoError(t, f.h.DB.Migrator().DropTable(&model.SkillHubRelease{}))
	unavailable, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "skill_search", Arguments: map[string]any{"query": "storyboard"}})
	require.NoError(t, err)
	require.True(t, unavailable.IsError)
	require.Nil(t, unavailable.StructuredContent, "storage failure must not become an empty catalog")
}

func TestSkillHubMCPMethodsThroughEnterpriseHost(t *testing.T) {
	f := newHubHTTPFixture(t)
	send := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://beeftv.app"+service.SkillHubPrefix+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Session-Id", "stateless-test")
		w := httptest.NewRecorder()
		f.r.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, 202, send("POST", `{"jsonrpc":"2.0","method":"notifications/initialized"}`).Code)
	for method, status := range map[string]int{"GET": 405, "DELETE": 204} {
		w := send(method, "")
		require.Equal(t, status, w.Code, w.Body.String())
		if method == "GET" {
			require.Equal(t, "POST", w.Header().Get("Allow"))
		}
	}
	w := send("POST", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"skill_search","arguments":{"query":"storyboard"}}}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "official-storyboard-text-1.0.0")
}
