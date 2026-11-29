package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWebToolsRouteRegistrationAndEnterpriseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")

	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		engine := gin.New()
		engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
		SetRelayRouter(engine)

		for _, toolPath := range []string{"/v1/tools/search", "/v1/tools/fetch"} {
			registered := false
			for _, route := range engine.Routes() {
				if route.Method == http.MethodPost && route.Path == toolPath {
					registered = true
					break
				}
			}
			require.True(t, registered, "POST %s must be registered on SetRelayRouter", toolPath)

			for _, host := range []string{"beeftv.cn", "beeftv.app"} {
				postReq := httptest.NewRequest(http.MethodPost, "https://"+host+toolPath, strings.NewReader(`{"query":"test","url":"https://example.com"}`))
				postReq.Header.Set("Content-Type", "application/json")
				postRec := httptest.NewRecorder()
				engine.ServeHTTP(postRec, postReq)
				if enabled == "true" {
					require.Equal(t, http.StatusUnauthorized, postRec.Code, "expected TokenAuth 401 on %s %s: %s", host, toolPath, postRec.Body.String())
				} else {
					require.Equal(t, http.StatusServiceUnavailable, postRec.Code, "expected 503 when enterprise relay disabled on %s %s", host, toolPath)
				}

				getReq := httptest.NewRequest(http.MethodGet, "https://"+host+toolPath, nil)
				getRec := httptest.NewRecorder()
				engine.ServeHTTP(getRec, getReq)
				require.Equal(t, http.StatusServiceUnavailable, getRec.Code, "GET %s must remain closed on %s", toolPath, host)
			}
		}
	}
}
