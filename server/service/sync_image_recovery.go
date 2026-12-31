package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
	"gorm.io/gorm/clause"
)

var ErrRecoveredImageExpired = errors.New("original image response expired")

const SyncImageWait = 8 * time.Minute
const syncImageExecutionLimit = 10 * time.Minute

// Query only: implementations must never invoke an upstream create operation.
// A nil body/failure means pending. Query/transport errors are never failures.
var ResumeSyncImage func(context.Context, *model.Task, *model.Channel) ([]byte, *types.NewAPIError, error)

func IsDurableSyncImage(info *relaycommon.RelayInfo) bool {
	if info == nil || info.IsPlayground || info.TokenId <= 0 || info.Billing != nil {
		return false
	}
	if info.ChannelMeta != nil {
		return (info.RelayFormat == "" || info.RelayFormat == types.RelayFormatOpenAIImage) &&
			((info.ApiType == constant.APITypeTencent && strings.HasPrefix(info.ApiKey, "vod|")) ||
				info.ApiType == constant.APITypeKlingV4 ||
				(info.ApiType == constant.APITypeAli && constant.IsAliDashScopeAsyncImageProtocol(info.ChannelType, info.OriginModelName, info.UpstreamModelName, info.ChannelSetting.AliImageProtocol)))
	}
	return info.RelayFormat == types.RelayFormatOpenAIImage && info.PreConsumeDurableSyncImage
}

func DurableSyncImageReservationError(c *gin.Context, info *relaycommon.RelayInfo, err error) *types.NewAPIError {
	if IsTeamFundingForbidden(err) {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	if IsVideoFundingInsufficient(err) {
		if errors.Is(err, model.ErrTokenQuotaInsufficient) {
			return insufficientQuotaAPIError(c)
		}
		status := insufficientBillingStatus(info)
		if errors.Is(err, model.ErrBeefTVTeamQuotaInsufficient) || errors.Is(err, model.ErrBeefTVTeamMemberLimitExceeded) {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		var pooledInsufficient *model.BillingReservationInsufficientError
		if errors.As(err, &pooledInsufficient) {
			if pooledInsufficient.Preference == "subscription_only" {
				return types.NewErrorWithStatusCode(
					errors.New(i18n.T(c, i18n.MsgBillingSubscriptionOnlyInsufficient, map[string]any{
						"SubscriptionAvailable": logger.FormatQuota(int(pooledInsufficient.SubscriptionAvailable)),
						"Required":              logger.FormatQuota(int(pooledInsufficient.Required)),
					})),
					types.ErrorCodeInsufficientUserQuota,
					status,
					types.ErrOptionWithSkipRetry(),
					types.ErrOptionWithNoRecordErrorLog(),
				)
			}
			return types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgBillingPooledInsufficient, map[string]any{
					"SubscriptionAvailable": logger.FormatQuota(int(pooledInsufficient.SubscriptionAvailable)),
					"WalletAvailable":       logger.FormatQuota(int(pooledInsufficient.WalletAvailable)),
					"Required":              logger.FormatQuota(int(pooledInsufficient.Required)),
					"Shortfall":             logger.FormatQuota(int(pooledInsufficient.Shortfall)),
				})),
				types.ErrorCodeInsufficientUserQuota,
				status,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		switch {
		case errors.Is(err, model.ErrNoActiveSubscription), errors.Is(err, model.ErrSubscriptionQuotaInsufficient):
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgBillingSubscriptionInsufficient, map[string]any{"Error": err.Error()})), types.ErrorCodeInsufficientUserQuota, status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		default:
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgBillingWalletInsufficientRace, map[string]any{"Error": err.Error()})), types.ErrorCodeInsufficientUserQuota, status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
	}
	return types.NewErrorWithStatusCode(errors.New("cannot reserve original image task"), types.ErrorCodeUpdateDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

func ReserveSyncImage(c *gin.Context, info *relaycommon.RelayInfo, config model.ImageRecovery) (*model.Task, model.VideoPoll, error) {
	config.MediaProtocol = info.ImageMediaProtocol
	if config.MediaProtocol == constant.ManagedMediaProtocolV1 {
		config.ResultFormat = "url"
	}
	if config.MediaProtocol == "" && c.GetHeader("X-BeefAPI-Require-Stable-Image") == "1" && info.TokenGroup == "workbuddy" && IsImageRedirectMode(ImageDeliveryMode()) {
		if config.OutputCount != 1 {
			return nil, model.VideoPoll{}, errors.New("stable image response requires one output")
		}
		config.ResultFormat = "b64_json"
	}
	snapshot := NewOnlineExperienceTaskPricingSnapshot(info.PriceData)
	if snapshot.OtherRatios == nil {
		snapshot.OtherRatios = map[string]float64{}
	}
	snapshot.OtherRatios["n"] = float64(config.OutputCount)
	quota, err := calculateOnlineExperienceImageActualQuota(snapshot, dto.Usage{PromptTokens: 1, TotalTokens: 1})
	if err != nil {
		return nil, model.VideoPoll{}, err
	}
	encoded, err := common.Marshal(snapshot)
	if err != nil {
		return nil, model.VideoPoll{}, err
	}
	config.Pricing = string(encoded)
	config.RequestID = info.RequestId
	task := model.InitTask(constant.TaskPlatformSyncImage, info)
	task.Action = constant.GptImageActionGenerate
	if strings.HasSuffix(c.Request.URL.Path, "/edits") {
		task.Action = constant.GptImageActionEdit
	}
	task.Quota = int(quota)
	task.PrivateData.TokenId = info.TokenId
	task.PrivateData.MediaDispatchStarted = true
	task.PrivateData.MediaDispatchStartedAt = time.Now().Unix()
	task.PrivateData.DirectImageDelivery = ShouldUseDirectImageDelivery(c, info) &&
		!strings.EqualFold(strings.TrimSpace(config.ResultFormat), "b64_json")
	task.PrivateData.ImageRecovery = &config
	task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: info.OriginModelName, PerCallBilling: true, PreConsumed: quota > 0}
	preference := common.NormalizeBillingPreference(info.UserSetting.BillingPreference)
	pool := operation_setting.IsSubscriptionPoolEnabledForUser(info.UserId) && !info.ForcePreConsume
	fallback := operation_setting.GetQuotaSetting().EnableSubscriptionWalletFallback && !info.ForcePreConsume
	policy := model.ImageFundingPolicy{Pooled: pool && (preference == "subscription_only" || preference == "wallet_first" || (preference == "subscription_first" && fallback)), Composite: preference == "subscription_first" && fallback}
	poll, err := model.ReserveImageTask(c.Request.Context(), task, c.GetString("image_submission_id"), preference, common.NormalizeSubscriptionConsumeOrder(info.UserSetting.SubscriptionConsumeOrder), time.Now().Add(syncImageExecutionLimit).UnixMilli(), policy)
	if err != nil {
		return nil, model.VideoPoll{}, err
	}
	c.Set("durable_sync_image", true)
	c.Header("X-Image-Job-Id", task.TaskID)
	c.Header("Location", "/v1/images/jobs/"+task.TaskID)
	ObserveOnlineImageIdentity(c, task.TaskID, task.UserId)
	return task, *poll, nil
}

// Persist the response and either legacy inline bytes or verified immutable
// object locators before the financial terminal CAS. A storage failure leaves
// the original task pollable and funded, without submitting a new generation.
type durableImageResult struct {
	Response []byte                 `json:"response"`
	Images   []string               `json:"images,omitempty"`
	Objects  []GeneratedImageObject `json:"objects,omitempty"`
	Direct   bool                   `json:"direct,omitempty"`
}

const maxSyncImageOutputs = 64

type terminalSyncImageError struct {
	publicMessage string
	cause         error
}

func (e *terminalSyncImageError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.publicMessage
}

func (e *terminalSyncImageError) Unwrap() error { return e.cause }

func newTerminalSyncImageError(publicMessage string, cause error) error {
	return &terminalSyncImageError{publicMessage: publicMessage, cause: cause}
}

func classifyTerminalSyncImageError(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var terminal *terminalSyncImageError
	if errors.As(err, &terminal) {
		return terminal.publicMessage, true
	}
	if errors.Is(err, errGeneratedImageStoredIntegrity) {
		return "图片存储完整性校验失败，原预扣已退回", true
	}
	if errors.Is(err, imagefetch.ErrTooLarge) {
		return "生成的图片文件超过当前存储上限，原预扣已退回", true
	}
	if errors.Is(err, imagefetch.ErrNotImage) || errors.Is(err, errVideoReferenceUploadFormat) || errors.Is(err, errVideoReferenceUploadMismatch) {
		return "生成的图片格式或内容校验未通过，原预扣已退回", true
	}
	var transfer *videoTransferError
	if errors.As(err, &transfer) {
		switch transfer.Code {
		case "source_too_large":
			return "生成的图片文件超过当前存储上限，原预扣已退回", true
		case "source_redirect_invalid":
			return "生成的图片源地址跳转不受支持，原预扣已退回", true
		case "source_invalid":
			// Only treat source_invalid as terminal when the upstream source
			// returned 200 with invalid headers/MIME/size (or no transient
			// upstream HTTP status was reported). Transient 404/429/5xx stays retryable.
			if transfer.SourceStatus == 0 || transfer.SourceStatus == http.StatusOK {
				return "生成的图片格式或响应头校验未通过，原预扣已退回", true
			}
		}
	}
	return "", false
}

func syncImageOutputCap(task *model.Task) int {
	requested := 0
	if task != nil && task.PrivateData.ImageRecovery != nil && task.PrivateData.ImageRecovery.OutputCount > 0 {
		requested = task.PrivateData.ImageRecovery.OutputCount
	}
	if requested*2 > maxSyncImageOutputs {
		return requested * 2
	}
	return maxSyncImageOutputs
}

func CompleteSyncImage(ctx context.Context, task *model.Task, body []byte) error {
	var response dto.ImageResponse
	if common.Unmarshal(body, &response) != nil || len(response.Data) == 0 {
		return newTerminalSyncImageError("上游返回的图片结果格式异常，原预扣已退回", errors.New("invalid image recovery response"))
	}
	if len(response.Data) > syncImageOutputCap(task) {
		return newTerminalSyncImageError("上游返回的图片数量超出系统安全上限，原预扣已退回", errors.New("image recovery output count exceeds safety cap"))
	}
	allDirectURLs := len(response.Data) > 0
	for _, item := range response.Data {
		if strings.TrimSpace(item.B64Json) != "" || !IsDirectUpstreamImageURL(strings.TrimSpace(item.Url)) {
			allDirectURLs = false
			break
		}
	}
	directMode := task.PrivateData.DirectImageDelivery && allDirectURLs
	if task.PrivateData.ImageRecovery != nil && task.PrivateData.ImageRecovery.MediaProtocol == constant.ManagedMediaProtocolV1 {
		if !directMode && !COSImageTransferEnabled() {
			return errors.New("direct-media recovery storage is unavailable")
		}
		if err := ValidateDirectImageResponse(body); err != nil {
			return newTerminalSyncImageError("上游直连图片响应不符合协议要求，原预扣已退回", err)
		}
	}
	response.Created = task.SubmitTime
	canonicalBody, err := sjson.SetBytes(body, "created", task.SubmitTime)
	if err != nil {
		return err
	}
	saved := durableImageResult{Response: canonicalBody}
	if directMode {
		saved.Direct = true
	} else {
		for index, item := range response.Data {
			if COSImageTransferEnabled() {
				identity := fmt.Sprintf("task:%s:output:%d", task.TaskID, index)
				var object GeneratedImageObject
				if item.B64Json != "" {
					payload := decodeSyncImageBase64(item.B64Json)
					if payload == nil {
						return newTerminalSyncImageError("上游返回的图片内容校验未通过，原预扣已退回", imagefetch.ErrNotImage)
					}
					object, err = storeGeneratedAnyImageBytes(ctx, payload.body, payload.contentType, identity, ObjectKindTransientImage)
				} else {
					object, err = storeGeneratedImageURL(ctx, item.Url, identity)
				}
				if err != nil {
					return fmt.Errorf("image recovery transfer failed: %w", err)
				}
				saved.Objects = append(saved.Objects, object)
				// Preserve provider fields/usage/layers while removing volatile URLs
				// and image bodies from the durable response metadata.
				for _, field := range []string{"b64_json", "url"} {
					saved.Response, err = sjson.DeleteBytes(saved.Response, fmt.Sprintf("data.%d.%s", index, field))
					if err != nil {
						return err
					}
				}
				recordGeneratedImageTransfer(object)
				continue
			}
			var payload *syncImagePayload
			if item.B64Json != "" {
				payload = decodeSyncImageBase64(item.B64Json)
				if payload == nil {
					return newTerminalSyncImageError("上游返回的图片内容校验未通过，原预扣已退回", imagefetch.ErrNotImage)
				}
			} else {
				var dlErr error
				payload, dlErr = downloadSyncImageURLWithError(ctx, item.Url)
				if errors.Is(dlErr, imagefetch.ErrTooLarge) || errors.Is(dlErr, imagefetch.ErrNotImage) {
					return fmt.Errorf("image recovery download failed: %w", dlErr)
				}
			}
			if payload == nil {
				return errors.New("image recovery download failed")
			}
			saved.Images = append(saved.Images, base64.StdEncoding.EncodeToString(payload.body))
			// Store image bytes once; inline requests must not halve receipt capacity.
			if item.B64Json != "" {
				saved.Response, err = sjson.DeleteBytes(saved.Response, "data."+fmt.Sprint(index)+".b64_json")
				if err != nil {
					return err
				}
			}
		}
	}
	encoded, err := common.Marshal(saved)
	if err != nil {
		return err
	}
	if int64(len(encoded)) > MaxImageReceiptBytes {
		return newTerminalSyncImageError("生成的图片结果超过当前存储上限，原预扣已退回", errors.New("image recovery result exceeds storage limit"))
	}
	// Identical results reuse a content-addressed receipt. A repaired image has
	// a new locator; losing/orphan receipts retain the existing expiry cleanup.
	sum := sha256.Sum256(encoded)
	key := "image-recovery/" + task.TaskID + "/" + hex.EncodeToString(sum[:]) + ".json"
	// Reuse the existing receipt-retention owner, including orphan collection
	// after a failed result write or a losing terminal CAS. This identity cannot
	// collide with an authenticated submission claim.
	receiptID := sha256.Sum256([]byte("sync-image-result:" + task.TaskID + ":" + hex.EncodeToString(sum[:])))
	if mediaStorageBackend == mediaStorageBackendCOS {
		key, err = BuildCOSObjectKey(ObjectKindImageReceipt, receiptID[:16])
		if err != nil {
			return err
		}
	}
	receipt := model.ImageSubmission{ID: hex.EncodeToString(receiptID[:]), OwnerNonce: "result", RequestHash: "result", RequestID: task.PrivateData.ImageRecovery.RequestID, CreatedAt: time.Now().Unix(), StorageKey: key, ResponseCode: 200, ResponseType: "application/json"}
	if err = model.DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"created_at", "storage_key"})}).Create(&receipt).Error; err != nil {
		return err
	}
	if _, err = GetArtifactObjectStore().Put(ctx, key, bytes.NewReader(encoded), "application/json"); err != nil {
		return errors.New("image recovery storage failed")
	}
	reader, _, err := GetArtifactObjectStore().Get(ctx, key)
	if err != nil {
		return errors.New("image recovery readback failed")
	}
	verified, readErr := io.ReadAll(io.LimitReader(reader, MaxImageReceiptBytes+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || !bytes.Equal(verified, encoded) {
		return errors.New("image recovery readback mismatch")
	}
	var current model.Task
	if err = model.DB.WithContext(ctx).First(&current, task.ID).Error; err != nil {
		return err
	}
	if current.PrivateData.BillingState == model.TaskBillingRefunded {
		return errors.New("refunded image requires explicit recovery; no retrospective charge")
	}
	snapshot, err := decodeOnlineExperienceTaskPricingSnapshot(current.PrivateData.ImageRecovery.Pricing)
	if err != nil {
		return err
	}
	if snapshot.OtherRatios == nil {
		snapshot.OtherRatios = map[string]float64{}
	}
	snapshot.OtherRatios["n"] = float64(len(response.Data))
	quota, err := calculateOnlineExperienceImageActualQuota(snapshot, dto.Usage{PromptTokens: 1, TotalTokens: 1})
	if err != nil {
		return err
	}
	from := current.Status
	current.Status = model.TaskStatusSuccess
	current.Progress = "100%"
	current.FinishTime = time.Now().Unix()
	current.FailReason = ""
	current.PrivateData.ResultObjectKey = key
	current.Data, _ = common.Marshal(map[string]any{"image_count": len(response.Data)})
	won, err := FinalizeTaskBilling(ctx, &current, from, int(quota), "图片生成完成")
	if err != nil {
		return err
	}
	if !won {
		return model.DB.WithContext(ctx).First(task, task.ID).Error
	}
	*task = current
	for _, object := range saved.Objects {
		_ = storeSyncImageArtifact(ctx, task, &syncImagePayload{managedKey: object.Key, contentType: object.ContentType})
	}
	for _, encoded := range saved.Images {
		if payload := decodeSyncImageBase64(encoded); payload != nil {
			_ = storeSyncImageArtifact(ctx, task, payload)
		}
	}
	NotifyMediaWebhookWorker()
	return nil
}

func FailSyncImage(ctx context.Context, task *model.Task, failure *types.NewAPIError) error {
	return FailSyncImageWithInfo(ctx, task, nil, failure)
}

func FailSyncImageWithInfo(ctx context.Context, task *model.Task, info *relaycommon.RelayInfo, failure *types.NewAPIError) error {
	var current model.Task
	if err := model.DB.WithContext(ctx).First(&current, task.ID).Error; err != nil {
		return err
	}
	from := current.Status
	current.Status = model.TaskStatusFailure
	current.Progress = "100%"
	current.FinishTime = time.Now().Unix()
	reason, failCode := syncImageFailReasonWithInfo(info, failure)
	current.FailReason = reason
	if failCode != "" {
		current.PrivateData.FailureErrorCode = failCode
	}
	if failure != nil && failure.OriginalErr != nil {
		detail := strings.TrimSpace(relaycommon.SanitizePollFailureReason(failure.OriginalErr.Error()))
		if runes := []rune(detail); len(runes) > 400 {
			detail = string(runes[:400]) + "…"
		}
		if detail != "" {
			common.SysLog(fmt.Sprintf("sync_image_failed task=%s channel=%d code=%s detail=%s", current.TaskID, current.ChannelId, failCode, detail))
		}
	}
	won, err := FinalizeTaskBilling(ctx, &current, from, 0, "图片生成失败，退还原预扣")
	if err != nil {
		return err
	}
	if !won {
		return model.DB.WithContext(ctx).First(task, task.ID).Error
	}
	*task = current
	NotifyMediaWebhookWorker()
	return nil
}

func PollSyncImage(ctx context.Context, task *model.Task, ch *model.Channel) error {
	if task.PrivateData.ImageRecovery == nil {
		return errors.New("image recovery snapshot missing")
	}
	if task.PrivateData.UpstreamTaskID == "" {
		return errors.New("image acceptance requires reconciliation")
	}
	if task.Platform == constant.TaskPlatformOnlineImage {
		if ResumeSyncImage == nil {
			return errors.New("image recovery query unavailable")
		}
		return pollOnlineImage(ctx, task, ch)
	}
	if ResumeSyncImage == nil {
		return errors.New("image recovery query unavailable")
	}
	body, failure, err := ResumeSyncImage(ctx, task, ch)
	if err != nil {
		return err
	}
	if failure != nil {
		return FailSyncImage(ctx, task, failure)
	}
	if len(body) == 0 {
		return nil
	}
	if err := CompleteSyncImage(ctx, task, body); err != nil {
		if reason, terminal := classifyTerminalSyncImageError(err); terminal {
			return FailSyncImage(ctx, task, types.NewOpenAIError(errors.New(reason), types.ErrorCodeBadResponse, http.StatusBadGateway))
		}
		return err
	}
	return nil
}

func ReadDurableImageResult(ctx context.Context, task *model.Task, format string) ([]byte, error) {
	if task.PrivateData.ImageRecovery != nil && task.PrivateData.ImageRecovery.MediaProtocol == constant.ManagedMediaProtocolV1 {
		format = "url"
	}
	if task.FinishTime > 0 && time.Since(time.Unix(task.FinishTime, 0)) > ImageReceiptRetention {
		return nil, ErrRecoveredImageExpired
	}
	if task.Status != model.TaskStatusSuccess || task.PrivateData.ImageRecovery == nil || task.PrivateData.ResultObjectKey == "" {
		return nil, errors.New("image result not ready")
	}
	reader, _, err := GetArtifactObjectStore().Get(ctx, task.PrivateData.ResultObjectKey)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var saved durableImageResult
	if err = common.DecodeJson(io.LimitReader(reader, MaxImageReceiptBytes+1), &saved); err != nil {
		return nil, err
	}
	var response dto.ImageResponse
	if err = common.Unmarshal(saved.Response, &response); err != nil {
		return nil, err
	}
	if len(saved.Objects) != 0 {
		return readGeneratedImageReceipt(ctx, saved, len(response.Data), format)
	}
	if saved.Direct && len(saved.Images) == 0 {
		if format == "b64_json" || !IsDirectImageDeliveryBody(saved.Response) {
			return nil, errors.New("stored direct image response invalid")
		}
		return saved.Response, nil
	}
	if len(response.Data) != len(saved.Images) || len(saved.Images) == 0 {
		return nil, errors.New("stored image response invalid")
	}
	for index, encoded := range saved.Images {
		if format != "b64_json" && response.Data[index].Url != "" {
			continue
		}
		prefix := "data." + fmt.Sprint(index)
		saved.Response, err = sjson.SetBytes(saved.Response, prefix+".b64_json", encoded)
		if err != nil {
			return nil, err
		}
		saved.Response, err = sjson.DeleteBytes(saved.Response, prefix+".url")
		if err != nil {
			return nil, err
		}
	}
	if format == "b64_json" {
		return saved.Response, nil
	}
	if IsImageRedirectMode(ImageDeliveryMode()) {
		deliveryCtx, cancelDelivery := StableOpenAIImageContext(ctx)
		defer cancelDelivery()
		base, parseErr := url.Parse(strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"))
		if parseErr == nil && base.Scheme == "https" && base.Host != "" && base.User == nil && base.RawQuery == "" && base.Fragment == "" {
			for index, encoded := range saved.Images {
				payload := decodeSyncImageBase64(encoded)
				if payload == nil {
					return nil, errors.New("stored image invalid")
				}
				sum := sha256.Sum256(payload.body)
				token, putErr := getImageDelivery().putRedirectWithContext(deliveryCtx, deliveryNamespaceOpenAIImage, ObjectKindTransientImage, payload.body, payload.contentType, sum)
				if putErr != nil {
					continue
				} // Same ordinary-client fallback as the sync adapter.
				saved.Response, err = sjson.SetBytes(saved.Response, "data."+fmt.Sprint(index)+".url", base.String()+"/v1/images/proxy?t="+url.QueryEscape(token))
				if err != nil {
					return nil, err
				}
				saved.Response, err = sjson.DeleteBytes(saved.Response, "data."+fmt.Sprint(index)+".b64_json")
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return saved.Response, nil
}

func WriteDurableImageReplay(c *gin.Context, taskID string) {
	var task model.Task
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if err := model.DB.WithContext(c.Request.Context()).Where("task_id = ? AND user_id = ?", taskID, userID).First(&task).Error; err != nil || task.PrivateData.ImageRecovery == nil || task.PrivateData.WalletMarket != c.GetString("token_site_scope") {
		c.AbortWithStatusJSON(404, gin.H{"error": gin.H{"code": "image_job_not_found", "message": "Image job not found."}})
		return
	}
	c.Header("Idempotency-Replayed", "true")
	if task.Status == model.TaskStatusSuccess {
		body, err := ReadDurableImageResult(c.Request.Context(), &task, task.PrivateData.ImageRecovery.ResultFormat)
		if err == nil {
			if !DirectImageMedia(c) {
				if task.PrivateData.DirectImageDelivery && IsDirectImageDeliveryBody(body) {
					c.Header(DirectImageDeliveryHeader, ImageDeliveryPreferenceDirect)
				} else if pref, prefErr := ImageDeliveryPreference(c); prefErr == nil && pref != "" {
					c.Header(DirectImageDeliveryHeader, ImageDeliveryPreferenceManaged)
				}
			}
			c.Data(200, "application/json", body)
			c.Abort()
			return
		}
		if errors.Is(err, ErrRecoveredImageExpired) {
			c.AbortWithStatusJSON(410, gin.H{"error": gin.H{"code": "image_result_expired", "message": "The saved response has expired; this key will not generate again."}})
			return
		}
		c.AbortWithStatusJSON(503, gin.H{"error": gin.H{"code": "image_result_unavailable", "message": "Cannot retrieve the original result. Retry with the same request key."}})
		return
	}
	WriteDurableImagePending(c, &task)
	c.Abort()
}

func WriteDurableImagePending(c *gin.Context, task *model.Task) {
	c.Header("Cache-Control", "no-store")
	c.Header("x-should-retry", "false")
	c.Header("X-Image-Job-Id", task.TaskID)
	c.Header("Location", "/v1/images/jobs/"+task.TaskID)
	if task.Status == model.TaskStatusSuccess {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "image_result_unavailable", "message": "图片已生成，但原结果暂时无法读取。请查询原任务，不要重新生成。", "task_id": task.TaskID, "poll_url": "/v1/images/jobs/" + task.TaskID}})
		return
	}
	if task.Status == model.TaskStatusFailure {
		zh := callerUsesChinese(i18n.GetLangFromContext(c))
		msg := strings.TrimSpace(task.PublicFailReasonForLang(zh))
		if msg == "" {
			msg = strings.TrimSpace(task.FailReason)
		}
		_, normCode := relaycommon.NormalizeTaskPublicErrorForLang(task.FailReason, task.PrivateData.FailureErrorCode, task.PrivateData.ReferenceMediaKinds, zh)
		if task.PrivateData.FailureErrorCode == "rate_limit_exceeded" || normCode == string(types.ErrorCodeUpstreamCrowded) {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"code": "rate_limit_exceeded", "message": msg, "task_id": task.TaskID}})
			return
		}
		c.JSON(422, gin.H{"error": gin.H{"code": "image_generation_failed", "message": msg, "task_id": task.TaskID}})
		return
	}
	c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "image_submission_pending", "message": "图片仍在处理，请查询原任务；不要重复生成。", "task_id": task.TaskID, "poll_url": "/v1/images/jobs/" + task.TaskID}})
}

// The terminal Task plus its active poll row is the durable outbox. Retrying
// this projection cannot debit/refund; the log DB's unique inbox key dedupes it.
func PublishSyncImageBillingLog(ctx context.Context, task *model.Task) error {
	if task.PrivateData.ImageRecovery == nil || task.Platform != constant.TaskPlatformSyncImage {
		return nil
	}
	if task.PrivateData.BillingState != model.TaskBillingSettled && task.PrivateData.BillingState != model.TaskBillingRefunded {
		return errors.New("image billing not terminal")
	}
	content := "图片生成完成"
	if task.PrivateData.BillingState == model.TaskBillingRefunded {
		content = "图片生成失败，原预扣已退回。"
	}
	other := map[string]any{"is_task": true, "task_id": task.TaskID, "billing_state": task.PrivateData.BillingState, "pre_consumed_quota": task.PrivateData.OriginalReservedQuota, "settled_quota": task.Quota, "funding_applied_delta": task.PrivateData.BillingAppliedDelta, "funding_request_id": task.PrivateData.FundingRequestID, "billing_source": task.PrivateData.BillingSource, "subscription_pre_consumed": task.PrivateData.SubscriptionPreConsumed, "wallet_pre_consumed": task.PrivateData.WalletPreConsumed, "billing_reservation_request_id": task.PrivateData.BillingReservationRequestID}
	if task.PrivateData.BillingShortfallQuota > 0 {
		other["billing_shortfall_quota"] = task.PrivateData.BillingShortfallQuota
	}
	if task.PrivateData.BillingSource == BillingSourceTeam && task.PrivateData.TeamID > 0 {
		other["team_id"] = task.PrivateData.TeamID
		if task.PrivateData.TeamPublicID != "" {
			other["team_public_id"] = task.PrivateData.TeamPublicID
		}
		if task.PrivateData.BillingState == model.TaskBillingSettled {
			other["team_quota_deducted"] = task.Quota
		} else {
			other["team_quota_deducted"] = 0
		}
	}
	chargedQuota := max(0, task.Quota-int(task.PrivateData.BillingShortfallQuota))
	return model.RecordTaskBillingLogOnce(model.RecordTaskBillingLogParams{
		UserId: task.UserId, LogType: model.LogTypeConsume, Content: content, ChannelId: task.ChannelId, ModelName: task.Properties.OriginModelName, Quota: chargedQuota, TokenId: task.PrivateData.TokenId, Group: task.Group, Market: task.PrivateData.WalletMarket, RequestID: task.PrivateData.ImageRecovery.RequestID, SubmittedAt: task.SubmitTime,
		Other: other,
	}, "sync-image:"+task.TaskID)
}
