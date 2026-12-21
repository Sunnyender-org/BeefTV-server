package router

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Enumerate actual registered routes: adding a route without its enterprise
// admission now fails this test, without introducing a second routing framework.
func TestSkillHubEveryRegisteredRoutePassesEnterpriseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary(), func(c *gin.Context) { c.AbortWithStatus(204) })
	SetSkillHubRouter(r.Group("/api"))
	count := 0
	for _, route := range r.Routes() {
		if !strings.HasPrefix(route.Path, service.SkillHubPrefix+"/") {
			continue
		}
		path := route.Path
		for _, name := range []string{"skillId", "releaseId", "id", "userCode"} {
			path = strings.ReplaceAll(path, ":"+name, "fixture")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.Method, "https://beeftv.app"+path, nil))
		require.Equal(t, 204, w.Code, route.Method+" "+route.Path)
		count++
	}
	require.Greater(t, count, 16)
}

func TestEcosystemEveryRegisteredRoutePassesEnterpriseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary(), func(c *gin.Context) { c.AbortWithStatus(204) })
	SetEcosystemRouter(r.Group("/api"))
	count := 0
	for _, route := range r.Routes() {
		if !strings.HasPrefix(route.Path, service.EcosystemPrefix+"/") {
			continue
		}
		path := strings.ReplaceAll(route.Path, ":id", "fixture")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.Method, "https://beeftv.cn"+path, nil))
		require.Equal(t, 204, w.Code, route.Method+" "+route.Path)
		count++
	}
	require.GreaterOrEqual(t, count, 14)
}
