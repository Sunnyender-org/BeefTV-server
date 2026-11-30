package middleware

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMigrationReadOnlyDefaultOff(t *testing.T) {
	router := newMigrationReadOnlyTestRouter(t, "")

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), "ok")
}

func TestMigrationReadOnlyBlocksRelayWrites(t *testing.T) {
	router := newMigrationReadOnlyTestRouter(t, "true")
	t.Setenv("MIGRATION_READ_ONLY_RETRY_AFTER", "45")

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	request.Header.Set("Origin", "https://client.example")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Equal(t, "45", recorder.Header().Get("Retry-After"))
	require.Equal(t, "true", recorder.Header().Get("X-BeefAPI-Migration-Read-Only"))
	require.Equal(t, "https://client.example", recorder.Header().Get("Access-Control-Allow-Origin"))
	require.Contains(t, recorder.Body.String(), `"type":"migration_read_only"`)
	require.Contains(t, recorder.Body.String(), `"code":"migration_read_only"`)
	require.Contains(t, recorder.Body.String(), "BeefAPI is temporarily read-only")

	beeftvRec := httptest.NewRecorder()
	beeftvReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", nil)
	router.ServeHTTP(beeftvRec, beeftvReq)
	require.Equal(t, http.StatusServiceUnavailable, beeftvRec.Code)
	require.Contains(t, beeftvRec.Body.String(), "BeefTV is temporarily read-only")
	require.NotContains(t, beeftvRec.Body.String(), "BeefAPI")

	// Proxied BeefTV requests with SiteContext mounted before MigrationReadOnly
	// must resolve BeefTV branding before emitting the 503 message.
	const proxySecret = "0123456789abcdef0123456789abcdef"
	t.Setenv("BEEFTV_PROXY_SECRET", proxySecret)
	siteRouter := gin.New()
	siteRouter.Use(SiteContext(), MigrationReadOnly())
	siteRouter.POST("/v1/chat/completions", migrationReadOnlyOK)
	proxiedRec := httptest.NewRecorder()
	proxiedReq := httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/chat/completions", nil)
	proxiedReq.Header.Set("X-BeefTV-Proxy-Token", proxySecret)
	siteRouter.ServeHTTP(proxiedRec, proxiedReq)
	require.Equal(t, http.StatusServiceUnavailable, proxiedRec.Code)
	require.Contains(t, proxiedRec.Body.String(), "BeefTV is temporarily read-only")
	require.NotContains(t, proxiedRec.Body.String(), "BeefAPI")
}

func TestMigrationReadOnlyBlocksAPIWritesAndSideEffectGET(t *testing.T) {
	router := newMigrationReadOnlyTestRouter(t, "true")

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/user/login"},
		{http.MethodPut, "/api/user/setting"},
		{http.MethodPost, "/mcp"},
		{http.MethodGet, "/api/verification"},
		{http.MethodGet, "/api/user/logout"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(tc.method, tc.path, nil)
			router.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			require.Contains(t, recorder.Body.String(), `"success":false`)
			require.Contains(t, recorder.Body.String(), `"code":"migration_read_only"`)
		})
	}
}

func TestMigrationReadOnlyAllowsSafeReadsAndStatic(t *testing.T) {
	router := newMigrationReadOnlyTestRouter(t, "true")

	for _, path := range []string{
		"/api/status",
		"/api/pricing",
		"/api/public/pricing",
		"/api/models",
		"/v1/models",
		"/v1beta/models",
		"/assets/app.js",
		"/",
	} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, path, nil)
			router.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			require.Contains(t, recorder.Body.String(), "ok")
		})
	}
}

func TestMigrationReadOnlySentinelFileCanToggleWithoutRestart(t *testing.T) {
	flagPath := filepath.Join(t.TempDir(), "migration-read-only.enabled")
	router := newMigrationReadOnlyTestRouter(t, "")
	t.Setenv("MIGRATION_READ_ONLY_FILE", flagPath)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/user/login", nil))
	require.Equal(t, http.StatusOK, recorder.Code)

	require.NoError(t, os.WriteFile(flagPath, []byte("enabled\n"), 0o600))
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/user/login", nil))
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)

	require.NoError(t, os.Remove(flagPath))
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/user/login", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestMigrationReadOnlyIgnoresRelativeSentinelPath(t *testing.T) {
	router := newMigrationReadOnlyTestRouter(t, "")
	t.Setenv("MIGRATION_READ_ONLY_FILE", "relative-read-only.flag")

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/user/login", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
}

func TestMigrationReadOnlyFlagPathRequiresAbsolutePath(t *testing.T) {
	path, ok := migrationReadOnlyFlagPath(" /tmp/migration-read-only.enabled ")
	require.True(t, ok)
	require.Equal(t, "/tmp/migration-read-only.enabled", path)

	_, ok = migrationReadOnlyFlagPath("relative.flag")
	require.False(t, ok)
}

func TestMigrationReadOnlyAllowsOptionsPreflight(t *testing.T) {
	router := newMigrationReadOnlyTestRouter(t, "true")

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodOptions, "/v1/chat/completions", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusNoContent, recorder.Code)
}

func newMigrationReadOnlyTestRouter(t *testing.T, enabled string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("MIGRATION_READ_ONLY", enabled)
	if strings.TrimSpace(os.Getenv("MIGRATION_READ_ONLY_FILE")) == "" {
		t.Setenv("MIGRATION_READ_ONLY_FILE", filepath.Join(t.TempDir(), "missing-flag"))
	}
	router := gin.New()
	router.Use(MigrationReadOnly())
	router.GET("/api/status", migrationReadOnlyOK)
	router.GET("/api/pricing", migrationReadOnlyOK)
	router.GET("/api/public/pricing", migrationReadOnlyOK)
	router.GET("/api/models", migrationReadOnlyOK)
	router.GET("/v1/models", migrationReadOnlyOK)
	router.GET("/v1beta/models", migrationReadOnlyOK)
	router.GET("/assets/app.js", migrationReadOnlyOK)
	router.GET("/", migrationReadOnlyOK)
	router.GET("/api/verification", migrationReadOnlyOK)
	router.GET("/api/user/logout", migrationReadOnlyOK)
	router.POST("/api/user/login", migrationReadOnlyOK)
	router.PUT("/api/user/setting", migrationReadOnlyOK)
	router.POST("/v1/chat/completions", migrationReadOnlyOK)
	router.POST("/mcp", migrationReadOnlyOK)
	router.OPTIONS("/v1/chat/completions", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	return router
}

func migrationReadOnlyOK(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
