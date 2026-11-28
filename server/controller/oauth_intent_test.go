package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubIntentOAuthProvider struct {
	providerUserID string
}

func (p *stubIntentOAuthProvider) GetName() string           { return "Google" }
func (p *stubIntentOAuthProvider) IsEnabled() bool           { return true }
func (p *stubIntentOAuthProvider) GetProviderPrefix() string { return "google_" }

func (p *stubIntentOAuthProvider) ExchangeToken(_ context.Context, code string, _ *gin.Context) (*oauth.OAuthToken, error) {
	return &oauth.OAuthToken{AccessToken: "tok_" + code}, nil
}

func (p *stubIntentOAuthProvider) GetUserInfo(_ context.Context, _ *oauth.OAuthToken) (*oauth.OAuthUser, error) {
	return &oauth.OAuthUser{
		ProviderUserID: p.providerUserID,
		Username:       "oauth_target",
		DisplayName:    "OAuth Target",
		Email:          "target@example.com",
	}, nil
}

func (p *stubIntentOAuthProvider) IsUserIDTaken(providerUserID string) bool {
	var count int64
	model.DB.Model(&model.User{}).Where("google_id = ?", providerUserID).Count(&count)
	return count > 0
}

func (p *stubIntentOAuthProvider) FillUserByProviderID(user *model.User, providerUserID string) error {
	return model.DB.Where("google_id = ?", providerUserID).First(user).Error
}

func (p *stubIntentOAuthProvider) SetProviderUserID(user *model.User, providerUserID string) {
	user.GoogleId = providerUserID
}

func TestOAuthLoginIntentBypassesExistingSessionBind(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupUserManageControllerTestDB(t)
	db := model.DB

	const slug = "stub-intent-provider"
	stub := &stubIntentOAuthProvider{providerUserID: "gid_88"}
	oauth.RegisterCustom(slug, stub)
	t.Cleanup(func() { oauth.Unregister(slug) })

	existingUser := model.User{
		Id:          77,
		Username:    "existing_user",
		DisplayName: "Existing User",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     "AFF77",
	}
	oauthTarget := model.User{
		Id:          88,
		Username:    "oauth_target",
		DisplayName: "OAuth Target",
		GoogleId:    "gid_88",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "enterprise",
		AffCode:     "AFF88",
	}
	require.NoError(t, db.Create(&existingUser).Error)
	require.NoError(t, db.Create(&oauthTarget).Error)

	store := cookie.NewStore([]byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
	router := gin.New()
	router.Use(sessions.Sessions("session", store))
	router.GET("/seed-session", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set("id", existingUser.Id)
		s.Set("username", existingUser.Username)
		require.NoError(t, s.Save())
		c.Status(http.StatusNoContent)
	})
	router.GET("/api/oauth/state", GenerateOAuthCode)
	router.GET("/api/oauth/:provider", HandleOAuth)

	seedSession := func(t *testing.T) *http.Cookie {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/seed-session", nil))
		require.Equal(t, http.StatusNoContent, rec.Code)
		return rec.Result().Cookies()[0]
	}

	t.Run("intent=login logs into target OAuth account instead of binding to existing session", func(t *testing.T) {
		ck := seedSession(t)
		stateReq := httptest.NewRequest(http.MethodGet, "/api/oauth/state?intent=login", nil)
		stateReq.AddCookie(ck)
		stateRec := httptest.NewRecorder()
		router.ServeHTTP(stateRec, stateReq)
		require.Equal(t, http.StatusOK, stateRec.Code)

		var statePayload struct {
			Success bool   `json:"success"`
			Data    string `json:"data"`
		}
		require.NoError(t, json.Unmarshal(stateRec.Body.Bytes(), &statePayload))
		updatedCookie := stateRec.Result().Cookies()[0]

		cbReq := httptest.NewRequest(http.MethodGet, "/api/oauth/"+slug+"?code=ok_code&state="+statePayload.Data, nil)
		cbReq.AddCookie(updatedCookie)
		cbRec := httptest.NewRecorder()
		router.ServeHTTP(cbRec, cbReq)
		require.Equal(t, http.StatusOK, cbRec.Code)

		var cbPayload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(cbRec.Body.Bytes(), &cbPayload))
		require.True(t, cbPayload.Success)
		require.Equal(t, float64(oauthTarget.Id), cbPayload.Data["id"])
		require.Nil(t, cbPayload.Data["action"])
	})

	t.Run("intent=bind binds unassigned OAuth identity onto existing session user", func(t *testing.T) {
		stub.providerUserID = "gid_new_bind"
		ck := seedSession(t)
		stateReq := httptest.NewRequest(http.MethodGet, "/api/oauth/state?intent=bind", nil)
		stateReq.AddCookie(ck)
		stateRec := httptest.NewRecorder()
		router.ServeHTTP(stateRec, stateReq)
		require.Equal(t, http.StatusOK, stateRec.Code)

		var statePayload struct {
			Success bool   `json:"success"`
			Data    string `json:"data"`
		}
		require.NoError(t, json.Unmarshal(stateRec.Body.Bytes(), &statePayload))
		updatedCookie := stateRec.Result().Cookies()[0]

		cbReq := httptest.NewRequest(http.MethodGet, "/api/oauth/"+slug+"?code=bind_code&state="+statePayload.Data, nil)
		cbReq.AddCookie(updatedCookie)
		cbRec := httptest.NewRecorder()
		router.ServeHTTP(cbRec, cbReq)
		require.Equal(t, http.StatusOK, cbRec.Code)

		var cbPayload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(cbRec.Body.Bytes(), &cbPayload))
		require.True(t, cbPayload.Success)
		require.Equal(t, "bind", cbPayload.Data["action"])

		var reloaded model.User
		require.NoError(t, db.First(&reloaded, existingUser.Id).Error)
		require.Equal(t, "gid_new_bind", reloaded.GoogleId)
	})

	t.Run("mismatched state returns 403 Forbidden", func(t *testing.T) {
		ck := seedSession(t)
		cbReq := httptest.NewRequest(http.MethodGet, "/api/oauth/"+slug+"?code=c&state=wrong_state", nil)
		cbReq.AddCookie(ck)
		cbRec := httptest.NewRecorder()
		router.ServeHTTP(cbRec, cbReq)
		require.Equal(t, http.StatusForbidden, cbRec.Code)
	})
}
