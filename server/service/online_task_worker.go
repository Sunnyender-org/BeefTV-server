package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

var ErrOnlineExperienceTaskLeaseLost = errors.New("online experience task lease lost")
var ErrOnlineExperienceImageChannelUnavailable = errors.New("online experience image channel unavailable")
var ErrOnlineExperienceTaskCancellationRequested = errors.New("online experience task cancellation requested")

// OnlineExperienceSafeChannelRetryError certifies that the provider did not
// accept image work (for example conversion failed locally, or the provider
// rejected authorization/rate-limit before execution, or conclusively finished
// with an output-free capacity rejection). Only this marker may
// move an executing task back to ready; ambiguous transport/provider outcomes
// remain fail-closed and are never replayed.
type OnlineExperienceSafeChannelRetryError struct {
	Cause              error
	ChannelKeyIndex    int
	HasChannelKeyIndex bool
}

// OnlineExperienceChannelAttemptError carries server-owned routing metadata
// independently from retry safety. Provider failures after an adaptor has
// selected a different multi-key account still need to update the exact key
// that was sent upstream, including ambiguous/non-retryable failures.
type OnlineExperienceChannelAttemptError struct {
	Cause              error
	ChannelKeyIndex    int
	HasChannelKeyIndex bool
}

// OnlineExperienceChannelTransportError preserves an internal transport cause
// for channel-health cooldown classification while keeping every public/log
// rendering generic. It deliberately does not certify task replay safety: an
// interrupted request may already have reached the provider.
type OnlineExperienceChannelTransportError struct {
	Cause error
}

func (e *OnlineExperienceChannelTransportError) Error() string {
	return "online image channel transport failed"
}

func (e *OnlineExperienceChannelTransportError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *OnlineExperienceChannelAttemptError) Error() string {
	return "online image channel attempt failed"
}

func (e *OnlineExperienceChannelAttemptError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *OnlineExperienceSafeChannelRetryError) Error() string {
	return "online image channel rejected request before execution"
}

func (e *OnlineExperienceSafeChannelRetryError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

type OnlineExperienceChannelCooldownError struct {
	ReadyAt int64
	Cause   error
}

func (e *OnlineExperienceChannelCooldownError) Error() string {
	return "online image channel is temporarily cooling down"
}

func (e *OnlineExperienceChannelCooldownError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

const onlineExperienceTaskClaimScanLimit = 16

const onlineExperienceImageObjectName = "result"

const onlineExperienceTaskDefaultExecutionTimeout = 8 * time.Minute

type OnlineExperienceImageSource struct {
	Bytes    []byte
	MimeType string
	Filename string
}

type OnlineExperienceImageExecutionInput struct {
	TaskID       string
	UserID       int
	Operation    string
	Model        string
	RoutingGroup string
	Request      dto.OnlineExperienceTaskSubmitRequest
	Source       *OnlineExperienceImageSource
	Sources      []OnlineExperienceImageSource
	Channel      *model.Channel
	Pricing      *OnlineExperienceTaskPricingSnapshot
}

type OnlineExperienceImageExecutionResult struct {
	Bytes    []byte
	MimeType string
	Usage    dto.Usage
}

type OnlineExperienceImageExecutor func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError)

type OnlineExperienceTaskWorker struct {
	WorkerID         string
	LeaseDuration    time.Duration
	ExecutionTimeout time.Duration
	Executor         OnlineExperienceImageExecutor
	ObjectStore      ObjectStore
	// Now is the unix-second clock behind every lease write this worker makes
	// (claim, executing fence, heartbeat renewal, expiry). nil uses the wall
	// clock; tests inject a controlled clock so lease assertions do not depend
	// on the host clock staying monotonic between a write and a read.
	Now func() int64
}

func (w *OnlineExperienceTaskWorker) now() int64 {
	if w != nil && w.Now != nil {
		return w.Now()
	}
	return common.GetTimestamp()
}

type OnlineExperienceTaskLease struct {
	TaskID         string
	UserID         int
	LeaseOwner     string
	LeaseToken     string
	LeaseVersion   int64
	LeaseExpiresAt int64
}

// RunOnce claims at most one operation and sends at most one generation
// request. Once MarkOnlineExperienceTaskExecuting succeeds, every error is
// terminal for this worker; an expired executing lease is never reclaimed or
// blindly replayed.
func (w *OnlineExperienceTaskWorker) RunOnce(ctx context.Context) (bool, error) {
	if w != nil && onlineVideoDispatcher != nil {
		if worked, err := RunOnlineVideoDispatchOnce(ctx, w.WorkerID, w.LeaseDuration, onlineVideoDispatcher); worked || err != nil {
			return worked, err
		}
	}
	if w == nil || w.Executor == nil {
		return false, errors.New("online experience image executor is unavailable")
	}
	leaseDuration := w.LeaseDuration
	if leaseDuration <= 0 {
		leaseDuration = 10 * time.Minute
	}
	lease, err := claimOnlineExperienceTaskAt(ctx, w.WorkerID, leaseDuration, w.now())
	if err != nil || lease == nil {
		return false, err
	}

	operation, request, sources, err := w.loadExecutionInput(ctx, lease)
	if err != nil {
		return true, w.handlePreExecutionFailure(ctx, lease, "source_unavailable", "源图片暂时不可用，请稍后重试。")
	}
	var pricing *OnlineExperienceTaskPricingSnapshot
	tencentTierPricing := dto.TencentImageFamily(operation.Model) != ""
	if tencentTierPricing || constant.TencentImageFallbackModel(operation.Model) != "" {
		var ledger model.OnlineTaskBillingLedger
		if err := model.DB.WithContext(ctx).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&ledger).Error; err != nil {
			return true, w.handlePreExecutionFailure(ctx, lease, "pricing_unavailable", "任务价格暂时不可用，请稍后重试。")
		}
		frozen, err := decodeOnlineExperienceTaskPricingSnapshot(ledger.PricingSnapshotJSON)
		if err != nil || (tencentTierPricing && (frozen.ImagePricing == nil || !frozen.UsePrice || frozen.ModelPrice <= 0)) {
			return true, w.handlePreExecutionFailure(ctx, lease, "pricing_invalid", "任务价格无效，额度已退回。")
		}
		pricing = &frozen
	}
	excludedChannelIDs, nextExcludedRetryAt, err := activeOnlineExperienceChannelExclusions(operation, w.now())
	if err != nil {
		return true, w.handlePreExecutionFailure(ctx, lease, "dispatch_state_invalid", "图片任务调度状态异常，额度已退回。")
	}
	channel, err := SelectOnlineExperienceImageChannel(ctx, operation, excludedChannelIDs, len(sources), request)
	if err != nil {
		var cooldownErr *OnlineExperienceChannelCooldownError
		if errors.As(err, &cooldownErr) && cooldownErr.ReadyAt > w.now() {
			return true, requeueOnlineExperienceTaskClaimUntil(ctx, lease, cooldownErr.ReadyAt, true)
		}
		if errors.Is(err, ErrOnlineExperienceImageChannelUnavailable) && nextExcludedRetryAt > w.now() {
			return true, requeueOnlineExperienceTaskClaimUntil(ctx, lease, nextExcludedRetryAt, true)
		}
		return true, w.handlePreExecutionFailure(ctx, lease, "channel_unavailable", "当前没有可用的生图渠道，请稍后重试。")
	}
	marked, err := markOnlineExperienceTaskExecutingAt(ctx, lease, channel.Id, leaseDuration, w.now())
	if err != nil {
		return true, err
	}
	if !marked {
		return true, ErrOnlineExperienceTaskLeaseLost
	}

	executionTimeout := w.ExecutionTimeout
	if executionTimeout <= 0 {
		executionTimeout = onlineExperienceTaskDefaultExecutionTimeout
	}
	executionCtx, cancelExecution := context.WithTimeout(ctx, executionTimeout)
	unregisterExecution := registerOnlineExperienceExecution(lease.TaskID, lease.LeaseToken, cancelExecution)
	defer unregisterExecution()
	rawStopHeartbeat := w.startLeaseHeartbeat(executionCtx, cancelExecution, lease, leaseDuration)
	var heartbeatStopOnce sync.Once
	var heartbeatStopErr error
	stopHeartbeat := func() error {
		heartbeatStopOnce.Do(func() {
			heartbeatStopErr = rawStopHeartbeat()
		})
		return heartbeatStopErr
	}
	// Provider adaptors are outside the durable state machine and may panic on
	// malformed upstream data. Always stop their heartbeat and expire the
	// execution context while the panic unwinds so runtime recovery does not
	// leave an eight-minute lease/goroutine tail. The heartbeat is joined
	// before the expiry write so an in-flight renewal can never land after it.
	defer func() {
		cancelExecution()
		_ = stopHeartbeat()
		expireOnlineExperienceTaskLeaseAt(lease, w.now())
	}()
	var source *OnlineExperienceImageSource
	if len(sources) > 0 {
		source = &sources[0]
	}
	result, executionErr := w.Executor(executionCtx, OnlineExperienceImageExecutionInput{
		TaskID:       lease.TaskID,
		UserID:       lease.UserID,
		Operation:    operation.Operation,
		Model:        operation.Model,
		RoutingGroup: operation.RoutingGroup,
		Request:      request,
		Source:       source,
		Sources:      sources,
		Channel:      channel,
		Pricing:      pricing,
	})
	if executionErr != nil {
		executionContextErr := executionCtx.Err()
		heartbeatErr := stopHeartbeat()
		cancelExecution()
		var unknown *OnlineImageResultUnknownError
		if errors.As(executionErr, &unknown) {
			logger.LogWarn(ctx, onlineExperienceImageExecutionFailureDiagnostic(lease.TaskID, channel, executionErr))
		}
		if onlineExperienceTaskCancellationRequested(ctx, lease.UserID, lease.TaskID) {
			return true, completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
		}
		if unknown != nil {
			return true, w.finishFailureOrCancellationRecord(ctx, lease, onlineExperienceTaskFailure{Code: OnlineImageResultUnknownCode, ImageIdentity: unknown.Identity})
		}
		if errors.Is(executionContextErr, context.DeadlineExceeded) {
			err := w.finishFailureOrCancellation(ctx, lease, onlineExperienceErrorWorkerTimeout, "图片生成超时，请重试。")
			if errors.Is(err, ErrOnlineExperienceTaskLeaseLost) && onlineExperienceTaskIsTerminal(ctx, lease.UserID, lease.TaskID) {
				return true, nil
			}
			return true, err
		}
		if errors.Is(executionContextErr, context.Canceled) && onlineExperienceTaskIsTerminal(ctx, lease.UserID, lease.TaskID) {
			return true, nil
		}
		if heartbeatErr != nil {
			return true, heartbeatErr
		}
		var localCooldown *OnlineExperienceChannelCooldownError
		if errors.As(executionErr, &localCooldown) && localCooldown.ReadyAt > common.GetTimestamp() {
			// Account-pool pressure is proven pre-send. Wait without excluding or
			// degrading the channel and without consuming a durable claim attempt.
			requeued, err := requeueOnlineExperienceTaskSafeChannelFailure(ctx, lease, 0, localCooldown.ReadyAt)
			if errors.Is(err, ErrOnlineExperienceTaskCancellationRequested) {
				return true, completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
			}
			if err != nil {
				return true, err
			}
			if requeued {
				return true, nil
			}
		}
		w.applyChannelFailurePolicy(channel, executionErr)
		var safeRetry *OnlineExperienceSafeChannelRetryError
		if errors.As(executionErr, &safeRetry) {
			if err := clearRejectedOnlineImageRecovery(ctx, lease); err != nil {
				return true, err
			}
			retryAt := int64(-1)
			retryChannelID := channel.Id
			var latestChannel model.Channel
			if err := model.DB.Select("id", "key", "status", "cooldown_until", "channel_info").Where("id = ?", channel.Id).First(&latestChannel).Error; err == nil {
				if latestChannel.CooldownUntil > common.GetTimestamp() {
					retryAt = latestChannel.CooldownUntil
				}
				// A permanent failure on one selected multi-key entry disables
				// only that key. If the channel remains enabled, reselect it on
				// the next claim instead of excluding healthy sibling keys.
				if channel.ChannelInfo.IsMultiKey && safeRetry.HasChannelKeyIndex && latestChannel.Status == common.ChannelStatusEnabled {
					failedIndex := safeRetry.ChannelKeyIndex
					failedStatus := common.ChannelStatusEnabled
					if latestChannel.ChannelInfo.MultiKeyStatusList != nil {
						if saved, ok := latestChannel.ChannelInfo.MultiKeyStatusList[failedIndex]; ok {
							failedStatus = saved
						}
					}
					hasEnabledSibling := false
					for index := range latestChannel.GetKeys() {
						if index == failedIndex {
							continue
						}
						status := common.ChannelStatusEnabled
						if latestChannel.ChannelInfo.MultiKeyStatusList != nil {
							if saved, ok := latestChannel.ChannelInfo.MultiKeyStatusList[index]; ok {
								status = saved
							}
						}
						if status == common.ChannelStatusEnabled {
							hasEnabledSibling = true
							break
						}
					}
					if failedStatus != common.ChannelStatusEnabled && hasEnabledSibling {
						retryChannelID = 0
					}
				}
			}
			requeued, err := requeueOnlineExperienceTaskSafeChannelFailure(ctx, lease, retryChannelID, retryAt)
			if errors.Is(err, ErrOnlineExperienceTaskCancellationRequested) {
				return true, completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
			}
			if err != nil {
				return true, err
			}
			if requeued {
				return true, nil
			}
		}
		logger.LogWarn(ctx, onlineExperienceImageExecutionFailureDiagnostic(lease.TaskID, channel, executionErr))
		return true, w.finishFailureOrCancellation(ctx, lease, "upstream_failed", "图片生成失败，请稍后重试。")
	}

	stored, filename, mimeType, err := w.putExecutionResult(executionCtx, lease, result)
	heartbeatErr := stopHeartbeat()
	cancelExecution()
	if heartbeatErr != nil {
		if stored.Key != "" {
			w.cleanupStoredObjectAfterTerminalFailure(context.Background(), lease, stored.Key)
		}
		if onlineExperienceTaskCancellationRequested(ctx, lease.UserID, lease.TaskID) {
			return true, completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
		}
		return true, heartbeatErr
	}
	if err != nil {
		return true, w.finishFailureOrCancellation(ctx, lease, "storage_failed", "图片结果保存失败，请稍后重试。")
	}
	if err := w.finishSuccess(ctx, lease, stored, filename, mimeType, result.Usage); err != nil {
		if onlineExperienceTaskCancellationRequested(ctx, lease.UserID, lease.TaskID) {
			w.cleanupStoredObjectAfterTerminalFailure(context.Background(), lease, stored.Key)
			return true, completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
		}
		w.cleanupStoredObjectAfterTerminalFailure(context.Background(), lease, stored.Key)
		return true, err
	}
	return true, nil
}

func onlineExperienceImageExecutionFailureDiagnostic(taskID string, channel *model.Channel, executionErr *types.NewAPIError) string {
	channelID := 0
	channelType := 0
	if channel != nil {
		channelID = channel.Id
		channelType = channel.Type
	}
	errorCode := types.ErrorCode("")
	statusCode := 0
	if executionErr != nil {
		errorCode = executionErr.GetErrorCode()
		statusCode = executionErr.StatusCode
	}
	diagnostic := fmt.Sprintf(
		"online experience image execution failed task_id=%s channel_id=%d channel_type=%d error_code=%s status=%d",
		strings.TrimSpace(taskID), channelID, channelType, errorCode, statusCode,
	)
	var unknown *OnlineImageResultUnknownError
	if errors.As(executionErr, &unknown) {
		id := NewOnlineImageResultUnknownError(unknown.Identity, nil).Identity
		diagnostic += fmt.Sprintf(" upstream_task_id=%s upstream_request_id=%s", id.TaskID, id.RequestID)
	}
	return diagnostic
}

func (w *OnlineExperienceTaskWorker) objectStore() ObjectStore {
	if w.ObjectStore != nil {
		return w.ObjectStore
	}
	return GetArtifactObjectStore()
}

func (w *OnlineExperienceTaskWorker) loadExecutionInput(ctx context.Context, lease *OnlineExperienceTaskLease) (*model.OnlineTaskOperation, dto.OnlineExperienceTaskSubmitRequest, []OnlineExperienceImageSource, error) {
	var operation model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).
		Where("task_id = ? AND user_id = ? AND dispatch_phase = ? AND lease_token = ? AND lease_version = ?",
			lease.TaskID, lease.UserID, model.OnlineTaskDispatchPhaseClaimed, lease.LeaseToken, lease.LeaseVersion).
		First(&operation).Error; err != nil {
		return nil, dto.OnlineExperienceTaskSubmitRequest{}, nil, err
	}
	var payload model.OnlineTaskPayload
	privateDB := model.DB.WithContext(ctx).Session(&gorm.Session{Logger: model.DB.Logger.LogMode(gormlogger.Silent)})
	if err := privateDB.Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&payload).Error; err != nil {
		return nil, dto.OnlineExperienceTaskSubmitRequest{}, nil, err
	}
	var request dto.OnlineExperienceTaskSubmitRequest
	if err := common.UnmarshalJsonStr(payload.PayloadJSON, &request); err != nil {
		return nil, dto.OnlineExperienceTaskSubmitRequest{}, nil, errors.New("invalid online experience private payload")
	}
	// A generation parent is lineage only, not an image-edit input.
	if operation.Operation != constant.GptImageActionEdit {
		return &operation, request, nil, nil
	}
	ids := onlineExperienceSourceArtifactIDs(request)
	if len(ids) == 0 && strings.TrimSpace(payload.SourceArtifactPublicID) != "" {
		ids = []string{payload.SourceArtifactPublicID}
	}
	if len(ids) == 0 {
		return &operation, request, nil, nil
	}
	sources := make([]OnlineExperienceImageSource, 0, len(ids))
	for _, publicID := range ids {
		source, err := w.loadExecutionSource(ctx, lease.UserID, publicID)
		if err != nil {
			return nil, dto.OnlineExperienceTaskSubmitRequest{}, nil, err
		}
		sources = append(sources, source)
	}
	return &operation, request, sources, nil
}

func (w *OnlineExperienceTaskWorker) loadExecutionSource(ctx context.Context, userID int, publicID string) (OnlineExperienceImageSource, error) {
	var artifact model.Artifact
	if err := model.DB.WithContext(ctx).
		Where("user_id = ? AND public_id = ? AND status = ? AND type = ?",
			userID, publicID, model.ArtifactStatusReady, model.ArtifactTypeImage).
		First(&artifact).Error; err != nil {
		return OnlineExperienceImageSource{}, err
	}
	if !strings.HasPrefix(strings.ToLower(artifact.MimeType), "image/") {
		return OnlineExperienceImageSource{}, errors.New("online experience source is not an image")
	}
	if artifact.SizeBytes > MaxArtifactUploadFileSize {
		return OnlineExperienceImageSource{}, errors.New("online experience source image is too large")
	}
	reader, meta, err := w.objectStore().Get(ctx, artifact.StorageKey)
	if err != nil {
		return OnlineExperienceImageSource{}, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, MaxArtifactUploadFileSize+1))
	if err != nil {
		return OnlineExperienceImageSource{}, err
	}
	if int64(len(data)) > MaxArtifactUploadFileSize {
		return OnlineExperienceImageSource{}, errors.New("online experience source image is too large")
	}
	mimeType := strings.TrimSpace(artifact.MimeType)
	if mimeType == "" {
		mimeType = meta.ContentType
	}
	return OnlineExperienceImageSource{Bytes: data, MimeType: mimeType, Filename: artifact.Filename}, nil
}

func (w *OnlineExperienceTaskWorker) startLeaseHeartbeat(ctx context.Context, cancel context.CancelFunc, lease *OnlineExperienceTaskLease, leaseDuration time.Duration) func() error {
	interval := leaseDuration / 3
	if interval < time.Second {
		interval = time.Second
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				done <- nil
				return
			case <-ctx.Done():
				expireOnlineExperienceTaskLeaseAt(lease, w.now())
				done <- ctx.Err()
				return
			case <-ticker.C:
				renewed, err := renewOnlineExperienceTaskLeaseAt(ctx, lease, leaseDuration, w.now())
				if err != nil || !renewed {
					cancel()
					if err != nil {
						done <- err
					} else {
						done <- ErrOnlineExperienceTaskLeaseLost
					}
					return
				}
			}
		}
	}()
	return func() error {
		select {
		case stop <- struct{}{}:
		case err := <-done:
			return err
		}
		return <-done
	}
}

func expireOnlineExperienceTaskLeaseAt(lease *OnlineExperienceTaskLease, now int64) {
	if lease == nil || model.DB == nil {
		return
	}
	_ = model.DB.Model(&model.OnlineTaskOperation{}).
		Where("task_id = ? AND user_id = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ? AND dispatch_phase = ?",
			lease.TaskID, lease.UserID, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion, model.OnlineTaskDispatchPhaseExecuting).
		Update("lease_expires_at", now).Error
}

func onlineExperienceTaskIsTerminal(ctx context.Context, userID int, taskID string) bool {
	var count int64
	if model.DB == nil {
		return false
	}
	err := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Where("user_id = ? AND task_id = ? AND dispatch_phase = ?", userID, taskID, model.OnlineTaskDispatchPhaseTerminal).
		Count(&count).Error
	return err == nil && count == 1
}

func (w *OnlineExperienceTaskWorker) putExecutionResult(ctx context.Context, lease *OnlineExperienceTaskLease, result OnlineExperienceImageExecutionResult) (StoredObject, string, string, error) {
	if len(result.Bytes) == 0 || int64(len(result.Bytes)) > MaxArtifactUploadFileSize {
		return StoredObject{}, "", "", errors.New("online experience image result size is invalid")
	}
	detected := strings.TrimSpace(strings.SplitN(http.DetectContentType(result.Bytes), ";", 2)[0])
	if !strings.HasPrefix(strings.ToLower(detected), "image/") {
		return StoredObject{}, "", "", errors.New("online experience executor returned non-image bytes")
	}
	mimeType := strings.TrimSpace(strings.SplitN(result.MimeType, ";", 2)[0])
	if !strings.HasPrefix(strings.ToLower(mimeType), "image/") {
		mimeType = detected
	}
	extension := onlineExperienceImageExtension(mimeType)
	filename := "art_" + strings.TrimPrefix(lease.TaskID, "task_") + extension
	var operation model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).Select("artifact_public_id").Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&operation).Error; err != nil {
		return StoredObject{}, "", "", err
	}
	filename = operation.ArtifactPublicID + extension
	key, err := onlineExperienceImageStorageKey(lease.UserID, operation.ArtifactPublicID)
	if err != nil {
		return StoredObject{}, "", "", err
	}
	stored, err := w.objectStore().Put(ctx, key, bytes.NewReader(result.Bytes), mimeType)
	if err != nil {
		return StoredObject{}, "", "", err
	}
	if stored.SizeBytes != int64(len(result.Bytes)) || stored.SizeBytes > MaxArtifactUploadFileSize {
		_ = w.objectStore().Delete(context.Background(), stored.Key)
		return StoredObject{}, "", "", errors.New("online experience stored image size is invalid")
	}
	return stored, filename, mimeType, nil
}

func onlineExperienceImageStorageKey(userID int, artifactPublicID string) (string, error) {
	return BuildArtifactStorageKey(userID, artifactPublicID, onlineExperienceImageObjectName)
}

// cleanupStoredObjectAfterTerminalFailure deletes only after a DB read proves
// the fixed placeholder did not commit this key. On an ambiguous DB read error
// it keeps a possible orphan rather than deleting a successfully committed
// user artifact.
func (w *OnlineExperienceTaskWorker) cleanupStoredObjectAfterTerminalFailure(ctx context.Context, lease *OnlineExperienceTaskLease, storageKey string) {
	if strings.TrimSpace(storageKey) == "" || lease == nil {
		return
	}
	var artifact model.Artifact
	if err := model.DB.WithContext(ctx).
		Select("public_id", "status", "storage_key").
		Where("user_id = ? AND task_id = ?", lease.UserID, lease.TaskID).
		First(&artifact).Error; err != nil {
		return
	}
	if artifact.Status == model.ArtifactStatusReady && artifact.StorageKey == storageKey {
		return
	}
	if err := w.objectStore().Delete(ctx, storageKey); err != nil {
		return
	}
	if artifact.Status == model.ArtifactStatusFailed || artifact.Status == model.ArtifactStatusDeleted {
		_ = model.MarkOnlineExperienceTerminalArtifactObjectDeleted(lease.UserID, artifact.PublicID, storageKey)
	}
}

func onlineExperienceImageExtension(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".png"
	}
}

func onlineExperienceLedgerInvolvesSubscription(ledger *model.OnlineTaskBillingLedger) bool {
	if ledger == nil {
		return false
	}
	return ledger.FundingSource == model.OnlineTaskFundingSourceSubscription ||
		ledger.FundingSource == BillingSourceComposite ||
		strings.TrimSpace(ledger.BillingReservationRequestId) != "" ||
		ledger.SubscriptionReserved > 0
}

func (w *OnlineExperienceTaskWorker) finishSuccess(ctx context.Context, lease *OnlineExperienceTaskLease, stored StoredObject, filename string, mimeType string, usage dto.Usage) error {
	now := common.GetTimestamp()
	var settledActualQuota int64
	var settledAppliedDelta int64
	var settledWalletMarket string
	var settledBillingSource string
	var settledSubRefunded bool
	var settledSubSnapshot *model.SubscriptionSettlementSnapshot
	err := withArtifactStorageMutation(func() error {
		return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			operation, task, artifact, ledger, err := lockOnlineExperienceTerminalRows(tx, lease)
			if err != nil {
				return err
			}
			if operation.DispatchPhase != model.OnlineTaskDispatchPhaseExecuting || operation.CancelRequestedAt != 0 ||
				task.Status != model.TaskStatus(model.TaskStatusInProgress) || artifact.Status != model.ArtifactStatusUploading ||
				ledger.State != model.OnlineTaskBillingStateReserved {
				return ErrOnlineExperienceTaskLeaseLost
			}

			// Accepted generation is never discarded for cap overshoot. The submit
			// reservation already held headroom; actual size replaces it here.
			if err := lockArtifactStorageUser(tx, lease.UserID); err != nil {
				return err
			}

			pricing, err := decodeOnlineExperienceTaskPricingSnapshot(ledger.PricingSnapshotJSON)
			if err != nil {
				return err
			}
			normalizedUsage := normalizeOnlineExperienceImageUsage(usage)
			actualQuota, err := calculateOnlineExperienceImageActualQuota(pricing, normalizedUsage)
			if err != nil {
				return err
			}
			appliedPostDelta, shortfallQuota, subSnapshot, err := settleOnlineExperienceReservationSnapshotWithDB(tx, ledger, actualQuota, task.PrivateData.WalletMarket)
			if err != nil {
				return err
			}
			if err := model.UpdateUserUsedQuotaAndRequestCountDeltaForMarketWithDB(tx, lease.UserID, task.PrivateData.WalletMarket, int(actualQuota), 1); err != nil {
				return err
			}
			if err := model.UpdateChannelUsedQuotaWithDB(tx, task.ChannelId, task.PrivateData.WalletMarket, int(actualQuota)); err != nil {
				return err
			}

			artifactResult := tx.Model(&model.Artifact{}).
				Where("id = ? AND user_id = ? AND public_id = ? AND task_id = ? AND status = ?",
					artifact.ID, lease.UserID, operation.ArtifactPublicID, lease.TaskID, model.ArtifactStatusUploading).
				Updates(map[string]interface{}{
					"mime_type":   mimeType,
					"filename":    filename,
					"storage_key": stored.Key,
					"size_bytes":  stored.SizeBytes,
					"status":      model.ArtifactStatusReady,
					"updated_at":  now,
				})
			if artifactResult.Error != nil {
				return artifactResult.Error
			}
			if artifactResult.RowsAffected != 1 {
				return ErrOnlineExperienceTaskLeaseLost
			}

			taskResult := tx.Model(&model.Task{}).
				Where("id = ? AND user_id = ? AND task_id = ? AND status = ?", task.ID, lease.UserID, lease.TaskID, model.TaskStatusInProgress).
				Updates(map[string]interface{}{
					"status":      model.TaskStatusSuccess,
					"quota":       actualQuota,
					"fail_reason": "",
					"finish_time": now,
					"progress":    "100%",
					"updated_at":  now,
				})
			if taskResult.Error != nil {
				return taskResult.Error
			}
			if taskResult.RowsAffected != 1 {
				return ErrOnlineExperienceTaskLeaseLost
			}

			ledgerResult := tx.Model(&model.OnlineTaskBillingLedger{}).
				Where("id = ? AND user_id = ? AND task_id = ? AND state = ? AND version = ?",
					ledger.ID, lease.UserID, lease.TaskID, model.OnlineTaskBillingStateReserved, ledger.Version).
				Updates(map[string]interface{}{
					"state":                   model.OnlineTaskBillingStateSettled,
					"funding_source":          ledger.FundingSource,
					"actual_quota":            actualQuota,
					"applied_post_delta":      appliedPostDelta,
					"shortfall_quota":         shortfallQuota,
					"usage_prompt_tokens":     normalizedUsage.PromptTokens,
					"usage_completion_tokens": normalizedUsage.CompletionTokens,
					"usage_total_tokens":      normalizedUsage.TotalTokens,
					"usage_log_state":         model.OnlineTaskUsageLogStatePending,
					"usage_log_available_at":  now,
					"version":                 gorm.Expr("version + ?", 1),
					"terminal_at":             now,
					"updated_at":              now,
				})
			if ledgerResult.Error != nil {
				return ledgerResult.Error
			}
			if ledgerResult.RowsAffected != 1 {
				return ErrOnlineExperienceTaskLeaseLost
			}

			operationResult := tx.Model(&model.OnlineTaskOperation{}).
				Where("id = ? AND user_id = ? AND task_id = ? AND dispatch_phase = ?", operation.ID, lease.UserID, lease.TaskID, model.OnlineTaskDispatchPhaseExecuting).
				Where("lease_owner = ? AND lease_token = ? AND lease_version = ? AND cancel_requested_at = ?",
					lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion, 0).
				Updates(map[string]interface{}{
					"dispatch_phase":   model.OnlineTaskDispatchPhaseTerminal,
					"lease_owner":      "",
					"lease_token":      "",
					"lease_expires_at": int64(0),
					"error_code":       "",
					"error_message":    "",
					"updated_at":       now,
				})
			if operationResult.Error != nil {
				return operationResult.Error
			}
			if operationResult.RowsAffected != 1 {
				return ErrOnlineExperienceTaskLeaseLost
			}
			settledActualQuota = actualQuota
			settledAppliedDelta = appliedPostDelta
			settledWalletMarket = task.PrivateData.WalletMarket
			settledBillingSource = ledger.FundingSource
			settledSubRefunded = appliedPostDelta < 0 && onlineExperienceLedgerInvolvesSubscription(ledger)
			settledSubSnapshot = subSnapshot
			return nil
		})
	})
	if err == nil {
		_ = model.InvalidateUserCache(lease.UserID)
		_, _ = FlushOnlineExperienceTaskUsageLogs(ctx, 1)
		if settledAppliedDelta < 0 && settledBillingSource != model.OnlineTaskFundingSourceSubscription {
			model.ResetWalletQuotaAlertIfRecovered(lease.UserID, settledWalletMarket)
		}
		if settledSubRefunded {
			model.ResetUserSubscriptionQuotaAlertsIfRecovered(lease.UserID)
		}
		if settledActualQuota > 0 {
			PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
				UserID:        lease.UserID,
				Market:        settledWalletMarket,
				BillingSource: settledBillingSource,
				Subscription:  settledSubSnapshot,
			})
		}
	}
	return err
}

func settleOnlineExperienceReservationWithDB(tx *gorm.DB, ledger *model.OnlineTaskBillingLedger, actualQuota int64, walletMarket string) (appliedDelta int64, shortfall int64, err error) {
	appliedDelta, shortfall, _, err = settleOnlineExperienceReservationSnapshotWithDB(tx, ledger, actualQuota, walletMarket)
	return appliedDelta, shortfall, err
}

func settleOnlineExperienceReservationSnapshotWithDB(tx *gorm.DB, ledger *model.OnlineTaskBillingLedger, actualQuota int64, walletMarket string) (appliedDelta int64, shortfall int64, subSnapshot *model.SubscriptionSettlementSnapshot, err error) {
	if tx == nil || ledger == nil {
		return 0, 0, nil, errors.New("invalid online experience billing settlement")
	}
	if actualQuota < 0 || ledger.ReservedQuota < 0 {
		return 0, 0, nil, errors.New("invalid online experience billing settlement quota")
	}
	if walletMarket == model.WalletMarketGlobal && (ledger.BillingReservationRequestId != "" || ledger.SubscriptionReserved != 0 || ledger.FundingSource == model.OnlineTaskFundingSourceSubscription) {
		return 0, 0, nil, errors.New("global image task cannot settle domestic funding")
	}
	if reservationRequestId := strings.TrimSpace(ledger.BillingReservationRequestId); reservationRequestId != "" {
		if reservationRequestId != strings.TrimSpace(ledger.TaskID) {
			return 0, 0, nil, errors.New("online experience billing reservation request mismatch")
		}
		reservation, _, err := model.SettleBillingReservationWithDB(tx, reservationRequestId, actualQuota)
		if err != nil {
			return 0, 0, nil, err
		}
		ledger.FundingSource = reservation.FundingSource
		applied := reservation.SubscriptionSettled + reservation.WalletSettled - ledger.ReservedQuota
		if actualQuota > 0 && reservation.SubscriptionSettled > 0 {
			subSnapshot = model.ActiveSubscriptionsAlertSnapshotWithDB(tx, ledger.UserId, reservation.SubscriptionSettled)
		}
		return applied, reservation.ShortfallAmount, subSnapshot, nil
	}
	switch ledger.FundingSource {
	case model.OnlineTaskFundingSourceFree:
		if actualQuota != 0 || ledger.ReservedQuota != 0 || ledger.WalletReserved != 0 || ledger.SubscriptionReserved != 0 {
			return 0, 0, nil, errors.New("invalid online experience free reservation")
		}
		return 0, 0, nil, nil
	case model.OnlineTaskFundingSourceWallet:
		if ledger.WalletReserved != ledger.ReservedQuota || ledger.SubscriptionReserved != 0 || ledger.WalletReserved > model.MaxSingleQuotaIncrease {
			return 0, 0, nil, errors.New("invalid online experience wallet settlement")
		}
		delta := actualQuota - ledger.WalletReserved
		if delta == 0 {
			return 0, 0, nil, nil
		}
		if walletMarket == model.WalletMarketGlobal {
			if delta < 0 {
				err = model.IncreaseUserQuotaForMarketWithDB(tx, ledger.UserId, walletMarket, int(-delta))
			} else {
				err = model.DecreaseUserQuotaForMarketWithDB(tx, ledger.UserId, walletMarket, int(delta))
			}
			return delta, 0, nil, err
		}
		if delta < 0 {
			refund := -delta
			result := tx.Model(&model.User{}).Where("id = ?", ledger.UserId).
				Update("quota", gorm.Expr("quota + ?", refund))
			if result.Error != nil {
				return 0, 0, nil, result.Error
			}
			if result.RowsAffected != 1 {
				return 0, 0, nil, gorm.ErrRecordNotFound
			}
			return delta, 0, nil, nil
		}
		result := tx.Model(&model.User{}).
			Where("id = ?", ledger.UserId).
			Update("quota", gorm.Expr("quota - ?", delta))
		if result.Error != nil {
			return 0, 0, nil, result.Error
		}
		if result.RowsAffected != 1 {
			return 0, 0, nil, gorm.ErrRecordNotFound
		}
		return delta, 0, nil, nil
	case model.OnlineTaskFundingSourceSubscription:
		if ledger.SubscriptionReserved != ledger.ReservedQuota || ledger.WalletReserved != 0 || strings.TrimSpace(ledger.SubscriptionRequestId) == "" {
			return 0, 0, nil, errors.New("invalid online experience subscription settlement")
		}
		return model.SettleSubscriptionPreConsumeSnapshotWithDB(tx, ledger.SubscriptionRequestId, actualQuota)
	default:
		return 0, 0, nil, errors.New("invalid online experience funding source")
	}
}

type onlineExperienceTaskFailure struct {
	Code, Message string
	ImageIdentity SyncImageUpstreamIdentity
}

func (w *OnlineExperienceTaskWorker) finishFailure(ctx context.Context, lease *OnlineExperienceTaskLease, errorCode string, errorMessage string) error {
	return w.finishFailureRecord(ctx, lease, onlineExperienceTaskFailure{Code: errorCode, Message: errorMessage})
}

func (w *OnlineExperienceTaskWorker) finishFailureRecord(ctx context.Context, lease *OnlineExperienceTaskLease, failure onlineExperienceTaskFailure) error {
	if failure.Code == OnlineImageResultUnknownCode || failure.Code == onlineExperienceErrorWorkerTimeout || failure.Code == "storage_failed" {
		handled, err := yieldOnlineImageRecovery(ctx, lease, failure.ImageIdentity)
		if handled || err != nil {
			return err
		}
	}
	errorCode, errorMessage := failure.Code, failure.Message
	now := common.GetTimestamp()
	walletChanged := false
	subRefunded := false
	refundedMarket := ""
	artifactID := ""
	storageKey := ""
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		operation, task, artifact, ledger, err := lockOnlineExperienceTerminalRows(tx, lease)
		if err != nil {
			return err
		}
		validClaimedPair := operation.DispatchPhase == model.OnlineTaskDispatchPhaseClaimed && task.Status == model.TaskStatus(model.TaskStatusQueued)
		validExecutingPair := operation.DispatchPhase == model.OnlineTaskDispatchPhaseExecuting && task.Status == model.TaskStatus(model.TaskStatusInProgress)
		if operation.CancelRequestedAt != 0 || (!validClaimedPair && !validExecutingPair) || artifact.Status != model.ArtifactStatusUploading ||
			ledger.State != model.OnlineTaskBillingStateReserved {
			return ErrOnlineExperienceTaskLeaseLost
		}
		artifactID = artifact.PublicID
		storageKey = artifact.StorageKey
		errorCode, errorMessage = prepareOnlineImageFailure(operation.Model, errorCode, errorMessage, &task.PrivateData, failure.ImageIdentity)

		refundedWallet, appliedPostDelta, err := refundOnlineExperienceReservationWithDB(tx, ledger, task.PrivateData.WalletMarket)
		if err != nil {
			return err
		}
		walletChanged = refundedWallet
		subRefunded = appliedPostDelta < 0 && onlineExperienceLedgerInvolvesSubscription(ledger)
		refundedMarket = task.PrivateData.WalletMarket

		artifactResult := tx.Model(&model.Artifact{}).
			Where("id = ? AND user_id = ? AND public_id = ? AND task_id = ? AND status = ?",
				artifact.ID, lease.UserID, operation.ArtifactPublicID, lease.TaskID, model.ArtifactStatusUploading).
			Updates(map[string]interface{}{
				"status":     model.ArtifactStatusFailed,
				"updated_at": now,
			})
		if artifactResult.Error != nil {
			return artifactResult.Error
		}
		if artifactResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		taskResult := tx.Model(&model.Task{}).
			Where("id = ? AND user_id = ? AND task_id = ? AND status = ?", task.ID, lease.UserID, lease.TaskID, task.Status).
			Updates(map[string]interface{}{
				"status":       model.TaskStatusFailure,
				"private_data": task.PrivateData,
				"fail_reason":  errorMessage,
				"finish_time":  now,
				"progress":     "100%",
				"updated_at":   now,
			})
		if taskResult.Error != nil {
			return taskResult.Error
		}
		if taskResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		ledgerResult := tx.Model(&model.OnlineTaskBillingLedger{}).
			Where("id = ? AND user_id = ? AND task_id = ? AND state = ? AND version = ?",
				ledger.ID, lease.UserID, lease.TaskID, model.OnlineTaskBillingStateReserved, ledger.Version).
			Updates(map[string]interface{}{
				"state":              model.OnlineTaskBillingStateRefunded,
				"actual_quota":       int64(0),
				"applied_post_delta": appliedPostDelta,
				"shortfall_quota":    int64(0),
				"version":            gorm.Expr("version + ?", 1),
				"terminal_at":        now,
				"updated_at":         now,
			})
		if ledgerResult.Error != nil {
			return ledgerResult.Error
		}
		if ledgerResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		operationResult := tx.Model(&model.OnlineTaskOperation{}).
			Where("id = ? AND user_id = ? AND task_id = ? AND dispatch_phase = ?", operation.ID, lease.UserID, lease.TaskID, operation.DispatchPhase).
			Where("lease_owner = ? AND lease_token = ? AND lease_version = ?", lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
			Updates(map[string]interface{}{
				"dispatch_phase":   model.OnlineTaskDispatchPhaseTerminal,
				"lease_owner":      "",
				"lease_token":      "",
				"lease_expires_at": int64(0),
				"error_code":       errorCode,
				"error_message":    errorMessage,
				"updated_at":       now,
			})
		if operationResult.Error != nil {
			return operationResult.Error
		}
		if operationResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		return nil
	})
	if err == nil && walletChanged {
		_ = model.InvalidateUserCache(lease.UserID)
		model.ResetWalletQuotaAlertIfRecovered(lease.UserID, refundedMarket)
	}
	if err == nil && subRefunded {
		model.ResetUserSubscriptionQuotaAlertsIfRecovered(lease.UserID)
	}
	if err == nil {
		cleanupOnlineExperienceTerminalObjectWithStore(ctx, w.objectStore(), lease.UserID, artifactID, storageKey)
	}
	return err
}

func (w *OnlineExperienceTaskWorker) finishFailureOrCancellation(ctx context.Context, lease *OnlineExperienceTaskLease, errorCode string, errorMessage string) error {
	return w.finishFailureOrCancellationRecord(ctx, lease, onlineExperienceTaskFailure{Code: errorCode, Message: errorMessage})
}

func (w *OnlineExperienceTaskWorker) finishFailureOrCancellationRecord(ctx context.Context, lease *OnlineExperienceTaskLease, failure onlineExperienceTaskFailure) error {
	if onlineExperienceTaskCancellationRequested(ctx, lease.UserID, lease.TaskID) {
		return completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
	}
	err := w.finishFailureRecord(ctx, lease, failure)
	if errors.Is(err, ErrOnlineExperienceTaskLeaseLost) && onlineExperienceTaskCancellationRequested(ctx, lease.UserID, lease.TaskID) {
		return completeOnlineExperienceTaskCancellation(ctx, lease.UserID, lease.TaskID)
	}
	return err
}

func (w *OnlineExperienceTaskWorker) handlePreExecutionFailure(ctx context.Context, lease *OnlineExperienceTaskLease, errorCode string, errorMessage string) error {
	requeued, err := requeueOnlineExperienceTaskClaim(ctx, lease)
	if err != nil {
		return err
	}
	if requeued {
		return nil
	}
	return w.finishFailure(ctx, lease, errorCode, errorMessage)
}

func activeOnlineExperienceChannelExclusions(operation *model.OnlineTaskOperation, now int64) ([]int, int64, error) {
	if operation == nil || strings.TrimSpace(operation.ChannelExclusionsJSON) == "" {
		return nil, 0, nil
	}
	var exclusions map[string]int64
	if err := common.UnmarshalJsonStr(operation.ChannelExclusionsJSON, &exclusions); err != nil {
		return nil, 0, errors.New("invalid online experience channel exclusions")
	}
	ids := make([]int, 0, len(exclusions))
	nextRetryAt := int64(0)
	for rawID, retryAt := range exclusions {
		channelID, err := strconv.Atoi(rawID)
		if err != nil || channelID <= 0 {
			return nil, 0, errors.New("invalid online experience excluded channel")
		}
		if retryAt < 0 || retryAt > now {
			ids = append(ids, channelID)
		}
		if retryAt > now && (nextRetryAt == 0 || retryAt < nextRetryAt) {
			nextRetryAt = retryAt
		}
	}
	return ids, nextRetryAt, nil
}

func requeueOnlineExperienceTaskSafeChannelFailure(ctx context.Context, lease *OnlineExperienceTaskLease, channelID int, retryAt int64) (bool, error) {
	if err := validateOnlineExperienceTaskLease(lease); err != nil {
		return false, err
	}
	if channelID < 0 {
		return false, errors.New("invalid online experience retry channel")
	}
	now := common.GetTimestamp()
	requeued := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation model.OnlineTaskOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("task_id = ? AND user_id = ? AND dispatch_phase = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ?",
				lease.TaskID, lease.UserID, model.OnlineTaskDispatchPhaseExecuting, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
			First(&operation).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrOnlineExperienceTaskLeaseLost
			}
			return err
		}
		if operation.CancelRequestedAt > 0 {
			return ErrOnlineExperienceTaskCancellationRequested
		}
		temporary := retryAt > now
		if !temporary && operation.ClaimCount >= operation.MaxClaims {
			return nil
		}
		var exclusions map[string]int64
		if strings.TrimSpace(operation.ChannelExclusionsJSON) != "" {
			if err := common.UnmarshalJsonStr(operation.ChannelExclusionsJSON, &exclusions); err != nil {
				return errors.New("invalid online experience channel exclusions")
			}
		}
		if exclusions == nil {
			exclusions = make(map[string]int64)
		}
		if channelID > 0 {
			if temporary {
				exclusions[strconv.Itoa(channelID)] = retryAt
			} else {
				exclusions[strconv.Itoa(channelID)] = -1
			}
		}
		encoded, err := common.Marshal(exclusions)
		if err != nil {
			return err
		}
		claimCount := operation.ClaimCount
		if temporary && claimCount > 0 {
			claimCount--
		}
		availableAt := now
		if temporary && channelID == 0 {
			availableAt = retryAt
		}
		opResult := tx.Model(&model.OnlineTaskOperation{}).
			Where("id = ? AND dispatch_phase = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ? AND cancel_requested_at = ?",
				operation.ID, model.OnlineTaskDispatchPhaseExecuting, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion, 0).
			Updates(map[string]interface{}{
				"dispatch_phase":          model.OnlineTaskDispatchPhaseReady,
				"available_at":            availableAt,
				"lease_owner":             "",
				"lease_token":             "",
				"lease_expires_at":        int64(0),
				"claim_count":             claimCount,
				"channel_exclusions_json": string(encoded),
				"updated_at":              now,
			})
		if opResult.Error != nil {
			return opResult.Error
		}
		if opResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		taskResult := tx.Model(&model.Task{}).
			Where("user_id = ? AND task_id = ? AND status = ?", lease.UserID, lease.TaskID, model.TaskStatusInProgress).
			Updates(map[string]interface{}{
				"status":     model.TaskStatusQueued,
				"channel_id": 0,
				"start_time": 0,
				"progress":   "0%",
				"updated_at": now,
			})
		if taskResult.Error != nil {
			return taskResult.Error
		}
		if taskResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		requeued = true
		return nil
	})
	return requeued, err
}

func requeueOnlineExperienceTaskClaimUntil(ctx context.Context, lease *OnlineExperienceTaskLease, availableAt int64, preserveAttempt bool) error {
	if err := validateOnlineExperienceTaskLease(lease); err != nil {
		return err
	}
	if availableAt <= common.GetTimestamp() {
		availableAt = common.GetTimestamp() + 1
	}
	var operation model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).
		Select("id", "claim_count").
		Where("task_id = ? AND user_id = ? AND dispatch_phase = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ?",
			lease.TaskID, lease.UserID, model.OnlineTaskDispatchPhaseClaimed, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
		First(&operation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOnlineExperienceTaskLeaseLost
		}
		return err
	}
	claimCount := operation.ClaimCount
	if preserveAttempt && claimCount > 0 {
		claimCount--
	}
	result := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Where("id = ? AND dispatch_phase = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ?",
			operation.ID, model.OnlineTaskDispatchPhaseClaimed, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
		Updates(map[string]interface{}{
			"dispatch_phase":   model.OnlineTaskDispatchPhaseReady,
			"available_at":     availableAt,
			"lease_owner":      "",
			"lease_token":      "",
			"lease_expires_at": int64(0),
			"claim_count":      claimCount,
			"updated_at":       common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrOnlineExperienceTaskLeaseLost
	}
	return nil
}

func requeueOnlineExperienceTaskClaim(ctx context.Context, lease *OnlineExperienceTaskLease) (bool, error) {
	if err := validateOnlineExperienceTaskLease(lease); err != nil {
		return false, err
	}
	now := common.GetTimestamp()
	var operation model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).
		Select("id", "claim_count", "max_claims").
		Where("task_id = ? AND user_id = ? AND dispatch_phase = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ?",
			lease.TaskID, lease.UserID, model.OnlineTaskDispatchPhaseClaimed, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
		First(&operation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, ErrOnlineExperienceTaskLeaseLost
		}
		return false, err
	}
	if operation.ClaimCount >= operation.MaxClaims {
		return false, nil
	}
	backoffSeconds := int64(operation.ClaimCount * 2)
	if backoffSeconds < 1 {
		backoffSeconds = 1
	}
	result := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Where("id = ? AND dispatch_phase = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ? AND claim_count < max_claims",
			operation.ID, model.OnlineTaskDispatchPhaseClaimed, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
		Updates(map[string]interface{}{
			"dispatch_phase":   model.OnlineTaskDispatchPhaseReady,
			"available_at":     now + backoffSeconds,
			"lease_owner":      "",
			"lease_token":      "",
			"lease_expires_at": int64(0),
			"updated_at":       now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, ErrOnlineExperienceTaskLeaseLost
	}
	return true, nil
}

func lockOnlineExperienceTerminalRows(tx *gorm.DB, lease *OnlineExperienceTaskLease) (*model.OnlineTaskOperation, *model.Task, *model.Artifact, *model.OnlineTaskBillingLedger, error) {
	var operation model.OnlineTaskOperation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("task_id = ? AND user_id = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ?",
			lease.TaskID, lease.UserID, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
		First(&operation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, ErrOnlineExperienceTaskLeaseLost
		}
		return nil, nil, nil, nil, err
	}
	var task model.Task
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&task).Error; err != nil {
		return nil, nil, nil, nil, err
	}
	var artifact model.Artifact
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("public_id = ? AND task_id = ? AND user_id = ?", operation.ArtifactPublicID, lease.TaskID, lease.UserID).
		First(&artifact).Error; err != nil {
		return nil, nil, nil, nil, err
	}
	var ledger model.OnlineTaskBillingLedger
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND user_id = ?", lease.TaskID, lease.UserID).First(&ledger).Error; err != nil {
		return nil, nil, nil, nil, err
	}
	return &operation, &task, &artifact, &ledger, nil
}

func (w *OnlineExperienceTaskWorker) applyChannelFailurePolicy(channel *model.Channel, executionErr *types.NewAPIError) {
	if channel == nil || executionErr == nil || !channel.GetAutoBan() || IsImageCapacityRejection(executionErr) {
		return
	}
	channelError := types.ChannelError{
		ChannelId:   channel.Id,
		ChannelType: channel.Type,
		ChannelName: channel.Name,
		IsMultiKey:  channel.ChannelInfo.IsMultiKey,
		AutoBan:     channel.GetAutoBan(),
	}
	if channel.ChannelInfo.IsMultiKey {
		keyIndex := -1
		var attempt *OnlineExperienceChannelAttemptError
		if errors.As(executionErr, &attempt) && attempt.HasChannelKeyIndex {
			keyIndex = attempt.ChannelKeyIndex
		} else {
			// Backward-compatible fallback for injected executors and old queued
			// errors that predate independent attempt metadata.
			var safeRetry *OnlineExperienceSafeChannelRetryError
			if errors.As(executionErr, &safeRetry) && safeRetry.HasChannelKeyIndex {
				keyIndex = safeRetry.ChannelKeyIndex
			}
		}
		if keyIndex >= 0 {
			keys := channel.GetKeys()
			if keyIndex < len(keys) {
				channelError.UsingKey = keys[keyIndex]
				exactIndex := keyIndex
				channelError.KeyIndex = &exactIndex
			}
		}
	}
	now := time.Now()
	var permanentProviderFailure interface {
		OnlineExperiencePermanentChannelFailure() bool
	}
	if errors.As(executionErr, &permanentProviderFailure) && permanentProviderFailure.OnlineExperiencePermanentChannelFailure() {
		DisableChannel(channelError, "online_image_upstream_permanent_failure")
		return
	}
	shouldCooldown, duration, diagnostics := ResolveChannelCooldownForError(channelError, executionErr, now)
	switch {
	case shouldCooldown && ShouldPreferCooldownOverDisable(channel.Type, executionErr):
		CooldownChannelWithDiagnostics(channelError, "online_image_upstream_cooldown", now.Add(duration), diagnostics)
	case ShouldDisableChannel(channel.Type, executionErr):
		DisableChannel(channelError, "online_image_upstream_permanent_failure")
	case shouldCooldown:
		CooldownChannelWithDiagnostics(channelError, "online_image_upstream_cooldown", now.Add(duration), diagnostics)
	}
}

// ClaimOnlineExperienceTask uses a portable select-then-conditional-update
// loop instead of SKIP LOCKED, which is unavailable on SQLite and MySQL 5.7.
// Only ready work and expired claimed work can be acquired; executing work is
// deliberately excluded because its upstream outcome may be unknown.
func ClaimOnlineExperienceTask(ctx context.Context, workerID string, leaseDuration time.Duration) (*OnlineExperienceTaskLease, error) {
	return claimOnlineExperienceTaskAt(ctx, workerID, leaseDuration, common.GetTimestamp())
}

func claimOnlineExperienceTaskAt(ctx context.Context, workerID string, leaseDuration time.Duration, now int64) (*OnlineExperienceTaskLease, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 64 {
		return nil, errors.New("invalid online experience worker id")
	}
	if model.DB == nil {
		return nil, errors.New("online experience database is unavailable")
	}
	if leaseDuration <= 0 {
		leaseDuration = 2 * time.Minute
	}
	leaseSeconds := int64(leaseDuration / time.Second)
	if leaseSeconds < 1 {
		leaseSeconds = 1
	}

	var candidateIDs []int64
	err := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Select("id").
		Where("cancel_requested_at = ? AND claim_count < max_claims", 0).
		Where("operation IN ?", onlineExperienceImageDispatchOperations()).
		Where("(dispatch_phase = ? AND available_at <= ?) OR (dispatch_phase = ? AND lease_expires_at <= ?)",
			model.OnlineTaskDispatchPhaseReady, now,
			model.OnlineTaskDispatchPhaseClaimed, now).
		Order("available_at ASC, id ASC").
		Limit(onlineExperienceTaskClaimScanLimit).
		Pluck("id", &candidateIDs).Error
	if err != nil {
		return nil, err
	}

	for _, candidateID := range candidateIDs {
		leaseToken, err := common.GenerateRandomCharsKey(32)
		if err != nil {
			return nil, err
		}
		result := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
			Where("id = ? AND cancel_requested_at = ? AND claim_count < max_claims", candidateID, 0).
			Where("operation IN ?", onlineExperienceImageDispatchOperations()).
			Where("(dispatch_phase = ? AND available_at <= ?) OR (dispatch_phase = ? AND lease_expires_at <= ?)",
				model.OnlineTaskDispatchPhaseReady, now,
				model.OnlineTaskDispatchPhaseClaimed, now).
			Updates(map[string]interface{}{
				"dispatch_phase":   model.OnlineTaskDispatchPhaseClaimed,
				"lease_owner":      workerID,
				"lease_token":      leaseToken,
				"lease_version":    gorm.Expr("lease_version + ?", 1),
				"lease_expires_at": now + leaseSeconds,
				"claim_count":      gorm.Expr("claim_count + ?", 1),
				"updated_at":       now,
			})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			continue
		}

		var operation model.OnlineTaskOperation
		if err := model.DB.WithContext(ctx).
			Where("id = ? AND lease_owner = ? AND lease_token = ?", candidateID, workerID, leaseToken).
			First(&operation).Error; err != nil {
			return nil, err
		}
		return &OnlineExperienceTaskLease{
			TaskID:         operation.TaskID,
			UserID:         operation.UserId,
			LeaseOwner:     operation.LeaseOwner,
			LeaseToken:     operation.LeaseToken,
			LeaseVersion:   operation.LeaseVersion,
			LeaseExpiresAt: operation.LeaseExpiresAt,
		}, nil
	}
	return nil, nil
}

// RenewOnlineExperienceTaskLease extends a live claimed/executing lease. An
// expired or superseded lease cannot be revived by its previous owner.
func RenewOnlineExperienceTaskLease(ctx context.Context, lease *OnlineExperienceTaskLease, leaseDuration time.Duration) (bool, error) {
	return renewOnlineExperienceTaskLeaseAt(ctx, lease, leaseDuration, common.GetTimestamp())
}

func renewOnlineExperienceTaskLeaseAt(ctx context.Context, lease *OnlineExperienceTaskLease, leaseDuration time.Duration, now int64) (bool, error) {
	if err := validateOnlineExperienceTaskLease(lease); err != nil {
		return false, err
	}
	if leaseDuration <= 0 {
		leaseDuration = 2 * time.Minute
	}
	leaseSeconds := int64(leaseDuration / time.Second)
	if leaseSeconds < 1 {
		leaseSeconds = 1
	}
	expiresAt := now + leaseSeconds
	result := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Where("task_id = ? AND user_id = ? AND lease_owner = ? AND lease_token = ? AND lease_version = ?",
			lease.TaskID, lease.UserID, lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
		Where("dispatch_phase IN ?", []string{model.OnlineTaskDispatchPhaseClaimed, model.OnlineTaskDispatchPhaseExecuting}).
		Where("lease_expires_at > ? AND cancel_requested_at = ?", now, 0).
		Updates(map[string]interface{}{
			"lease_expires_at": expiresAt,
			"updated_at":       now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, nil
	}
	lease.LeaseExpiresAt = expiresAt
	return true, nil
}

// MarkOnlineExperienceTaskExecuting atomically fences the operation and its
// public Task into the running state before any upstream request is issued.
func MarkOnlineExperienceTaskExecuting(ctx context.Context, lease *OnlineExperienceTaskLease, channelID int, leaseDuration time.Duration) (bool, error) {
	return markOnlineExperienceTaskExecutingAt(ctx, lease, channelID, leaseDuration, common.GetTimestamp())
}

func markOnlineExperienceTaskExecutingAt(ctx context.Context, lease *OnlineExperienceTaskLease, channelID int, leaseDuration time.Duration, now int64) (bool, error) {
	if err := validateOnlineExperienceTaskLease(lease); err != nil {
		return false, err
	}
	if channelID <= 0 {
		return false, errors.New("invalid online experience channel")
	}
	if leaseDuration <= 0 {
		leaseDuration = 2 * time.Minute
	}
	leaseSeconds := int64(leaseDuration / time.Second)
	if leaseSeconds < 1 {
		leaseSeconds = 1
	}
	expiresAt := now + leaseSeconds
	marked := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		operationResult := tx.Model(&model.OnlineTaskOperation{}).
			Where("task_id = ? AND user_id = ? AND dispatch_phase = ?", lease.TaskID, lease.UserID, model.OnlineTaskDispatchPhaseClaimed).
			Where("lease_owner = ? AND lease_token = ? AND lease_version = ?", lease.LeaseOwner, lease.LeaseToken, lease.LeaseVersion).
			Where("lease_expires_at > ? AND cancel_requested_at = ?", now, 0).
			Updates(map[string]interface{}{
				"dispatch_phase":   model.OnlineTaskDispatchPhaseExecuting,
				"lease_expires_at": expiresAt,
				"updated_at":       now,
			})
		if operationResult.Error != nil {
			return operationResult.Error
		}
		if operationResult.RowsAffected != 1 {
			return nil
		}

		taskResult := tx.Model(&model.Task{}).
			Where("task_id = ? AND user_id = ? AND status = ?", lease.TaskID, lease.UserID, model.TaskStatusQueued).
			Updates(map[string]interface{}{
				"status":     model.TaskStatusInProgress,
				"channel_id": channelID,
				"start_time": now,
				"progress":   "1%",
				"updated_at": now,
			})
		if taskResult.Error != nil {
			return taskResult.Error
		}
		if taskResult.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		marked = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if marked {
		lease.LeaseExpiresAt = expiresAt
	}
	return marked, nil
}

func validateOnlineExperienceTaskLease(lease *OnlineExperienceTaskLease) error {
	if lease == nil || strings.TrimSpace(lease.TaskID) == "" || lease.UserID <= 0 ||
		strings.TrimSpace(lease.LeaseOwner) == "" || strings.TrimSpace(lease.LeaseToken) == "" || lease.LeaseVersion <= 0 {
		return errors.New("invalid online experience task lease")
	}
	if model.DB == nil {
		return errors.New("online experience database is unavailable")
	}
	return nil
}

type onlineExperienceImageChannelCandidate struct {
	ability model.Ability
	channel *model.Channel
}

// SelectOnlineExperienceImageChannel applies the same channel type, declared
// operation, model-mapping, kill-switch, enabled-ability, and cooldown truth as
// the Stage 2A capability endpoint before applying priority and weight.
func SelectOnlineExperienceImageChannel(ctx context.Context, operation *model.OnlineTaskOperation, excludedChannelIDs []int, referenceCount int, requests ...dto.OnlineExperienceTaskSubmitRequest) (*model.Channel, error) {
	if operation == nil || strings.TrimSpace(operation.Model) == "" || strings.TrimSpace(operation.RoutingGroup) == "" {
		return nil, fmt.Errorf("%w: invalid operation", ErrOnlineExperienceImageChannelUnavailable)
	}
	requestedOperation := strings.ToLower(strings.TrimSpace(operation.Operation))
	if requestedOperation == "" {
		return nil, fmt.Errorf("%w: operation is empty", ErrOnlineExperienceImageChannelUnavailable)
	}
	if requestedOperation != constant.GptImageActionEdit {
		referenceCount = 0 // Generation parents record lineage; their bytes are not dispatched.
	}
	if model.DB == nil {
		return nil, errors.New("online experience database is unavailable")
	}

	abilityQuery := model.DB.WithContext(ctx).Model(&model.Ability{}).
		Where(map[string]interface{}{
			"group": strings.TrimSpace(operation.RoutingGroup),
			"model": strings.TrimSpace(operation.Model),
		}).
		Order("priority DESC, weight DESC, channel_id ASC")
	if len(excludedChannelIDs) > 0 {
		abilityQuery = abilityQuery.Where("channel_id NOT IN ?", excludedChannelIDs)
	}
	var abilities []model.Ability
	if err := abilityQuery.Find(&abilities).Error; err != nil {
		return nil, err
	}
	if len(abilities) == 0 {
		return nil, ErrOnlineExperienceImageChannelUnavailable
	}

	channelIDs := make([]int, 0, len(abilities))
	for _, ability := range abilities {
		channelIDs = append(channelIDs, ability.ChannelId)
	}
	var channels []model.Channel
	if err := model.DB.WithContext(ctx).Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
		return nil, err
	}
	channelsByID := make(map[int]*model.Channel, len(channels))
	for index := range channels {
		channel := &channels[index]
		channelsByID[channel.Id] = channel
	}

	now := common.GetTimestamp()
	eligible := make([]onlineExperienceImageChannelCandidate, 0, len(abilities))
	var highestPriority int64
	hasPriority := false
	earliestCooldown := int64(0)
	for _, ability := range abilities {
		channel := channelsByID[ability.ChannelId]
		if channel == nil {
			continue
		}
		if dto.TencentImageFamily(operation.Model) != "" && channel.Type != constant.ChannelTypeTencent {
			continue
		}
		if channel.Type == constant.ChannelTypeTencent && dto.TencentImageFamily(operation.Model) == "" && constant.TencentImageFallbackModel(operation.Model) == "" {
			continue
		}
		if !ability.Enabled && !(channel.Status == common.ChannelStatusAutoDisabled && channel.CooldownUntil > 0) {
			continue
		}
		channelSetting, ok := parseOnlineExperienceChannelSetting(channel.Id, channel.Setting)
		if !ok {
			continue
		}
		if _, managed := channelSetting.ImageRoutes[operation.Model]; managed {
			if len(requests) == 0 {
				continue
			}
			request := requests[0]
			input := dto.ImageRouteInput{Operation: requestedOperation, References: referenceCount, Outputs: 1}
			if request.Quality != nil {
				input.Quality = *request.Quality
			}
			if request.Size != nil {
				input.Size = *request.Size
			}
			if request.N != nil {
				input.Outputs = int(*request.N)
			}
			input.Transparent = request.Background != nil && *request.Background == "transparent"
			if _, _, err := channelSetting.ResolveImageRoute(operation.Model, input); err != nil {
				continue
			}
		}
		mappedModel, err := resolveOnlineExperienceMappedModel(operation.Model, channel.ModelMapping)
		if err != nil || !onlineImageModelSupportedByChannel(channel.Type, mappedModel) {
			continue
		}
		if !onlineExperienceOperationAllowed(requestedOperation, onlineImageOperationsForChannel(channel.Type, channelSetting, mappedModel)) {
			continue
		}
		if referenceCount > onlineImageMaxReferenceImages(channel.Type, mappedModel) {
			continue
		}
		if channel.CooldownUntil > now && (channel.Status == common.ChannelStatusEnabled || channel.Status == common.ChannelStatusAutoDisabled) {
			if earliestCooldown == 0 || channel.CooldownUntil < earliestCooldown {
				earliestCooldown = channel.CooldownUntil
			}
			continue
		}
		channelStatus := channel.Status
		if channelStatus == common.ChannelStatusAutoDisabled && channel.CooldownUntil > 0 && channel.CooldownUntil <= now {
			// The durable task must not depend on the periodic reaper's cadence.
			// A positive, expired cooldown is temporary by construction.
			channelStatus = common.ChannelStatusEnabled
		}
		if channelStatus != common.ChannelStatusEnabled {
			continue
		}
		priority := int64(0)
		if ability.Priority != nil {
			priority = *ability.Priority
		}
		if !hasPriority || priority > highestPriority {
			highestPriority = priority
			hasPriority = true
			eligible = eligible[:0]
		}
		if priority == highestPriority {
			eligible = append(eligible, onlineExperienceImageChannelCandidate{ability: ability, channel: channel})
		}
	}
	if len(eligible) == 0 {
		if earliestCooldown > now {
			return nil, &OnlineExperienceChannelCooldownError{ReadyAt: earliestCooldown}
		}
		return nil, ErrOnlineExperienceImageChannelUnavailable
	}
	if len(eligible) == 1 {
		return eligible[0].channel, nil
	}

	totalWeight := 0
	for _, candidate := range eligible {
		totalWeight += int(candidate.ability.Weight) + 10
	}
	selectedWeight := common.GetRandomInt(totalWeight)
	for _, candidate := range eligible {
		selectedWeight -= int(candidate.ability.Weight) + 10
		if selectedWeight < 0 {
			return candidate.channel, nil
		}
	}
	return eligible[len(eligible)-1].channel, nil
}

func onlineExperienceOperationAllowed(requested string, allowed []string) bool {
	for _, operation := range allowed {
		if operation == requested {
			return true
		}
	}
	return false
}
