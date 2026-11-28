package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGlobalDiscoveryHostIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	files := fstest.MapFS{}
	for _, name := range []string{"openapi.json", "openapi.yaml", "llms.txt", "llms-full.txt", "sitemap.xml", "robots.txt", "auth.md", "models.md", "pricing.md"} {
		files["web/dist/global-discovery/"+name] = &fstest.MapFile{Data: []byte("global " + name)}
		files["web/dist/"+name] = &fstest.MapFile{Data: []byte("domestic " + name)}
	}
	engine := gin.New()
	SetWebRouter(engine, files, []byte("app"))
	for _, host := range []string{"global.beefapi.com", "global.localhost", "beefapi.com"} {
		for _, path := range []string{"/openapi.json", "/openapi.yaml", "/llms.txt", "/llms-full.txt", "/sitemap.xml", "/robots.txt", "/auth.md", "/models.md", "/pricing.md"} {
			t.Run(host+path, func(t *testing.T) {
				response := serveGlobalDocs(t, engine, host, path)
				require.Equal(t, http.StatusOK, response.code)
				if host == "beefapi.com" {
					require.Equal(t, "domestic "+path[1:], response.body)
				} else {
					require.Equal(t, "global "+path[1:], response.body)
				}
			})
		}
	}
	request := httptest.NewRequest(http.MethodHead, "/openapi.json", nil)
	request.Host = "global.beefapi.com"
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Empty(t, recorder.Body.String())
	require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	require.Equal(t, "en", recorder.Header().Get("Content-Language"))
}

func TestMissingGlobalDiscoveryNeverServesDomestic(t *testing.T) {
	engine := newGlobalDocsEngine(t, fstest.MapFS{"web/dist/openapi.json": {Data: []byte("domestic")}})
	result := serveGlobalDocs(t, engine, "global.beefapi.com", "/openapi.json")
	require.Equal(t, http.StatusNotFound, result.code)
	require.NotContains(t, result.body, "domestic")
}

func newGlobalDocsEngine(t *testing.T, files fstest.MapFS) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetWebRouter(engine, files, []byte("<html>app</html>"))
	return engine
}

type globalDocsResponse struct {
	code int
	body string
}

func serveGlobalDocs(t *testing.T, engine *gin.Engine, host, path string) globalDocsResponse {
	t.Helper()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Host = host
	request.Header.Set("User-Agent", "Mozilla/5.0")
	engine.ServeHTTP(response, request)
	return globalDocsResponse{code: response.Code, body: response.Body.String()}
}

func TestGlobalLegacyArtifactsCannotFallThroughToDomestic(t *testing.T) {
	engine := gin.New()
	engine.Use(globalLegacyDiscoveryRetirementMiddleware())
	SetPublicDiscoveryRouter(engine)
	SetWebRouter(engine, fstest.MapFS{"web/dist/groups.md": {Data: []byte("domestic groups")}}, []byte("app"))
	for _, path := range []string{"/answers", "/answers?format=json", "/answers/what-is-beefapi.json", "/api/public/answers", "/api/public/answers/what-is-beefapi", "/model-prices-sitemap.xml", "/agent-answers.md", "/groups.md", "/.well-known/agent-skills/index.json", "/.well-known/agent-skills/client/SKILL.md"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			req := httptest.NewRequest(method, path, nil)
			req.Host = "global.beefapi.com"
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			require.Equal(t, 410, out.Code, path)
			require.NotContains(t, out.Body.String(), "https://beefapi.com")
			if method == http.MethodHead {
				require.Empty(t, out.Body.String())
			}
		}
	}
	// Domestic retained docs and unknown self-hosted installations are not retired by this global policy.
	for _, host := range []string{"beefapi.com", "example.test"} {
		req := httptest.NewRequest(http.MethodGet, "/groups.md", nil)
		req.Host = host
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, 200, out.Code)
		require.Contains(t, out.Body.String(), "domestic groups")
	}
}
