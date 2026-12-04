package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupLoginTest(t *testing.T) (*gorm.DB, *gin.Engine, func(map[string]any) *http.Cookie) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}))

	oldDB, oldRedis, oldPwdLogin := model.DB, common.RedisEnabled, common.PasswordLoginEnabled
	model.DB, common.RedisEnabled, common.PasswordLoginEnabled = db, false, true
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, common.PasswordLoginEnabled = oldDB, oldRedis, oldPwdLogin
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})

	store := cookie.NewStore([]byte(userSessionTestSecret))
	router := gin.New()
	router.Use(sessions.Sessions("session", store))
	router.POST("/api/user/login", Login)
	router.POST("/api/user/login/2fa", Verify2FALogin)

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

func TestLoginDistinguishesInvalidPasswordFromBannedUser(t *testing.T) {
	db, router, _ := setupLoginTest(t)

	hashed, err := common.Password2Hash("correct-pass-123")
	require.NoError(t, err)

	enabledUser := model.User{
		Username: "active_user",
		Email:    "active@example.com",
		Password: hashed,
		AffCode:  "ACT1",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
	}
	bannedUser := model.User{
		Username: "banned_user",
		Email:    "banned@example.com",
		Password: hashed,
		AffCode:  "BAN1",
		Status:   common.UserStatusDisabled,
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, db.Create(&enabledUser).Error)
	require.NoError(t, db.Create(&bannedUser).Error)

	doLogin := func(username, password, acceptLang string) (bool, string) {
		body, err := json.Marshal(LoginRequest{Username: username, Password: password})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/user/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if acceptLang != "" {
			req.Header.Set("Accept-Language", acceptLang)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		return resp.Success, resp.Message
	}

	t.Run("unknown user reports invalid credentials without mentioning ban", func(t *testing.T) {
		ok, msg := doLogin("nobody@example.com", "wrong", "zh-CN")
		require.False(t, ok)
		require.Equal(t, "用户名或密码错误", msg)

		ok, msg = doLogin("nobody@example.com", "wrong", "en")
		require.False(t, ok)
		require.Equal(t, "Username or password is incorrect", msg)
	})

	t.Run("enabled user with wrong password reports invalid credentials", func(t *testing.T) {
		ok, msg := doLogin("active@example.com", "wrong-pass", "zh-CN")
		require.False(t, ok)
		require.Equal(t, "用户名或密码错误", msg)
	})

	t.Run("banned user with wrong password still reports invalid credentials to avoid ban enumeration", func(t *testing.T) {
		ok, msg := doLogin("banned@example.com", "wrong-pass", "zh-CN")
		require.False(t, ok)
		require.Equal(t, "用户名或密码错误", msg)
	})

	t.Run("banned user with correct password reports user banned without issuing cookie", func(t *testing.T) {
		body, err := json.Marshal(LoginRequest{Username: "banned@example.com", Password: "correct-pass-123"})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/user/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Language", "zh-CN")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Empty(t, rec.Result().Cookies())
		var resp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.False(t, resp.Success)
		require.Equal(t, "用户已被封禁", resp.Message)

		ok, msg := doLogin("banned@example.com", "correct-pass-123", "en")
		require.False(t, ok)
		require.Equal(t, "User has been banned", msg)

		ok, msg = doLogin("banned@example.com", "correct-pass-123", "zh-TW")
		require.False(t, ok)
		require.Equal(t, "使用者已被封禁", msg)
	})

	t.Run("setupLogin rejects banned users across all login paths without issuing cookie", func(t *testing.T) {
		r := gin.New()
		r.Use(sessions.Sessions("session", cookie.NewStore([]byte(userSessionTestSecret))))
		r.POST("/setup", func(c *gin.Context) {
			setupLogin(&bannedUser, c)
		})
		req := httptest.NewRequest(http.MethodPost, "/setup", nil)
		req.Header.Set("Accept-Language", "zh-CN")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Empty(t, rec.Result().Cookies())
		var resp struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.False(t, resp.Success)
		require.Equal(t, "用户已被封禁", resp.Message)
	})

	t.Run("enabled user with correct password succeeds", func(t *testing.T) {
		ok, msg := doLogin("active@example.com", "correct-pass-123", "zh-CN")
		require.True(t, ok)
		require.Empty(t, msg)
	})
}

func TestVerify2FALoginRejectsBannedUserAndClearsPendingSession(t *testing.T) {
	db, router, issue := setupLoginTest(t)

	bannedUser := model.User{
		Username: "banned_2fa",
		Email:    "banned2fa@example.com",
		Password: "hash",
		Status:   common.UserStatusDisabled,
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, db.Create(&bannedUser).Error)

	pendingCookie := issue(map[string]any{
		"pending_user_id":  bannedUser.Id,
		"pending_username": bannedUser.Username,
	})

	req := httptest.NewRequest(http.MethodPost, "/api/user/login/2fa", strings.NewReader(`{"code":"123456"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "zh-CN")
	req.AddCookie(pendingCookie)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.False(t, resp.Success)
	require.Equal(t, "用户已被封禁", resp.Message)

	// Reusing the refreshed cookie from the response must see the pending session cleared.
	refreshedCookies := rec.Result().Cookies()
	require.NotEmpty(t, refreshedCookies)
	req2 := httptest.NewRequest(http.MethodPost, "/api/user/login/2fa", strings.NewReader(`{"code":"123456"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Accept-Language", "zh-CN")
	req2.AddCookie(refreshedCookies[0])
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	var resp2 struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	require.False(t, resp2.Success)
	require.Equal(t, "会话已过期，请重新登录", resp2.Message)
}
