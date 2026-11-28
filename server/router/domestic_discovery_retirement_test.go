package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/QuantumNous/new-api/controller"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDomesticRetirementPreservesLegacyUseAndGlobalDiscovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(domesticDiscoveryRetirementMiddleware())
	engine.NoRoute(func(c *gin.Context) { c.String(http.StatusOK, "existing account content") })
	for _, host := range []string{"beefapi.com", "www.beefapi.com", "global.beefapi.com", "other.example"} {
		for _, path := range []string{"/", "/pricing", "/pricing.json", "/docs/onboarding/quickstart", "/answers/what-is-beefapi", "/api/public/pricing", "/console/topup", "/login", "/v1/models", "/api/user/self", "/assets/app.js"} {
			for _, ua := range []string{"Mozilla/5.0", "Googlebot"} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Host = host
				req.Header.Set("User-Agent", ua)
				out := httptest.NewRecorder()
				engine.ServeHTTP(out, req)
				require.Equal(t, 200, out.Code)
				require.Equal(t, "existing account content", out.Body.String())
				retired := (host == "beefapi.com" || host == "www.beefapi.com") && domesticAcquisitionDocument(path)
				if retired {
					require.Equal(t, "noindex, follow", out.Header().Get("X-Robots-Tag"))
				} else {
					require.Empty(t, out.Header().Get("X-Robots-Tag"))
				}
			}
		}
	}
}

func TestDomesticRetirementDocumentsAndNegotiation(t *testing.T) {
	engine := gin.New()
	engine.Use(domesticDiscoveryRetirementMiddleware())
	engine.NoRoute(func(c *gin.Context) { c.String(200, "old document") })
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, path := range []string{"/sitemap.xml", "/model-prices-sitemap.xml", "/answers", "/answers?format=json", "/answers?format=markdown", "/answers.json", "/answers.md", "/agent-answers.md", "/api/public/answers"} {
			req := httptest.NewRequest(method, path, nil)
			req.Host = "beefapi.com"
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			require.Equal(t, 410, out.Code)
			require.Empty(t, out.Header().Get("Location"))
			if method == http.MethodHead {
				require.Empty(t, out.Body.String())
			}
		}
	}
	for _, path := range []string{"/llms.txt", "/llms-full.txt", "/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beefapi.com"
		req.Header.Set("Accept", "text/markdown")
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, 200, out.Code)
		require.Contains(t, out.Body.String(), "https://global.beefapi.com/")
		require.Contains(t, out.Body.String(), "Domestic keys, balances,")
		require.NotContains(t, out.Body.String(), "old document")
	}
	req := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	req.Host = "beefapi.com"
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Contains(t, out.Body.String(), "Allow: /\n")
	require.Contains(t, out.Body.String(), "User-agent: GPTBot\nDisallow: /\n")
	require.NotContains(t, out.Body.String(), "Sitemap:")
	require.NotContains(t, out.Body.String(), "Disallow: /api/")
	require.NotContains(t, out.Body.String(), "User-agent: *\nDisallow: /\n")
	// Runtime execution is not a migration endpoint, regardless of method.
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req.Host = "beefapi.com"
	out = httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Equal(t, "old document", out.Body.String())
	require.Empty(t, out.Header().Get("X-Robots-Tag"))
}

func TestGlobalAPICatalogAdvertisesOnlyGlobalContracts(t *testing.T) {
	engine := gin.New()
	engine.GET("/.well-known/api-catalog", controller.GetPublicAPICatalog)
	req := httptest.NewRequest(http.MethodGet, "/.well-known/api-catalog", nil)
	req.Host = "global.beefapi.com"
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Equal(t, 200, out.Code)
	require.Contains(t, out.Body.String(), `"anchor":"https://global.beefapi.com"`)
	require.Contains(t, out.Body.String(), "https://global.beefapi.com/pricing.json")
	require.Contains(t, out.Body.String(), "https://global.beefapi.com/docs")
	require.NotContains(t, out.Body.String(), "https://beefapi.com")
	require.Contains(t, out.Body.String(), "https://global.beefapi.com/.well-known/mcp/server-card.json")
}

func TestDomesticRetirementCanonicalChainPreservesSignals(t *testing.T) {
	engine := gin.New()
	engine.Use(domesticDiscoveryRetirementMiddleware())
	SetPublicDiscoveryRouter(engine)
	SetWebRouter(engine, fstest.MapFS{"web/dist/llms-full.txt": {Data: []byte("# old promotional briefing")}}, []byte("<html>existing app</html>"))
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, path := range []string{"/", "/pricing", "/answers/what-is-beefapi", "/docs/onboarding/what-is-beefapi"} {
			for _, ua := range []string{"Googlebot", "Mozilla/5.0"} {
				req := httptest.NewRequest(method, path, nil)
				req.Host = "beefapi.com"
				req.Header.Set("User-Agent", ua)
				out := httptest.NewRecorder()
				engine.ServeHTTP(out, req)
				require.Contains(t, []int{200, 302}, out.Code, path)
				require.Equal(t, "noindex, follow", out.Header().Get("X-Robots-Tag"), path)
				require.Equal(t, "search=no, ai-input=no, ai-train=no", out.Header().Get("Content-Signal"), path)
			}
		}
	}
}

func TestDomesticRetirementCanonicalHTMLOmitsRetiredAnswerIndexes(t *testing.T) {
	engine := gin.New()
	engine.Use(domesticDiscoveryRetirementMiddleware())
	SetPublicDiscoveryRouter(engine)
	SetWebRouter(engine, fstest.MapFS{"web/dist/llms-full.txt": {Data: []byte("# old promotional briefing")}}, []byte("<html>existing app</html>"))

	for _, path := range []string{"/", "/pricing", "/docs/onboarding/advanced-models", "/docs/onboarding/what-is-beefapi"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beefapi.com"
		req.Header.Set("User-Agent", "Googlebot")
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, http.StatusOK, out.Code, path)
		require.Equal(t, "noindex, follow", out.Header().Get("X-Robots-Tag"), path)
		require.NotContains(t, out.Header().Get("Link"), "/answers.json", path)
		require.NotContains(t, out.Header().Get("Link"), "/answers.md", path)
		require.NotContains(t, out.Body.String(), "/answers.json", path)
		require.NotContains(t, out.Body.String(), "/answers.md", path)
	}

	req := httptest.NewRequest(http.MethodGet, "/docs/onboarding/what-is-beefapi", nil)
	req.Host = "beefapi.com"
	req.Header.Set("User-Agent", "Googlebot")
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Contains(t, out.Header().Get("Link"), "/answers/what-is-beefapi.md")
	require.Contains(t, out.Header().Get("Link"), "/answers/what-is-beefapi.json")
}
