package router

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestGlobalDocsRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(globalDocsRedirectMiddleware())
	r.NoRoute(func(c *gin.Context) { c.Status(204) })
	for _, tc := range []struct{ host, path, method, target string }{
		{"global.beefapi.com", "/docs", "GET", "/docs"},
		{"global.beefapi.com", "/docs/videos?source=old", "GET", "/docs/videos?source=old"},
		{"global.beefapi.com", "/console/docs/images", "HEAD", "/docs/images"},
		{"global.beefapi.com", "/docs/unknown", "GET", "/docs/unknown"},
		{"beefapi.com", "/docs/onboarding", "GET", ""},
		{"global.beefapi.com", "/openapi.json", "GET", ""},
		{"global.beefapi.com", "/v1/videos", "POST", ""},
		{"global.beefapi.com", "/docs/videos", "POST", ""},
	} {
		req := httptest.NewRequest(tc.method, "https://"+tc.host+tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if tc.target == "" {
			if w.Code != 204 {
				t.Errorf("%s %s: %d", tc.host, tc.path, w.Code)
			}
			continue
		}
		if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "https://docs.global.beefapi.com"+tc.target {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestGlobalDocsRedirectInProductionRouter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetWebRouter(r, fstest.MapFS{}, []byte("<html>app</html>"))
	for _, host := range []string{"global.beefapi.com", "global.localhost:3000", "GLOBAL.LOCALHOST.:5173"} {
		for _, method := range []string{"GET", "HEAD"} {
			for _, path := range []string{"/docs", "/docs/quickstart", "/docs/", "/console/docs", "/console/docs/videos?source=legacy&value=a%2Fb"} {
				t.Run(host+method+path, func(t *testing.T) {
					req := httptest.NewRequest(method, "http://"+host+path, nil)
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					origin, status := "https://docs.global.beefapi.com", 308
					if host != "global.beefapi.com" {
						origin, status = "http://localhost:35407", 302
					}
					target := origin + strings.TrimRight(strings.TrimPrefix(strings.SplitN(path, "?", 2)[0], "/console"), "/")
					if req.URL.RawQuery != "" {
						target += "?" + req.URL.RawQuery
					}
					if w.Code != status || w.Header().Get("Location") != target {
						t.Fatalf("got %d %q; want %d %q", w.Code, w.Header().Get("Location"), status, target)
					}
					if status == 302 && w.Header().Get("Cache-Control") != "no-store" {
						t.Fatal("local redirects must not be cached")
					}
				})
			}
		}
	}
}
