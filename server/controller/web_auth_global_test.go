package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWebAuthGlobalSiteOAuthAndIsolation(t *testing.T) {
	env := setupWebAuthHTTPTest(t)
	prevPasswordLogin := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	t.Cleanup(func() { common.PasswordLoginEnabled = prevPasswordLogin })

	// Set a known bcrypt password for proUser so direct-login can be exercised on api.beeftv.ai.
	hashed, err := common.Password2Hash("GlobalPass!2026")
	require.NoError(t, err)
	require.NoError(t, env.db.Model(&model.User{}).Where("id = ?", env.proUser.Id).Update("password", hashed).Error)
	require.NoError(t, env.db.Create(&model.UserWallet{
		UserID: env.proUser.Id,
		Market: model.WalletMarketGlobal,
		Quota:  int(common.QuotaPerUnit) * 10,
	}).Error)

	r := gin.New()
	r.Use(sessions.Sessions("sess_glb", cookie.NewStore([]byte("test-global-web-oauth-secret-key-01"))))
	r.POST("/__test__/login", func(c *gin.Context) {
		var body struct {
			UserID int `json:"user_id"`
		}
		require.NoError(t, c.ShouldBindJSON(&body))
		var u model.User
		require.NoError(t, env.db.First(&u, body.UserID).Error)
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
	webOAuth.Use(middleware.RequireBeefTVSite(), middleware.DisableCache())
	{
		webOAuth.GET("/methods", GetWebAuthMethods)
		webOAuth.POST("/direct-login", DirectLoginWebOAuth)
		webOAuth.POST("/authorize", middleware.UserAuth(), AuthorizeWebOAuth)
		webOAuth.POST("/token", ExchangeWebOAuthToken)
		webOAuth.POST("/revoke", RevokeWebOAuthToken)
	}
	syncGroup := r.Group("/v1/beeftv/sync")
	syncGroup.Use(middleware.TokenAuth(), middleware.RequireBeefTVSite())
	{
		syncGroup.GET("/status", GetCloudSyncStatus)
		syncGroup.POST("/trash/purge", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"success": true}) })
	}

	doJSON := func(host, method, path string, body any, extraHeaders map[string]string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req := httptest.NewRequest(method, "https://"+host+path, &buf)
		req.Host = host
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	secretHeader := map[string]string{webAuthClientSecretHeader: env.secret}

	// 1. Non-BeefTV hosts are rejected with 403 by RequireBeefTVSite.
	for _, host := range []string{"api.beefapi.com", "global.beefapi.com", "beefapi.com", "www.beefapi.com", "beefapi.cn"} {
		rec := doJSON(host, http.MethodGet, "/api/oauth/web/methods", nil, nil, nil)
		require.Equal(t, http.StatusForbidden, rec.Code, host)
	}

	// 2. api.beeftv.ai / beeftv.ai / app.beeftv.ai serve GET /api/oauth/web/methods and hide WeChat.
	prevWeChatEnabled := common.WeChatAuthEnabled
	prevWeChatQR := common.WeChatAccountQRCodeImageURL
	common.WeChatAuthEnabled = true
	common.WeChatAccountQRCodeImageURL = "https://beeftv.cn/wechat.png"
	t.Cleanup(func() {
		common.WeChatAuthEnabled = prevWeChatEnabled
		common.WeChatAccountQRCodeImageURL = prevWeChatQR
	})
	for _, host := range []string{"api.beeftv.ai", "beeftv.ai", "app.beeftv.ai"} {
		methodsRec := doJSON(host, http.MethodGet, "/api/oauth/web/methods", nil, nil, nil)
		require.Equal(t, http.StatusOK, methodsRec.Code, host)
		var methodsBody map[string]any
		require.NoError(t, json.Unmarshal(methodsRec.Body.Bytes(), &methodsBody))
		require.Equal(t, false, methodsBody["wechat_enabled"], host)
		require.Equal(t, "", methodsBody["wechat_qrcode"], host)
	}

	// 3. Direct login on api.beeftv.ai mints a global USD token.
	glbLoginRec := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": webAuthClientID,
		"method":    "password",
		"username":  env.proUser.Username,
		"password":  "GlobalPass!2026",
	}, secretHeader, nil)
	require.Equal(t, http.StatusOK, glbLoginRec.Code, glbLoginRec.Body.String())
	var glbLogin struct {
		AccessToken string `json:"access_token"`
		TokenID     int    `json:"token_id"`
	}
	require.NoError(t, json.Unmarshal(glbLoginRec.Body.Bytes(), &glbLogin))
	var glbToken model.Token
	require.NoError(t, env.db.First(&glbToken, glbLogin.TokenID).Error)
	require.Equal(t, model.WalletMarketGlobal, glbToken.SiteScope)
	require.Equal(t, ratio_setting.GlobalUSDPricebookGroup, glbToken.Group)

	// 4. Global token works on api.beeftv.ai /v1/beeftv/sync/status and is rejected on beeftv.cn.
	glbSyncRec := doJSON("api.beeftv.ai", http.MethodGet, "/v1/beeftv/sync/status", nil, map[string]string{
		"Authorization": "Bearer " + glbLogin.AccessToken,
	}, nil)
	require.Equal(t, http.StatusOK, glbSyncRec.Code, glbSyncRec.Body.String())

	cnMismatchRec := doJSON("beeftv.cn", http.MethodGet, "/v1/beeftv/sync/status", nil, map[string]string{
		"Authorization": "Bearer " + glbLogin.AccessToken,
	}, nil)
	require.Equal(t, http.StatusForbidden, cnMismatchRec.Code, cnMismatchRec.Body.String())

	// 5. Authorize + PKCE exchange on api.beeftv.ai also mints a global USD token.
	loginReq := httptest.NewRequest(http.MethodPost, "https://api.beeftv.ai/__test__/login", bytes.NewBufferString(`{"user_id":`+jsonNumber(env.proUser.Id)+`}`))
	loginReq.Host = "api.beeftv.ai"
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	r.ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusOK, loginRec.Code)
	cookies := loginRec.Result().Cookies()

	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	authRec := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             webAuthClientID,
		"redirect_uri":          env.redirectURI,
		"code_challenge":        pkceChallengeForVerifier(verifier),
		"code_challenge_method": model.WebAuthCodeChallengeS256,
		"state":                 "global_state_123456",
	}, env.authHeaders(env.proUser.Id), cookies)
	require.Equal(t, http.StatusOK, authRec.Code, authRec.Body.String())
	var authBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authBody))
	tokRec := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     webAuthClientID,
		"code":          authBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, secretHeader, nil)
	require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
	var pkceTok struct {
		AccessToken string `json:"access_token"`
		TokenID     int    `json:"token_id"`
	}
	require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &pkceTok))
	var pkceDBToken model.Token
	require.NoError(t, env.db.First(&pkceDBToken, pkceTok.TokenID).Error)
	require.Equal(t, model.WalletMarketGlobal, pkceDBToken.SiteScope)
	require.Equal(t, ratio_setting.GlobalUSDPricebookGroup, pkceDBToken.Group)

	// 6. Enterprise token minted on beeftv.cn stays enterprise-scoped.
	entLoginRec := doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": webAuthClientID,
		"method":    "password",
		"username":  env.proUser.Username,
		"password":  "GlobalPass!2026",
	}, secretHeader, nil)
	require.Equal(t, http.StatusOK, entLoginRec.Code, entLoginRec.Body.String())
	var entLogin struct {
		AccessToken string `json:"access_token"`
		TokenID     int    `json:"token_id"`
	}
	require.NoError(t, json.Unmarshal(entLoginRec.Body.Bytes(), &entLogin))
	var entToken model.Token
	require.NoError(t, env.db.First(&entToken, entLogin.TokenID).Error)
	require.Equal(t, model.WalletMarketEnterprise, entToken.SiteScope)
	require.Equal(t, service.EnterpriseUserGroup, entToken.Group)

	// 7. Free global web session token MUST be marked BeefTVWebManaged and blocked on write routes in English.
	require.NoError(t, env.db.Model(&model.User{}).Where("id = ?", env.freeUser.Id).Update("password", hashed).Error)
	freeLoginRec := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/direct-login", map[string]any{
		"client_id": webAuthClientID,
		"method":    "password",
		"username":  env.freeUser.Username,
		"password":  "GlobalPass!2026",
	}, secretHeader, nil)
	require.Equal(t, http.StatusOK, freeLoginRec.Code, freeLoginRec.Body.String())
	var freeLogin struct {
		AccessToken string `json:"access_token"`
		TokenID     int    `json:"token_id"`
	}
	require.NoError(t, json.Unmarshal(freeLoginRec.Body.Bytes(), &freeLogin))
	freeWriteRec := doJSON("api.beeftv.ai", http.MethodPost, "/v1/beeftv/sync/trash/purge", nil, map[string]string{
		"Authorization": "Bearer " + freeLogin.AccessToken,
	}, nil)
	require.Equal(t, http.StatusForbidden, freeWriteRec.Code, freeWriteRec.Body.String())
	require.Contains(t, freeWriteRec.Body.String(), "web_membership_required")
	require.Contains(t, freeWriteRec.Body.String(), "Your current plan does not include web edition access")

	// 8. Cross-market PKCE exchange (authorize on beeftv.cn -> exchange on api.beeftv.ai) must fail.
	entLoginReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/__test__/login", bytes.NewBufferString(`{"user_id":`+jsonNumber(env.proUser.Id)+`}`))
	entLoginReq.Host = "beeftv.cn"
	entLoginReq.Header.Set("Content-Type", "application/json")
	entLoginCookieRec := httptest.NewRecorder()
	r.ServeHTTP(entLoginCookieRec, entLoginReq)
	require.Equal(t, http.StatusOK, entLoginCookieRec.Code)
	entAuthRec := doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/authorize", map[string]any{
		"client_id":             webAuthClientID,
		"redirect_uri":          env.redirectURI,
		"code_challenge":        pkceChallengeForVerifier(verifier),
		"code_challenge_method": model.WebAuthCodeChallengeS256,
		"state":                 "ent_state_123456",
	}, env.authHeaders(env.proUser.Id), entLoginCookieRec.Result().Cookies())
	require.Equal(t, http.StatusOK, entAuthRec.Code, entAuthRec.Body.String())
	var entAuthBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(entAuthRec.Body.Bytes(), &entAuthBody))
	crossExchange := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/token", map[string]any{
		"client_id":     webAuthClientID,
		"code":          entAuthBody.Code,
		"redirect_uri":  env.redirectURI,
		"code_verifier": verifier,
	}, secretHeader, nil)
	require.Equal(t, http.StatusBadRequest, crossExchange.Code, crossExchange.Body.String())

	// 9. Mismatched global scope + non-global group is rejected with 403.
	badGroupTok := &model.Token{
		UserId:         env.proUser.Id,
		Key:            "globalbadgroup0123456789abcdef01",
		Name:           "bad-global-group",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		SiteScope:      model.WalletMarketGlobal,
		Group:          "default",
	}
	require.NoError(t, env.db.Create(badGroupTok).Error)
	badGroupRec := doJSON("api.beeftv.ai", http.MethodGet, "/v1/beeftv/sync/status", nil, map[string]string{
		"Authorization": "Bearer sk-" + badGroupTok.Key,
	}, nil)
	require.Equal(t, http.StatusForbidden, badGroupRec.Code, badGroupRec.Body.String())

	// 10. Cross-market revocation (by access_token and by token_id) is rejected; same-market revocation succeeds.
	crossRevoke1 := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    webAuthClientID,
		"access_token": entLogin.AccessToken,
	}, secretHeader, nil)
	require.Equal(t, http.StatusForbidden, crossRevoke1.Code)

	crossRevokeByID := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id": webAuthClientID,
		"token_id":  entLogin.TokenID,
		"user_id":   env.proUser.Id,
	}, secretHeader, nil)
	require.Equal(t, http.StatusForbidden, crossRevokeByID.Code)

	crossRevoke2 := doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    webAuthClientID,
		"access_token": glbLogin.AccessToken,
	}, secretHeader, nil)
	require.Equal(t, http.StatusForbidden, crossRevoke2.Code)

	sameRevokeGlb := doJSON("api.beeftv.ai", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    webAuthClientID,
		"access_token": glbLogin.AccessToken,
	}, secretHeader, nil)
	require.Equal(t, http.StatusOK, sameRevokeGlb.Code, sameRevokeGlb.Body.String())

	sameRevokeEnt := doJSON("beeftv.cn", http.MethodPost, "/api/oauth/web/revoke", map[string]any{
		"client_id":    webAuthClientID,
		"access_token": entLogin.AccessToken,
	}, secretHeader, nil)
	require.Equal(t, http.StatusOK, sameRevokeEnt.Code, sameRevokeEnt.Body.String())
}

func jsonNumber(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
