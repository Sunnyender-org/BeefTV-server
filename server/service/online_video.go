package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

var (
	ErrOnlineExperienceVideoParamsUnsupported    = errors.New("online experience video parameters unsupported")
	ErrOnlineExperienceVideoEstimateUnavailable  = errors.New("online experience video estimate unavailable")
	ErrOnlineExperienceVideoSourceNotFound       = errors.New("online experience video source not found")
	ErrOnlineExperienceVideoCancelUnsupported    = errors.New("online experience video cancel unsupported")
	ErrOnlineExperienceVideoRequiredImageMissing = errors.New("online experience video source required")
)

const onlineExperienceVideoObjectName = "result.mp4"

type OnlineExperienceVideoSubmitCommand struct {
	UserID             int
	WalletMarket       string
	IdempotencyKey     string
	Request            dto.OnlineExperienceTaskSubmitRequest
	IdempotencyRequest *dto.OnlineExperienceTaskSubmitRequest
	Platform           constant.TaskPlatform
	ChannelID          int
}

type OnlineExperienceVideoQuoteResult struct {
	EstimatedQuota int64
	Approximate    bool
	Breakdown      dto.OnlineExperienceVideoQuoteBreakdown
}

var archiveOnlineExperienceVideo = archiveOnlineExperienceVideoImpl

func SetOnlineExperienceVideoArchiveForTest(fn func(context.Context, *OnlineExperienceTaskSnapshot) error) func() {
	previous := archiveOnlineExperienceVideo
	if fn == nil {
		archiveOnlineExperienceVideo = archiveOnlineExperienceVideoImpl
	} else {
		archiveOnlineExperienceVideo = fn
	}
	return func() {
		archiveOnlineExperienceVideo = previous
	}
}

func SubmitOnlineExperienceVideoTask(command OnlineExperienceVideoSubmitCommand) (*OnlineExperienceTaskSubmitResult, error) {
	if command.UserID <= 0 {
		return nil, errors.New("invalid online experience user")
	}
	if command.WalletMarket == "" {
		command.WalletMarket = model.WalletMarketDomestic
	}
	if command.WalletMarket != model.WalletMarketDomestic && command.WalletMarket != model.WalletMarketGlobal && command.WalletMarket != model.WalletMarketEnterprise {
		return nil, errors.New("invalid video wallet market")
	}
	normalized, err := normalizeOnlineExperienceTaskRequest(command.Request)
	if err != nil {
		return nil, err
	}
	if !isOnlineExperienceVideoOperation(normalized.Operation) {
		return nil, errors.New("unsupported online video operation")
	}
	if normalized.Group == nil {
		return nil, ErrOnlineExperienceCapabilityUnavailable
	}
	hashRequest := normalized
	if command.IdempotencyRequest != nil {
		hashRequest, err = normalizeOnlineExperienceTaskRequest(*command.IdempotencyRequest)
		if err != nil {
			return nil, err
		}
	}
	keyHash, requestHash, _, err := onlineExperienceTaskDigests(command.IdempotencyKey, hashRequest)
	if err != nil {
		return nil, err
	}
	payload, err := common.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	if existing, err := replayOnlineExperienceTask(command.UserID, keyHash, requestHash); err == nil {
		existing.Replayed = true
		return existing, nil
	} else if !errors.Is(err, ErrOnlineExperienceTaskNotFound) {
		return nil, err
	}

	var result *OnlineExperienceTaskSubmitResult
	var transactionErr error
	for attempt := 0; attempt < 5; attempt++ {
		result = nil
		transactionErr = withArtifactStorageMutation(func() error {
			return model.DB.Transaction(func(tx *gorm.DB) error {
				created, err := createOnlineExperienceVideoTaskTx(tx, command, normalized, keyHash, requestHash, payload)
				if err != nil {
					return err
				}
				result = created
				return nil
			})
		})
		if transactionErr == nil {
			break
		}
		if existing, replayErr := replayOnlineExperienceTask(command.UserID, keyHash, requestHash); replayErr == nil {
			existing.Replayed = true
			return existing, nil
		} else if !errors.Is(replayErr, ErrOnlineExperienceTaskNotFound) {
			return nil, replayErr
		}
		if !isRetryableOnlineExperienceTaskTransactionError(transactionErr) || attempt == 4 {
			return nil, transactionErr
		}
	}
	if result == nil {
		return nil, transactionErr
	}
	return result, nil
}

func createOnlineExperienceVideoTaskTx(
	tx *gorm.DB,
	command OnlineExperienceVideoSubmitCommand,
	request dto.OnlineExperienceTaskSubmitRequest,
	keyHash string,
	requestHash string,
	payload []byte,
) (*OnlineExperienceTaskSubmitResult, error) {
	if tx == nil {
		return nil, errors.New("online task transaction is nil")
	}
	var existing model.OnlineTaskOperation
	query := tx.Where("user_id = ? AND idempotency_key_hash = ?", command.UserID, keyHash).Limit(1).Find(&existing)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected > 0 {
		if existing.RequestHash != requestHash {
			return nil, ErrOnlineExperienceIdempotencyConflict
		}
		return nil, fmt.Errorf("%w: replay outside transaction", ErrOnlineExperienceTaskNotFound)
	}

	now := common.GetTimestamp()
	taskID := model.GenerateTaskID()
	artifactID := model.GenerateArtifactID()
	operation := &model.OnlineTaskOperation{
		UserId:             command.UserID,
		TaskID:             taskID,
		ArtifactPublicID:   artifactID,
		IdempotencyKeyHash: keyHash,
		RequestHash:        requestHash,
		Operation:          request.Operation,
		Model:              request.Model,
		RoutingGroup:       optionalOnlineTaskStringValue(request.Group),
		DispatchPhase:      model.OnlineTaskDispatchPhaseVideoReady,
		AvailableAt:        now,
		MaxClaims:          0,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := tx.Create(operation).Error; err != nil {
		return nil, err
	}

	platform := constant.TaskPlatform(constant.TaskPlatformOnlineVideoPending)
	task := &model.Task{
		CreatedAt:   now,
		UpdatedAt:   now,
		TaskID:      taskID,
		Platform:    platform,
		UserId:      command.UserID,
		Group:       operation.RoutingGroup,
		ChannelId:   command.ChannelID,
		Quota:       0,
		Action:      request.Operation,
		Status:      model.TaskStatusQueued,
		SubmitTime:  now,
		Progress:    "0%",
		PrivateData: model.TaskPrivateData{WalletMarket: command.WalletMarket},
		Properties: model.Properties{
			OriginModelName: request.Model,
		},
	}
	if err := tx.Create(task).Error; err != nil {
		return nil, err
	}
	submission := &model.VideoSubmission{ID: taskID, RequestHash: requestHash, UserID: command.UserID, Market: command.WalletMarket, PublicTaskID: taskID, State: "submitting", CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(submission).Error; err != nil {
		return nil, err
	}

	artifactStorageKey, err := onlineExperienceVideoStorageKey(command.UserID, artifactID)
	if err != nil {
		return nil, err
	}
	artifact := &model.Artifact{
		PublicID:        artifactID,
		UserId:          command.UserID,
		SessionPublicID: optionalOnlineTaskStringValue(request.SessionID),
		MessagePublicID: optionalOnlineTaskStringValue(request.MessageID),
		TaskID:          taskID,
		ParentPublicID:  optionalOnlineTaskStringValue(request.SourceArtifactID),
		Type:            model.ArtifactTypeVideo,
		MimeType:        "video/mp4",
		Filename:        artifactID + ".mp4",
		StorageKey:      artifactStorageKey,
		Status:          model.ArtifactStatusUploading,
	}
	reservedBytes, err := ReserveGeneratedArtifactBytes(tx, command.UserID, GeneratedArtifactReservationBytes(model.ArtifactTypeVideo))
	if err != nil {
		return nil, err
	}
	artifact.SizeBytes = reservedBytes
	if _, err := model.CreateArtifactWithDB(tx, artifact); err != nil {
		return nil, err
	}

	privatePayload := &model.OnlineTaskPayload{
		TaskID:                 taskID,
		UserId:                 command.UserID,
		SourceArtifactPublicID: optionalOnlineTaskStringValue(request.SourceArtifactID),
		SchemaVersion:          1,
		PayloadJSON:            string(payload),
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	privatePayloadDB := tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(gormlogger.Silent)})
	if err := privatePayloadDB.Create(privatePayload).Error; err != nil {
		return nil, err
	}

	ledger := &model.OnlineTaskBillingLedger{
		TaskID:              taskID,
		UserId:              command.UserID,
		State:               model.OnlineTaskBillingStateSettled,
		FundingSource:       model.OnlineTaskFundingSourceFree,
		EstimatedQuota:      0,
		ReservedQuota:       0,
		ActualQuota:         0,
		PricingSnapshotJSON: "{}",
		CreatedAt:           now,
		UpdatedAt:           now,
		TerminalAt:          now,
	}
	if err := tx.Create(ledger).Error; err != nil {
		return nil, err
	}

	return &OnlineExperienceTaskSubmitResult{
		Task:      task,
		Operation: operation,
		Artifact:  artifact,
		Ledger:    ledger,
	}, nil
}

func onlineExperienceVideoStorageKey(userID int, artifactPublicID string) (string, error) {
	return BuildArtifactStorageKey(userID, artifactPublicID, onlineExperienceVideoObjectName)
}

func PrepareOnlineExperienceVideoQuoteRequest(userID int, request dto.OnlineExperienceVideoQuoteRequest, walletMarket string) (dto.OnlineExperienceTaskSubmitRequest, ratio_setting.VideoModelSpec, error) {
	submit := dto.OnlineExperienceTaskSubmitRequest{
		Operation:         request.Operation,
		Model:             request.Model,
		Group:             request.Group,
		Prompt:            "quote",
		Seconds:           request.Seconds,
		InputSeconds:      request.InputSeconds,
		Resolution:        request.Resolution,
		Ratio:             request.Ratio,
		SourceArtifactID:  request.SourceArtifactID,
		SourceArtifactIDs: request.SourceArtifactIDs,
	}
	normalized, err := normalizeOnlineExperienceTaskRequest(submit)
	if err != nil || !IsOnlineExperienceVideoOperation(normalized.Operation) {
		return dto.OnlineExperienceTaskSubmitRequest{}, ratio_setting.VideoModelSpec{}, ErrOnlineExperienceVideoParamsUnsupported
	}
	routingGroup, err := ResolveOnlineExperienceTaskGroupForMarket(userID, normalized.Model, optionalOnlineTaskStringValue(normalized.Group), normalized.Operation, walletMarket)
	if err != nil {
		return dto.OnlineExperienceTaskSubmitRequest{}, ratio_setting.VideoModelSpec{}, err
	}
	spec, ok := ratio_setting.ResolveVideoCapability(normalized.Model, routingGroup)
	if !ok {
		return dto.OnlineExperienceTaskSubmitRequest{}, ratio_setting.VideoModelSpec{}, ErrOnlineExperienceCapabilityUnavailable
	}
	if err := ValidateOnlineExperienceVideoSources(userID, normalized, spec); err != nil {
		return dto.OnlineExperienceTaskSubmitRequest{}, ratio_setting.VideoModelSpec{}, err
	}
	normalized.Group = &routingGroup
	return normalized, spec, nil
}

func PrepareOnlineExperienceVideoQuote(request dto.OnlineExperienceTaskSubmitRequest, spec ratio_setting.VideoModelSpec) (*OnlineExperienceVideoQuoteResult, error) {
	resolution, seconds, inputSeconds, images, err := resolveOnlineExperienceVideoQuoteInputs(request, spec)
	if err != nil {
		return nil, err
	}
	cost, approximate, err := estimateOnlineExperienceVideoCost(spec, resolution, seconds, inputSeconds, images)
	if err != nil {
		return nil, err
	}
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost <= 0 {
		return nil, ErrOnlineExperienceVideoEstimateUnavailable
	}
	quota := int64(common.QuotaFromFloat(cost * common.QuotaPerUnit))
	return &OnlineExperienceVideoQuoteResult{
		EstimatedQuota: quota,
		Approximate:    approximate,
		Breakdown: dto.OnlineExperienceVideoQuoteBreakdown{
			Resolution:                 resolution,
			Seconds:                    seconds,
			ReferenceImageCount:        images,
			ExtraReferenceVideoSeconds: inputSeconds,
		},
	}, nil
}

func estimateOnlineExperienceVideoCost(spec ratio_setting.VideoModelSpec, resolution string, seconds, inputSeconds, images int) (float64, bool, error) {
	if spec.Pricing.Mode == "tokens" {
		rate, ok := spec.Pricing.Rates[resolution]
		if !ok || rate.Output <= 0 {
			return 0, true, ErrOnlineExperienceVideoEstimateUnavailable
		}
		outputPerSecond := model.OfficialVideoSecondCNY(rate.Output, resolution)
		if outputPerSecond == nil {
			return 0, true, ErrOnlineExperienceVideoEstimateUnavailable
		}
		cost := *outputPerSecond * float64(seconds)
		if inputSeconds > 0 {
			if rate.Input <= 0 {
				return 0, true, ErrOnlineExperienceVideoEstimateUnavailable
			}
			inputPerSecond := model.OfficialVideoSecondCNY(rate.Input, resolution)
			if inputPerSecond == nil {
				return 0, true, ErrOnlineExperienceVideoEstimateUnavailable
			}
			cost += *inputPerSecond * float64(inputSeconds)
		}
		return cost, true, nil
	}
	cost, err := spec.Pricing.Cost(resolution, seconds, inputSeconds, images)
	if err != nil {
		return 0, false, ErrOnlineExperienceVideoParamsUnsupported
	}
	return cost, false, nil
}

func resolveOnlineExperienceVideoQuoteInputs(request dto.OnlineExperienceTaskSubmitRequest, spec ratio_setting.VideoModelSpec) (resolution string, seconds int, inputSeconds int, images int, err error) {
	if spec.Seconds == nil {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	resolution = optionalOnlineTaskStringValue(request.Resolution)
	if resolution == "" {
		resolution = spec.DefaultResolution()
	}
	if !common.StringsContains(spec.Resolutions, resolution) {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	seconds = spec.Seconds.Default
	if request.Seconds != nil {
		seconds = *request.Seconds
	}
	images = onlineExperienceVideoReferenceImageCount(request)
	maxSeconds := spec.Seconds.Max
	if images > 0 && spec.Seconds.MaxWithImages > 0 {
		maxSeconds = spec.Seconds.MaxWithImages
	}
	if seconds < spec.Seconds.Min || seconds > maxSeconds {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	if request.InputSeconds != nil {
		inputSeconds = *request.InputSeconds
	}
	// Online tasks currently accept image artifacts only; no reference video is
	// sent by BuildOnlineExperienceVideoUpstreamBody. Never quote fictitious input.
	if inputSeconds != 0 {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	if spec.Videos.MaxTotalSeconds > 0 && float64(inputSeconds) > spec.Videos.MaxTotalSeconds {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	if request.Operation == constant.TaskActionImage2Video {
		if images < 1 || (spec.Images.Max > 0 && images > spec.Images.Max) || (spec.Images.Min > 0 && images < spec.Images.Min) {
			return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
		}
	} else if images != 0 {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	ratio := optionalOnlineTaskStringValue(request.Ratio)
	if ratio != "" && len(spec.Ratios) > 0 && !common.StringsContains(spec.Ratios, ratio) {
		return "", 0, 0, 0, ErrOnlineExperienceVideoParamsUnsupported
	}
	return resolution, seconds, inputSeconds, images, nil
}

func onlineExperienceVideoReferenceImageCount(request dto.OnlineExperienceTaskSubmitRequest) int {
	if request.Operation != constant.TaskActionImage2Video {
		return 0
	}
	ids := onlineExperienceVideoSourceIDs(request)
	return len(ids)
}

func onlineExperienceVideoSourceIDs(request dto.OnlineExperienceTaskSubmitRequest) []string {
	return onlineExperienceSourceArtifactIDs(request)
}

func ValidateOnlineExperienceVideoSources(userID int, request dto.OnlineExperienceTaskSubmitRequest, spec ratio_setting.VideoModelSpec) error {
	ids := onlineExperienceVideoSourceIDs(request)
	switch request.Operation {
	case constant.TaskActionText2Video:
		if spec.Images.Min > 0 {
			return ErrOnlineExperienceVideoParamsUnsupported
		}
		if len(ids) > 0 {
			return ErrOnlineExperienceVideoParamsUnsupported
		}
		return nil
	case constant.TaskActionImage2Video:
		if optionalOnlineTaskStringValue(request.SourceArtifactID) == "" {
			return ErrOnlineExperienceVideoRequiredImageMissing
		}
		if spec.Images.Max > 0 && len(ids) > spec.Images.Max {
			return ErrOnlineExperienceVideoParamsUnsupported
		}
		if spec.Images.Min > 0 && len(ids) < spec.Images.Min {
			return ErrOnlineExperienceVideoParamsUnsupported
		}
		for _, id := range ids {
			artifact, err := model.GetArtifactByPublicID(userID, id)
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrOnlineExperienceVideoSourceNotFound
				}
				return err
			}
			if artifact.Status != model.ArtifactStatusReady || artifact.Type != model.ArtifactTypeImage || !strings.HasPrefix(strings.ToLower(artifact.MimeType), "image/") {
				return ErrOnlineExperienceVideoParamsUnsupported
			}
			if spec.Images.MaxBytes > 0 && artifact.SizeBytes > int64(spec.Images.MaxBytes) {
				return ErrOnlineExperienceVideoParamsUnsupported
			}
		}
		return nil
	default:
		return ErrOnlineExperienceVideoParamsUnsupported
	}
}

func BuildOnlineExperienceVideoUpstreamBody(ctx context.Context, userID int, request dto.OnlineExperienceTaskSubmitRequest, spec ratio_setting.VideoModelSpec) ([]byte, error) {
	resolution, seconds, _, _, err := resolveOnlineExperienceVideoQuoteInputs(request, spec)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"model":      request.Model,
		"prompt":     request.Prompt,
		"duration":   seconds,
		"seconds":    strconv.Itoa(seconds),
		"resolution": resolution,
	}
	if ratio := optionalOnlineTaskStringValue(request.Ratio); ratio != "" {
		body["ratio"] = ratio
	}
	if request.Operation == constant.TaskActionImage2Video {
		items, err := loadOnlineExperienceVideoReferenceImages(ctx, userID, request, spec)
		if err != nil {
			return nil, err
		}
		switch spec.Payload {
		case "grok":
			if len(items) == 1 {
				body["input_reference"] = items[0]
			} else {
				body["reference_image_urls"] = items
			}
		default:
			content := make([]map[string]any, 0, len(items))
			for _, url := range items {
				content = append(content, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": url},
				})
			}
			body["content"] = content
		}
	}
	return common.Marshal(body)
}

func loadOnlineExperienceVideoReferenceImages(ctx context.Context, userID int, request dto.OnlineExperienceTaskSubmitRequest, spec ratio_setting.VideoModelSpec) ([]string, error) {
	ids := onlineExperienceVideoSourceIDs(request)
	urls := make([]string, 0, len(ids))
	for _, id := range ids {
		artifact, err := model.GetArtifactByPublicID(userID, id)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrOnlineExperienceVideoSourceNotFound
			}
			return nil, err
		}
		reader, meta, err := GetArtifactObjectStore().Get(ctx, artifact.StorageKey)
		if err != nil {
			return nil, err
		}
		payload, readErr := io.ReadAll(io.LimitReader(reader, int64(spec.Images.MaxBytes)+1))
		_ = reader.Close()
		if readErr != nil {
			return nil, readErr
		}
		if spec.Images.MaxBytes > 0 && int64(len(payload)) > int64(spec.Images.MaxBytes) {
			return nil, ErrOnlineExperienceVideoParamsUnsupported
		}
		mimeType := strings.TrimSpace(artifact.MimeType)
		if mimeType == "" {
			mimeType = strings.TrimSpace(meta.ContentType)
		}
		if mimeType == "" {
			mimeType = "image/png"
		}
		urls = append(urls, "data:"+mimeType+";base64,"+base64.StdEncoding.EncodeToString(payload))
	}
	return urls, nil
}

func ApplyOnlineExperienceVideoRelaySuccess(existing *model.Task, platform constant.TaskPlatform, channelID int, quota int, taskData []byte, upstreamTaskID string, resultObjectKey string, billing *model.TaskBillingContext, properties model.Properties, private model.TaskPrivateData) error {
	if existing == nil {
		return errors.New("video task is nil")
	}
	now := common.GetTimestamp()
	existing.UpdatedAt = now
	if platform != "" {
		existing.Platform = platform
	}
	existing.ChannelId = channelID
	existing.Quota = quota
	existing.Data = taskData
	existing.Status = model.TaskStatusNotStart
	existing.Progress = "0%"
	existing.Properties = properties
	private.UpstreamTaskID = upstreamTaskID
	private.ResultObjectKey = resultObjectKey
	if billing != nil {
		private.BillingContext = billing
	}
	existing.PrivateData = private
	return model.DB.Save(existing).Error
}

func FailOnlineExperienceVideoSubmit(userID int, taskID string, code string, message string) error {
	now := common.GetTimestamp()
	taskID = strings.TrimSpace(taskID)
	if userID <= 0 || taskID == "" {
		return ErrOnlineExperienceTaskNotFound
	}
	return withArtifactStorageMutation(func() error {
		return model.DB.Transaction(func(tx *gorm.DB) error {
			if err := lockArtifactStorageUser(tx, userID); err != nil {
				return err
			}
			var task model.Task
			if err := tx.Where("user_id = ? AND task_id = ?", userID, taskID).First(&task).Error; err != nil {
				return err
			}
			// Never turn an accepted upstream task into a failed submission.
			if task.Status == model.TaskStatusSuccess || task.PrivateData.UpstreamTaskID != "" {
				return errors.New("video submission already accepted")
			}
			result := tx.Model(&model.Task{}).Where("id = ? AND status = ?", task.ID, task.Status).Updates(map[string]any{
				"status": model.TaskStatusFailure, "progress": "100%", "fail_reason": message, "finish_time": now, "updated_at": now,
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("video submission changed")
			}
			if err := releaseFailedOnlineVideoArtifact(tx, userID, taskID); err != nil {
				return err
			}
			// Close only the unfunded admission record. Funded/uncertain provider
			// submissions retain their canonical reconciliation state.
			if err := tx.Model(&model.VideoSubmission{}).
				Where("user_id = ? AND public_task_id = ? AND state = ? AND task_id = ? AND reserved_quota = ?", userID, taskID, "submitting", 0, 0).
				Updates(map[string]any{"state": "failed", "updated_at": now}).Error; err != nil {
				return err
			}
			return tx.Model(&model.OnlineTaskOperation{}).Where("user_id = ? AND task_id = ?", userID, taskID).Updates(map[string]any{
				"dispatch_phase": model.OnlineTaskDispatchPhaseTerminal, "error_code": code, "error_message": message, "updated_at": now,
			}).Error
		})
	})
}

func releaseFailedOnlineVideoArtifact(tx *gorm.DB, userID int, taskID string) error {
	return tx.Model(&model.Artifact{}).Where("user_id = ? AND task_id = ? AND status = ?", userID, taskID, model.ArtifactStatusUploading).
		Updates(map[string]any{"status": model.ArtifactStatusFailed, "size_bytes": 0, "updated_at": common.GetTimestamp()}).Error
}

func ListOnlineExperienceTaskSnapshots(userID int, startIdx int, num int) ([]*OnlineExperienceTaskSnapshot, int64, error) {
	if userID <= 0 {
		return nil, 0, errors.New("invalid online experience user")
	}
	if num <= 0 {
		num = 10
	}
	var total int64
	query := model.DB.Model(&model.OnlineTaskOperation{}).Where("user_id = ?", userID)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var operations []model.OnlineTaskOperation
	if err := query.Order("created_at DESC, id DESC").Limit(num).Offset(startIdx).Find(&operations).Error; err != nil {
		return nil, 0, err
	}
	snapshots := make([]*OnlineExperienceTaskSnapshot, 0, len(operations))
	for i := range operations {
		snapshot, err := GetOnlineExperienceTaskSnapshot(userID, operations[i].TaskID)
		if err != nil {
			return nil, 0, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, total, nil
}

func ArchiveOnlineExperienceVideoIfNeeded(ctx context.Context, snapshot *OnlineExperienceTaskSnapshot) error {
	return archiveOnlineExperienceVideo(ctx, snapshot)
}

func archiveOnlineExperienceVideoImpl(ctx context.Context, snapshot *OnlineExperienceTaskSnapshot) error {
	if snapshot == nil || snapshot.Task == nil || snapshot.Artifact == nil || snapshot.Operation == nil {
		return nil
	}
	if !isOnlineExperienceVideoOperation(snapshot.Operation.Operation) {
		return nil
	}
	if snapshot.Task.Status == model.TaskStatusFailure {
		return withArtifactStorageMutation(func() error {
			return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := lockArtifactStorageUser(tx, snapshot.Task.UserId); err != nil {
					return err
				}
				return releaseFailedOnlineVideoArtifact(tx, snapshot.Task.UserId, snapshot.Task.TaskID)
			})
		})
	}
	if snapshot.Task.Status != model.TaskStatusSuccess {
		return nil
	}
	if snapshot.Artifact.Status == model.ArtifactStatusReady {
		return nil
	}
	if snapshot.Artifact.Status == model.ArtifactStatusDeleted {
		return errors.New("video artifact was deleted")
	}
	storageKey := strings.TrimSpace(snapshot.Artifact.StorageKey)
	if storageKey == "" {
		var err error
		storageKey, err = onlineExperienceVideoStorageKey(snapshot.Task.UserId, snapshot.Artifact.PublicID)
		if err != nil {
			return err
		}
	}
	stored, meta, err := storeOnlineVideoArchive(ctx, snapshot.Task, storageKey)
	if err != nil {
		_ = markOnlineExperienceVideoArchiveFailed(snapshot, err)
		return err
	}
	mimeType := meta.ContentType
	now := common.GetTimestamp()
	err = withArtifactStorageMutation(func() error {
		return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := lockArtifactStorageUser(tx, snapshot.Task.UserId); err != nil {
				return err
			}
			artifactResult := tx.Model(&model.Artifact{}).
				Where("user_id = ? AND public_id = ? AND task_id = ? AND status IN ?",
					snapshot.Task.UserId, snapshot.Artifact.PublicID, snapshot.Task.TaskID, []string{model.ArtifactStatusUploading, model.ArtifactStatusFailed}).
				Updates(map[string]any{
					"type":        model.ArtifactTypeVideo,
					"mime_type":   mimeType,
					"filename":    snapshot.Artifact.PublicID + ".mp4",
					"storage_key": stored.Key,
					"size_bytes":  stored.SizeBytes,
					"status":      model.ArtifactStatusReady,
					"updated_at":  now,
				})
			if artifactResult.Error != nil {
				return artifactResult.Error
			}
			if artifactResult.RowsAffected == 0 {
				// Only an actual ready row proves a concurrent archive completed.
				var current model.Artifact
				if err := tx.Where("user_id = ? AND public_id = ?", snapshot.Task.UserId, snapshot.Artifact.PublicID).First(&current).Error; err != nil {
					return err
				}
				if current.Status != model.ArtifactStatusReady {
					return errors.New("video artifact is not ready")
				}
				return nil
			}
			return tx.Model(&model.OnlineTaskOperation{}).
				Where("user_id = ? AND task_id = ?", snapshot.Task.UserId, snapshot.Task.TaskID).
				Updates(map[string]any{
					"dispatch_phase": model.OnlineTaskDispatchPhaseTerminal,
					"error_code":     "",
					"error_message":  "",
					"updated_at":     now,
				}).Error
		})
	})
	return err
}

func markOnlineExperienceVideoArchiveFailed(snapshot *OnlineExperienceTaskSnapshot, archiveErr error) error {
	if snapshot == nil || snapshot.Artifact == nil || snapshot.Task == nil {
		return nil
	}
	if errors.Is(archiveErr, errOnlineVideoArchiveTooLarge) {
		return model.DB.Model(&model.OnlineTaskOperation{}).
			Where("user_id = ? AND task_id = ?", snapshot.Task.UserId, snapshot.Task.TaskID).
			Updates(map[string]any{
				"dispatch_phase": model.OnlineTaskDispatchPhaseTerminal,
				"error_code":     "archive_too_large",
				"error_message":  "生成结果超过在线工作台 100 MiB 归档上限，请直接下载保存。",
				"updated_at":     common.GetTimestamp(),
			}).Error
	}
	// A paid successful video still needs archival. Keep its reservation and
	// retryable placeholder; do not free space or overwrite a concurrent ready row.
	return model.DB.Model(&model.OnlineTaskOperation{}).
		Where("user_id = ? AND task_id = ?", snapshot.Task.UserId, snapshot.Task.TaskID).
		Updates(map[string]any{"error_code": "archive_pending", "error_message": "视频已生成，正在恢复保存。", "updated_at": common.GetTimestamp()}).Error
}

func loadOnlineExperienceVideoBytes(ctx context.Context, task *model.Task) ([]byte, string, error) {
	if task == nil {
		return nil, "", errors.New("video task is nil")
	}
	if key := strings.TrimSpace(task.PrivateData.ResultObjectKey); key != "" {
		kind, _, parseErr := ParseObjectKey(key)
		store, storeErr := managedVideoDataStore(key)
		if parseErr == nil && kind == ObjectKindTransientVideo && storeErr == nil {
			reader, meta, err := store.Get(ctx, key)
			if err == nil {
				payload, readErr := io.ReadAll(io.LimitReader(reader, MaxInlineVideoBytes+1))
				_ = reader.Close()
				if readErr != nil {
					return nil, "", readErr
				}
				if int64(len(payload)) > MaxInlineVideoBytes {
					return nil, "", errors.New("video result exceeds inline read limit")
				}
				return payload, meta.ContentType, nil
			}
		}
	}
	if url := strings.TrimSpace(task.PrivateData.ResultURL); strings.HasPrefix(url, "data:") {
		return decodeDataURL(url)
	}
	return loadOnlineVideoHTTPResult(ctx, task)
}

func ResolveOnlineExperienceVideoSpec(modelName string, group string) (ratio_setting.VideoModelSpec, error) {
	spec, ok := ratio_setting.ResolveVideoCapability(modelName, group)
	if !ok {
		return ratio_setting.VideoModelSpec{}, ErrOnlineExperienceCapabilityUnavailable
	}
	return spec, nil
}
