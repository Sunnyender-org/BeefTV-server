package router

import (
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"strings"
)

func enterpriseDocsPath(raw string) string {
	path := raw
	if path == "/console/docs" || strings.HasPrefix(path, "/console/docs/") {
		path = strings.TrimPrefix(path, "/console")
	}
	if path != "/docs" && !strings.HasPrefix(path, "/docs/") {
		return ""
	}
	return path
}

func enterpriseDocsOrigin(host string) (string, int) {
	if service.ResolveSiteContext(host).EntryHost == "enterprise.localhost" {
		return "http://localhost:35408", http.StatusFound
	}
	return "https://docs.enterprise.beefapi.com", http.StatusPermanentRedirect
}

// Only documentation routes move. API and console stay on the enterprise host.
func enterpriseDocsRedirectMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if service.ResolveSiteContext(c.Request.Host).Market != service.SiteMarketEnterprise ||
			(c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.Next()
			return
		}
		path := enterpriseDocsPath(c.Request.URL.Path)
		if path == "" {
			c.Next()
			return
		}
		origin, status := enterpriseDocsOrigin(c.Request.Host)
		if service.ResolveSiteContext(c.Request.Host).Brand == "beeftv" {
			c.Header("Cache-Control", "no-store")
			c.Redirect(http.StatusFound, "/help")
			c.Abort()
			return
		}
		if status == http.StatusFound {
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
