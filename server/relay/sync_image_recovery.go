package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/ali"
	"github.com/QuantumNous/new-api/relay/channel/klingv4"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const maxKlingImageRateLimitFailovers = 4

type durableImageRecoverable interface {
	ImageRecoveryConfig(*relaycommon.RelayInfo) (model.ImageRecovery, error)
	NormalizeRecoveryResult(*gin.Context, *http.Response, *relaycommon.RelayInfo) (*http.Response, bool, *types.NewAPIError)
}

func ResumeSyncImage(ctx context.Context, task *model.Task, ch *model.Channel) ([]byte, *types.NewAPIError, error) {
	if ch != nil && ch.Type == constant.ChannelTypeKlingV4 {
		return klingv4.QueryKlingV4ImageTask(ctx, task, ch)
	}
	if ch != nil && ch.Type == constant.ChannelTypeAli {
		return ali.QueryAliAsyncImageTask(ctx, task, ch)
	}
	return tencent.QueryVODImageTask(ctx, task, ch)
}

func durableSyncImage(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, requestBody io.Reader) *types.NewAPIError {
	recoverable, ok := adaptor.(durableImageRecoverable)
	if !ok {
		return types.NewErrorWithStatusCode(errors.New("image recovery unavailable"), types.ErrorCodeDoRequestFailed, 503, types.ErrOptionWithSkipRetry())
	}
	config, err := recoverable.ImageRecoveryConfig(info)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, 400, types.ErrOptionWithSkipRetry())
	}
	var replayPayload []byte
	if info.ChannelType == constant.ChannelTypeKlingV4 && requestBody != nil {
		replayPayload, err = io.ReadAll(requestBody)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		requestBody = bytes.NewReader(replayPayload)
	}
	task, poll, err := service.ReserveSyncImage(c, info, config)
	if err != nil {
		return service.DurableSyncImageReservationError(c, info, err)
	}
	origRequest := c.Request
	ctx, cancel := context.WithTimeout(context.WithoutCancel(origRequest.Context()), 10*time.Minute)
	defer cancel()
	ctx = model.WithVideoPollLease(ctx, poll)
	c.Request = origRequest.WithContext(ctx)
	defer func() { c.Request = origRequest }()
	defer func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer releaseCancel()
		if err := model.ReleaseImagePoll(releaseCtx, poll); err == nil {
			service.NotifyVideoPollWakeup()
		}
	}()
	// Existing adapter validates the final wire contract, submits once, and waits.
	responseValue, requestErr := adaptor.DoRequest(c, info, requestBody)
	if requestErr != nil {
		var safe *service.OnlineExperienceSafeChannelRetryError
		if errors.As(requestErr, &safe) || (!c.GetBool(service.ImageHeadersWrittenKey) && service.ImageTransportWasNotSent(requestErr)) {
			failure := types.NewErrorWithStatusCode(errors.New("图片未能提交，请稍后重试。"), types.ErrorCodeDoRequestFailed, 503, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
			if err = service.FailSyncImage(ctx, task, failure); err != nil {
				service.WriteDurableImagePending(c, task)
				return nil
			}
		}
	}
	if requestErr == nil {
		response, _ := responseValue.(*http.Response)
		normalized, definitive, apiErr := recoverable.NormalizeRecoveryResult(c, response, info)
		if info.ChannelType == constant.ChannelTypeKlingV4 && !definitive && isRetryableDurableKlingRateLimit(task, apiErr) && len(replayPayload) > 0 {
			normalized, definitive, apiErr = tryKlingImageRateLimitFailover(ctx, c, info, task, adaptor, recoverable, replayPayload, apiErr)
		}
		if apiErr == nil && normalized != nil {
			body, readErr := io.ReadAll(io.LimitReader(normalized.Body, service.MaxImageReceiptBytes+1))
			closeErr := normalized.Body.Close()
			if readErr == nil && closeErr == nil && int64(len(body)) <= service.MaxImageReceiptBytes {
				_ = service.CompleteSyncImage(ctx, task, body)
			}
		} else if apiErr != nil && (definitive || isRetryableDurableKlingRateLimit(task, apiErr)) {
			_ = service.FailSyncImageWithInfo(ctx, task, info, apiErr)
		}
	}
	if reason := c.GetString("sync_image_poll_stop_reason"); reason != "" {
		_ = model.DB.WithContext(ctx).Model(&model.VideoPoll{}).Where("task_id = ? AND lease_id = ?", task.ID, poll.LeaseID).Update("last_error_code", reason).Error
	}
	var persisted model.Task
	if model.DB.WithContext(ctx).First(&persisted, task.ID).Error == nil {
		*task = persisted
	}

	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		_ = service.PublishSyncImageBillingLog(ctx, task)
	}
	if task.Status == model.TaskStatusSuccess {
		body, readErr := service.ReadDurableImageResult(ctx, task, task.PrivateData.ImageRecovery.ResultFormat)
		if readErr == nil {
			if !service.DirectImageMedia(c) {
				if task.PrivateData.DirectImageDelivery && service.IsDirectImageDeliveryBody(body) {
					c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
				} else if pref, prefErr := service.ImageDeliveryPreference(c); prefErr == nil && pref != "" {
					c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
				}
			}
			c.Data(http.StatusOK, "application/json", body)
			return nil
		}
	}
	service.WriteDurableImagePending(c, task)
	return nil
}

type klingImageFailoverTarget struct {
	channel *model.Channel
	key     string
}

func isRetryableDurableKlingRateLimit(task *model.Task, apiErr *types.NewAPIError) bool {
	if task == nil || apiErr == nil {
		return false
	}
	if strings.TrimSpace(task.PrivateData.UpstreamTaskID) != "" {
		return false
	}
	return apiErr.StatusCode == http.StatusTooManyRequests && !types.IsSkipRetryError(apiErr)
}

func tryKlingImageRateLimitFailover(
	ctx context.Context,
	c *gin.Context,
	info *relaycommon.RelayInfo,
	task *model.Task,
	adaptor channel.Adaptor,
	recoverable durableImageRecoverable,
	payload []byte,
	lastErr *types.NewAPIError,
) (*http.Response, bool, *types.NewAPIError) {
	if model.DB == nil || info == nil || task == nil {
		return nil, false, lastErr
	}
	candidates := collectKlingImageFailoverTargets(ctx, c, info)
	if len(candidates) == 0 {
		return nil, false, lastErr
	}
	for i, target := range candidates {
		if i >= maxKlingImageRateLimitFailovers {
			break
		}
		targetBase := strings.TrimRight(strings.TrimSpace(target.channel.GetBaseURL()), "/")
		if targetBase == "" {
			targetBase = constant.ChannelBaseURLs[constant.ChannelTypeKlingV4]
		}
		fp := klingv4.KlingImageCredentialFingerprint(target.key)
		if err := model.ReassignRejectedImageTaskTarget(ctx, task, target.channel.Id, targetBase, fp); err != nil {
			common.SysLog(fmt.Sprintf("kling image failover reassign skipped task=%s err=%v", task.TaskID, err))
			return nil, false, lastErr
		}
		info.ChannelId = target.channel.Id
		info.ApiKey = target.key
		info.ChannelBaseUrl = targetBase
		info.ChannelSetting = target.channel.GetSetting()
		adaptor.Init(info)

		respVal, reqErr := adaptor.DoRequest(c, info, bytes.NewReader(payload))
		if reqErr != nil {
			var safe *service.OnlineExperienceSafeChannelRetryError
			if errors.As(reqErr, &safe) || (!c.GetBool(service.ImageHeadersWrittenKey) && service.ImageTransportWasNotSent(reqErr)) {
				failure := types.NewErrorWithStatusCode(errors.New("图片未能提交，请稍后重试。"), types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
				return nil, true, failure
			}
			// Ambiguous transport/5xx failure on sibling: stop immediately and leave pending.
			return nil, false, nil
		}
		response, _ := respVal.(*http.Response)
		normalized, definitive, apiErr := recoverable.NormalizeRecoveryResult(c, response, info)
		if apiErr == nil && normalized != nil {
			return normalized, false, nil
		}
		if definitive {
			return nil, true, apiErr
		}
		if isRetryableDurableKlingRateLimit(task, apiErr) {
			lastErr = apiErr
			continue
		}
		// Unknown/pending state (e.g., accepted on sibling then poll timed out): stop failover.
		return nil, false, apiErr
	}
	return nil, false, lastErr
}

func collectKlingImageFailoverTargets(ctx context.Context, c *gin.Context, info *relaycommon.RelayInfo) []klingImageFailoverTarget {
	if model.DB == nil || info == nil {
		return nil
	}
	seenFingerprints := map[string]bool{}
	if fp := klingv4.KlingImageCredentialFingerprint(info.ApiKey); fp != "" {
		seenFingerprints[fp] = true
	}
	var targets []klingImageFailoverTarget
	appendChannelKeys := func(ch *model.Channel) {
		if ch == nil || ch.Type != constant.ChannelTypeKlingV4 || ch.Status != common.ChannelStatusEnabled {
			return
		}
		if !service.ChannelAllowsCaller(c, ch) {
			return
		}
		statusList := ch.ChannelInfo.MultiKeyStatusList
		for idx, rawKey := range ch.GetKeys() {
			k := strings.TrimSpace(rawKey)
			if k == "" {
				continue
			}
			if ch.ChannelInfo.IsMultiKey && statusList != nil {
				if st, exists := statusList[idx]; exists && st != common.ChannelStatusEnabled {
					continue
				}
			}
			fp := klingv4.KlingImageCredentialFingerprint(k)
			if fp == "" || seenFingerprints[fp] {
				continue
			}
			seenFingerprints[fp] = true
			targets = append(targets, klingImageFailoverTarget{channel: ch, key: k})
		}
	}
	seenChannels := map[int]bool{}
	if info.ChannelId > 0 {
		seenChannels[info.ChannelId] = true
		initial := &model.Channel{}
		if err := model.DB.WithContext(ctx).First(initial, info.ChannelId).Error; err == nil {
			appendChannelKeys(initial)
		}
	}
	group := strings.TrimSpace(info.UsingGroup)
	if group == "" {
		group = strings.TrimSpace(info.UserGroup)
	}
	if group != "" && info.OriginModelName != "" {
		abilities, err := model.GetEnabledAbilitiesWithChannels(group, info.OriginModelName)
		if err == nil {
			for _, ab := range abilities {
				if ab.ChannelType != constant.ChannelTypeKlingV4 || seenChannels[ab.ChannelId] {
					continue
				}
				seenChannels[ab.ChannelId] = true
				cand := &model.Channel{}
				if err := model.DB.WithContext(ctx).First(cand, ab.ChannelId).Error; err == nil {
					appendChannelKeys(cand)
				}
			}
		}
	}
	return targets
}
