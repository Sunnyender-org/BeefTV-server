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

func TestPricingEstimateRouteRegistrationAndEnterpriseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("ENTERPRISE_ENABLED", "true")

	for _, enabled := range []string{"false", "true"} {
		t.Setenv("ENTERPRISE_RELAY_ENABLED", enabled)
		engine := gin.New()
		engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
		SetRelayRouter(engine)

		registered := false
		for _, route := range engine.Routes() {
			if route.Method == http.MethodPost && route.Path == "/v1/pricing/estimate" {
				registered = true
				break
			}
		}
		require.True(t, registered, "POST /v1/pricing/estimate must be registered on SetRelayRouter")

		for _, host := range []string{"beeftv.app", "enterprise.beefapi.com"} {
			postReq := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/pricing/estimate", strings.NewReader(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":5}]}`))
			postReq.Header.Set("Content-Type", "application/json")
			postRec := httptest.NewRecorder()
			engine.ServeHTTP(postRec, postReq)
			if enabled == "true" {
				require.Equal(t, http.StatusUnauthorized, postRec.Code, "expected TokenAuth 401 on %s: %s", host, postRec.Body.String())
			} else {
				require.Equal(t, http.StatusServiceUnavailable, postRec.Code, "expected 503 when enterprise relay disabled on %s", host)
			}

			getReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/v1/pricing/estimate", nil)
			getRec := httptest.NewRecorder()
			engine.ServeHTTP(getRec, getReq)
			require.Equal(t, http.StatusServiceUnavailable, getRec.Code, "GET /v1/pricing/estimate must remain closed on %s", host)
		}
	}
}
