package router

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPublicDiscoveryRoutesRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	SetPublicDiscoveryRouter(engine)

	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		"GET /api/public/pricing",
		"GET /api/public/answers",
		"GET /api/public/answers/:slug",
		"GET /pricing.json",
		"GET /model-prices-sitemap.xml",
		"HEAD /model-prices-sitemap.xml",
		"GET /answers",
		"HEAD /answers",
		"GET /answers.md",
		"GET /answers.json",
		"GET /answers/:slug/go/:target",
		"GET /answers/:slug",
		"HEAD /answers/:slug",
		"GET /.well-known/ai-plugin.json",
		"GET /.well-known/api-catalog",
		"HEAD /.well-known/api-catalog",
		"GET /.well-known/mcp/server-card.json",
		"GET /mcp/server-card",
		"POST /mcp",
	} {
		if !seen[route] {
			t.Fatalf("missing route %s", route)
		}
	}
}
