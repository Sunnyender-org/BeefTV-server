package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// Runs before auth only to validate bounded metadata and make the persisted
// attempt reference visible to the existing quota-replay admission exception.
func MediaTaskEnvelope() gin.HandlerFunc {
	return func(c *gin.Context) {
		if service.ValidateImageMediaProtocol(c) != nil {
			mediaTaskIngressError(c, 400, "unsupported_media_protocol", "Unsupported media protocol.")
			return
		}
		// Normalize an omitted protocol header so downstream routing, delivery,
		// and idempotency fingerprints all observe managed-media-v1 uniformly.
		c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
		headerDelivery, err := service.ImageDeliveryPreference(c)
		if err != nil {
			mediaTaskIngressError(c, 400, "invalid_image_delivery", err.Error())
			return
		}
		videoHeaderDelivery, err := service.VideoDeliveryPreference(c)
		if err != nil {
			mediaTaskIngressError(c, 400, "invalid_video_delivery", err.Error())
			return
		}
		kind, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil || kind != "application/json" {
			mediaTaskIngressError(c, 400, "invalid_media_request", "Media tasks require application/json.")
			return
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, service.MaxDirectImageResponseBytes+1))
		if err != nil || int64(len(body)) > service.MaxDirectImageResponseBytes {
			mediaTaskIngressError(c, 400, "invalid_media_request", "Media task control JSON is too large.")
			return
		}
		req, normalized, path, err := service.DecodeMediaTaskRequest(body)
		if err != nil {
			mediaTaskIngressError(c, 400, "invalid_media_request", err.Error())
			return
		}
		switch req.MediaType {
		case "image":
			if videoHeaderDelivery == service.VideoDeliveryPreferenceDirect {
				mediaTaskIngressError(c, 400, "invalid_video_delivery", "Direct video delivery is only supported for video media tasks.")
				return
			}
			optionDelivery := ""
			if rawDelivery, ok := req.Options["delivery"]; ok {
				var parsed string
				if common.Unmarshal(rawDelivery, &parsed) == nil {
					optionDelivery, _ = service.NormalizeImageDeliveryOption(parsed)
				}
			}
			if headerDelivery != "" && optionDelivery != "" && headerDelivery != optionDelivery {
				mediaTaskIngressError(c, 400, "invalid_image_delivery", "X-Beeftv-Image-Delivery header must agree with options.delivery.")
				return
			}
			if optionDelivery != "" && headerDelivery == "" {
				c.Request.Header.Set(service.DirectImageDeliveryHeader, optionDelivery)
			}
		case "video", "audio":
			if headerDelivery == service.ImageDeliveryPreferenceDirect {
				mediaTaskIngressError(c, 400, "invalid_image_delivery", "Direct image delivery is only supported for image media tasks.")
				return
			}
			optionDelivery := ""
			if rawDelivery, ok := req.Options["delivery"]; ok {
				var parsed string
				if common.Unmarshal(rawDelivery, &parsed) == nil {
					optionDelivery, _ = service.NormalizeVideoDeliveryOption(parsed)
				}
			}
			if videoHeaderDelivery != "" && optionDelivery != "" && videoHeaderDelivery != optionDelivery {
				mediaTaskIngressError(c, 400, "invalid_video_delivery", "X-Beeftv-Video-Delivery header must agree with options.delivery.")
				return
			}
			if optionDelivery != "" && videoHeaderDelivery == "" {
				c.Request.Header.Set(service.DirectVideoDeliveryHeader, optionDelivery)
			}
		default:
			if headerDelivery == service.ImageDeliveryPreferenceDirect {
				mediaTaskIngressError(c, 400, "invalid_image_delivery", "Direct image delivery is only supported for image media tasks.")
				return
			}
			if videoHeaderDelivery == service.VideoDeliveryPreferenceDirect {
				mediaTaskIngressError(c, 400, "invalid_video_delivery", "Direct video delivery is only supported for video media tasks.")
				return
			}
		}
		if service.IsManagedAsyncMedia(req.MediaType) && !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
			mediaTaskIngressError(c, 503, "media_type_unavailable", "Video tasks require durable task submission.")
			return
		}
		key, err := videoIdempotencyKey(c)
		if err != nil {
			mediaTaskIngressError(c, 400, "invalid_idempotency_key", "Idempotency-Key must agree with task_ref.")
			return
		}
		if req.TaskRef == "" {
			if key != "" {
				if !service.ValidMediaTaskRef(key) {
					mediaTaskIngressError(c, 400, "invalid_idempotency_key", "Idempotency-Key must contain 1–255 printable ASCII characters.")
					return
				}
				req.TaskRef = key
			} else {
				req.TaskRef = "mtask_" + common.GetUUID()
			}
			// Inject the resolved task_ref into the JSON body before guards hash it so
			// omitted-task_ref retries with Idempotency-Key match explicit-task_ref hashes.
			var fields map[string]json.RawMessage
			if common.Unmarshal(body, &fields) != nil || fields == nil {
				mediaTaskIngressError(c, 400, "invalid_media_request", "Invalid media task JSON.")
				return
			}
			encodedRef, err := common.Marshal(req.TaskRef)
			if err != nil {
				mediaTaskIngressError(c, 400, "invalid_media_request", "Invalid media task JSON.")
				return
			}
			fields["task_ref"] = encodedRef
			patched, err := common.Marshal(fields)
			if err != nil {
				mediaTaskIngressError(c, 400, "invalid_media_request", "Invalid media task JSON.")
				return
			}
			if int64(len(patched)) > service.MaxDirectImageResponseBytes {
				mediaTaskIngressError(c, 400, "invalid_media_request", "Media task control JSON is too large.")
				return
			}
			body = patched
		} else if key != "" && key != req.TaskRef {
			mediaTaskIngressError(c, 400, "invalid_idempotency_key", "Idempotency-Key must agree with task_ref.")
			return
		}
		c.Request.Header.Set("Idempotency-Key", req.TaskRef)
		c.Set(service.MediaTaskRefContextKey, req.TaskRef)
		c.Set(service.MediaTaskTypeContextKey, req.MediaType)
		c.Set("managed_media_operation", req.Operation)
		if req.Async {
			c.Set(service.MediaTaskAsyncContextKey, true)
		}
		if req.Webhook != nil {
			c.Set(service.MediaTaskWebhookContextKey, req.Webhook)
		}
		c.Set(service.MediaTaskRequestContextKey, normalized)
		c.Set(service.MediaTaskRelayPathContextKey, path)
		common.CleanupBodyStorage(c)
		c.Set(common.KeyRequestBody, nil)
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Request.ContentLength = int64(len(body))
		c.Next()
	}
}

// Both media kinds retain their existing durable claim and recovery owner.
// When an optional ManagedImageAsyncDispatcher is supplied (production media
// router), managed image tasks execute inside the bounded detached worker pool
// instead of holding the caller's HTTP goroutine past the short-wait window.
func MediaTaskSubmissionGuard(imageDispatcher ...*service.ManagedImageAsyncDispatcher) gin.HandlerFunc {
	var dispatcher *service.ManagedImageAsyncDispatcher
	if len(imageDispatcher) > 0 {
		dispatcher = imageDispatcher[0]
	}
	imageGuard, videoGuard := imageSubmissionGuard(dispatcher), VideoSubmissionGuard()
	return func(c *gin.Context) {
		if kind := c.GetString(service.MediaTaskTypeContextKey); service.IsManagedAsyncMedia(kind) {
			var rawModel struct {
				Model string `json:"model"`
			}
			if body, ok := c.Get(service.MediaTaskRequestContextKey); ok {
				if data, ok := body.([]byte); ok {
					_ = common.Unmarshal(data, &rawModel)
				}
			}
			if kind == "audio" {
				platform := constant.TaskPlatformManagedAudio
				if spec, known := ratio_setting.SeedAudioForModel(rawModel.Model); known && spec.MediaType == "audio" {
					platform = constant.TaskPlatformArkSeedAudio
				}
				c.Set("platform", string(platform))
				c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
				if platform == constant.TaskPlatformArkSeedAudio {
					c.Set(falUpscaleStorageUnavailableKey, !service.ManagedAudioTasksEnabled() || !service.ManagedAudioStorageReady())
				} else {
					c.Set(falUpscaleStorageUnavailableKey, !service.ManagedAudioTasksEnabled())
				}
			}
			op := c.GetString("managed_media_operation")
			if kind == "video" && (op == "subtitle_erase" || op == "watermark_erase" || op == "privacy_protect" || op == "smart_erase") {
				c.Set("platform", string(constant.TaskPlatformMPSSubtitleErase))
				c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
			}
			if kind == "video" && op == "video_translation" {
				if spec, known := ratio_setting.SeedAudioForModel(rawModel.Model); known && spec.MediaType == "video" && spec.Operation == "video_translation" {
					c.Set("platform", string(constant.TaskPlatformArkSeedAudio))
					c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
					c.Set(falUpscaleStorageUnavailableKey, !service.ManagedMediaStorageReady())
				}
			}
			if kind == "upscale" {
				platform := constant.TaskPlatformFalUpscale
				if rawModel.Model != "" {
					c.Set(falUpscaleStorageUnavailableKey, !service.ManagedUpscaleTasksEnabled())
					if spec, known := ratio_setting.FalUpscaleForModel(rawModel.Model); known {
						c.Set(falUpscaleStorageUnavailableKey, !service.ManagedUpscaleTasksEnabled() || !service.FalUpscaleStorageReady(spec.MediaType))
					} else if _, isMPS := ratio_setting.MPSUpscaleForModel(rawModel.Model); isMPS {
						platform = constant.TaskPlatformMPSUpscale
						c.Set(falUpscaleStorageUnavailableKey, !service.ManagedUpscaleTasksEnabled() || !service.ManagedMediaStorageReady())
					}
				}
				c.Set("platform", string(platform))
				c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
			}
			videoGuard(c)
			return
		}
		imageGuard(c)
	}
}

// Reuse the existing relay after claiming the original envelope. Fingerprints
// see the public request, while the supplier sees only the validated media DTO.
func MediaTaskRelayInput() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, _ := c.Get(service.MediaTaskRequestContextKey)
		body, ok := raw.([]byte)
		if !ok {
			mediaTaskIngressError(c, 400, "invalid_media_request", "Invalid media task request.")
			return
		}
		path := c.GetString(service.MediaTaskRelayPathContextKey)
		common.CleanupBodyStorage(c)
		c.Set(common.KeyRequestBody, nil)
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Request.ContentLength = int64(len(body))
		c.Request.URL.Path = path
		c.Next()
	}
}
func mediaTaskIngressError(c *gin.Context, status int, code, message string) {
	c.Header("Cache-Control", "no-store")
	c.Header("x-should-retry", "false")
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "category": service.MediaErrorCategory(status), "message": message}})
}
