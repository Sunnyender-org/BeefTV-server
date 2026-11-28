package router

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The anonymous device-authorization endpoints all read a JSON body before any
// credential exists. This pins the integration point between the security series
// (which capped /oauth/device/code and /oauth/device/token) and the BeefTV
// enterprise addition (which introduced /oauth/device/complete and
// /oauth/device/cancel): all four carry the cap, and the cap does not disturb the
// normal request flow.
// withRouterDesktopAuthDB gives the device handlers a disposable SQLite
// database; they read and prune the desktop-auth device table.
func withRouterDesktopAuthDB(t *testing.T) {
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
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.DesktopAuthDevice{}, &model.Token{}))

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.UsingSQLite = previousSQLite
		common.RedisEnabled = previousRedis
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestDeviceAuthorizationRoutesCarryTheAnonymousBodyCap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withRouterDesktopAuthDB(t)

	previousLimit := constant.AnonymousRequestBodyLimitKB
	constant.AnonymousRequestBodyLimitKB = 1 // 1 KiB
	t.Cleanup(func() { constant.AnonymousRequestBodyLimitKB = previousLimit })

	engine := gin.New()
	SetApiRouter(engine)

	registered := map[string]bool{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	paths := []string{
		"/api/oauth/device/code",
		"/api/oauth/device/token",
		"/api/oauth/device/complete",
		"/api/oauth/device/cancel",
	}
	for _, path := range paths {
		require.True(t, registered["POST "+path], "%s must stay registered", path)

		// Oversized body: rejected by the cap before the handler runs.
		oversized := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(bytes.Repeat([]byte("x"), 4096)))
		oversized.Header.Set("Content-Type", "application/json")
		oversizedRecorder := httptest.NewRecorder()
		engine.ServeHTTP(oversizedRecorder, oversized)
		require.Equal(t, http.StatusRequestEntityTooLarge, oversizedRecorder.Code,
			"%s must be capped", path)
		require.NotContains(t, oversizedRecorder.Body.String(), "client_id")

		// A normal-sized body still reaches the handler: the cap must not break
		// the device flow. The handler's own validation answer (400) is fine —
		// what matters is that it is not the cap rejecting it.
		normal := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{"client_id":"x"}`)))
		normal.Header.Set("Content-Type", "application/json")
		normalRecorder := httptest.NewRecorder()
		engine.ServeHTTP(normalRecorder, normal)
		require.NotEqual(t, http.StatusRequestEntityTooLarge, normalRecorder.Code,
			"%s must accept a normally sized body", path)
	}
}

// The public surfaces the security work was required to leave open must still be
// registered after the integration.
func TestPublicSurfacesRemainRegisteredAfterIntegration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withRouterStatusCenterDB(t)

	engine := gin.New()
	// AdminAuth/UserAuth read the session store, so the middleware must be
	// mounted for the operator-projection refusal check below.
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("public-surface-route-test"))))
	SetApiRouter(engine)

	registered := map[string]bool{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		"GET /api/status",
		"GET /api/status-center",
		"GET /api/status-center/internal", // operator projection, admin-gated
		"GET /api/models",
		"GET /api/uptime/status",
	} {
		require.True(t, registered[route], "%s must stay registered", route)
	}

	// The public status payload must still be readable without auth.
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	require.Equal(t, http.StatusOK, recorder.Code)

	// And the operator projection must still refuse anonymous callers.
	internal := httptest.NewRecorder()
	engine.ServeHTTP(internal, httptest.NewRequest(http.MethodGet, "/api/status-center/internal", nil))
	require.Equal(t, http.StatusUnauthorized, internal.Code)
	require.NotContains(t, internal.Body.String(), "enabled_channels")
}
