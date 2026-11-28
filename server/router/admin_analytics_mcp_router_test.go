package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdminAnalyticsMCPRoutePrivilegeIsolation(t *testing.T) {
	t.Setenv("ENTERPRISE_ENABLED", "true")
	analyticsToken := "btva_router_isolation_0123456789abcdef0123456789"
	t.Setenv(middleware.AdminAnalyticsMCPTokensEnv, "analyst:"+analyticsToken)

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldSQLite, oldPG := common.UsingSQLite, common.UsingPostgreSQL
	oldRateLimit := common.GlobalApiRateLimitEnable
	model.DB = db
	model.LOG_DB = db
	common.UsingSQLite = true
	common.UsingPostgreSQL = false
	common.GlobalApiRateLimitEnable = false
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.UsingSQLite = oldSQLite
		common.UsingPostgreSQL = oldPG
		common.GlobalApiRateLimitEnable = oldRateLimit
	})

	legacyAdminAccessToken := "0123456789abcdef0123456789abcdef"
	admin := &model.User{
		Username:    "root_admin",
		Password:    "hashed-password",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AccessToken: &legacyAdminAccessToken,
	}
	require.NoError(t, db.Create(admin).Error)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-session-secret"))))
	engine.Use(middleware.SiteContext())
	engine.Use(middleware.EnterpriseLocalBoundary())
	SetApiRouter(engine)

	initPayload := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"isolation-test","version":"1.0"}}}`)

	// 1. Valid analytics token works on /api/admin/analytics/mcp and preserves Cache-Control: no-store.
	req := httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", bytes.NewReader(initPayload))
	req.Host = "beeftv.cn"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+analyticsToken)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())
	require.Contains(t, rec.Body.String(), `"name":"beeftv-analytics"`)
	require.Equal(t, "no-store, no-transform", rec.Header().Get("Cache-Control"))
	require.Equal(t, "noindex, nofollow", rec.Header().Get("X-Robots-Tag"))

	// 2. Legacy admin users.access_token MUST be rejected on /api/admin/analytics/mcp.
	req = httptest.NewRequest(http.MethodPost, "/api/admin/analytics/mcp", bytes.NewReader(initPayload))
	req.Host = "beeftv.cn"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+legacyAdminAccessToken)
	req.Header.Set("New-Api-User", "1")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// 3. Analytics MCP token MUST NOT grant access to normal admin write/read APIs.
	for _, targetPath := range []string{"/api/channel/", "/api/user/self"} {
		req = httptest.NewRequest(http.MethodGet, targetPath, nil)
		req.Host = "beeftv.cn"
		req.Header.Set("Authorization", "Bearer "+analyticsToken)
		req.Header.Set("New-Api-User", "1")
		rec = httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.NotContains(t, rec.Body.String(), `"success":true`, "analytics token unexpectedly accessed %s: %s", targetPath, rec.Body.String())
	}
}
