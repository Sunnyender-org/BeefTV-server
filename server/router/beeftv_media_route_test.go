package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVMediaRoutesPassEnterpriseBoundaryAndRequireAuth(t *testing.T) {
	_ = setupDashboardBeefTVTestDB(t)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetDashboardRouter(r)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/beeftv/media/compose"},
		{http.MethodPost, "/v1/beeftv/media/edit"},
		{http.MethodPost, "/v1/beeftv/media/transcribe"},
		{http.MethodPost, "/v1/beeftv/media/inspect"},
		{http.MethodGet, "/v1/beeftv/media/jobs/mjob_123456"},
		{http.MethodGet, "/v1/beeftv/media/quota"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, "https://beeftv.cn"+tc.path, nil)
		req.Host = "beeftv.cn"
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code, tc.method+" "+tc.path+": "+rec.Body.String())
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	}
}
