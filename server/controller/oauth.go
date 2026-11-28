package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// providerParams returns map with Provider key for i18n templates
func providerParams(name string) map[string]any {
	return map[string]any{"Provider": name}
}

// GenerateOAuthCode generates a state code for OAuth CSRF protection.
// Affiliate codes are bound to this state. A new state without aff clears any
// previous pending code so a later account is not attributed from leftover session data.
func GenerateOAuthCode(c *gin.Context) {
	session := sessions.Default(c)
	state := common.GetRandomString(12)
	affCode := normalizeAffCode(c.Query("aff"))
	intent := strings.ToLower(strings.TrimSpace(c.Query("intent")))
	session.Set("oauth_state", state)
	if intent == "login" || intent == "bind" {
		session.Set("oauth_intent", intent)
		session.Set("oauth_intent_state", state)
	} else {
		session.Delete("oauth_intent")
		session.Delete("oauth_intent_state")
	}
	if affCode != "" {
		session.Set("aff", affCode)
		session.Set("oauth_aff_state", state)
	} else {
		session.Delete("aff")
		session.Delete("oauth_aff_state")
	}
	err := session.Save()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    state,
	})
}

// HandleOAuth handles OAuth callback for all standard OAuth providers
func HandleOAuth(c *gin.Context) {
	providerName := c.Param("provider")
	provider := oauth.GetProvider(providerName)
	if provider == nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": i18n.T(c, i18n.MsgOAuthUnknownProvider),
		})
		return
	}

	session := sessions.Default(c)

	// 1. Validate state (CSRF protection). Invalid state must not create or
	// rebind a user, including inviter assignment.
	state := c.Query("state")
	savedState := sessionString(session, "oauth_state")
	if state == "" || savedState == "" || state != savedState {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": i18n.T(c, i18n.MsgOAuthStateInvalid),
		})
		return
	}

	oauthIntent := ""
	if sessionString(session, "oauth_intent_state") == state {
		oauthIntent = sessionString(session, "oauth_intent")
	}
	session.Delete("oauth_intent")
	session.Delete("oauth_intent_state")

	// 2. Check if user is already logged in (bind flow unless explicit login intent)
	username := session.Get("username")
	if oauthIntent != "login" && username != nil {
		handleOAuthBind(c, provider)
		return
	}

	// 3. Check if provider is enabled
	if !provider.IsEnabled() {
		common.ApiErrorI18n(c, i18n.MsgOAuthNotEnabled, providerParams(provider.GetName()))
		return
	}

	// 4. Handle error from provider
	errorCode := c.Query("error")
	if errorCode != "" {
		errorDescription := c.Query("error_description")
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": errorDescription,
		})
		return
	}

	// 5. Exchange code for token
	code := c.Query("code")
	token, err := provider.ExchangeToken(c.Request.Context(), code, c)
	if err != nil {
		handleOAuthError(c, err)
		return
	}

	// 6. Get user info
	oauthUser, err := provider.GetUserInfo(c.Request.Context(), token)
	if err != nil {
		handleOAuthError(c, err)
		return
	}

	// 7. Find or create user
	user, err := findOrCreateOAuthUser(c, provider, oauthUser, session)
	if err != nil {
		switch err.(type) {
		case *OAuthUserDeletedError:
			common.ApiErrorI18n(c, i18n.MsgOAuthUserDeleted)
		case *OAuthRegistrationDisabledError:
			common.ApiErrorI18n(c, i18n.MsgUserRegisterDisabled)
		case *OAuthEmailAlreadyExistsError:
			common.ApiErrorI18n(c, i18n.MsgOAuthEmailAlreadyExists)
		case *OAuthAlreadyBoundError:
			common.ApiErrorI18n(c, i18n.MsgOAuthAlreadyBound, providerParams(err.(*OAuthAlreadyBoundError).Provider))
		default:
			common.ApiError(c, err)
		}
		return
	}

	// 8. Check user status
	if user.Status != common.UserStatusEnabled {
		common.ApiErrorI18n(c, i18n.MsgOAuthUserBanned)
		return
	}

	// 9. Setup login
	setupLogin(user, c)
}

// identityKindForProvider maps a built-in OAuth provider onto the identity claim
// kind that guards its column on `users`.
//
// It keys off GetProviderPrefix() rather than the concrete Go type because the
// provider reaching a handler is whatever was registered, and callers may wrap or
// decorate a built-in one. The custom-provider registry entry is excluded
// explicitly: those bindings live in user_oauth_bindings, which already carries
// unique indexes on (user_id, provider_id) and (provider_id, provider_user_id),
// and a custom provider whose slug happened to be "github" must not be written
// onto the built-in github_id column.
func identityKindForProvider(provider oauth.Provider) (string, bool) {
	if provider == nil {
		return "", false
	}
	if _, ok := provider.(*oauth.GenericOAuthProvider); ok {
		return "", false
	}
	switch provider.GetProviderPrefix() {
	case "github_":
		return model.IdentityKindGitHub, true
	case "discord_":
		return model.IdentityKindDiscord, true
	case "oidc_":
		return model.IdentityKindOIDC, true
	case "google_":
		return model.IdentityKindGoogle, true
	case "linuxdo_":
		return model.IdentityKindLinuxDO, true
	}
	return "", false
}

// handleOAuthBind handles binding OAuth account to existing user
func handleOAuthBind(c *gin.Context, provider oauth.Provider) {
	if !provider.IsEnabled() {
		common.ApiErrorI18n(c, i18n.MsgOAuthNotEnabled, providerParams(provider.GetName()))
		return
	}

	// Exchange code for token
	code := c.Query("code")
	token, err := provider.ExchangeToken(c.Request.Context(), code, c)
	if err != nil {
		handleOAuthError(c, err)
		return
	}

	// Get user info
	oauthUser, err := provider.GetUserInfo(c.Request.Context(), token)
	if err != nil {
		handleOAuthError(c, err)
		return
	}

	// Check if this OAuth account is already bound (check both new ID and legacy ID)
	if provider.IsUserIDTaken(oauthUser.ProviderUserID) {
		common.ApiErrorI18n(c, i18n.MsgOAuthAlreadyBound, providerParams(provider.GetName()))
		return
	}
	// Also check legacy ID to prevent duplicate bindings during migration period
	if legacyID, ok := oauthUser.Extra["legacy_id"].(string); ok && legacyID != "" {
		if provider.IsUserIDTaken(legacyID) {
			common.ApiErrorI18n(c, i18n.MsgOAuthAlreadyBound, providerParams(provider.GetName()))
			return
		}
	}

	// Get current user from session
	session := sessions.Default(c)
	id := session.Get("id")
	user := model.User{Id: id.(int)}
	err = user.FillUserById()
	if err != nil {
		common.ApiError(c, err)
		return
	}

	// Handle binding based on provider type
	if genericProvider, ok := provider.(*oauth.GenericOAuthProvider); ok {
		// Custom provider: use user_oauth_bindings table
		err = model.UpdateUserOAuthBinding(user.Id, genericProvider.GetProviderId(), oauthUser.ProviderUserID)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	} else {
		// Built-in provider: claim the provider identity and write only that
		// column. The previous whole-row Update also carried every other
		// identity column from a snapshot read before this request, so a
		// concurrent bind could be undone by it, and it had no uniqueness
		// guarantee beyond a pre-check.
		kind, ok := identityKindForProvider(provider)
		if !ok {
			common.ApiError(c, errors.New("unsupported OAuth provider"))
			return
		}
		if err := model.BindUserProviderIdentity(kind, user.Id, oauthUser.ProviderUserID); err != nil {
			if errors.Is(err, model.ErrIdentityAlreadyBound) {
				common.ApiErrorI18n(c, i18n.MsgOAuthAlreadyBound, providerParams(provider.GetName()))
				return
			}
			common.ApiError(c, err)
			return
		}
		if err := model.RefreshUserCacheFields(user.Id); err != nil {
			common.SysLog("failed to refresh user cache after oauth bind: " + err.Error())
		}
	}

	common.ApiSuccessI18n(c, i18n.MsgOAuthBindSuccess, gin.H{
		"action": "bind",
	})
}

// findOrCreateOAuthUser finds existing user or creates new user
func findOrCreateOAuthUser(c *gin.Context, provider oauth.Provider, oauthUser *oauth.OAuthUser, session sessions.Session) (*model.User, error) {
	user := &model.User{}

	// Check if user already exists with new ID
	if provider.IsUserIDTaken(oauthUser.ProviderUserID) {
		err := provider.FillUserByProviderID(user, oauthUser.ProviderUserID)
		if err != nil {
			return nil, err
		}
		// Check if user has been deleted
		if user.Id == 0 {
			return nil, &OAuthUserDeletedError{}
		}
		return user, nil
	}

	// Try to find user with legacy ID (for GitHub migration from login to numeric ID)
	if legacyID, ok := oauthUser.Extra["legacy_id"].(string); ok && legacyID != "" {
		if provider.IsUserIDTaken(legacyID) {
			err := provider.FillUserByProviderID(user, legacyID)
			if err != nil {
				return nil, err
			}
			if user.Id != 0 {
				// Found user with legacy ID, migrate to new ID
				common.SysLog(fmt.Sprintf("[OAuth] Migrating user %d from legacy_id=%s to new_id=%s",
					user.Id, legacyID, oauthUser.ProviderUserID))
				if err := user.UpdateGitHubId(oauthUser.ProviderUserID); err != nil {
					common.SysError(fmt.Sprintf("[OAuth] Failed to migrate user %d: %s", user.Id, err.Error()))
					// Continue with login even if migration fails
				}
				return user, nil
			}
		}
	}

	// User doesn't exist, create new user if registration is enabled
	if !common.RegisterEnabled {
		return nil, &OAuthRegistrationDisabledError{}
	}
	if provider.GetName() == "Google" && oauthUser.Email != "" && model.IsEmailAlreadyTaken(oauthUser.Email) {
		return nil, &OAuthEmailAlreadyExistsError{}
	}

	// Set up new user
	user.Username = provider.GetProviderPrefix() + strconv.Itoa(model.GetMaxUserId()+1)

	if oauthUser.Username != "" {
		if exists, err := model.CheckUserExistOrDeleted(oauthUser.Username, ""); err == nil && !exists {
			// 防止索引退化
			if len(oauthUser.Username) <= model.UserNameMaxLength {
				user.Username = oauthUser.Username
			}
		}
	}

	if oauthUser.DisplayName != "" {
		user.DisplayName = oauthUser.DisplayName
	} else if oauthUser.Username != "" {
		user.DisplayName = oauthUser.Username
	} else {
		user.DisplayName = provider.GetName() + " User"
	}
	if oauthUser.Email != "" {
		user.Email = oauthUser.Email
	}
	user.Role = common.RoleCommonUser
	user.Status = common.UserStatusEnabled
	user.RegisterIp = c.ClientIP()
	registrationSite := service.ResolveSiteContext(c.Request.Host)
	user.RegistrationMarket = registrationSite.Market
	if g := service.RegistrationGroupForSite(registrationSite, common.RegisterDefaultGroup); g != "" {
		user.Group = g
	}
	// IP one-account-only gate — see comment in controller/user.go Register.
	// RegisterIp is always written above for admin audit regardless of the toggle.
	if common.RegisterIPLimitEnabled {
		registerIPKey := common.NormalizeRegisterIPKey(user.RegisterIp)
		unlock := acquireRegisterIPLock(registerIPKey)
		defer unlock()

		ipUsed, err := model.IsRegisterIPAlreadyUsed(user.RegisterIp)
		if err != nil {
			return nil, err
		}
		if ipUsed {
			return nil, errors.New("当前IP已注册过账号")
		}
	}

	inviterId, err := resolveRegistrationInviterID(sessionAffCode(session))
	if err != nil {
		return nil, err
	}

	// Use transaction to ensure user creation and OAuth binding are atomic
	if genericProvider, ok := provider.(*oauth.GenericOAuthProvider); ok {
		// Custom provider: create user and binding in a transaction
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			// Create user
			if err := user.InsertWithTx(tx, inviterId); err != nil {
				return err
			}

			// Create OAuth binding
			binding := &model.UserOAuthBinding{
				UserId:         user.Id,
				ProviderId:     genericProvider.GetProviderId(),
				ProviderUserId: oauthUser.ProviderUserID,
			}
			if err := model.CreateUserOAuthBindingWithTx(tx, binding); err != nil {
				return err
			}

			return nil
		})
		if err != nil {
			return nil, err
		}

		// Perform post-transaction tasks (logs, sidebar config, inviter rewards)
		user.FinalizeOAuthUserCreation(inviterId)
	} else {
		// Built-in provider: create user and claim the provider identity in a transaction
		kind, ok := identityKindForProvider(provider)
		if !ok {
			return nil, errors.New("unsupported OAuth provider")
		}
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			// Create user
			if err := user.InsertWithTx(tx, inviterId); err != nil {
				return err
			}

			// Reserve and write the one provider column this provider owns. The
			// previous map listed every provider column, so creating a GitHub
			// account also rewrote wechat_id / telegram_id / oidc_id to "".
			if err := model.SetUserIdentityColumnTx(tx, kind, user.Id, oauthUser.ProviderUserID); err != nil {
				return err
			}
			provider.SetProviderUserID(user, oauthUser.ProviderUserID)
			return nil
		})
		if err != nil {
			if errors.Is(err, model.ErrEmailAlreadyBound) {
				// The address the provider reported is already held by another
				// account. Answer with the existing contract instead of creating a
				// second holder (the pre-check above only ran for Google).
				return nil, &OAuthEmailAlreadyExistsError{}
			}
			if errors.Is(err, model.ErrIdentityAlreadyBound) || errors.Is(err, model.ErrIdentityTaken) {
				return nil, &OAuthAlreadyBoundError{Provider: provider.GetName()}
			}
			return nil, err
		}

		// Perform post-transaction tasks
		user.FinalizeOAuthUserCreation(inviterId)
	}

	RecordAnalyticsRegistration(c, user.Id)
	service.SendWelcomeEmailForUserOnSite(user.Id, user.Email, service.ResolveSiteContext(c.Request.Host))

	return user, nil
}

// Error types for OAuth
type OAuthUserDeletedError struct{}

func (e *OAuthUserDeletedError) Error() string {
	return "user has been deleted"
}

type OAuthRegistrationDisabledError struct{}

func (e *OAuthRegistrationDisabledError) Error() string {
	return "registration is disabled"
}

type OAuthEmailAlreadyExistsError struct{}

func (e *OAuthEmailAlreadyExistsError) Error() string {
	return "email already exists"
}

// OAuthAlreadyBoundError reports that the provider identity presented at
// registration is already reserved by another account. It is the claim-layer
// equivalent of the pre-check in handleOAuthBind, surfaced for the creation path.
type OAuthAlreadyBoundError struct {
	Provider string
}

func (e *OAuthAlreadyBoundError) Error() string {
	return "oauth identity already bound"
}

// handleOAuthError handles OAuth errors and returns translated message
func handleOAuthError(c *gin.Context, err error) {
	switch e := err.(type) {
	case *oauth.OAuthError:
		if e.Params != nil {
			common.ApiErrorI18n(c, e.MsgKey, e.Params)
		} else {
			common.ApiErrorI18n(c, e.MsgKey)
		}
	case *oauth.AccessDeniedError:
		common.ApiErrorMsg(c, e.Message)
	case *oauth.TrustLevelError:
		common.ApiErrorI18n(c, i18n.MsgOAuthTrustLevelLow)
	default:
		common.ApiError(c, err)
	}
}
