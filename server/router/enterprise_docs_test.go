package router

import (
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEnterpriseDocsRedirect(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(enterpriseDocsRedirectMiddleware())
	r.NoRoute(func(c *gin.Context) { c.Status(204) })
	for _, tc := range []struct{ host, path, method, target string }{
		{"enterprise.beefapi.com", "/docs", "GET", "https://docs.enterprise.beefapi.com/docs"},
		{"enterprise.beefapi.com", "/docs/videos?source=home", "GET", "https://docs.enterprise.beefapi.com/docs/videos?source=home"},
		{"enterprise.beefapi.com", "/console/docs/quickstart", "HEAD", "https://docs.enterprise.beefapi.com/docs/quickstart"},
		{"enterprise.localhost:35181", "/docs/quickstart", "GET", "http://localhost:35408/docs/quickstart"},
		{"enterprise.localhost", "/console/docs/videos?source=legacy", "GET", "http://localhost:35408/docs/videos?source=legacy"},
		{"beefapi.com", "/docs/quickstart", "GET", ""},
		{"enterprise.beefapi.com", "/pricing", "GET", ""},
		{"enterprise.beefapi.com", "/v1/models", "GET", ""},
		{"enterprise.beefapi.com", "/docs/quickstart", "POST", ""},
	} {
		req := httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if tc.target == "" {
			require.Equal(t, 204, w.Code, tc.host+tc.path)
			continue
		}
		status := http.StatusPermanentRedirect
		if strings.HasPrefix(tc.target, "http://localhost:35408") {
			status = http.StatusFound
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
		require.Equal(t, status, w.Code, tc.host+tc.path)
		require.Equal(t, tc.target, w.Header().Get("Location"), tc.host+tc.path)
	}
}

func TestEnterpriseDocsRedirectInProductionRouter(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetWebRouter(r, fstest.MapFS{"web/dist/docs/legacy.html": &fstest.MapFile{Data: []byte("domestic legacy docs")}}, []byte("<html>enterprise app</html>"))
	for _, host := range []string{"enterprise.beefapi.com", "enterprise.localhost:35181"} {
		for _, path := range []string{"/docs", "/docs/", "/docs/quickstart", "/console/docs", "/console/docs/videos?source=home"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				req := httptest.NewRequest(method, "http://"+host+path, nil)
				req.Header.Set("User-Agent", "Mozilla/5.0")
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				origin, status := "https://docs.enterprise.beefapi.com", http.StatusPermanentRedirect
				if host != "enterprise.beefapi.com" {
					origin, status = "http://localhost:35408", http.StatusFound
				}
				target := origin + strings.TrimPrefix(strings.SplitN(path, "?", 2)[0], "/console")
				if req.URL.RawQuery != "" {
					target += "?" + req.URL.RawQuery
				}
				require.Equal(t, status, w.Code, host+path+method)
				require.Equal(t, target, w.Header().Get("Location"), host+path+method)
				require.NotContains(t, w.Body.String(), "domestic legacy docs")
				require.NotContains(t, w.Body.String(), "enterprise app")
			}
		}
	}
}
