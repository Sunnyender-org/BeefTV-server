package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVDocumentationStaysOnBrandHelp(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(enterpriseDocsRedirectMiddleware())
	r.NoRoute(func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, method := range []string{"GET", "HEAD"} {
		for _, path := range []string{"/docs", "/docs/videos?source=legacy", "/console/docs/quickstart"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, "https://beeftv.app"+path, nil))
			require.Equal(t, http.StatusFound, w.Code)
			require.Equal(t, "/help", w.Header().Get("Location"))
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
	}
	for _, path := range []string{"/v1/models", "/console/topup", "/desktop-auth"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "https://beeftv.app"+path, nil))
		require.Equal(t, http.StatusNoContent, w.Code)
		require.Empty(t, w.Header().Get("Location"))
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "https://enterprise.beefapi.com/docs/videos", nil))
	require.Equal(t, http.StatusPermanentRedirect, w.Code)
	require.Equal(t, "https://docs.enterprise.beefapi.com/docs/videos", w.Header().Get("Location"))
}
