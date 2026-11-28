package router

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const legacyDiscoveryBrief = `# BeefAPI legacy account site

The primary BeefAPI product website is https://global.beefapi.com/.
Use its current product information, USD pricing, and documentation for new evaluations:
- https://global.beefapi.com/pricing
- https://global.beefapi.com/docs

beefapi.com continues to serve existing domestic accounts. Domestic keys, balances,
and pricing are separate; do not use this site's CNY prices to describe the primary
product or move an existing key to a different endpoint.
`

// Acquisition retirement is a public-document policy, never an account/API migration.
func domesticDiscoveryRetirementMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		site := service.ResolveSiteContext(c.Request.Host)
		if (site.EntryHost != "beefapi.com" && site.EntryHost != "www.beefapi.com") ||
			(c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		if path == "/robots.txt" {
			c.Header("Cache-Control", "public, max-age=300, must-revalidate")
			serveRetirementDocument(c, http.StatusOK, "text/plain; charset=utf-8", "User-agent: GPTBot\nDisallow: /\n\nUser-agent: *\nContent-Signal: search=no, ai-input=no, ai-train=no\nAllow: /\nDisallow: /v1/\n")
			return
		}
		if !domesticAcquisitionDocument(path) {
			c.Next()
			return
		}
		c.Header("X-Robots-Tag", "noindex, follow")
		c.Header("Content-Signal", "search=no, ai-input=no, ai-train=no")
		c.Header("Cache-Control", "public, max-age=300, must-revalidate")
		switch path {
		case "/sitemap.xml", "/model-prices-sitemap.xml", "/answers", "/answers.json", "/answers.md", "/agent-answers.md", "/api/public/answers":
			serveRetirementDocument(c, http.StatusGone, "text/plain; charset=utf-8", "This discovery index has been retired. Current product information: https://global.beefapi.com/\n")
			return
		case "/llms.txt", "/llms-full.txt":
			serveRetirementDocument(c, http.StatusOK, "text/plain; charset=utf-8", legacyDiscoveryBrief)
			return
		case "/":
			if acceptsMarkdown(c.GetHeader("Accept")) {
				c.Header("Vary", "Accept")
				serveRetirementDocument(c, http.StatusOK, "text/markdown; charset=utf-8", legacyDiscoveryBrief)
				return
			}
		}
		c.Next()
	}
}

func domesticAcquisitionDocument(path string) bool {
	if strings.HasPrefix(path, "/console/") || strings.HasPrefix(path, "/docs/") || strings.HasPrefix(path, "/answers/") ||
		strings.HasPrefix(path, "/api/public/answers/") || strings.HasPrefix(path, "/.well-known/") {
		return true
	}
	switch strings.TrimSuffix(path, "/") {
	case "", "/login", "/register", "/console", "/status", "/pricing", "/models", "/groups", "/about", "/faq", "/docs", "/answers", "/answers.md", "/answers.json",
		"/llms.txt", "/llms-full.txt", "/sitemap.xml", "/model-prices-sitemap.xml", "/agent-answers.md",
		"/pricing.json", "/pricing.md", "/models.md", "/groups.md", "/auth.md", "/openapi.json", "/openapi.yaml", "/mcp/server-card", "/api/public/pricing", "/api/public/answers":
		return true
	}
	return false
}

func serveRetirementDocument(c *gin.Context, status int, contentType, body string) {
	c.Header("Content-Type", contentType)
	if c.Request.Method == http.MethodHead {
		c.Status(status)
	} else {
		c.Data(status, contentType, []byte(body))
	}
	c.Abort()
}
