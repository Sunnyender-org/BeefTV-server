package router

import (
	"embed"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestEnterpriseDocsFullRouterRedirects(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetRouter(r, embed.FS{}, []byte("<html>enterprise app</html>"))
	for _, path := range []string{"/docs", "/docs/", "/docs/quickstart", "/docs/videos", "/console/docs/quickstart"} {
		current, _ := url.Parse("http://enterprise.localhost:33120" + path)
		for hop := 0; ; hop++ {
			require.Less(t, hop, 3, "docs redirect chain must terminate: %s", path)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", current.String(), nil))
			require.GreaterOrEqual(t, w.Code, 300, path)
			require.Less(t, w.Code, 400, path)
			next, err := url.Parse(w.Header().Get("Location"))
			require.NoError(t, err, path)
			resolved := current.ResolveReference(next)
			if resolved.Host != current.Host {
				require.Equal(t, "localhost:35408", resolved.Host, path)
				require.True(t, strings.HasPrefix(resolved.Path, "/docs"), path)
				require.Equal(t, http.StatusFound, w.Code, path)
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"), path)
				require.NotContains(t, w.Body.String(), "enterprise app")
				break
			}
			current = resolved
		}
	}
}

func TestEnterpriseDocsStillHonorDisabledEntry(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "false")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetRouter(r, embed.FS{}, []byte("<html>enterprise app</html>"))
	for _, path := range []string{"/docs", "/docs/quickstart"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://enterprise.beefapi.com"+path, nil))
		require.Equal(t, 503, w.Code)
		require.NotContains(t, w.Body.String(), "enterprise app")
		require.Empty(t, w.Header().Get("Location"))
	}
}
