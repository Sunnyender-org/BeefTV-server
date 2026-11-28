package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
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

const sessionAuthTestSecret = "synthetic-session-auth-regression-secret"

func authSessionCookie(t *testing.T, values map[string]any) *http.Cookie {
	t.Helper()
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte(sessionAuthTestSecret))))
	r.GET("/login", func(c *gin.Context) {
		s := sessions.Default(c)
		for key, value := range values {
			s.Set(key, value)
		}
		require.NoError(t, s.Save())
		c.Status(http.StatusNoContent)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/login", nil))
	return w.Result().Cookies()[0]
}

func setupSessionAuthTest(t *testing.T) (*gorm.DB, *gin.Engine, model.User, *http.Cookie) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	oldDB, oldRedis := model.DB, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	t.Cleanup(func() { model.DB, common.RedisEnabled = oldDB, oldRedis; sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	accessToken := "syntheticdashboardaccesstoken"
	user := model.User{Id: 902, Username: "review-admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default", AccessToken: &accessToken}
	require.NoError(t, db.Create(&user).Error)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte(sessionAuthTestSecret))))
	for name, auth := range map[string]gin.HandlerFunc{"user": UserAuth(), "admin": AdminAuth(), "root": RootAuth(), "mixed": TokenOrUserAuth(), "optional": TryUserAuth()} {
		r.GET("/"+name, auth, func(c *gin.Context) {
			c.Header("Reached-Handler", "true")
			c.Header("Current-Role", strconv.Itoa(c.GetInt("role")))
			c.Header("Token-ID", strconv.Itoa(c.GetInt("token_id")))
			c.Header("Current-Group", c.GetString("group"))
			c.Header("Current-User-Group", c.GetString("user_group"))
			c.Header("Using-Group", common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
			c.Status(http.StatusNoContent)
		})
	}
	saved := authSessionCookie(t, map[string]any{"id": user.Id, "username": user.Username, "role": user.Role, "status": user.Status, "group": user.Group})
	return db, r, user, saved
}

func sessionAuthRequest(r *gin.Engine, route string, saved *http.Cookie, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, route, nil)
	if saved != nil {
		req.AddCookie(saved)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("New-Api-User", "902")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestSessionAuthRejectsRevokedUsers(t *testing.T) {
	for _, mutation := range []string{"disabled", "unknown_status", "deleted", "removed"} {
		t.Run(mutation, func(t *testing.T) {
			db, r, user, saved := setupSessionAuthTest(t)
			switch mutation {
			case "disabled":
				require.NoError(t, db.Model(&user).Update("status", common.UserStatusDisabled).Error)
			case "unknown_status":
				require.NoError(t, db.Model(&user).Update("status", 99).Error)
			case "deleted":
				require.NoError(t, db.Delete(&user).Error)
			case "removed":
				require.NoError(t, db.Unscoped().Delete(&user).Error)
			}
			for _, route := range []string{"/user", "/admin", "/root", "/mixed", "/optional"} {
				w := sessionAuthRequest(r, route, saved, "")
				require.Empty(t, w.Header().Get("Reached-Handler"), route)
				require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, w.Code, route)
			}
		})
	}
}

func TestSessionAuthUsesCurrentRoleAndGroup(t *testing.T) {
	db, r, user, saved := setupSessionAuthTest(t)
	require.NoError(t, db.Model(&user).Updates(map[string]any{"role": common.RoleCommonUser, "group": "current-group", "username": "current-name"}).Error)
	for _, route := range []string{"/admin", "/root"} {
		require.Empty(t, sessionAuthRequest(r, route, saved, "").Header().Get("Reached-Handler"), route)
	}
	for _, auth := range []struct {
		cookie *http.Cookie
		token  string
	}{{saved, ""}, {nil, "Bearer " + *user.AccessToken}} {
		w := sessionAuthRequest(r, "/user", auth.cookie, auth.token)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		require.Equal(t, strconv.Itoa(common.RoleCommonUser), w.Header().Get("Current-Role"))
		for _, header := range []string{"Current-Group", "Current-User-Group", "Using-Group"} {
			require.Equal(t, "current-group", w.Header().Get(header), header)
		}
	}
}

func TestSessionAuthFailsClosedForMalformedSessionAndDatabaseFailure(t *testing.T) {
	db, r, _, saved := setupSessionAuthTest(t)
	for _, values := range []map[string]any{{"id": "902"}, {"id": 0}, {"username": "orphaned-session"}} {
		malformed := authSessionCookie(t, values)
		for _, route := range []string{"/user", "/mixed", "/optional"} {
			w := sessionAuthRequest(r, route, malformed, "")
			require.Equal(t, http.StatusUnauthorized, w.Code)
			require.Empty(t, w.Header().Get("Reached-Handler"))
		}
	}
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	for _, route := range []string{"/user", "/admin", "/root", "/mixed", "/optional"} {
		w := sessionAuthRequest(r, route, saved, "")
		require.Equal(t, http.StatusInternalServerError, w.Code)
		require.Empty(t, w.Header().Get("Reached-Handler"))
	}
}

func TestSessionAuthPreservesValidAndAnonymousBranches(t *testing.T) {
	db, r, user, saved := setupSessionAuthTest(t)
	for _, route := range []string{"/user", "/admin", "/root", "/mixed", "/optional"} {
		require.Equal(t, http.StatusNoContent, sessionAuthRequest(r, route, saved, "").Code, route)
	}
	require.Equal(t, http.StatusNoContent, sessionAuthRequest(r, "/optional", nil, "").Code)
	require.Equal(t, http.StatusUnauthorized, sessionAuthRequest(r, "/user", nil, "").Code)
	token := model.Token{UserId: user.Id, Key: "syntheticrelayapitoken", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	w := sessionAuthRequest(r, "/mixed", nil, "Bearer sk-"+token.Key)
	require.Equal(t, strconv.Itoa(token.Id), w.Header().Get("Token-ID"), "API auth must retain token identity for access checks")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	req := httptest.NewRequest(http.MethodGet, "/user", nil)
	req.AddCookie(saved)
	missingHeader := httptest.NewRecorder()
	r.ServeHTTP(missingHeader, req)
	require.Equal(t, http.StatusUnauthorized, missingHeader.Code)
	require.Empty(t, missingHeader.Header().Get("Reached-Handler"))
}

func TestMixedAuthUsesFreshSessionRole(t *testing.T) {
	db, r, user, saved := setupSessionAuthTest(t)
	w := sessionAuthRequest(r, "/mixed", saved, "")
	require.Equal(t, strconv.Itoa(common.RoleRootUser), w.Header().Get("Current-Role"))
	require.NoError(t, db.Model(&user).Update("role", common.RoleCommonUser).Error)
	w = sessionAuthRequest(r, "/mixed", saved, "")
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, strconv.Itoa(common.RoleCommonUser), w.Header().Get("Current-Role"), "old cookie must not preserve admin access")
}
