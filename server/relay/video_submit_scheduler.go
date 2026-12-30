package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	VideoSubmitPriorityHigh   = "high"
	VideoSubmitPriorityNormal = "normal"
	VideoSubmitPriorityLow    = "low"

	// DefaultSelfHostedDispatchMaxInflight bounds how many upstream tasks a
	// self-hosted FAL gateway channel admits concurrently before excess
	// low-priority VideoSubmitPlan entries stay parked in Postgres (no 429).
	DefaultSelfHostedDispatchMaxInflight = 6

	// SelfHostedRealtimeHeadroom lets external API real-time H3 requests enter
	// ahead of the low-priority batch watermark while leaving the remainder of
	// the GPU gateway's 20-slot real-time queue exclusively for desktop/web.
	SelfHostedRealtimeHeadroom = 4

	maxSelfHosted429Requeues = 12
)

func parseRetryAfterSeconds(raw string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || secs <= 0 {
		return 0
	}
	if secs > 120 {
		secs = 120
	}
	return time.Duration(secs) * time.Second
}

func selfHosted429RequeueBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := 5 * time.Second * time.Duration(1<<min(attempt-1, 4))
	if delay > 60*time.Second {
		return 60 * time.Second
	}
	return delay
}

type submitDispatchBucket struct {
	channelID int
	tier      int
}

type classifiedSubmitPlan struct {
	model.VideoSubmitPlanSummary
	priority string
	tier     int
}

func submitPriorityTier(priority string) int {
	switch normalizeSubmitPriority(priority) {
	case VideoSubmitPriorityHigh:
		return 0
	case VideoSubmitPriorityLow:
		return 2
	default:
		return 1
	}
}

func normalizeSubmitPriority(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VideoSubmitPriorityHigh, "realtime":
		return VideoSubmitPriorityHigh
	case VideoSubmitPriorityLow, "batch":
		return VideoSubmitPriorityLow
	default:
		return VideoSubmitPriorityNormal
	}
}

// extractRequestedSubmitPriority only honors explicit client downgrades
// ("low" / "batch"); callers cannot self-elevate to "high".
func extractRequestedSubmitPriority(headerVal string, payload []byte) string {
	if isLowPriorityHint(headerVal) {
		return VideoSubmitPriorityLow
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var probe struct {
			Priority string `json:"priority"`
		}
		if err := json.Unmarshal(trimmed, &probe); err == nil && isLowPriorityHint(probe.Priority) {
			return VideoSubmitPriorityLow
		}
	}
	return ""
}

func isLowPriorityHint(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VideoSubmitPriorityLow, "batch":
		return true
	default:
		return false
	}
}

// IsSelfHostedFalModel delegates to ratio_setting so relay and fal adapters
// share one canonical definition.
func IsSelfHostedFalModel(id string) bool {
	return ratio_setting.IsSelfHostedFalModel(id)
}

// IsSelfHostedBatchToolModel delegates to ratio_setting so relay and model
// queue slicing share one canonical definition.
func IsSelfHostedBatchToolModel(id string) bool {
	return ratio_setting.IsSelfHostedBatchToolModel(id)
}

func channelServesSelfHostedFalModel(ch *model.Channel) bool {
	if ch == nil {
		return false
	}
	for _, m := range ch.GetModels() {
		if IsSelfHostedFalModel(m) {
			return true
		}
	}
	return false
}

// IsSelfHostedFalChannel identifies FAL-protocol channels pointing at BeefTV's
// own GPU gateway (never official fal.ai/fal.run or unrelated proxies).
func IsSelfHostedFalChannel(ch *model.Channel) bool {
	if ch == nil || ch.Type != constant.ChannelTypeFal {
		return false
	}
	if ratio_setting.ValidateSelfHostedFalBaseURL(ch.GetBaseURL()) != nil {
		return false
	}
	return channelServesSelfHostedFalModel(ch)
}

// IsSelfHostedUtilityChannel identifies OpenAI-protocol channels pointing at
// BeefTV's own GPU utility gateway (e.g. qwen3-tts-beeftv, birefnet-beeftv).
func IsSelfHostedUtilityChannel(ch *model.Channel) bool {
	if ch == nil || ch.Type != constant.ChannelTypeOpenAI {
		return false
	}
	if service.ValidateSelfHostedOpenAIBaseURL(ch.GetBaseURL()) != nil {
		return false
	}
	for _, m := range ch.GetModels() {
		if service.IsSelfHostedUtilityOpenAIModel(m) {
			return true
		}
	}
	return false
}

// IsSelfHostedGatewayChannel reports whether ch targets any BeefTV self-hosted
// GPU gateway (FAL video/upscale/depth or OpenAI utility TTS/matting).
func IsSelfHostedGatewayChannel(ch *model.Channel) bool {
	return IsSelfHostedFalChannel(ch) || IsSelfHostedUtilityChannel(ch)
}

// ResolveVideoDispatchMaxInflight determines the upstream in-flight watermark
// for deferred dispatch on ch:
//  1. VIDEO_DISPATCH_CHANNEL_LIMITS[<id>] (0 explicitly uncaps)
//  2. ch.Setting.VideoDispatchMaxInflight (when > 0)
//  3. DefaultSelfHostedDispatchMaxInflight (6) for self-hosted gateway channels
//  4. 0 (uncapped) otherwise
func ResolveVideoDispatchMaxInflight(ch *model.Channel) (int, error) {
	var envLimits map[string]int
	if err := common.UnmarshalJsonStr(common.GetEnvOrDefaultString("VIDEO_DISPATCH_CHANNEL_LIMITS", "{}"), &envLimits); err != nil {
		return 0, fmt.Errorf("invalid VIDEO_DISPATCH_CHANNEL_LIMITS")
	}
	if ch != nil && ch.Id > 0 {
		if configured, ok := envLimits[fmt.Sprint(ch.Id)]; ok {
			if configured < 0 {
				return 0, fmt.Errorf("invalid video dispatch limit for channel %d", ch.Id)
			}
			return configured, nil
		}
		if settingLimit := ch.GetSetting().VideoDispatchMaxInflight; settingLimit > 0 {
			return settingLimit, nil
		}
	}
	if IsSelfHostedGatewayChannel(ch) {
		return DefaultSelfHostedDispatchMaxInflight, nil
	}
	return 0, nil
}

// ClassifyVideoSubmitPriority computes the scheduling and gateway priority:
// desktop/web first-party ("high") > external real-time H3 ("normal") >
// external batch tool models ("low"). Explicit client hints can only downgrade
// to "low", never self-upgrade to "high".
func ClassifyVideoSubmitPriority(tokenID int, modelName, upstreamModelName, requestedPriority string) string {
	return classifyVideoSubmitPriorityWithLookup(tokenID, modelName, upstreamModelName, requestedPriority, service.IsExternalAPIKeyTokenID)
}

func classifyVideoSubmitPriorityWithLookup(
	tokenID int,
	modelName, upstreamModelName, requestedPriority string,
	isExternal func(int) bool,
) string {
	if isLowPriorityHint(requestedPriority) {
		return VideoSubmitPriorityLow
	}
	if !isExternal(tokenID) {
		return VideoSubmitPriorityHigh
	}
	if IsSelfHostedBatchToolModel(modelName) || IsSelfHostedBatchToolModel(upstreamModelName) {
		return VideoSubmitPriorityLow
	}
	return VideoSubmitPriorityNormal
}

// canDispatchForWatermark enforces tiered upstream concurrency headroom:
// first-party real-time ("high") always bypasses the reservoir cap; external
// real-time ("normal") gets extra headroom above the low-priority cap; "low"
// batch work waits once the channel reaches maxInflight.
func canDispatchForWatermark(priority string, inflight, maxInflight int) bool {
	if maxInflight <= 0 {
		return true
	}
	switch normalizeSubmitPriority(priority) {
	case VideoSubmitPriorityHigh:
		return true
	case VideoSubmitPriorityNormal:
		return inflight < maxInflight+SelfHostedRealtimeHeadroom
	default:
		return inflight < maxInflight
	}
}

// orderVideoSubmitPlans sorts pending plans by strict priority tier
// (high -> normal -> low) and applies rotating per-(channel, tier) user
// Round-Robin so one customer's large batch never starves others.
func orderVideoSubmitPlans(plans []classifiedSubmitPlan, lastUser map[submitDispatchBucket]int) []classifiedSubmitPlan {
	if len(plans) <= 1 {
		return plans
	}
	byTier := [3]map[int][]classifiedSubmitPlan{
		{},
		{},
		{},
	}
	for _, p := range plans {
		t := p.tier
		if t < 0 || t > 2 {
			t = 1
		}
		byTier[t][p.ChannelID] = append(byTier[t][p.ChannelID], p)
	}
	out := make([]classifiedSubmitPlan, 0, len(plans))
	for tier := 0; tier < 3; tier++ {
		if len(byTier[tier]) == 0 {
			continue
		}
		channelIDs := make([]int, 0, len(byTier[tier]))
		for cid := range byTier[tier] {
			channelIDs = append(channelIDs, cid)
		}
		sort.Ints(channelIDs)
		for _, cid := range channelIDs {
			bucket := submitDispatchBucket{channelID: cid, tier: tier}
			out = append(out, interleaveUsersRoundRobin(byTier[tier][cid], lastUser[bucket])...)
		}
	}
	return out
}

func interleaveUsersRoundRobin(items []classifiedSubmitPlan, lastUserID int) []classifiedSubmitPlan {
	if len(items) <= 1 {
		return items
	}
	perUser := make(map[int][]classifiedSubmitPlan)
	for _, item := range items {
		perUser[item.UserID] = append(perUser[item.UserID], item)
	}
	users := make([]int, 0, len(perUser))
	for uid := range perUser {
		slice := perUser[uid]
		sort.Slice(slice, func(i, j int) bool {
			if slice[i].CreatedAt != slice[j].CreatedAt {
				return slice[i].CreatedAt < slice[j].CreatedAt
			}
			return slice[i].TaskID < slice[j].TaskID
		})
		perUser[uid] = slice
		users = append(users, uid)
	}
	sort.Ints(users)
	if len(users) > 1 && lastUserID > 0 {
		start := 0
		for i, uid := range users {
			if uid > lastUserID {
				start = i
				break
			}
		}
		if start > 0 {
			users = append(append([]int(nil), users[start:]...), users[:start]...)
		}
	}
	out := make([]classifiedSubmitPlan, 0, len(items))
	for round := 0; len(out) < len(items); round++ {
		progressed := false
		for _, uid := range users {
			slice := perUser[uid]
			if round < len(slice) {
				out = append(out, slice[round])
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	return out
}
