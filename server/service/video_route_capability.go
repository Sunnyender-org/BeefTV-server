package service

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// ExclusiveTopRouteChannelType reports the channel type shared by every
// enabled channel at the highest priority tier for group and model — the pool
// a request is routed from first. ok is false when that pool is empty, mixed,
// or cannot be read, so callers can fall back to the conservative capability.
func ExclusiveTopRouteChannelType(group, modelName string) (int, bool) {
	abilities, err := model.GetEnabledAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return 0, false
	}
	var top int64
	for i, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	channelType := 0
	for _, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		if channelType != 0 && channelType != ability.ChannelType {
			return 0, false
		}
		channelType = ability.ChannelType
	}
	return channelType, channelType != 0
}

// ExclusiveTopRouteDirectVideoSupported reports whether every active channel at
// the highest priority tier for group and model is an official Volcengine or
// BytePlus Ark DoubaoVideo channel serving a direct-delivery-approved model.
func ExclusiveTopRouteDirectVideoSupported(group, modelName string) bool {
	if group == "" || group == "auto" || !IsDirectVideoDeliveryModelName(modelName) {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	var top int64
	for i, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	found := false
	for _, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		if ability.ChannelType != constant.ChannelTypeDoubaoVideo || !model.IsOfficialVolcengineOrBytePlusBaseURL(ability.ChannelBaseURL) {
			return false
		}
		found = true
	}
	return found
}

// HasActiveVideoRouteChannelType reports whether at least one active (enabled,
// non-cooling) and catalog-allowed channel for group and model matches any of
// channelTypes. Returns false when model.DB is nil or no matching channel is active.
func HasActiveVideoRouteChannelType(group, modelName string, channelTypes ...int) bool {
	if model.DB == nil || group == "" || group == "auto" || modelName == "" || len(channelTypes) == 0 {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	for _, ability := range abilities {
		if !ratio_setting.VideoCatalogAllowsChannel(group, modelName, ability.ChannelType) {
			continue
		}
		for _, ct := range channelTypes {
			if ability.ChannelType == ct {
				return true
			}
		}
	}
	return false
}

// HasAlternativeActiveVideoRoute reports whether group and modelName have at
// least one other active, non-excluded, caller-allowed, WorkBuddy-allowed, and
// capability-compatible channel besides excludeChannelID that is not itself
// saturated for need slots under the unified effective concurrency cap.
func HasAlternativeActiveVideoRoute(c *gin.Context, group, modelName string, excludeChannelID int, need int) bool {
	if model.DB == nil || group == "" || group == "auto" || modelName == "" {
		return false
	}
	if need < 1 {
		need = 1
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	excluded := map[int]bool{excludeChannelID: true}
	for _, id := range GetExcludedChannelsForRequest(c) {
		excluded[id] = true
	}
	for _, ability := range abilities {
		if excluded[ability.ChannelId] {
			continue
		}
		excluded[ability.ChannelId] = true
		ch, loadErr := loadActiveChannelForVideoGate(ability.ChannelId)
		if ch == nil || loadErr != nil {
			continue
		}
		if !ChannelAllowsCaller(c, ch) || !ratio_setting.WorkBuddyRouteAllowsChannel(group, modelName, ch.GetGroups()) {
			continue
		}
		if !videoChannelSupportsRequest(c, group, modelName, ch) {
			continue
		}
		if maxConc, limitErr := VideoChannelEffectiveInflightLimit(ch); limitErr == nil && maxConc > 0 {
			inflight, countErr := model.CountChannelInflightVideoSlots(ctx, ch.Id)
			if countErr == nil && inflight+int64(need) > int64(maxConc) {
				continue
			}
		}
		return true
	}
	return false
}

func loadActiveChannelForVideoGate(id int) (*model.Channel, error) {
	if id <= 0 {
		return nil, nil
	}
	var ch *model.Channel
	var err error
	if common.MemoryCacheEnabled {
		ch, err = model.CacheGetChannel(id)
	}
	if err != nil || ch == nil {
		ch, err = model.GetChannelById(id, true)
	}
	if err != nil || ch == nil || ch.Status != common.ChannelStatusEnabled {
		return nil, err
	}
	return ch, nil
}

// hasActiveSandAIFallbackForRequest reports whether group and modelName have at
// least one active Sand AI channel that can actually serve the caller in c
// (respecting external API policy, WorkBuddy group boundary, per-request
// exclusions, and domestic-only watermark requirement when requested).
func hasActiveSandAIFallbackForRequest(c *gin.Context, group, modelName string, domesticOnly bool) bool {
	if model.DB == nil || group == "" || group == "auto" || modelName == "" {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	excluded := map[int]bool{}
	for _, id := range GetExcludedChannelsForRequest(c) {
		excluded[id] = true
	}
	for _, ability := range abilities {
		if ability.ChannelType != constant.ChannelTypeSandAI || excluded[ability.ChannelId] {
			continue
		}
		if !ratio_setting.VideoCatalogAllowsChannel(group, modelName, ability.ChannelType) {
			continue
		}
		if domesticOnly && !IsDomesticSandAIEndpoint(ability.ChannelBaseURL) {
			continue
		}
		ch, loadErr := loadActiveChannelForVideoGate(ability.ChannelId)
		if ch == nil || loadErr != nil {
			continue
		}
		if !ChannelAllowsCaller(c, ch) || !ratio_setting.WorkBuddyRouteAllowsChannel(group, modelName, ch.GetGroups()) {
			continue
		}
		return true
	}
	return false
}

// hasActiveKlingV4DirectFallbackForRequest reports whether group and modelName
// have at least one active official Kling Direct (ChannelTypeKlingV4) channel
// eligible for the caller in c.
func hasActiveKlingV4DirectFallbackForRequest(c *gin.Context, group, modelName string) bool {
	if model.DB == nil || group == "" || group == "auto" || modelName == "" {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	excluded := map[int]bool{}
	for _, id := range GetExcludedChannelsForRequest(c) {
		excluded[id] = true
	}
	for _, ability := range abilities {
		if ability.ChannelType != constant.ChannelTypeKlingV4 || excluded[ability.ChannelId] {
			continue
		}
		if !ratio_setting.VideoCatalogAllowsChannel(group, modelName, ability.ChannelType) {
			continue
		}
		ch, loadErr := loadActiveChannelForVideoGate(ability.ChannelId)
		if ch == nil || loadErr != nil {
			continue
		}
		if !ChannelAllowsCaller(c, ch) || !ratio_setting.WorkBuddyRouteAllowsChannel(group, modelName, ch.GetGroups()) {
			continue
		}
		return true
	}
	return false
}

// hasActiveVODKlingFallbackForRequest reports whether group and modelName have
// at least one active Tencent Cloud VOD channel explicitly mapped to
// vod/Kling/4.0 or vod/Kling/4.0-flash eligible for the caller in c.
func hasActiveVODKlingFallbackForRequest(c *gin.Context, group, modelName string) bool {
	if model.DB == nil || group == "" || group == "auto" || modelName == "" {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	excluded := map[int]bool{}
	for _, id := range GetExcludedChannelsForRequest(c) {
		excluded[id] = true
	}
	for _, ability := range abilities {
		if ability.ChannelType != constant.ChannelTypeTencent || excluded[ability.ChannelId] {
			continue
		}
		if !ratio_setting.VideoCatalogAllowsChannel(group, modelName, ability.ChannelType) {
			continue
		}
		ch, loadErr := loadActiveChannelForVideoGate(ability.ChannelId)
		if ch == nil || loadErr != nil {
			continue
		}
		if _, ok := isVODKlingChannelForModel(ch, modelName); !ok {
			continue
		}
		if !ChannelAllowsCaller(c, ch) || !ratio_setting.WorkBuddyRouteAllowsChannel(group, modelName, ch.GetGroups()) {
			continue
		}
		return true
	}
	return false
}

// KlingV4EnabledRouteTypes reports which enabled channel backends can serve
// modelName in group: official Kling Direct (ChannelTypeKlingV4) and/or
// Tencent Cloud VOD (ChannelTypeTencent with vod| key and vod/Kling/* mapping).
// When model.DB is nil, group is empty, or no enabled abilities exist, it falls
// back to (hasDirect=true, hasVOD=false, hasAny=false) for standalone callers.
// For the virtual "auto" group, it returns (false, false, true) so capability
// projection stays conservative.
func KlingV4EnabledRouteTypes(group, modelName string) (hasDirect, hasVOD, hasAny bool) {
	if model.DB == nil || group == "" || modelName == "" {
		return true, false, false
	}
	if group == "auto" {
		return false, false, true
	}
	abilities, err := model.GetEnabledAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return true, false, false
	}
	seen := map[int]bool{}
	for _, ability := range abilities {
		if seen[ability.ChannelId] {
			continue
		}
		seen[ability.ChannelId] = true
		if !ratio_setting.VideoCatalogAllowsChannel(group, modelName, ability.ChannelType) {
			continue
		}
		switch ability.ChannelType {
		case constant.ChannelTypeKlingV4:
			if ch, loadErr := loadActiveChannelForVideoGate(ability.ChannelId); ch != nil && loadErr == nil {
				hasDirect = true
			}
		case constant.ChannelTypeTencent:
			ch, loadErr := loadActiveChannelForVideoGate(ability.ChannelId)
			if ch != nil && loadErr == nil {
				if _, ok := isVODKlingChannelForModel(ch, modelName); ok {
					hasVOD = true
				}
			}
		}
	}
	if !hasDirect && !hasVOD {
		// Abilities exist for this group/model, but none resolved to an active
		// Direct or mapped VOD Kling channel; stay conservative instead of
		// advertising Direct-only capabilities.
		return false, false, true
	}
	return hasDirect, hasVOD, true
}

// HasActiveDomesticSandAIRoute reports whether at least one active (enabled,
// non-cooling) domestic Sand AI channel (e.g. https://api.sandai.cn) is
// available for group and model.
func HasActiveDomesticSandAIRoute(group, modelName string) bool {
	if model.DB == nil || group == "" || group == "auto" || modelName == "" {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	for _, ability := range abilities {
		if ability.ChannelType == constant.ChannelTypeSandAI && IsDomesticSandAIEndpoint(ability.ChannelBaseURL) {
			return true
		}
	}
	return false
}

// Magi2RouteSupportsDomesticWatermark reports whether a watermark=true MAGI-2
// request in group is guaranteed to reach a domestic Sand AI channel: every
// channel at the highest priority tier must be domestic Sand AI or TokenHub,
// and the highest priority non-TokenHub tier (which receives TokenHub's
// watermark=true fallback) must consist exclusively of domestic Sand AI channels.
func Magi2RouteSupportsDomesticWatermark(group, modelName string) bool {
	if model.DB == nil {
		return true
	}
	if group == "" || group == "auto" || modelName == "" {
		return false
	}
	abilities, err := model.GetActiveAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	allowed := make([]model.AbilityWithChannel, 0, len(abilities))
	nonTokenHub := make([]model.AbilityWithChannel, 0, len(abilities))
	for _, ability := range abilities {
		if !ratio_setting.VideoCatalogAllowsChannel(group, modelName, ability.ChannelType) {
			continue
		}
		allowed = append(allowed, ability)
		if ability.ChannelType != constant.ChannelTypeTencent {
			nonTokenHub = append(nonTokenHub, ability)
		}
	}
	if len(allowed) == 0 || len(nonTokenHub) == 0 {
		return false
	}
	// Check overall highest priority tier: must only contain domestic Sand AI or TokenHub.
	var top int64
	for i, ability := range allowed {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	for _, ability := range allowed {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		isDomesticSand := ability.ChannelType == constant.ChannelTypeSandAI && IsDomesticSandAIEndpoint(ability.ChannelBaseURL)
		isTokenHub := ability.ChannelType == constant.ChannelTypeTencent
		if !isDomesticSand && !isTokenHub {
			return false
		}
	}
	// Check highest priority non-TokenHub tier (where TokenHub delegates watermark=true):
	// every channel at that tier must be domestic Sand AI (no intervening overseas Sand AI).
	var fallbackTop int64
	for i, ability := range nonTokenHub {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > fallbackTop {
			fallbackTop = priority
		}
	}
	foundDomestic := false
	for _, ability := range nonTokenHub {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != fallbackTop || ability.ChannelType <= 0 {
			continue
		}
		if ability.ChannelType != constant.ChannelTypeSandAI || !IsDomesticSandAIEndpoint(ability.ChannelBaseURL) {
			return false
		}
		foundDomestic = true
	}
	return foundDomestic
}

// ExclusiveTopRouteSandAIDomesticWatermarkSupported reports whether every
// enabled highest-priority channel for group and model is a domestic Sand AI
// endpoint (e.g. https://api.sandai.cn) that accepts the optional watermark
// flag. Overseas https://api.sand.ai rejects any watermark boolean with 400.
func ExclusiveTopRouteSandAIDomesticWatermarkSupported(group, modelName string) bool {
	if model.DB == nil {
		return true
	}
	if group == "" || group == "auto" {
		return false
	}
	abilities, err := model.GetEnabledAbilitiesWithChannels(group, modelName)
	if err != nil || len(abilities) == 0 {
		return false
	}
	var top int64
	for i, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if i == 0 || priority > top {
			top = priority
		}
	}
	found := false
	for _, ability := range abilities {
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if priority != top || ability.ChannelType <= 0 {
			continue
		}
		if ability.ChannelType != constant.ChannelTypeSandAI || !IsDomesticSandAIEndpoint(ability.ChannelBaseURL) {
			return false
		}
		found = true
	}
	return found
}

// IsDomesticSandAIEndpoint reports whether rawURL targets a domestic Sand AI
// endpoint (e.g. https://api.sandai.cn) or local/internal test endpoint where
// the explicit watermark flag is accepted and overseas media bridging is skipped.
func IsDomesticSandAIEndpoint(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".home", ".test", ".invalid", ".cn", ".myqcloud.com", ".tencentcos.cn"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}
