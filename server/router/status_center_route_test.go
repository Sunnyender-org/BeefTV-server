package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// withRouterStatusCenterDB gives the status-center handlers a disposable
// SQLite database; they read the channel inventory and the recent log window.
func withRouterStatusCenterDB(t *testing.T) {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousSQLite := common.UsingSQLite
	previousRedis := common.RedisEnabled

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.UsingSQLite = true
	common.RedisEnabled = false
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}))

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.UsingSQLite = previousSQLite
		common.RedisEnabled = previousRedis
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}

// The anonymous status endpoint must stay anonymous (it is the public status
// page), and the operator projection of the same data must not be reachable
// without an administrator session.
func TestStatusCenterOperatorProjectionStaysBehindAdminAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withRouterStatusCenterDB(t)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("status-center-route-test"))))
	SetApiRouter(engine)

	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}
	require.True(t, seen["GET /api/status-center"])
	require.True(t, seen["GET /api/status-center/internal"])

	public := httptest.NewRecorder()
	engine.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "/api/status-center", nil))
	require.Equal(t, http.StatusOK, public.Code, public.Body.String())
	body := public.Body.String()
	require.NotContains(t, body, "enabled_channels")
	require.NotContains(t, body, "recent_error_samples")
	require.Contains(t, body, "summary")

	internal := httptest.NewRecorder()
	engine.ServeHTTP(internal, httptest.NewRequest(http.MethodGet, "/api/status-center/internal", nil))
	require.Equal(t, http.StatusUnauthorized, internal.Code)
	require.NotContains(t, internal.Body.String(), "enabled_channels")
}

// The owner-scoped routes must be behind UserAuth (which accepts both the
// dashboard cookie session and an access token), and must be unreachable
// anonymously.
func TestOwnerScopedRoutesRequireAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withRouterStatusCenterDB(t)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("owner-route-test"))))
	SetApiRouter(engine)

	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}
	require.True(t, seen["GET /api/user/token/self"], "read-only owner token route")
	require.True(t, seen["GET /api/user/email/bind/code"], "account-scoped bind-code route")

	for _, path := range []string{"/api/user/token/self", "/api/user/email/bind/code"} {
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusUnauthorized, response.Code,
			"%s must require an authenticated caller", path)
	}
}
