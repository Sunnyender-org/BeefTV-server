package controller

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	desktopAuthScope        = "inference"
	desktopAuthExpiresIn    = 600
	desktopAuthPollInterval = 3

	desktopAuthBeefTVClientID     = model.DesktopAuthBeefTVClientID
	desktopAuthBeefTVDefaultGroup = service.EnterpriseUserGroup
)

type desktopAuthClientProfile struct {
	ClientId              string
	DefaultGroup          string
	DefaultModel          string
	Market                string
	CanonicalOriginOnly   bool
	ValidateDefaultModel  bool
	RetryableDelivery     bool
	RequireEnterpriseSite bool
	TokenNamePrefix       string
}

var (
	errDesktopAuthEntitlementRequired     = errors.New("desktop auth entitlement required")
	errDesktopAuthDefaultModelUnavailable = errors.New("desktop auth default model unavailable")
	errDesktopAuthMarketMismatch          = errors.New("desktop auth market mismatch")
)

type desktopAuthStartRequest struct {
	ClientId       string `json:"client_id"`
	ClientVersion  string `json:"client_version"`
	Hostname       string `json:"hostname"`
	Scope          string `json:"scope"`
	PreferredGroup string `json:"preferred_group"`
}

type desktopAuthTokenRequest struct {
	ClientId   string `json:"client_id"`
	DeviceCode string `json:"device_code"`
}

type desktopAuthSessionRequest struct {
	UserCode string `json:"user_code"`
}

func StartDesktopAuth(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_ = model.DeleteExpiredDesktopAuthDevices(common.GetTimestamp())

	req := desktopAuthStartRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	profile, ok := resolveDesktopAuthClientProfile(req.ClientId)
	if !ok {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return
	}
	if err := requireDesktopAuthSite(c, profile); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	if req.Scope != "" && req.Scope != desktopAuthScope {
		desktopAuthError(c, http.StatusBadRequest, "scope_not_supported")
		return
	}
	preferredGroup, errorCode, ok := desktopAuthPreferredGroupForProfile(profile, req.PreferredGroup)
	if !ok {
		desktopAuthError(c, http.StatusBadRequest, errorCode)
		return
	}
	origin, err := desktopAuthOrigin(c, profile)
	if err != nil {
		desktopAuthError(c, http.StatusServiceUnavailable, "server_configuration_error")
		return
	}

	deviceCode, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	userCode, err := generateUniqueDesktopUserCode()
	if err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	device := &model.DesktopAuthDevice{
		DeviceCodeHash: model.HashDesktopDeviceCode(deviceCode),
		UserCode:       userCode,
		ClientId:       profile.ClientId,
		ClientVersion:  trimDesktopAuthField(req.ClientVersion, 32),
		Hostname:       trimDesktopAuthField(req.Hostname, 128),
		Scope:          desktopAuthScope,
		PreferredGroup: preferredGroup,
		Market:         profile.Market,
		EntryHost:      middleware.GetSiteContext(c).EntryHost,
		Status:         model.DesktopAuthStatusPending,
		CreatedTime:    common.GetTimestamp(),
		ExpiresTime:    common.GetTimestamp() + desktopAuthExpiresIn,
	}
	if err := model.CreateDesktopAuthDevice(device); err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"device_code":               deviceCode,
		"user_code":                 userCode,
		"verification_uri":          origin + "/desktop-auth",
		"verification_uri_complete": origin + "/desktop-auth?code=" + userCode,
		"expires_in":                desktopAuthExpiresIn,
		"interval":                  desktopAuthPollInterval,
	})
}

func GetDesktopAuthSession(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	userCode := strings.TrimSpace(c.Query("user_code"))
	device, ok := findDesktopAuthDeviceForBrowser(c, userCode)
	if !ok {
		return
	}
	payload := gin.H{
		"status":         device.Status,
		"expires_at":     device.ExpiresTime,
		"hostname":       device.Hostname,
		"client_version": device.ClientVersion,
		"client_id":      device.ClientId,
		"market":         desktopAuthSessionMarket(device),
	}
	if user, err := model.GetUserById(c.GetInt("id"), false); err == nil {
		payload["account"] = desktopAuthAccountView(user)
	}
	c.JSON(http.StatusOK, payload)
}

func ApproveDesktopAuth(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	req := desktopAuthSessionRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	device, ok := findDesktopAuthDeviceForBrowser(c, req.UserCode)
	if !ok {
		return
	}
	if device.Status == model.DesktopAuthStatusApproved || device.Status == model.DesktopAuthStatusConsumed {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}

	profile, ok := resolveDesktopAuthClientProfile(device.ClientId)
	if !ok {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return
	}
	token, err := buildDesktopAuthToken(c, device.Hostname, device.PreferredGroup, profile, device.ExpiresTime)
	if err != nil {
		if errors.Is(err, errDesktopAuthEntitlementRequired) {
			if _, failErr := model.FailDesktopAuthDevice(device.UserCode, c.GetInt("id"), "entitlement_required"); failErr != nil {
				desktopAuthError(c, http.StatusInternalServerError, "internal")
				return
			}
			desktopAuthError(c, http.StatusForbidden, "entitlement_required")
			return
		}
		if errors.Is(err, errDesktopAuthDefaultModelUnavailable) {
			if _, failErr := model.FailDesktopAuthDevice(device.UserCode, c.GetInt("id"), "default_model_unavailable"); failErr != nil {
				desktopAuthError(c, http.StatusInternalServerError, "internal")
				return
			}
			desktopAuthError(c, http.StatusServiceUnavailable, "default_model_unavailable")
			return
		}
		if !errors.Is(err, errTokenGroupNotAllowed) {
			desktopAuthError(c, http.StatusInternalServerError, "internal")
			return
		}
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	if _, err := model.ApproveDesktopAuthDevice(device.UserCode, c.GetInt("id"), token); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func DenyDesktopAuth(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	req := desktopAuthSessionRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	device, ok := findDesktopAuthDeviceForBrowser(c, req.UserCode)
	if !ok {
		return
	}
	if device.Status == model.DesktopAuthStatusDenied {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	if _, err := model.DenyDesktopAuthDevice(device.UserCode, c.GetInt("id")); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func PollDesktopAuthToken(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	req := desktopAuthTokenRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	profile, ok := resolveDesktopAuthClientProfile(req.ClientId)
	if !ok {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return
	}
	if err := requireDesktopAuthSite(c, profile); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	if req.DeviceCode == "" {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	codeHash := model.HashDesktopDeviceCode(req.DeviceCode)
	device, err := model.GetDesktopAuthDeviceByCodeHash(codeHash)
	if err != nil {
		desktopAuthError(c, http.StatusBadRequest, desktopAuthUnknownError(profile))
		return
	}
	if device.ClientId != profile.ClientId {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return
	}
	if !desktopAuthEntryMatches(c, device) {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	if device.ExpiresTime < common.GetTimestamp() {
		_ = model.ReapExpiredUnackedDesktopAuth(device)
		desktopAuthError(c, http.StatusBadRequest, desktopAuthProfileError(profile, "expired_token", "authorization_expired"))
		return
	}
	if device.Status == model.DesktopAuthStatusPending {
		if profile.RetryableDelivery {
			if err := model.TouchDesktopAuthPendingPoll(codeHash, int64(desktopAuthPollInterval)); errors.Is(err, model.ErrDesktopAuthSlowDown) {
				desktopAuthError(c, http.StatusBadRequest, "slow_down")
				return
			}
		}
		desktopAuthError(c, http.StatusBadRequest, "authorization_pending")
		return
	}
	if device.Status == model.DesktopAuthStatusDenied || device.Status == model.DesktopAuthStatusCancelled {
		desktopAuthError(c, http.StatusBadRequest, desktopAuthProfileError(profile, "access_denied", "authorization_denied"))
		return
	}
	if device.Status == model.DesktopAuthStatusFailed {
		switch device.TerminalReason {
		case "entitlement_required":
			desktopAuthError(c, http.StatusForbidden, device.TerminalReason)
		case "default_model_unavailable":
			desktopAuthError(c, http.StatusServiceUnavailable, device.TerminalReason)
		default:
			desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		}
		return
	}
	if device.Status == model.DesktopAuthStatusConsumed {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	if device.Status != model.DesktopAuthStatusApproved || device.TokenId == 0 {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	origin, err := desktopAuthOrigin(c, profile)
	if err != nil {
		desktopAuthError(c, http.StatusServiceUnavailable, "server_configuration_error")
		return
	}
	if !profile.RetryableDelivery {
		device, err = model.ConsumeDesktopAuthDevice(codeHash)
		if err != nil {
			desktopAuthError(c, http.StatusBadRequest, "invalid_request")
			return
		}
	}
	writeDesktopAuthTokenResponse(c, profile, origin, device)
}

func CompleteDesktopAuth(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	req := desktopAuthTokenRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	profile, device, ok := loadRetryableDesktopAuthDevice(c, req)
	if !ok {
		return
	}
	if _, err := model.AcknowledgeDesktopAuthDevice(device.DeviceCodeHash, profile.ClientId); err != nil {
		if errors.Is(err, model.ErrDesktopAuthExpired) {
			_ = model.ReapExpiredUnackedDesktopAuth(device)
			desktopAuthError(c, http.StatusBadRequest, "expired_token")
			return
		}
		if errors.Is(err, model.ErrDesktopAuthClientMismatch) {
			desktopAuthError(c, http.StatusBadRequest, "invalid_client")
			return
		}
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func CancelDesktopAuth(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	req := desktopAuthTokenRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	profile, device, ok := loadRetryableDesktopAuthDevice(c, req)
	if !ok {
		return
	}
	if _, err := model.CancelDesktopAuthDevice(device.DeviceCodeHash, profile.ClientId); err != nil {
		if errors.Is(err, model.ErrDesktopAuthClientMismatch) {
			desktopAuthError(c, http.StatusBadRequest, "invalid_client")
			return
		}
		if errors.Is(err, model.ErrDesktopAuthAlreadyConsumed) {
			desktopAuthError(c, http.StatusBadRequest, "invalid_request")
			return
		}
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func GetBeefTVConnection(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	device, token, user, ok := loadBeefTVMembershipConnection(c)
	if !ok {
		return
	}
	_ = device
	site := middleware.GetSiteContext(c)
	market := site.Market
	if market == "" {
		market = service.SiteMarketEnterprise
	}
	payload := gin.H{
		"market":   market,
		"account":  desktopAuthAccountView(user),
		"token_id": token.Id,
		"key_name": token.Name,
	}
	if catalogETag := setEnterpriseCatalogETagHeader(c); catalogETag != "" {
		payload["catalog_etag"] = catalogETag
	}
	walletMarket := model.WalletMarketEnterprise
	if site.Market == service.SiteMarketGlobal {
		walletMarket = model.WalletMarketGlobal
	}
	appendBeefTVWalletFieldsForMarket(payload, user.Id, walletMarket)
	now := time.Now()
	if membership, err := model.ResolveEffectiveUserMembership(user.Id, now.Unix()); err == nil {
		payload["membership"] = membership
	}
	if teams, err := listProjectedUserBeefTVTeams(user.Id, now); err == nil {
		payload["teams"] = teams
	}
	if token.TeamID > 0 {
		if team, err := model.GetBeefTVTeamByID(token.TeamID); err == nil && team != nil {
			payload["active_team_public_id"] = team.PublicID
			payload["active_team_name"] = team.Name
		}
	}
	c.JSON(http.StatusOK, payload)
}

func RevokeBeefTVConnection(c *gin.Context) {
	setDesktopAuthResponseHeaders(c)
	_, token, _, ok := loadBeefTVConnection(c)
	if !ok {
		return
	}
	if err := model.DeleteTokenById(token.Id, token.UserId, model.WalletMarketEnterprise); err != nil {
		desktopAuthError(c, http.StatusInternalServerError, "internal")
		return
	}
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}

func loadRetryableDesktopAuthDevice(c *gin.Context, req desktopAuthTokenRequest) (desktopAuthClientProfile, *model.DesktopAuthDevice, bool) {
	profile, ok := resolveDesktopAuthClientProfile(req.ClientId)
	if !ok {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return desktopAuthClientProfile{}, nil, false
	}
	if !profile.RetryableDelivery {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return desktopAuthClientProfile{}, nil, false
	}
	if err := requireDesktopAuthSite(c, profile); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return desktopAuthClientProfile{}, nil, false
	}
	if req.DeviceCode == "" {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return desktopAuthClientProfile{}, nil, false
	}
	device, err := model.GetDesktopAuthDeviceByCodeHash(model.HashDesktopDeviceCode(req.DeviceCode))
	if err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return desktopAuthClientProfile{}, nil, false
	}
	if device.ClientId != profile.ClientId {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return desktopAuthClientProfile{}, nil, false
	}
	if !desktopAuthEntryMatches(c, device) {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return desktopAuthClientProfile{}, nil, false
	}
	return profile, device, true
}

// Keep a pending grant on its issuing brand. Historical grants have no entry
// host and retain their existing behavior during the client rollout.
func desktopAuthEntryMatches(c *gin.Context, device *model.DesktopAuthDevice) bool {
	if device.EntryHost == "" || device.ClientId != desktopAuthBeefTVClientID {
		return true
	}
	return service.ResolveSiteContext(device.EntryHost).Brand == middleware.GetSiteContext(c).Brand
}

func loadBeefTVConnection(c *gin.Context) (*model.DesktopAuthDevice, *model.Token, *model.User, bool) {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		desktopAuthError(c, http.StatusForbidden, "invalid_request")
		return nil, nil, nil, false
	}
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	device, err := model.GetDesktopAuthDeviceForConnection(tokenId, userId, desktopAuthBeefTVClientID, service.SiteMarketEnterprise)
	if err != nil {
		if errors.Is(err, model.ErrDesktopAuthConnectionDenied) {
			isWebToken, webErr := model.HasWebAuthTokenForConnection(tokenId, userId, webAuthClientID)
			if webErr != nil {
				desktopAuthError(c, http.StatusInternalServerError, "internal")
				return nil, nil, nil, false
			}
			if !isWebToken {
				desktopAuthError(c, http.StatusForbidden, "desktop_token_required")
				return nil, nil, nil, false
			}
		} else {
			desktopAuthError(c, http.StatusInternalServerError, "internal")
			return nil, nil, nil, false
		}
	}
	token, err := model.GetTokenById(tokenId)
	if err != nil || token.UserId != userId || token.EffectiveSiteScope() != model.WalletMarketEnterprise {
		desktopAuthError(c, http.StatusForbidden, "desktop_token_required")
		return nil, nil, nil, false
	}
	user, err := model.GetUserById(userId, false)
	if err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return nil, nil, nil, false
	}
	return device, token, user, true
}

func loadBeefTVMembershipConnection(c *gin.Context) (*model.DesktopAuthDevice, *model.Token, *model.User, bool) {
	site := middleware.GetSiteContext(c)
	if site.Market == service.SiteMarketEnterprise {
		return loadBeefTVConnection(c)
	}
	if site.Market != service.SiteMarketGlobal || site.Brand != "beeftv" {
		desktopAuthError(c, http.StatusForbidden, "invalid_request")
		return nil, nil, nil, false
	}
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	device, err := model.GetDesktopAuthDeviceForConnection(tokenId, userId, desktopAuthBeefTVClientID, service.SiteMarketGlobal)
	if err != nil {
		if errors.Is(err, model.ErrDesktopAuthConnectionDenied) {
			isWebToken, webErr := model.HasWebAuthTokenForConnection(tokenId, userId, webAuthClientID)
			if webErr != nil {
				desktopAuthError(c, http.StatusInternalServerError, "internal")
				return nil, nil, nil, false
			}
			if !isWebToken {
				desktopAuthError(c, http.StatusForbidden, "desktop_token_required")
				return nil, nil, nil, false
			}
		} else {
			desktopAuthError(c, http.StatusInternalServerError, "internal")
			return nil, nil, nil, false
		}
	}
	token, err := model.GetTokenById(tokenId)
	if err != nil || token.UserId != userId || token.EffectiveSiteScope() != model.WalletMarketGlobal {
		desktopAuthError(c, http.StatusForbidden, "desktop_token_required")
		return nil, nil, nil, false
	}
	user, err := model.GetUserById(userId, false)
	if err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return nil, nil, nil, false
	}
	return device, token, user, true
}

func writeDesktopAuthTokenResponse(c *gin.Context, profile desktopAuthClientProfile, origin string, device *model.DesktopAuthDevice) {
	token, err := model.GetTokenById(device.TokenId)
	if err != nil || token.UserId != device.UserId {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	user, err := model.GetUserById(device.UserId, false)
	if err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	payload := gin.H{
		"api_key":    "sk-" + token.GetFullKey(),
		"base_url":   origin + "/v1",
		"user_email": desktopAuthUserEmail(user),
		"key_name":   token.Name,
		"group":      token.Group,
	}
	if profile.RetryableDelivery {
		payload["market"] = service.SiteMarketEnterprise
		payload["account"] = desktopAuthAccountView(user)
		payload["token_id"] = token.Id
		payload["group"] = service.EnterpriseUserGroup
		appendBeefTVWalletFields(payload, user.Id)
		if teams, err := listProjectedUserBeefTVTeams(user.Id, time.Now()); err == nil {
			payload["teams"] = teams
		}
	}
	c.JSON(http.StatusOK, payload)
}

func findDesktopAuthDeviceForBrowser(c *gin.Context, userCode string) (*model.DesktopAuthDevice, bool) {
	device, err := model.GetDesktopAuthDeviceByUserCode(strings.TrimSpace(userCode))
	if err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	if !desktopAuthEntryMatches(c, device) {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	profile, ok := resolveDesktopAuthClientProfile(device.ClientId)
	if !ok {
		desktopAuthError(c, http.StatusBadRequest, "invalid_client")
		return nil, false
	}
	if err := requireDesktopAuthSite(c, profile); err != nil {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	if device.ExpiresTime < common.GetTimestamp() {
		_ = model.ReapExpiredUnackedDesktopAuth(device)
		desktopAuthError(c, http.StatusBadRequest, "expired_token")
		return nil, false
	}
	if device.UserId != 0 && device.UserId != c.GetInt("id") {
		desktopAuthError(c, http.StatusBadRequest, "invalid_request")
		return nil, false
	}
	return device, true
}

func buildDesktopAuthToken(c *gin.Context, hostname string, preferredGroup string, profile desktopAuthClientProfile, expiresTime int64) (*model.Token, error) {
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		return nil, err
	}
	if int(count) >= operation_setting.GetMaxUserTokens() {
		return nil, errors.New("max token count reached")
	}
	if profile.Market == service.SiteMarketEnterprise {
		key, err := common.GenerateKey()
		if err != nil {
			return nil, err
		}
		if expiresTime <= 0 {
			expiresTime = common.GetTimestamp() + desktopAuthExpiresIn
		}
		return &model.Token{
			UserId:          c.GetInt("id"),
			Name:            desktopAuthTokenName(hostname, profile.TokenNamePrefix),
			Key:             key,
			Status:          common.TokenStatusEnabled,
			CreatedTime:     common.GetTimestamp(),
			AccessedTime:    common.GetTimestamp(),
			ExpiredTime:     expiresTime,
			RemainQuota:     0,
			UnlimitedQuota:  true,
			Group:           service.EnterpriseUserGroup,
			CrossGroupRetry: false,
			SiteScope:       model.WalletMarketEnterprise,
		}, nil
	}
	desktopGroup, _, ok := desktopAuthPreferredGroupForProfile(profile, preferredGroup)
	if !ok {
		return nil, errors.New("invalid desktop auth preferred group")
	}
	safeGroup, err := validateTokenGroup(c.GetInt("id"), c.GetInt("role"), desktopGroup)
	if err != nil {
		return nil, err
	}
	if profile.ValidateDefaultModel && !common.StringsContains(model.GetGroupEnabledModels(safeGroup), profile.DefaultModel) {
		return nil, errDesktopAuthDefaultModelUnavailable
	}
	key, err := common.GenerateKey()
	if err != nil {
		return nil, err
	}
	return &model.Token{
		UserId:         c.GetInt("id"),
		Name:           desktopAuthTokenName(hostname, profile.TokenNamePrefix),
		Key:            key,
		Status:         common.TokenStatusEnabled,
		CreatedTime:    common.GetTimestamp(),
		AccessedTime:   common.GetTimestamp(),
		ExpiredTime:    -1,
		RemainQuota:    0,
		UnlimitedQuota: true,
		Group:          safeGroup,
	}, nil
}

func resolveDesktopAuthClientProfile(clientId string) (desktopAuthClientProfile, bool) {
	switch strings.TrimSpace(clientId) {
	case desktopAuthBeefTVClientID:
		return desktopAuthClientProfile{
			ClientId:              desktopAuthBeefTVClientID,
			DefaultGroup:          desktopAuthBeefTVDefaultGroup,
			Market:                service.SiteMarketEnterprise,
			CanonicalOriginOnly:   true,
			RetryableDelivery:     true,
			RequireEnterpriseSite: true,
			TokenNamePrefix:       "BeefTV",
		}, true
	default:
		return desktopAuthClientProfile{}, false
	}
}

func desktopAuthPreferredGroupForProfile(profile desktopAuthClientProfile, group string) (string, string, bool) {
	group = strings.TrimSpace(group)
	if group == "" || group == profile.DefaultGroup {
		return profile.DefaultGroup, "", true
	}
	return "", "invalid_request", false
}

func desktopAuthOrigin(c *gin.Context, profile desktopAuthClientProfile) (string, error) {
	if profile.RequireEnterpriseSite {
		site := middleware.GetSiteContext(c)
		if site.Market != service.SiteMarketEnterprise {
			return "", errDesktopAuthMarketMismatch
		}
		origin := strings.TrimRight(strings.TrimSpace(site.AppOrigin), "/")
		if origin == "" {
			return "", errors.New("invalid enterprise origin")
		}
		return origin, nil
	}
	if !profile.CanonicalOriginOnly {
		return requestOrigin(c), nil
	}
	candidate := strings.TrimSpace(system_setting.ServerAddress)
	parsed, err := url.Parse(candidate)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("invalid canonical server address")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func requireDesktopAuthSite(c *gin.Context, profile desktopAuthClientProfile) error {
	enterpriseHost := middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise
	if profile.RequireEnterpriseSite != enterpriseHost {
		return errDesktopAuthMarketMismatch
	}
	return nil
}

func desktopAuthProfileError(_ desktopAuthClientProfile, legacy string, _ string) string {
	return legacy
}

func desktopAuthUnknownError(profile desktopAuthClientProfile) string {
	if profile.RetryableDelivery {
		return "invalid_request"
	}
	return desktopAuthProfileError(profile, "expired_token", "authorization_expired")
}

func desktopAuthSessionMarket(device *model.DesktopAuthDevice) string {
	if device == nil {
		return ""
	}
	if device.Market != "" {
		return device.Market
	}
	if model.IsRetryableDesktopAuthClient(device.ClientId) {
		return service.SiteMarketEnterprise
	}
	return ""
}

func generateUniqueDesktopUserCode() (string, error) {
	for range 10 {
		code, err := generateDesktopUserCode()
		if err != nil {
			return "", err
		}
		if _, err := model.GetDesktopAuthDeviceByUserCode(code); errors.Is(err, gorm.ErrRecordNotFound) {
			return code, nil
		}
	}
	return "", errors.New("failed to generate unique desktop user code")
}

func generateDesktopUserCode() (string, error) {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, 8)
	max := big.NewInt(int64(len(chars)))
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = chars[n.Int64()]
	}
	return string(out[:4]) + "-" + string(out[4:]), nil
}

func requestOrigin(c *gin.Context) string {
	if strings.TrimSpace(system_setting.ServerAddress) != "" {
		return strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/")
	}
	proto := c.GetHeader("X-Forwarded-Proto")
	if proto == "" {
		proto = "http"
		if c.Request.TLS != nil {
			proto = "https"
		}
	}
	return proto + "://" + c.Request.Host
}

func desktopAuthTokenName(hostname string, prefix string) string {
	name := strings.TrimSpace(hostname)
	if name == "" {
		name = "Desktop"
	}
	if strings.TrimSpace(prefix) == "" {
		prefix = "Beefex"
	}
	return trimDesktopAuthField(fmt.Sprintf("%s - %s", prefix, name), 50)
}

func desktopAuthUserEmail(user *model.User) string {
	if strings.TrimSpace(user.Email) != "" {
		return user.Email
	}
	return user.Username
}

func desktopAuthAccountView(user *model.User) gin.H {
	displayName := strings.TrimSpace(user.DisplayName)
	if displayName == "" {
		displayName = user.Username
	}
	return gin.H{
		"id":           user.Id,
		"username":     user.Username,
		"display_name": displayName,
		"email":        desktopAuthUserEmail(user),
	}
}

func trimDesktopAuthField(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func desktopAuthError(c *gin.Context, status int, code string) {
	c.JSON(status, gin.H{"error": code})
}

func setDesktopAuthResponseHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
}
