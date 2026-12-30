package middleware

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func validUserInfo(username string, role int) bool {
	// check username is empty
	if strings.TrimSpace(username) == "" {
		return false
	}
	if !common.IsValidateRole(role) {
		return false
	}
	return true
}

type SessionLookupStatus int

const (
	SessionLookupAnonymous SessionLookupStatus = iota
	SessionLookupAuthenticated
	SessionLookupInvalid
	SessionLookupForbidden
	SessionLookupDatabaseError
)

// LookupSessionUser treats the signed cookie as identity evidence only. Role,
// status and group come from the current database row rather than stale cookie
// fields. Callers map the returned status to strict auth failures or soft probes.
func LookupSessionUser(c *gin.Context) (*model.User, SessionLookupStatus) {
	session := sessions.Default(c)
	rawID := session.Get("id")
	if rawID == nil && session.Get("username") == nil {
		return nil, SessionLookupAnonymous
	}
	id, ok := rawID.(int)
	if !ok || id <= 0 {
		return nil, SessionLookupInvalid
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, SessionLookupInvalid
		}
		common.SysLog("session user lookup failed: " + err.Error())
		return nil, SessionLookupDatabaseError
	}
	if user.Status != common.UserStatusEnabled || !validUserInfo(user.Username, user.Role) {
		return nil, SessionLookupForbidden
	}
	return user, SessionLookupAuthenticated
}

func currentSessionUser(c *gin.Context) (*model.User, bool) {
	user, status := LookupSessionUser(c)
	switch status {
	case SessionLookupAnonymous:
		return nil, false
	case SessionLookupAuthenticated:
		return user, true
	case SessionLookupInvalid:
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": common.TranslateMessage(c, i18n.MsgAuthNotLoggedIn)})
		return nil, true
	case SessionLookupForbidden:
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": common.TranslateMessage(c, i18n.MsgAuthUserBanned)})
		return nil, true
	default:
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"success": false, "message": common.TranslateMessage(c, i18n.MsgDatabaseError)})
		return nil, true
	}
}

func authHelper(c *gin.Context, minRole int) {
	var username string
	var role, id, status int
	var effectiveGroup string
	useAccessToken := false
	if user, present := currentSessionUser(c); present {
		if user == nil {
			return
		}
		username, role, id, status = user.Username, user.Role, user.Id, user.Status
		effectiveGroup = user.Group
	} else {
		// Check access token
		accessToken := c.Request.Header.Get("Authorization")
		if accessToken == "" {
			c.JSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": common.TranslateMessage(c, i18n.MsgAuthNotLoggedIn),
			})
			c.Abort()
			return
		}
		user, authErr := model.ValidateAccessToken(accessToken)
		if authErr != nil {
			if errors.Is(authErr, model.ErrDatabase) {
				common.SysLog("ValidateAccessToken database error: " + authErr.Error())
				c.JSON(http.StatusInternalServerError, gin.H{
					"success": false,
					"message": common.TranslateMessage(c, i18n.MsgDatabaseError),
				})
			} else {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": common.TranslateMessage(c, i18n.MsgAuthAccessTokenInvalid),
				})
			}
			c.Abort()
			return
		}
		if user != nil && user.Username != "" {
			if !validUserInfo(user.Username, user.Role) {
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": common.TranslateMessage(c, i18n.MsgAuthUserInfoInvalid),
				})
				c.Abort()
				return
			}
			// Token is valid
			username = user.Username
			role = user.Role
			id = user.Id
			status = user.Status
			effectiveGroup = user.Group
			useAccessToken = true
		} else {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": common.TranslateMessage(c, i18n.MsgAuthAccessTokenInvalid),
			})
			c.Abort()
			return
		}
	}
	// get header New-Api-User
	apiUserIdStr := c.Request.Header.Get("New-Api-User")
	if apiUserIdStr == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgAuthUserIdNotProvided),
		})
		c.Abort()
		return
	}
	apiUserId, err := strconv.Atoi(apiUserIdStr)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgAuthUserIdFormatError),
		})
		c.Abort()
		return

	}
	if id != apiUserId {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgAuthUserIdMismatch),
		})
		c.Abort()
		return
	}
	if status != common.UserStatusEnabled {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgAuthUserBanned),
		})
		c.Abort()
		return
	}
	if role < minRole {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgAuthInsufficientPrivilege),
		})
		c.Abort()
		return
	}
	if !validUserInfo(username, role) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgAuthUserInfoInvalid),
		})
		c.Abort()
		return
	}
	// 防止不同newapi版本冲突，导致数据不通用
	c.Header("Auth-Version", "864b7076dbcd0a3c01b5520316720ebf")
	c.Set("username", username)
	c.Set("role", role)
	c.Set("id", id)
	c.Set("group", effectiveGroup)
	c.Set("user_group", effectiveGroup)
	c.Set("use_access_token", useAccessToken)
	// Mirror TokenAuth's contract: every downstream handler (notably
	// middleware/distributor.go for /pg/* relay) reads ContextKeyUsingGroup
	// to gate group-overriding playground requests. Without this set,
	// cookie-auth + access-token-auth requests fell through with
	// usingGroup="" and any non-empty `group` in the request body got
	// rejected by GroupInUserUsableGroups("", _).
	if effectiveGroup != "" {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, effectiveGroup)
	}

	c.Next()
}

func TryUserAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		if user, present := currentSessionUser(c); present {
			if user == nil {
				return
			}
			c.Set("id", user.Id)
		}
		c.Next()
	}
}

// SessionUserID reads the signed-in user from the session cookie without
// aborting the request and without requiring the sessions middleware. Public
// analytics ingestion needs the identity when it exists, but an anonymous visit
// is a valid request, not an auth failure.
func SessionUserID(c *gin.Context) (int, bool) {
	userID, ok := signedInSessionUserID(c)
	if !ok || userID <= 0 || userID > int64(^uint(0)>>1) {
		return 0, false
	}
	return int(userID), true
}

func UserAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		authHelper(c, common.RoleCommonUser)
	}
}

func AdminAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		authHelper(c, common.RoleAdminUser)
	}
}

func RootAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		authHelper(c, common.RoleRootUser)
	}
}

func WssAuth(c *gin.Context) {

}

// TokenOrUserAuth allows either session-based user auth or API token auth.
// Used for endpoints that need to be accessible from both the dashboard and API clients.
func TokenOrUserAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		// Try session auth first (dashboard users)
		if user, present := currentSessionUser(c); present {
			if user == nil {
				return
			}
			c.Set("id", user.Id)
			c.Set("role", user.Role)
			c.Next()
			return
		}
		// Fall back to token auth (API clients)
		TokenAuth()(c)
	}
}

// TokenAuthReadOnly 宽松版本的令牌认证中间件，用于只读查询接口。
// 不检查令牌状态、过期时间和额度，即使令牌已过期、已耗尽或已禁用也允许访问，
// 但仍然强制检查用户状态与令牌配置的 IP 白名单。
func TokenAuthReadOnly() func(c *gin.Context) { return tokenAuthReadOnly() }

// KeyUsageTokenAuth retains read access for exhausted/expired keys while
// respecting their network restriction.
func KeyUsageTokenAuth() gin.HandlerFunc { return tokenAuthReadOnly() }

func tokenAuthReadOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.Request.Header.Get("Authorization")
		if key == "" {
			c.JSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": common.TranslateMessage(c, i18n.MsgTokenNotProvided),
			})
			c.Abort()
			return
		}
		if strings.HasPrefix(key, "Bearer ") || strings.HasPrefix(key, "bearer ") {
			key = strings.TrimSpace(key[7:])
		}
		key = strings.TrimPrefix(key, "sk-")
		parts := strings.Split(key, "-")
		key = parts[0]

		token, err := model.GetTokenByKey(key, false)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusUnauthorized, gin.H{
					"success": false,
					"message": common.TranslateMessage(c, i18n.MsgTokenInvalid),
				})
			} else {
				common.SysLog("TokenAuthReadOnly GetTokenByKey database error: " + err.Error())
				c.JSON(http.StatusInternalServerError, gin.H{
					"success": false,
					"message": common.TranslateMessage(c, i18n.MsgDatabaseError),
				})
			}
			c.Abort()
			return
		}
		if !tokenSiteScopeMatchesRequest(c, token) {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": keySiteMismatchMessage(c, token),
				"code":    string(types.ErrorCodeKeySiteMismatch),
			})
			c.Abort()
			return
		}

		if allowIPs := token.GetIpLimits(); len(allowIPs) > 0 {
			ip := net.ParseIP(requestClientIP(c))
			if ip == nil || !common.IsIpInCIDRList(ip, allowIPs) {
				c.JSON(http.StatusForbidden, gin.H{"success": false, "message": i18n.T(c, i18n.MsgRelayIpNotAllowed), "code": string(types.ErrorCodeAccessDenied)})
				c.Abort()
				return
			}
		}

		userCache, err := model.GetUserCache(token.UserId)
		if err != nil {
			common.SysLog(fmt.Sprintf("TokenAuthReadOnly GetUserCache error for user %d: %v", token.UserId, err))
			c.JSON(http.StatusInternalServerError, gin.H{
				"success": false,
				"message": common.TranslateMessage(c, i18n.MsgDatabaseError),
			})
			c.Abort()
			return
		}
		if userCache.Status != common.UserStatusEnabled {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": common.TranslateMessage(c, i18n.MsgAuthUserBanned),
			})
			c.Abort()
			return
		}

		c.Set("id", token.UserId)
		c.Set("token_id", token.Id)
		c.Set("token_key", token.Key)
		c.Next()
	}
}

func TokenAuth() func(c *gin.Context) {
	return func(c *gin.Context) {
		// 先检测是否为ws
		if c.Request.Header.Get("Sec-WebSocket-Protocol") != "" {
			// Sec-WebSocket-Protocol: realtime, openai-insecure-api-key.sk-xxx, openai-beta.realtime-v1
			// read sk from Sec-WebSocket-Protocol
			key := c.Request.Header.Get("Sec-WebSocket-Protocol")
			parts := strings.Split(key, ",")
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if strings.HasPrefix(part, "openai-insecure-api-key") {
					key = strings.TrimPrefix(part, "openai-insecure-api-key.")
					break
				}
			}
			c.Request.Header.Set("Authorization", "Bearer "+key)
		}
		// 检查path包含/v1/messages、/v1/models 或 /v1beta/models
		if strings.Contains(c.Request.URL.Path, "/v1/messages") ||
			strings.Contains(c.Request.URL.Path, "/v1/models") ||
			strings.HasPrefix(c.Request.URL.Path, "/v1beta/models") ||
			strings.HasPrefix(c.Request.URL.Path, "/v1beta/openai/models") {
			anthropicKey := c.Request.Header.Get("x-api-key")
			if anthropicKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+anthropicKey)
			}
		}
		// gemini api 从query中获取key
		if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models") ||
			strings.HasPrefix(c.Request.URL.Path, "/v1beta/openai/models") ||
			c.Request.URL.Path == "/v1/models" ||
			strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
			skKey := c.Query("key")
			if skKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+skKey)
			}
			// 从x-goog-api-key header中获取key
			xGoogKey := c.Request.Header.Get("x-goog-api-key")
			if xGoogKey != "" {
				c.Request.Header.Set("Authorization", "Bearer "+xGoogKey)
			}
		}
		key := c.Request.Header.Get("Authorization")
		parts := make([]string, 0)
		if strings.HasPrefix(key, "Bearer ") || strings.HasPrefix(key, "bearer ") {
			key = strings.TrimSpace(key[7:])
		}
		if key == "" || key == "midjourney-proxy" {
			key = c.Request.Header.Get("mj-api-secret")
			if strings.HasPrefix(key, "Bearer ") || strings.HasPrefix(key, "bearer ") {
				key = strings.TrimSpace(key[7:])
			}
			key = strings.TrimPrefix(key, "sk-")
			parts = strings.Split(key, "-")
			key = parts[0]
		} else {
			key = strings.TrimPrefix(key, "sk-")
			parts = strings.Split(key, "-")
			key = parts[0]
		}
		token, err := model.ValidateUserToken(key)
		if errors.Is(err, model.ErrTokenInvalid) && (videoQuotaReadAllowed(c, token) || imageQuotaReplayAllowed(c, token)) {
			err = nil
		}
		if token != nil {
			id := c.GetInt("id")
			if id == 0 {
				c.Set("id", token.UserId)
			}
		}
		// A key used on the wrong site is told so first: an exhausted or expired
		// domestic key hitting global.beefapi.com should not be answered with a
		// quota message that sends the caller to the wrong billing page.
		if token != nil && !tokenSiteScopeMatchesRequest(c, token) {
			abortWithOpenAiMessage(c, http.StatusForbidden, keySiteMismatchMessage(c, token), types.ErrorCodeKeySiteMismatch)
			return
		}
		if err != nil {
			if errors.Is(err, model.ErrDatabase) {
				common.SysLog("TokenAuth ValidateUserToken database error: " + err.Error())
				abortWithOpenAiMessage(c, http.StatusInternalServerError,
					common.TranslateMessage(c, i18n.MsgDatabaseError))
			} else if tokenQuotaInsufficient(token) {
				abortWithInsufficientQuota(c)
			} else {
				abortWithOpenAiMessage(c, http.StatusUnauthorized,
					common.TranslateMessage(c, i18n.MsgTokenInvalid))
			}
			return
		}

		allowIps := token.GetIpLimits()
		if len(allowIps) > 0 {
			clientIp := requestClientIP(c)
			logger.LogDebug(c, "Token has IP restrictions, checking client IP %s", clientIp)
			ip := net.ParseIP(clientIp)
			if ip == nil {
				abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgRelayClientIpUnresolvable))
				return
			}
			if common.IsIpInCIDRList(ip, allowIps) == false {
				abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgRelayIpNotAllowed), types.ErrorCodeAccessDenied)
				return
			}
			logger.LogDebug(c, "Client IP %s passed the token IP restrictions check", clientIp)
		}

		userCache, err := model.GetUserCache(token.UserId)
		if err != nil {
			common.SysLog(fmt.Sprintf("TokenAuth GetUserCache error for user %d: %v", token.UserId, err))
			abortWithOpenAiMessage(c, http.StatusInternalServerError,
				common.TranslateMessage(c, i18n.MsgDatabaseError))
			return
		}
		userEnabled := userCache.Status == common.UserStatusEnabled
		if !userEnabled {
			abortWithOpenAiMessage(c, http.StatusForbidden, common.TranslateMessage(c, i18n.MsgAuthUserBanned))
			return
		}

		userCache.WriteContext(c)
		if token.EffectiveSiteScope() == model.WalletMarketEnterprise {
			if ok := resolveBeefTVEnterpriseTeamContext(c, token); !ok {
				return
			}
		} else if token.EffectiveSiteScope() == model.WalletMarketGlobal {
			walletQuota, walletErr := model.GetUserQuotaForMarket(token.UserId, token.EffectiveSiteScope(), false)
			if walletErr != nil {
				abortWithOpenAiMessage(c, http.StatusInternalServerError, common.TranslateMessage(c, i18n.MsgDatabaseError))
				return
			}
			common.SetContextKey(c, constant.ContextKeyUserQuota, walletQuota)
		}

		userGroup := userCache.Group
		tokenGroup := token.Group
		if tokenGroup != "" {
			// admin / root relay 时跳过 user_usable_groups 校验，与
			// controller/token.go:37 validateTokenGroup 的 create-time bypass
			// 对齐——既然管理员能把令牌绑到任意分组，运行时就不该再被
			// "你这个用户分组没勾选可用分组" 拦下来。普通用户路径完全不受
			// 影响，仍然按 user_usable_groups 校验。
			isAdmin := userCache.Role >= common.RoleAdminUser
			enterpriseKey := token.EffectiveSiteScope() == model.WalletMarketEnterprise
			globalKey := token.EffectiveSiteScope() == model.WalletMarketGlobal
			if (enterpriseKey && tokenGroup != service.EnterpriseUserGroup) || (!enterpriseKey && tokenGroup == service.EnterpriseUserGroup) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "API key resource scope mismatch", types.ErrorCodeAccessDenied)
				return
			}
			if (globalKey && tokenGroup != service.GlobalUserGroup) || (!globalKey && tokenGroup == service.GlobalUserGroup) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "API key resource scope mismatch", types.ErrorCodeAccessDenied)
				return
			}
			if !isAdmin && !enterpriseKey && !globalKey {
				if _, ok := service.GetUserUsableGroups(userGroup)[tokenGroup]; !ok {
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgRelayGroupAccessDenied, map[string]any{"Group": tokenGroup}), types.ErrorCodeAccessDenied)
					return
				}
			}
			// check group in common.GroupRatio——分组废弃校验对所有人生效
			if !ratio_setting.ContainsGroupRatio(tokenGroup) && !enterpriseKey && !globalKey {
				if tokenGroup != "auto" {
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgRelayGroupDeprecated, map[string]any{"Group": tokenGroup}), types.ErrorCodeAccessDenied)
					return
				}
			}
			userGroup = tokenGroup
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, userGroup)

		err = SetupContextForToken(c, token, parts...)
		if err != nil {
			return
		}
		if !enforceWebTokenEntitlement(c) {
			return
		}
		c.Next()
	}
}

func tokenSiteScopeMatchesRequest(c *gin.Context, token *model.Token) bool {
	if token == nil {
		return false
	}
	scope := token.EffectiveSiteScope()
	requestMarket := service.ResolveSiteContext(c.Request.Host).Market
	c.Set("token_site_scope", scope)
	return scope == requestMarket
}

// keySiteMismatchMessage explains, in the language of the site being hit,
// which site the key belongs to and which API base the caller should use.
func keySiteMismatchMessage(c *gin.Context, token *model.Token) string {
	keySite := service.SiteContextForMarket(token.EffectiveSiteScope())
	requestSite := service.ResolveSiteContext(c.Request.Host)
	return i18n.T(c, i18n.MsgRelayKeySiteMismatch, map[string]any{
		"KeyHost":     strings.TrimSuffix(strings.TrimPrefix(keySite.PublicOrigin, "https://"), "/"),
		"RequestHost": requestSite.EntryHost,
		"APIBase":     keySite.APIBase,
	})
}

func SetupContextForToken(c *gin.Context, token *model.Token, parts ...string) error {
	if token == nil {
		return fmt.Errorf("token is nil")
	}
	c.Set("id", token.UserId)
	c.Set("token_id", token.Id)
	c.Set("token_key", token.Key)
	c.Set("token_name", token.Name)
	c.Set("token_unlimited_quota", token.UnlimitedQuota)
	if !token.UnlimitedQuota {
		c.Set("token_quota", token.RemainQuota)
	}
	if token.ModelLimitsEnabled {
		c.Set("token_model_limit_enabled", true)
		c.Set("token_model_limit", token.GetModelLimitsMap())
	} else {
		c.Set("token_model_limit_enabled", false)
	}
	common.SetContextKey(c, constant.ContextKeyTokenGroup, token.Group)
	common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, token.CrossGroupRetry)
	common.SetContextKey(c, constant.ContextKeyTokenDesktopManaged, token.BeefTVDesktopManaged)
	common.SetContextKey(c, constant.ContextKeyTokenWebManaged, token.BeefTVWebManaged)
	if len(parts) > 1 {
		if model.IsAdmin(token.UserId) {
			c.Set("specific_channel_id", parts[1])
		} else {
			c.Header("specific_channel_version", "701e3ae1dc3f7975556d354e0675168d004891c8")
			message := i18n.T(c, i18n.MsgRelaySpecificChannelNotAllowed)
			abortWithOpenAiMessage(c, http.StatusForbidden, message, types.ErrorCodeAccessDenied)
			return errors.New(message)
		}
	}
	return nil
}

func resolveBeefTVEnterpriseTeamContext(c *gin.Context, token *model.Token) bool {
	headerTeamPublicID := strings.TrimSpace(c.GetHeader(constant.HeaderBeefTVTeamID))
	targetTeamID := token.TeamID

	if targetTeamID <= 0 && headerTeamPublicID != "" {
		team, err := model.GetBeefTVTeamByPublicID(headerTeamPublicID)
		if err != nil {
			if errors.Is(err, model.ErrBeefTVTeamNotFound) {
				abortWithOpenAiMessage(c, http.StatusForbidden, err.Error(), types.ErrorCodeAccessDenied)
			} else {
				common.SysLog(fmt.Sprintf("TokenAuth GetBeefTVTeamByPublicID error (%s): %v", headerTeamPublicID, err))
				abortWithOpenAiMessage(c, http.StatusInternalServerError, common.TranslateMessage(c, i18n.MsgDatabaseError))
			}
			return false
		}
		targetTeamID = team.ID
	}

	if targetTeamID > 0 {
		state, err := model.GetBeefTVTeamBillingState(targetTeamID, token.UserId, time.Now())
		if err != nil {
			if errors.Is(err, model.ErrBeefTVTeamNotFound) ||
				errors.Is(err, model.ErrBeefTVTeamInactive) ||
				errors.Is(err, model.ErrBeefTVTeamMemberNotFound) ||
				errors.Is(err, model.ErrBeefTVTeamMemberFrozen) {
				abortWithOpenAiMessage(c, http.StatusForbidden, err.Error(), types.ErrorCodeAccessDenied)
			} else {
				common.SysLog(fmt.Sprintf("TokenAuth GetBeefTVTeamBillingState error (team=%d user=%d): %v", targetTeamID, token.UserId, err))
				abortWithOpenAiMessage(c, http.StatusInternalServerError, common.TranslateMessage(c, i18n.MsgDatabaseError))
			}
			return false
		}
		if token.TeamID > 0 && headerTeamPublicID != "" && headerTeamPublicID != state.Team.PublicID {
			abortWithOpenAiMessage(c, http.StatusForbidden, "当前 API Key 已绑定固定团队空间，不允许切换至其他团队", types.ErrorCodeAccessDenied)
			return false
		}
		common.SetContextKey(c, constant.ContextKeyTeamId, state.Team.ID)
		common.SetContextKey(c, constant.ContextKeyTeamExcludedModels, state.Member.ExcludedModels)
		common.SetContextKey(c, constant.ContextKeyTeamPublicId, state.Team.PublicID)
		effQuota := state.EffectiveQuota
		if effQuota > int64(math.MaxInt) {
			effQuota = int64(math.MaxInt)
		} else if effQuota < int64(math.MinInt) {
			effQuota = int64(math.MinInt)
		}
		common.SetContextKey(c, constant.ContextKeyUserQuota, int(effQuota))
		return true
	}

	walletQuota, walletErr := model.GetUserQuotaForMarket(token.UserId, model.WalletMarketEnterprise, false)
	if walletErr != nil {
		abortWithOpenAiMessage(c, http.StatusInternalServerError, common.TranslateMessage(c, i18n.MsgDatabaseError))
		return false
	}
	common.SetContextKey(c, constant.ContextKeyUserQuota, walletQuota)
	return true
}
