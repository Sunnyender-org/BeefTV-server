package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGlobalMediaSiteGateAdmitsBeefTVGlobalAndRejectsBeefAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.SiteContext())
	g := r.Group("/v1/beeftv/media")
	g.Use(middleware.RequireBeefTVSite())
	g.GET("/quota", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"market": middleware.GetSiteContext(c).Market})
	})

	// Admits global BeefTV API host.
	reqGlobal := httptest.NewRequest(http.MethodGet, "/v1/beeftv/media/quota", nil)
	reqGlobal.Host = "api.beeftv.ai"
	recGlobal := httptest.NewRecorder()
	r.ServeHTTP(recGlobal, reqGlobal)
	require.Equal(t, http.StatusOK, recGlobal.Code)
	require.Contains(t, recGlobal.Body.String(), `"global"`)

	// Rejects non-BeefTV BeefAPI host.
	reqBeefAPI := httptest.NewRequest(http.MethodGet, "/v1/beeftv/media/quota", nil)
	reqBeefAPI.Host = "api.beefapi.com"
	recBeefAPI := httptest.NewRecorder()
	r.ServeHTTP(recBeefAPI, reqBeefAPI)
	require.Equal(t, http.StatusForbidden, recBeefAPI.Code)
}
