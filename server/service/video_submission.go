package service

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const VideoSubmissionContextKey = "video_submission"
const VideoSubmissionUnknownKey = "video_submission_unknown"
const VideoSubmissionSentKey = "video_submission_sent"

// ExternalAPIActiveConcurrencyCountFn returns the active external-API-key sync/
// managed-image concurrency leases held by userID (wired by middleware).
var ExternalAPIActiveConcurrencyCountFn func(ctx context.Context, userID int) int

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
	row := VideoSubmissionFromContext(c)
	if row == nil {
		return nil
	}
	if count < 1 {
		count = 1
	}
	cfg := common.GetRelayIngressLimitConfig()
	userLimit := max(0, cfg.VideoInflightPerUserLimit)
	extLimit := 0
	extOtherInflight := 0
	if IsExternalAPIKeyContext(c) {
		extLimit = operation_setting.GetExternalAPIMaxConcurrentPerUser()
		if extLimit > 0 && ExternalAPIActiveConcurrencyCountFn != nil {
			// Video-admitted paths do not hold an ext sync/image lease, so this count
			// reflects only other active external sync/managed-image executions.
			extOtherInflight = max(0, ExternalAPIActiveConcurrencyCountFn(c.Request.Context(), row.UserID))
		}
	}
	channelLimit, err := VideoChannelInflightLimit(channelID)
	if err != nil {
		return err
	}
	return model.AdmitVideoBatchSubmissionWithExternalLimit(
		c.Request.Context(),
		row,
		channelID,
		count,
		userLimit,
		channelLimit,
		max(0, cfg.VideoInflightGlobalLimit),
		extLimit,
		extOtherInflight,
	)
}

func VideoChannelInflightLimit(channelID int) (int, error) {
	channelLimit := max(0, common.GetEnvOrDefault("VIDEO_INFLIGHT_PER_CHANNEL", 0))
	var limits map[string]int
	if err := common.UnmarshalJsonStr(common.GetEnvOrDefaultString("VIDEO_INFLIGHT_CHANNEL_LIMITS", "{}"), &limits); err != nil {
		return 0, fmt.Errorf("invalid video channel limits")
	}
	if configured, ok := limits[fmt.Sprint(channelID)]; ok {
		if configured < 0 {
			return 0, fmt.Errorf("invalid video channel limit")
		}
		channelLimit = configured
	}
	return channelLimit, nil
}
