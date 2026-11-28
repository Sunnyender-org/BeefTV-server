package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/fal"
	"github.com/QuantumNous/new-api/relay/channel/task/mps"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type upscaleSupportedModel struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	MediaType      string `json:"media_type"`
	Mode           string `json:"mode,omitempty"`
	BillingMode    string `json:"billing_mode,omitempty"`
	BillingSummary string `json:"billing_summary,omitempty"`
	Endpoint       string `json:"endpoint,omitempty"`
	ProviderModel  string `json:"provider_model,omitempty"`
}

func FalUpscaleCapabilities(c *gin.Context) {
	supported := discoverSupportedUpscaleModels(c)
	billing := "fal_invoice_cny"
	hasFal, hasMPS := false, false
	var mpsModels []string
	for _, item := range supported {
		if item.BillingMode == "mps_video_seconds" {
			hasMPS = true
			mpsModels = append(mpsModels, item.ID)
		} else {
			hasFal = true
		}
	}
	if hasMPS && !hasFal {
		billing = "mps_video_seconds"
	} else if hasMPS && hasFal {
		billing = "mixed_cny"
	}
	maxVideoBytes := service.MediaToolVideoMaxBytes
	if hasMPS {
		maxVideoBytes = mpsMaxVideoBytesForContext(c, mpsModels...)
	}
	c.JSON(http.StatusOK, gin.H{
		"supported_models":     supported,
		"upscale_factor":       gin.H{"min": 1, "max": 4, "default": 2},
		"max_video_seconds":    int(service.FalUpscaleMaxVideoSeconds),
		"max_video_bytes":      maxVideoBytes,
		"image_input_formats":  []string{"jpeg", "png", "webp"},
		"image_output_formats": []string{"png", "jpeg"},
		"video_input_formats":  []string{"mp4", "mov"},
		"video_output_format":  "mp4/h264",
		"frame_interpolation":  false,
		"billing":              billing,
	})
}

func defaultSupportedUpscaleModels() []upscaleSupportedModel {
	raw := ratio_setting.FalUpscaleModels()
	out := make([]upscaleSupportedModel, 0, len(raw))
	for _, spec := range raw {
		mode := ""
		if idx := strings.LastIndex(spec.Endpoint, "/"); idx >= 0 {
			mode = spec.Endpoint[idx+1:]
		}
		out = append(out, upscaleSupportedModel{
			ID:             spec.ID,
			Label:          spec.Label,
			MediaType:      spec.MediaType,
			Mode:           mode,
			BillingMode:    "fal_invoice_cny",
			BillingSummary: "账单核对完成后按实际费用结算，多扣的退回",
			Endpoint:       spec.Endpoint,
			ProviderModel:  spec.ProviderModel,
		})
	}
	return out
}

func EstimateFalUpscale(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	taskcommon.SetEstimateOnly(c)

	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "invalid_request", "message": "Invalid upscale request."}})
		return
	}
	info.InitChannelMeta(c)

	if _, isMPS := ratio_setting.MPSUpscaleForModel(info.OriginModelName); isMPS {
		c.Set("platform", string(constant.TaskPlatformMPSUpscale))
		adapter := &mps.TaskAdaptor{}
		adapter.Init(info)
		if taskErr := adapter.ValidateRequestAndSetAction(c, info); taskErr != nil {
			respondTaskError(c, taskErr)
			return
		}
		reserve := adapter.EstimateBilling(c, info)["billable_units"]
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, gin.H{
			"model":                info.OriginModelName,
			"currency":             "CNY",
			"reservation":          reserve,
			"billing_mode":         service.MPSVideoBillingMode,
			"final_price":          "actual_output_seconds / 60 * official_rate_cny_per_minute * markup",
			"generation_submitted": false,
		})
		return
	}

	c.Set("platform", string(constant.TaskPlatformFalUpscale))
	adapter := &fal.UpscaleAdaptor{}
	adapter.Init(info)
	if taskErr := adapter.ValidateRequestAndSetAction(c, info); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}
	reserve := adapter.EstimateBilling(c, info)["billable_units"]
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{
		"model":                info.OriginModelName,
		"currency":             "CNY",
		"reservation":          reserve,
		"billing_mode":         "fal_invoice_cny",
		"final_price":          fmt.Sprintf("supplier_invoice_usd * frozen_usd_cny * %g", ratio_setting.FalUpscaleMarkup),
		"generation_submitted": false,
	})
}

func ownedFalUpscaleTask(c *gin.Context) *model.Task {
	task, exists, err := model.GetByTaskIdAndToken(c.GetInt("id"), common.GetContextKeyInt(c, constant.ContextKeyTokenId), c.Param("task_id"))
	limited, allow := service.TokenModelAllowlist(c)
	if err != nil || !exists || !constant.IsMediaUpscalePlatform(task.Platform) || task.ResultHidden() || !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) || limited && !allow[task.Properties.OriginModelName] {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "task_not_found", "message": "Upscale task not found."}})
		return nil
	}
	c.Header("Cache-Control", "private, no-store")
	return task
}

func GetFalUpscaleTask(c *gin.Context) {
	if task := ownedFalUpscaleTask(c); task != nil {
		c.JSON(http.StatusOK, service.MediaUpscaleReceipt(c.Request.Context(), task))
	}
}

func RecoverFalUpscaleTask(c *gin.Context) {
	task := ownedFalUpscaleTask(c)
	if task == nil {
		return
	}
	if task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure && task.GetUpstreamTaskID() != "" && task.Status != model.TaskStatusReconciling && task.Status != model.TaskStatusSubmitting {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		err := service.UpdateVideoTasks(ctx, task.Platform, map[int][]string{task.ChannelId: {task.GetUpstreamTaskID()}}, map[string]*model.Task{task.GetUpstreamTaskID(): task})
		cancel()
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "upscale_query_unavailable", "message": "The original task is retained. Query it again; do not submit a new operation."}, "task_id": task.TaskID})
			return
		}
		task = ownedFalUpscaleTask(c)
		if task == nil {
			return
		}
	}
	if task.Status == model.TaskStatusSuccess {
		var recoverErr error
		if task.Platform == constant.TaskPlatformMPSUpscale {
			recoverErr = service.RecoverMPSDelivery(c.Request.Context(), task)
		} else {
			recoverErr = service.RecoverFalUpscaleDelivery(c.Request.Context(), task)
		}
		if recoverErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "upscale_delivery_unavailable", "message": "The original task is retained. Its saved result is not currently available; do not submit a new operation."}, "task_id": task.TaskID})
			return
		}
	}
	c.JSON(http.StatusOK, service.MediaUpscaleReceipt(c.Request.Context(), task))
}

func CancelFalUpscaleTask(c *gin.Context) {
	task := ownedFalUpscaleTask(c)
	if task == nil {
		return
	}
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure || task.Status == model.TaskStatusSubmitting || task.Status == model.TaskStatusReconciling || task.GetUpstreamTaskID() == "" {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "upscale_not_cancellable", "message": "This task cannot currently be cancelled. Query its original status."}})
		return
	}
	ch, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	key := task.PrivateData.Key
	if key == "" {
		if ch.ChannelInfo.IsMultiKey {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		key = ch.Key
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	if task.Platform == constant.TaskPlatformMPSUpscale {
		if ch.Type != constant.ChannelTypeTencent {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		if err := mps.CancelTask(ctx, ch.GetBaseURL(), key, task.GetUpstreamTaskID(), ch.GetSetting().Proxy); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "upscale_cancel_unknown", "message": "Cancellation could not be confirmed. Keep querying the original task."}})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"task_id": task.TaskID, "cancellation_requested": true, "refunded": false})
		return
	}
	if ch.Type != constant.ChannelTypeFal {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if err := fal.CancelUpscale(ctx, ch.GetBaseURL(), key, task.GetUpstreamTaskID(), ch.GetSetting().Proxy); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "upscale_cancel_unknown", "message": "Cancellation could not be confirmed. Keep querying the original task."}})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"task_id": task.TaskID, "cancellation_requested": true, "refunded": false})
}

func FalUpscaleContent(c *gin.Context) {
	task := ownedFalUpscaleTask(c)
	if task == nil {
		return
	}
	writeFalUpscaleContent(c, task)
}

func writeFalUpscaleContent(c *gin.Context, task *model.Task) {
	c.Header("Cache-Control", "private, no-store")
	if task.Status != model.TaskStatusSuccess {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "upscale_not_ready", "message": "The upscale result is not ready."}})
		return
	}
	var (
		targetURL string
		err       error
	)
	if task.Platform == constant.TaskPlatformMPSUpscale {
		if task.PrivateData.VideoDeliveryState == "" && task.PrivateData.MediaProtocol != constant.ManagedMediaProtocolV1 {
			if err := service.StreamMPSStagingContent(c.Request.Context(), c.Writer, c.Request, task); err != nil {
				if errors.Is(err, service.ErrMPSResultTooLargeRefundPending) {
					c.Header("Retry-After", "5")
					c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "refund_pending", "message": model.MPSDeliveryRefundPendingReason("result_too_large")}})
					return
				}
				if errors.Is(err, service.ErrMPSResultTooLarge) {
					c.JSON(http.StatusUnprocessableEntity, gin.H{"error": gin.H{"code": "result_too_large", "message": model.MPSDeliveryRefundReason("result_too_large")}})
					return
				}
				c.Header("Retry-After", "5")
				c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "upscale_delivery_pending", "message": "The original result is being saved. Query this task again."}})
			}
			return
		}
		targetURL, err = service.MPSVideoResultURL(c.Request.Context(), task)
	} else {
		targetURL, err = service.FalUpscaleResultURL(c.Request.Context(), task)
	}
	if err != nil {
		c.Header("Retry-After", "5")
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "upscale_delivery_pending", "message": "The original result is being saved. Query this task again."}})
		return
	}
	c.Redirect(http.StatusTemporaryRedirect, targetURL)
}
