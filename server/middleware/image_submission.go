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
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const imageResponseLimit = service.MaxImageReceiptBytes
const imageExecutionLimit = 10 * time.Minute

// Spool to disk, not a 64 MiB buffer per concurrent generation. Nothing is
// published until the replay receipt is durable. A crash leaves a blocked claim.
type imageSubmitWriter struct {
	gin.ResponseWriter
	header  http.Header
	file    *os.File
	status  int
	size    int64
	failed  bool
	written bool
}

func (w *imageSubmitWriter) Header() http.Header { return w.header }
func (w *imageSubmitWriter) WriteHeader(status int) {
	if !w.written {
		w.status = status
	}
}
func (w *imageSubmitWriter) WriteHeaderNow() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.written = true
}
func (w *imageSubmitWriter) Write(b []byte) (int, error) {
	w.WriteHeaderNow()
	if w.size+int64(len(b)) > imageResponseLimit {
		w.failed = true
		return 0, errors.New("image response exceeds replay limit")
	}
	n, err := w.file.Write(b)
	w.size += int64(n)
	if err != nil {
		w.failed = true
	}
	return n, err
}
func (w *imageSubmitWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *imageSubmitWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
func (w *imageSubmitWriter) Size() int {
	if !w.written {
		return -1
	}
	return int(w.size)
}
func (w *imageSubmitWriter) Written() bool { return w.written }
func (w *imageSubmitWriter) Flush()        { w.WriteHeaderNow() }

// detachedImageSpoolWriter implements only http.ResponseWriter and http.Flusher
// for background managed image execution so detached workers never reference
// the caller's live gin.ResponseWriter or underlying network connection.
type detachedImageSpoolWriter struct {
	header  http.Header
	file    *os.File
	status  int
	size    int64
	failed  bool
	written bool
}

func (w *detachedImageSpoolWriter) Header() http.Header { return w.header }
func (w *detachedImageSpoolWriter) WriteHeader(status int) {
	if !w.written {
		w.status = status
		w.written = true
	}
}
func (w *detachedImageSpoolWriter) Write(b []byte) (int, error) {
	if !w.written {
		w.status = http.StatusOK
		w.written = true
	}
	if w.size+int64(len(b)) > imageResponseLimit {
		w.failed = true
		return 0, errors.New("image response exceeds replay limit")
	}
	n, err := w.file.Write(b)
	w.size += int64(n)
	if err != nil {
		w.failed = true
	}
	return n, err
}
func (w *detachedImageSpoolWriter) Flush() {
	if !w.written {
		w.status = http.StatusOK
		w.written = true
	}
}
func (w *detachedImageSpoolWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func imagePreDispatchRetryableError(c *gin.Context, status, retryAfterSec int, code, category, message string) {
	c.Header("Cache-Control", "no-store")
	c.Header("x-should-retry", "true")
	if retryAfterSec > 0 {
		c.Header("Retry-After", strconv.Itoa(retryAfterSec))
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "category": category, "message": message, "request_id": c.GetString(common.RequestIdKey)}})
}

func releasePreDispatchImageSubmission(row *model.ImageSubmission) error {
	releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer releaseCancel()
	return model.DB.WithContext(releaseCtx).Where("id = ? AND owner_nonce = ? AND response_code = ?", row.ID, row.OwnerNonce, 0).Delete(&model.ImageSubmission{}).Error
}

type managedImageExecOutcome struct {
	unknown bool
}

func imageSubmissionError(c *gin.Context, status int, code, message string) {
	key := "image." + code
	translated := i18n.T(c, key)
	if translated != key {
		message = translated
	}
	c.Header("Cache-Control", "no-store")
	c.Header("x-should-retry", "false")
	category := "input"
	if status >= 500 {
		category = "availability"
	}
	if strings.Contains(code, "unknown") || strings.Contains(code, "pending") {
		category = "unknown"
	}
	if c.GetString(service.MediaTaskRefContextKey) != "" && status >= 500 {
		message = "The original media attempt could not be confirmed. Query its task_ref; do not resubmit."
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "category": category, "message": message, "request_id": c.GetString(common.RequestIdKey)}})
}

// ImageSubmissionGuard is opt-in by Idempotency-Key. Authentication must run
// first, routing/billing afterwards. Repeats never reacquire provider capacity
// or reserve funds. Both JSON and multipart fingerprints reuse the existing
// boundary-independent media request canonicalizer.
func ImageSubmissionGuard() gin.HandlerFunc {
	return imageSubmissionGuard(nil)
}

func imageSubmissionGuard(managedImageDispatcher *service.ManagedImageAsyncDispatcher) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost || (c.Request.URL.Path != "/v1/images/generations" && c.Request.URL.Path != "/v1/images/edits" && c.Request.URL.Path != "/v1/media/tasks") {
			c.Next()
			return
		}
		if err := service.ValidateImageMediaProtocol(c); err != nil {
			imageSubmissionError(c, 400, "unsupported_image_media_protocol", "Unsupported image media protocol.")
			return
		}
		deliveryPref, deliveryErr := service.ImageDeliveryPreference(c)
		if deliveryErr != nil {
			imageSubmissionError(c, 400, "invalid_image_delivery", "Unsupported X-Beeftv-Image-Delivery value. Use direct or managed.")
			return
		}
		if service.DirectImageMedia(c) && c.GetString(service.MediaTaskRefContextKey) == "" {
			imageSubmissionError(c, 400, "invalid_media_entrypoint", "Use /v1/media/tasks for managed media submissions.")
			return
		}
		key, keyErr := videoIdempotencyKey(c)
		if keyErr != nil {
			imageSubmissionError(c, 400, "invalid_idempotency_key", "Idempotency headers must agree.")
			return
		}
		if key == "" {
			c.Next()
			return
		}
		if validateVideoIdempotencyKey(key) != nil {
			imageSubmissionError(c, 400, "invalid_idempotency_key", "Idempotency-Key must contain 1–255 printable ASCII characters.")
			return
		}
		caller := service.MediaTaskCallerFromContext(c)
		scope := service.ImageSubmissionScope(caller, key)
		digest := sha256.Sum256([]byte(scope))
		id := hex.EncodeToString(digest[:])
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			imageSubmissionError(c, 400, "invalid_request_body", "Cannot read image request.")
			return
		}
		fingerprintFor := func(baseScope string) (string, error) {
			return videoRequestFingerprint(imageProtocolFingerprintScope(baseScope, c.GetHeader(service.MediaProtocolHeader), deliveryPref), c.Request.URL.RequestURI(), c.GetHeader("Content-Type"), storage)
		}
		fingerprint, err := fingerprintFor(scope)
		if err != nil {
			imageSubmissionError(c, 400, "invalid_request_body", "Cannot fingerprint image request.")
			return
		}
		expectedFingerprint := fingerprint
		receiptKey, err := service.BuildImageReceiptStorageKey(digest[:16])
		if err != nil {
			imageSubmissionError(c, 503, "image_submission_unavailable", "Cannot prepare image response storage.")
			return
		}
		row := &model.ImageSubmission{MediaProtocol: c.GetHeader(service.MediaProtocolHeader), ID: id, RequestHash: fingerprint, RequestID: c.GetString(common.RequestIdKey), StorageKey: receiptKey}
		verifyPrevious := func(previous *model.ImageSubmission, matchedScope string) error {
			expected := fingerprint
			if matchedScope != "" && matchedScope != scope {
				var fpErr error
				expected, fpErr = fingerprintFor(matchedScope)
				if fpErr != nil {
					return fpErr
				}
			}
			if previous.RequestHash != expected {
				return model.ErrImageIdempotencyConflict
			}
			expectedFingerprint = expected
			*row = *previous
			return nil
		}
		var owned bool
		if c.GetBool(imageQuotaReplayOnlyKey) {
			// Authentication admitted only an existing receipt. Never create a
			// claim here, even if it disappeared after the authentication read.
			previous, matchedScope, lookupErr := service.FindManagedImageSubmission(c.Request.Context(), caller, key)
			err = lookupErr
			if err == nil {
				err = verifyPrevious(previous, matchedScope)
			}
		} else if caller.DesktopManaged {
			previous, matchedScope, lookupErr := service.FindManagedImageSubmission(c.Request.Context(), caller, key)
			switch {
			case lookupErr == nil:
				err = verifyPrevious(previous, matchedScope)
			case errors.Is(lookupErr, gorm.ErrRecordNotFound):
				owned, err = model.ClaimImageSubmission(c.Request.Context(), row)
			default:
				err = lookupErr
			}
		} else {
			owned, err = model.ClaimImageSubmission(c.Request.Context(), row)
		}
		c.Request.Body = io.NopCloser(storage)
		if errors.Is(err, model.ErrImageIdempotencyConflict) {
			imageSubmissionError(c, 409, "idempotency_conflict", "This key belongs to a different image request.")
			return
		}
		if err != nil {
			imageSubmissionError(c, 503, "image_submission_unavailable", "Cannot safely accept the image request. Retry with the same Idempotency-Key.")
			return
		}
		service.InvalidateMediaTaskNotFoundOnClaim(service.MediaTaskCallerFromContext(c), key)
		c.Header("Cache-Control", "no-store")
		c.Header("X-Image-Request-Id", row.RequestID)
		c.Set("image_submission_id", row.ID)
		if c.GetString(service.MediaTaskRefContextKey) != "" && !owned {
			writeMediaTaskProjection(c, false)
			return
		}
		if row.TaskID != "" {
			c.Header("X-Image-Job-Id", row.TaskID)
			if !owned {
				service.WriteDurableImageReplay(c, row.TaskID)
				return
			}
		}
		if !owned {
			c.Header("Idempotency-Replayed", "true")
			recoveryCtx, recoveryCancel := context.WithTimeout(context.Background(), 110*time.Second)
			_ = service.RecoverImageReceipt(recoveryCtx, row.ID)
			recoveryCancel()
			if err := model.DB.WithContext(c.Request.Context()).First(row, "id = ?", row.ID).Error; err != nil {
				imageSubmissionError(c, 503, "image_result_unavailable", "Cannot retrieve the saved response. Retry with the same Idempotency-Key; no new generation will be started.")
				return
			}
			if row.RequestHash != expectedFingerprint {
				imageSubmissionError(c, 409, "idempotency_conflict", "This key belongs to a different image request.")
				return
			}
			if row.TaskID != "" {
				c.Header("X-Image-Job-Id", row.TaskID)
				service.WriteDurableImageReplay(c, row.TaskID)
				return
			}
			if row.StorageKey == "" || time.Since(time.Unix(row.CreatedAt, 0)) >= service.ImageReceiptRetention {
				imageSubmissionError(c, 410, "image_result_expired", "The saved response has expired. This key will not generate another image.")
				return
			}
			if row.ResponseCode == 0 {
				code, message := "image_submission_pending", "This image request is still pending. Check again using the same Idempotency-Key; do not create a new request."
				if time.Since(time.Unix(row.CreatedAt, 0)) > imageExecutionLimit {
					code = "image_result_unknown"
					message = "The original image result is unconfirmed. Do not regenerate; contact support with the original request ID."
				}
				imageSubmissionError(c, 409, code, message)
				return
			}
			body, _, err := service.GetArtifactObjectStore().Get(c.Request.Context(), row.StorageKey)
			if err != nil {
				imageSubmissionError(c, 503, "image_result_unavailable", "Cannot retrieve the saved response. Retry with the same Idempotency-Key; no new generation will be started.")
				return
			}
			defer body.Close()
			var replay io.Reader = io.LimitReader(body, imageResponseLimit)
			hasReadyTransfers := service.HasReadyImageTransfers(c.Request.Context(), *row)
			if hasReadyTransfers {
				saved, readErr := io.ReadAll(io.LimitReader(body, imageResponseLimit+1))
				if readErr != nil || int64(len(saved)) > imageResponseLimit {
					imageSubmissionError(c, 503, "image_result_unavailable", "Cannot retrieve the saved response. Retry with the same Idempotency-Key; no new generation will be started.")
					return
				}
				replay = bytes.NewReader(service.RewriteRecoveredImageURLs(c.Request.Context(), *row, saved))
			}
			if row.ResponseCode >= 200 && row.ResponseCode < 300 {
				resolvedDelivery := ""
				if deliveryPref != "" {
					resolvedDelivery = service.ImageDeliveryPreferenceManaged
				}
				shouldProbeDirect := !hasReadyTransfers &&
					!service.HasAnyImageTransfers(c.Request.Context(), *row) &&
					(deliveryPref != "" || service.IsImageRedirectMode(service.ImageDeliveryMode()))
				if shouldProbeDirect {
					probe, readErr := io.ReadAll(io.LimitReader(replay, service.MaxDirectImageResponseBytes+1))
					if readErr != nil {
						imageSubmissionError(c, 503, "image_result_unavailable", "Cannot retrieve the saved response. Retry with the same Idempotency-Key; no new generation will be started.")
						return
					}
					if int64(len(probe)) <= service.MaxDirectImageResponseBytes {
						if strings.HasPrefix(strings.ToLower(strings.TrimSpace(row.ResponseType)), "text/event-stream") {
							if service.IsDirectImageDeliveryStream(probe) {
								resolvedDelivery = service.ImageDeliveryPreferenceDirect
							}
						} else if service.IsDirectImageDeliveryBody(probe) {
							resolvedDelivery = service.ImageDeliveryPreferenceDirect
						}
					}
					replay = io.MultiReader(bytes.NewReader(probe), replay)
				}
				if resolvedDelivery != "" {
					c.Header(service.DirectImageDeliveryHeader, resolvedDelivery)
				}
			}
			c.Header("Content-Type", row.ResponseType)
			if row.ResponseRatios != "" {
				c.Header("X-New-Api-Other-Ratios", row.ResponseRatios)
			}
			if row.ResponseCode >= 400 {
				c.Header("x-should-retry", "false")
			}
			c.Status(row.ResponseCode)
			c.Writer.WriteHeaderNow()
			_, _ = io.Copy(c.Writer, replay)
			c.Abort()
			return
		}
		taskRef := c.GetString(service.MediaTaskRefContextKey)
		if service.ExternalAPIGloballyBlocked(c) {
			_ = releasePreDispatchImageSubmission(row)
			abortExternalAPIBlocked(c, true)
			return
		}
		if managedImageDispatcher != nil && taskRef != "" {
			if blocked, global := managedImageBlockedByExternalAPIPolicy(c); blocked {
				_ = releasePreDispatchImageSubmission(row)
				abortExternalAPIBlocked(c, global)
				return
			}
		}
		var releaseSlot func()
		slotHandedOff := false
		if managedImageDispatcher != nil && taskRef != "" {
			var slotErr error
			releaseSlot, slotErr = service.AcquireManagedImageSlot()
			if slotErr != nil {
				deleteErr := releasePreDispatchImageSubmission(row)
				if deleteErr != nil {
					imageSubmissionError(c, 503, "image_submission_unavailable", "Cannot safely release unstarted image attempt. Keep the same request key.")
					return
				}
				if errors.Is(slotErr, service.ErrManagedImageDraining) {
					imagePreDispatchRetryableError(c, http.StatusServiceUnavailable, 5, "media_service_draining", "availability", "Service is restarting; retry shortly with the same task_ref.")
					return
				}
				imagePreDispatchRetryableError(c, http.StatusTooManyRequests, 3, "media_image_capacity_reached", "rate_limit", "Concurrent managed image capacity reached; retry shortly with the same task_ref.")
				return
			}
			defer func() {
				if !slotHandedOff && releaseSlot != nil {
					releaseSlot()
				}
			}()
		}
		spool, err := service.PrepareImageReceipt(row)
		if err != nil {
			// Proven pre-dispatch: releasing this claim cannot repeat a generation.
			deleteErr := releasePreDispatchImageSubmission(row)
			if deleteErr == nil && managedImageDispatcher != nil && taskRef != "" && errors.Is(err, service.ErrImageReceiptSpoolCapacity) {
				imagePreDispatchRetryableError(c, http.StatusTooManyRequests, 3, "media_image_capacity_reached", "rate_limit", "Concurrent managed image capacity reached; retry shortly with the same task_ref.")
				return
			}
			imageSubmissionError(c, 503, "image_submission_unavailable", "Cannot prepare image response storage. Keep the same request key.")
			return
		}
		spoolHandedOff := false
		defer func() {
			if !spoolHandedOff {
				spool.Close()
			}
		}()
		var webhookSubKey string
		if taskRef != "" && service.MediaTaskWebhookFromContext(c) != nil {
			webhookSubKey, err = service.StageMediaWebhookFromContext(c.Request.Context(), c, "image", taskRef)
			if err != nil {
				spool.DiscardIncomplete()
				_ = releasePreDispatchImageSubmission(row)
				imageSubmissionError(c, 503, "image_submission_unavailable", "Cannot prepare media webhook delivery. Keep the same request key.")
				return
			}
		}
		file := spool.File()
		if managedImageDispatcher != nil && taskRef != "" {
			detachedWriter := &detachedImageSpoolWriter{header: make(http.Header), file: file}
			clonedKeys := service.CloneManagedImageDispatchKeys(c)
			delete(clonedKeys, relayUserConcurrencyLeaseKey)
			reqClone, bgCancel := service.CloneManagedImageRequest(c, imageExecutionLimit)
			doneCh := make(chan managedImageExecOutcome, 1)
			releaseUserLease := handoffRelayUserConcurrencyLease(c)
			spoolHandedOff = true
			slotHandedOff = true
			go func() {
				defer releaseSlot()
				defer releaseUserLease()
				defer bgCancel()
				// Because webhook requests immediately return HTTP 202 (waitDur == 0),
				// always activate the staged delivery before releasing the slot so a
				// transient spool Publish error or panic never strands it in staging
				// for 11 minutes.
				defer func() {
					if webhookSubKey != "" {
						activateCtx, activateCancel := context.WithTimeout(context.Background(), 5*time.Second)
						_ = service.ActivateMediaWebhook(activateCtx, webhookSubKey)
						activateCancel()
					}
				}()
				defer spool.Close()
				resultUnknown, panicked := managedImageDispatcher.Dispatch(detachedWriter, reqClone, clonedKeys)
				if panicked || detachedWriter.failed || (resultUnknown && detachedWriter.Status() < 400) {
					spool.DiscardIncomplete()
					doneCh <- managedImageExecOutcome{unknown: true}
					close(doneCh)
					return
				}
				sealErr := spool.Seal(detachedWriter.Status(), detachedWriter.header.Get("Content-Type"), detachedWriter.header.Get("X-New-Api-Other-Ratios"))
				if sealErr == nil {
					sealErr = spool.Publish()
				}
				if sealErr != nil {
					doneCh <- managedImageExecOutcome{unknown: true}
					close(doneCh)
					return
				}
				doneCh <- managedImageExecOutcome{}
				close(doneCh)
			}()

			waitDur := service.ManagedImageShortWait()
			if c.GetBool(service.MediaTaskAsyncContextKey) || webhookSubKey != "" {
				waitDur = 0
			}
			if waitDur > 0 {
				timer := time.NewTimer(waitDur)
				defer timer.Stop()
				select {
				case outcome := <-doneCh:
					if outcome.unknown {
						imageSubmissionError(c, 409, "image_result_unknown", "The image response could not be saved. Do not regenerate; contact support with the original request ID.")
						return
					}
				case <-timer.C:
				case <-c.Request.Context().Done():
					c.Abort()
					return
				}
			}
			writeMediaTaskProjection(c, true)
			return
		}
		original := c.Writer
		buffered := &imageSubmitWriter{ResponseWriter: original, header: original.Header().Clone(), file: file}
		c.Writer = buffered
		defer func() { c.Writer = original }()
		// The receipt outlives a lost client connection, but work remains bounded.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), imageExecutionLimit)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
		c.Writer = original
		if buffered.Status() == http.StatusForbidden && c.GetBool(service.VideoSubmissionReleaseClaimKey) {
			spool.DiscardIncomplete()
			_ = releasePreDispatchImageSubmission(row)
			for k, v := range buffered.header {
				original.Header()[k] = v
			}
			original.WriteHeader(buffered.Status())
			_, _ = file.Seek(0, io.SeekStart)
			_, _ = io.Copy(original, file)
			return
		}
		if buffered.failed || (c.GetBool(service.ImageResultUnknownKey) && buffered.Status() < 400) {
			spool.DiscardIncomplete()
			imageSubmissionError(c, 409, "image_result_unknown", "The image response could not be saved. Do not regenerate; contact support with the original request ID.")
			return
		}
		err = spool.Seal(buffered.Status(), buffered.header.Get("Content-Type"), buffered.header.Get("X-New-Api-Other-Ratios"))
		if err == nil {
			err = spool.Publish()
		}

		if err != nil {
			imageSubmissionError(c, 409, "image_result_unknown", "The response could not be confirmed. Do not regenerate; contact support with the original request ID.")
			return
		}
		if webhookSubKey != "" {
			activateCtx, activateCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = service.ActivateMediaWebhook(activateCtx, webhookSubKey)
			activateCancel()
		}
		if c.GetString(service.MediaTaskRefContextKey) != "" {
			writeMediaTaskProjection(c, false)
			return
		}
		for k, v := range buffered.header {
			original.Header()[k] = v
		}
		original.WriteHeader(buffered.Status())
		_, _ = file.Seek(0, io.SeekStart)
		_, _ = io.Copy(original, file)
	}
}

// Legacy fingerprints stay byte-identical; the claim identity never includes
// these headers, so changing protocol or opting into direct delivery with the
// same key conflicts.
func imageProtocolFingerprintScope(scope, protocol, delivery string) string {
	if protocol != "" {
		scope += "\x00image-media-protocol:" + protocol
	}
	if delivery == service.ImageDeliveryPreferenceDirect {
		scope += "\x00image-delivery:" + delivery
	}
	return scope
}

func managedImageBlockedByExternalAPIPolicy(c *gin.Context) (bool, bool) {
	if !service.IsExternalAPIKeyContext(c) {
		return false, false
	}
	if service.ExternalAPIGloballyBlocked(c) {
		return true, true
	}
	if channelId, ok := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId); ok {
		if idStr, ok := channelId.(string); ok {
			if id, err := strconv.Atoi(idStr); err == nil {
				if ch, err := model.GetChannelById(id, true); err == nil && ch != nil && !service.ChannelAllowsCaller(c, ch) {
					return true, false
				}
			}
		}
		return false, false
	}
	var rawModel struct {
		Model string `json:"model"`
	}
	if body, ok := c.Get(service.MediaTaskRequestContextKey); ok {
		if data, ok := body.([]byte); ok {
			_ = common.Unmarshal(data, &rawModel)
		}
	}
	modelName := strings.TrimSpace(rawModel.Model)
	if modelName == "" {
		return false, false
	}
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if c.GetString("token_site_scope") == model.WalletMarketEnterprise {
		source, configured := ratio_setting.EnterprisePricedModelSourceGroup(modelName)
		if !configured {
			return false, false
		}
		usingGroup = source
	}
	if service.ModelBlockedByExternalAPIPolicy(c, usingGroup, modelName) {
		return true, false
	}
	return false, false
}

func writeMediaTaskProjection(c *gin.Context, normalizePending bool) {
	projection, err := service.ResolveManagedImageTask(c.Request.Context(), service.MediaTaskCallerFromContext(c), c.GetString(service.MediaTaskRefContextKey))
	if err != nil {
		imageSubmissionError(c, 503, "media_task_unavailable", "The original media attempt is retained. Query its task_ref; do not submit another operation.")
		return
	}
	if normalizePending && projection.Status == "queued" {
		projection.Status = "in_progress"
	}
	c.Header("Cache-Control", "no-store")
	c.Header(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	c.Header("Location", "/v1/media/tasks/"+url.PathEscape(projection.TaskRef)+"?media_type=image")
	c.AbortWithStatusJSON(http.StatusAccepted, projection)
}
