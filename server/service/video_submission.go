package service

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const VideoSubmissionContextKey = "video_submission"
const VideoSubmissionUnknownKey = "video_submission_unknown"
const VideoSubmissionSentKey = "video_submission_sent"

// ExternalAPIActiveConcurrencyCountFn returns the active external-API-key sync/
// managed-image concurrency leases held by userID (wired by middleware).
var ExternalAPIActiveConcurrencyCountFn func(ctx context.Context, userID int) int

// ExternalAPIModelActiveConcurrencyCountFn returns the active isolated
// per-(user, model) external concurrency leases held by userID (wired by middleware).
var ExternalAPIModelActiveConcurrencyCountFn func(ctx context.Context, userID int, scopeModel string) int

func VideoSubmissionFromContext(c *gin.Context) *model.VideoSubmission {
	v, ok := c.Get(VideoSubmissionContextKey)
	if !ok {
		return nil
	}
	row, _ := v.(*model.VideoSubmission)
	return row
}

// Zero means no newly imposed product limit. Per-channel overrides let each
// supplier's confirmed quota differ without raising every channel together.
// count is how many generation slots this request claims: a batch reserves one
// slot per video, so `in flight + count <= limit` is checked, never a threshold
// multiplied by the request count.
func AdmitVideoRequest(c *gin.Context, channelID int, count int) error {
	return AdmitVideoRequestForModel(c, channelID, count, "")
}

// AdmitVideoRequestForModel reserves count video generation slots using resolvedModel
// (when supplied by RelayTaskSubmit after ResolveOriginTask) as the single source
// of truth for remix/draft/standard per-model concurrency bucketing.
func AdmitVideoRequestForModel(c *gin.Context, channelID int, count int, resolvedModel string) error {
	row := VideoSubmissionFromContext(c)
	if row == nil {
		return nil
	}
	if count < 1 {
		count = 1
	}
	cfg := common.GetRelayIngressLimitConfig()
	userLimit := max(0, cfg.VideoInflightPerUserLimit)
	modelName := resolvedModel
	if modelName == "" {
		modelName = c.GetString("original_model")
	}
	if modelName == "" {
		modelName = c.GetString("model")
	}
	if modelName == "" {
		modelName = row.ModelName
	}
	scope := model.ExternalVideoConcurrencyScope{
		SubmissionModel: CanonicalExternalAPIModelKey(modelName),
	}
	extLimit := 0
	extOtherInflight := 0
	if IsExternalAPIKeyContext(c) {
		concRes := ResolveExternalAPIMaxConcurrent(c, row.UserID, modelName)
		extLimit = concRes.Limit
		if concRes.Isolated && concRes.ScopeModel != "" {
			scope.IsolatedModel = concRes.ScopeModel
			if extLimit > 0 && ExternalAPIModelActiveConcurrencyCountFn != nil {
				extOtherInflight = max(0, ExternalAPIModelActiveConcurrencyCountFn(c.Request.Context(), row.UserID, concRes.ScopeModel))
			}
		} else {
			scope.ExcludedModels = IsolatedExternalAPIConcurrencyModels(c, row.UserID)
			if extLimit > 0 && ExternalAPIActiveConcurrencyCountFn != nil {
				// Video-admitted paths do not hold an ext sync/image lease, so this count
				// reflects only other active external sync/managed-image executions.
				extOtherInflight = max(0, ExternalAPIActiveConcurrencyCountFn(c.Request.Context(), row.UserID))
			}
		}
	}
	channelLimit, err := VideoChannelInflightLimit(channelID)
	if err != nil {
		return err
	}
	return model.AdmitVideoBatchSubmissionWithExternalScope(
		c.Request.Context(),
		row,
		channelID,
		count,
		userLimit,
		channelLimit,
		max(0, cfg.VideoInflightGlobalLimit),
		extLimit,
		extOtherInflight,
		scope,
	)
}

// VideoChannelEffectiveInflightLimit returns the single-source effective
// inflight video concurrency limit for channel:
//  1. Per-channel env override VIDEO_INFLIGHT_CHANNEL_LIMITS[<id>] (including 0 to uncap)
//  2. Channel setting video_max_concurrent (when > 0)
//  3. Global env VIDEO_INFLIGHT_PER_CHANNEL
func VideoChannelEffectiveInflightLimit(channel *model.Channel) (int, error) {
	channelLimit := max(0, common.GetEnvOrDefault("VIDEO_INFLIGHT_PER_CHANNEL", 0))
	var limits map[string]int
	if err := common.UnmarshalJsonStr(common.GetEnvOrDefaultString("VIDEO_INFLIGHT_CHANNEL_LIMITS", "{}"), &limits); err != nil {
		return 0, fmt.Errorf("invalid video channel limits")
	}
	if channel != nil && channel.Id > 0 {
		if configured, ok := limits[fmt.Sprint(channel.Id)]; ok {
			if configured < 0 {
				return 0, fmt.Errorf("invalid video channel limit")
			}
			return configured, nil
		}
		if settingLimit := channel.GetSetting().VideoMaxConcurrent; settingLimit > 0 {
			return settingLimit, nil
		}
	}
	return channelLimit, nil
}

func VideoChannelInflightLimit(channelID int) (int, error) {
	var ch *model.Channel
	if channelID > 0 {
		if common.MemoryCacheEnabled || model.DB != nil {
			if loaded, err := model.CacheGetChannel(channelID); err == nil && loaded != nil {
				ch = loaded
			}
		}
		if ch == nil {
			ch = &model.Channel{Id: channelID}
		}
	}
	return VideoChannelEffectiveInflightLimit(ch)
}

// videoChannelHasConcurrencyHeadroom checks the single-source effective cap
// before channel selection: if channel is already saturated for this request's
// slot count AND another eligible, non-saturated channel is available in the
// same routing group, return false so the distributor spills over seamlessly.
// Pinned specific_channel_id requests and lone-channel groups return true so
// serialized admission enforcement returns a clear 429 Retry-After instead of 404/503.
func videoChannelHasConcurrencyHeadroom(c *gin.Context, group, name string, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	if c != nil {
		if _, pinned := c.Get("specific_channel_id"); pinned {
			return true
		}
	}
	if model.DB == nil {
		return true
	}
	maxConc, err := VideoChannelEffectiveInflightLimit(channel)
	if err != nil || maxConc <= 0 {
		return true
	}
	need := requestedVideoSlotsForGate(c)
	ctx := context.Background()
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	inflight, countErr := model.CountChannelInflightVideoSlots(ctx, channel.Id)
	if countErr != nil {
		return true
	}
	if inflight+int64(need) <= int64(maxConc) {
		return true
	}
	return !HasAlternativeActiveVideoRoute(c, group, name, channel.Id, need)
}

func requestedVideoSlotsForGate(c *gin.Context) int {
	if c == nil || c.Request == nil {
		return 1
	}
	if !c.GetBool(string(constant.ContextKeyVideoBatchEntry)) {
		return 1
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil || raw == nil {
		return 1
	}
	count, err := relaycommon.RequestedVideoCount(raw)
	if err != nil || count < 1 {
		return 1
	}
	return count
}
