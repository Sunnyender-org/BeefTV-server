package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWebNavigationAndStaticAssetsDoNotConsumeGlobalWebRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	originalEnabled := common.GlobalWebRateLimitEnable
	originalLimit := common.GlobalWebRateLimitNum
	originalDuration := common.GlobalWebRateLimitDuration
	originalRedisEnabled := common.RedisEnabled
	t.Cleanup(func() {
		common.GlobalWebRateLimitEnable = originalEnabled
		common.GlobalWebRateLimitNum = originalLimit
		common.GlobalWebRateLimitDuration = originalDuration
		common.RedisEnabled = originalRedisEnabled
	})

	// Preserve the production failure boundary: one browser behind one IP must
	// be able to complete more than 60 navigation/asset requests without the
	// legacy three-minute application bucket rejecting its own page load.
	common.GlobalWebRateLimitEnable = true
	common.GlobalWebRateLimitNum = 60
	common.GlobalWebRateLimitDuration = 180
	common.RedisEnabled = false

	buildFS := fstest.MapFS{
		"web/dist/llms-full.txt": {Data: []byte("# BeefAPI\n")},
		"web/dist/assets/app.js": {Data: []byte("export {};\n")},
	}
	engine := gin.New()
	SetWebRouter(engine, buildFS, []byte("<html>app</html>"))

	for requestNumber := 1; requestNumber <= 31; requestNumber++ {
		for _, requestPath := range []string{"/", "/assets/app.js"} {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, requestPath, nil)
			request.RemoteAddr = "203.0.113.88:43123"
			request.Header.Set("User-Agent", "Mozilla/5.0 AppleWebKit/537.36 Chrome/126.0 Safari/537.36")

			engine.ServeHTTP(response, request)

			require.Equalf(t, http.StatusOK, response.Code, "request %d to %s unexpectedly hit a Web IP bucket", requestNumber, requestPath)
			require.Empty(t, response.Header().Get("Retry-After"))
		}
	}
}

func TestWebRouterServesArchivedHashedAssetsAcrossReleases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	archiveDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(archiveDir, "old-release.js"),
		[]byte("export const release = 'old';\n"),
		0o644,
	))
	t.Setenv("WEB_ASSET_ARCHIVE_DIR", archiveDir)

	buildFS := fstest.MapFS{
		"web/dist/llms-full.txt":           {Data: []byte("# BeefAPI\n")},
		"web/dist/assets/current-build.js": {Data: []byte("export const release = 'current';\n")},
	}
	engine := gin.New()
	SetWebRouter(engine, buildFS, []byte("<html>app</html>"))

	for _, testCase := range []struct {
		path string
		body string
	}{
		{path: "/assets/current-build.js", body: "release = 'current'"},
		{path: "/assets/old-release.js", body: "release = 'old'"},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, testCase.path, nil)
		request.Header.Set("User-Agent", "Mozilla/5.0")
		engine.ServeHTTP(response, request)

		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), testCase.body)
		require.Contains(t, response.Header().Get("Content-Type"), "javascript")
	}

	missingResponse := httptest.NewRecorder()
	engine.ServeHTTP(
		missingResponse,
		httptest.NewRequest(http.MethodGet, "/assets/not-found.js", nil),
	)
	require.Equal(t, http.StatusNotFound, missingResponse.Code)
}
