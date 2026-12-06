package relay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func ResumeSyncImage(ctx context.Context, task *model.Task, ch *model.Channel) ([]byte, *types.NewAPIError, error) {
	return tencent.QueryVODImageTask(ctx, task, ch)
}

func durableSyncImage(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, requestBody io.Reader) *types.NewAPIError {
	recoverable, ok := adaptor.(interface {
		ImageRecoveryConfig(*relaycommon.RelayInfo) (model.ImageRecovery, error)
		NormalizeRecoveryResult(*gin.Context, *http.Response, *relaycommon.RelayInfo) (*http.Response, bool, *types.NewAPIError)
	})
	if !ok {
		return types.NewErrorWithStatusCode(errors.New("image recovery unavailable"), types.ErrorCodeDoRequestFailed, 503, types.ErrOptionWithSkipRetry())
	}
	config, err := recoverable.ImageRecoveryConfig(info)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, 400, types.ErrOptionWithSkipRetry())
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
		if errors.As(requestErr, &safe) || service.ImageTransportWasNotSent(requestErr) {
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
		if apiErr == nil {
			body, readErr := io.ReadAll(io.LimitReader(normalized.Body, service.MaxImageReceiptBytes+1))
			closeErr := normalized.Body.Close()
			if readErr == nil && closeErr == nil && int64(len(body)) <= service.MaxImageReceiptBytes {
				_ = service.CompleteSyncImage(ctx, task, body)
			}
		} else if definitive {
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
