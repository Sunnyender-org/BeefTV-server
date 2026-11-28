package router

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestGlobalTesterRouterPermissions(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)
	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = false
	require.NoError(t, model.DB.AutoMigrate(&model.UserWallet{}, &model.GlobalTesterClaim{}, &model.GlobalTesterGrant{}, &model.Log{}))
	u := model.User{Username: "tester-common", Role: 1, Status: 1, Quota: 543, AffCode: "tester-common"}
	a := model.User{Username: "tester-admin", Role: 10, Status: 1, AffCode: "tester-admin"}
	require.NoError(t, model.DB.Create(&u).Error)
	require.NoError(t, model.DB.Create(&a).Error)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("tester-router-cookie-secret"))), middleware.SiteContext())
	r.GET("/test-login/:id", func(c *gin.Context) {
		var user model.User
		require.NoError(t, model.DB.First(&user, c.Param("id")).Error)
		s := sessions.Default(c)
		s.Set("id", user.Id)
		s.Set("username", user.Username)
		s.Set("role", user.Role)
		s.Set("status", user.Status)
		s.Set("group", user.Group)
		require.NoError(t, s.Save())
		c.Status(204)
	})
	SetApiRouter(r)
	call := func(method, path, host string, userID int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"action":"enroll"}`))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		if userID > 0 {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/test-login/"+strconv.Itoa(userID), nil))
			for _, c := range w.Result().Cookies() {
				req.AddCookie(c)
			}
			req.Header.Set("New-API-User", strconv.Itoa(userID))
		}
		out := httptest.NewRecorder()
		r.ServeHTTP(out, req)
		return out
	}
	for _, path := range []string{"/api/user/testers", "/api/user/1/tester", "/api/user/tester"} {
		require.Equal(t, http.StatusUnauthorized, call("GET", path, "global.localhost", 0).Code)
	}
	denied := call("POST", "/api/user/1/tester", "global.localhost", u.Id)
	var body struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(denied.Body.Bytes(), &body))
	require.False(t, body.Success)
	require.Equal(t, 404, call("GET", "/api/user/tester", "localhost", u.Id).Code)
	require.Equal(t, 403, call("POST", "/api/user/"+strconv.Itoa(a.Id)+"/tester", "localhost", a.Id).Code)
	ok := call("POST", "/api/user/"+strconv.Itoa(u.Id)+"/tester", "localhost", a.Id)
	require.NoError(t, common.Unmarshal(ok.Body.Bytes(), &body))
	require.True(t, body.Success, ok.Body.String())
	require.NoError(t, model.DB.First(&u, u.Id).Error)
	require.Equal(t, 543, u.Quota)
}
