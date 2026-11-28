package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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

// The read-only owner token endpoint returns a secret, so it must be
// uncacheable, must not rotate the credential, and must be reachable by an
// access-token caller (not just a browser session).
func withRouterUserDB(t *testing.T) *model.User {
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
	require.NoError(t, db.AutoMigrate(&model.User{}))

	user := &model.User{
		Username: "router-self-token",
		Email:    "router-self-token@example.com",
		AffCode:  "router-self-token-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    1234,
	}
	user.SetAccessToken("router-self-token-value")
	require.NoError(t, db.Create(user).Error)

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.UsingSQLite = previousSQLite
		common.RedisEnabled = previousRedis
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return user
}

func TestSelfTokenRouteIsUncacheableAndDoesNotRotate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := withRouterUserDB(t)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("self-token-route-test"))))
	SetApiRouter(engine)

	call := func() *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/api/user/token/self", nil)
		request.Header.Set("Authorization", user.GetAccessToken())
		request.Header.Set("New-Api-User", strconv.Itoa(user.Id))
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		return recorder
	}

	first := call()
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Equal(t,
		"no-store, no-cache, must-revalidate, private, max-age=0",
		first.Header().Get("Cache-Control"),
		"a secret-bearing response must be uncacheable")
	require.Equal(t, "no-cache", first.Header().Get("Pragma"))
	require.Equal(t, "0", first.Header().Get("Expires"))

	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(first.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Equal(t, user.GetAccessToken(), envelope.Data.AccessToken)

	// Second read: same token, and the stored value is untouched.
	second := call()
	require.Equal(t, http.StatusOK, second.Code)
	require.Equal(t, "no-store, no-cache, must-revalidate, private, max-age=0", second.Header().Get("Cache-Control"))
	require.NoError(t, common.Unmarshal(second.Body.Bytes(), &envelope))
	require.Equal(t, user.GetAccessToken(), envelope.Data.AccessToken, "the read must not rotate the token")

	persisted, err := model.GetUserById(user.Id, true)
	require.NoError(t, err)
	require.Equal(t, "router-self-token-value", persisted.GetAccessToken())

	// Anonymous callers still get nothing (DisableCache runs after UserAuth, so
	// the refusal carries no secret and needs no cache headers).
	anonymous := httptest.NewRecorder()
	engine.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/user/token/self", nil))
	require.Equal(t, http.StatusUnauthorized, anonymous.Code)
	require.NotContains(t, anonymous.Body.String(), "router-self-token-value")
}

// The mint endpoint also returns the secret in its body. It keeps its GET shape
// and its rotation contract exactly, but the response must not be cacheable.
func TestMintTokenRouteIsUncacheableAndKeepsItsContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := withRouterUserDB(t)
	original := user.GetAccessToken()

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("mint-token-route-test"))))
	SetApiRouter(engine)

	request := httptest.NewRequest(http.MethodGet, "/api/user/token", nil)
	request.Header.Set("Authorization", original)
	request.Header.Set("New-Api-User", strconv.Itoa(user.Id))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t,
		"no-store, no-cache, must-revalidate, private, max-age=0",
		recorder.Header().Get("Cache-Control"),
		"a secret-bearing response must be uncacheable")
	require.Equal(t, "no-cache", recorder.Header().Get("Pragma"))
	require.Equal(t, "0", recorder.Header().Get("Expires"))

	// Unchanged response shape: {success:true, message:"", data:"<token>"}.
	var envelope struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Equal(t, "", envelope.Message)
	require.NotEmpty(t, envelope.Data)

	// Unchanged contract: minting rotates, and the new value is persisted.
	require.NotEqual(t, original, envelope.Data, "minting still rotates the token")
	persisted, err := model.GetUserById(user.Id, true)
	require.NoError(t, err)
	require.Equal(t, envelope.Data, persisted.GetAccessToken())

	// The refusal path must not carry a secret.
	anonymous := httptest.NewRecorder()
	engine.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/user/token", nil))
	require.Equal(t, http.StatusUnauthorized, anonymous.Code)
	require.NotContains(t, anonymous.Body.String(), original)
	require.NotContains(t, anonymous.Body.String(), envelope.Data)
}
