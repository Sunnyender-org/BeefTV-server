package router

import (
	"html"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
)

func SetWebRouter(router *gin.Engine, buildFS fs.FS, indexPage []byte) {
	markdownPage, err := fs.ReadFile(buildFS, "web/dist/llms-full.txt")
	if err != nil {
		markdownPage = []byte("# BeefAPI\n\nSee https://beefapi.com/llms.txt for the canonical public Agent briefing.\n")
	}
	router.Use(gzip.Gzip(gzip.DefaultCompression))
	router.Use(enterpriseDocsRedirectMiddleware())
	router.Use(globalDocsRedirectMiddleware())
	router.Use(englishPublicPagesMiddleware())
	router.Use(globalDiscoveryMiddleware(buildFS))
	router.Use(agentDiscoveryMiddleware(markdownPage))
	router.Use(agentReadableCanonicalHTMLMiddleware())
	// Do not install GlobalWebRateLimit here. A browser navigation fans out to
	// versioned assets, and sharing one application IP bucket makes normal SPA
	// loads (especially behind CGNAT) rate-limit themselves. Ingress owns the
	// coarse Web burst guard; API and sensitive actions keep their own limiters.
	router.Use(middleware.Cache())
	router.Use(publicDiscoveryHeadersMiddleware())
	homeIndex := indexPage
	if homeBody, err := fs.ReadFile(buildFS, "web/dist/global-home.html"); err == nil {
		homePage := strings.Replace(string(indexPage), `<noscript>You need to enable JavaScript to run this app.</noscript>`, "", 1)
		homeIndex = []byte(strings.Replace(homePage, `<div id="root"></div>`, `<div id="root">`+string(homeBody)+`</div>`, 1))
	}
	router.Use(globalAppShellMiddleware(homeIndex))
	webFileSystem := common.EmbedFolder(buildFS, "web/dist")
	if archiveDir := strings.TrimSpace(os.Getenv("WEB_ASSET_ARCHIVE_DIR")); archiveDir != "" {
		if err := common.SyncAssetArchive(buildFS, "web/dist/assets", archiveDir); err != nil {
			common.SysError("failed to sync Web asset archive: " + err.Error())
		}
		webFileSystem = common.WithAssetArchive(webFileSystem, archiveDir)
	}
	router.Use(static.Serve("/", webFileSystem))
	router.NoRoute(webFallbackHandler(indexPage))
}

func agentReadableCanonicalHTMLMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if isGlobalSiteRequest(c) || service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketEnterprise {
			c.Next()
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		const prefix = "/docs/onboarding/"
		if strings.HasPrefix(path, prefix) {
			slug := strings.Trim(strings.TrimPrefix(path, prefix), "/")
			if slug != "" && !strings.Contains(slug, "/") && !strings.Contains(slug, ".") && controller.IsDynamicPublicModelPriceAnswerSlug(slug) {
				if controller.ServePublicAnswerCanonicalHTML(c, slug) {
					c.Abort()
					return
				}
			}
		}
		if !isAgentReadableClient(c.Request.UserAgent()) {
			c.Next()
			return
		}
		switch path {
		case "/":
			controller.ServePublicHomeCanonicalHTML(c)
			c.Abort()
			return
		case "/pricing", "/pricing/":
			controller.ServePublicPricingCanonicalHTML(c)
			c.Abort()
			return
		}
		if !strings.HasPrefix(path, prefix) {
			c.Next()
			return
		}
		slug := strings.Trim(strings.TrimPrefix(path, prefix), "/")
		if slug == "" || strings.Contains(slug, "/") || strings.Contains(slug, ".") {
			c.Next()
			return
		}
		if controller.ServePublicAnswerCanonicalHTML(c, slug) {
			c.Abort()
			return
		}
		c.Next()
	}
}

func isAgentReadableClient(userAgent string) bool {
	value := strings.ToLower(strings.TrimSpace(userAgent))
	if value == "" {
		return true
	}
	markers := []string{
		"bot", "crawler", "spider", "slurp", "chatgpt-user", "claude-user",
		"perplexity-user", "google-extended", "curl/", "wget/", "httpie/",
		"python-requests", "python-httpx", "go-http-client", "node-fetch", "axios/",
	}
	for _, marker := range markers {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return !strings.Contains(value, "mozilla/")
}

func publicDiscoveryHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		contentType, ok := publicDiscoveryStaticContentType(c.Request.URL.Path)
		if !ok {
			c.Next()
			return
		}

		c.Header("Cache-Control", "public, max-age=300, must-revalidate")
		c.Header("Content-Type", contentType)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}

func publicDiscoveryStaticContentType(requestPath string) (string, bool) {
	if !isPublicDiscoveryStaticPath(requestPath) {
		return "", false
	}
	switch {
	case strings.HasSuffix(requestPath, ".md"):
		return "text/markdown; charset=utf-8", true
	case strings.HasSuffix(requestPath, ".txt"):
		return "text/plain; charset=utf-8", true
	case strings.HasSuffix(requestPath, ".json"):
		return "application/json; charset=utf-8", true
	case strings.HasSuffix(requestPath, ".yaml"):
		return "application/yaml; charset=utf-8", true
	case strings.HasSuffix(requestPath, ".xml"):
		return "application/xml; charset=utf-8", true
	default:
		return "", false
	}
}

func isPublicDiscoveryStaticPath(requestPath string) bool {
	if strings.HasPrefix(requestPath, "/docs/onboarding/") || strings.HasPrefix(requestPath, "/.well-known/agent-skills/") {
		return true
	}
	switch requestPath {
	case "/auth.md", "/llms.txt", "/llms-full.txt", "/openapi.json", "/openapi.yaml", "/pricing.json", "/pricing.md", "/models.md", "/groups.md", "/agent-answers.md", "/sitemap.xml", "/robots.txt", "/.well-known/ai-plugin.json":
		return true
	default:
		return false
	}
}

func agentDiscoveryMiddleware(markdownPage []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Path != "/" {
			c.Next()
			return
		}
		if isGlobalSiteRequest(c) {
			c.Header("Content-Signal", "search=yes, ai-input=yes, ai-train=no")
			c.Header("Link", `<https://global.beefapi.com/>; rel="canonical"`)
			c.Next()
			return
		}

		if c.Writer.Header().Get("X-Robots-Tag") == "noindex, follow" {
			c.Header("Content-Signal", "search=no, ai-input=no, ai-train=no")
			c.Next()
			return
		}

		c.Header("Content-Signal", "search=yes, ai-input=yes, ai-train=no")
		c.Header("Link", strings.Join([]string{
			`</.well-known/api-catalog>; rel="api-catalog"; type="application/linkset+json"`,
			`</openapi.json>; rel="service-desc"; type="application/json"`,
			`</llms.txt>; rel="alternate"; type="text/plain"`,
			`</pricing.json>; rel="service-meta"; type="application/json"`,
			`</.well-known/mcp/server-card.json>; rel="service-meta"; type="application/json"`,
		}, ", "))
		c.Writer.Header().Add("Vary", "Accept")

		if acceptsMarkdown(c.GetHeader("Accept")) {
			c.Data(http.StatusOK, "text/markdown; charset=utf-8", markdownPage)
			c.Abort()
			return
		}
		c.Next()
	}
}

func acceptsMarkdown(accept string) bool {
	markdownQuality, markdownSpecificity := acceptedMediaQuality(accept, "text", "markdown")
	if markdownSpecificity != 2 || markdownQuality <= 0 {
		return false
	}
	htmlQuality, _ := acceptedMediaQuality(accept, "text", "html")
	return markdownQuality >= htmlQuality
}

func acceptedMediaQuality(accept string, targetType string, targetSubtype string) (float64, int) {
	bestQuality := 0.0
	bestSpecificity := -1
	for _, value := range strings.Split(accept, ",") {
		mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		parts := strings.SplitN(strings.ToLower(mediaType), "/", 2)
		if len(parts) != 2 || (parts[0] != "*" && parts[0] != targetType) || (parts[1] != "*" && parts[1] != targetSubtype) {
			continue
		}
		quality := 1.0
		if rawQuality, ok := params["q"]; ok {
			quality, err = strconv.ParseFloat(rawQuality, 64)
			if err != nil || quality < 0 || quality > 1 {
				continue
			}
		}
		specificity := 0
		if parts[0] != "*" {
			specificity++
		}
		if parts[1] != "*" {
			specificity++
		}
		if specificity > bestSpecificity {
			bestQuality = quality
			bestSpecificity = specificity
		}
	}
	return bestQuality, bestSpecificity
}

func webFallbackHandler(indexPage []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(middleware.RouteTagKey, "web")
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/v1") || strings.HasPrefix(path, "/api") || strings.HasPrefix(path, "/assets") {
			controller.RelayNotFound(c)
			return
		}
		if isPublicDiscoveryDocumentPath(path) {
			c.JSON(http.StatusNotFound, gin.H{"error": "public discovery document not found"})
			return
		}
		if isGlobalSiteRequest(c) {
			serveGlobalAppShell(c, indexPage)
			return
		}
		if service.ResolveSiteContext(c.Request.Host).Brand == "beeftv" {
			page := injectGlobalAppMetadata(string(indexPage), "BeefTV", "BeefTV，图片与视频创作工作台。")
			page = strings.ReplaceAll(page, `href="/logo.png"`, `href="/beeftv/favicon.svg"`)
			c.Header("Cache-Control", "private, no-store")
			c.Header("X-Robots-Tag", "noindex, follow")
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(page))
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexPage)
	}
}

func isGlobalSiteRequest(c *gin.Context) bool {
	return service.ResolveSiteContext(c.Request.Host).SiteVariant == "global"
}

func globalAppShellMiddleware(indexPage []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Path != "/" || !isGlobalSiteRequest(c) {
			c.Next()
			return
		}
		serveGlobalAppShell(c, indexPage)
		c.Abort()
	}
}

func serveGlobalAppShell(c *gin.Context, indexPage []byte) {
	page := strings.Replace(string(indexPage), `<html lang="zh">`, `<html lang="en">`, 1)
	page = strings.Replace(page, `<html lang="zh-CN">`, `<html lang="en">`, 1)
	isBeefTV := service.ResolveSiteContext(c.Request.Host).Brand == "beeftv"
	title, description := globalAppShellTitle, globalAppShellDescription
	if isBeefTV {
		title = "BeefTV"
		description = "AI filmmaking & short-drama creation workspace."
		page = strings.ReplaceAll(page, `href="/logo.png"`, `href="/account-ui/beeftv/favicon.svg"`)
	} else if normalizeEnglishPublicPath(c.Request.URL.Path) == "/status" {
		title = "Status | BeefAPI"
		description = "Model-route observations on BeefAPI. Open the page to load current status."
		page = strings.Replace(page, `<div id="root"></div>`, `<div id="root"><main><h1>Model availability</h1><p>Open this page with JavaScript enabled to load current route observations and hourly history. No current status is included in this initial response.</p><p>For request failures, read the <a href="/docs/errors">error guide</a> or contact <a href="mailto:support@beefapi.com">support</a>.</p></main></div>`, 1)
	}
	page = injectGlobalAppMetadata(page, title, description)
	if !isBeefTV {
		page = injectEnglishShareMeta(page, title, description, englishPublicCanonicalURL(c.Request.URL.Path))
	}
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Language", "en")
	status := http.StatusOK
	if !isGlobalAppRoute(c.Request.URL.Path) {
		// The app still renders its not-found view; the status keeps crawlers from indexing it.
		status = http.StatusNotFound
		c.Header("X-Robots-Tag", "noindex, follow")
		page = strings.Replace(page, "</head>", `<meta name="robots" content="noindex, follow">`+"\n</head>", 1)
	} else if isGlobalAppAccountPath(c.Request.URL.Path) {
		c.Header("X-Robots-Tag", "noindex, follow")
		c.Header("Link", `<`+englishPublicCanonicalURL(c.Request.URL.Path)+`>; rel="canonical"`)
		page = strings.Replace(page, "</head>", `<meta name="robots" content="noindex, follow">`+"\n</head>", 1)
	} else {
		canonical := englishPublicCanonicalURL(c.Request.URL.Path)
		c.Header("Link", `<`+canonical+`>; rel="canonical"`)
		page = strings.Replace(page, "</head>", `<link rel="canonical" href="`+html.EscapeString(canonical)+`">`+"\n</head>", 1)
	}
	c.Data(status, "text/html; charset=utf-8", []byte(page))
}

// globalAppRoutes mirrors the routes in web/src/App.jsx. Keep them in lockstep:
// a route missing here still renders, but answers 404 to crawlers.
var globalAppRoutes = map[string]bool{
	"/": true, "/status": true, "/pricing": true, "/about": true, "/download": true,
	"/login": true, "/register": true, "/reset": true, "/user/reset": true,
	"/setup": true, "/forbidden": true, "/desktop-auth": true,
	"/user-agreement": true, "/privacy-policy": true,
	"/chat2link": true, "/chat-v2": true, "/chat1": true,
	"/mockup/a": true, "/mockup/b": true, "/mockup/c": true,
}

var globalAppRoutePrefixes = []string{"/console", "/oauth", "/chat", "/docs/onboarding"}

func isGlobalAppRoute(path string) bool {
	normalized := normalizeEnglishPublicPath(path)
	if globalAppRoutes[normalized] {
		return true
	}
	for _, prefix := range globalAppRoutePrefixes {
		if normalized == prefix || strings.HasPrefix(normalized, prefix+"/") {
			return true
		}
	}
	return false
}

func isGlobalAppAccountPath(path string) bool {
	normalized := normalizeEnglishPublicPath(path)
	return normalized == "/login" || normalized == "/register" || normalized == "/console" || strings.HasPrefix(normalized, "/console/")
}

func isPublicDiscoveryDocumentPath(path string) bool {
	if strings.HasPrefix(path, "/.well-known/") {
		return true
	}
	switch path {
	case "/auth.md", "/llms.txt", "/llms-full.txt", "/openapi.json", "/openapi.yaml", "/pricing.json", "/pricing.md", "/models.md", "/groups.md", "/agent-answers.md", "/sitemap.xml", "/robots.txt":
		return true
	default:
		return false
	}
}
