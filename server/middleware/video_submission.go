package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// The response is held until its durable receipt is saved. Provider adapters
// already write through gin, so buffering belongs at this HTTP boundary.
type videoSubmitWriter struct {
	gin.ResponseWriter
	header   http.Header
	body     bytes.Buffer
	status   int
	overflow bool
}

func (w *videoSubmitWriter) Header() http.Header { return w.header }
func (w *videoSubmitWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *videoSubmitWriter) WriteHeaderNow() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
}
func (w *videoSubmitWriter) Write(b []byte) (int, error) {
	w.WriteHeaderNow()
	if w.body.Len()+len(b) > 65536 {
		w.overflow = true
		return 0, errors.New("video acceptance response too large")
	}
	return w.body.Write(b)
}
func (w *videoSubmitWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *videoSubmitWriter) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *videoSubmitWriter) Size() int {
	if w.status == 0 {
		return -1
	}
	return w.body.Len()
}
func (w *videoSubmitWriter) Written() bool { return w.status != 0 }
func (w *videoSubmitWriter) Flush()        { w.WriteHeaderNow() }

func videoSubmitError(c *gin.Context, status int, code, message string) {
	c.Header("Cache-Control", "no-store")
	if service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey)) {
		c.Header("x-should-retry", "false")
		if status >= 500 || code == "video_submission_pending" {
			message = "The original submission could not be confirmed. Query its task_ref; do not resubmit."
		}
	}
	detail := gin.H{"code": code, "message": message}
	if service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey)) {
		detail["category"] = service.MediaErrorCategory(status)
	}
	c.AbortWithStatusJSON(status, gin.H{"error": detail})
}

// VideoSubmissionGuard runs after authentication but before channel selection,
// so replay does not require the original provider to still be routable.
func VideoSubmissionGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Next()
			return
		}
		videoDeliveryPref, deliveryErr := service.VideoDeliveryPreference(c)
		if deliveryErr != nil {
			videoSubmitError(c, 400, "invalid_video_delivery", deliveryErr.Error())
			return
		}
		if !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
			c.Next()
			return
		}
		key, keyErr := videoIdempotencyKey(c)
		managed := service.IsManagedAsyncMedia(c.GetString(service.MediaTaskTypeContextKey))
		if keyErr != nil {
			videoSubmitError(c, 400, "invalid_idempotency_key", keyErr.Error())
			return
		}
		if key != "" {
			if err := validateVideoIdempotencyKey(key); err != nil {
				videoSubmitError(c, 400, "invalid_idempotency_key", "Idempotency-Key must contain 1–255 printable ASCII characters.")
				return
			}
		}
		caller := service.MediaTaskCallerFromContext(c)
		market := caller.Market
		scope := service.VideoSubmissionScope(caller, key)
		if key == "" {
			scope += common.GetUUID()
		}
		id := sha256.Sum256([]byte(scope))
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			videoSubmitError(c, 400, "invalid_request_body", "Cannot read request body.")
			return
		}
		defer common.CleanupBodyStorage(c)
		fingerprintFor := func(baseScope string) (string, error) {
			fScope := baseScope
			if managed {
				fScope += "\x00media-protocol:" + c.GetHeader(service.MediaProtocolHeader)
			}
			if videoDeliveryPref == service.VideoDeliveryPreferenceDirect {
				fScope += "\x00video-delivery:" + videoDeliveryPref
			}
			return videoRequestFingerprint(fScope, c.Request.URL.RequestURI(), c.GetHeader("Content-Type"), storage)
		}
		fingerprint, err := fingerprintFor(scope)
		if err != nil {
			videoSubmitError(c, 400, "invalid_request_body", "Cannot fingerprint request body.")
			return
		}
		row := &model.VideoSubmission{ID: hex.EncodeToString(id[:]), RequestHash: fingerprint, UserID: c.GetInt("id"), TokenID: common.GetContextKeyInt(c, constant.ContextKeyTokenId), Market: market, PublicTaskID: model.GenerateTaskID(), RequestID: c.GetString(common.RequestIdKey)}
		owned := false
		storageUnavailable := c.GetBool(falUpscaleStorageUnavailableKey)
		replayOnly := !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_ACCEPT_ENABLED", true) || c.GetBool(videoQuotaReplayOnlyKey) || storageUnavailable
		verifyExisting := func(existing *model.VideoSubmission, matchedScope string) error {
			expectedHash := fingerprint
			if matchedScope != "" && matchedScope != scope {
				var fpErr error
				expectedHash, fpErr = fingerprintFor(matchedScope)
				if fpErr != nil {
					return fpErr
				}
			}
			if existing.RequestHash != expectedHash {
				return model.ErrVideoSubmissionConflict
			}
			row = existing
			return nil
		}
		if replayOnly {
			existing, matchedScope, lookupErr := service.FindManagedVideoSubmission(c.Request.Context(), caller, key)
			err = lookupErr
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.Header("Retry-After", "30")
				if storageUnavailable {
					videoSubmitError(c, 503, "upscale_delivery_unavailable", "Media upscale delivery is temporarily unavailable. No task was submitted.")
					return
				}
				videoSubmitError(c, 503, "video_acceptance_paused", "New video submissions are temporarily paused. Existing videos remain available.")
				return
			}
			if err == nil {
				err = verifyExisting(existing, matchedScope)
			}
		} else if caller.DesktopManaged && key != "" {
			existing, matchedScope, lookupErr := service.FindManagedVideoSubmission(c.Request.Context(), caller, key)
			switch {
			case lookupErr == nil:
				err = verifyExisting(existing, matchedScope)
			case errors.Is(lookupErr, gorm.ErrRecordNotFound):
				owned, err = model.ClaimVideoSubmission(c.Request.Context(), row)
			default:
				err = lookupErr
			}
		} else {
			owned, err = model.ClaimVideoSubmission(c.Request.Context(), row)
		}
		c.Request.Body = io.NopCloser(storage)
		if errors.Is(err, model.ErrVideoSubmissionConflict) {
			videoSubmitError(c, 409, "idempotency_conflict", err.Error())
			return
		}
		if err != nil {
			videoSubmitError(c, 503, "video_submission_unavailable", "Video submission is temporarily unavailable.")
			return
		}
		service.InvalidateMediaTaskNotFoundOnClaim(service.MediaTaskCallerFromContext(c), key)
		c.Header("Cache-Control", "no-store")
		if !owned {
			c.Header("Idempotency-Replayed", "true")
			if managed {
				writeManagedVideoProjection(c)
				return
			}
			// A batch rebuilds its receipt from the persisted identity instead of
			// falling back to the single-video shape: losing a stored response must
			// never turn one accepted batch into a different contract, and it must
			// never create a second batch.
			if batch, items, batchErr := model.GetVideoBatchBySubmission(c.Request.Context(), row.ID); batchErr == nil && len(items) > 0 {
				receipt, receiptErr := service.VideoBatchReceiptFor(c.Request.Context(), batch, items)
				if receiptErr != nil {
					videoSubmitError(c, 503, "video_submission_unavailable", "Cannot retrieve this submission.")
					return
				}
				setVideoSubmissionReplayDeliveryHeader(c, videoDeliveryPref, items[0].TaskID)
				service.VideoBatchResponse(c, http.StatusAccepted, receipt)
				c.Abort()
				return
			}
			if (row.ResponseCode == 0 || row.State == "unknown") && row.TaskID > 0 {
				var task model.Task
				if err := model.DB.WithContext(c.Request.Context()).First(&task, row.TaskID).Error; err != nil {
					videoSubmitError(c, 503, "video_submission_unavailable", "Cannot retrieve this submission.")
					return
				}
				if task.Status == model.TaskStatusFailure {
					locPrefix := "/v1/videos/"
					if task.Platform == constant.TaskPlatformTokenHub3D {
						locPrefix = "/v1/3d/tasks/"
					}
					c.Header("Location", locPrefix+task.TaskID)
					videoSubmitError(c, 409, "video_submission_failed", "The original submission failed. Check its task before starting a new operation.")
					return
				}
				if task.Status != model.TaskStatusSubmitting && task.Status != model.TaskStatusReconciling {
					if task.Platform == constant.TaskPlatformTokenHub3D {
						c.JSON(http.StatusOK, service.TokenHub3DReceipt(&task))
						c.Abort()
						return
					}
					if constant.IsMediaUpscalePlatform(task.Platform) {
						c.JSON(http.StatusOK, service.MediaUpscaleReceipt(c.Request.Context(), &task))
						c.Abort()
						return
					}
					if task.Platform == constant.TaskPlatformMPSSubtitleErase {
						routePath := ""
						if c.Request != nil && c.Request.URL != nil {
							routePath = c.Request.URL.Path
						}
						c.JSON(http.StatusOK, service.MPSEraseReceiptForRoute(c.Request.Context(), &task, routePath))
						c.Abort()
						return
					}
					out := dto.NewOpenAIVideo()
					out.ID = task.TaskID
					out.TaskID = task.TaskID
					out.Model = task.Properties.OriginModelName
					out.Status = task.Status.ToVideoStatus()
					out.CreatedAt = task.SubmitTime
					if videoDeliveryPref != "" {
						if task.PrivateData.DirectVideoDelivery {
							c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceDirect)
						} else {
							c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceManaged)
						}
					}
					c.JSON(200, out)
					c.Abort()
					return
				}
				if task.Platform == constant.TaskPlatformTokenHub3D {
					c.Header("Location", "/v1/3d/tasks/"+task.TaskID)
				} else {
					c.Header("Location", "/v1/videos/"+task.TaskID)
				}
			}
			if row.ResponseCode == 0 {
				c.Header("Retry-After", "5")
				videoSubmitError(c, 409, "video_submission_pending", "This submission is still being processed or reconciled. Retry with the same Idempotency-Key.")
				return
			}
			if row.ResponseRatios != "" {
				c.Header("X-New-Api-Other-Ratios", row.ResponseRatios)
			}
			if row.ResponseCode >= 200 && row.ResponseCode < 300 {
				setVideoSubmissionReplayDeliveryHeader(c, videoDeliveryPref, row.TaskID)
			}
			c.Data(row.ResponseCode, row.ResponseType, []byte(row.ResponseBody))
			c.Abort()
			return
		}

		var webhookSubKey string
		if managed && service.MediaTaskWebhookFromContext(c) != nil {
			var stageErr error
			webhookSubKey, stageErr = service.StageMediaWebhookFromContext(c.Request.Context(), c, c.GetString(service.MediaTaskTypeContextKey), c.GetString(service.MediaTaskRefContextKey))
			if stageErr != nil {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cleanupCancel()
				_ = model.DB.WithContext(cleanupCtx).Where("id = ? AND state = ? AND task_id = ?", row.ID, "submitting", 0).Delete(&model.VideoSubmission{}).Error
				videoSubmitError(c, 503, "video_submission_unavailable", "Cannot prepare media webhook delivery.")
				return
			}
		}

		c.Set(service.VideoSubmissionContextKey, row)
		original := c.Writer
		buffered := &videoSubmitWriter{ResponseWriter: original, header: original.Header().Clone()}
		c.Writer = buffered
		defer func() { c.Writer = original }()
		c.Next()
		c.Writer = original
		// A panic leaves the claim pending; never publish a partially built response.
		if buffered.overflow {
			videoSubmitError(c, 503, "video_submission_pending", "Submission requires reconciliation; retry with the same Idempotency-Key.")
			return
		}
		state := "rejected"
		if buffered.Status() < 300 {
			state = "accepted"
		}
		if c.GetBool(service.VideoSubmissionUnknownKey) {
			state = "unknown"
			buffered.body.Reset()
			buffered.status = http.StatusServiceUnavailable
			buffered.header.Set("Content-Type", "application/json")
			payload, _ := common.Marshal(gin.H{"error": gin.H{"code": "video_submission_unknown", "message": "Submission requires reconciliation. Do not resubmit with a different Idempotency-Key.", "task_id": row.PublicTaskID, "request_id": row.RequestID}})
			_, _ = buffered.body.Write(payload)
			if c.GetString("platform") == string(constant.TaskPlatformTokenHub3D) {
				buffered.header.Set("Location", "/v1/3d/tasks/"+row.PublicTaskID)
			} else {
				buffered.header.Set("Location", "/v1/videos/"+row.PublicTaskID)
			}
			buffered.header.Set("Retry-After", "5")
			buffered.header.Del(service.DirectVideoDeliveryHeader)
		}
		if state == "rejected" && row.TaskID == 0 && (!managed || c.GetBool(service.VideoSubmissionReleaseClaimKey)) {
			// Client cancellation must not cancel durable rejection cleanup.
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			if err := model.DB.WithContext(cleanupCtx).Where("id = ? AND state = ? AND task_id = ?", row.ID, "submitting", 0).Delete(&model.VideoSubmission{}).Error; err != nil {
				common.SysLog("video_submission_rejection_cleanup_failed")
				videoSubmitError(c, 503, "video_submission_unavailable", "Cannot release this submission.")
				return
			}
			for k, v := range buffered.header {
				original.Header()[k] = v
			}
			original.WriteHeader(buffered.Status())
			_, _ = original.Write(buffered.body.Bytes())
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := model.CompleteVideoSubmission(ctx, row, state, buffered.Status(), buffered.body.String(), buffered.header.Get("Content-Type"), buffered.header.Get("X-New-Api-Other-Ratios")); err != nil {
			common.SysLog("video_submission_receipt_write_failed")
			videoSubmitError(c, 503, "video_submission_pending", "Submission requires reconciliation; retry with the same Idempotency-Key.")
			return
		}
		if webhookSubKey != "" {
			_ = service.ActivateMediaWebhook(ctx, webhookSubKey)
		}
		if managed {
			writeManagedVideoProjection(c)
			return
		}
		for k, v := range buffered.header {
			original.Header()[k] = v
		}
		original.WriteHeader(buffered.Status())
		_, _ = original.Write(buffered.body.Bytes())
	}
}

func setVideoSubmissionReplayDeliveryHeader(c *gin.Context, pref string, taskID int64) {
	if pref == "" {
		return
	}
	if taskID > 0 && model.DB != nil {
		var task model.Task
		if err := model.DB.WithContext(c.Request.Context()).Select("private_data").First(&task, taskID).Error; err == nil && task.PrivateData.DirectVideoDelivery {
			c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceDirect)
			return
		}
	}
	c.Header(service.DirectVideoDeliveryHeader, service.VideoDeliveryPreferenceManaged)
}

func writeManagedVideoProjection(c *gin.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancel()
	out, err := service.ResolveManagedTask(ctx, service.MediaTaskCallerFromContext(c), c.GetString(service.MediaTaskRefContextKey), c.GetString(service.MediaTaskTypeContextKey))
	if err != nil {
		videoSubmitError(c, 503, "media_task_unavailable", "The original attempt is retained. Query its task_ref; do not resubmit.")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	c.Header("Location", "/v1/media/tasks/"+url.PathEscape(out.TaskRef)+"?media_type="+out.MediaType)
	c.AbortWithStatusJSON(http.StatusAccepted, out)
}

func videoIdempotencyKey(c *gin.Context) (string, error) {
	canonical, legacy := c.GetHeader("Idempotency-Key"), c.GetHeader("x-idempotency-key")
	if canonical != "" && legacy != "" && canonical != legacy {
		return "", errors.New("Idempotency-Key and x-idempotency-key must agree")
	}
	if canonical != "" {
		return canonical, nil
	}
	return legacy, nil
}

func validateVideoIdempotencyKey(key string) error {
	if len(key) < 1 || len(key) > 255 {
		return errors.New("invalid video idempotency key length")
	}
	for _, b := range []byte(key) {
		if b < 0x21 || b > 0x7e {
			return errors.New("invalid video idempotency key character")
		}
	}
	return nil
}
