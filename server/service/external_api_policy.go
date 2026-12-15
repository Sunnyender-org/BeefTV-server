package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// IsExternalAPIKeyTokenID reports whether tokenID belongs to a manual external
// API key rather than a BeefTV first-party managed (desktop/web) credential or non-token session.
func IsExternalAPIKeyTokenID(tokenID int) bool {
	if tokenID <= 0 {
		return false
	}
	if model.IsBeefTVDesktopManagedTokenID(tokenID) {
		return false
	}
	if isWeb, err := model.IsBeefTVWebAuthTokenID(tokenID); err == nil && isWeb {
		return false
	}
	return true
}

// ApplyTokenCallerContext populates synthetic/deferred Gin contexts with the
// token caller identity used by external API policy checks.
func ApplyTokenCallerContext(c *gin.Context, tokenID int) {
	if c == nil || tokenID <= 0 {
		return
	}
	c.Set("token_id", tokenID)
	common.SetContextKey(c, constant.ContextKeyTokenId, tokenID)
	desktopManaged := model.IsBeefTVDesktopManagedTokenID(tokenID)
	common.SetContextKey(c, constant.ContextKeyTokenDesktopManaged, desktopManaged)
	webManaged := false
	if !desktopManaged {
		if isWeb, err := model.IsBeefTVWebAuthTokenID(tokenID); err == nil {
			webManaged = isWeb
		}
	}
	common.SetContextKey(c, constant.ContextKeyTokenWebManaged, webManaged)
}

// IsExternalAPIKeyContext reports whether c is authenticated by a manual
// external API key rather than a BeefTV desktop-managed lease or web session.
func IsExternalAPIKeyContext(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if c.GetInt("token_id") <= 0 {
		return false
	}
	return !common.GetContextKeyBool(c, constant.ContextKeyTokenDesktopManaged) &&
		!common.GetContextKeyBool(c, constant.ContextKeyTokenWebManaged)
}

// ExternalAPIGloballyBlocked reports whether external manual API key calls are
// paused globally for this caller context.
func ExternalAPIGloballyBlocked(c *gin.Context) bool {
	return IsExternalAPIKeyContext(c) && operation_setting.IsExternalAPIDisabled()
}

// externalAPIUserOverrides returns the admin per-user external API overrides for
// userID: the request-scoped user setting when present, else the stored one.
// A load failure is logged and treated as "no override" (follow global defaults).
func externalAPIUserOverrides(c *gin.Context, userID int) dto.UserSetting {
	if c != nil {
		if userSetting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting); ok {
			return userSetting
		}
	}
	if userID <= 0 || model.DB == nil {
		return dto.UserSetting{}
	}
	fromDB := !common.RedisEnabled || common.RDB == nil
	userSetting, err := model.GetUserSetting(userID, fromDB)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to load user %d external API overrides, falling back to global defaults: %v", userID, err))
		return dto.UserSetting{}
	}
	return userSetting
}

// EffectiveExternalAPIMaxConcurrent resolves the active external manual API key
// concurrency cap for userID. A positive admin per-user override wins over the
// global setting; zero falls back to token_setting.external_api_max_concurrent_per_user
// (where 0 means no extra external-API-only concurrency cap).
func EffectiveExternalAPIMaxConcurrent(c *gin.Context, userID int) int {
	if override := max(0, externalAPIUserOverrides(c, userID).ExternalAPIMaxConcurrent); override > 0 {
		return override
	}
	return operation_setting.GetExternalAPIMaxConcurrentPerUser()
}

// EffectiveExternalAPIImageIPM resolves the per-minute image cap for userID:
// a positive admin per-user override wins, zero follows the global setting.
func EffectiveExternalAPIImageIPM(c *gin.Context, userID int) int {
	if override := max(0, externalAPIUserOverrides(c, userID).ExternalAPIImageIPM); override > 0 {
		return override
	}
	return operation_setting.GetExternalAPIImageIPMPerUser()
}

// EffectiveExternalAPIRequestRPM resolves the per-minute request cap for userID:
// a positive admin per-user override wins, zero follows the global setting.
func EffectiveExternalAPIRequestRPM(c *gin.Context, userID int) int {
	if override := max(0, externalAPIUserOverrides(c, userID).ExternalAPIRequestRPM); override > 0 {
		return override
	}
	return operation_setting.GetExternalAPIRequestRPMPerUser()
}

// ChannelAllowsTokenID checks whether channel may serve a deferred/background
// caller identified by tokenID under global and per-channel external API controls.
func ChannelAllowsTokenID(tokenID int, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	if !IsExternalAPIKeyTokenID(tokenID) {
		return true
	}
	if operation_setting.IsExternalAPIDisabled() {
		return false
	}
	return !channel.GetSetting().IsExternalAPIDisabled()
}

// ChannelAllowsCaller checks whether channel may serve the caller in c under
// the global and per-channel external API key controls.
func ChannelAllowsCaller(c *gin.Context, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	if !IsExternalAPIKeyContext(c) {
		return true
	}
	if operation_setting.IsExternalAPIDisabled() {
		return false
	}
	return !channel.GetSetting().IsExternalAPIDisabled()
}

func loadEnabledChannelForExternalAPIPolicy(id int) *model.Channel {
	if id <= 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(id)
	if err != nil || ch == nil {
		ch, err = model.GetChannelById(id, true)
		if err != nil || ch == nil {
			return nil
		}
	}
	if ch.Status != common.ChannelStatusEnabled {
		return nil
	}
	return ch
}

func enabledChannelIDsForGroupModelWithCompactFallback(group, modelName string) ([]int, string) {
	ids := model.GetEnabledChannelIDsForGroupModel(group, modelName)
	if len(ids) > 0 || !strings.HasSuffix(modelName, ratio_setting.CompactModelSuffix) {
		return ids, modelName
	}
	baseModel := strings.TrimSuffix(modelName, ratio_setting.CompactModelSuffix)
	if baseModel == "" {
		return nil, modelName
	}
	return model.GetEnabledChannelIDsForGroupModel(group, baseModel), baseModel
}

// ModelBlockedByExternalAPIPolicyForGroups reports whether modelName is blocked
// for external manual API keys across groups: either external API access is
// globally disabled, or groups have at least one enabled channel for modelName
// and every enabled channel has external_api_disabled enabled.
func ModelBlockedByExternalAPIPolicyForGroups(groups []string, modelName string) bool {
	if operation_setting.IsExternalAPIDisabled() {
		return true
	}
	hasEnabledChannel := false
	for _, group := range groups {
		if group == "" {
			continue
		}
		ids, effectiveModel := enabledChannelIDsForGroupModelWithCompactFallback(group, modelName)
		for _, id := range ids {
			ch := loadEnabledChannelForExternalAPIPolicy(id)
			if ch == nil {
				continue
			}
			if !ratio_setting.WorkBuddyRouteAllowsChannel(group, effectiveModel, ch.GetGroups()) {
				continue
			}
			hasEnabledChannel = true
			if !ch.GetSetting().IsExternalAPIDisabled() {
				return false
			}
		}
	}
	return hasEnabledChannel
}

// ModelBlockedByExternalAPIPolicy reports whether an external API key request
// is blocked specifically because external API access is paused globally or
// disabled on every enabled channel for modelName.
func ModelBlockedByExternalAPIPolicy(c *gin.Context, usingGroup, modelName string) bool {
	if !IsExternalAPIKeyContext(c) {
		return false
	}
	groups := []string{usingGroup}
	if usingGroup == "auto" {
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		groups = GetUserAutoGroup(userGroup)
	}
	return ModelBlockedByExternalAPIPolicyForGroups(groups, modelName)
}

// ExternalAPIBlockedMessage returns a clear, site-appropriate 403 explanation
// when an external manual API key is blocked by global or per-channel policy.
func ExternalAPIBlockedMessage(c *gin.Context, globalDisabled bool) string {
	isGlobalEnglish := false
	if c != nil && c.Request != nil {
		site := ResolveSiteContext(c.Request.Host)
		isGlobalEnglish = site.Market == SiteMarketGlobal && site.Brand != "beeftv"
	}
	if globalDisabled {
		if isGlobalEnglish {
			return "External API key calls are currently paused. Please use the BeefTV desktop app or official MCP / CLI."
		}
		return "当前已暂停外部 API Key 调用，请使用 BeefTV 客户端登录或通过官方 MCP / CLI 接入"
	}
	if isGlobalEnglish {
		return "This model is currently restricted to BeefTV product usage and cannot be called with an external API key."
	}
	return "该模型当前仅限在 BeefTV 产品内使用，暂不支持外部 API Key 调用"
}

// ExternalAPIConcurrencyLimitMessage tells an external API key caller the
// concurrency ceiling was hit without revealing the configured number (limits
// are tuned per customer).
func ExternalAPIConcurrencyLimitMessage(c *gin.Context) string {
	if c != nil && c.Request != nil && ResolveSiteContext(c.Request.Host).SiteVariant == "global" {
		return "External API key concurrency limit reached. Retry shortly or contact support to raise it."
	}
	return "外部 API Key 已达到并发上限，请稍后重试，或联系客服调整并发"
}
