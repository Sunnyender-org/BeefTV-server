package controller

import (
	"encoding/json"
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

const userSessionTestSecret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func setupGetUserSessionTest(t *testing.T) (*gorm.DB, *gin.Engine, func(map[string]any) *http.Cookie) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))

	oldDB, oldRedis := model.DB, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	t.Cleanup(func() {
		model.DB, common.RedisEnabled = oldDB, oldRedis
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})

	store := cookie.NewStore([]byte(userSessionTestSecret))
	store.Options(sessions.Options{
		Path:     "/",
		MaxAge:   2592000,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})

	router := gin.New()
	router.Use(sessions.Sessions("session", store))
	router.GET("/issue", func(c *gin.Context) {
		s := sessions.Default(c)
		for k, v := range c.MustGet("claims").(map[string]any) {
			s.Set(k, v)
		}
		require.NoError(t, s.Save())
		c.Status(http.StatusNoContent)
	})
	router.GET("/api/user/session", GetUserSession)

	issue := func(values map[string]any) *http.Cookie {
		r := gin.New()
		r.Use(sessions.Sessions("session", store))
		r.GET("/issue", func(c *gin.Context) {
			s := sessions.Default(c)
			for k, v := range values {
				s.Set(k, v)
			}
			require.NoError(t, s.Save())
			c.Status(http.StatusNoContent)
		})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/issue", nil))
		require.Equal(t, http.StatusNoContent, rec.Code)
		cookies := rec.Result().Cookies()
		require.Len(t, cookies, 1)
		return cookies[0]
	}

	return db, router, issue
}

func TestGetUserSessionRestoresActiveCookieUserAndClearsStaleCookies(t *testing.T) {
	db, router, issue := setupGetUserSessionTest(t)

	active := model.User{
		Id:          77,
		Username:    "google_77",
		DisplayName: "Ada Lovelace",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "enterprise",
		AffCode:     "AFF77",
	}
	require.NoError(t, db.Create(&active).Error)

	t.Run("anonymous returns null without error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/user/session", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		var body struct {
			Success bool `json:"success"`
			Data    any  `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.True(t, body.Success)
		require.Nil(t, body.Data)
		require.Empty(t, rec.Result().Cookies())
	})

	t.Run("valid cookie restores current database user without New-Api-User header", func(t *testing.T) {
		ck := issue(map[string]any{"id": active.Id, "username": "old_name", "role": common.RoleAdminUser, "group": "stale"})
		req := httptest.NewRequest(http.MethodGet, "/api/user/session", nil)
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)

		var body struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.True(t, body.Success)
		require.Equal(t, float64(active.Id), body.Data["id"])
		require.Equal(t, active.Username, body.Data["username"])
		require.Equal(t, active.DisplayName, body.Data["display_name"])
		require.Equal(t, float64(common.RoleCommonUser), body.Data["role"])
		require.Equal(t, active.Group, body.Data["group"])
	})

	t.Run("cross-origin and same-site Sec-Fetch-Site requests are rejected while same-origin proxy host rewrites pass", func(t *testing.T) {
		ck := issue(map[string]any{"id": active.Id, "username": active.Username})
		for _, tc := range []struct {
			name         string
			target       string
			origin       string
			secFetchSite string
			wantCode     int
		}{
			{name: "cross-site fetch metadata", target: "https://beeftv.app/api/user/session", secFetchSite: "cross-site", wantCode: http.StatusForbidden},
			{name: "same-site sibling subdomain", target: "https://beeftv.app/api/user/session", secFetchSite: "same-site", wantCode: http.StatusForbidden},
			{name: "mismatched Origin header without Sec-Fetch-Site", target: "https://beeftv.app/api/user/session", origin: "https://evil.example", wantCode: http.StatusForbidden},
			{name: "same-origin with matching Origin", target: "https://beeftv.app/api/user/session", origin: "https://beeftv.app", secFetchSite: "same-origin", wantCode: http.StatusOK},
			{name: "same-origin behind reverse proxy Host rewrite", target: "https://enterprise.beefapi.com/api/user/session", origin: "https://beeftv.app", secFetchSite: "same-origin", wantCode: http.StatusOK},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, tc.target, nil)
				req.AddCookie(ck)
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if tc.secFetchSite != "" {
					req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, tc.wantCode, rec.Code)
			})
		}
	})

	t.Run("disabled or deleted or malformed session returns null and clears cookie", func(t *testing.T) {
		disabled := model.User{
			Id:       78,
			Username: "banned_user",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusDisabled,
			Group:    "default",
			AffCode:  "AFF78",
		}
		require.NoError(t, db.Create(&disabled).Error)
		invalidRole := model.User{
			Id:       79,
			Username: "bad_role_user",
			Role:     999,
			Status:   common.UserStatusEnabled,
			Group:    "default",
			AffCode:  "AFF79",
		}
		require.NoError(t, db.Create(&invalidRole).Error)

		for name, ck := range map[string]*http.Cookie{
			"disabled":     issue(map[string]any{"id": disabled.Id, "username": disabled.Username}),
			"invalid_role": issue(map[string]any{"id": invalidRole.Id, "username": invalidRole.Username}),
			"deleted":      issue(map[string]any{"id": 999999, "username": "gone"}),
			"malformed":    issue(map[string]any{"id": "not-an-int", "username": "bad"}),
		} {
			t.Run(name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/api/user/session", nil)
				req.AddCookie(ck)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code)

				var body struct {
					Success bool `json:"success"`
					Data    any  `json:"data"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				require.True(t, body.Success)
				require.Nil(t, body.Data)
				require.NotEmpty(t, rec.Result().Cookies())
			})
		}
	})

	t.Run("database failure returns non-success instead of anonymous null", func(t *testing.T) {
		ck := issue(map[string]any{"id": active.Id, "username": active.Username})
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())

		req := httptest.NewRequest(http.MethodGet, "/api/user/session", nil)
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var body struct {
			Success bool `json:"success"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.False(t, body.Success)
	})
}
