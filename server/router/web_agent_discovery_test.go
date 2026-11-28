package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHomepageAdvertisesAgentDiscoveryAndNegotiatesMarkdown(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(agentDiscoveryMiddleware([]byte("# BeefAPI\n\nAgent-readable homepage.\n")))
	engine.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte("<h1>BeefAPI</h1>"))
	})

	normal := httptest.NewRecorder()
	engine.ServeHTTP(normal, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, normal.Code)
	require.Contains(t, normal.Header().Get("Link"), `</.well-known/api-catalog>; rel="api-catalog"`)
	require.Contains(t, normal.Header().Get("Link"), `</.well-known/mcp/server-card.json>`)
	require.Equal(t, "search=yes, ai-input=yes, ai-train=no", normal.Header().Get("Content-Signal"))
	require.Contains(t, normal.Body.String(), "<h1>BeefAPI</h1>")

	markdown := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Accept", "text/markdown, text/html;q=0.8")
	engine.ServeHTTP(markdown, request)
	require.Equal(t, http.StatusOK, markdown.Code)
	require.Equal(t, "text/markdown; charset=utf-8", markdown.Header().Get("Content-Type"))
	require.Contains(t, strings.Join(markdown.Header().Values("Vary"), ","), "Accept")
	require.Equal(t, "# BeefAPI\n\nAgent-readable homepage.\n", markdown.Body.String())

	rejectedMarkdown := httptest.NewRecorder()
	rejectedRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	rejectedRequest.Header.Set("Accept", "text/markdown;q=0, text/html")
	engine.ServeHTTP(rejectedMarkdown, rejectedRequest)
	require.Equal(t, "text/html; charset=utf-8", rejectedMarkdown.Header().Get("Content-Type"))
	require.Contains(t, rejectedMarkdown.Body.String(), "<h1>BeefAPI</h1>")

	preferredHTML := httptest.NewRecorder()
	preferredRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	preferredRequest.Header.Set("Accept", "text/html, text/markdown;q=0.1")
	engine.ServeHTTP(preferredHTML, preferredRequest)
	require.Equal(t, "text/html; charset=utf-8", preferredHTML.Header().Get("Content-Type"))

	invalidQuality := httptest.NewRecorder()
	invalidRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	invalidRequest.Header.Set("Accept", "text/markdown;q=2, text/html")
	engine.ServeHTTP(invalidQuality, invalidRequest)
	require.Equal(t, "text/html; charset=utf-8", invalidQuality.Header().Get("Content-Type"))
}

func TestCanonicalAnswerPagesServeHTMLToAgentsAndPreserveReactForBrowsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test")
	engine := gin.New()
	engine.Use(agentReadableCanonicalHTMLMiddleware())
	engine.GET("/docs/onboarding/:slug", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<div id="root">react-shell</div>`))
	})

	agent := httptest.NewRecorder()
	agentRequest := httptest.NewRequest(http.MethodGet, "/docs/onboarding/advanced-models", nil)
	agentRequest.Header.Set("User-Agent", "GEORankBot/1.0")
	agentRequest.Header.Set("X-BeefAPI-GEO-Smoke", "1")
	engine.ServeHTTP(agent, agentRequest)
	require.Equal(t, http.StatusOK, agent.Code)
	require.Contains(t, agent.Header().Get("Content-Type"), "text/html")
	require.Contains(t, agent.Body.String(), "<h1>BeefAPI 高级模型指南</h1>")
	require.Contains(t, agent.Body.String(), `rel="canonical" href="https://example.test/docs/onboarding/advanced-models"`)
	require.Contains(t, agent.Body.String(), `type="application/ld+json"`)
	require.NotContains(t, agent.Body.String(), "react-shell")

	browser := httptest.NewRecorder()
	browserRequest := httptest.NewRequest(http.MethodGet, "/docs/onboarding/advanced-models", nil)
	browserRequest.Header.Set("User-Agent", "Mozilla/5.0 AppleWebKit/537.36 Chrome/126.0 Safari/537.36")
	engine.ServeHTTP(browser, browserRequest)
	require.Equal(t, http.StatusOK, browser.Code)
	require.Contains(t, browser.Body.String(), "react-shell")

	unknown := httptest.NewRecorder()
	unknownRequest := httptest.NewRequest(http.MethodGet, "/docs/onboarding/not-a-public-answer", nil)
	unknownRequest.Header.Set("User-Agent", "OAI-SearchBot/1.0")
	engine.ServeHTTP(unknown, unknownRequest)
	require.Equal(t, http.StatusOK, unknown.Code)
	require.Contains(t, unknown.Body.String(), "react-shell")
}

func TestAgentReadableHomeAndPricingPreserveReactForBrowsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(agentReadableCanonicalHTMLMiddleware())
	engine.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<div id="root">home-react-shell</div>`))
	})
	engine.GET("/pricing", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<div id="root">pricing-react-shell</div>`))
	})

	for _, test := range []struct {
		path string
		body string
	}{
		{path: "/", body: "home-react-shell"},
		{path: "/pricing", body: "pricing-react-shell"},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		request.Header.Set("User-Agent", "Mozilla/5.0 AppleWebKit/537.36 Chrome/126.0 Safari/537.36")
		engine.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code)
		require.Contains(t, response.Body.String(), test.body)
	}
}

func TestHomepageMarkdownNegotiationPrecedesAgentHTML(t *testing.T) {
	gin.SetMode(gin.TestMode)
	markdownPage := []byte("# BeefAPI\n\nCanonical Agent briefing.\n")
	engine := gin.New()
	engine.Use(agentDiscoveryMiddleware(markdownPage))
	engine.Use(agentReadableCanonicalHTMLMiddleware())
	engine.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<div id="root">react-shell</div>`))
	})

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("User-Agent", "GEORankBot/1.0")
	request.Header.Set("Accept", "text/markdown, text/html;q=0.8")
	engine.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "text/markdown; charset=utf-8", response.Header().Get("Content-Type"))
	require.Equal(t, string(markdownPage), response.Body.String())
}

func TestGlobalHomepageDoesNotExposeDomesticAgentContent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(agentDiscoveryMiddleware([]byte("# Domestic Agent page\n")))
	engine.Use(agentReadableCanonicalHTMLMiddleware())
	engine.GET("/", func(c *gin.Context) {
		serveGlobalAppShell(c, []byte(`<!doctype html><html lang="zh-CN"><body>app-shell</body></html>`))
	})

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Host = "global.beefapi.com"
	request.Header.Set("User-Agent", "curl/8.7.1")
	request.Header.Set("Accept", "text/markdown, text/html;q=0.8")
	engine.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "en", response.Header().Get("Content-Language"))
	require.Equal(t, `<https://global.beefapi.com/>; rel="canonical"`, response.Header().Get("Link"))
	require.Contains(t, response.Body.String(), `<html lang="en">`)
	require.Contains(t, response.Body.String(), "app-shell")
	require.NotContains(t, response.Body.String(), "Domestic Agent page")
	require.NotContains(t, response.Body.String(), "beefapi.com/llms")
}

func TestGlobalClientRouteUsesEnglishAppShell(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.NoRoute(webFallbackHandler([]byte(`<!doctype html><html lang="zh"><body>app-shell</body></html>`)))

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/login", nil)
	request.Host = "global.localhost:3000"
	engine.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "en", response.Header().Get("Content-Language"))
	require.Contains(t, response.Body.String(), `<html lang="en">`)
}

func TestGlobalAppShellMiddlewarePreservesDomesticHomepage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(globalAppShellMiddleware([]byte(`<!doctype html><html lang="zh"><body>global-shell</body></html>`)))
	engine.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte("domestic-home"))
	})

	domestic := httptest.NewRecorder()
	domesticRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	domesticRequest.Host = "beefapi.com"
	engine.ServeHTTP(domestic, domesticRequest)
	require.Equal(t, http.StatusOK, domestic.Code)
	require.Equal(t, "domestic-home", domestic.Body.String())

	global := httptest.NewRecorder()
	globalRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	globalRequest.Host = "global.beefapi.com"
	engine.ServeHTTP(global, globalRequest)
	require.Equal(t, http.StatusOK, global.Code)
	require.Contains(t, global.Body.String(), "global-shell")
	require.NotContains(t, global.Body.String(), "domestic-home")
}

func TestAgentReadableClientDetection(t *testing.T) {
	tests := map[string]bool{
		"":               true,
		"GEORankBot/1.0": true,
		"Mozilla/5.0 (compatible; OAI-SearchBot/1.0)": true,
		"curl/8.7.1":           true,
		"python-requests/2.32": true,
		"Mozilla/5.0 AppleWebKit/537.36 Chrome/126.0 Safari": false,
		"Mozilla/5.0 Version/17.5 Safari/605.1.15":           false,
	}
	for userAgent, expected := range tests {
		require.Equal(t, expected, isAgentReadableClient(userAgent), userAgent)
	}
}

func TestWebFallbackReturnsReal404ForMissingProtocolDocuments(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.NoRoute(webFallbackHandler([]byte("<html>app</html>")))

	missingProtocol := httptest.NewRecorder()
	engine.ServeHTTP(missingProtocol, httptest.NewRequest(http.MethodGet, "/.well-known/not-published.json", nil))
	require.Equal(t, http.StatusNotFound, missingProtocol.Code)
	require.Equal(t, "application/json; charset=utf-8", missingProtocol.Header().Get("Content-Type"))
	require.NotContains(t, missingProtocol.Body.String(), "<html>app</html>")

	clientRoute := httptest.NewRecorder()
	engine.ServeHTTP(clientRoute, httptest.NewRequest(http.MethodGet, "/console", nil))
	require.Equal(t, http.StatusOK, clientRoute.Code)
	require.Contains(t, clientRoute.Body.String(), "<html>app</html>")
}

func TestPublicDiscoveryDocumentsUseExplicitTypesAndShortCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.Cache())
	engine.Use(publicDiscoveryHeadersMiddleware())
	engine.GET("/auth.md", func(c *gin.Context) {
		c.Data(http.StatusOK, "", []byte("# Authentication\n"))
	})
	engine.GET("/robots.txt", func(c *gin.Context) {
		c.Data(http.StatusOK, "", []byte("User-agent: *\n"))
	})
	engine.GET("/assets/app.js", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/javascript", []byte("export {};"))
	})

	auth := httptest.NewRecorder()
	engine.ServeHTTP(auth, httptest.NewRequest(http.MethodGet, "/auth.md", nil))
	require.Equal(t, "text/markdown; charset=utf-8", auth.Header().Get("Content-Type"))
	require.Equal(t, "public, max-age=300, must-revalidate", auth.Header().Get("Cache-Control"))
	require.Equal(t, "nosniff", auth.Header().Get("X-Content-Type-Options"))

	robots := httptest.NewRecorder()
	engine.ServeHTTP(robots, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	require.Equal(t, "text/plain; charset=utf-8", robots.Header().Get("Content-Type"))
	require.Equal(t, "public, max-age=300, must-revalidate", robots.Header().Get("Cache-Control"))

	asset := httptest.NewRecorder()
	engine.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	require.Equal(t, "max-age=604800", asset.Header().Get("Cache-Control"))
}
