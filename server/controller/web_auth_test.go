package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type webAuthTestEnv struct {
	router       *gin.Engine
	db           *gorm.DB
	secret       string
	secretFile   string
	redirectURI  string
	freeUser     *model.User
	proUser      *model.User
	teamOwner    *model.User
	teamMember   *model.User
	frozenMember *model.User
	team         *model.BeefTVTeam
	syncStore    *controllerMockSyncStore
}

func pkceChallengeForVerifier(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func setupWebAuthHTTPTest(t *testing.T) *webAuthTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","enterprise":"BeefTV"}`))

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	if sqlDB, sqlErr := db.DB(); sqlErr == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.Token{},
		&model.DesktopAuthDevice{},
		&model.WebAuthCode{},
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncCanvasRevision{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
		&model.CloudSyncUserPreferences{},
		&model.CloudSyncCanvasSession{},
	))
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	syncStore := newControllerMockSyncStore()
	restoreSync := service.SetCloudSyncStoreForTest(syncStore, &service.CloudSyncConfig{
		AccessMode:                  service.CloudSyncAccessModeOpen,
		DefaultQuotaBytes:           1 << 30,
		DefaultMonthlyDownloadBytes: 5 << 30,
		MaxBlobBytes:                500 << 20,
		MaxCanvasesPerUser:          200,
		MaxCanvasJSONBytes:          16 << 20,
		TrashRetentionSeconds:       86400,
	})

	secret := "WebOAuthClientSecret2026ForServerToServerExchange01"
	secretFile := filepath.Join(t.TempDir(), "web_client_secret")
	require.NoError(t, os.WriteFile(secretFile, []byte(secret+"\n"), 0600))
	redirectURI := "https://web.beeftv.cn/api/auth/callback"
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET", "")
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET_FILE", secretFile)
	t.Setenv("BEEFTV_WEB_ALLOWED_REDIRECT_URIS", redirectURI+",http://127.0.0.1:3000/api/auth/callback")

	createUser := func(id int, name string) *model.User {
		u := &model.User{
			Id:          id,
			Username:    name,
			DisplayName: name,
			Email:       name + "@example.com",
			AffCode:     "aff_" + name,
			Group:       "default",
			Role:        common.RoleCommonUser,
			Status:      common.UserStatusEnabled,
		}
		require.NoError(t, db.Create(u).Error)
		return u
	}

	freeUser := createUser(201, "free_user")
	proUser := createUser(202, "pro_user")
	teamOwner := createUser(203, "team_owner")
	teamMember := createUser(204, "team_member")
	frozenMember := createUser(205, "frozen_member")

	now := time.Now()
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       proUser.Id,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, now)
	require.NoError(t, err)

	team, _, err := model.CreateBeefTVTeamForAdmin(teamOwner.Id, "Studio Web", 5, 30, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleRootUser,
		TeamPublicID:     team.PublicID,
		TargetUserID:     teamMember.Id,
		Role:             model.BeefTVTeamRoleMember,
		CloudSyncEnabled: true,
	}, now)
	require.NoError(t, err)
	_, _, err = model.AdminAddBeefTVTeamMember(model.AdminAddBeefTVTeamMemberParams{
		ActorRole:        common.RoleRootUser,
		TeamPublicID:     team.PublicID,
		TargetUserID:     frozenMember.Id,
		Role:             model.BeefTVTeamRoleMember,
		CloudSyncEnabled: true,
	}, now)
	require.NoError(t, err)
	frozenStatus := model.BeefTVTeamMemberStatusFrozen
	_, err = model.AdminUpdateBeefTVTeamMember(common.RoleRootUser, team.PublicID, frozenMember.Id, nil, &frozenStatus, nil, nil)
	require.NoError(t, err)

	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("web-auth-test-session-secret-0123456789"))))
	r.POST("/test/login", func(c *gin.Context) {
		var body struct {
			UserID int `json:"user_id"`
		}
		require.NoError(t, c.ShouldBindJSON(&body))
		var u model.User
		require.NoError(t, db.First(&u, body.UserID).Error)
		sess := sessions.Default(c)
		sess.Set("id", u.Id)
		sess.Set("username", u.Username)
		sess.Set("role", u.Role)
		sess.Set("status", u.Status)
		sess.Set("group", u.Group)
		require.NoError(t, sess.Save())
		c.Status(http.StatusOK)
	})
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	webOAuth := r.Group("/api/oauth/web")
	webOAuth.Use(middleware.RequireEnterpriseSite(), middleware.DisableCache())
	{
		webOAuth.GET("/methods", GetWebAuthMethods)
		webOAuth.POST("/direct-login", DirectLoginWebOAuth)
		webOAuth.POST("/authorize", middleware.UserAuth(), AuthorizeWebOAuth)
		webOAuth.POST("/token", ExchangeWebOAuthToken)
		webOAuth.POST("/revoke", RevokeWebOAuthToken)
	}
	syncGroup := r.Group("/v1/beeftv/sync")
	syncGroup.Use(middleware.TokenAuth(), middleware.RequireEnterpriseSite())
	{
		syncGroup.GET("/status", GetCloudSyncStatus)
		syncGroup.POST("/blobs/presign-download", PresignCloudSyncBlobDownload)
	}

	t.Cleanup(func() {
		restoreSync()
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})

	return &webAuthTestEnv{
		router:       r,
		db:           db,
		secret:       secret,
		secretFile:   secretFile,
		redirectURI:  redirectURI,
		freeUser:     freeUser,
		proUser:      proUser,
		teamOwner:    teamOwner,
		teamMember:   teamMember,
		frozenMember: frozenMember,
		team:         team,
		syncStore:    syncStore,
	}
}

func (e *webAuthTestEnv) authHeaders(userID int) map[string]string {
	return map[string]string{
		"New-Api-User": strconv.Itoa(userID),
	}
}

func (e *webAuthTestEnv) loginCookies(t *testing.T, host string, userID int) []*http.Cookie {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"user_id": userID})
	req := httptest.NewRequest(http.MethodPost, "https://"+host+"/test/login", bytes.NewReader(raw))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Result().Cookies()
}

func (e *webAuthTestEnv) doJSON(host, method, path string, body any, cookies []*http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "https://"+host+path, reader)
	req.Host = host
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestWebOAuthPKCEFlowMembershipGateAndRevoke(t *testing.T) {
	env := setupWebAuthHTTPTest(t)
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := pkceChallengeForVerifier(verifier)

	// 1. Non-enterprise host rejected by RequireEnterpriseSite.
	nonEntRec := env.doJSON("api.beefapi.com", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id": "beeftv-web",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusForbidden, nonEntRec.Code)

	// 2. Unauthenticated /authorize rejected with 401.
	unauthRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, nil, nil)
	require.Equal(t, http.StatusUnauthorized, unauthRec.Code)

	// 3. Free user rejected with 403 web_membership_required and Cache-Control: no-store.
	freeCookies := env.loginCookies(t, "beeftv.cn", env.freeUser.Id)
	freeRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "st_free",
	}, freeCookies, env.authHeaders(env.freeUser.Id))
	require.Equal(t, http.StatusForbidden, freeRec.Code, freeRec.Body.String())
	require.Contains(t, freeRec.Header().Get("Cache-Control"), "no-store")
	require.Contains(t, freeRec.Body.String(), `"web_membership_required"`)

	// 4. Frozen Studio team member also rejected with 403 web_membership_required.
	frozenCookies := env.loginCookies(t, "beeftv.cn", env.frozenMember.Id)
	frozenRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, frozenCookies, env.authHeaders(env.frozenMember.Id))
	require.Equal(t, http.StatusForbidden, frozenRec.Code)
	require.Contains(t, frozenRec.Body.String(), `"web_membership_required"`)

	// 5. Validation checks on /authorize (bad client_id, unallowlisted redirect_uri, non-exact path, plain method, short challenge).
	proCookies := env.loginCookies(t, "beeftv.cn", env.proUser.Id)
	for name, payload := range map[string]map[string]any{
		"bad_client": {"client_id": "other", "redirect_uri": env.redirectURI, "code_challenge": challenge, "code_challenge_method": "S256"},
		"bad_uri":    {"client_id": "beeftv-web", "redirect_uri": "https://evil.example/cb", "code_challenge": challenge, "code_challenge_method": "S256"},
		"subpath":    {"client_id": "beeftv-web", "redirect_uri": env.redirectURI + "/extra", "code_challenge": challenge, "code_challenge_method": "S256"},
		"bad_method": {"client_id": "beeftv-web", "redirect_uri": env.redirectURI, "code_challenge": challenge, "code_challenge_method": "plain"},
		"bad_chal":   {"client_id": "beeftv-web", "redirect_uri": env.redirectURI, "code_challenge": "too-short", "code_challenge_method": "S256"},
	} {
		rec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", payload, proCookies, env.authHeaders(env.proUser.Id))
		require.Equal(t, http.StatusBadRequest, rec.Code, "case %s: %s", name, rec.Body.String())
	}

	// Explicitly allowlisted loopback HTTP redirect_uri works.
	loopbackAuth := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          "http://127.0.0.1:3000/api/auth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "loop_state",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusOK, loopbackAuth.Code, loopbackAuth.Body.String())

	// 6. Pro user authorize -> 200 {code, state, redirect_uri, expires_in}.
	authRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "state_pro_123",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusOK, authRec.Code, authRec.Body.String())
	require.Contains(t, authRec.Header().Get("Cache-Control"), "no-store")
	var authBody struct {
		Code        string `json:"code"`
		State       string `json:"state"`
		RedirectURI string `json:"redirect_uri"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authBody))
	require.NotEmpty(t, authBody.Code)
	require.Equal(t, "state_pro_123", authBody.State)
	require.Equal(t, env.redirectURI, authBody.RedirectURI)
	require.Equal(t, int64(120), authBody.ExpiresIn)

	// 7. /token checks: invalid secret (401), PKCE mismatch (400), redirect_uri mismatch (400).
	badSecretRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: "wrong-secret"})
	require.Equal(t, http.StatusUnauthorized, badSecretRec.Code)

	wrongVerifier := "wrongVerifier_0123456789abcdefghijklmnopqrstuvwxyz012345"
	badPKCERec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": wrongVerifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusBadRequest, badPKCERec.Code)
	require.Contains(t, badPKCERec.Body.String(), `"invalid_grant"`)

	badURIRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  "http://127.0.0.1:3000/api/auth/callback",
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusBadRequest, badURIRec.Code)
	require.Contains(t, badURIRec.Body.String(), `"invalid_grant"`)

	// 8. Valid /token exchange succeeds and minted token works against /v1/beeftv/sync/status.
	tokRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
	require.Contains(t, tokRec.Header().Get("Cache-Control"), "no-store")
	var tokBody struct {
		AccessToken string                           `json:"access_token"`
		TokenID     int                              `json:"token_id"`
		User        map[string]any                   `json:"user"`
		Membership  *model.EffectiveBeefTVMembership `json:"membership"`
		Spaces      []service.CloudSyncSpaceSummary  `json:"spaces"`
	}
	require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &tokBody))
	require.True(t, strings.HasPrefix(tokBody.AccessToken, "sk-"))
	require.Positive(t, tokBody.TokenID)
	require.NotNil(t, tokBody.Membership)
	require.Equal(t, model.BeefTVPlanPro, tokBody.Membership.PlanCode)
	require.True(t, tokBody.Membership.WebAccessEnabled)
	require.Equal(t, 60, tokBody.Membership.MonthlyCloudExportMinutes)
	require.NotEmpty(t, tokBody.Spaces)
	require.True(t, tokBody.Spaces[0].WebAccessEnabled)

	// Replay of already-used code fails with 400 invalid_grant.
	replayRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusBadRequest, replayRec.Code)
	require.Contains(t, replayRec.Body.String(), `"invalid_grant"`)

	// Minted sk- token authenticates /v1/beeftv/sync/status cleanly.
	syncStatusRec := env.doJSON("beeftv.cn", http.MethodGet, "/v1/beeftv/sync/status", nil, nil, map[string]string{
		"Authorization": "Bearer " + tokBody.AccessToken,
	})
	require.Equal(t, http.StatusOK, syncStatusRec.Code, syncStatusRec.Body.String())
	require.Contains(t, syncStatusRec.Body.String(), `"web_access_enabled":true`)

	// HTTP /blobs/presign-download rejects invalid mode with 400.
	badModeRec := env.doJSON("beeftv.cn", http.MethodPost, "/v1/beeftv/sync/blobs/presign-download", map[string]any{
		"sha256s": []string{strings.Repeat("a", 64)},
		"mode":    "bogus",
	}, nil, map[string]string{
		"Authorization": "Bearer " + tokBody.AccessToken,
	})
	require.Equal(t, http.StatusBadRequest, badModeRec.Code)
	require.Contains(t, badModeRec.Body.String(), `"invalid_request"`)

	// 9. Revoke invalidates token; second revoke is idempotent; cannot revoke non-web API key.
	nonWebKey, err := common.GenerateKey()
	require.NoError(t, err)
	nonWebTok := &model.Token{
		UserId:         env.proUser.Id,
		Name:           "manual-desktop-key",
		Key:            nonWebKey,
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, env.db.Create(nonWebTok).Error)
	revokeNonWeb := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    "beeftv-web",
		"access_token": "sk-" + nonWebKey,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusForbidden, revokeNonWeb.Code)

	revokeBadSecret := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"access_token": tokBody.AccessToken,
	}, nil, map[string]string{webAuthClientSecretHeader: "wrong"})
	require.Equal(t, http.StatusUnauthorized, revokeBadSecret.Code)

	revokeRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    "beeftv-web",
		"access_token": tokBody.AccessToken,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, revokeRec.Code)
	require.Contains(t, revokeRec.Body.String(), `"revoked":true`)

	afterRevokeSync := env.doJSON("beeftv.cn", http.MethodGet, "/v1/beeftv/sync/status", nil, nil, map[string]string{
		"Authorization": "Bearer " + tokBody.AccessToken,
	})
	require.Equal(t, http.StatusUnauthorized, afterRevokeSync.Code)

	revokeAgain := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"access_token": tokBody.AccessToken,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, revokeAgain.Code)
	require.Contains(t, revokeAgain.Body.String(), `"revoked":false`)

	// 10. Studio active team member flow + spaces projection.
	memberCookies := env.loginCookies(t, "beeftv.cn", env.teamMember.Id)
	memberAuth := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "studio_member",
	}, memberCookies, env.authHeaders(env.teamMember.Id))
	require.Equal(t, http.StatusOK, memberAuth.Code)
	var memberAuthBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(memberAuth.Body.Bytes(), &memberAuthBody))

	memberTok := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          memberAuthBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, memberTok.Code, memberTok.Body.String())
	var memberTokBody struct {
		Spaces []service.CloudSyncSpaceSummary `json:"spaces"`
	}
	require.NoError(t, json.Unmarshal(memberTok.Body.Bytes(), &memberTokBody))
	require.Len(t, memberTokBody.Spaces, 2)
	require.Equal(t, model.BeefTVPlanFree, memberTokBody.Spaces[0].PlanCode)
	require.False(t, memberTokBody.Spaces[0].WebAccessEnabled)
	require.Equal(t, model.BeefTVPlanStudio, memberTokBody.Spaces[1].PlanCode)
	require.True(t, memberTokBody.Spaces[1].WebAccessEnabled)
	require.Equal(t, 300, memberTokBody.Spaces[1].MonthlyCloudExportMinutes)
}

func TestWebOAuthConcurrentReplayDowngradeExpiryAndFailClosedConfig(t *testing.T) {
	env := setupWebAuthHTTPTest(t)
	verifier := "concurrentVerifier_0123456789abcdefghijklmnopqrstuvwxyz"
	challenge := pkceChallengeForVerifier(verifier)
	proCookies := env.loginCookies(t, "beeftv.cn", env.proUser.Id)

	// 1. Concurrent replay on /token -> strictly 1 succeeds, others get 400 invalid_grant.
	authRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusOK, authRec.Code)
	var authBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authBody))

	const workers = 8
	codes := make(chan int, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
				"client_id":     "beeftv-web",
				"code":          authBody.Code,
				"redirect_uri":  env.redirectURI,
				"code_verifier": verifier,
			}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
			codes <- rec.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)

	okCount := 0
	badCount := 0
	for code := range codes {
		if code == http.StatusOK {
			okCount++
		} else if code == http.StatusBadRequest {
			badCount++
		} else {
			t.Fatalf("unexpected status code in concurrent replay: %d", code)
		}
	}
	require.Equal(t, 1, okCount)
	require.Equal(t, workers-1, badCount)

	// 2. Expired code is rejected with 400 invalid_grant.
	authRec2 := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusOK, authRec2.Code)
	var authBody2 struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(authRec2.Body.Bytes(), &authBody2))
	require.NoError(t, env.db.Model(&model.WebAuthCode{}).
		Where("code_hash = ?", model.HashWebAuthCode(authBody2.Code)).
		Update("expires_time", time.Now().Add(-10*time.Second).Unix()).Error)
	expiredRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody2.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusBadRequest, expiredRec.Code)
	require.Contains(t, expiredRec.Body.String(), `"invalid_grant"`)

	// 3. Member frozen between /authorize and /token -> 403 web_membership_required.
	memberCookies := env.loginCookies(t, "beeftv.cn", env.teamMember.Id)
	memberAuth := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, memberCookies, env.authHeaders(env.teamMember.Id))
	require.Equal(t, http.StatusOK, memberAuth.Code)
	var memberAuthBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(memberAuth.Body.Bytes(), &memberAuthBody))

	frozenStatus := model.BeefTVTeamMemberStatusFrozen
	_, err := model.AdminUpdateBeefTVTeamMember(common.RoleRootUser, env.team.PublicID, env.teamMember.Id, nil, &frozenStatus, nil, nil)
	require.NoError(t, err)

	downgradedRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          memberAuthBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusForbidden, downgradedRec.Code)
	require.Contains(t, downgradedRec.Body.String(), `"web_membership_required"`)

	// 4. Fail-closed env checks: unset redirect allowlist, unset secret file, or plaintext secret -> 503.
	t.Setenv("BEEFTV_WEB_ALLOWED_REDIRECT_URIS", "")
	noAllowlistRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusServiceUnavailable, noAllowlistRec.Code)

	t.Setenv("BEEFTV_WEB_ALLOWED_REDIRECT_URIS", "http://evil.example/cb")
	badSchemeAllowlistRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          "http://evil.example/cb",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusServiceUnavailable, badSchemeAllowlistRec.Code)

	t.Setenv("BEEFTV_WEB_CLIENT_SECRET_FILE", "")
	noSecretRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          "any",
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusServiceUnavailable, noSecretRec.Code)

	t.Setenv("BEEFTV_WEB_CLIENT_SECRET", "plaintext-disallowed-secret-value-0123456789")
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET_FILE", env.secretFile)
	plainSecretRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          "any",
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: "plaintext-disallowed-secret-value-0123456789"})
	require.Equal(t, http.StatusServiceUnavailable, plainSecretRec.Code)
}

func TestWebOAuthTokenTTLRetentionAndProvenanceRevocation(t *testing.T) {
	env := setupWebAuthHTTPTest(t)
	verifier := "provenanceVerifier_0123456789abcdefghijklmnopqrstuvwxyz"
	challenge := pkceChallengeForVerifier(verifier)
	proCookies := env.loginCookies(t, "beeftv.cn", env.proUser.Id)

	issueAndExchange := func(state string) (int, string) {
		authRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
			"client_id":             "beeftv-web",
			"redirect_uri":          env.redirectURI,
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"state":                 state,
		}, proCookies, env.authHeaders(env.proUser.Id))
		require.Equal(t, http.StatusOK, authRec.Code, authRec.Body.String())
		var authBody struct {
			Code string `json:"code"`
		}
		require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authBody))

		tokRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
			"client_id":     "beeftv-web",
			"code":          authBody.Code,
			"redirect_uri":  env.redirectURI,
			"code_verifier": verifier,
		}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
		require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
		var tokBody struct {
			AccessToken string `json:"access_token"`
			TokenID     int    `json:"token_id"`
		}
		require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &tokBody))
		require.NotZero(t, tokBody.TokenID)
		require.True(t, strings.HasPrefix(tokBody.AccessToken, "sk-"))
		return tokBody.TokenID, tokBody.AccessToken
	}

	// 1. Default bounded TTL (~7 days) and clamped BEEFTV_WEB_TOKEN_TTL_SECONDS.
	defaultTokID, _ := issueAndExchange("ttl-default")
	var defaultTok model.Token
	require.NoError(t, env.db.Where("id = ?", defaultTokID).First(&defaultTok).Error)
	require.Equal(t, int64(model.WebAuthDefaultTokenTTLSeconds), defaultTok.ExpiredTime-defaultTok.CreatedTime)
	require.Greater(t, defaultTok.ExpiredTime, time.Now().Unix())

	t.Setenv("BEEFTV_WEB_TOKEN_TTL_SECONDS", "120")
	minTokID, _ := issueAndExchange("ttl-min")
	var minTok model.Token
	require.NoError(t, env.db.Where("id = ?", minTokID).First(&minTok).Error)
	require.Equal(t, int64(model.WebAuthMinTokenTTLSeconds), minTok.ExpiredTime-minTok.CreatedTime)

	t.Setenv("BEEFTV_WEB_TOKEN_TTL_SECONDS", "99999999")
	maxTokID, _ := issueAndExchange("ttl-max")
	var maxTok model.Token
	require.NoError(t, env.db.Where("id = ?", maxTokID).First(&maxTok).Error)
	require.Equal(t, int64(model.WebAuthMaxTokenTTLSeconds), maxTok.ExpiredTime-maxTok.CreatedTime)
	t.Setenv("BEEFTV_WEB_TOKEN_TTL_SECONDS", "")

	// 2. Expired Web OAuth token is pruned and 8 repeated logins keep active Web OAuth tokens <= 5.
	expiredKey, err := common.GenerateKey()
	require.NoError(t, err)
	now := time.Now().Unix()
	expiredTok := &model.Token{
		UserId:         env.proUser.Id,
		Name:           model.WebAuthTokenNamePrefix + "expired",
		Key:            expiredKey,
		CreatedTime:    now - 7200,
		AccessedTime:   now - 7200,
		ExpiredTime:    now - 60,
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, env.db.Create(expiredTok).Error)
	require.NoError(t, env.db.Create(&model.WebAuthCode{
		CodeHash:            model.HashWebAuthCode("expired-seed-code-" + strconv.Itoa(expiredTok.Id)),
		UserID:              env.proUser.Id,
		ClientID:            model.WebAuthBeefTVClientID,
		RedirectURI:         env.redirectURI,
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
		TokenID:             expiredTok.Id,
		ExpiresTime:         now - 3600,
		UsedTime:            now - 7200,
		CreatedTime:         now - 7200,
	}).Error)

	var lastID int
	var lastRawToken string
	for i := 0; i < 8; i++ {
		lastID, lastRawToken = issueAndExchange("repeat-" + strconv.Itoa(i))
	}

	// Expired token row was pruned (soft-deleted).
	var expiredRemaining int64
	require.NoError(t, env.db.Model(&model.Token{}).Where("id = ?", expiredTok.Id).Count(&expiredRemaining).Error)
	require.Zero(t, expiredRemaining)

	// Active Web OAuth tokens for proUser are capped at WebAuthMaxActiveTokensPerUser (5).
	var userTokenIDs []int
	require.NoError(t, env.db.Model(&model.Token{}).Where("user_id = ?", env.proUser.Id).Pluck("id", &userTokenIDs).Error)
	managedIDs, err := model.GetBeefTVManagedTokenIDs(env.proUser.Id, userTokenIDs)
	require.NoError(t, err)
	require.True(t, managedIDs[lastID])
	require.Len(t, managedIDs, model.WebAuthMaxActiveTokensPerUser)

	// 3. Provenance-based revocation & managed token checks:
	// 3a) Renaming minted Web OAuth token in DB does NOT break revocation or managed status.
	require.NoError(t, env.db.Model(&model.Token{}).Where("id = ?", lastID).Update("name", "user-renamed-token").Error)
	managed, err := model.IsBeefTVManagedToken(lastID, env.proUser.Id)
	require.NoError(t, err)
	require.True(t, managed)

	revokeRenamed := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    "beeftv-web",
		"access_token": lastRawToken,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, revokeRenamed.Code, revokeRenamed.Body.String())
	require.Contains(t, revokeRenamed.Body.String(), `"revoked":true`)

	// 3b) Manually created enterprise token spoofing "beeftv-web:" prefix is NOT managed and CANNOT be revoked.
	spoofKey, err := common.GenerateKey()
	require.NoError(t, err)
	spoofTok := &model.Token{
		UserId:         env.proUser.Id,
		Name:           model.WebAuthTokenNamePrefix + "spoof",
		Key:            spoofKey,
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, env.db.Create(spoofTok).Error)

	spoofManaged, err := model.IsBeefTVManagedToken(spoofTok.Id, env.proUser.Id)
	require.NoError(t, err)
	require.False(t, spoofManaged)
	managedIDsAfter, err := model.GetBeefTVManagedTokenIDs(env.proUser.Id, []int{spoofTok.Id})
	require.NoError(t, err)
	require.False(t, managedIDsAfter[spoofTok.Id])

	revokeSpoof := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    "beeftv-web",
		"access_token": "sk-" + spoofKey,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusForbidden, revokeSpoof.Code, revokeSpoof.Body.String())

	var spoofReloaded model.Token
	require.NoError(t, env.db.Where("id = ?", spoofTok.Id).First(&spoofReloaded).Error)
	require.Equal(t, common.TokenStatusEnabled, spoofReloaded.Status)
}

func TestWebOAuthTokenAcceptedByBeefTVConnectionAndTopUpRoutes(t *testing.T) {
	env := setupWebAuthHTTPTest(t)
	v1BeefTV := env.router.Group("/v1/beeftv")
	v1BeefTV.Use(middleware.TokenAuth(), middleware.RequireEnterpriseSite())
	{
		v1BeefTV.GET("/connection", GetBeefTVConnection)
		v1BeefTV.GET("/topup/info", GetBeefTVTopUpInfo)
		v1BeefTV.GET("/membership", GetDesktopBeefTVMembership)
	}

	proCookies := env.loginCookies(t, "beeftv.cn", env.proUser.Id)
	verifier := "web_conn_verifier_0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	authRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          env.redirectURI,
		"code_challenge":        pkceChallengeForVerifier(verifier),
		"code_challenge_method": "S256",
		"state":                 "conn-test",
	}, proCookies, env.authHeaders(env.proUser.Id))
	require.Equal(t, http.StatusOK, authRec.Code, authRec.Body.String())
	var authResp struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authResp))

	tokRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     "beeftv-web",
		"code":          authResp.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
	var tokResp struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &tokResp))
	require.NotEmpty(t, tokResp.AccessToken)

	// Web OAuth token is accepted on connection, topup/info, and membership.
	for _, route := range []string{"/v1/beeftv/connection", "/v1/beeftv/topup/info", "/v1/beeftv/membership"} {
		rec := env.doJSON("beeftv.cn", http.MethodGet, route, nil, nil, map[string]string{
			"Authorization": "Bearer " + tokResp.AccessToken,
		})
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", route, rec.Body.String())
	}

	// Raw manually created enterprise API key MUST still be rejected with 403 desktop_token_required.
	rawKey, err := common.GenerateKey()
	require.NoError(t, err)
	rawTok := &model.Token{
		UserId:         env.proUser.Id,
		Name:           "raw-api-key",
		Key:            rawKey,
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		Group:          service.EnterpriseUserGroup,
		SiteScope:      model.WalletMarketEnterprise,
	}
	require.NoError(t, env.db.Create(rawTok).Error)
	for _, route := range []string{"/v1/beeftv/connection", "/v1/beeftv/topup/info", "/v1/beeftv/membership"} {
		rec := env.doJSON("beeftv.cn", http.MethodGet, route, nil, nil, map[string]string{
			"Authorization": "Bearer sk-" + rawKey,
		})
		require.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", route, rec.Body.String())
		require.Contains(t, rec.Body.String(), "desktop_token_required")
	}
}

func TestWebAuthDirectLoginAndMethods(t *testing.T) {
	env := setupWebAuthHTTPTest(t)
	require.NoError(t, env.db.AutoMigrate(&model.TwoFA{}, &model.UserIdentityClaim{}))

	prevPwdLogin := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	t.Cleanup(func() { common.PasswordLoginEnabled = prevPwdLogin })

	hashedPro, err := common.Password2Hash("pro-pass-123")
	require.NoError(t, err)
	require.NoError(t, env.db.Model(env.proUser).Update("password", hashedPro).Error)

	hashedFree, err := common.Password2Hash("free-pass-123")
	require.NoError(t, err)
	require.NoError(t, env.db.Model(env.freeUser).Update("password", hashedFree).Error)

	// 1. Methods endpoint reports enabled methods cleanly.
	methodsRec := env.doJSON("beeftv.cn", http.MethodGet, "/api/oauth/web/methods", nil, nil, nil)
	require.Equal(t, http.StatusOK, methodsRec.Code, methodsRec.Body.String())
	require.Contains(t, methodsRec.Body.String(), `"password_enabled":true`)
	require.Contains(t, methodsRec.Body.String(), `"phone_sms_enabled":false`)

	// 2. Bad client secret fails with 401.
	badSecretRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  env.proUser.Username,
		"password":  "pro-pass-123",
	}, nil, map[string]string{webAuthClientSecretHeader: "wrong-secret"})
	require.Equal(t, http.StatusUnauthorized, badSecretRec.Code)

	// 3. Wrong password returns 401 invalid_credentials.
	wrongPwdRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  env.proUser.Username,
		"password":  "bad-password",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusUnauthorized, wrongPwdRec.Code)
	require.Contains(t, wrongPwdRec.Body.String(), "invalid_credentials")

	// 4. Pro user succeeds and mints a revocable Web OAuth token.
	proRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  env.proUser.Email,
		"password":  "pro-pass-123",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, proRec.Code, proRec.Body.String())
	var proResp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		TokenID     int    `json:"token_id"`
		Membership  struct {
			WebAccessEnabled bool `json:"web_access_enabled"`
		} `json:"membership"`
	}
	require.NoError(t, json.Unmarshal(proRec.Body.Bytes(), &proResp))
	require.True(t, strings.HasPrefix(proResp.AccessToken, "sk-"))
	require.Equal(t, "Bearer", proResp.TokenType)
	require.Greater(t, proResp.ExpiresIn, int64(0))
	require.True(t, proResp.Membership.WebAccessEnabled)

	// Verify per-account brute-force failure lockout on direct-login (5 failures -> 6th returns 429).
	for i := 0; i < webDirectLoginMaxFailureCount; i++ {
		badPassRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
			"client_id": "beeftv-web",
			"method":    "password",
			"username":  env.proUser.Username,
			"password":  "wrong-password-attempt",
		}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
		require.Equal(t, http.StatusUnauthorized, badPassRec.Code)
	}
	lockedRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  strings.ToUpper(env.proUser.Username),
		"password":  "pro-pass-123",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusTooManyRequests, lockedRec.Code)
	require.Contains(t, lockedRec.Body.String(), "too_many_requests")
	clearWebDirectLoginFailures(t.Context(), env.proUser.Username)

	// Verify in-memory failure map stays bounded when flooded with long unique usernames.
	for i := 0; i < webDirectLoginMaxMemoryEntries+64; i++ {
		recordWebDirectLoginFailure(t.Context(), fmt.Sprintf("flood_%05d_%s", i, strings.Repeat("x", 300)))
	}
	webDirectLoginFailMu.Lock()
	floodStoreSize := len(webDirectLoginFailStore)
	webDirectLoginFailStore = map[string][]int64{}
	webDirectLoginFailMu.Unlock()
	require.LessOrEqual(t, floodStoreSize, webDirectLoginMaxMemoryEntries)

	revokeRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id": "beeftv-web",
		"token_id":  proResp.TokenID,
		"user_id":   env.proUser.Id,
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, revokeRec.Code, revokeRec.Body.String())
	require.Contains(t, revokeRec.Body.String(), `"revoked":true`)

	// 5. Free user succeeds so Web BFF can render Cursor-style locked workspace with identity, reporting web_access_enabled=false.
	freeRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  env.freeUser.Username,
		"password":  "free-pass-123",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusOK, freeRec.Code, freeRec.Body.String())
	var freeResp struct {
		Membership struct {
			WebAccessEnabled bool `json:"web_access_enabled"`
		} `json:"membership"`
	}
	require.NoError(t, json.Unmarshal(freeRec.Body.Bytes(), &freeResp))
	require.False(t, freeResp.Membership.WebAccessEnabled)

	// 6. Account with 2FA enabled returns 403 two_fa_required.
	twoFA := &model.TwoFA{UserId: env.proUser.Id, IsEnabled: true, Secret: "JBSWY3DPEHPK3PXP"}
	require.NoError(t, env.db.Create(twoFA).Error)
	twoFARec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  env.proUser.Username,
		"password":  "pro-pass-123",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusForbidden, twoFARec.Code, twoFARec.Body.String())
	require.Contains(t, twoFARec.Body.String(), "two_fa_required")

	// 7. Disabled account returns 403 user_disabled.
	require.NoError(t, env.db.Model(env.freeUser).Update("status", common.UserStatusDisabled).Error)
	disabledRec := env.doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": "beeftv-web",
		"method":    "password",
		"username":  env.freeUser.Username,
		"password":  "free-pass-123",
	}, nil, map[string]string{webAuthClientSecretHeader: env.secret})
	require.Equal(t, http.StatusForbidden, disabledRec.Code, disabledRec.Body.String())
	require.Contains(t, disabledRec.Body.String(), "user_disabled")
}
