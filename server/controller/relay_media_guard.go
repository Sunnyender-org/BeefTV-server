package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func enforceRelayMediaGuard(c *gin.Context, relayInfo *relaycommon.RelayInfo, meta *types.TokenCountMeta) (func(), *types.NewAPIError) {
	cfg := common.GetRelayIngressLimitConfig()
	if !cfg.MediaLimitEnabled {
		return func() {}, nil
	}

	stats := service.InspectRelayMedia(meta)
	decision := service.EvaluateRelayMedia(stats, cfg)
	if decision.RecommendNewConversation {
		c.Header("X-BeefAPI-Context-Warning", "new-conversation-recommended")
		c.Header("X-BeefAPI-Image-Count", strconv.Itoa(stats.ImageCount))
		c.Header("X-BeefAPI-Inline-Media-MB", fmt.Sprintf("%.1f", float64(stats.InlineMediaBytes)/(1<<20)))
	}

	if decision.Reject {
		relayInfo.ClientWantsStream = false
		relayInfo.IsStream = false
		metadata, _ := common.Marshal(map[string]any{
			"image_count":        stats.ImageCount,
			"inline_media_bytes": stats.InlineMediaBytes,
			"recommended_action": "new_conversation",
			"soft_image_limit":   cfg.MediaSoftImages,
			"hard_image_limit":   cfg.MediaHardImages,
			"soft_size_mb":       cfg.MediaSoftSizeMB,
			"hard_size_mb":       cfg.MediaHardSizeMB,
		})
		message := fmt.Sprintf(
			"当前会话包含 %d 张图片，内嵌媒体约 %.1f MB，已超过稳定处理范围。请新建会话，并粘贴必要摘要后继续。本次请求未扣费。",
			stats.ImageCount,
			float64(stats.InlineMediaBytes)/(1<<20),
		)
		return nil, types.NewErrorWithStatusCode(
			errors.New(message),
			types.ErrorCodeContextMediaLimitExceeded,
			http.StatusRequestEntityTooLarge,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
			types.ErrOptionWithMetadata(metadata),
		)
	}

	release, ok := service.TryAcquireRelayMediaBudget(stats, cfg)
	if !ok {
		relayInfo.ClientWantsStream = false
		relayInfo.IsStream = false
		c.Header("Retry-After", "2")
		return nil, types.NewErrorWithStatusCode(
			errors.New("当前正在处理较多图片请求，请稍后重试；如果当前会话包含大量历史图片，建议新建会话"),
			types.ErrorCodeMediaRequestCapacityExceeded,
			http.StatusTooManyRequests,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
	}
	return release, nil
}
