package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const ChannelCapabilityXSearch = "x_search"

// ChannelCapabilityOptionalXSearch is an internal routing key. User-facing
// errors must render it as x_search via PublicChannelCapabilityName.
const ChannelCapabilityOptionalXSearch = "x_search_optional"

func RequiredChannelCapabilityFromRawTools(raw []byte) string {
	return RequiredChannelCapabilityFromRawToolsAndChoice(raw, nil)
}

func RequiredChannelCapabilityFromRawToolsAndChoice(toolsRaw, choiceRaw []byte) string {
	if len(toolsRaw) == 0 {
		return ""
	}
	var tools []struct {
		Type string `json:"type"`
	}
	if err := common.Unmarshal(toolsRaw, &tools); err != nil {
		return ""
	}
	hasXSearch := false
	for _, tool := range tools {
		if strings.EqualFold(strings.TrimSpace(tool.Type), ChannelCapabilityXSearch) {
			hasXSearch = true
			break
		}
	}
	if !hasXSearch {
		return ""
	}
	return xSearchCapabilityFromToolChoice(choiceRaw)
}

func PublicChannelCapabilityName(capability string) string {
	switch strings.TrimSpace(strings.ToLower(capability)) {
	case ChannelCapabilityXSearch, ChannelCapabilityOptionalXSearch:
		return ChannelCapabilityXSearch
	default:
		return strings.TrimSpace(capability)
	}
}

func xSearchCapabilityFromToolChoice(choiceRaw []byte) string {
	if len(choiceRaw) == 0 || common.GetJsonType(choiceRaw) == "null" {
		return ChannelCapabilityOptionalXSearch
	}
	var raw any
	if common.Unmarshal(choiceRaw, &raw) != nil {
		return ""
	}
	if choice, ok := raw.(string); ok {
		switch strings.ToLower(strings.TrimSpace(choice)) {
		case "", "auto":
			return ChannelCapabilityOptionalXSearch
		case "none":
			return ""
		case "required", "any":
			return ChannelCapabilityXSearch
		default:
			return ""
		}
	}
	choice, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	choiceType := strings.ToLower(strings.TrimSpace(fmt.Sprint(choice["type"])))
	switch choiceType {
	case ChannelCapabilityXSearch:
		return ChannelCapabilityXSearch
	case "allowed_tools":
		if !allowedToolsIncludesXSearch(choice) {
			return ""
		}
		if strings.EqualFold(strings.TrimSpace(fmt.Sprint(choice["mode"])), "required") {
			return ChannelCapabilityXSearch
		}
		return ChannelCapabilityOptionalXSearch
	default:
		return ""
	}
}

func allowedToolsIncludesXSearch(choice map[string]any) bool {
	rawTools, ok := choice["tools"].([]any)
	if !ok {
		return false
	}
	for _, entry := range rawTools {
		tool, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(fmt.Sprint(tool["type"])), ChannelCapabilityXSearch) {
			return true
		}
	}
	return false
}

func SetRequiredChannelCapability(c *gin.Context, capability string) {
	if c == nil {
		return
	}
	capability = strings.TrimSpace(strings.ToLower(capability))
	common.SetContextKey(c, constant.ContextKeyRequiredChannelCapability, capability)
}

func GetRequiredChannelCapability(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(strings.ToLower(common.GetContextKeyString(c, constant.ContextKeyRequiredChannelCapability)))
}

func ChannelSupportsCapability(channel *model.Channel, capability string) bool {
	if channel == nil {
		return false
	}
	return strings.TrimSpace(strings.ToLower(capability)) == ""
}

func RequiredChannelCapabilityError(capability string) error {
	return fmt.Errorf("no available channel supports required capability %q", PublicChannelCapabilityName(capability))
}

func ChannelFitsCursorNativeRequest(_ *gin.Context, channel *model.Channel) bool {
	return channel != nil
}

func getRandomSatisfiedChannelWithCompactFallback(c *gin.Context, group string, requestedModel string, retry int, excludedChannelIds []int, requiredCapability string) (*model.Channel, error) {
	// Cost-first routes require a durable submission so a face rejection can
	// switch without another debit. Legacy unguarded callers keep their route.
	if requiredCapability == "" && c != nil && VideoSubmissionFromContext(c) != nil {
		if ch, err := SelectSeedanceCostChannel(c, group, requestedModel, excludedChannelIds, false); ch != nil || err != nil {
			return ch, err
		}
	}
	selectionModel := requestedModel
	if strings.HasSuffix(requestedModel, ratio_setting.CompactModelSuffix) {
		hasExactAbility, err := model.HasConfiguredAbility(group, requestedModel)
		if err != nil {
			return nil, err
		}
		if !hasExactAbility {
			baseModel := strings.TrimSuffix(requestedModel, ratio_setting.CompactModelSuffix)
			if baseModel != "" {
				selectionModel = baseModel
			}
		}
	}

	localExcluded := append([]int(nil), excludedChannelIds...)
	for {
		channel, err := model.GetRandomSatisfiedChannel(group, selectionModel, retry, localExcluded)
		if err != nil || channel == nil || (ChannelAllowsCaller(c, channel) && ChannelSupportsCapability(channel, requiredCapability) &&
			ratio_setting.WorkBuddyRouteAllowsChannel(group, selectionModel, channel.GetGroups()) && VideoChannelAllowsRequest(c, group, selectionModel, channel) &&
			ChannelFitsCursorNativeRequest(c, channel) && ImageChannelAllowsRequest(c, selectionModel, channel) && ImageChannelAvailable(c, channel.Id, requestedModel)) {
			return channel, err
		}
		localExcluded = append(localExcluded, channel.Id)
	}
}

type RetryParam struct {
	Ctx                *gin.Context
	TokenGroup         string
	ModelName          string
	RequiredCapability string
	Retry              *int
	resetNextTry       bool
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

// ExcludeChannelForRequest marks a channel as already-failed for the lifetime
// of this single request. Subsequent calls to CacheGetRandomSatisfiedChannel
// from the same gin context will skip the channel during selection.
//
// Why this exists: processChannelError schedules persistent cooldown via
// gopool.Go, so the channel cache is NOT yet updated when the next retry
// iteration calls getChannel. Without an in-process exclusion the same dead
// upstream (e.g. xueding #9) gets re-picked 5 times in 125s, blowing past
// Cloudflare's 100s proxy_read_timeout and triggering a 524 page for the
// user. This exclusion is per-request and does NOT touch DB or cache state,
// so it respects admin AutoBan=false channels exactly.
func ExcludeChannelForRequest(c *gin.Context, channelId int) {
	if c == nil {
		return
	}
	existing := GetExcludedChannelsForRequest(c)
	for _, id := range existing {
		if id == channelId {
			return
		}
	}
	common.SetContextKey(c, constant.ContextKeyRetryExcludedChannelIds, append(existing, channelId))
}

// UnexcludeChannelForRequest removes channelId from the per-request exclusion
// set so a bounded single-channel transient retry can re-select it through the
// standard channel selection path (still respecting DB/cache status & cooldown).
func UnexcludeChannelForRequest(c *gin.Context, channelId int) {
	if c == nil || channelId <= 0 {
		return
	}
	existing := GetExcludedChannelsForRequest(c)
	if len(existing) == 0 {
		return
	}
	kept := make([]int, 0, len(existing))
	for _, id := range existing {
		if id != channelId {
			kept = append(kept, id)
		}
	}
	common.SetContextKey(c, constant.ContextKeyRetryExcludedChannelIds, kept)
}

// GetExcludedChannelsForRequest returns the per-request exclusion list, or
// nil if none have been recorded. Safe to call when no exclusions exist.
func GetExcludedChannelsForRequest(c *gin.Context) []int {
	if c == nil {
		return nil
	}
	v, ok := common.GetContextKey(c, constant.ContextKeyRetryExcludedChannelIds)
	if !ok {
		return nil
	}
	ids, _ := v.([]int)
	return ids
}

// CacheGetRandomSatisfiedChannel tries to get a random channel that satisfies the requirements.
// 尝试获取一个满足要求的随机渠道。
//
// For "auto" tokenGroup with cross-group Retry enabled:
// 对于启用了跨分组重试的 "auto" tokenGroup：
//
//   - Each group will exhaust all its priorities before moving to the next group.
//     每个分组会用完所有优先级后才会切换到下一个分组。
//
//   - Uses ContextKeyAutoGroupIndex to track current group index.
//     使用 ContextKeyAutoGroupIndex 跟踪当前分组索引。
//
//   - Uses ContextKeyAutoGroupRetryIndex to track the global Retry count when current group started.
//     使用 ContextKeyAutoGroupRetryIndex 跟踪当前分组开始时的全局重试次数。
//
//   - priorityRetry = Retry - startRetryIndex, represents the priority level within current group.
//     priorityRetry = Retry - startRetryIndex，表示当前分组内的优先级级别。
//
//   - When GetRandomSatisfiedChannel returns nil (priorities exhausted), moves to next group.
//     当 GetRandomSatisfiedChannel 返回 nil（优先级用完）时，切换到下一个分组。
//
// Example flow (2 groups, each with 2 priorities, RetryTimes=3):
// 示例流程（2个分组，每个有2个优先级，RetryTimes=3）：
//
//	Retry=0: GroupA, priority0 (startRetryIndex=0, priorityRetry=0)
//	         分组A, 优先级0
//
//	Retry=1: GroupA, priority1 (startRetryIndex=0, priorityRetry=1)
//	         分组A, 优先级1
//
//	Retry=2: GroupA exhausted → GroupB, priority0 (startRetryIndex=2, priorityRetry=0)
//	         分组A用完 → 分组B, 优先级0
//
//	Retry=3: GroupB, priority1 (startRetryIndex=2, priorityRetry=1)
//	         分组B, 优先级1
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)
	selectionRetry := channelAffinityAdjustedSelectionRetry(param.Ctx, param.GetRetry())
	requiredCapability := param.RequiredCapability
	if requiredCapability == "" {
		requiredCapability = GetRequiredChannelCapability(param.Ctx)
	}

	if param.TokenGroup == "auto" {
		if len(setting.GetAutoGroups()) == 0 {
			return nil, selectGroup, errors.New("auto groups is not enabled")
		}
		autoGroups := GetUserAutoGroup(userGroup)

		// startGroupIndex: the group index to start searching from
		// startGroupIndex: 开始搜索的分组索引
		startGroupIndex := 0
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

		if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
			if idx, ok := lastGroupIndex.(int); ok {
				startGroupIndex = idx
			}
		}

		for i := startGroupIndex; i < len(autoGroups); i++ {
			autoGroup := autoGroups[i]
			// Calculate priorityRetry for current group
			// 计算当前分组的 priorityRetry
			priorityRetry := selectionRetry
			// If moved to a new group, reset priorityRetry and update startRetryIndex
			// 如果切换到新分组，重置 priorityRetry 并更新 startRetryIndex
			if i > startGroupIndex {
				priorityRetry = 0
			}
			logger.LogDebug(param.Ctx, "Auto selecting group: %s, priorityRetry: %d", autoGroup, priorityRetry)

			channel, _ = getRandomSatisfiedChannelWithCompactFallback(param.Ctx, autoGroup, param.ModelName, priorityRetry, GetExcludedChannelsForRequest(param.Ctx), requiredCapability)
			if channel == nil {
				// Current group has no available channel for this model, try next group
				// 当前分组没有该模型的可用渠道，尝试下一个分组
				logger.LogDebug(param.Ctx, "No available channel in group %s for model %s at priorityRetry %d, trying next group", autoGroup, param.ModelName, priorityRetry)
				// 重置状态以尝试下一个分组
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				continue
			}
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
			selectGroup = autoGroup
			logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)

			// Prepare state for next retry
			// 为下一次重试准备状态
			if crossGroupRetry && priorityRetry >= common.RetryTimes {
				// Current group has exhausted all retries, prepare to switch to next group
				// This request still uses current group, but next retry will use next group
				// 当前分组已用完所有重试次数，准备切换到下一个分组
				// 本次请求仍使用当前分组，但下次重试将使用下一个分组
				logger.LogDebug(param.Ctx, "Current group %s retries exhausted (priorityRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", autoGroup, priorityRetry, common.RetryTimes)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				param.ResetRetryNextTry()
			} else {
				// Stay in current group, save current state
				// 保持在当前分组，保存当前状态
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
			}
			break
		}
	} else {
		channel, err = getRandomSatisfiedChannelWithCompactFallback(param.Ctx, param.TokenGroup, param.ModelName, selectionRetry, GetExcludedChannelsForRequest(param.Ctx), requiredCapability)
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	return channel, selectGroup, nil
}
