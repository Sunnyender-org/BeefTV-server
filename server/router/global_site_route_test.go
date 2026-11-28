package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStatusExposesHostDerivedGlobalSiteContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	request.Host = "global.beefapi.com"
	engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data struct {
			SiteContext struct {
				Market          string `json:"market"`
				DisplayCurrency string `json:"display_currency"`
				PricebookID     string `json:"pricebook_id"`
			} `json:"site_context"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, "global", body.Data.SiteContext.Market)
	require.Equal(t, "USD", body.Data.SiteContext.DisplayCurrency)
	require.Equal(t, "global_usd_v1", body.Data.SiteContext.PricebookID)
}

func TestPaymentRoutesKeepG2MPreviewBehindAdminAuth(t *testing.T) {
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("global-payment-route-test"))))
	SetApiRouter(engine)
	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}
	require.True(t, seen["POST /api/payments/checkout"])
	require.True(t, seen["POST /api/payments/stripe/webhook"])
	require.True(t, seen["POST /api/payments/anyway/webhook"])
	require.True(t, seen["GET /api/payments/admin/g2m/strong-attribution-preview"])

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/payments/admin/g2m/strong-attribution-preview", nil))
	require.Equal(t, http.StatusUnauthorized, response.Code)
}
