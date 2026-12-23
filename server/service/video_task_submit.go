package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const OnlineVideoExistingTaskKey = "online_video_existing_task_id"

const videoReservedTaskKey = "video_reserved_task"

// VideoSubmitDeferKey marks a guarded API create that must return a local
// receipt after reservation and send on its own request, with a bounded timeout.
const VideoSubmitDeferKey = "video_submit_defer"

// VideoSubmitPreSendError is proof that no HTTP create was attempted. Transport
// errors after client.Do must never use this type: acceptance is then unknown.
type VideoSubmitPreSendError struct{ Err error }

func (e *VideoSubmitPreSendError) Error() string { return e.Err.Error() }
func (e *VideoSubmitPreSendError) Unwrap() error { return e.Err }

func WrapVideoSubmitPreSendError(c *gin.Context, err error) error {
	if err == nil || c == nil || (VideoSubmissionFromContext(c) == nil && ReservedVideoTask(c) == nil) {
		return err
	}
	return &VideoSubmitPreSendError{Err: err}
}

const (
	defaultVideoSubmitTimeoutSeconds = 180
	minVideoSubmitTimeoutSeconds     = 15
	maxVideoSubmitTimeoutSeconds     = 300
)

// VideoSubmitTimeout bounds one provider create after the caller already holds
// a local task id. Client disconnect must not cancel that call, and a hung
// create must not occupy a worker indefinitely. The default covers the observed
// 127–129s WhatsToken header waits; it is not a generation SLA and never infinite.
func VideoSubmitTimeout() time.Duration {
	seconds := common.GetEnvOrDefault("VIDEO_SUBMIT_TIMEOUT_SECONDS", defaultVideoSubmitTimeoutSeconds)
	if seconds < minVideoSubmitTimeoutSeconds {
		seconds = minVideoSubmitTimeoutSeconds
	}
	if seconds > maxVideoSubmitTimeoutSeconds {
		seconds = maxVideoSubmitTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

const defaultArkSeedAudioSubmitTimeoutSeconds = 720 // BytePlus docs note video dubbing/translation can take ~10 min

// VideoSubmitTimeoutForPlatform returns the bounded timeout for one deferred
// provider create. Synchronous long-running BytePlus Seed Audio 1.5 calls get
// a dedicated 12-minute budget while async video creates keep VideoSubmitTimeout.
func VideoSubmitTimeoutForPlatform(platform constant.TaskPlatform) time.Duration {
	if platform == constant.TaskPlatformArkSeedAudio {
		seconds := common.GetEnvOrDefault("ARK_SEED_AUDIO_SUBMIT_TIMEOUT_SECONDS", defaultArkSeedAudioSubmitTimeoutSeconds)
		if seconds < 60 {
			seconds = 60
		}
		if seconds > 1200 {
			seconds = 1200
		}
		return time.Duration(seconds) * time.Second
	}
	return VideoSubmitTimeout()
}

// WriteVideoSubmitReceipt is the durable local create document: the public task
// id the caller polls. Generation status is read later; this response does not
// wait for the provider to accept.
func WriteVideoSubmitReceipt(c *gin.Context, task *model.Task, modelName string, ratios map[string]float64) {
	if c == nil || task == nil {
		return
	}
	if task.Platform == constant.TaskPlatformTokenHub3D {
		c.Header("Cache-Control", "no-store")
		c.Header("Location", "/v1/3d/tasks/"+task.TaskID)
		c.JSON(http.StatusAccepted, TokenHub3DReceipt(task))
		return
	}
	if constant.IsMediaUpscalePlatform(task.Platform) {
		c.Header("Cache-Control", "no-store")
		c.Header("Location", "/v1/media-upscale/tasks/"+task.TaskID)
		c.JSON(http.StatusAccepted, MediaUpscaleReceipt(c.Request.Context(), task))
		return
	}
	if task.Platform == constant.TaskPlatformMPSSubtitleErase && c.GetString(MediaTaskTypeContextKey) == "" {
		c.Header("Cache-Control", "no-store")
		var path string
		if c.Request != nil && c.Request.URL != nil {
			path = c.Request.URL.Path
		}
		if IsSmartEraseRoute(path) {
			c.Header("Location", "/v1/video-smart-erase/tasks/"+task.TaskID)
		} else {
			c.Header("Location", "/v1/video-subtitle-erase/tasks/"+task.TaskID)
		}
		c.JSON(http.StatusAccepted, MPSEraseReceiptForRoute(c.Request.Context(), task, path))
		return
	}
	out := dto.NewOpenAIVideo()
	out.ID = task.TaskID
	out.TaskID = task.TaskID
	out.Model = modelName
	if out.Model == "" {
		out.Model = task.Properties.OriginModelName
	}
	out.Status = dto.VideoStatusQueued
	out.CreatedAt = task.SubmitTime
	c.Header("Cache-Control", "no-store")
	c.Header("Location", "/v1/videos/"+task.TaskID)
	if len(ratios) > 0 {
		encoded, err := common.Marshal(ratios)
		if err == nil {
			c.Header("X-New-Api-Other-Ratios", string(encoded))
		}
	}
	SetCompatVideoDeliveryHeader(c, task.PrivateData.DirectVideoDelivery)
	c.JSON(http.StatusOK, out)
}

func ReservedVideoTask(c *gin.Context) *model.Task {
	v, _ := c.Get(videoReservedTaskKey)
	task, _ := v.(*model.Task)
	return task
}

// SetReservedVideoTask hands the reserved task to the send/accept helpers. The
// deferred batch sender uses it to run the very same code path as a synchronous
// submit, with its own isolated request context.
func SetReservedVideoTask(c *gin.Context, task *model.Task) {
	c.Set(videoReservedTaskKey, task)
}

func snapshotVideoTask(c *gin.Context, info *relaycommon.RelayInfo, platform constant.TaskPlatform) *model.Task {
	task := model.InitTask(platform, info)
	task.Action = info.Action
	if IsManagedAsyncMedia(c.GetString(MediaTaskTypeContextKey)) {
		task.PrivateData.MediaProtocol = c.GetHeader(MediaProtocolHeader)
	}
	task.Quota = info.PriceData.Quota
	task.PrivateData.TokenId = info.TokenId
	if prio := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeySubmitPriority)); prio != "" {
		task.PrivateData.SubmitPriority = prio
	}
	_, task.PrivateData.VideoRoutePinned = c.Get("specific_channel_id")
	pref, prefErr := VideoDeliveryPreference(c)
	if prefErr == nil && pref == VideoDeliveryPreferenceManaged {
		task.PrivateData.VideoDeliveryManaged = true
	}
	directVideo := !task.PrivateData.VideoDeliveryManaged &&
		(info.DirectVideoDelivery || ShouldUseDirectVideoDelivery(c, info, platform))
	task.PrivateData.DirectVideoDelivery = directVideo
	task.PrivateData.DirectVideoDeliveryByChannel = directVideo &&
		!(prefErr == nil && pref == VideoDeliveryPreferenceDirect && IsDirectVideoDeliveryRoute(info))
	if len(info.ReferenceMediaKinds) > 0 {
		task.PrivateData.ReferenceMediaKinds = append([]string(nil), info.ReferenceMediaKinds...)
	}
	pricebookID := c.GetString("pricebook_id")
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		PricebookID:         pricebookID,
		PricingVersion:      c.GetString("pricing_version"),
		BillingCurrency:     c.GetString("billing_currency"),
		ModelPrice:          info.PriceData.ModelPrice,
		DowngradeModelPrice: ResolveWan3PrimeDowngradeModelPrice(pricebookID, info),
		GroupRatio:          info.PriceData.GroupRatioInfo.GroupRatio,
		ModelRatio:          info.PriceData.ModelRatio,
		OtherRatios:         info.PriceData.OtherRatios,
		OriginModelName:     info.OriginModelName,
		PerCallBilling:      common.StringsContains(constant.TaskPricePatches, info.OriginModelName) || info.PriceData.UsePrice,
		PreConsumed:         !info.PriceData.FreeModel,
	}
	if value, ok := c.Get("wand_video_billing"); ok {
		if billing, ok := value.(*relaycommon.WandVideoBilling); ok && billing != nil {
			copy := *billing
			task.PrivateData.BillingContext.WandVideoBilling = &copy
		}
	}
	if details, ok := c.Get("video_second_billing"); ok {
		if values, ok := details.(map[string]any); ok {
			task.PrivateData.BillingContext.VideoSecondBilling = values
		}
	}
	return task
}
func PrepareVideoTask(c *gin.Context, info *relaycommon.RelayInfo, platform constant.TaskPlatform) error {
	return prepareVideoTask(c, info, platform, nil)
}

func PrepareVideoTaskWithPlan(c *gin.Context, info *relaycommon.RelayInfo, platform constant.TaskPlatform, plan *model.VideoSubmitPlan) error {
	if plan == nil {
		return errors.New("deferred video plan missing")
	}
	return prepareVideoTask(c, info, platform, plan)
}

func prepareVideoTask(c *gin.Context, info *relaycommon.RelayInfo, platform constant.TaskPlatform, plan *model.VideoSubmitPlan) error {
	submission := VideoSubmissionFromContext(c)
	if submission == nil {
		return nil
	}
	task := snapshotVideoTask(c, info, platform)
	if info.PriceData.FreeModel {
		task.Quota = 0
	}
	reserve := model.ReserveVideoTask
	if plan != nil {
		task.PrivateData.ReferenceVideoObjectKeys = append([]string(nil), info.ReferenceVideoObjectKeys...)
		if len(info.ReferenceMediaKinds) > 0 {
			task.PrivateData.ReferenceMediaKinds = append([]string(nil), info.ReferenceMediaKinds...)
		}
		task.PrivateData.ResultObjectKey = info.ManagedVideoObjectKey
		task.PrivateData.ExternalVideoOutput = info.ExternalVideoOutput
		task.PrivateData.DirectVideoDelivery = task.PrivateData.DirectVideoDelivery || info.DirectVideoDelivery
		reserve = func(ctx context.Context, id string, task *model.Task, preference, order string) error {
			return model.ReserveVideoTaskWithPlan(ctx, id, task, preference, order, plan)
		}
	}
	if existingID := c.GetInt64(OnlineVideoExistingTaskKey); existingID > 0 {
		task.ID = existingID
		reserve = model.ReserveOnlineVideoTask
		if plan != nil {
			reserve = func(ctx context.Context, id string, task *model.Task, preference, order string) error {
				return model.ReserveOnlineVideoTaskWithPlan(ctx, id, task, preference, order, plan)
			}
		}
	}
	if err := reserve(c.Request.Context(), submission.ID, task, info.UserSetting.BillingPreference, common.NormalizeSubscriptionConsumeOrder(info.UserSetting.SubscriptionConsumeOrder)); err != nil {
		return err
	}
	submission.TaskID = task.ID
	c.Set(videoReservedTaskKey, task)
	info.FinalPreConsumedQuota = task.Quota
	info.WalletPreConsumed = task.PrivateData.WalletPreConsumed
	info.SubscriptionPreConsumed = task.PrivateData.SubscriptionPreConsumed
	info.SubscriptionId = task.PrivateData.SubscriptionId
	info.BillingSource = task.PrivateData.BillingSource
	logCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := PublishVideoSubmissionLogs(logCtx, submission.ID); err != nil {
		common.SysLog("video_submission_log_pending")
	}
	return nil
}
func MarkVideoDispatch(c *gin.Context, info *relaycommon.RelayInfo) error {
	task := ReservedVideoTask(c)
	if task == nil {
		return nil
	}
	task.PrivateData.VideoDispatchStarted = true
	if info != nil && (constant.IsMPSTaskPlatform(task.Platform) ||
		info.ChannelType == constant.ChannelTypeHiggsfield ||
		info.ChannelType == constant.ChannelTypeSandAI ||
		info.ChannelType == constant.ChannelTypeKlingV4 ||
		ratio_setting.IsTokenHubMagiRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) ||
		ratio_setting.IsTokenHubPrevisRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) ||
		ratio_setting.IsVODMagiRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) ||
		ratio_setting.IsVODKlingRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) ||
		ratio_setting.IsVODPixVerseRoute(info.ChannelType, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) ||
		task.Platform == constant.TaskPlatformTokenHub3D) && strings.TrimSpace(info.ApiKey) != "" {
		task.PrivateData.Key = info.ApiKey
	}
	task.PrivateData.ReferenceVideoObjectKeys = append([]string(nil), info.ReferenceVideoObjectKeys...)
	if len(info.ReferenceMediaKinds) > 0 {
		task.PrivateData.ReferenceMediaKinds = append([]string(nil), info.ReferenceMediaKinds...)
	}
	task.PrivateData.ResultObjectKey = info.ManagedVideoObjectKey
	task.PrivateData.ExternalVideoOutput = info.ExternalVideoOutput
	if info != nil {
		if info.ChannelMeta != nil {
			task.PrivateData.DirectVideoDelivery = info.DirectVideoDelivery
		} else if info.DirectVideoDelivery {
			task.PrivateData.DirectVideoDelivery = true
		}
	}
	if err := model.MarkVideoTaskDispatched(c.Request.Context(), task); err != nil {
		return err
	}
	c.Set(VideoSubmissionSentKey, true)
	return nil
}
func AcceptVideoTask(c *gin.Context, info *relaycommon.RelayInfo, upstreamID string, data []byte, quota int) error {
	task := ReservedVideoTask(c)
	if task == nil {
		return errors.New("video reservation missing")
	}
	if task.PrivateData.VideoFaceFallback != nil {
		quota = task.Quota
	}
	// A signed callback can publish this exact identity before a slow
	// synchronous response arrives. That is the same acceptance, not a fence
	// violation, so it must not surface to the caller as a failure. Acceptance
	// cannot re-run, so a quota this caller would have applied differently is
	// reported instead of being dropped in silence; the terminal charge is
	// re-derived at settlement either way.
	if accepted, quotaMatches := model.VideoTaskAcceptanceState(task.ID, upstreamID, quota); accepted {
		if !quotaMatches {
			common.SysError("video acceptance after callback carried a different quota for task " + task.TaskID)
		}
		return nil
	}
	task.PrivateData.VideoAcceptanceQuota = common.GetPointer(quota)
	task.PrivateData.UpstreamTaskID = upstreamID
	if execPool := relaycommon.NormalizeSelfHostedExecPool(common.GetContextKeyString(c, constant.ContextKeyExecPool)); execPool != "" {
		task.PrivateData.ExecPool = execPool
	}
	task.Data = data
	acceptedBilling := snapshotVideoTask(c, info, task.Platform).PrivateData.BillingContext
	if task.PrivateData.VideoFaceFallback != nil {
		acceptedBilling = task.PrivateData.BillingContext
	}
	if frozen := task.PrivateData.BillingContext; frozen != nil && frozen.VideoSecondBilling != nil {
		acceptedBilling.VideoSecondBilling = frozen.VideoSecondBilling
	}
	if frozen := task.PrivateData.BillingContext; frozen != nil && frozen.WandVideoBilling != nil {
		copy := *frozen.WandVideoBilling
		acceptedBilling.WandVideoBilling = &copy
	}
	if frozen := task.PrivateData.BillingContext; frozen != nil && frozen.DowngradeModelPrice > 0 {
		acceptedBilling.DowngradeModelPrice = frozen.DowngradeModelPrice
	}
	task.PrivateData.VideoAcceptanceBillingContext = acceptedBilling
	task.PrivateData.BillingContext = task.PrivateData.VideoAcceptanceBillingContext
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if task.PrivateData.VideoFaceFallback != nil {
		if err := model.AttachVideoFaceFallbackAcceptance(ctx, task); err != nil {
			return err
		}
	} else if batchID := c.GetString(VideoBatchContextKey); batchID != "" {
		// A batch position is associated through its own item row, not through the
		// submission's single task column.
		if err := model.AttachVideoBatchTaskAcceptance(ctx, batchID, task, quota); err != nil {
			return err
		}
	} else if err := model.AttachVideoTaskAcceptance(ctx, VideoSubmissionFromContext(c).ID, task, quota); err != nil {
		return err
	}
	if err := PublishVideoSubmissionLogs(ctx, VideoSubmissionFromContext(c).ID); err != nil {
		common.SysLog("video_submission_log_pending")
	}
	return nil
}

// IsDefiniteVideoCreateRejection reports statuses that prove the provider
// refused the request. 408 and 5xx stay ambiguous so a paid reservation is
// never refunded or replayed on a guess.
func IsDefiniteVideoCreateRejection(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired,
		http.StatusForbidden, http.StatusNotFound, http.StatusRequestEntityTooLarge,
		http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return true
	}
	return false
}

// Once dispatch started, only an explicit rejection establishes non-acceptance.
// Transport errors, 408, 5xx and malformed successful responses stay unknown.
func FinishFailedVideoSubmit(c *gin.Context, reason string) {
	task := ReservedVideoTask(c)
	if task == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	diagnostic := videoProviderDiagnostic(c)
	if diagnostic == "" {
		diagnostic = reason
	}
	if task.PrivateData.FailureErrorCode == "" {
		if code := extractTaskJSONErrorCode(diagnostic); code != "" {
			task.PrivateData.FailureErrorCode = code
		}
	}
	if len(diagnostic) > 8192 {
		diagnostic = diagnostic[:8192]
	}
	task.PrivateData.VideoSubmissionDiagnostic = diagnostic
	task.PrivateData.VideoSubmissionHTTPStatus = c.GetInt(VideoProviderStatusKey)
	if c.GetBool(VideoSubmissionSentKey) && !c.GetBool("video_submission_rejected") {
		c.Set(VideoSubmissionUnknownKey, true)
		err := model.PersistVideoSubmissionUnknown(ctx, task)
		if err != nil {
			common.SysLog("video_submission_unknown_write_failed")
		}
		return
	}
	rejectedReason := strings.TrimSpace(reason)
	if rejectedReason == "" || rejectedReason == "unavailable" {
		rejectedReason = taskcommon.DefaultString(diagnostic, "Video submission was not accepted.")
	}
	if err := finishRejectedVideoTask(ctx, task, rejectedReason); err != nil {
		c.Set(VideoSubmissionUnknownKey, true)
		common.SysLog("video_submission_refund_failed")
	}
}

// Both a live rejection and a recovered rejection use the same money and media
// lifecycle. CompleteTaskBilling fences the attempt as well as the status.
func finishRejectedVideoTask(ctx context.Context, task *model.Task, reason string) error {
	from := task.Status
	task.Status = model.TaskStatusFailure
	task.Progress = "100%"
	task.FinishTime = time.Now().Unix()
	// The task record is what an operator reads, so it keeps the provider's own
	// words when the relay recorded them. The caller's message is already
	// localized, so it must never be the only thing stored for a translation we
	// made up on the caller's behalf.
	task.FailReason = reason
	if task.PrivateData.FailureErrorCode == "" {
		if code := extractTaskJSONErrorCode(task.PrivateData.VideoSubmissionDiagnostic); code != "" {
			task.PrivateData.FailureErrorCode = code
		} else if code := extractTaskJSONErrorCode(reason); code != "" {
			task.PrivateData.FailureErrorCode = code
		} else if relaycommon.IsUpstreamMediaPolicyError(reason, "") {
			if code := sanitizePublicTaskErrorCode(reason); code != "" {
				task.PrivateData.FailureErrorCode = code
			}
		}
	}
	result, err := model.CompleteTaskBillingContext(ctx, task, from, 0, true)
	if err != nil {
		return err
	}
	// Reservation and its usage projection were committed before dispatch.
	RecordTaskBillingCommit(ctx, task, result, "video submission rejected")
	// A batch shares one set of reference objects across its positions, so the
	// media is released when the batch no longer needs it — not by the first
	// position that fails while its siblings still read the same objects.
	if result.Won {
		ReleaseTaskReferenceVideos(ctx, task)
	}
	return nil
}
func IsTeamFundingForbidden(err error) bool {
	return errors.Is(err, model.ErrBeefTVTeamModelExcluded) ||
		errors.Is(err, model.ErrBeefTVTeamMemberFrozen) ||
		errors.Is(err, model.ErrBeefTVTeamInactive) ||
		errors.Is(err, model.ErrBeefTVTeamMemberNotFound) ||
		errors.Is(err, model.ErrBeefTVTeamNotFound)
}

func IsVideoFundingInsufficient(err error) bool {
	return errors.Is(err, model.ErrInsufficientWalletQuota) ||
		errors.Is(err, model.ErrTokenQuotaInsufficient) ||
		errors.Is(err, model.ErrNoActiveSubscription) ||
		errors.Is(err, model.ErrSubscriptionQuotaInsufficient) ||
		errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient) ||
		errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded)
}

func VideoSubmissionError(err error) error {
	if IsTeamFundingForbidden(err) {
		return err
	}
	if errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient) || errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded) {
		return err
	}
	if IsVideoFundingInsufficient(err) {
		return fmt.Errorf("insufficient balance for this video request")
	}
	return errors.New("video submission is temporarily unavailable")
}

func RecoverVideoSubmissions(ctx context.Context) error {
	if err := recoverVideoFaceRejections(ctx); err != nil {
		return err
	}
	var rows []model.Task
	cutoff := time.Now().Add(-10 * time.Minute).Unix()
	if err := model.DB.WithContext(ctx).Select("id").Where("status = ? AND submit_time < ?", model.TaskStatusSubmitting, cutoff).Order("submit_time").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		task, result, err := model.RecoverStaleVideoSubmission(ctx, row.ID, cutoff)
		if err != nil {
			return err
		}
		if result.Won {
			RecordTaskBillingCommit(ctx, &task, result, "submission interrupted before dispatch")
			// Batch positions share their reference objects with their siblings, so
			// the batch releases them; a recovered position must not delete media
			// that is still in use.
			ReleaseTaskReferenceVideos(ctx, &task)
		}
	}
	if err := recoverUndispatchedVideoSubmits(ctx); err != nil {
		return err
	}
	if err := recoverUndispatchedVideoBatches(ctx); err != nil {
		return err
	}
	return RecoverVideoSubmissionLogs(ctx)
}

// Definite rejection recovery reruns routing, never the original POST. The
// marker survives query/transaction failures until a target plan is committed
// or the original rejection is finally refunded.
func recoverVideoFaceRejections(ctx context.Context) error {
	if videoFaceFallback == nil {
		return nil
	}
	var tasks []model.Task
	cast := "CAST(private_data AS TEXT)"
	if common.UsingMySQL {
		cast = "CAST(private_data AS CHAR)"
	}
	if err := model.DB.WithContext(ctx).
		Where("platform = ? AND status IN ? AND "+cast+" LIKE ?", "54", []model.TaskStatus{model.TaskStatusSubmitting, model.TaskStatusReconciling, model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress}, `%"video_face_rejection":%`).
		Order("id").Limit(100).Find(&tasks).Error; err != nil {
		return err
	}
	for i := range tasks {
		task := &tasks[i]
		code := task.PrivateData.VideoFaceRejection
		if !isSeedanceFallbackRejection(task, code) {
			continue
		}
		handled, err := TryVideoFaceFallback(ctx, task, code)
		if err != nil {
			common.SysLog("seedance face fallback recovery pending task=" + task.TaskID)
			continue
		}
		if !handled {
			if err := finishRejectedVideoTask(ctx, task, taskcommon.DefaultString(task.PrivateData.VideoSubmissionDiagnostic, code)); err != nil {
				common.SysLog("seedance face rejection refund pending task=" + task.TaskID)
			}
		}
	}
	return nil
}

// VideoBatchDispatcher is the in-process sender. Service owns the schedule and
// the recovery policy; the relay owns how a position is sent, so it registers
// itself here instead of service importing relay.
var VideoBatchDispatcher func(ctx context.Context, batchID string)

// RegisterVideoBatchDispatcher wires the sender once at start-up.
func RegisterVideoBatchDispatcher(dispatch func(ctx context.Context, batchID string)) {
	VideoBatchDispatcher = dispatch
}

// VideoSubmitDispatcher enqueues one reserved single-video plan onto the
// bounded in-process sender. Service owns the recovery sweep; relay owns the call.
var VideoSubmitDispatcher func(taskID int64)

// RegisterVideoSubmitDispatcher wires the single-video sender once at start-up.
func RegisterVideoSubmitDispatcher(dispatch func(taskID int64)) {
	VideoSubmitDispatcher = dispatch
}

// recoverUndispatchedVideoSubmits finishes a reserved video whose caller already
// received a local receipt. The plan claim is the fence against a second send.
func recoverUndispatchedVideoSubmits(ctx context.Context) error {
	if VideoSubmitDispatcher == nil {
		return nil
	}
	if model.DB == nil || !model.DB.WithContext(ctx).Migrator().HasTable(&model.VideoSubmitPlan{}) {
		return nil
	}
	ids, err := model.UndispatchedVideoSubmitTaskIDs(ctx, 8)
	if err != nil {
		return err
	}
	for _, id := range ids {
		VideoSubmitDispatcher(id)
	}
	return nil
}

// recoverUndispatchedVideoBatches finishes what an accepted batch still owes.
// The receipt is durable before any provider call, so a process that dies in
// between would otherwise leave paid positions that only the stale sweep ever
// touches — after the caller already holds a 202.
func recoverUndispatchedVideoBatches(ctx context.Context) error {
	if VideoBatchDispatcher == nil {
		return nil
	}
	ids, err := model.UndispatchedVideoBatchIDs(ctx, 4)
	if err != nil {
		return err
	}
	for _, id := range ids {
		// Sending is bounded and may outlive this read deadline, so the goroutine
		// gets its own deadline derived from the caller's context (values kept,
		// cancellation detached); the dispatch fence keeps a second sweep from
		// sending the same position.
		go func(batchID string) {
			dispatchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), videoBatchDispatchTimeout)
			defer cancel()
			VideoBatchDispatcher(dispatchCtx, batchID)
		}(id)
	}
	return nil
}

// videoBatchDispatchTimeout bounds one sweep's dispatch before the next minute
// picks the batch up again.
const videoBatchDispatchTimeout = 5 * time.Minute
