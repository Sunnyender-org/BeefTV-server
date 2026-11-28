package router

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// English discovery uses the same docs build, but never falls back to domestic
// content when an artifact is missing. Domestic host behavior is unchanged.
func globalDiscoveryMiddleware(buildFS fs.FS) gin.HandlerFunc {
	documents := make(map[string][]byte)
	for _, name := range []string{"openapi.json", "openapi.yaml", "llms.txt", "llms-full.txt", "sitemap.xml", "robots.txt", "auth.md", "models.md", "pricing.md"} {
		if data, err := fs.ReadFile(buildFS, "web/dist/global-discovery/"+name); err == nil {
			documents["/"+name] = data
		}
	}
	return func(c *gin.Context) {
		if !isGlobalSiteRequest(c) || (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		switch path {
		case "/openapi.json", "/openapi.yaml", "/llms.txt", "/llms-full.txt", "/sitemap.xml", "/robots.txt", "/auth.md", "/models.md", "/pricing.md":
		default:
			c.Next()
			return
		}
		data, ok := documents[path]
		if !ok {
			c.Status(http.StatusNotFound)
			c.Abort()
			return
		}
		contentType, _ := publicDiscoveryStaticContentType(path)
		c.Header("Cache-Control", "public, max-age=300, must-revalidate")
		c.Header("Content-Language", "en")
		c.Header("X-Content-Type-Options", "nosniff")
		if c.Request.Method == http.MethodHead {
			c.Header("Content-Type", contentType)
			c.Status(http.StatusOK)
		} else {
			c.Data(http.StatusOK, contentType, data)
		}
		c.Abort()
	}
}

// These were domestic artifacts accidentally reachable on the global host.
// No equivalent global answer collection or old client-install Skill is offered.
func globalLegacyDiscoveryRetirementMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isGlobalSiteRequest(c) || (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		retired := path == "/answers" || path == "/answers.md" || path == "/answers.json" ||
			path == "/api/public/answers" || path == "/.well-known/agent-skills" || path == "/agent-answers.md" || path == "/groups.md" || path == "/model-prices-sitemap.xml" ||
			strings.HasPrefix(path, "/answers/") || strings.HasPrefix(path, "/api/public/answers/") || strings.HasPrefix(path, "/.well-known/agent-skills/")
		if !retired {
			c.Next()
			return
		}
		c.Header("Cache-Control", "public, max-age=300, must-revalidate")
		c.Header("X-Robots-Tag", "noindex, follow")
		serveRetirementDocument(c, http.StatusGone, "text/plain; charset=utf-8", "This legacy discovery document is no longer available. Current documentation: https://global.beefapi.com/docs\nCurrent USD pricing: https://global.beefapi.com/pricing.usd.json\n")
	}
}
