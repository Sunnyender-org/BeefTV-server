package controller

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	webAuthClientID           = model.WebAuthBeefTVClientID
	webAuthClientSecretHeader = "X-BeefTV-Web-Client-Secret"
	webAuthMaxStateBytes      = 256
)

var (
	webAuthCodeChallengeRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)
	webAuthCodeVerifierRegex  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

	errWebAuthNotConfigured = errors.New("beeftv web oauth is not configured")
)

type webAuthAuthorizeRequest struct {
	ClientID            string `json:"client_id"`
	RedirectURI         string `json:"redirect_uri"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	State               string `json:"state"`
}

type webAuthTokenRequest struct {
	ClientID     string `json:"client_id"`
	Code         string `json:"code"`
	RedirectURI  string `json:"redirect_uri"`
	CodeVerifier string `json:"code_verifier"`
}

type webAuthRevokeRequest struct {
	ClientID    string `json:"client_id"`
	Token       string `json:"token"`
	AccessToken string `json:"access_token"`
	TokenID     int    `json:"token_id"`
	UserID      int    `json:"user_id"`
}

type webAuthDirectLoginRequest struct {
	ClientID   string `json:"client_id"`
	Method     string `json:"method"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	WeChatCode string `json:"wechat_code"`
}

func webAuthMsg(c *gin.Context, zh, en string) string {
	if i18n.GetLangFromContext(c) == i18n.LangEn {
		return en
	}
	return zh
}

func webAuthError(c *gin.Context, status int, code string, message string) {
	body := gin.H{
		"success": false,
		"code":    code,
		"error":   code,
	}
	if message != "" {
		body["message"] = message
	}
	c.JSON(status, body)
}

func isAllowedWebAuthRedirectHost(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if scheme == "https" {
		return true
	}
	if scheme == "http" {
		return host == "127.0.0.1" || host == "localhost" || host == "::1"
	}
	return false
}

func loadWebAuthAllowedRedirectURIs() (map[string]struct{}, error) {
	raw := strings.TrimSpace(os.Getenv("BEEFTV_WEB_ALLOWED_REDIRECT_URIS"))
	if raw == "" {
		return nil, errWebAuthNotConfigured
	}
	parts := strings.Split(raw, ",")
	allowed := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		entry := strings.TrimSpace(part)
		if entry == "" {
			return nil, fmt.Errorf("BEEFTV_WEB_ALLOWED_REDIRECT_URIS contains an empty entry")
		}
		parsed, err := url.Parse(entry)
		if err != nil || !isAllowedWebAuthRedirectHost(parsed) {
			return nil, fmt.Errorf("BEEFTV_WEB_ALLOWED_REDIRECT_URIS contains an invalid redirect_uri")
		}
		allowed[entry] = struct{}{}
	}
	return allowed, nil
}

func verifyWebAuthClientSecret(c *gin.Context) bool {
	expectedSecret, err := common.ReadRestrictedSingleLineSecretFile("BEEFTV_WEB_CLIENT_SECRET", "BEEFTV_WEB_CLIENT_SECRET_FILE")
	if err != nil {
		webAuthError(c, http.StatusServiceUnavailable, "server_configuration_error", webAuthMsg(c, "Web OAuth 服务尚未配置", "Web OAuth is not configured"))
		return false
	}
	provided := c.GetHeader(webAuthClientSecretHeader)
	if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expectedSecret)) != 1 {
		webAuthError(c, http.StatusUnauthorized, "invalid_client", webAuthMsg(c, "客户端密钥无效", "Invalid client secret"))
		return false
	}
	return true
}

func isValidWebAuthState(state string) bool {
	if len(state) > webAuthMaxStateBytes {
		return false
	}
	for i := 0; i < len(state); i++ {
		if state[i] < 0x20 || state[i] == 0x7f {
			return false
		}
	}
	return true
}

func computePKCES256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func resolveWebAuthTokenTTLSeconds() int64 {
	raw := strings.TrimSpace(os.Getenv("BEEFTV_WEB_TOKEN_TTL_SECONDS"))
	if raw == "" {
		return model.WebAuthDefaultTokenTTLSeconds
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return model.WebAuthDefaultTokenTTLSeconds
	}
	if v < model.WebAuthMinTokenTTLSeconds {
		return model.WebAuthMinTokenTTLSeconds
	}
	if v > model.WebAuthMaxTokenTTLSeconds {
		return model.WebAuthMaxTokenTTLSeconds
	}
	return v
}

func buildWebAuthToken(site service.SiteContext, userID int, now int64, ttlSeconds int64) (*model.Token, error) {
	key, err := common.GenerateKey()
	if err != nil {
		return nil, err
	}
	suffix, err := common.GenerateRandomCharsKey(8)
	if err != nil {
		return nil, err
	}
	name := model.WebAuthTokenNamePrefix + suffix
	if len(name) > 50 {
		name = name[:50]
	}
	if ttlSeconds < model.WebAuthMinTokenTTLSeconds {
		ttlSeconds = model.WebAuthDefaultTokenTTLSeconds
	}
	group := service.EnterpriseUserGroup
	siteScope := model.WalletMarketEnterprise
	if site.Brand == "beeftv" && site.Market == service.SiteMarketGlobal {
		group = ratio_setting.GlobalUSDPricebookGroup
		siteScope = model.WalletMarketGlobal
	}
	return &model.Token{
		UserId:          userID,
		Name:            name,
		Key:             key,
		Status:          common.TokenStatusEnabled,
		CreatedTime:     now,
		AccessedTime:    now,
		ExpiredTime:     now + ttlSeconds,
		RemainQuota:     0,
		UnlimitedQuota:  true,
		Group:           group,
		CrossGroupRetry: false,
		SiteScope:       siteScope,
	}, nil
}

func AuthorizeWebOAuth(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	_ = model.DeleteExpiredWebAuthCodes(common.GetTimestamp())

	var req webAuthAuthorizeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请求参数格式无效", "Invalid request parameters"))
		return
	}
	if strings.TrimSpace(req.ClientID) != webAuthClientID {
		webAuthError(c, http.StatusBadRequest, "invalid_client", webAuthMsg(c, "无效的 client_id", "Invalid client_id"))
		return
	}
	allowedURIs, err := loadWebAuthAllowedRedirectURIs()
	if err != nil {
		webAuthError(c, http.StatusServiceUnavailable, "server_configuration_error", webAuthMsg(c, "Web OAuth 回调白名单尚未配置", "Web OAuth redirect allowlist is not configured"))
		return
	}
	redirectURI := strings.TrimSpace(req.RedirectURI)
	if _, ok := allowedURIs[redirectURI]; !ok {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "redirect_uri 不在允许范围内", "redirect_uri is not allowed"))
		return
	}
	if strings.TrimSpace(req.CodeChallengeMethod) != model.WebAuthCodeChallengeS256 {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "code_challenge_method 必须为 S256", "code_challenge_method must be S256"))
		return
	}
	codeChallenge := strings.TrimSpace(req.CodeChallenge)
	if !webAuthCodeChallengeRegex.MatchString(codeChallenge) {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "code_challenge 格式无效", "Invalid code_challenge format"))
		return
	}
	if !isValidWebAuthState(req.State) {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "state 参数无效", "Invalid state parameter"))
		return
	}

	userID := c.GetInt("id")
	allowed, planCode, err := model.HasUserWebEditionAccess(c.Request.Context(), userID)
	if err != nil {
		webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "校验会员权限失败", "Failed to verify membership access"))
		return
	}
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{
			"success":   false,
			"code":      "web_membership_required",
			"error":     "web_membership_required",
			"message":   webAuthMsg(c, "当前套餐暂未开通网页版权限，请升级已包含网页版权益的套餐", "Your current plan does not include web edition access. Please upgrade to a plan with web access."),
			"plan_code": planCode,
		})
		return
	}

	rawCode, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "生成授权码失败", "Failed to generate authorization code"))
		return
	}
	now := common.GetTimestamp()
	entry := &model.WebAuthCode{
		CodeHash:            model.HashWebAuthCode(rawCode),
		ClientID:            webAuthClientID,
		UserID:              userID,
		RedirectURI:         redirectURI,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: model.WebAuthCodeChallengeS256,
		State:               req.State,
		Market:              middleware.GetSiteContext(c).Market,
		CreatedTime:         now,
		ExpiresTime:         now + model.WebAuthCodeTTLSeconds,
	}
	if err := model.CreateWebAuthCode(entry); err != nil {
		webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "保存授权码失败", "Failed to save authorization code"))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":         rawCode,
		"state":        req.State,
		"redirect_uri": redirectURI,
		"expires_in":   model.WebAuthCodeTTLSeconds,
	})
}

func ExchangeWebOAuthToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !verifyWebAuthClientSecret(c) {
		return
	}

	var req webAuthTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请求参数格式无效", "Invalid request parameters"))
		return
	}
	if strings.TrimSpace(req.ClientID) != webAuthClientID {
		webAuthError(c, http.StatusBadRequest, "invalid_client", webAuthMsg(c, "无效的 client_id", "Invalid client_id"))
		return
	}
	rawCode := strings.TrimSpace(req.Code)
	redirectURI := strings.TrimSpace(req.RedirectURI)
	codeVerifier := strings.TrimSpace(req.CodeVerifier)
	if rawCode == "" || redirectURI == "" || !webAuthCodeVerifierRegex.MatchString(codeVerifier) {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "授权交换参数无效", "Invalid token exchange parameters"))
		return
	}

	site := middleware.GetSiteContext(c)
	now := common.GetTimestamp()
	ttlSeconds := resolveWebAuthTokenTTLSeconds()
	expectedChallenge := computePKCES256Challenge(codeVerifier)
	_, token, user, err := model.ExchangeWebAuthCodeForMarket(
		c.Request.Context(),
		model.HashWebAuthCode(rawCode),
		webAuthClientID,
		redirectURI,
		expectedChallenge,
		site.Market,
		now,
		operation_setting.GetMaxUserTokens(),
		func(userID int) (*model.Token, error) {
			return buildWebAuthToken(site, userID, now, ttlSeconds)
		},
	)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrWebAuthMembershipRequired):
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "web_membership_required",
				"error":   "web_membership_required",
				"message": webAuthMsg(c, "当前套餐暂未开通网页版权限，请升级已包含网页版权益的套餐", "Your current plan does not include web edition access. Please upgrade to a plan with web access."),
			})
		case errors.Is(err, model.ErrWebAuthUserDisabled):
			webAuthError(c, http.StatusForbidden, "user_disabled", webAuthMsg(c, "用户已被禁用", "This account has been disabled"))
		case errors.Is(err, model.ErrWebAuthMaxTokensReached):
			webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "用户令牌数量已达上限", "Token limit reached for this account"))
		case errors.Is(err, model.ErrWebAuthInvalidGrant),
			errors.Is(err, model.ErrWebAuthCodeExpired),
			errors.Is(err, model.ErrWebAuthCodeUsed):
			webAuthError(c, http.StatusBadRequest, "invalid_grant", webAuthMsg(c, "授权码无效、已过期或已使用", "Authorization code is invalid, expired, or already used"))
		default:
			webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "交换访问令牌失败", "Failed to exchange access token"))
		}
		return
	}

	respondWebAuthTokenSuccess(c, token, user)
}

func respondWebAuthTokenSuccess(c *gin.Context, token *model.Token, user *model.User) {
	now := time.Now().Unix()
	membership, err := model.ResolveEffectiveUserMembership(user.Id, now)
	if err != nil {
		common.SysError("web oauth token exchange resolve membership failed: " + err.Error())
		if revokeErr := token.Delete(); revokeErr != nil {
			common.SysLog("failed to clean up orphaned web auth token: " + revokeErr.Error())
		}
		webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "读取会员信息失败", "Failed to load membership information"))
		return
	}
	spaces, err := service.ListCloudSyncUserSpaces(c.Request.Context(), user.Id)
	if err != nil {
		common.SysError("web oauth token exchange list spaces failed: " + err.Error())
		if revokeErr := token.Delete(); revokeErr != nil {
			common.SysLog("failed to clean up orphaned web auth token: " + revokeErr.Error())
		}
		webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "读取云同步空间失败", "Failed to load cloud sync spaces"))
		return
	}
	if spaces == nil {
		spaces = []service.CloudSyncSpaceSummary{}
	}

	expiresIn := int64(0)
	if token.ExpiredTime > now {
		expiresIn = token.ExpiredTime - now
	}
	c.JSON(http.StatusOK, gin.H{
		"access_token": "sk-" + token.GetFullKey(),
		"token_type":   "Bearer",
		"expires_in":   expiresIn,
		"token_id":     token.Id,
		"user":         desktopAuthAccountView(user),
		"membership":   membership,
		"spaces":       spaces,
	})
}

const (
	webDirectLoginFailureWindow    = 15 * time.Minute
	webDirectLoginMaxFailureCount  = 5
	webDirectLoginMaxMemoryEntries = 4096
)

var (
	webDirectLoginFailMu    sync.Mutex
	webDirectLoginFailStore = map[string][]int64{}
	webDirectLoginIncrScript = redis.NewScript(`
local c = redis.call('INCR', KEYS[1])
if c == 1 or redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[1])
end
return c
`)
)

func webDirectLoginFailureHash(username string) string {
	normalized := strings.ToLower(strings.TrimSpace(username))
	if len(normalized) > 256 {
		normalized = normalized[:256]
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func webDirectLoginFailureKey(hash string) string {
	return "beeftv:web_direct_login_fail:" + hash
}

func isWebDirectLoginLocked(ctx context.Context, username string) bool {
	if strings.TrimSpace(username) == "" {
		return false
	}
	hash := webDirectLoginFailureHash(username)
	if common.RedisEnabled && common.RDB != nil {
		val, err := common.RDB.Get(ctx, webDirectLoginFailureKey(hash)).Int()
		if err == nil {
			return val >= webDirectLoginMaxFailureCount
		}
		if errors.Is(err, redis.Nil) {
			return false
		}
	}
	now := time.Now().Unix()
	cutoff := now - int64(webDirectLoginFailureWindow.Seconds())
	webDirectLoginFailMu.Lock()
	defer webDirectLoginFailMu.Unlock()
	kept := webDirectLoginFailStore[hash][:0]
	for _, ts := range webDirectLoginFailStore[hash] {
		if ts >= cutoff {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(webDirectLoginFailStore, hash)
		return false
	}
	webDirectLoginFailStore[hash] = kept
	return len(kept) >= webDirectLoginMaxFailureCount
}

func recordWebDirectLoginFailure(ctx context.Context, username string) {
	if strings.TrimSpace(username) == "" {
		return
	}
	hash := webDirectLoginFailureHash(username)
	if common.RedisEnabled && common.RDB != nil {
		if _, err := webDirectLoginIncrScript.Run(ctx, common.RDB, []string{webDirectLoginFailureKey(hash)}, int(webDirectLoginFailureWindow.Seconds())).Int64(); err == nil {
			common.SysLog("web direct-login failed password attempt key=" + hash[:12])
			return
		}
	}
	now := time.Now().Unix()
	cutoff := now - int64(webDirectLoginFailureWindow.Seconds())
	webDirectLoginFailMu.Lock()
	defer webDirectLoginFailMu.Unlock()
	if _, exists := webDirectLoginFailStore[hash]; !exists && len(webDirectLoginFailStore) >= webDirectLoginMaxMemoryEntries {
		for k, times := range webDirectLoginFailStore {
			trimmed := times[:0]
			for _, ts := range times {
				if ts >= cutoff {
					trimmed = append(trimmed, ts)
				}
			}
			if len(trimmed) == 0 {
				delete(webDirectLoginFailStore, k)
			} else {
				webDirectLoginFailStore[k] = trimmed
			}
		}
		if len(webDirectLoginFailStore) >= webDirectLoginMaxMemoryEntries {
			var oldestKey string
			var oldestTS int64
			for k, times := range webDirectLoginFailStore {
				last := int64(0)
				if len(times) > 0 {
					last = times[len(times)-1]
				}
				if oldestKey == "" || last < oldestTS {
					oldestKey = k
					oldestTS = last
				}
			}
			if oldestKey != "" {
				delete(webDirectLoginFailStore, oldestKey)
			}
		}
	}
	var kept []int64
	for _, ts := range webDirectLoginFailStore[hash] {
		if ts >= cutoff {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= webDirectLoginMaxFailureCount {
		kept = kept[len(kept)-(webDirectLoginMaxFailureCount-1):]
	}
	webDirectLoginFailStore[hash] = append(kept, now)
	common.SysLog("web direct-login failed password attempt key=" + hash[:12])
}

func clearWebDirectLoginFailures(ctx context.Context, username string) {
	if strings.TrimSpace(username) == "" {
		return
	}
	hash := webDirectLoginFailureHash(username)
	if common.RedisEnabled && common.RDB != nil {
		_ = common.RDB.Del(ctx, webDirectLoginFailureKey(hash)).Err()
	}
	webDirectLoginFailMu.Lock()
	delete(webDirectLoginFailStore, hash)
	webDirectLoginFailMu.Unlock()
}

func GetWebAuthMethods(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	wechatEnabled := common.WeChatAuthEnabled
	wechatQRCode := common.WeChatAccountQRCodeImageURL
	if middleware.GetSiteContext(c).Market == service.SiteMarketGlobal {
		wechatEnabled = false
		wechatQRCode = ""
	}
	c.JSON(http.StatusOK, gin.H{
		"success":           true,
		"password_enabled":  common.PasswordLoginEnabled,
		"wechat_enabled":    wechatEnabled,
		"wechat_qrcode":     wechatQRCode,
		"phone_sms_enabled": false,
	})
}

func DirectLoginWebOAuth(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !verifyWebAuthClientSecret(c) {
		return
	}

	var req webAuthDirectLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请求参数格式无效", "Invalid request parameters"))
		return
	}
	if strings.TrimSpace(req.ClientID) != webAuthClientID {
		webAuthError(c, http.StatusBadRequest, "invalid_client", webAuthMsg(c, "无效的 client_id", "Invalid client_id"))
		return
	}

	method := strings.ToLower(strings.TrimSpace(req.Method))
	if method == "" {
		method = "password"
	}

	var targetUser model.User
	switch method {
	case "password":
		if !common.PasswordLoginEnabled {
			webAuthError(c, http.StatusBadRequest, "method_disabled", webAuthMsg(c, "管理员已关闭账号密码登录", "Password sign-in is disabled"))
			return
		}
		username := strings.TrimSpace(req.Username)
		password := req.Password
		if username == "" || password == "" {
			webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请输入账号和密码", "Please enter your username and password"))
			return
		}
		if isWebDirectLoginLocked(c.Request.Context(), username) {
			webAuthError(c, http.StatusTooManyRequests, "too_many_requests", webAuthMsg(c, "登录尝试次数过多，请 15 分钟后再试", "Too many sign-in attempts. Please try again in 15 minutes."))
			return
		}
		targetUser = model.User{
			Username: username,
			Password: password,
		}
		if err := targetUser.ValidateAndFill(); err != nil {
			switch {
			case errors.Is(err, model.ErrDatabase):
				webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "登录校验失败", "Sign-in verification failed"))
			case errors.Is(err, model.ErrUserBanned):
				webAuthError(c, http.StatusForbidden, "user_disabled", webAuthMsg(c, "当前账号已被禁用", "This account has been disabled"))
			default:
				recordWebDirectLoginFailure(c.Request.Context(), username)
				webAuthError(c, http.StatusUnauthorized, "invalid_credentials", webAuthMsg(c, "账号或密码错误", "Invalid username or password"))
			}
			return
		}
		clearWebDirectLoginFailures(c.Request.Context(), username)
		if targetUser.Username != "" {
			clearWebDirectLoginFailures(c.Request.Context(), targetUser.Username)
		}
		if targetUser.Email != "" {
			clearWebDirectLoginFailures(c.Request.Context(), targetUser.Email)
		}
	case "wechat":
		if !common.WeChatAuthEnabled {
			webAuthError(c, http.StatusBadRequest, "method_disabled", webAuthMsg(c, "管理员暂未开启微信登录", "WeChat sign-in is not enabled"))
			return
		}
		wechatCode := strings.TrimSpace(req.WeChatCode)
		if wechatCode == "" {
			webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请输入微信验证码", "Please enter the WeChat verification code"))
			return
		}
		wechatID, err := getWeChatIdByCode(wechatCode)
		if err != nil {
			webAuthError(c, http.StatusUnauthorized, "invalid_credentials", webAuthMsg(c, "微信验证码无效或已过期", "WeChat verification code is invalid or expired"))
			return
		}
		if !model.IsWeChatIdAlreadyTaken(wechatID) {
			webAuthError(c, http.StatusUnauthorized, "invalid_credentials", webAuthMsg(c, "该微信尚未绑定 BeefTV 账号，请前往官网注册并绑定", "This WeChat account is not linked to a BeefTV account yet. Please register and link it on the official site."))
			return
		}
		targetUser = model.User{WeChatId: wechatID}
		if err := targetUser.FillUserByWeChatId(); err != nil || targetUser.Id == 0 {
			webAuthError(c, http.StatusUnauthorized, "invalid_credentials", webAuthMsg(c, "未找到对应的 BeefTV 账号", "No matching BeefTV account found"))
			return
		}
		if targetUser.Status != common.UserStatusEnabled {
			webAuthError(c, http.StatusForbidden, "user_disabled", webAuthMsg(c, "当前账号已被禁用", "This account has been disabled"))
			return
		}
	default:
		webAuthError(c, http.StatusBadRequest, "method_disabled", webAuthMsg(c, "暂不支持该登录方式", "This sign-in method is not supported"))
		return
	}

	if model.IsTwoFAEnabled(targetUser.Id) {
		webAuthError(c, http.StatusForbidden, "two_fa_required", webAuthMsg(c, "当前账号已开启两步验证，请通过官网完成授权登录", "Two-factor authentication is enabled on this account. Please sign in via the official site."))
		return
	}

	site := middleware.GetSiteContext(c)
	now := common.GetTimestamp()
	ttlSeconds := resolveWebAuthTokenTTLSeconds()
	token, filledUser, err := model.DirectIssueWebAuthToken(
		c.Request.Context(),
		webAuthClientID,
		targetUser.Id,
		now,
		operation_setting.GetMaxUserTokens(),
		func(userID int) (*model.Token, error) {
			return buildWebAuthToken(site, userID, now, ttlSeconds)
		},
	)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrWebAuthUserDisabled):
			webAuthError(c, http.StatusForbidden, "user_disabled", webAuthMsg(c, "当前账号已被禁用", "This account has been disabled"))
		case errors.Is(err, model.ErrWebAuthMaxTokensReached):
			webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "用户令牌数量已达上限", "Token limit reached for this account"))
		default:
			webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "签发网页版会话失败", "Failed to issue web session"))
		}
		return
	}
	respondWebAuthTokenSuccess(c, token, filledUser)
}

func RevokeWebOAuthToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !verifyWebAuthClientSecret(c) {
		return
	}

	var req webAuthRevokeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请求参数格式无效", "Invalid request parameters"))
		return
	}
	if strings.TrimSpace(req.ClientID) != "" && strings.TrimSpace(req.ClientID) != webAuthClientID {
		webAuthError(c, http.StatusBadRequest, "invalid_client", webAuthMsg(c, "无效的 client_id", "Invalid client_id"))
		return
	}
	rawToken := strings.TrimSpace(req.AccessToken)
	if rawToken == "" {
		rawToken = strings.TrimSpace(req.Token)
	}
	if rawToken == "" && req.TokenID <= 0 {
		webAuthError(c, http.StatusBadRequest, "invalid_request", webAuthMsg(c, "请提供 access_token 或 token_id", "Please provide access_token or token_id"))
		return
	}

	revoked, err := model.RevokeBeefTVWebTokenForMarket(c.Request.Context(), rawToken, req.TokenID, req.UserID, middleware.GetSiteContext(c).Market)
	if err != nil {
		if errors.Is(err, model.ErrWebAuthTokenScopeMismatch) {
			webAuthError(c, http.StatusForbidden, "invalid_request", webAuthMsg(c, "仅允许撤销 BeefTV Web 授权令牌", "Only BeefTV Web authorization tokens can be revoked"))
			return
		}
		webAuthError(c, http.StatusInternalServerError, "internal_error", webAuthMsg(c, "撤销令牌失败", "Failed to revoke token"))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"revoked": revoked,
	})
}
