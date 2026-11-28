package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type localGoogleOAuthProvider struct {
	oauth.GoogleProvider
	user *oauth.OAuthUser
}

func (p *localGoogleOAuthProvider) IsEnabled() bool { return true }

func (p *localGoogleOAuthProvider) ExchangeToken(context.Context, string, *gin.Context) (*oauth.OAuthToken, error) {
	return &oauth.OAuthToken{AccessToken: "test-token"}, nil
}

func (p *localGoogleOAuthProvider) GetUserInfo(context.Context, *oauth.OAuthToken) (*oauth.OAuthUser, error) {
	return p.user, nil
}

type apiEnvelope struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

func setupAttributionFlags(t *testing.T) {
	t.Helper()
	prevRegister, prevPassword, prevIP := common.RegisterEnabled, common.PasswordRegisterEnabled, common.RegisterIPLimitEnabled
	prevEmail := common.EmailVerificationEnabled
	prevNew, prevInviter, prevInvitee := common.QuotaForNewUser, common.QuotaForInviter, common.QuotaForInvitee
	prevNotify := model.ActivityRewardNotifyHook
	common.RegisterEnabled = true
	common.PasswordRegisterEnabled = true
	common.RegisterIPLimitEnabled = false
	common.EmailVerificationEnabled = false
	common.QuotaForNewUser = 0
	common.QuotaForInviter = 100
	common.QuotaForInvitee = 50
	model.ActivityRewardNotifyHook = nil
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.RegisterIPLimitEnabled = prevRegister, prevPassword, prevIP
		common.EmailVerificationEnabled = prevEmail
		common.QuotaForNewUser, common.QuotaForInviter, common.QuotaForInvitee = prevNew, prevInviter, prevInvitee
		model.ActivityRewardNotifyHook = prevNotify
	})
}

func attributionEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	store := cookie.NewStore([]byte("aff-attribution-test-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/api/oauth/state", GenerateOAuthCode)
	engine.GET("/api/oauth/:provider", HandleOAuth)
	engine.GET("/test/session", func(c *gin.Context) {
		session := sessions.Default(c)
		c.JSON(http.StatusOK, gin.H{
			"oauth_state":     sessionString(session, "oauth_state"),
			"aff":             sessionString(session, "aff"),
			"oauth_aff_state": sessionString(session, "oauth_aff_state"),
		})
	})
	engine.POST("/test/poison-session", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("oauth_state", 12345)
		session.Set("aff", []byte("INV1"))
		require.NoError(t, session.Save())
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	engine.POST("/test/oauth-complete", func(c *gin.Context) {
		var req struct {
			Provider string `json:"provider"`
			Subject  string `json:"subject"`
		}
		if err := common.DecodeJson(c.Request.Body, &req); err != nil {
			common.ApiError(c, err)
			return
		}
		provider := oauth.GetProvider(req.Provider)
		if provider == nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unknown provider"})
			return
		}
		user, err := findOrCreateOAuthUser(c, provider, &oauth.OAuthUser{ProviderUserID: req.Subject}, sessions.Default(c))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": user.Id})
	})
	return engine
}

func mergeCookies(existing []*http.Cookie, recorder *httptest.ResponseRecorder) []*http.Cookie {
	latest := map[string]*http.Cookie{}
	for _, cookie := range existing {
		latest[cookie.Name] = cookie
	}
	for _, cookie := range recorder.Result().Cookies() {
		latest[cookie.Name] = cookie
	}
	out := make([]*http.Cookie, 0, len(latest))
	for _, cookie := range latest {
		out = append(out, cookie)
	}
	return out
}

func addCookies(req *http.Request, cookies []*http.Cookie) {
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
}

func generateAttributionState(t *testing.T, engine http.Handler, host, aff string, cookies []*http.Cookie) (string, []*http.Cookie) {
	t.Helper()
	path := "/api/oauth/state"
	if aff != "" {
		path += "?aff=" + url.QueryEscape(aff)
	}
	req := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
	addCookies(req, cookies)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusOK, recorder.Code)
	var resp apiEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	require.True(t, resp.Success, resp.Message)
	state, _ := resp.Data.(string)
	require.NotEmpty(t, state)
	return state, mergeCookies(cookies, recorder)
}

func readAttributionSession(t *testing.T, engine http.Handler, host string, cookies []*http.Cookie) (state, aff, affState string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://"+host+"/test/session", nil)
	addCookies(req, cookies)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusOK, recorder.Code)
	var resp struct {
		OAuthState    string `json:"oauth_state"`
		Aff           string `json:"aff"`
		OAuthAffState string `json:"oauth_aff_state"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	return resp.OAuthState, resp.Aff, resp.OAuthAffState
}

func registerLocalGoogleProvider(t *testing.T, subject string) string {
	t.Helper()
	name := "aff-google-" + strings.ReplaceAll(t.Name(), "/", "_")
	oauth.Register(name, &localGoogleOAuthProvider{
		user: &oauth.OAuthUser{ProviderUserID: subject},
	})
	t.Cleanup(func() { oauth.Unregister(name) })
	return name
}

func registerLocalCustomProvider(t *testing.T) (string, *oauth.GenericOAuthProvider) {
	t.Helper()
	slug := "aff-custom-" + strings.ReplaceAll(strings.ToLower(t.Name()), "/", "-")
	if len(slug) > 40 {
		slug = slug[:40]
	}
	provider := oauth.NewGenericOAuthProvider(&model.CustomOAuthProvider{
		Id:      91,
		Name:    "Custom",
		Slug:    slug,
		Enabled: true,
	})
	oauth.RegisterCustom(slug, provider)
	t.Cleanup(func() { oauth.Unregister(slug) })
	return slug, provider
}

func completeLocalGoogleOAuth(t *testing.T, engine http.Handler, host, provider, state string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/oauth/"+provider+"?code=fake-code&state="+url.QueryEscape(state), nil)
	addCookies(req, cookies)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func completeCustomOAuth(t *testing.T, engine http.Handler, host, provider, subject string, cookies []*http.Cookie) (int, []*http.Cookie) {
	t.Helper()
	body, err := common.Marshal(map[string]string{"provider": provider, "subject": subject})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "https://"+host+"/test/oauth-complete", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	addCookies(req, cookies)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    int    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	require.True(t, resp.Success, resp.Message)
	require.NotZero(t, resp.Data)
	return resp.Data, mergeCookies(cookies, recorder)
}

func TestOAuthAttributionCustodyGenerateStateCallbackAndInviter(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AnalyticsEvent{},
		&model.UserOAuthBinding{},
		&model.TopUp{},
		&model.AffiliateOrderFreeze{},
		&model.AffiliateRateOverride{},
	))
	setupAttributionFlags(t)
	engine := attributionEngine(t)

	other := model.User{Username: "custody-other", AffCode: "CUS2", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&other).Error)

	hosts := []struct {
		name string
		host string
	}{
		{name: "domestic", host: "beefapi.com"},
		{name: "global", host: "global.beefapi.com"},
		{name: "enterprise", host: "enterprise.beefapi.com"},
	}

	for _, tc := range hosts {
		t.Run("google/"+tc.name, func(t *testing.T) {
			inviter := model.User{Username: "custody-inviter-" + tc.name, AffCode: "G" + tc.name, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&inviter).Error)
			subject := "google-sub-" + tc.name
			providerName := registerLocalGoogleProvider(t, subject)
			state, cookies := generateAttributionState(t, engine, tc.host, "  "+inviter.AffCode+"  ", nil)
			savedState, savedAff, savedAffState := readAttributionSession(t, engine, tc.host, cookies)
			require.Equal(t, state, savedState)
			require.Equal(t, inviter.AffCode, savedAff)
			require.Equal(t, state, savedAffState)

			recorder := completeLocalGoogleOAuth(t, engine, tc.host, providerName, state, cookies)
			require.Equal(t, http.StatusOK, recorder.Code)
			var resp apiEnvelope
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
			require.True(t, resp.Success, resp.Message)

			var stored model.User
			require.NoError(t, db.Where("google_id = ?", subject).First(&stored).Error)
			require.Equal(t, inviter.Id, stored.InviterId)
			if tc.name == "global" {
				require.Equal(t, service.GlobalUserGroup, stored.Group)
			}

			var freshInviter model.User
			require.NoError(t, db.First(&freshInviter, inviter.Id).Error)
			if tc.name == "domestic" {
				require.Equal(t, 100, freshInviter.AffQuota)
				require.Equal(t, 50, stored.Quota)
			} else {
				require.Zero(t, freshInviter.AffQuota, "global/enterprise must not pay domestic inviter signup bonus")
				require.Zero(t, stored.Quota, "global/enterprise must not pay domestic invitee signup bonus")
			}

			// Existing login must not rebind.
			state2, cookies2 := generateAttributionState(t, engine, tc.host, other.AffCode, cookies)
			recorder = completeLocalGoogleOAuth(t, engine, tc.host, providerName, state2, cookies2)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.NoError(t, db.Where("google_id = ?", subject).First(&stored).Error)
			require.Equal(t, inviter.Id, stored.InviterId)

			if tc.name != "domestic" {
				productType := "global_credit"
				if tc.name == "enterprise" {
					productType = model.TopUpProductTypeEnterpriseCredit
				}
				order := &model.TopUp{
					UserId:        stored.Id,
					Amount:        20,
					Money:         20,
					TradeNo:       fmt.Sprintf("aff-freeze-%s-%d", tc.name, stored.Id),
					PaymentMethod: "test",
					Status:        common.TopUpStatusSuccess,
					ProductType:   productType,
				}
				require.NoError(t, db.Create(order).Error)
				require.NoError(t, model.FreezeAffiliateForTopUp(order))
				var freeze model.AffiliateOrderFreeze
				require.NoError(t, db.Where("top_up_id = ?", order.Id).First(&freeze).Error)
				require.Equal(t, inviter.Id, freeze.InviterUserID)
			}
		})

		t.Run("custom/"+tc.name, func(t *testing.T) {
			inviter := model.User{Username: "custody-custom-" + tc.name, AffCode: "C" + tc.name, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&inviter).Error)
			slug, _ := registerLocalCustomProvider(t)
			state, cookies := generateAttributionState(t, engine, tc.host, inviter.AffCode, nil)
			require.NotEmpty(t, state)
			userID, _ := completeCustomOAuth(t, engine, tc.host, slug, "custom-sub-"+tc.name, cookies)
			var stored model.User
			require.NoError(t, db.First(&stored, userID).Error)
			require.Equal(t, inviter.Id, stored.InviterId)
			if tc.name != "domestic" {
				require.Zero(t, stored.Quota)
			}
		})
	}
}

func TestOAuthAttributionStaleSessionCodeDoesNotLeak(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}, &model.UserOAuthBinding{}))
	setupAttributionFlags(t)
	engine := attributionEngine(t)
	inviter := model.User{Username: "stale-inviter", AffCode: "STLE", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	_, cookies := generateAttributionState(t, engine, "beefapi.com", inviter.AffCode, nil)
	state, cookies := generateAttributionState(t, engine, "beefapi.com", "", cookies)
	_, aff, affState := readAttributionSession(t, engine, "beefapi.com", cookies)
	require.Empty(t, aff)
	require.Empty(t, affState)

	providerName := registerLocalGoogleProvider(t, "stale-sub")
	recorder := completeLocalGoogleOAuth(t, engine, "beefapi.com", providerName, state, cookies)
	require.Equal(t, http.StatusOK, recorder.Code)
	var stored model.User
	require.NoError(t, db.Where("google_id = ?", "stale-sub").First(&stored).Error)
	require.Zero(t, stored.InviterId)
}

func TestOAuthAttributionExplicitSecondCodeWins(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}, &model.UserOAuthBinding{}))
	setupAttributionFlags(t)
	engine := attributionEngine(t)
	first := model.User{Username: "first-inviter", AffCode: "AAA1", Status: common.UserStatusEnabled}
	second := model.User{Username: "second-inviter", AffCode: "BBB2", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)

	_, cookies := generateAttributionState(t, engine, "global.beefapi.com", first.AffCode, nil)
	state, cookies := generateAttributionState(t, engine, "global.beefapi.com", second.AffCode, cookies)
	providerName := registerLocalGoogleProvider(t, "switch-sub")
	recorder := completeLocalGoogleOAuth(t, engine, "global.beefapi.com", providerName, state, cookies)
	require.Equal(t, http.StatusOK, recorder.Code)
	var stored model.User
	require.NoError(t, db.Where("google_id = ?", "switch-sub").First(&stored).Error)
	require.Equal(t, second.Id, stored.InviterId)
	require.Zero(t, stored.Quota)
}

func TestOAuthAttributionInvalidStateDoesNotCreateUser(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)
	engine := attributionEngine(t)
	inviter := model.User{Username: "invalid-state-inviter", AffCode: "INVX", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	var usersBefore int64
	require.NoError(t, db.Model(&model.User{}).Count(&usersBefore).Error)

	state, cookies := generateAttributionState(t, engine, "beefapi.com", inviter.AffCode, nil)
	providerName := registerLocalGoogleProvider(t, "invalid-state-sub")
	recorder := completeLocalGoogleOAuth(t, engine, "beefapi.com", providerName, state+"nope", cookies)
	require.Equal(t, http.StatusForbidden, recorder.Code)
	var resp apiEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	require.False(t, resp.Success)

	var usersAfter int64
	require.NoError(t, db.Model(&model.User{}).Count(&usersAfter).Error)
	require.Equal(t, usersBefore, usersAfter)
	require.Error(t, db.Where("google_id = ?", "invalid-state-sub").First(&model.User{}).Error)
}

func TestOAuthAttributionInvalidSessionTypesDoNotPanic(t *testing.T) {
	_ = setupUserManageControllerTestDB(t)
	setupAttributionFlags(t)
	engine := attributionEngine(t)
	req := httptest.NewRequest(http.MethodPost, "https://beefapi.com/test/poison-session", nil)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusOK, recorder.Code)
	cookies := mergeCookies(nil, recorder)

	providerName := registerLocalGoogleProvider(t, "poison-sub")
	callback := httptest.NewRequest(http.MethodGet, "https://beefapi.com/api/oauth/"+providerName+"?code=fake&state=anything", nil)
	addCookies(callback, cookies)
	out := httptest.NewRecorder()
	require.NotPanics(t, func() {
		engine.ServeHTTP(out, callback)
	})
	require.Equal(t, http.StatusForbidden, out.Code)
}

func TestOAuthAttributionLookupFailureDoesNotCreateUnboundUser(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)
	inviter := model.User{Username: "lookup-fail-inviter", AffCode: "LFAIL", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&inviter).Error)

	previous := lookupUserIdByAffCode
	lookupUserIdByAffCode = func(string) (int, error) {
		return 0, errors.New("database unavailable")
	}
	t.Cleanup(func() { lookupUserIdByAffCode = previous })

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "https://beefapi.com/oauth/google", nil)
	var usersBefore int64
	require.NoError(t, db.Model(&model.User{}).Count(&usersBefore).Error)
	_, err := findOrCreateOAuthUser(ctx, &oauth.GoogleProvider{}, &oauth.OAuthUser{ProviderUserID: "lookup-fail-sub"}, affiliateOAuthSession{code: inviter.AffCode})
	require.Error(t, err)
	var usersAfter int64
	require.NoError(t, db.Model(&model.User{}).Count(&usersAfter).Error)
	require.Equal(t, usersBefore, usersAfter)
}

func TestFindOrCreateOAuthUserUnknownCodeStaysUnbound(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AnalyticsEvent{}))
	setupAttributionFlags(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "https://beefapi.com/oauth/google", nil)
	user, err := findOrCreateOAuthUser(ctx, &oauth.GoogleProvider{}, &oauth.OAuthUser{ProviderUserID: "unknown-code-sub"}, affiliateOAuthSession{code: "NOT_FOUND"})
	require.NoError(t, err)
	require.Zero(t, user.InviterId)
}
