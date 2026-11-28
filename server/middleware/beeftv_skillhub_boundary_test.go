package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSkillHubEnterpriseRouteBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	r := gin.New()
	r.Use(SiteContext(), EnterpriseLocalBoundary())
	r.NoRoute(func(c *gin.Context) { c.Status(204) })
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"GET", "/skills/s/releases/r/discovery", true}, {"POST", "/skills/s/releases/r/discovery", false},
		{"GET", "/search", true}, {"GET", "/skills/s/releases/r/file", true}, {"GET", "/mcp", true}, {"POST", "/mcp", true}, {"DELETE", "/mcp", true}, {"PATCH", "/mcp", false}, {"GET", "/mcp/extra", false},
		{"GET", "/catalog", true}, {"GET", "/trust", true}, {"POST", "/authorizations", true}, {"POST", "/authorizations/token", true}, {"GET", "/authorizations/ABC123", true}, {"POST", "/authorizations/ABC123/approve", true}, {"POST", "/authorizations/revoke", true}, {"GET", "/session", true}, {"GET", "/skills/example", true}, {"GET", "/skills/example/releases/v1", true}, {"GET", "/skills/example/releases/v1/archive", true}, {"GET", "/submissions", true}, {"POST", "/submissions", true}, {"PATCH", "/submissions/d1", true}, {"GET", "/submissions/d1/archive", true}, {"GET", "/submissions/d1/preview", true}, {"POST", "/submissions/d1/uploads", true}, {"POST", "/submissions/d1/validate", true}, {"POST", "/submissions/d1/submit", true}, {"POST", "/submissions/d1/withdraw", true}, {"POST", "/admin/skills/s1/releases/r1/unlist", true},
		{"GET", "/admin/submissions", false}, {"GET", "/admin/submissions/d1/archive", false}, {"GET", "/admin/submissions/d1/review-context", false}, {"POST", "/admin/submissions/d1/review", false},
		{"POST", "/catalog", false}, {"GET", "/authorizations/token", false}, {"DELETE", "/submissions/d1", false}, {"POST", "/submissions/d1/publish", false}, {"GET", "/admin/users", false}, {"POST", "/admin/submissions/d1/archive", false}, {"GET", "/skills/a/releases/v1/archive/extra", false}, {"GET", "/../user", false},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "https://beeftv.app"+service.SkillHubPrefix+tc.path, nil))
		if tc.allowed {
			require.Equal(t, 204, w.Code, tc.method+tc.path)
		} else {
			require.Equal(t, 503, w.Code, tc.method+tc.path)
		}
	}
	t.Setenv("ENTERPRISE_ENABLED", "false")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://beeftv.app"+service.SkillHubPrefix+"/catalog", nil))
	require.Equal(t, 503, w.Code)
}
