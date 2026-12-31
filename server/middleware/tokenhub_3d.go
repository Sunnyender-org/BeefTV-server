package middleware

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const tokenHub3DMaxRequestBodyBytes = 16 << 20

// TokenHub3DSubmission validates POST /v1/3d/tasks, binds idempotency identity,
// canonicalizes the request body so header/body idempotency forms fingerprint
// identically, and marks the request for TaskPlatformTokenHub3D execution.
func TokenHub3DSubmission() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
			videoSubmitError(c, 503, "3d_unavailable", "3D generation requires durable task submission.")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, tokenHub3DMaxRequestBodyBytes)
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type"))), "application/json") {
			videoSubmitError(c, 400, "invalid_request", "Invalid 3D generation request.")
			return
		}
		var raw map[string]any
		if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) || errors.Is(err, common.ErrRequestBodyTooLarge) || common.IsRequestBodyTooLargeError(err) {
				videoSubmitError(c, http.StatusRequestEntityTooLarge, "payload_too_large", "3D request body exceeds the 16 MiB limit; upload large or multi-view images via POST /v1/media/uploads and pass https://beeftv.cn/v1/media/refs/... URLs.")
				return
			}
			videoSubmitError(c, 400, "invalid_request", "Invalid 3D generation request.")
			return
		}
		if raw == nil {
			videoSubmitError(c, 400, "invalid_request", "Invalid 3D generation request.")
			return
		}
		key, err := videoIdempotencyKey(c)
		if operation, exists := raw["clientOperationId"]; exists {
			if operation != nil {
				value, ok := operation.(string)
				if !ok {
					err = fmt.Errorf("clientOperationId must be a string")
				} else if trimmed := strings.TrimSpace(value); trimmed != "" {
					if key != "" && trimmed != key {
						err = fmt.Errorf("clientOperationId and Idempotency-Key must agree")
					} else {
						key = trimmed
					}
				}
			}
			delete(raw, "clientOperationId")
		}
		if err != nil || validateVideoIdempotencyKey(key) != nil {
			videoSubmitError(c, 400, "invalid_idempotency_key", "Provide Idempotency-Key or clientOperationId; both must agree when present.")
			return
		}
		modelName, _ := raw["model"].(string)
		if strings.TrimSpace(modelName) == "" {
			videoSubmitError(c, 400, "invalid_model", "model is required (hy-3d-3.6, hy-3d-3.6-flash, or doubao-seed3d-3.0).")
			return
		}
		var platform constant.TaskPlatform
		if _, ok := ratio_setting.Hy3DForModel(modelName); ok {
			platform = constant.TaskPlatformTokenHub3D
		} else if _, ok := ratio_setting.ArkSeed3DForModel(modelName); ok {
			platform = constant.TaskPlatformArkSeed3D
		} else {
			videoSubmitError(c, 400, "invalid_model", fmt.Sprintf("Unsupported 3D model %q.", modelName))
			return
		}
		// Canonicalize JSON body without clientOperationId so header-only and
		// body-alias retries produce the exact same submission fingerprint.
		canonicalBody, marshalErr := common.Marshal(raw)
		if marshalErr != nil {
			videoSubmitError(c, 400, "invalid_request", "Invalid 3D generation request.")
			return
		}
		common.CleanupBodyStorage(c)
		storage, storageErr := common.CreateBodyStorage(canonicalBody)
		if storageErr != nil {
			videoSubmitError(c, http.StatusInternalServerError, "invalid_request_body", "Failed to buffer 3D request body.")
			return
		}
		c.Set(common.KeyBodyStorage, storage)
		c.Request.Body = io.NopCloser(storage)
		c.Request.Header.Set("Idempotency-Key", key)
		c.Set("platform", string(platform))
		c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
		c.Next()
	}
}
