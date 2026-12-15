package router

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWebOAuthRouterWiringAndEndToEndExchange(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	prevGlobalLimit := common.GlobalApiRateLimitEnable
	prevGlobalLimitNum := common.GlobalApiRateLimitNum
	prevGlobalLimitDur := common.GlobalApiRateLimitDuration
	prevServerAddr := system_setting.ServerAddress

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 3
	common.GlobalApiRateLimitDuration = 60
	system_setting.ServerAddress = ""

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","enterprise":"BeefTV"}`))

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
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
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
	))
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
		common.GlobalApiRateLimitEnable = prevGlobalLimit
		common.GlobalApiRateLimitNum = prevGlobalLimitNum
		common.GlobalApiRateLimitDuration = prevGlobalLimitDur
		system_setting.ServerAddress = prevServerAddr
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	secret := "RouterWebOAuthClientSecret2026ForExchangeTest01"
	secretFile := filepath.Join(t.TempDir(), "web_secret")
	require.NoError(t, os.WriteFile(secretFile, []byte(secret+"\n"), 0600))
	redirectURI := "https://web.beeftv.cn/api/auth/callback"
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET", "")
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET_FILE", secretFile)
	t.Setenv("BEEFTV_WEB_ALLOWED_REDIRECT_URIS", redirectURI)

	proUser := model.User{
		Id:          70101,
		Username:    "router_pro",
		DisplayName: "Router Pro",
		Email:       "router_pro@example.com",
		AffCode:     "aff_rp",
		Group:       "default",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&proUser).Error)
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       proUser.Id,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, time.Now())
	require.NoError(t, err)

	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("router-web-auth-secret-0123456789"))))
	r.GET("/set-session", func(c *gin.Context) {
		sess := sessions.Default(c)
		sess.Set("id", proUser.Id)
		sess.Set("username", proUser.Username)
		sess.Set("role", proUser.Role)
		sess.Set("status", proUser.Status)
		sess.Set("group", proUser.Group)
		require.NoError(t, sess.Save())
		c.Status(http.StatusNoContent)
	})
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetApiRouter(r)
	SetDashboardRouter(r)

	loginReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/set-session", nil)
	loginRec := httptest.NewRecorder()
	r.ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusNoContent, loginRec.Code)
	cookies := loginRec.Result().Cookies()

	verifier := "routerVerifier_0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// Non-enterprise host blocked by RequireEnterpriseSite.
	nonEntReq := httptest.NewRequest(http.MethodPost, "https://api.beefapi.com/api/oauth/web/token", bytes.NewBufferString(`{"client_id":"beeftv-web"}`))
	nonEntReq.Header.Set("Content-Type", "application/json")
	nonEntRec := httptest.NewRecorder()
	r.ServeHTTP(nonEntRec, nonEntReq)
	require.Equal(t, http.StatusForbidden, nonEntRec.Code)

	// Authorize -> Token -> Revoke via real router.
	authPayload, _ := json.Marshal(map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "s_router",
	})
	authReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/authorize", bytes.NewReader(authPayload))
	authReq.Header.Set("Content-Type", "application/json")
	attachSessionCookies(authReq, cookies, proUser.Id)
	authRec := httptest.NewRecorder()
	r.ServeHTTP(authRec, authReq)
	require.Equal(t, http.StatusOK, authRec.Code, authRec.Body.String())
	require.Contains(t, authRec.Header().Get("Cache-Control"), "no-store")
	var authBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authBody))
	require.NotEmpty(t, authBody.Code)

	tokPayload, _ := json.Marshal(map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  redirectURI,
		"code_verifier": verifier,
	})
	tokReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/token", bytes.NewReader(tokPayload))
	tokReq.Header.Set("Content-Type", "application/json")
	tokReq.Header.Set("X-BeefTV-Web-Client-Secret", secret)
	tokRec := httptest.NewRecorder()
	r.ServeHTTP(tokRec, tokReq)
	require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
	var tokBody struct {
		AccessToken string                           `json:"access_token"`
		Membership  *model.EffectiveBeefTVMembership `json:"membership"`
		Spaces      []service.CloudSyncSpaceSummary  `json:"spaces"`
	}
	require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &tokBody))
	require.True(t, strings.HasPrefix(tokBody.AccessToken, "sk-"))
	require.NotNil(t, tokBody.Membership)
	require.True(t, tokBody.Membership.WebAccessEnabled)
	require.Equal(t, 60, tokBody.Membership.MonthlyCloudExportMinutes)

	revokePayload, _ := json.Marshal(map[string]any{
		"client_id":    "beeftv-web",
		"access_token": tokBody.AccessToken,
	})
	revokeReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/revoke", bytes.NewReader(revokePayload))
	revokeReq.Header.Set("Content-Type", "application/json")
	revokeReq.Header.Set("X-BeefTV-Web-Client-Secret", secret)
	revokeRec := httptest.NewRecorder()
	r.ServeHTTP(revokeRec, revokeReq)
	require.Equal(t, http.StatusOK, revokeRec.Code, revokeRec.Body.String())
	require.Contains(t, revokeRec.Body.String(), `"revoked":true`)

	// Verify /token and /revoke bypass GlobalAPIRateLimit (even when GlobalApiRateLimitNum=2 from a shared BFF IP)
	// while /authorize stays behind GlobalAPIRateLimit.
	const bffIP = "198.51.100.10:1234"
	for i := 0; i < 5; i++ {
		tokProbe := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/token", bytes.NewReader(tokPayload))
		tokProbe.RemoteAddr = bffIP
		tokProbe.Header.Set("Content-Type", "application/json")
		tokProbe.Header.Set("X-BeefTV-Web-Client-Secret", secret)
		tokProbeRec := httptest.NewRecorder()
		r.ServeHTTP(tokProbeRec, tokProbe)
		require.NotEqual(t, http.StatusTooManyRequests, tokProbeRec.Code, "BFF /token should not hit GlobalAPIRateLimit")

		revProbe := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/revoke", bytes.NewReader(revokePayload))
		revProbe.RemoteAddr = bffIP
		revProbe.Header.Set("Content-Type", "application/json")
		revProbe.Header.Set("X-BeefTV-Web-Client-Secret", secret)
		revProbeRec := httptest.NewRecorder()
		r.ServeHTTP(revProbeRec, revProbe)
		require.NotEqual(t, http.StatusTooManyRequests, revProbeRec.Code, "BFF /revoke should not hit GlobalAPIRateLimit")
	}

	const browserIP = "198.51.100.20:1234"
	for i := 0; i < 3; i++ {
		authProbe := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/authorize", bytes.NewReader(authPayload))
		authProbe.RemoteAddr = browserIP
		authProbe.Header.Set("Content-Type", "application/json")
		attachSessionCookies(authProbe, cookies, proUser.Id)
		authProbeRec := httptest.NewRecorder()
		r.ServeHTTP(authProbeRec, authProbe)
		if i < 2 {
			require.Equal(t, http.StatusOK, authProbeRec.Code)
		} else {
			require.Equal(t, http.StatusTooManyRequests, authProbeRec.Code, "/authorize should stay behind GlobalAPIRateLimit")
		}
	}
}

func TestWebOAuthTokenMiddlewareEntitlementAndGlobalPause(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	prevExternalDisabled := operation_setting.GetTokenSetting().ExternalAPIDisabled

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	operation_setting.GetTokenSetting().ExternalAPIDisabled = true
	operation_setting.RefreshTokenSettingSnapshot()

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","enterprise":"BeefTV"}`))

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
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
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
	))
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
		operation_setting.GetTokenSetting().ExternalAPIDisabled = prevExternalDisabled
		operation_setting.RefreshTokenSettingSnapshot()
		if sqlDB, closeErr := db.DB(); closeErr == nil {
			_ = sqlDB.Close()
		}
	})

	secret := "RouterWebOAuthClientSecret2026ForMiddleware01"
	secretFile := filepath.Join(t.TempDir(), "web_secret")
	require.NoError(t, os.WriteFile(secretFile, []byte(secret+"\n"), 0600))
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET", "")
	t.Setenv("BEEFTV_WEB_CLIENT_SECRET_FILE", secretFile)
	t.Setenv("BEEFTV_WEB_ALLOWED_REDIRECT_URIS", "https://beta.beeftv.cn/api/web-auth/callback")

	proUser := model.User{
		Id:          70201,
		Username:    "mw_pro",
		DisplayName: "MW Pro",
		Email:       "mw_pro@example.com",
		AffCode:     "aff_mwp",
		Group:       "default",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Quota:       500000,
	}
	require.NoError(t, db.Create(&proUser).Error)
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       proUser.Id,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, time.Now())
	require.NoError(t, err)

	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("router-web-mw-secret-0123456789012"))))
	r.GET("/set-session", func(c *gin.Context) {
		sess := sessions.Default(c)
		sess.Set("id", proUser.Id)
		sess.Set("username", proUser.Username)
		sess.Set("role", proUser.Role)
		sess.Set("status", proUser.Status)
		sess.Set("group", proUser.Group)
		require.NoError(t, sess.Save())
		c.Status(http.StatusNoContent)
	})
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetApiRouter(r)
	downstreamPreGuardWrites := 0
	r.POST("/v1/videos", middleware.TokenAuth(), func(c *gin.Context) {
		downstreamPreGuardWrites++
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/v1/videos", middleware.TokenAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.POST("/v1/tools/search", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	loginReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/set-session", nil)
	loginRec := httptest.NewRecorder()
	r.ServeHTTP(loginRec, loginReq)
	require.Equal(t, http.StatusNoContent, loginRec.Code)
	cookies := loginRec.Result().Cookies()

	verifier := "mwVerifier_0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authPayload, _ := json.Marshal(map[string]any{
		"client_id":             "beeftv-web",
		"redirect_uri":          "https://beta.beeftv.cn/api/web-auth/callback",
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	})
	authReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/authorize", bytes.NewReader(authPayload))
	authReq.Header.Set("Content-Type", "application/json")
	attachSessionCookies(authReq, cookies, proUser.Id)
	authRec := httptest.NewRecorder()
	r.ServeHTTP(authRec, authReq)
	require.Equal(t, http.StatusOK, authRec.Code, authRec.Body.String())
	var authBody struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(authRec.Body.Bytes(), &authBody))

	tokPayload, _ := json.Marshal(map[string]any{
		"client_id":     "beeftv-web",
		"code":          authBody.Code,
		"redirect_uri":  "https://beta.beeftv.cn/api/web-auth/callback",
		"code_verifier": verifier,
	})
	tokReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/oauth/web/token", bytes.NewReader(tokPayload))
	tokReq.Header.Set("Content-Type", "application/json")
	tokReq.Header.Set("X-BeefTV-Web-Client-Secret", secret)
	tokRec := httptest.NewRecorder()
	r.ServeHTTP(tokRec, tokReq)
	require.Equal(t, http.StatusOK, tokRec.Code, tokRec.Body.String())
	var tokBody struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal(tokRec.Body.Bytes(), &tokBody))

	rawExternalKey := "externalmanualkey0123456789abcdef0123456789abcdef"
	externalTok := model.Token{
		UserId:         proUser.Id,
		Key:            rawExternalKey,
		Name:           "external-manual",
		SiteScope:      model.WalletMarketEnterprise,
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		Group:          "enterprise",
	}
	require.NoError(t, db.Create(&externalTok).Error)

	// 1. Even with ExternalAPIDisabled=true, beeftv-web Pro token passes BlockExternalAPIWhenGloballyDisabled
	// while a manual external API key is rejected with 403.
	webProbe := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/tools/search", bytes.NewBufferString(`{}`))
	webProbe.Header.Set("Authorization", "Bearer "+tokBody.AccessToken)
	webProbeRec := httptest.NewRecorder()
	r.ServeHTTP(webProbeRec, webProbe)
	require.Equal(t, http.StatusOK, webProbeRec.Code, webProbeRec.Body.String())

	extProbe := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/tools/search", bytes.NewBufferString(`{}`))
	extProbe.Header.Set("Authorization", "Bearer sk-"+rawExternalKey)
	extProbeRec := httptest.NewRecorder()
	r.ServeHTTP(extProbeRec, extProbe)
	require.Equal(t, http.StatusForbidden, extProbeRec.Code, extProbeRec.Body.String())

	// 2. Downgrade/expire user membership -> same beeftv-web token is blocked on both
	// BlockExternalAPIWhenGloballyDisabled and Distribute with 403 web_membership_required.
	require.NoError(t, db.Model(&model.BeefTVMembership{}).
		Where("owner_type = ? AND owner_id = ?", model.BeefTVMembershipOwnerUser, proUser.Id).
		Updates(map[string]any{
			"status":             model.BeefTVMembershipStatusExpired,
			"current_period_end": 1,
			"grace_until":        1,
		}).Error)

	downgradedProbe := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/tools/search", bytes.NewBufferString(`{}`))
	downgradedProbe.Header.Set("Authorization", "Bearer "+tokBody.AccessToken)
	downgradedProbeRec := httptest.NewRecorder()
	r.ServeHTTP(downgradedProbeRec, downgradedProbe)
	require.Equal(t, http.StatusForbidden, downgradedProbeRec.Code, downgradedProbeRec.Body.String())
	require.Contains(t, downgradedProbeRec.Body.String(), "web_membership_required")

	downgradedChat := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o"}`))
	downgradedChat.Header.Set("Content-Type", "application/json")
	downgradedChat.Header.Set("Authorization", "Bearer "+tokBody.AccessToken)
	downgradedChatRec := httptest.NewRecorder()
	r.ServeHTTP(downgradedChatRec, downgradedChat)
	require.Equal(t, http.StatusForbidden, downgradedChatRec.Code, downgradedChatRec.Body.String())
	require.Contains(t, downgradedChatRec.Body.String(), "web_membership_required")

	// TokenAuth rejects write routes BEFORE any downstream guard/handler executes,
	// while read-only GET metadata/status routes remain accessible.
	downgradedPreGuardWrite := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos", bytes.NewBufferString(`{}`))
	downgradedPreGuardWrite.Header.Set("Authorization", "Bearer "+tokBody.AccessToken)
	downgradedPreGuardWriteRec := httptest.NewRecorder()
	r.ServeHTTP(downgradedPreGuardWriteRec, downgradedPreGuardWrite)
	require.Equal(t, http.StatusForbidden, downgradedPreGuardWriteRec.Code, downgradedPreGuardWriteRec.Body.String())
	require.Contains(t, downgradedPreGuardWriteRec.Body.String(), "web_membership_required")
	require.Equal(t, 0, downstreamPreGuardWrites)

	downgradedRead := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/videos", nil)
	downgradedRead.Header.Set("Authorization", "Bearer "+tokBody.AccessToken)
	downgradedReadRec := httptest.NewRecorder()
	r.ServeHTTP(downgradedReadRec, downgradedRead)
	require.Equal(t, http.StatusOK, downgradedReadRec.Code, downgradedReadRec.Body.String())
}
