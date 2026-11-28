package router

import (
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"strings"
)

// Only documentation routes move. API and discovery endpoints keep their API host.
func globalDocsRedirectMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isGlobalSiteRequest(c) || (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.Next()
			return
		}
		path := normalizeEnglishPublicPath(c.Request.URL.Path)
		if path == "/console/docs" || strings.HasPrefix(path, "/console/docs/") {
			path = strings.TrimPrefix(path, "/console")
		}
		if path != "/docs" && !strings.HasPrefix(path, "/docs/") {
			c.Next()
			return
		}
		origin, status := "https://docs.global.beefapi.com", http.StatusPermanentRedirect
		if service.ResolveSiteContext(c.Request.Host).EntryHost == "global.localhost" {
			origin, status = "http://localhost:35407", http.StatusFound
			c.Header("Cache-Control", "no-store")
		}
		target := origin + path
		if c.Request.URL.RawQuery != "" {
			target += "?" + c.Request.URL.RawQuery
		}
		c.Redirect(status, target)
		c.Abort()
	}
}
