package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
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

// ExternalAPILimitResolution describes the resolved cap and whether it runs in
// an isolated per-(user, model) bucket rather than the shared generic pool.
type ExternalAPILimitResolution struct {
	Limit      int
	Isolated   bool
	ScopeModel string
}

// CanonicalExternalAPIModelKey normalizes a model ID for external API limit
// map lookup and isolated bucket keying (trimmed, lowercase, -openai-compact stripped).
func CanonicalExternalAPIModelKey(modelName string) string {
	norm := strings.ToLower(strings.TrimSpace(modelName))
	if norm == "" {
		return ""
	}
	if base, ok := ratio_setting.CompactBaseModelName(norm); ok && base != "" {
		return base
	}
	return norm
}

func lookupExternalAPIModelLimit(limits map[string]operation_setting.ExternalAPIModelLimit, modelName string) (operation_setting.ExternalAPIModelLimit, string, bool) {
	if len(limits) == 0 {
		return operation_setting.ExternalAPIModelLimit{}, "", false
	}
	trimmed := strings.ToLower(strings.TrimSpace(modelName))
	if trimmed == "" {
		return operation_setting.ExternalAPIModelLimit{}, "", false
	}
	canonTarget := CanonicalExternalAPIModelKey(trimmed)
	// Exact trimmed lowercase match first.
	if entry, ok := limits[trimmed]; ok {
		return entry, canonTarget, true
	}
	// Exact canonical match (handles base lookup when legacy DB stores *-openai-compact).
	if canonTarget != trimmed {
		if entry, ok := limits[canonTarget]; ok {
			return entry, canonTarget, true
		}
	}
	// Fallback canonicalized scan for case-insensitive or compact-suffix legacy entries.
	for k, entry := range limits {
		if CanonicalExternalAPIModelKey(k) == canonTarget {
			return entry, canonTarget, true
		}
	}
	return operation_setting.ExternalAPIModelLimit{}, "", false
}

// HasAnyExternalAPIRateOrConcurrencyLimits reports whether any global default,
// global model rule, or per-user override could apply to userID, allowing
// middleware to skip probing request bodies when no external limits are active.
func HasAnyExternalAPIRateOrConcurrencyLimits(c *gin.Context, userID int) bool {
	snap := operation_setting.GetTokenSettingSnapshot()
	if snap.ExternalAPIMaxConcurrentPerUser > 0 ||
		snap.ExternalAPIImageIPMPerUser > 0 ||
		snap.ExternalAPIRequestRPMPerUser > 0 ||
		len(snap.ExternalAPIModelLimits) > 0 {
		return true
	}
	userOverrides := externalAPIUserOverrides(c, userID)
	return userOverrides.ExternalAPIMaxConcurrent > 0 ||
		userOverrides.ExternalAPIImageIPM > 0 ||
		userOverrides.ExternalAPIRequestRPM > 0 ||
		len(userOverrides.ExternalAPIModelLimits) > 0
}

// ResolveExternalAPIMaxConcurrent resolves the external manual API key
// concurrency cap with 4-tier precedence:
//  1. user × model override (isolated bucket)
//  2. global model default (isolated bucket)
//  3. user generic override (shared pool)
//  4. global generic default (shared pool)
func ResolveExternalAPIMaxConcurrent(c *gin.Context, userID int, modelName string) ExternalAPILimitResolution {
	userOverrides := externalAPIUserOverrides(c, userID)
	if entry, matchedKey, ok := lookupExternalAPIModelLimit(userOverrides.ExternalAPIModelLimits, modelName); ok && entry.MaxConcurrent > 0 {
		return ExternalAPILimitResolution{
			Limit:      entry.MaxConcurrent,
			Isolated:   true,
			ScopeModel: CanonicalExternalAPIModelKey(matchedKey),
		}
	}
	globalModels := operation_setting.GetExternalAPIModelLimits()
	if entry, matchedKey, ok := lookupExternalAPIModelLimit(globalModels, modelName); ok && entry.MaxConcurrent > 0 {
		return ExternalAPILimitResolution{
			Limit:      entry.MaxConcurrent,
			Isolated:   true,
			ScopeModel: CanonicalExternalAPIModelKey(matchedKey),
		}
	}
	if override := max(0, userOverrides.ExternalAPIMaxConcurrent); override > 0 {
		return ExternalAPILimitResolution{Limit: override}
	}
	return ExternalAPILimitResolution{Limit: operation_setting.GetExternalAPIMaxConcurrentPerUser()}
}

// ResolveExternalAPIRequestRPM resolves the external manual API key per-minute
// request cap with the same 4-tier precedence as concurrency.
func ResolveExternalAPIRequestRPM(c *gin.Context, userID int, modelName string) ExternalAPILimitResolution {
	userOverrides := externalAPIUserOverrides(c, userID)
	if entry, matchedKey, ok := lookupExternalAPIModelLimit(userOverrides.ExternalAPIModelLimits, modelName); ok && entry.RequestRPM > 0 {
		return ExternalAPILimitResolution{
			Limit:      entry.RequestRPM,
			Isolated:   true,
			ScopeModel: CanonicalExternalAPIModelKey(matchedKey),
		}
	}
	globalModels := operation_setting.GetExternalAPIModelLimits()
	if entry, matchedKey, ok := lookupExternalAPIModelLimit(globalModels, modelName); ok && entry.RequestRPM > 0 {
		return ExternalAPILimitResolution{
			Limit:      entry.RequestRPM,
			Isolated:   true,
			ScopeModel: CanonicalExternalAPIModelKey(matchedKey),
		}
	}
	if override := max(0, userOverrides.ExternalAPIRequestRPM); override > 0 {
		return ExternalAPILimitResolution{Limit: override}
	}
	return ExternalAPILimitResolution{Limit: operation_setting.GetExternalAPIRequestRPMPerUser()}
}

// IsolatedExternalAPIConcurrencyModels returns the union of canonical model keys
// that carry a positive max_concurrent override at either global-model or
// user×model scope. Active video tasks/submissions for these models are excluded
// from the shared generic external concurrency bucket.
func IsolatedExternalAPIConcurrencyModels(c *gin.Context, userID int) map[string]struct{} {
	userOverrides := externalAPIUserOverrides(c, userID)
	globalModels := operation_setting.GetExternalAPIModelLimits()
	var out map[string]struct{}
	add := func(k string) {
		canon := CanonicalExternalAPIModelKey(k)
		if canon == "" {
			return
		}
		if out == nil {
			out = make(map[string]struct{})
		}
		out[canon] = struct{}{}
	}
	for k, v := range globalModels {
		if v.MaxConcurrent > 0 {
			add(k)
		}
	}
	for k, v := range userOverrides.ExternalAPIModelLimits {
		if v.MaxConcurrent > 0 {
			add(k)
		}
	}
	return out
}

// EffectiveExternalAPIMaxConcurrent resolves the active external manual API key
// concurrency cap for userID. A positive admin per-user override wins over the
// global setting; zero falls back to token_setting.external_api_max_concurrent_per_user
// (where 0 means no extra external-API-only concurrency cap).
func EffectiveExternalAPIMaxConcurrent(c *gin.Context, userID int) int {
	return ResolveExternalAPIMaxConcurrent(c, userID, "").Limit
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
	return ResolveExternalAPIRequestRPM(c, userID, "").Limit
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
	if explicit := i18n.ExplicitLocaleFromContext(c); explicit != "" {
		isGlobalEnglish = explicit == i18n.LangEn
	} else if c != nil && c.Request != nil {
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
	isEnglish := false
	if explicit := i18n.ExplicitLocaleFromContext(c); explicit != "" {
		isEnglish = explicit == i18n.LangEn
	} else if c != nil && c.Request != nil && ResolveSiteContext(c.Request.Host).SiteVariant == "global" {
		isEnglish = true
	}
	if isEnglish {
		return "External API key concurrency limit reached. Retry shortly or contact support to raise it."
	}
	return "外部 API Key 已达到并发上限，请稍后重试，或联系客服调整并发"
}
