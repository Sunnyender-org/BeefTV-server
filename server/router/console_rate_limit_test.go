package router

import (
	"fmt"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestConsoleCopySurvivesMonitoringAndCriticalExhaustion(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)
	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 1
	common.CriticalRateLimitDuration = 1200
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}))
	user := model.User{Id: 91501, Username: "copy-isolation", Password: "unused", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "localtestcopyisolation", Name: "test", Status: common.TokenStatusEnabled, SiteScope: "domestic"}
	require.NoError(t, model.DB.Create(&token).Error)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("local-copy-isolation-test"))))
	r.GET("/__session", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("id", user.Id)
		s.Set("username", user.Username)
		require.NoError(t, s.Save())
		c.Status(204)
	})
	SetApiRouter(r)
	SetRelayRouter(r)
	login := httptest.NewRecorder()
	r.ServeHTTP(login, httptest.NewRequest("GET", "/__session", nil))
	sessionCookie := login.Result().Cookies()[0]
	call := func(method, path, key string, signedIn bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = "198.51.100.230:1234"
		if key != "" {
			req.Header.Set("Authorization", "Bearer sk-"+key)
		}
		if signedIn {
			req.AddCookie(sessionCookie)
			req.Header.Set("New-Api-User", strconv.Itoa(user.Id))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	// Failed authentication never fills another user's credential/login bucket.
	for i := 0; i < 4; i++ {
		require.Equal(t, 401, call("GET", "/api/log/token", "invalid", false).Code)
	}
	// Original incident: background monitoring from the browser's egress.
	for i := 0; i < 120; i++ {
		w := call("GET", "/api/log/token", token.Key, false)
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), `"success":true`)
	}
	require.Equal(t, 429, call("GET", "/api/usage/token/", token.Key, false).Code)
	// The newer Bearer usage endpoints also authenticate before the shared query budget.
	require.Equal(t, 429, call("GET", "/v1/usage", token.Key, false).Code)
	require.Equal(t, 429, call("GET", "/v1/usage/requests", token.Key, false).Code)
	require.Equal(t, 401, call("GET", "/v1/usage", "invalid", false).Code)
	// Public ratio access is disabled in this fixture; its handler returns 403.
	require.Equal(t, 403, call("GET", "/api/ratio_config", "", false).Code)
	require.Equal(t, 429, call("GET", "/api/ratio_config", "", false).Code)
	w := call("POST", fmt.Sprintf("/api/token/%d/key", token.Id), "", true)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"key":"localtestcopyisolation"`)
	// Credential ownership/auth checks still run; the limiter grants no access.
	require.Equal(t, 401, call("POST", fmt.Sprintf("/api/token/%d/key", token.Id), "", false).Code)
	other := model.Token{UserId: user.Id + 1, Key: "localtestotherowner", Name: "other", SiteScope: "domestic"}
	require.NoError(t, model.DB.Create(&other).Error)
	denied := call("POST", fmt.Sprintf("/api/token/%d/key", other.Id), "", true)
	require.NotContains(t, denied.Body.String(), other.Key)
	require.Contains(t, denied.Body.String(), `"success":false`)
}
