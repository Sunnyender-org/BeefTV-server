package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"github.com/shopspring/decimal"
)

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func Login(c *gin.Context) {
	if !common.PasswordLoginEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserPasswordLoginDisabled)
		return
	}
	var loginRequest LoginRequest
	err := json.NewDecoder(c.Request.Body).Decode(&loginRequest)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	username := loginRequest.Username
	password := loginRequest.Password
	if username == "" || password == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	user := model.User{
		Username: username,
		Password: password,
	}
	err = user.ValidateAndFill()
	if err != nil {
		switch {
		case errors.Is(err, model.ErrDatabase):
			common.SysLog(fmt.Sprintf("Login database error for user %s: %v", username, err))
			common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		case errors.Is(err, model.ErrUserEmptyCredentials):
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		case errors.Is(err, model.ErrUserBanned):
			common.ApiErrorI18n(c, i18n.MsgAuthUserBanned)
		default:
			common.ApiErrorI18n(c, i18n.MsgUserUsernameOrPasswordError)
		}
		return
	}

	// 检查是否启用2FA
	if model.IsTwoFAEnabled(user.Id) {
		// 设置pending session，等待2FA验证
		session := sessions.Default(c)
		session.Set("pending_username", user.Username)
		session.Set("pending_user_id", user.Id)
		err := session.Save()
		if err != nil {
			common.ApiErrorI18n(c, i18n.MsgUserSessionSaveFailed)
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"message": i18n.T(c, i18n.MsgUserRequire2FA),
			"success": true,
			"data": map[string]interface{}{
				"require_2fa": true,
			},
		})
		return
	}

	setupLogin(&user, c)
}

// setup session & cookies and then return user info
func setupLogin(user *model.User, c *gin.Context) {
	if user.Status != common.UserStatusEnabled {
		common.ApiErrorI18n(c, i18n.MsgAuthUserBanned)
		return
	}
	session := sessions.Default(c)
	session.Set("id", user.Id)
	session.Set("username", user.Username)
	session.Set("role", user.Role)
	session.Set("status", user.Status)
	session.Set("group", user.Group)
	err := session.Save()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserSessionSaveFailed)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "",
		"success": true,
		"data": map[string]any{
			"id":           user.Id,
			"username":     user.Username,
			"display_name": user.DisplayName,
			"role":         user.Role,
			"status":       user.Status,
			"group":        user.Group,
		},
	})
}

func isCrossOriginSessionProbe(c *gin.Context) bool {
	if site := strings.ToLower(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site"))); site != "" {
		return site != "same-origin" && site != "none"
	}
	if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" {
			return true
		}
		entryHost := strings.TrimSpace(middleware.GetSiteContext(c).EntryHost)
		if !strings.EqualFold(parsed.Host, c.Request.Host) && (entryHost == "" || !strings.EqualFold(parsed.Hostname(), entryHost)) {
			return true
		}
	}
	return false
}

// GetUserSession restores dashboard identity from a valid signed session cookie
// when browser script storage was evicted or cleared while the 30-day cookie
// remains valid. Anonymous or revoked cookies return data: null (HTTP 200) so
// public/auth probes do not trigger global 401 expiry redirects.
func GetUserSession(c *gin.Context) {
	if isCrossOriginSessionProbe(c) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "forbidden cross-origin session probe"})
		return
	}
	user, status := middleware.LookupSessionUser(c)
	switch status {
	case middleware.SessionLookupAnonymous:
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": nil})
	case middleware.SessionLookupInvalid, middleware.SessionLookupForbidden:
		session := sessions.Default(c)
		session.Clear()
		_ = session.Save()
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": nil})
	case middleware.SessionLookupAuthenticated:
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data": map[string]any{
				"id":           user.Id,
				"username":     user.Username,
				"display_name": user.DisplayName,
				"role":         user.Role,
				"status":       user.Status,
				"group":        user.Group,
			},
		})
	default:
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
	}
}

func Logout(c *gin.Context) {
	session := sessions.Default(c)
	session.Clear()
	err := session.Save()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": err.Error(),
			"success": false,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "",
		"success": true,
	})
}

func Register(c *gin.Context) {
	if !common.RegisterEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserRegisterDisabled)
		return
	}
	if !common.PasswordRegisterEnabled {
		common.ApiErrorI18n(c, i18n.MsgUserPasswordRegisterDisabled)
		return
	}
	var user model.User
	err := json.NewDecoder(c.Request.Body).Decode(&user)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	// Email is now mandatory for all password registrations (simplified flow).
	user.Email = strings.TrimSpace(user.Email)
	user.Username = strings.TrimSpace(user.Username)
	if user.Email == "" {
		common.ApiErrorI18n(c, i18n.MsgUserEmailRequired)
		return
	}

	// When the client did not supply a username, derive one from the email
	// prefix so older code paths that key on user.Username keep working.
	autoUsername := user.Username == ""
	if autoUsername {
		generated, gerr := generateUniqueUsername(user.Email)
		if gerr != nil {
			common.ApiErrorI18n(c, i18n.MsgDatabaseError)
			common.SysLog(fmt.Sprintf("generateUniqueUsername error: %v", gerr))
			return
		}
		user.Username = generated
	}

	if user.Email != "" {
		user.Email = model.NormalizeEmail(user.Email)
	}
	if err := common.Validate.Struct(&user); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserInputInvalid, map[string]any{"Error": err.Error()})
		return
	}
	// 域名策略（白/黑名单）必须在 Register 入口也强制一次。SendEmailVerification
	// 已经做过同样检查，但 admin 关闭 EmailVerificationEnabled 时该入口被跳过；
	// 此外旧的验证码也可能在策略变更前发出过。在这里再判一次保证 fail-closed。
	if domainErr := common.CheckEmailDomainPolicy(user.Email); domainErr != nil {
		common.ApiErrorMsg(c, domainErr.Error())
		return
	}
	if common.EmailVerificationEnabled {
		if user.VerificationCode == "" {
			common.ApiErrorI18n(c, i18n.MsgUserEmailVerificationRequired)
			return
		}
		if !common.VerifyCodeWithKey(user.Email, user.VerificationCode, common.EmailVerificationPurpose) {
			common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
			return
		}
	}
	exist, err := model.CheckUserExistOrDeleted(user.Username, user.Email)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		common.SysLog(fmt.Sprintf("CheckUserExistOrDeleted error: %v", err))
		return
	}
	if exist {
		common.ApiErrorI18n(c, i18n.MsgUserExists)
		return
	}
	registerIP := c.ClientIP()
	// IP one-account-only gate. Default off — historically only flipped on
	// during "新用户注册送额度" promos. Admin toggle in SystemSetting persists
	// to OptionMap["RegisterIPLimitEnabled"]. RegisterIp is always written
	// below for admin audit regardless of the toggle.
	if common.RegisterIPLimitEnabled {
		registerIPKey := common.NormalizeRegisterIPKey(registerIP)
		unlock := acquireRegisterIPLock(registerIPKey)
		defer unlock()
		ipUsed, err := model.IsRegisterIPAlreadyUsed(registerIP)
		if err != nil {
			common.ApiErrorI18n(c, i18n.MsgDatabaseError)
			common.SysLog(fmt.Sprintf("IsRegisterIPAlreadyUsed error: %v", err))
			return
		}
		if ipUsed {
			common.ApiErrorMsg(c, "当前IP已注册过账号")
			return
		}
	}
	affCode := user.AffCode // this code is the inviter's code, not the user's own code
	inviterId, err := resolveRegistrationInviterID(affCode)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
		common.SysLog(fmt.Sprintf("GetUserIdByAffCode error: %v", err))
		return
	}

	displayName := user.Username
	if autoUsername {
		if prefix := strings.SplitN(user.Email, "@", 2)[0]; prefix != "" {
			displayName = prefix
		}
	}
	if len(displayName) > model.UserNameMaxLength {
		displayName = displayName[:model.UserNameMaxLength]
	}

	registrationSite := service.ResolveSiteContext(c.Request.Host)
	cleanUser := model.User{
		Username:           user.Username,
		Password:           user.Password,
		DisplayName:        displayName,
		Email:              user.Email,
		InviterId:          inviterId,
		RegisterIp:         registerIP,
		Role:               common.RoleCommonUser, // 明确设置角色为普通用户
		RegistrationMarket: registrationSite.Market,
	}
	// Global registrations use an internal site-bound group. Domestic
	// registrations keep the existing admin-configured default group.
	if g := service.RegistrationGroupForSite(registrationSite, common.RegisterDefaultGroup); g != "" {
		cleanUser.Group = g
	}
	if err := cleanUser.Insert(inviterId); err != nil {
		// The claim key on (email, normalised address) is the authority now, so a
		// concurrent registration or bind that won the race surfaces here rather
		// than as a duplicate account. It answers with the existing "user exists"
		// contract; a case-variant of an address that is already held is refused
		// the same way.
		if errors.Is(err, model.ErrEmailAlreadyBound) {
			common.ApiErrorI18n(c, i18n.MsgUserExists)
			return
		}
		common.ApiError(c, err)
		return
	}
	RecordAnalyticsRegistration(c, cleanUser.Id)

	// 获取插入后的用户ID（GORM Create 已回填 cleanUser.Id，按 ID 反查更稳）
	var insertedUser model.User
	if err := model.DB.Where("id = ?", cleanUser.Id).First(&insertedUser).Error; err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserRegisterFailed)
		return
	}
	// 生成默认令牌
	if constant.GenerateDefaultToken {
		key, err := common.GenerateKey()
		if err != nil {
			common.ApiErrorI18n(c, i18n.MsgUserDefaultTokenFailed)
			common.SysLog("failed to generate token key: " + err.Error())
			return
		}
		// 生成默认令牌
		initialTokenName := cleanUser.Username + "的初始令牌"
		if registrationSite.Brand == "beeftv" || (service.IsDedicatedBeefTVServer() && registrationSite.Market == service.SiteMarketEnterprise) {
			initialTokenName = "beeftv-initial"
		} else if registrationSite.Market == service.SiteMarketGlobal || registrationSite.Market == service.SiteMarketEnterprise {
			initialTokenName = "beefapi-initial"
		}
		token := model.Token{
			UserId:             insertedUser.Id, // 使用插入后的用户ID
			Name:               initialTokenName,
			Key:                key,
			CreatedTime:        common.GetTimestamp(),
			AccessedTime:       common.GetTimestamp(),
			ExpiredTime:        -1,     // 永不过期
			RemainQuota:        500000, // 示例额度
			UnlimitedQuota:     true,
			ModelLimitsEnabled: false,
			SiteScope:          defaultRegistrationTokenSiteScope(registrationSite),
		}
		if registrationSite.Market == service.SiteMarketEnterprise {
			token.Group = service.EnterpriseUserGroup
		}
		if registrationSite.Market == service.SiteMarketDomestic && setting.DefaultUseAutoGroup {
			token.Group = "auto"
		}
		if err := token.Insert(); err != nil {
			common.ApiErrorI18n(c, i18n.MsgCreateDefaultTokenErr)
			return
		}
	}

	// Fire the welcome email asynchronously — must not block the registration
	// response on a slow SMTP send. Failures are logged inside the sender.
	service.SendWelcomeEmailForUserOnSite(insertedUser.Id, insertedUser.Email, registrationSite)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func defaultRegistrationTokenSiteScope(site service.SiteContext) string {
	if site.Market == service.SiteMarketEnterprise {
		return model.WalletMarketEnterprise
	}
	if site.Market == service.SiteMarketGlobal {
		return model.WalletMarketGlobal
	}
	return model.WalletMarketDomestic
}

// generateUniqueUsername builds a username from the email local part plus a
// short random suffix, retrying a few times in the unlikely event of a
// collision. Used by the simplified email-only register flow where the
// client no longer provides a username.
func generateUniqueUsername(email string) (string, error) {
	prefix := strings.SplitN(email, "@", 2)[0]
	prefix = sanitizeUsernamePrefix(prefix)
	if prefix == "" {
		prefix = "user"
	}
	const prefixCap = 12
	if len(prefix) > prefixCap {
		prefix = prefix[:prefixCap]
	}
	for i := 0; i < 5; i++ {
		candidate := fmt.Sprintf("%s_%s", prefix, common.GetRandomString(4))
		if len(candidate) > model.UserNameMaxLength {
			candidate = candidate[:model.UserNameMaxLength]
		}
		exist, err := model.CheckUserExistOrDeleted(candidate, "")
		if err != nil {
			return "", err
		}
		if !exist {
			return candidate, nil
		}
	}
	return "", errors.New("failed to allocate a unique username after retries")
}

// sanitizeUsernamePrefix keeps only [a-zA-Z0-9] and lowercases the result so
// the generated username is safe across DB collations and is human readable.
func sanitizeUsernamePrefix(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		}
	}
	return b.String()
}

func GetAllUsers(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	users, total, err := model.GetAllUsers(pageInfo, c.Query("market"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	hydrateRiskControlWhitelistUsers(users)
	views, err := model.BuildAdminUserViews(users)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(views)

	common.ApiSuccess(c, pageInfo)
	return
}

func SearchUsers(c *gin.Context) {
	keyword := c.Query("keyword")
	group := c.Query("group")
	pageInfo := common.GetPageQuery(c)
	users, total, err := model.SearchUsers(keyword, group, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), c.Query("market"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	hydrateRiskControlWhitelistUsers(users)
	views, err := model.BuildAdminUserViews(users)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(views)
	common.ApiSuccess(c, pageInfo)
	return
}

// canManageTargetRole reports whether the acting role may administer a target
// that currently holds targetRole. Root manages everyone; every other role
// must be strictly higher than the target. Shared by the user-management
// handlers and the admin credential-reset paths (passkey) so a new entry point
// cannot silently reintroduce the "manage an equal/root peer" hole.
func canManageTargetRole(myRole int, targetRole int) bool {
	return myRole == common.RoleRootUser || myRole > targetRole
}

func GetUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	hydrateRiskControlWhitelistUser(user)
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionSameLevel)
		return
	}
	affCount, err := model.CountInviteesByInviterId(user.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	user.AffCount = int(affCount)
	views, err := model.BuildAdminUserViews([]*model.User{user})
	if err != nil || len(views) != 1 {
		if err == nil {
			err = errors.New("failed to build admin user view")
		}
		common.ApiError(c, err)
		return
	}
	view := views[0]
	overrides, overrideErr := model.GetAffiliateRateOverrides(user.Id)
	if overrideErr != nil {
		common.ApiError(c, overrideErr)
		return
	}
	if user.AffRateOverride != nil {
		rate := *user.AffRateOverride
		overrides[model.WalletMarketDomestic] = &rate
	} else if overrides != nil {
		overrides[model.WalletMarketDomestic] = nil
	}
	balances := map[string]model.AffiliateBalanceSnapshot{}
	for _, market := range []string{model.WalletMarketDomestic, model.WalletMarketGlobal, model.WalletMarketEnterprise} {
		balance, balanceErr := model.GetAffiliateBalance(user.Id, market)
		if balanceErr != nil {
			common.ApiError(c, balanceErr)
			return
		}
		balances[market] = balance
	}
	view.AffRateOverrides = overrides
	view.AffiliateBalances = balances
	hydrateAdminUserPaymentRiskView(view, time.Now())
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    view,
	})
	return
}

func hydrateRiskControlWhitelistUser(user *model.User) {
	if user == nil {
		return
	}
	user.RiskControlWhitelisted = setting.IsRiskControlWhitelistedUser(user.Id)
}

func hydrateRiskControlWhitelistUsers(users []*model.User) {
	if len(users) == 0 {
		return
	}
	whitelistedUsers, err := setting.ParseRiskControlUserWhitelist(setting.RiskControlUserWhitelist)
	if err != nil {
		common.SysError(fmt.Sprintf("parse risk control user whitelist failed: %v", err))
		return
	}
	for _, user := range users {
		if user == nil {
			continue
		}
		_, ok := whitelistedUsers[user.Id]
		user.RiskControlWhitelisted = ok
	}
}

// GetSelfAccessToken returns the caller's own system-management token, read-only.
//
// The admin surfaces must never expose another account's token (see the
// json:"-" tag on model.User.AccessToken), but the owner still needs to read back
// the token they already hold: minting one on every page view rotates the
// credential and invalidates any client that was already configured with it.
//
// This endpoint therefore takes no identifier — the identity comes from the
// verified request context, which middleware.UserAuth fills from either the
// dashboard cookie session or an access token — and it never generates,
// rotates or clears anything. An administrator calling it gets their own token
// (or an empty string), never a target's.
func GetSelfAccessToken(c *gin.Context) {
	id := c.GetInt("id")
	if id <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "未登录"})
		return
	}
	user, err := model.GetUserById(id, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"access_token": user.GetAccessToken(),
		},
	})
	return
}

func GenerateAccessToken(c *gin.Context) {
	id := c.GetInt("id")
	user, err := model.GetUserById(id, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// get rand int 28-32
	randI := common.GetRandomInt(4)
	key, err := common.GenerateRandomKey(29 + randI)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgGenerateFailed)
		common.SysLog("failed to generate key: " + err.Error())
		return
	}
	user.SetAccessToken(key)

	if model.DB.Where("access_token = ?", user.AccessToken).First(user).RowsAffected != 0 {
		common.ApiErrorI18n(c, i18n.MsgUuidDuplicate)
		return
	}

	if err := user.Update(false); err != nil {
		common.ApiError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    user.AccessToken,
	})
	return
}

type TransferAffQuotaRequest struct {
	Quota          int    `json:"quota" binding:"required"`
	IdempotencyKey string `json:"idempotency_key"`
}

func TransferAffQuota(c *gin.Context) {
	id := c.GetInt("id")
	if _, err := model.GetUserById(id, true); err != nil {
		common.ApiError(c, err)
		return
	}
	tran := TransferAffQuotaRequest{}
	if err := c.ShouldBindJSON(&tran); err != nil {
		common.ApiError(c, err)
		return
	}
	_, err := model.TransferAffiliateQuotaToWalletWithKey(id, requestAffiliateMarket(c), tran.Quota, tran.IdempotencyKey)
	if errors.Is(err, model.ErrAffiliateIdempotencyConflict) {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserTransferFailed, map[string]any{"Error": err.Error()})
		return
	}
	common.ApiSuccessI18n(c, i18n.MsgUserTransferSuccess, nil)
}

func GetAffCode(c *gin.Context) {
	id := c.GetInt("id")
	user, err := model.GetUserById(id, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if user.AffCode == "" {
		user.AffCode = common.GetRandomString(4)
		if err := user.Update(false); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    user.AffCode,
	})
	return
}

func GetSelf(c *gin.Context) {
	id := c.GetInt("id")
	userRole := c.GetInt("role")
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// Hide admin remarks: set to empty to trigger omitempty tag, ensuring the remark field is not included in JSON returned to regular users
	user.Remark = ""
	visibleQuota := user.Quota
	visibleUsedQuota := user.UsedQuota
	visibleRequestCount := user.RequestCount
	siteMarket := middleware.GetSiteContext(c).Market
	if siteMarket == service.SiteMarketGlobal || siteMarket == service.SiteMarketEnterprise {
		wallet, walletErr := model.GetUserWalletForMarket(user.Id, siteMarket)
		if walletErr != nil {
			common.ApiError(c, walletErr)
			return
		}
		visibleQuota = wallet.Quota
		visibleUsedQuota = wallet.UsedQuota
		visibleRequestCount = wallet.RequestCount
	}
	affiliateBalance, affErr := model.GetAffiliateBalance(user.Id, siteMarket)
	if affErr != nil {
		common.ApiError(c, affErr)
		return
	}

	// 计算用户权限信息
	permissions := calculateUserPermissions(userRole)

	// 获取用户设置并提取sidebar_modules；剥离管理员专属的并发与频率覆盖，避免普通用户从 /api/user/self 读到运营限额数字
	userSetting := user.GetSetting()
	visibleSetting := sanitizeSelfUserSetting(user.Setting, userSetting)
	affCount, err := model.CountInviteesByInviterId(user.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	// 构建响应数据，包含用户信息和权限
	responseData := map[string]interface{}{
		"id":                user.Id,
		"username":          user.Username,
		"display_name":      user.DisplayName,
		"role":              user.Role,
		"status":            user.Status,
		"email":             user.Email,
		"github_id":         user.GitHubId,
		"discord_id":        user.DiscordId,
		"oidc_id":           user.OidcId,
		"google_id":         user.GoogleId,
		"wechat_id":         user.WeChatId,
		"telegram_id":       user.TelegramId,
		"group":             user.Group,
		"quota":             visibleQuota,
		"used_quota":        visibleUsedQuota,
		"request_count":     visibleRequestCount,
		"aff_code":          user.AffCode,
		"aff_count":         affCount,
		"aff_quota":         affiliateBalance.AffQuota,
		"aff_history_quota": affiliateBalance.AffHistory,
		"inviter_id":        user.InviterId,
		"register_ip":       user.RegisterIp,
		"linux_do_id":       user.LinuxDOId,
		"setting":           visibleSetting,
		"stripe_customer":   user.StripeCustomer,
		"sidebar_modules":   userSetting.SidebarModules, // 正确提取sidebar_modules字段
		"permissions":       permissions,                // 新增权限字段
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    responseData,
	})
	return
}

// sanitizeSelfUserSetting removes admin-only concurrency and rate-limit
// overrides before returning users.setting to the account owner on /api/user/self.
func sanitizeSelfUserSetting(raw string, parsed dto.UserSetting) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		// Fall back to struct marshal only if raw JSON was somehow malformed.
		if parsed.RelayMaxConcurrent == 0 && parsed.ExternalAPIMaxConcurrent == 0 && parsed.ExternalAPIImageIPM == 0 && parsed.ExternalAPIRequestRPM == 0 && len(parsed.ExternalAPIModelLimits) == 0 {
			return raw
		}
		cleaned := parsed
		cleaned.RelayMaxConcurrent = 0
		cleaned.ExternalAPIMaxConcurrent = 0
		cleaned.ExternalAPIImageIPM = 0
		cleaned.ExternalAPIRequestRPM = 0
		cleaned.ExternalAPIModelLimits = nil
		out, mErr := json.Marshal(cleaned)
		if mErr != nil {
			return ""
		}
		return string(out)
	}
	removed := false
	for _, key := range []string{
		"relay_max_concurrent",
		"external_api_max_concurrent",
		"external_api_image_ipm",
		"external_api_request_rpm",
		"external_api_model_limits",
	} {
		if _, exists := fields[key]; exists {
			delete(fields, key)
			removed = true
		}
	}
	if !removed {
		return raw
	}
	if len(fields) == 0 {
		return ""
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	return string(out)
}

// ClaimFeedbackSurvey keeps cached clients compatible after the survey campaign
// ended. Never display the invitation or mutate the account's survey history.
func ClaimFeedbackSurvey(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"show": false,
		},
	})
}

// 计算用户权限的辅助函数
func calculateUserPermissions(userRole int) map[string]interface{} {
	permissions := map[string]interface{}{}

	// 根据用户角色计算权限
	if userRole == common.RoleRootUser {
		// 超级管理员不需要边栏设置功能
		permissions["sidebar_settings"] = false
		permissions["sidebar_modules"] = map[string]interface{}{}
	} else if userRole == common.RoleAdminUser {
		// 管理员可以设置边栏，但不包含系统设置功能
		permissions["sidebar_settings"] = true
		permissions["sidebar_modules"] = map[string]interface{}{
			"admin": map[string]interface{}{
				"setting": false, // 管理员不能访问系统设置
			},
		}
	} else {
		// 普通用户只能设置个人功能，不包含管理员区域
		permissions["sidebar_settings"] = true
		permissions["sidebar_modules"] = map[string]interface{}{
			"admin": false, // 普通用户不能访问管理员区域
		}
	}

	return permissions
}

// 根据用户角色生成默认的边栏配置
func generateDefaultSidebarConfig(userRole int) string {
	defaultConfig := map[string]interface{}{}

	// 聊天区域 - 所有用户都可以访问
	defaultConfig["chat"] = map[string]interface{}{
		"enabled":    true,
		"playground": true,
		"chat":       true,
	}

	// 控制台区域 - 所有用户都可以访问
	defaultConfig["console"] = map[string]interface{}{
		"enabled":    true,
		"detail":     true,
		"token":      true,
		"log":        true,
		"midjourney": true,
		"task":       true,
	}

	// 个人中心区域 - 所有用户都可以访问
	defaultConfig["personal"] = map[string]interface{}{
		"enabled":  true,
		"topup":    true,
		"personal": true,
	}

	// 管理员区域 - 根据角色决定
	if userRole == common.RoleAdminUser {
		// 管理员可以访问管理员区域，但不能访问系统设置
		defaultConfig["admin"] = map[string]interface{}{
			"enabled":    true,
			"channel":    true,
			"models":     true,
			"redemption": true,
			"user":       true,
			"setting":    false, // 管理员不能访问系统设置
		}
	} else if userRole == common.RoleRootUser {
		// 超级管理员可以访问所有功能
		defaultConfig["admin"] = map[string]interface{}{
			"enabled":    true,
			"channel":    true,
			"models":     true,
			"redemption": true,
			"user":       true,
			"setting":    true,
		}
	}
	// 普通用户不包含admin区域

	// 转换为JSON字符串
	configBytes, err := json.Marshal(defaultConfig)
	if err != nil {
		common.SysLog("生成默认边栏配置失败: " + err.Error())
		return ""
	}

	return string(configBytes)
}

func GetUserModels(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		id = c.GetInt("id")
	}
	user, err := model.GetUserCache(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	selectedGroup := strings.TrimSpace(c.Query("group"))
	if wantsConsumerPublicGroups(c) {
		market := service.ResolveSiteContext(c.Request.Host).Market
		catalog := service.BuildConsumerChatCatalog(user.Group, market)
		data := catalog.Models
		if selectedGroup != "" {
			if !service.GroupIsConsumerEligible(user.Group, market, selectedGroup) {
				data = []string{}
			} else {
				data = model.GetGroupEnabledModels(selectedGroup)
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    data,
			"groups":  catalog.Groups,
			"routes":  catalog.Routes,
		})
		return
	}
	if selectedGroup != "" {
		if user.Role < common.RoleAdminUser && !service.GroupInUserUsableGroups(user.Group, selectedGroup) {
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"message": "",
				"data":    []string{},
			})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    model.GetGroupEnabledModels(selectedGroup),
		})
		return
	}
	groups := service.GetUserUsableGroups(user.Group)
	var models []string
	for group := range groups {
		for _, g := range model.GetGroupEnabledModels(group) {
			if !common.StringsContains(models, g) {
				models = append(models, g)
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    models,
	})
	return
}

func enabledModelsForGroups(groups map[string]string) []string {
	var models []string
	for group := range groups {
		for _, name := range model.GetGroupEnabledModels(group) {
			if !common.StringsContains(models, name) {
				models = append(models, name)
			}
		}
	}
	return models
}

func UpdateUser(c *gin.Context) {
	var updatedUser model.User
	err := json.NewDecoder(c.Request.Body).Decode(&updatedUser)
	if err != nil || updatedUser.Id == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if updatedUser.Password == "" {
		updatedUser.Password = "$I_LOVE_U" // make Validator happy :)
	}
	if err := common.Validate.Struct(&updatedUser); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserInputInvalid, map[string]any{"Error": err.Error()})
		return
	}
	originUser, err := model.GetUserById(updatedUser.Id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, originUser.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}
	if !canManageTargetRole(myRole, updatedUser.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserCannotCreateHigherLevel)
		return
	}
	if updatedUser.Password == "$I_LOVE_U" {
		updatedUser.Password = "" // rollback to what it should be
	}
	updatePassword := updatedUser.Password != ""
	if err := updatedUser.Edit(updatePassword); err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

// parseOptionalConcurrencyField parses an optional integer concurrency field
// from a JSON object map. Null or empty string resets the override to 0.
func parseOptionalConcurrencyField(raw map[string]json.RawMessage, key string, maxAllowed int) (present bool, limit int, err error) {
	fieldRaw, ok := raw[key]
	if !ok {
		return false, 0, nil
	}
	trimmed := strings.TrimSpace(string(fieldRaw))
	if trimmed == "null" || trimmed == `""` {
		return true, 0, nil
	}
	var parsed int
	if err := common.Unmarshal(fieldRaw, &parsed); err != nil {
		return true, 0, errors.New("invalid_params")
	}
	if parsed < 0 || parsed > maxAllowed {
		return true, 0, fmt.Errorf("%s must be an integer in [0, %d]", key, maxAllowed)
	}
	return true, parsed, nil
}

// SetUserConcurrency sets or clears per-user concurrency overrides (admin only).
//
// PUT /api/user/:id/concurrency
//
// Body (at least one key required):
//
//	{ "max_concurrent": 350 }              // custom account-wide relay concurrency limit (0 or null clears)
//	{ "external_api_max_concurrent": 20 }  // custom external manual API key concurrency limit (0 or null clears)
//	{ "external_api_image_ipm": 60 }       // custom external manual API key images/minute limit (0 or null clears)
//	{ "external_api_request_rpm": 120 }    // custom external manual API key requests/minute limit (0 or null clears)
func SetUserConcurrency(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var raw map[string]json.RawMessage
	if err := common.DecodeJson(c.Request.Body, &raw); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	hasRelay, relayLimit, err := parseOptionalConcurrencyField(raw, "max_concurrent", performance_setting.MaxRelayUserConcurrency)
	if err != nil {
		if err.Error() == "invalid_params" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	hasExternal, externalLimit, err := parseOptionalConcurrencyField(raw, "external_api_max_concurrent", operation_setting.MaxExternalAPIMaxConcurrentPerUser)
	if err != nil {
		if err.Error() == "invalid_params" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	hasIPM, ipmLimit, err := parseOptionalConcurrencyField(raw, "external_api_image_ipm", operation_setting.MaxExternalAPIRateLimitPerMinute)
	if err != nil {
		if err.Error() == "invalid_params" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	hasRPM, rpmLimit, err := parseOptionalConcurrencyField(raw, "external_api_request_rpm", operation_setting.MaxExternalAPIRateLimitPerMinute)
	if err != nil {
		if err.Error() == "invalid_params" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	hasModelLimits, fullModelLimits, err := parseOptionalExternalAPIModelLimitsField(raw, "external_api_model_limits")
	if err != nil {
		if err.Error() == "invalid_params" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	hasModelPatch, modelPatch, err := parseOptionalExternalAPIModelLimitPatchField(raw, "external_api_model_limit_patch")
	if err != nil {
		if err.Error() == "invalid_params" {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		} else {
			common.ApiError(c, err)
		}
		return
	}
	if hasModelLimits && hasModelPatch {
		common.ApiError(c, errors.New("cannot specify both external_api_model_limits and external_api_model_limit_patch"))
		return
	}
	if !hasRelay && !hasExternal && !hasIPM && !hasRPM && !hasModelLimits && !hasModelPatch {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	originUser, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, originUser.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}

	updatedSettings, err := model.MutateUserSettingCAS(id, func(current *dto.UserSetting) (bool, error) {
		changed := false
		if hasRelay && current.RelayMaxConcurrent != relayLimit {
			current.RelayMaxConcurrent = relayLimit
			changed = true
		}
		if hasExternal && current.ExternalAPIMaxConcurrent != externalLimit {
			current.ExternalAPIMaxConcurrent = externalLimit
			changed = true
		}
		if hasIPM && current.ExternalAPIImageIPM != ipmLimit {
			current.ExternalAPIImageIPM = ipmLimit
			changed = true
		}
		if hasRPM && current.ExternalAPIRequestRPM != rpmLimit {
			current.ExternalAPIRequestRPM = rpmLimit
			changed = true
		}
		if hasModelLimits {
			if len(fullModelLimits) == 0 {
				if len(current.ExternalAPIModelLimits) > 0 {
					current.ExternalAPIModelLimits = nil
					changed = true
				}
			} else if !externalAPIModelLimitsEqual(current.ExternalAPIModelLimits, fullModelLimits) {
				current.ExternalAPIModelLimits = fullModelLimits
				changed = true
			}
		}
		if hasModelPatch {
			next := make(map[string]operation_setting.ExternalAPIModelLimit, len(current.ExternalAPIModelLimits)+1)
			hadTarget := false
			prevEntry := operation_setting.ExternalAPIModelLimit{}
			for k, v := range current.ExternalAPIModelLimits {
				normKey, kErr := operation_setting.ValidateExternalAPIModelName(k)
				if kErr != nil || (v.MaxConcurrent <= 0 && v.RequestRPM <= 0) {
					continue
				}
				canon := service.CanonicalExternalAPIModelKey(normKey)
				if canon == modelPatch.Model {
					if !hadTarget || normKey == modelPatch.Model {
						prevEntry = v
					}
					hadTarget = true
					changed = changed || normKey != modelPatch.Model
					continue
				}
				next[normKey] = v
			}
			if modelPatch.MaxConcurrent == 0 && modelPatch.RequestRPM == 0 {
				if hadTarget {
					changed = true
				}
			} else {
				entry := operation_setting.ExternalAPIModelLimit{
					MaxConcurrent: modelPatch.MaxConcurrent,
					RequestRPM:    modelPatch.RequestRPM,
				}
				if !hadTarget || prevEntry != entry {
					if !hadTarget && len(next) >= operation_setting.MaxExternalAPIModelLimitUserEntries {
						return false, fmt.Errorf("external API model limits exceed maximum of %d entries", operation_setting.MaxExternalAPIModelLimitUserEntries)
					}
					changed = true
				}
				next[modelPatch.Model] = entry
			}
			if len(next) == 0 {
				current.ExternalAPIModelLimits = nil
			} else {
				current.ExternalAPIModelLimits = next
			}
		}
		return changed, nil
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}

	finalRelayLimit := max(0, updatedSettings.RelayMaxConcurrent)
	relayCfg := common.GetRelayIngressLimitConfig()
	defaultRelayLimit := max(0, relayCfg.DefaultMaxConcurrentPerUser)
	effectiveRelay := 0
	if relayCfg.UserConcurrencyEnabled {
		effectiveRelay = finalRelayLimit
		if effectiveRelay <= 0 {
			effectiveRelay = defaultRelayLimit
		}
	}

	finalExternalLimit := max(0, updatedSettings.ExternalAPIMaxConcurrent)
	defaultExternalLimit := operation_setting.GetExternalAPIMaxConcurrentPerUser()
	effectiveExternal := finalExternalLimit
	if effectiveExternal <= 0 {
		effectiveExternal = defaultExternalLimit
	}

	finalIPM := max(0, updatedSettings.ExternalAPIImageIPM)
	defaultIPM := operation_setting.GetExternalAPIImageIPMPerUser()
	effectiveIPM := finalIPM
	if effectiveIPM <= 0 {
		effectiveIPM = defaultIPM
	}
	finalRPM := max(0, updatedSettings.ExternalAPIRequestRPM)
	defaultRPM := operation_setting.GetExternalAPIRequestRPMPerUser()
	effectiveRPM := finalRPM
	if effectiveRPM <= 0 {
		effectiveRPM = defaultRPM
	}
	auditUserID := c.GetInt("id")
	if auditUserID <= 0 {
		auditUserID = originUser.Id
	}
	if hasIPM {
		logMsg := fmt.Sprintf("admin set user %s external_api_image_ipm = %d (effective=%d)", originUser.Username, finalIPM, effectiveIPM)
		if finalIPM == 0 {
			logMsg = fmt.Sprintf("admin cleared user %s external_api_image_ipm override (follow default=%d)", originUser.Username, defaultIPM)
		}
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
		common.SysLog(logMsg)
	}
	if hasRPM {
		logMsg := fmt.Sprintf("admin set user %s external_api_request_rpm = %d (effective=%d)", originUser.Username, finalRPM, effectiveRPM)
		if finalRPM == 0 {
			logMsg = fmt.Sprintf("admin cleared user %s external_api_request_rpm override (follow default=%d)", originUser.Username, defaultRPM)
		}
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
		common.SysLog(logMsg)
	}
	if hasRelay {
		logMsg := fmt.Sprintf("admin set user %s relay_max_concurrent = %d (effective=%d)", originUser.Username, finalRelayLimit, effectiveRelay)
		if finalRelayLimit == 0 {
			logMsg = fmt.Sprintf("admin cleared user %s relay_max_concurrent override (follow default=%d)", originUser.Username, defaultRelayLimit)
		}
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
		common.SysLog(logMsg)
	}
	if hasExternal {
		logMsg := fmt.Sprintf("admin set user %s external_api_max_concurrent = %d (effective=%d)", originUser.Username, finalExternalLimit, effectiveExternal)
		if finalExternalLimit == 0 {
			logMsg = fmt.Sprintf("admin cleared user %s external_api_max_concurrent override (follow default=%d)", originUser.Username, defaultExternalLimit)
		}
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
		common.SysLog(logMsg)
	}
	if hasModelPatch {
		logMsg := fmt.Sprintf("admin set user %s external_api_model_limit %s (max_concurrent=%d, request_rpm=%d)", originUser.Username, modelPatch.Model, modelPatch.MaxConcurrent, modelPatch.RequestRPM)
		if modelPatch.MaxConcurrent == 0 && modelPatch.RequestRPM == 0 {
			logMsg = fmt.Sprintf("admin cleared user %s external_api_model_limit %s", originUser.Username, modelPatch.Model)
		}
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
		common.SysLog(logMsg)
	}
	if hasModelLimits {
		logMsg := fmt.Sprintf("admin replaced user %s external_api_model_limits (%d models)", originUser.Username, len(updatedSettings.ExternalAPIModelLimits))
		model.RecordLog(auditUserID, model.LogTypeManage, logMsg)
		common.SysLog(logMsg)
	}
	responseModelLimits := cloneExternalAPIModelLimitsMap(updatedSettings.ExternalAPIModelLimits)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"relay_max_concurrent":                  finalRelayLimit,
			"default_relay_max_concurrent":          defaultRelayLimit,
			"effective_relay_max_concurrent":        effectiveRelay,
			"external_api_max_concurrent":           finalExternalLimit,
			"default_external_api_max_concurrent":   defaultExternalLimit,
			"effective_external_api_max_concurrent": effectiveExternal,
			"external_api_image_ipm":                finalIPM,
			"default_external_api_image_ipm":        defaultIPM,
			"effective_external_api_image_ipm":      effectiveIPM,
			"external_api_request_rpm":              finalRPM,
			"default_external_api_request_rpm":      defaultRPM,
			"effective_external_api_request_rpm":    effectiveRPM,
			"external_api_model_limits":             responseModelLimits,
		},
	})
}

// SetUserAffRate 单用户邀请返佣比例覆盖（admin only）。
//
// PUT /api/user/:id/aff_rate
//
// Body:
//
//	{ "rate": 0.15 }   // 设置该用户作为邀请人时的返佣比例为 15%
//	{ "rate": null }   // 清除覆盖，恢复使用全局 QuotaForInviterRate
//
// 校验：rate 必须在 [0, 1] 区间。设为 0 = 显式关闭返佣（区别于 null = 跟随全局）。
// MaxSingleQuotaIncrease cap 在 RewardInviterForTopup 仍然兜底，即便此处误设
// 为 1.0 也不会单次超额返佣。
func SetUserAffRate(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	// 用 map 解码以区分"未传 rate"和"显式 null"
	var raw map[string]json.RawMessage
	if err := common.DecodeJson(c.Request.Body, &raw); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	rateRaw, present := raw["rate"]
	if !present {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	// 解析 rate：null 或 0~1 浮点
	var rate *float64
	if string(rateRaw) != "null" {
		var f float64
		if err := common.Unmarshal(rateRaw, &f); err != nil {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		if f < 0 || f > 1 {
			common.ApiError(c, errors.New("rate must be between 0 and 1"))
			return
		}
		rate = &f
	}
	market := model.WalletMarketDomestic
	if marketRaw, hasMarket := raw["market"]; hasMarket && string(marketRaw) != "null" && string(marketRaw) != `""` {
		var marketValue string
		if err := common.Unmarshal(marketRaw, &marketValue); err != nil {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		parsed, ok := parseAdminAffiliateMarket(marketValue)
		if !ok {
			common.ApiErrorMsg(c, "无效市场")
			return
		}
		market = parsed
	}

	// 检查目标用户存在且权限足够
	target, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= target.Role && myRole != common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}

	if err := model.SetAffiliateRateOverride(id, market, rate); err != nil {
		common.ApiError(c, err)
		return
	}

	// 记录变更（钱流改动必须留痕）
	logMsg := fmt.Sprintf("admin set user %s aff_rate_override = %s",
		target.Username,
		func() string {
			if rate == nil {
				return fmt.Sprintf("NULL (use %s default)", market)
			}
			return fmt.Sprintf("%.4f (%.2f%%) [%s]", *rate, *rate*100, market)
		}(),
	)
	model.RecordLog(target.Id, model.LogTypeManage, logMsg)
	common.SysLog(logMsg)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

type setUserRiskControlWhitelistRequest struct {
	Whitelisted *bool `json:"whitelisted"`
}

var riskControlUserWhitelistUpdateLock sync.Mutex

// SetUserRiskControlWhitelist toggles one user in RiskControlUserWhitelist.
//
// PUT /api/user/:id/risk_control_whitelist
//
// Body:
//
//	{ "whitelisted": true }
//	{ "whitelisted": false }
func SetUserRiskControlWhitelist(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}

	var req setUserRiskControlWhitelistRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.Whitelisted == nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	target, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	riskControlUserWhitelistUpdateLock.Lock()
	nextValue, _, err := model.UpdateRiskControlUserWhitelistOption(id, *req.Whitelisted)
	riskControlUserWhitelistUpdateLock.Unlock()
	if err != nil {
		common.ApiError(c, err)
		return
	}

	action := "removed from"
	if *req.Whitelisted {
		action = "added to"
	}
	logMsg := fmt.Sprintf("admin %s risk control whitelist: user_id=%d username=%s", action, target.Id, target.Username)
	model.RecordLog(target.Id, model.LogTypeManage, logMsg)
	common.SysLog(logMsg)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"id":                          id,
			"risk_control_whitelisted":    *req.Whitelisted,
			"risk_control_user_whitelist": nextValue,
		},
	})
}

type setUserInviterRequest struct {
	InviterId *int `json:"inviter_id"`
}

func inviteCycleExists(targetId, inviterId int) (bool, error) {
	if targetId <= 0 || inviterId <= 0 {
		return false, nil
	}
	seen := map[int]bool{}
	currentId := inviterId
	for currentId > 0 {
		if currentId == targetId {
			return true, nil
		}
		if seen[currentId] {
			return true, nil
		}
		seen[currentId] = true

		var row struct {
			InviterId int `gorm:"column:inviter_id"`
		}
		result := model.DB.Model(&model.User{}).
			Select("inviter_id").
			Where("id = ?", currentId).
			Scan(&row)
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected == 0 {
			return false, nil
		}
		currentId = row.InviterId
	}
	return false, nil
}

// The inviter recount and its row locks live in model.ReassignUserInviter
// (model/user_inviter.go): the lock set has to cover the target row as well as
// the old and new inviter, in one ascending order, before the first write.

// SetUserInviter modifies the inviter relationship for an existing user.
//
// PUT /api/user/:id/inviter
//
// Body:
//
//	{ "inviter_id": 123 } // set inviter
//	{ "inviter_id": 0 }   // clear inviter
func SetUserInviter(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	var req setUserInviterRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.InviterId == nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	newInviterId := *req.InviterId
	if newInviterId < 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if newInviterId == id {
		common.ApiError(c, errors.New("不能把用户设为自己的邀请人"))
		return
	}

	target, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= target.Role && myRole != common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}

	if newInviterId > 0 {
		inviter, err := model.GetUserById(newInviterId, false)
		if err != nil {
			common.ApiError(c, errors.New("邀请人不存在"))
			return
		}
		if myRole <= inviter.Role && myRole != common.RoleRootUser {
			common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
			return
		}
		hasCycle, err := inviteCycleExists(id, newInviterId)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if hasCycle {
			common.ApiError(c, errors.New("邀请关系存在循环"))
			return
		}
	}

	oldInviterId := target.InviterId
	// One transaction, one ordered lock set covering the target and both
	// inviters, the re-derivation of the affected aff_count values, and the
	// re-validation of the new inviter under the lock.
	if err := model.ReassignUserInviter(id, newInviterId); err != nil {
		common.ApiError(c, err)
		return
	}

	logMsg := fmt.Sprintf("admin set user %s inviter from %d to %d", target.Username, oldInviterId, newInviterId)
	model.RecordLog(target.Id, model.LogTypeManage, logMsg)
	common.SysLog(logMsg)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"inviter_id": newInviterId,
		},
	})
}

func AdminClearUserBinding(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	bindingType := strings.ToLower(strings.TrimSpace(c.Param("binding_type")))
	if bindingType == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionSameLevel)
		return
	}

	if err := user.ClearBinding(bindingType); err != nil {
		common.ApiError(c, err)
		return
	}

	model.RecordLog(user.Id, model.LogTypeManage, fmt.Sprintf("admin cleared %s binding for user %s", bindingType, user.Username))

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "success",
	})
}

func UpdateSelf(c *gin.Context) {
	var requestData map[string]interface{}
	err := json.NewDecoder(c.Request.Body).Decode(&requestData)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	// 检查是否是用户设置更新请求 (sidebar_modules 或 language)
	if sidebarModules, sidebarExists := requestData["sidebar_modules"]; sidebarExists {
		sidebarModulesStr, ok := sidebarModules.(string)
		if !ok {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		userId := c.GetInt("id")
		// CAS 更新 setting 列：避免整份快照覆盖并发额度 HINCRBY 或管理员并发配额。
		if _, err := model.MutateUserSettingCAS(userId, func(current *dto.UserSetting) (bool, error) {
			if current.SidebarModules == sidebarModulesStr {
				return false, nil
			}
			current.SidebarModules = sidebarModulesStr
			return true, nil
		}); err != nil {
			common.ApiErrorI18n(c, i18n.MsgUpdateFailed)
			return
		}

		common.ApiSuccessI18n(c, i18n.MsgUpdateSuccess, nil)
		return
	}

	// 检查是否是语言偏好更新请求
	if language, langExists := requestData["language"]; langExists {
		langStr, ok := language.(string)
		if !ok {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		userId := c.GetInt("id")
		// CAS 更新 setting 列：同样只写 setting 列并防止并发覆盖。
		if _, err := model.MutateUserSettingCAS(userId, func(current *dto.UserSetting) (bool, error) {
			if current.Language == langStr {
				return false, nil
			}
			current.Language = langStr
			return true, nil
		}); err != nil {
			common.ApiErrorI18n(c, i18n.MsgUpdateFailed)
			return
		}

		common.ApiSuccessI18n(c, i18n.MsgUpdateSuccess, nil)
		return
	}

	// 原有的用户信息更新逻辑
	var user model.User
	requestDataBytes, err := json.Marshal(requestData)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	err = json.Unmarshal(requestDataBytes, &user)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if user.Password == "" {
		user.Password = "$I_LOVE_U" // make Validator happy :)
	}
	if err := common.Validate.Struct(&user); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidInput)
		return
	}

	cleanUser := model.User{
		Id:          c.GetInt("id"),
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.DisplayName,
	}
	if user.Password == "$I_LOVE_U" {
		user.Password = "" // rollback to what it should be
		cleanUser.Password = ""
	}
	updatePassword, err := checkUpdatePassword(user.OriginalPassword, user.Password, cleanUser.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := cleanUser.Update(updatePassword); err != nil {
		common.ApiError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func checkUpdatePassword(originalPassword string, newPassword string, userId int) (updatePassword bool, err error) {
	var currentUser *model.User
	currentUser, err = model.GetUserById(userId, true)
	if err != nil {
		return
	}

	// 密码不为空,需要验证原密码
	// 支持第一次账号绑定时原密码为空的情况
	if !common.ValidatePasswordAndHash(originalPassword, currentUser.Password) && currentUser.Password != "" {
		err = fmt.Errorf("原密码错误")
		return
	}
	if newPassword == "" {
		return
	}
	updatePassword = true
	return
}

func DeleteUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	originUser, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= originUser.Role {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}
	err = model.HardDeleteUserById(id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
		})
		return
	}
}

func DeleteSelf(c *gin.Context) {
	id := c.GetInt("id")
	user, _ := model.GetUserById(id, false)

	if user.Role == common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserCannotDeleteRootUser)
		return
	}

	err := model.DeleteUserById(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func CreateUser(c *gin.Context) {
	var user model.User
	err := json.NewDecoder(c.Request.Body).Decode(&user)
	user.Username = strings.TrimSpace(user.Username)
	if err != nil || user.Username == "" || user.Password == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if err := common.Validate.Struct(&user); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserInputInvalid, map[string]any{"Error": err.Error()})
		return
	}
	if user.DisplayName == "" {
		user.DisplayName = user.Username
	}
	myRole := c.GetInt("role")
	if user.Role >= myRole {
		common.ApiErrorI18n(c, i18n.MsgUserCannotCreateHigherLevel)
		return
	}
	// Even for admin users, we cannot fully trust them!
	cleanUser := model.User{
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.DisplayName,
		Role:        user.Role, // 保持管理员设置的角色
	}
	if err := cleanUser.Insert(0); err != nil {
		common.ApiError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

type ManageRequest struct {
	Id     int     `json:"id"`
	Action string  `json:"action"`
	Value  int     `json:"value"`
	Amount float64 `json:"amount"`
	Mode   string  `json:"mode"`
	Market string  `json:"market"`
}

type AdminWalletAdjustmentRequest struct {
	Mode           string `json:"mode"`
	Value          int    `json:"value"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

func AdjustUserWallet(c *gin.Context) {
	userID, err := strconv.Atoi(c.Param("id"))
	if err != nil || userID <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	market := strings.ToLower(strings.TrimSpace(c.Param("market")))
	if market != model.WalletMarketDomestic && market != model.WalletMarketGlobal && market != model.WalletMarketEnterprise {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	var req AdminWalletAdjustmentRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	target, err := model.GetUserById(userID, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= target.Role && myRole != common.RoleRootUser {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}
	snapshot, replayed, err := model.AdjustUserWalletByAdmin(
		userID,
		market,
		req.Mode,
		req.Value,
		req.Reason,
		c.GetInt("id"),
		req.IdempotencyKey,
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !replayed {
		model.RecordLog(userID, model.LogTypeManage, fmt.Sprintf(
			"管理员调整%s钱包：mode=%s value=%s after=%s reason=%s admin=%d",
			market,
			req.Mode,
			logger.LogQuota(req.Value),
			logger.LogQuota(snapshot.Quota),
			strings.TrimSpace(req.Reason),
			c.GetInt("id"),
		))
	}
	common.ApiSuccess(c, gin.H{"wallet": snapshot, "replayed": replayed})
}

func resolveNewUserExperienceQuota(req ManageRequest) (int, float64, error) {
	if common.QuotaPerUnit <= 0 {
		return 0, 0, errors.New("额度换算配置异常")
	}
	if req.Value > 0 {
		if int64(req.Value) > model.MaxSingleQuotaIncrease {
			return 0, 0, errors.New("quota 单次增加超过安全上限，已拒绝")
		}
		amountUSD := float64(req.Value) / common.QuotaPerUnit
		return req.Value, amountUSD, nil
	}
	if req.Amount <= 0 || math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) {
		return 0, 0, errors.New("体验额度金额必须大于 0")
	}
	quotaDecimal := decimal.NewFromFloat(req.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	maxQuota := decimal.NewFromInt(model.MaxSingleQuotaIncrease)
	if quotaDecimal.GreaterThan(maxQuota) {
		return 0, 0, errors.New("quota 单次增加超过安全上限，已拒绝")
	}
	quota := int(quotaDecimal.IntPart())
	if quota <= 0 {
		return 0, 0, errors.New("体验额度金额过小")
	}
	return quota, req.Amount, nil
}

func formatNewUserExperienceAmount(amount float64) string {
	return decimal.NewFromFloat(amount).Round(2).String()
}

// ManageUser Only admin user can do this
func ManageUser(c *gin.Context) {
	var req ManageRequest
	err := json.NewDecoder(c.Request.Body).Decode(&req)

	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	user := model.User{
		Id: req.Id,
	}
	// Fill attributes
	model.DB.Unscoped().Where(&user).First(&user)
	if user.Id == 0 {
		common.ApiErrorI18n(c, i18n.MsgUserNotExists)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		return
	}
	previousStatus := user.Status
	var previousRiskState *model.RiskUserState
	if req.Action == "disable" || req.Action == "enable" {
		state, stateErr := model.GetRiskUserState(user.Id)
		if stateErr != nil {
			common.SysError(fmt.Sprintf("get risk user state before user status change failed: user_id=%d err=%s", user.Id, stateErr.Error()))
		} else {
			previousRiskState = state
		}
	}
	switch req.Action {
	case "disable":
		user.Status = common.UserStatusDisabled
		if user.Role == common.RoleRootUser {
			common.ApiErrorI18n(c, i18n.MsgUserCannotDisableRootUser)
			return
		}
	case "enable":
		user.Status = common.UserStatusEnabled
	case "delete":
		if user.Role == common.RoleRootUser {
			common.ApiErrorI18n(c, i18n.MsgUserCannotDeleteRootUser)
			return
		}
		if err := user.Delete(); err != nil {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": err.Error(),
			})
			return
		}
	case "promote":
		if myRole != common.RoleRootUser {
			common.ApiErrorI18n(c, i18n.MsgUserAdminCannotPromote)
			return
		}
		if user.Role >= common.RoleAdminUser {
			common.ApiErrorI18n(c, i18n.MsgUserAlreadyAdmin)
			return
		}
		user.Role = common.RoleAdminUser
	case "demote":
		if user.Role == common.RoleRootUser {
			common.ApiErrorI18n(c, i18n.MsgUserCannotDemoteRootUser)
			return
		}
		if user.Role == common.RoleCommonUser {
			common.ApiErrorI18n(c, i18n.MsgUserAlreadyCommon)
			return
		}
		user.Role = common.RoleCommonUser
	case "add_quota":
		switch req.Mode {
		case "add":
			if req.Value <= 0 {
				common.ApiErrorI18n(c, i18n.MsgUserQuotaChangeZero)
				return
			}
			if err := model.IncreaseUserQuota(user.Id, req.Value, true); err != nil {
				common.ApiError(c, err)
				return
			}
			model.RecordLog(user.Id, model.LogTypeManage,
				fmt.Sprintf("管理员增加用户额度 %s", logger.LogQuota(req.Value)))
		case "subtract":
			if req.Value <= 0 {
				common.ApiErrorI18n(c, i18n.MsgUserQuotaChangeZero)
				return
			}
			if err := model.DecreaseUserQuota(user.Id, req.Value, true); err != nil {
				common.ApiError(c, err)
				return
			}
			model.RecordLog(user.Id, model.LogTypeManage,
				fmt.Sprintf("管理员减少用户额度 %s", logger.LogQuota(req.Value)))
		case "override":
			oldQuota := user.Quota
			if err := model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("quota", req.Value).Error; err != nil {
				common.ApiError(c, err)
				return
			}
			model.ResetWalletQuotaAlertIfRecovered(user.Id, model.WalletMarketDomestic)
			model.RecordLog(user.Id, model.LogTypeManage,
				fmt.Sprintf("管理员覆盖用户额度从 %s 为 %s", logger.LogQuota(oldQuota), logger.LogQuota(req.Value)))
		default:
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
		})
		return
	case "grant_new_user_quota":
		quota, amountUSD, err := resolveNewUserExperienceQuota(req)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		market := strings.ToLower(strings.TrimSpace(req.Market))
		if market == "" {
			market = model.WalletMarketDomestic
		}
		if market != model.WalletMarketDomestic && market != model.WalletMarketGlobal && market != model.WalletMarketEnterprise {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的钱包市场"})
			return
		}
		if common.IsBizEdition() {
			if err := model.DB.Transaction(func(tx *gorm.DB) error {
				return model.IncreaseUserQuotaWithBizLotTx(tx, user.Id, market, quota, "", model.BizCreditLotSourceManual, "")
			}); err != nil {
				common.ApiError(c, err)
				return
			}
			if market == model.WalletMarketDomestic {
				_ = model.InvalidateUserCache(user.Id)
			}
			model.ResetWalletQuotaAlertIfRecovered(user.Id, market)
		} else {
			if err := model.IncreaseUserQuotaForMarket(user.Id, market, quota); err != nil {
				common.ApiError(c, err)
				return
			}
		}
		title := "新用户体验额度已到账"
		if market == model.WalletMarketGlobal {
			title = "Global credit added"
		}
		content := fmt.Sprintf("%s：market=%s，获得体验额度（%s）", title, market, logger.LogQuota(quota))
		notice := "你已获得体验额度（" + logger.LogQuota(quota) + "），可在账户中查看。"
		switch market {
		case model.WalletMarketEnterprise:
			notice = fmt.Sprintf("你已获得 ¥%.2f 体验额度，可用于创作。", float64(quota)/common.QuotaPerUnit)
		case model.WalletMarketGlobal:
			notice = fmt.Sprintf("You received $%.2f in trial credit. View your balance in your account.", float64(quota)/common.QuotaPerUnit)
		}
		model.RecordActivityReward(model.ActivityRewardNotification{UserId: user.Id, Title: title, Content: notice, Market: market}, content)
		common.SysLog(fmt.Sprintf("admin granted new user experience quota: user=%s id=%d market=%s amount_usd=%.2f quota=%d", user.Username, user.Id, market, amountUSD, quota))
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data": gin.H{
				"amount": amountUSD,
				"quota":  quota,
				"market": market,
			},
		})
		return
	}

	if err := user.Update(false); err != nil {
		common.ApiError(c, err)
		return
	}
	if req.Action == "disable" || req.Action == "enable" {
		recordManualUserStatusRiskAudit(
			user.Id,
			req.Action,
			previousStatus,
			fmt.Sprintf("admin:%d", c.GetInt("id")),
			previousRiskState,
		)
	}
	clearUser := model.User{
		Role:   user.Role,
		Status: user.Status,
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    clearUser,
	})
	return
}

func recordManualUserStatusRiskAudit(userID int, action string, previousStatus int, actor string, previousRiskState *model.RiskUserState) {
	if userID <= 0 {
		return
	}
	signal := ""
	riskAction := model.RiskActionNone
	reasonSummary := ""
	shouldRecord := false

	var clearedProviders int64

	switch action {
	case "disable":
		shouldRecord = previousStatus != common.UserStatusDisabled
		signal = model.RiskSignalManualDisableUser
		riskAction = model.RiskActionDisableUser
		reasonSummary = "管理员手动停用账号"
		if shouldRecord {
			if err := model.UpsertRiskUserState(&model.RiskUserState{
				UserId:        userID,
				State:         model.RiskStateFrozen,
				ReasonCode:    signal,
				ReasonSummary: reasonSummary,
				UpdatedBy:     actor,
			}); err != nil {
				common.SysError(fmt.Sprintf("record manual user disable risk state failed: user_id=%d err=%s", userID, err.Error()))
			}
		}
	case "enable":
		shouldRecord = previousStatus != common.UserStatusEnabled ||
			(previousRiskState != nil && previousRiskState.State != model.RiskStateClear)
		signal = model.RiskSignalManualEnableUser
		reasonSummary = "管理员手动启用账号"
		if previousRiskState != nil && model.IsRiskTemporaryDisableReasonCode(previousRiskState.ReasonCode) {
			signal = model.RiskSignalManualTempRestoreUser
			reasonSummary = "管理员手动恢复临时停用账号"
		}
		cleared, clearErr := model.ClearUserRiskProviderRestrictions(userID, reasonSummary, actor)
		if clearErr != nil {
			common.SysError(fmt.Sprintf("clear manual user enable provider restrictions failed: user_id=%d err=%s", userID, clearErr.Error()))
		} else if cleared > 0 {
			clearedProviders = cleared
			shouldRecord = true
		}
		if shouldRecord {
			if err := model.UpsertRiskUserState(&model.RiskUserState{
				UserId:        userID,
				State:         model.RiskStateClear,
				ReasonCode:    signal,
				ReasonSummary: reasonSummary,
				UpdatedBy:     actor,
			}); err != nil {
				common.SysError(fmt.Sprintf("record manual user enable risk state failed: user_id=%d err=%s", userID, err.Error()))
			}
		}
	default:
		return
	}

	if !shouldRecord {
		return
	}

	metadata := map[string]any{
		"admin_action":    action,
		"actor":           actor,
		"previous_status": previousStatus,
		"reason_summary":  reasonSummary,
	}
	if clearedProviders > 0 {
		metadata["unrestricted_providers"] = clearedProviders
	}
	if previousRiskState != nil {
		metadata["previous_risk_state"] = previousRiskState.State
		metadata["previous_reason_code"] = previousRiskState.ReasonCode
		if previousRiskState.FrozenUntil != nil {
			metadata["previous_frozen_until"] = previousRiskState.FrozenUntil.Format(time.RFC3339)
		}
	}
	if err := model.RecordRiskEvent(&model.RiskEvent{
		UserId:         userID,
		Provider:       model.RiskProviderOpenAI,
		Source:         model.RiskSourceManual,
		Signal:         signal,
		Severity:       model.RiskSeverityInfo,
		Mode:           "manual",
		Action:         riskAction,
		MetadataJson:   common.MapToJsonStr(metadata),
		CategoriesJson: "{}",
		ScoresJson:     "{}",
	}); err != nil {
		common.SysError(fmt.Sprintf("record manual user status risk event failed: user_id=%d action=%s err=%s", userID, action, err.Error()))
	}
}

type emailBindRequest struct {
	Email string `json:"email"`
	// Code is the fork's existing field name; NewCode is the upstream name. Both
	// are accepted so a client written against either contract works.
	Code    string `json:"code"`
	NewCode string `json:"new_code"`
	// OldCode proves control of the address being replaced. It is required
	// whenever the account already holds a different address, and its absence is
	// answered with a controlled "old code required" error rather than by
	// completing the change.
	OldCode string `json:"old_code"`
	// FlowToken is the handle returned by /api/user/email/bind/start. When it is
	// present the address — and the address being replaced — are taken from the
	// server-side flow, so the caller cannot point a proof it holds at a
	// different address.
	FlowToken string `json:"flow_token"`
}

type emailBindStartRequest struct {
	Email string `json:"email"`
}

type emailBindResendRequest struct {
	FlowToken string `json:"flow_token"`
}

// bindEmailDomainError answers with the shared domain-policy copy.
func bindEmailDomainError(c *gin.Context, email string) bool {
	if err := common.CheckEmailDomainPolicy(email); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return true
	}
	return false
}

// issueEmailBindProof mints the one-time code for a flow and emails it.
//
// The code is generated here and never returned in the response: the only way to
// learn it is to read the mailbox, which is what makes it a proof of control.
//
// When the flow replaces an existing address, a second code is mailed to the
// address being replaced (the upstream `old_code`). A change therefore proves
// control of both mailboxes. If either mail fails, every proof of the flow is
// dropped: a partially delivered pair must not leave a usable change request.
func issueEmailBindProof(c *gin.Context, userId int, email string, flowToken string, currentEmail string) (bool, string) {
	code := common.GenerateVerificationCode(6)
	if flowToken != "" {
		if err := common.StoreBindFlowProof(flowToken, code); err != nil {
			common.SysLog("failed to store email bind proof: " + err.Error())
			return false, "绑定请求暂时不可用，请稍后重试"
		}
	} else if err := common.StoreLegacyBindProof(userId, email, code); err != nil {
		common.SysLog("failed to store email bind proof: " + err.Error())
		return false, "绑定请求暂时不可用，请稍后重试"
	}
	subject, content := service.BuildEmailBindVerificationMail(middleware.GetSiteContext(c), common.SystemName, code, common.BindProofValidMinutes, false)
	if err := service.SendSiteEmail(middleware.GetSiteContext(c), subject, email, content); err != nil {
		// The proof is useless if the mail did not go out, and leaving it live
		// would let a later attempt succeed against a code nobody received.
		if flowToken != "" {
			common.DeleteBindFlowProof(flowToken)
		} else {
			common.DeleteLegacyBindProof(userId, email)
		}
		common.ApiError(c, err)
		return false, ""
	}

	// The replacement proof, only when an address is actually being replaced.
	if flowToken != "" && common.NormalizeBindEmail(currentEmail) != "" &&
		common.NormalizeBindEmail(currentEmail) != common.NormalizeBindEmail(email) {
		oldCode := common.GenerateVerificationCode(6)
		if err := common.StoreBindFlowOldProof(flowToken, oldCode); err != nil {
			common.SysLog("failed to store email bind replacement proof: " + err.Error())
			common.DeleteBindFlowProof(flowToken)
			return false, "绑定请求暂时不可用，请稍后重试"
		}
		oldSubject, oldContent := service.BuildEmailBindVerificationMail(middleware.GetSiteContext(c), common.SystemName, oldCode, common.BindProofValidMinutes, true)
		if err := service.SendSiteEmail(middleware.GetSiteContext(c), oldSubject, currentEmail, oldContent); err != nil {
			common.DeleteBindFlowProof(flowToken)
			common.SysLog("failed to send email bind replacement proof: " + err.Error())
			common.ApiError(c, err)
			return false, ""
		}
	}
	return true, ""
}

// bindFlowCurrentEmail reads the account's current address.
func bindFlowCurrentEmail(userId int) (string, error) {
	return model.GetUserEmail(userId)
}

// oldAddressProofRequired reports whether this target replaces a bound address.
func oldAddressProofRequired(currentEmail string, targetEmail string) bool {
	current := common.NormalizeBindEmail(currentEmail)
	if current == "" {
		return false
	}
	return current != common.NormalizeBindEmail(targetEmail)
}

// consumeOldAddressProof redeems the proof for the address being replaced.
//
// A flow carries its own replacement proof; the compatibility path (no token)
// uses an account+address-scoped proof, which is minted only through the
// authenticated mint route. Both are single-use, expiring and attempt-bounded.
func consumeOldAddressProof(flowToken string, userId int, provenOldEmail string, oldCode string) common.BindProofStatus {
	if strings.TrimSpace(oldCode) == "" {
		return common.BindProofStatusExpired
	}
	if flowToken != "" {
		// The flow's replacement code was mailed to the address the flow was
		// started against, and the caller has already established from the flow's
		// own server-side record that this is still the address being replaced, so
		// consuming it by token cannot splice one address's proof onto another.
		return common.ConsumeBindFlowOldProof(flowToken, oldCode)
	}
	// The compatibility proof is scoped to (account, address): consuming it against
	// the address being replaced means a code minted for any other address does not
	// validate.
	return common.ConsumeLegacyBindProof(userId, provenOldEmail, oldCode)
}

// sameBindAddress compares two addresses under the bind normalisation.
func sameBindAddress(a string, b string) bool {
	return common.NormalizeBindEmail(a) == common.NormalizeBindEmail(b)
}

// writeOldAddressProofRequired answers with the controlled "upgrade" error: the
// change needs proof of the address being replaced, and it is NOT performed.
func writeOldAddressProofRequired(c *gin.Context, masked string) {
	c.JSON(http.StatusOK, gin.H{
		"success":            false,
		"old_email_required": true,
		"current_email":      masked,
		"message":            "更换邮箱需要验证当前邮箱：请先获取当前邮箱的验证码，并在 old_code 中提交",
	})
}

// StartEmailBindFlow mints a bind flow for the authenticated account.
//
// start -> resend -> confirm: the flow token identifies the account and the
// address server-side, the code is single-use and expires, and re-issuing is
// throttled per account+address. Nothing here rebinds an existing address, so no
// user is forced through the new flow.
func StartEmailBindFlow(c *gin.Context) {
	userId := c.GetInt("id")
	if userId <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "未登录"})
		return
	}
	var req emailBindStartRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, errors.New("invalid request body"))
		return
	}
	email := strings.TrimSpace(req.Email)
	if err := common.Validate.Var(email, "required,email"); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserEmailRequired)
		return
	}
	if bindEmailDomainError(c, email) {
		return
	}
	if model.IsEmailAlreadyTaken(email) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "邮箱地址已被占用"})
		return
	}
	scope := common.BindLegacyProofScope(userId, email)
	if !common.BindProofResendAllowed(scope) {
		c.JSON(http.StatusOK, gin.H{
			"success":     false,
			"message":     "验证码发送过于频繁，请稍后再试",
			"retry_after": common.BindProofResendIntervalSeconds,
		})
		return
	}

	currentEmail, err := bindFlowCurrentEmail(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	flowToken := common.GenerateVerificationCode(0)
	if err := common.StoreBindFlowMeta(flowToken, userId, email, currentEmail); err != nil {
		common.SysLog("failed to store email bind flow: " + err.Error())
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "绑定请求暂时不可用，请稍后重试"})
		return
	}
	if ok, message := issueEmailBindProof(c, userId, email, flowToken, currentEmail); !ok {
		common.DeleteBindFlowMeta(flowToken)
		if message != "" {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": message})
		}
		return
	}
	// Deliberately NO second, compatibility-scoped proof is minted here.
	//
	// A flow issues exactly one exchangeable proof, and it lives in the flow scope:
	// the code that was just emailed. Minting an extra account+address proof would
	// (a) put a credential in the store that no email carries, and (b) overwrite a
	// compatibility code the user may still hold from the compatibility mint, so
	// the code in their inbox would stop working. The compatibility boundary is the
	// other mint route (`GET /api/user/email/bind/code`), which emails its own code
	// for its own scope. One email therefore maps to one code and one scope, and
	// neither code can be redeemed through the other scope.

	c.JSON(http.StatusOK, gin.H{
		"success":            true,
		"message":            "",
		"flow_token":         flowToken,
		"email":              email,
		"current_email":      common.MaskEmail(currentEmail),
		"old_email_required": oldAddressProofRequired(currentEmail, email),
		"expires_in":         common.BindProofValidMinutes * 60,
		"retry_after":        common.BindProofResendIntervalSeconds,
	})
}

// ResendEmailBindProof re-issues the code for a live flow token.
func ResendEmailBindProof(c *gin.Context) {
	userId := c.GetInt("id")
	if userId <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "未登录"})
		return
	}
	var req emailBindResendRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, errors.New("invalid request body"))
		return
	}
	flowToken := strings.TrimSpace(req.FlowToken)
	meta, ok := common.LoadBindFlowMeta(flowToken)
	if !ok || meta.UserId != userId {
		// An unknown token, an expired one, or another account's token all get
		// the same answer: the client must start again.
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "绑定请求不存在或已过期，请重新发起", "expired": true})
		return
	}
	scope := common.BindLegacyProofScope(userId, meta.Email)
	if !common.BindProofResendAllowed(scope) {
		c.JSON(http.StatusOK, gin.H{
			"success":     false,
			"message":     "验证码发送过于频繁，请稍后再试",
			"retry_after": common.BindProofResendIntervalSeconds,
		})
		return
	}
	// A resend must not splice the flow's own record with a different address: the
	// replacement code has to go to the address the flow was started against. If the
	// account has since moved, the flow is stale and the client must start again —
	// re-pointing the flow at the new address would make a code mailed to the old one
	// prove the wrong mailbox.
	currentEmail, err := bindFlowCurrentEmail(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !sameBindAddress(meta.CurrentEmail, currentEmail) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"expired": true,
			"message": "邮箱已变更，请重新发起绑定",
		})
		return
	}
	if err := common.StoreBindFlowMeta(flowToken, userId, meta.Email, meta.CurrentEmail); err != nil {
		common.SysLog("failed to refresh email bind flow: " + err.Error())
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "绑定请求暂时不可用，请稍后重试"})
		return
	}
	// The replacement code always goes to the flow's own old address, never to a
	// freshly read one.
	if ok, message := issueEmailBindProof(c, userId, meta.Email, flowToken, meta.CurrentEmail); !ok {
		if message != "" {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": message})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":            true,
		"message":            "",
		"flow_token":         flowToken,
		"email":              meta.Email,
		"current_email":      common.MaskEmail(meta.CurrentEmail),
		"old_email_required": oldAddressProofRequired(meta.CurrentEmail, meta.Email),
		"expires_in":         common.BindProofValidMinutes * 60,
		"retry_after":        common.BindProofResendIntervalSeconds,
	})
}

// bindProofFailureMessage maps a failed proof to the caller-facing answer and
// reports whether the flow should be treated as finished.
func bindProofFailureMessage(c *gin.Context, status common.BindProofStatus) {
	switch status {
	case common.BindProofStatusExpired:
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "验证码已过期，请重新获取", "expired": true})
	case common.BindProofStatusLocked:
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "验证码错误次数过多，请重新获取", "expired": true})
	default:
		common.ApiErrorI18n(c, i18n.MsgUserVerificationCodeError)
	}
}

// SendEmailBindVerification issues a verification code for binding an address
// onto the *calling* account.
//
// It is mounted behind UserAuth, so the code is scoped to both the address and
// the authenticated user (common.BindVerificationKey). The anonymous
// registration sender cannot mint a bind code, which is what stops one account
// from redeeming a code that was issued for another, and stops a registration
// code from being replayed as a binding credential.
func SendEmailBindVerification(c *gin.Context) {
	userId := c.GetInt("id")
	if userId <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "未登录"})
		return
	}
	email := strings.TrimSpace(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserEmailRequired)
		return
	}
	if err := common.CheckEmailDomainPolicy(email); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	if model.IsEmailAlreadyTaken(email) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "邮箱地址已被占用",
		})
		return
	}
	if !common.BindProofResendAllowed(common.BindLegacyProofScope(userId, email)) {
		c.JSON(http.StatusOK, gin.H{
			"success":     false,
			"message":     "验证码发送过于频繁，请稍后再试",
			"retry_after": common.BindProofResendIntervalSeconds,
		})
		return
	}
	// The compatibility mint now writes into the same shared, single-use proof
	// store as start/resend/confirm. The GET shape and the account+purpose
	// scoping are unchanged; a code minted here is redeemed by EmailBind against
	// the same one-time record, so the compatibility path cannot bypass the
	// expiry, the attempt bound or the cross-process single-use rule.
	currentEmail, _ := bindFlowCurrentEmail(userId)
	if _, message := issueEmailBindProof(c, userId, email, "", currentEmail); message != "" {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": message})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func EmailBind(c *gin.Context) {
	var req emailBindRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, errors.New("invalid request body"))
		return
	}
	code := strings.TrimSpace(req.NewCode)
	if code == "" {
		// The fork's existing field name still works.
		code = strings.TrimSpace(req.Code)
	}
	oldCode := strings.TrimSpace(req.OldCode)
	flowToken := strings.TrimSpace(req.FlowToken)

	// Identity comes from the authenticated request context, which UserAuth
	// populates from either the dashboard cookie session or an access token.
	// The previous unchecked `session.Get("id").(int)` assertion panicked on a
	// missing session and could not see token-authenticated callers at all.
	userId := c.GetInt("id")
	if userId <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "未登录"})
		return
	}

	// The address is either taken from the server-side flow (preferred) or from
	// the request body (compatibility). A flow token owned by another account is
	// not usable, so one account cannot redeem another's proof.
	var email string
	// The address the flow was STARTED against, kept separately from whatever the
	// account holds now. Only the flow's own record can say which address its
	// replacement code was mailed to.
	var flowOldEmail string
	if flowToken != "" {
		meta, ok := common.LoadBindFlowMeta(flowToken)
		if !ok || meta.UserId != userId {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": "绑定请求不存在或已过期，请重新发起", "expired": true})
			return
		}
		email = meta.Email
		flowOldEmail = meta.CurrentEmail
	} else {
		email = strings.TrimSpace(req.Email)
	}
	if err := common.Validate.Var(email, "required,email"); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserEmailRequired)
		return
	}
	if bindEmailDomainError(c, email) {
		return
	}

	// Replacing a bound address needs proof of the address being replaced, on top
	// of the proof for the new one. The client never says which address is "old":
	// the address is taken from the flow's server-side record, or read from the
	// account for the compatibility body.
	currentEmail, err := bindFlowCurrentEmail(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	// The address a proof must be about. For a flow this is the address the flow was
	// STARTED against, not whatever the account holds now — those are the same thing
	// only while the flow is still current.
	provenOldEmail := currentEmail
	if flowToken != "" {
		if !sameBindAddress(flowOldEmail, currentEmail) && !sameBindAddress(currentEmail, email) {
			// The account's address changed after this flow was started, so the code
			// mailed to the address it was started against proves an address that is
			// no longer being replaced. Refusing is what stops a stale flow (or a
			// second flow minted before the first completed) from moving the account
			// with a proof for the previous address.
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"expired": true,
				"message": "邮箱已变更，请重新发起绑定",
			})
			return
		}
		provenOldEmail = flowOldEmail
	}

	if oldAddressProofRequired(provenOldEmail, email) {
		if status := consumeOldAddressProof(flowToken, userId, provenOldEmail, oldCode); status != common.BindProofStatusOK {
			writeOldAddressProofRequired(c, common.MaskEmail(provenOldEmail))
			return
		}
	}

	// Redeem the bind-purpose proof exactly once, before mutating anything: a
	// registration/reset code is a different purpose and is not a bind
	// credential, and no bind code can be replayed to race two accounts onto the
	// same address. The compare-and-delete is atomic in the shared store, so it
	// holds across processes as well as across goroutines.
	var status common.BindProofStatus
	if flowToken != "" {
		status = common.ConsumeBindFlowProof(flowToken, code)
	} else {
		status = common.ConsumeLegacyBindProof(userId, email, code)
	}
	if status != common.BindProofStatusOK {
		bindProofFailureMessage(c, status)
		return
	}

	// The write is ALWAYS a compare-and-set on the address the proof was about —
	// including when that address is empty (a first bind, which must still find the
	// account unbound) and when the target equals the current address (a
	// re-verification must still find that address, so it cannot be used to write an
	// address the account has since moved away from). Passing no expectation here
	// was the hole: `""` meant both "expect unbound" and "do not check".
	if err := model.BindUserEmailExpectingCurrent(userId, email, &provenOldEmail); err != nil {
		switch {
		case errors.Is(err, model.ErrEmailAlreadyBound):
			common.ApiErrorI18n(c, i18n.MsgUserExists)
			return
		case errors.Is(err, model.ErrIdentityReplaced):
			// The account's address changed between the proof and the write. The
			// change did not happen; the client must start again.
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"expired": true,
				"message": "邮箱已被其他操作修改，请重新发起绑定",
			})
			return
		default:
			common.ApiError(c, err)
			return
		}
	}
	if flowToken != "" {
		common.DeleteBindFlowProof(flowToken)
		common.DeleteBindFlowMeta(flowToken)
	}
	// Refresh only the cached Email field; the rest of the cached user (notably
	// Quota) is owned by its own writers.
	if err := model.RefreshUserCacheFields(userId); err != nil {
		common.SysLog("failed to refresh user cache after email bind: " + err.Error())
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

type topUpRequest struct {
	Key string `json:"key"`
}

var topUpLocks sync.Map
var topUpCreateLock sync.Mutex

type topUpTryLock struct {
	ch chan struct{}
}

func newTopUpTryLock() *topUpTryLock {
	return &topUpTryLock{ch: make(chan struct{}, 1)}
}

func (l *topUpTryLock) TryLock() bool {
	select {
	case l.ch <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l *topUpTryLock) Unlock() {
	select {
	case <-l.ch:
	default:
	}
}

func getTopUpLock(userID int) *topUpTryLock {
	if v, ok := topUpLocks.Load(userID); ok {
		return v.(*topUpTryLock)
	}
	topUpCreateLock.Lock()
	defer topUpCreateLock.Unlock()
	if v, ok := topUpLocks.Load(userID); ok {
		return v.(*topUpTryLock)
	}
	l := newTopUpTryLock()
	topUpLocks.Store(userID, l)
	return l
}

func TopUp(c *gin.Context) {
	id := c.GetInt("id")
	lock := getTopUpLock(id)
	if !lock.TryLock() {
		common.ApiErrorI18n(c, i18n.MsgUserTopUpProcessing)
		return
	}
	defer lock.Unlock()
	req := topUpRequest{}
	err := c.ShouldBindJSON(&req)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	quota, err := model.Redeem(req.Key, id)
	if err != nil {
		if errors.Is(err, model.ErrRedeemFailed) {
			common.ApiErrorI18n(c, i18n.MsgRedeemFailed)
			return
		}
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    quota,
	})
}

type UpdateUserSettingRequest struct {
	QuotaWarningType                 *string  `json:"notify_type,omitempty"`
	QuotaWarningDisabled             *bool    `json:"quota_warning_disabled,omitempty"`
	QuotaWarningThreshold            *float64 `json:"quota_warning_threshold,omitempty"`
	WebhookUrl                       *string  `json:"webhook_url,omitempty"`
	WebhookSecret                    *string  `json:"webhook_secret,omitempty"`
	NotificationEmail                *string  `json:"notification_email,omitempty"`
	BarkUrl                          *string  `json:"bark_url,omitempty"`
	GotifyUrl                        *string  `json:"gotify_url,omitempty"`
	GotifyToken                      *string  `json:"gotify_token,omitempty"`
	GotifyPriority                   *int     `json:"gotify_priority,omitempty"`
	UpstreamModelUpdateNotifyEnabled *bool    `json:"upstream_model_update_notify_enabled,omitempty"`
	AcceptUnsetModelRatioModel       *bool    `json:"accept_unset_model_ratio_model,omitempty"`
	RecordIpLog                      *bool    `json:"record_ip_log,omitempty"`
}

func UpdateUserSetting(c *gin.Context) {
	var req UpdateUserSettingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}

	if req.QuotaWarningType == nil &&
		req.QuotaWarningDisabled == nil &&
		req.QuotaWarningThreshold == nil &&
		req.UpstreamModelUpdateNotifyEnabled == nil &&
		req.AcceptUnsetModelRatioModel == nil &&
		req.RecordIpLog == nil {
		common.ApiErrorI18n(c, i18n.MsgSettingInvalidType)
		return
	}

	userId := c.GetInt("id")
	user, err := model.GetUserById(userId, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	existingSettings := user.GetSetting()

	effectiveDisabled := existingSettings.QuotaWarningDisabled
	if req.QuotaWarningDisabled != nil {
		effectiveDisabled = *req.QuotaWarningDisabled
	}

	// 验证预警阈值：关闭余额预警时允许阈值保持为 0 或原有值
	if req.QuotaWarningThreshold != nil {
		threshold := *req.QuotaWarningThreshold
		if math.IsNaN(threshold) || math.IsInf(threshold, 0) {
			common.ApiErrorI18n(c, i18n.MsgQuotaThresholdGtZero)
			return
		}
		if effectiveDisabled {
			if threshold < 0 {
				common.ApiErrorI18n(c, i18n.MsgQuotaThresholdGtZero)
				return
			}
		} else if threshold <= 0 {
			common.ApiErrorI18n(c, i18n.MsgQuotaThresholdGtZero)
			return
		}
	} else if !effectiveDisabled && existingSettings.QuotaWarningThreshold < 0 {
		common.ApiErrorI18n(c, i18n.MsgQuotaThresholdGtZero)
		return
	}

	// 基于既有设置更新，保留 SidebarModules、BillingPreference、SubscriptionConsumeOrder、Language、FeedbackSurveyShownAt 等字段。
	// 当请求未携带 notify_type 时仅做局部更新，保留用户已配置的 Webhook/Bark/Gotify 通道与密钥。
	settings := existingSettings
	if req.QuotaWarningDisabled != nil {
		settings.QuotaWarningDisabled = *req.QuotaWarningDisabled
	}
	if req.QuotaWarningThreshold != nil && *req.QuotaWarningThreshold > 0 {
		settings.QuotaWarningThreshold = *req.QuotaWarningThreshold
	}
	if user.Role >= common.RoleAdminUser && req.UpstreamModelUpdateNotifyEnabled != nil {
		settings.UpstreamModelUpdateNotifyEnabled = *req.UpstreamModelUpdateNotifyEnabled
	}
	if req.AcceptUnsetModelRatioModel != nil {
		settings.AcceptUnsetRatioModel = *req.AcceptUnsetModelRatioModel
	}
	if req.RecordIpLog != nil {
		settings.RecordIpLog = *req.RecordIpLog
	}

	if req.QuotaWarningType != nil {
		notifyType := *req.QuotaWarningType
		if notifyType != dto.NotifyTypeEmail && notifyType != dto.NotifyTypeWebhook && notifyType != dto.NotifyTypeBark && notifyType != dto.NotifyTypeGotify {
			common.ApiErrorI18n(c, i18n.MsgSettingInvalidType)
			return
		}

		var webhookURL, webhookSecret, notificationEmail, barkURL, gotifyURL, gotifyToken string
		gotifyPriority := 5
		if req.WebhookUrl != nil {
			webhookURL = *req.WebhookUrl
		}
		if req.WebhookSecret != nil {
			webhookSecret = *req.WebhookSecret
		} else if existingSettings.NotifyType == dto.NotifyTypeWebhook {
			webhookSecret = existingSettings.WebhookSecret
		}
		if req.NotificationEmail != nil {
			notificationEmail = strings.TrimSpace(*req.NotificationEmail)
		}
		if req.BarkUrl != nil {
			barkURL = *req.BarkUrl
		}
		if req.GotifyUrl != nil {
			gotifyURL = *req.GotifyUrl
		}
		if req.GotifyToken != nil {
			gotifyToken = *req.GotifyToken
		}
		if req.GotifyPriority != nil {
			gotifyPriority = *req.GotifyPriority
		}

		// 如果是webhook类型,验证webhook地址
		if notifyType == dto.NotifyTypeWebhook {
			if webhookURL == "" {
				common.ApiErrorI18n(c, i18n.MsgSettingWebhookEmpty)
				return
			}
			if _, err := url.ParseRequestURI(webhookURL); err != nil {
				common.ApiErrorI18n(c, i18n.MsgSettingWebhookInvalid)
				return
			}
			// SSRF防护：保存时也验证，防止存入危险目标
			fs := system_setting.GetFetchSetting()
			if err := common.ValidateURLWithFetchSetting(webhookURL, fs.EnableSSRFProtection, fs.AllowPrivateIp, fs.DomainFilterMode, fs.IpFilterMode, fs.DomainList, fs.IpList, fs.AllowedPorts, fs.ApplyIPFilterForDomain); err != nil {
				common.ApiErrorMsg(c, "Webhook URL blocked by SSRF policy")
				return
			}
		}

		// 如果是邮件类型，验证邮箱地址
		if notifyType == dto.NotifyTypeEmail && notificationEmail != "" {
			if !strings.Contains(notificationEmail, "@") {
				common.ApiErrorI18n(c, i18n.MsgSettingEmailInvalid)
				return
			}
		}

		// 如果是Bark类型，验证Bark URL
		if notifyType == dto.NotifyTypeBark {
			if barkURL == "" {
				common.ApiErrorI18n(c, i18n.MsgSettingBarkUrlEmpty)
				return
			}
			if _, err := url.ParseRequestURI(barkURL); err != nil {
				common.ApiErrorI18n(c, i18n.MsgSettingBarkUrlInvalid)
				return
			}
			if !strings.HasPrefix(barkURL, "https://") && !strings.HasPrefix(barkURL, "http://") {
				common.ApiErrorI18n(c, i18n.MsgSettingUrlMustHttp)
				return
			}
			fs := system_setting.GetFetchSetting()
			if err := common.ValidateURLWithFetchSetting(barkURL, fs.EnableSSRFProtection, fs.AllowPrivateIp, fs.DomainFilterMode, fs.IpFilterMode, fs.DomainList, fs.IpList, fs.AllowedPorts, fs.ApplyIPFilterForDomain); err != nil {
				common.ApiErrorMsg(c, "Bark URL blocked by SSRF policy")
				return
			}
		}

		// 如果是Gotify类型，验证Gotify URL和Token
		if notifyType == dto.NotifyTypeGotify {
			if gotifyURL == "" {
				common.ApiErrorI18n(c, i18n.MsgSettingGotifyUrlEmpty)
				return
			}
			if gotifyToken == "" {
				common.ApiErrorI18n(c, i18n.MsgSettingGotifyTokenEmpty)
				return
			}
			if _, err := url.ParseRequestURI(gotifyURL); err != nil {
				common.ApiErrorI18n(c, i18n.MsgSettingGotifyUrlInvalid)
				return
			}
			if !strings.HasPrefix(gotifyURL, "https://") && !strings.HasPrefix(gotifyURL, "http://") {
				common.ApiErrorI18n(c, i18n.MsgSettingUrlMustHttp)
				return
			}
			fs := system_setting.GetFetchSetting()
			if err := common.ValidateURLWithFetchSetting(gotifyURL, fs.EnableSSRFProtection, fs.AllowPrivateIp, fs.DomainFilterMode, fs.IpFilterMode, fs.DomainList, fs.IpList, fs.AllowedPorts, fs.ApplyIPFilterForDomain); err != nil {
				common.ApiErrorMsg(c, "Gotify URL blocked by SSRF policy")
				return
			}
		}

		settings.NotifyType = notifyType
		settings.WebhookUrl = ""
		settings.WebhookSecret = ""
		settings.NotificationEmail = ""
		settings.BarkUrl = ""
		settings.GotifyUrl = ""
		settings.GotifyToken = ""
		settings.GotifyPriority = 0

		switch notifyType {
		case dto.NotifyTypeWebhook:
			settings.WebhookUrl = webhookURL
			if webhookSecret != "" {
				settings.WebhookSecret = webhookSecret
			}
		case dto.NotifyTypeEmail:
			if notificationEmail != "" {
				settings.NotificationEmail = notificationEmail
			}
		case dto.NotifyTypeBark:
			settings.BarkUrl = barkURL
		case dto.NotifyTypeGotify:
			settings.GotifyUrl = gotifyURL
			settings.GotifyToken = gotifyToken
			if gotifyPriority < 0 || gotifyPriority > 10 {
				settings.GotifyPriority = 5
			} else {
				settings.GotifyPriority = gotifyPriority
			}
		}
	}

	// 更新用户设置：通过 CAS 仅回写本次校验通过的自助字段，保留管理员并发覆写与并发自助改动，
	// 且只写 setting 列避免整份 user 快照回写覆盖额度 delta。
	savedSettings, err := model.MutateUserSettingCAS(user.Id, func(current *dto.UserSetting) (bool, error) {
		if req.QuotaWarningDisabled != nil {
			current.QuotaWarningDisabled = *req.QuotaWarningDisabled
		}
		if req.QuotaWarningThreshold != nil && *req.QuotaWarningThreshold > 0 {
			current.QuotaWarningThreshold = *req.QuotaWarningThreshold
		}
		if user.Role >= common.RoleAdminUser && req.UpstreamModelUpdateNotifyEnabled != nil {
			current.UpstreamModelUpdateNotifyEnabled = *req.UpstreamModelUpdateNotifyEnabled
		}
		if req.AcceptUnsetModelRatioModel != nil {
			current.AcceptUnsetRatioModel = *req.AcceptUnsetModelRatioModel
		}
		if req.RecordIpLog != nil {
			current.RecordIpLog = *req.RecordIpLog
		}
		if req.QuotaWarningType != nil {
			preservedSecret := ""
			if req.WebhookSecret == nil && current.NotifyType == dto.NotifyTypeWebhook {
				preservedSecret = current.WebhookSecret
			}
			current.NotifyType = settings.NotifyType
			current.WebhookUrl = settings.WebhookUrl
			current.WebhookSecret = settings.WebhookSecret
			if req.WebhookSecret == nil && settings.NotifyType == dto.NotifyTypeWebhook && preservedSecret != "" {
				current.WebhookSecret = preservedSecret
			}
			current.NotificationEmail = settings.NotificationEmail
			current.BarkUrl = settings.BarkUrl
			current.GotifyUrl = settings.GotifyUrl
			current.GotifyToken = settings.GotifyToken
			current.GotifyPriority = settings.GotifyPriority
		}
		return true, nil
	})
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgUpdateFailed)
		return
	}
	settings = savedSettings
	if existingSettings.QuotaWarningDisabled != settings.QuotaWarningDisabled || existingSettings.QuotaWarningThreshold != settings.QuotaWarningThreshold {
		if err := model.ResetAllWalletQuotaAlertsForUser(user.Id); err != nil {
			common.SysLog(fmt.Sprintf("failed to reset wallet quota alert state for user %d: %s", user.Id, err.Error()))
		}
	}

	common.ApiSuccessI18n(c, i18n.MsgSettingSaved, nil)
}
