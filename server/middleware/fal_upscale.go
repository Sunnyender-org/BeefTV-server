package middleware

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const falUpscaleStorageUnavailableKey = "fal_upscale_storage_unavailable"

// Enforce durable acceptance even if the legacy video guard is disabled.
func FalUpscaleSubmission() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
			videoSubmitError(c, 503, "upscale_unavailable", "Media upscaling requires durable task submission.")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type"))), "application/json") {
			videoSubmitError(c, 400, "invalid_request", "Invalid upscale request.")
			return
		}
		var raw map[string]any
		if common.UnmarshalBodyReusable(c, &raw) != nil || raw == nil {
			videoSubmitError(c, 400, "invalid_request", "Invalid upscale request.")
			return
		}
		key, err := videoIdempotencyKey(c)
		if operation, exists := raw["clientOperationId"]; exists {
			value, ok := operation.(string)
			if !ok || value == "" || key != "" && value != key {
				err = fmt.Errorf("clientOperationId and Idempotency-Key must agree")
			} else {
				key = value
			}
		}
		if err != nil || validateVideoIdempotencyKey(key) != nil {
			videoSubmitError(c, 400, "invalid_idempotency_key", "Provide Idempotency-Key or clientOperationId; both must agree when present.")
			return
		}
		c.Request.Header.Set("Idempotency-Key", key)
		platform := constant.TaskPlatformFalUpscale
		if name, ok := raw["model"].(string); ok {
			if spec, known := ratio_setting.FalUpscaleForModel(name); known {
				// The guard must check the original claim before refusing a new
				// paid operation. Storage outages must never block its replay.
				c.Set(falUpscaleStorageUnavailableKey, !service.FalUpscaleStorageReady(spec.MediaType))
			} else if _, isMPS := ratio_setting.MPSUpscaleForModel(name); isMPS {
				platform = constant.TaskPlatformMPSUpscale
			}
		}
		c.Set("platform", string(platform))
		c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
		c.Next()
	}
}

func defaultMPSEraseModel(raw map[string]any) string {
	eraseType, _ := raw["erase_type"].(string)
	operation, _ := raw["operation"].(string)
	subtitleModel, _ := raw["subtitle_model"].(string)
	switch strings.ToLower(strings.TrimSpace(eraseType)) {
	case "watermark":
		return ratio_setting.MPSWatermarkErase
	case "privacy":
		return ratio_setting.MPSPrivacyProtect
	}
	switch strings.ToLower(strings.TrimSpace(operation)) {
	case "watermark_erase":
		return ratio_setting.MPSWatermarkErase
	case "privacy_protect":
		return ratio_setting.MPSPrivacyProtect
	}
	if strings.EqualFold(strings.TrimSpace(subtitleModel), "mega") {
		return ratio_setting.MPSSubtitleEraseMega
	}
	return ratio_setting.MPSSubtitleErase
}

// MPSSubtitleEraseModelDefault populates the default smart-erase model when
// omitted so Distribute() selects the enterprise MPS channel cleanly.
func MPSSubtitleEraseModelDefault() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type"))), "application/json") {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "invalid_request", "message": "Invalid subtitle erase request."}})
			return
		}
		var raw map[string]any
		if common.UnmarshalBodyReusable(c, &raw) != nil || raw == nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "invalid_request", "message": "Invalid subtitle erase request."}})
			return
		}
		if name, _ := raw["model"].(string); strings.TrimSpace(name) == "" {
			raw["model"] = defaultMPSEraseModel(raw)
			encoded, err := common.Marshal(raw)
			if err == nil {
				common.CleanupBodyStorage(c)
				c.Set(common.KeyRequestBody, nil)
				c.Request.Body = io.NopCloser(bytes.NewReader(encoded))
				c.Request.ContentLength = int64(len(encoded))
			}
		}
		c.Next()
	}
}

// MPSSubtitleEraseSubmission enforces durable idempotent task submission on /v1/video-subtitle-erase/tasks and /v1/video-smart-erase/tasks.
func MPSSubtitleEraseSubmission() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
			videoSubmitError(c, 503, "subtitle_erase_unavailable", "Subtitle erase requires durable task submission.")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type"))), "application/json") {
			videoSubmitError(c, 400, "invalid_request", "Invalid subtitle erase request.")
			return
		}
		var raw map[string]any
		if common.UnmarshalBodyReusable(c, &raw) != nil || raw == nil {
			videoSubmitError(c, 400, "invalid_request", "Invalid subtitle erase request.")
			return
		}
		if name, _ := raw["model"].(string); strings.TrimSpace(name) == "" {
			raw["model"] = defaultMPSEraseModel(raw)
			encoded, err := common.Marshal(raw)
			if err == nil {
				common.CleanupBodyStorage(c)
				c.Set(common.KeyRequestBody, nil)
				c.Request.Body = io.NopCloser(bytes.NewReader(encoded))
				c.Request.ContentLength = int64(len(encoded))
			}
		}
		key, err := videoIdempotencyKey(c)
		if operation, exists := raw["clientOperationId"]; exists {
			value, ok := operation.(string)
			if !ok || value == "" || key != "" && value != key {
				err = fmt.Errorf("clientOperationId and Idempotency-Key must agree")
			} else {
				key = value
			}
		}
		if err != nil || validateVideoIdempotencyKey(key) != nil {
			videoSubmitError(c, 400, "invalid_idempotency_key", "Provide Idempotency-Key or clientOperationId; both must agree when present.")
			return
		}
		c.Request.Header.Set("Idempotency-Key", key)
		c.Set("platform", string(constant.TaskPlatformMPSSubtitleErase))
		c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
		c.Next()
	}
}
