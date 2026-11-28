package service

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	PresentationPPTXMimeType          = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	MaxPresentationPPTXOutputBytes    = 50 << 20
	PresentationDefaultTimeoutSecs    = 300
	PresentationHeartbeatTimeoutSecs  = 60
	PresentationHeartbeatIntervalSecs = 30
)

var errPresentationTaskStatusRace = errors.New("presentation task status race")

type PresentationJobInput struct {
	UserID            int      `json:"user_id"`
	SessionID         string   `json:"session_id,omitempty"`
	MessageID         string   `json:"message_id,omitempty"`
	Topic             string   `json:"topic"`
	Audience          string   `json:"audience,omitempty"`
	Language          string   `json:"language,omitempty"`
	SlideCount        int      `json:"slide_count,omitempty"`
	TemplateID        string   `json:"template_id,omitempty"`
	SourceArtifactIDs []string `json:"source_artifact_ids,omitempty"`
	TimeoutSeconds    int64    `json:"timeout_seconds,omitempty"`
}

type presentationTaskData struct {
	PresentationJobInput
	ArtifactID    string `json:"artifact_id,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
	ErrorMessage  string `json:"error_message,omitempty"`
	GeneratedBy   string `json:"generated_by,omitempty"`
	GeneratedNote string `json:"generated_note,omitempty"`
}

type presentationSlide struct {
	Title string
	Body  []string
}

func RunPresentationJob(ctx context.Context, taskID string) (err error) {
	taskID = strings.TrimSpace(taskID)
	defer func() {
		if recovered := recover(); recovered != nil {
			message := fmt.Sprintf("PPT worker panic: %v", recovered)
			err = FailPresentationTaskByID(ctx, taskID, "worker_panic", message)
		}
	}()
	task, exists, err := model.GetByOnlyTaskId(taskID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("presentation task not found: %s", taskID)
	}
	if task.Platform != constant.TaskPlatformPresentation {
		return fmt.Errorf("task %s is not a presentation task", taskID)
	}
	if !presentationTaskWasPreConsumed(task) {
		return failPresentationTaskWithoutRefund(ctx, task, "billing_not_preconsumed", "PPT 任务计费状态异常")
	}
	var data presentationTaskData
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &data); err != nil {
			return failPresentationTask(ctx, task, "invalid_task_data", "任务数据格式错误")
		}
	}
	input := data.PresentationJobInput
	if input.UserID == 0 {
		input.UserID = task.UserId
	}
	if strings.TrimSpace(input.Topic) == "" {
		return failPresentationTask(ctx, task, "invalid_topic", "PPT 主题不能为空")
	}

	now := common.GetTimestamp()
	task.Status = model.TaskStatusInProgress
	task.Progress = "20%"
	task.StartTime = now
	task.UpdatedAt = now
	won, err := task.UpdateWithStatus(model.TaskStatusQueued)
	if err != nil {
		return err
	}
	if !won {
		logger.LogInfo(ctx, fmt.Sprintf("presentation task %s already transitioned before worker start", task.TaskID))
		return nil
	}
	heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
	defer stopHeartbeat()
	go runPresentationHeartbeat(heartbeatCtx, task.TaskID, time.Duration(PresentationHeartbeatIntervalSecs)*time.Second)

	pptx, err := BuildPresentationPPTX(input)
	if err != nil {
		return failPresentationTask(ctx, task, "pptx_generation_failed", err.Error())
	}
	if presentationPPTXOutputTooLarge(int64(len(pptx))) {
		return failPresentationTask(ctx, task, "artifact_too_large", "")
	}
	task.Progress = "70%"
	task.UpdatedAt = common.GetTimestamp()
	won, err = task.UpdateWithStatus(model.TaskStatusInProgress)
	if err != nil {
		return err
	}
	if !won {
		logger.LogInfo(ctx, fmt.Sprintf("presentation task %s already transitioned during progress update", task.TaskID))
		return nil
	}

	artifactID := strings.TrimSpace(data.ArtifactID)
	fixedArtifact := artifactID != ""
	if !fixedArtifact {
		artifactID = model.GenerateArtifactID()
	}
	filename := presentationFilename(input.Topic)
	storageKey, err := BuildArtifactStorageKey(task.UserId, artifactID, filename)
	if err != nil {
		return failPresentationTask(ctx, task, "artifact_storage_failed", err.Error())
	}
	stored, err := GetArtifactObjectStore().Put(ctx, storageKey, bytes.NewReader(pptx), PresentationPPTXMimeType)
	if err != nil {
		return failPresentationTask(ctx, task, "artifact_storage_failed", err.Error())
	}
	parentPublicID := findPresentationParentArtifactID(task.UserId, input.SourceArtifactIDs)
	metadata, err := common.Marshal(map[string]any{
		"topic":               input.Topic,
		"audience":            input.Audience,
		"language":            normalizePresentationLanguage(input.Language),
		"slide_count":         normalizePresentationSlideCount(input.SlideCount),
		"template_id":         input.TemplateID,
		"source_artifact_ids": input.SourceArtifactIDs,
		"generated_by":        "beefapi.presentation_worker",
	})
	if err != nil {
		DeleteArtifactObjectBestEffort(ctx, stored.Key, "presentation artifact metadata marshal failure")
		return failPresentationTask(ctx, task, "artifact_metadata_failed", err.Error())
	}
	data.ArtifactID = artifactID
	data.GeneratedBy = "beefapi.presentation_worker"
	data.GeneratedNote = "minimal_pptx"
	payload, err := common.Marshal(data)
	if err != nil {
		DeleteArtifactObjectBestEffort(ctx, stored.Key, "presentation task payload marshal failure")
		return failPresentationTask(ctx, task, "task_update_failed", err.Error())
	}
	if fixedArtifact {
		err = finishFixedPresentationTask(ctx, task, artifactID, stored, filename, string(metadata), payload)
		if err != nil {
			cleanupPresentationStoredObjectAfterTerminalFailure(ctx, task.UserId, artifactID, stored.Key)
			if errors.Is(err, errPresentationTaskStatusRace) {
				current, exists, readErr := model.GetByOnlyTaskId(task.TaskID)
				if readErr == nil && exists && (current.Status == model.TaskStatusSuccess || current.Status == model.TaskStatusFailure) {
					logger.LogInfo(ctx, fmt.Sprintf("presentation task %s already transitioned before fixed artifact success", task.TaskID))
					return nil
				}
				return failPresentationTask(ctx, task, "artifact_create_failed", "fixed presentation artifact is unavailable")
			}
			return failPresentationTask(ctx, task, "task_update_failed", err.Error())
		}
		return nil
	}
	err = finishDynamicPresentationTask(ctx, task, &model.Artifact{
		PublicID:        artifactID,
		UserId:          task.UserId,
		SessionPublicID: input.SessionID,
		MessagePublicID: input.MessageID,
		TaskID:          task.TaskID,
		ParentPublicID:  parentPublicID,
		Type:            model.ArtifactTypePPTX,
		MimeType:        PresentationPPTXMimeType,
		Filename:        filename,
		StorageKey:      stored.Key,
		SizeBytes:       stored.SizeBytes,
		Status:          model.ArtifactStatusReady,
		MetadataJSON:    string(metadata),
	}, payload)
	if err != nil {
		DeleteArtifactObjectBestEffort(ctx, stored.Key, "presentation artifact metadata create failure")
		return failPresentationTask(ctx, task, "artifact_create_failed", err.Error())
	}
	return nil
}

func finishFixedPresentationTask(
	ctx context.Context,
	task *model.Task,
	artifactID string,
	stored StoredObject,
	filename string,
	metadataJSON string,
	payload []byte,
) error {
	if task == nil || strings.TrimSpace(artifactID) == "" || strings.TrimSpace(stored.Key) == "" {
		return errors.New("invalid fixed presentation artifact")
	}
	if common.UsingSQLite {
		sqliteArtifactStorageLimitMu.Lock()
		defer sqliteArtifactStorageLimitMu.Unlock()
	}
	now := common.GetTimestamp()
	pending := presentationSuccessSnapshot(task, payload, now)
	var billing model.TaskBillingResult
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var currentTask model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND task_id = ? AND platform = ?", task.ID, task.UserId, task.TaskID, constant.TaskPlatformPresentation).
			First(&currentTask).Error; err != nil {
			return err
		}
		var artifact model.Artifact
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND public_id = ? AND task_id = ?", task.UserId, artifactID, task.TaskID).
			First(&artifact).Error; err != nil {
			return err
		}
		if currentTask.Status != model.TaskStatusInProgress || artifact.Status != model.ArtifactStatusUploading {
			return errPresentationTaskStatusRace
		}
		if !presentationTaskWasPreConsumed(&currentTask) {
			return errors.New("presentation task was not preconsumed")
		}
		if err := lockArtifactStorageUser(tx, task.UserId); err != nil {
			return err
		}
		artifactResult := tx.Model(&model.Artifact{}).
			Where("id = ? AND user_id = ? AND public_id = ? AND task_id = ? AND status = ?",
				artifact.ID, task.UserId, artifactID, task.TaskID, model.ArtifactStatusUploading).
			Updates(map[string]interface{}{
				"mime_type":     PresentationPPTXMimeType,
				"filename":      filename,
				"storage_key":   stored.Key,
				"size_bytes":    stored.SizeBytes,
				"status":        model.ArtifactStatusReady,
				"metadata_json": metadataJSON,
				"updated_at":    now,
			})
		if artifactResult.Error != nil {
			return artifactResult.Error
		}
		if artifactResult.RowsAffected != 1 {
			return errPresentationTaskStatusRace
		}
		var err error
		billing, err = model.CompleteTaskBillingWithDB(tx, &pending, model.TaskStatusInProgress, task.Quota, false)
		if err != nil {
			return err
		}
		if !billing.Won {
			return errPresentationTaskStatusRace
		}
		return nil
	})
	if err != nil {
		return err
	}
	*task = pending
	publishPresentationBilling(ctx, task, billing, "presentation task settle")
	return nil
}

func presentationSuccessSnapshot(task *model.Task, payload []byte, now int64) model.Task {
	pending := *task
	pending.Data = payload
	pending.Status = model.TaskStatusSuccess
	pending.Progress = "100%"
	pending.FinishTime = now
	pending.UpdatedAt = now
	return pending
}

func publishPresentationBilling(ctx context.Context, task *model.Task, result model.TaskBillingResult, reason string) {
	if !result.Won {
		return
	}
	model.PublishTaskBillingCommit(task, result)
	RecordTaskBillingCommit(ctx, task, result, reason)
}

func NewPresentationTaskPayload(input PresentationJobInput, artifactID string) ([]byte, error) {
	return common.Marshal(presentationTaskData{
		PresentationJobInput: input,
		ArtifactID:           strings.TrimSpace(artifactID),
	})
}

func finishDynamicPresentationTask(ctx context.Context, task *model.Task, artifact *model.Artifact, payload []byte) error {
	if task == nil || artifact == nil || artifact.UserId != task.UserId || artifact.TaskID != task.TaskID {
		return errors.New("invalid dynamic presentation artifact")
	}
	if common.UsingSQLite {
		sqliteArtifactStorageLimitMu.Lock()
		defer sqliteArtifactStorageLimitMu.Unlock()
	}
	pending := presentationSuccessSnapshot(task, payload, common.GetTimestamp())
	artifactCopy := *artifact
	var billing model.TaskBillingResult
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND task_id = ? AND platform = ?", task.ID, task.UserId, task.TaskID, constant.TaskPlatformPresentation).First(&current).Error; err != nil {
			return err
		}
		if current.Status != model.TaskStatusInProgress {
			return errPresentationTaskStatusRace
		}
		if !presentationTaskWasPreConsumed(&current) {
			return errors.New("presentation task was not preconsumed")
		}
		if err := lockArtifactStorageUser(tx, task.UserId); err != nil {
			return err
		}
		if _, err := model.CreateArtifactWithDB(tx, &artifactCopy); err != nil {
			return err
		}
		var err error
		billing, err = model.CompleteTaskBillingWithDB(tx, &pending, model.TaskStatusInProgress, task.Quota, false)
		if err != nil {
			return err
		}
		if !billing.Won {
			return errPresentationTaskStatusRace
		}
		return nil
	})
	if err != nil {
		return err
	}
	*task = pending
	publishPresentationBilling(ctx, task, billing, "presentation task settle")
	return nil
}

func cleanupPresentationStoredObjectAfterTerminalFailure(ctx context.Context, userID int, artifactID string, storageKey string) {
	if strings.TrimSpace(storageKey) == "" {
		return
	}
	cleanupCtx := ctx
	cleanupCancel := func() {}
	if cleanupCtx == nil || cleanupCtx.Err() != nil {
		cleanupCtx, cleanupCancel = context.WithTimeout(context.Background(), 30*time.Second)
	}
	defer cleanupCancel()
	var artifact model.Artifact
	if err := model.DB.WithContext(cleanupCtx).
		Select("status", "storage_key").
		Where("user_id = ? AND public_id = ?", userID, strings.TrimSpace(artifactID)).
		First(&artifact).Error; err != nil {
		return
	}
	if artifact.Status == model.ArtifactStatusReady && artifact.StorageKey == storageKey {
		return
	}
	DeleteArtifactObjectBestEffort(cleanupCtx, storageKey, "fixed presentation terminal race")
}

func runPresentationHeartbeat(ctx context.Context, taskID string, interval time.Duration) {
	if strings.TrimSpace(taskID) == "" || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			alive, err := model.HeartbeatTaskIfStatus(taskID, model.TaskStatusInProgress, common.GetTimestamp())
			if err != nil {
				logger.LogError(ctx, fmt.Sprintf("presentation task %s heartbeat update failed: %v", taskID, err))
				continue
			}
			if !alive {
				return
			}
		}
	}
}

func FailPresentationTaskByID(ctx context.Context, taskID string, code string, message string) error {
	task, exists, err := model.GetByOnlyTaskId(strings.TrimSpace(taskID))
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%s: %s", code, message)
	}
	return failPresentationTask(ctx, task, code, message)
}

func failPresentationTask(ctx context.Context, task *model.Task, code string, message string) error {
	return failPresentationTaskWithRefund(ctx, task, code, message, true)
}

func failPresentationTaskWithoutRefund(ctx context.Context, task *model.Task, code string, message string) error {
	return failPresentationTaskWithRefund(ctx, task, code, message, false)
}

func failPresentationTaskWithRefund(ctx context.Context, task *model.Task, code string, message string, refund bool) error {
	if task == nil {
		return fmt.Errorf("%s: %s", code, message)
	}
	fromStatus := task.Status
	if fromStatus == model.TaskStatusSuccess || fromStatus == model.TaskStatusFailure {
		return fmt.Errorf("%s: %s", code, message)
	}
	pending := *task
	var data presentationTaskData
	if len(task.Data) > 0 {
		_ = common.Unmarshal(task.Data, &data)
	}
	data.ErrorCode = code
	data.ErrorMessage = safePresentationFailReason(code, message)
	payload, _ := common.Marshal(data)
	now := common.GetTimestamp()
	pending.Status = model.TaskStatusFailure
	pending.FailReason = data.ErrorMessage
	pending.Data = payload
	pending.UpdatedAt = now
	pending.FinishTime = now
	pending.Progress = "100%"
	won, err := transitionPresentationTaskFailure(ctx, &pending, fromStatus, data.ArtifactID, refund, code+": "+message)
	if err != nil {
		return err
	}
	if !won {
		logger.LogInfo(ctx, fmt.Sprintf("presentation task %s already transitioned before failure refund", task.TaskID))
		return fmt.Errorf("%s: %s", code, message)
	}
	*task = pending
	if message != data.ErrorMessage {
		logger.LogWarn(ctx, fmt.Sprintf("presentation task %s failed with sanitized reason code=%s raw=%s", task.TaskID, code, message))
	}
	return fmt.Errorf("%s: %s", code, message)
}

func transitionPresentationTaskFailure(ctx context.Context, task *model.Task, fromStatus model.TaskStatus, artifactID string, refund bool, reason string) (bool, error) {
	if task == nil {
		return false, errors.New("presentation task is nil")
	}
	won := false
	pending := *task
	var billing model.TaskBillingResult
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND task_id = ? AND platform = ?", task.ID, task.UserId, task.TaskID, constant.TaskPlatformPresentation).
			First(&current).Error; err != nil {
			return err
		}
		if current.Status != fromStatus {
			return nil
		}
		if refund && presentationTaskWasPreConsumed(&current) {
			var err error
			billing, err = model.CompleteTaskBillingWithDB(tx, &pending, fromStatus, 0, true)
			if err != nil {
				return err
			}
			if !billing.Won {
				return nil
			}
		} else {
			result := tx.Model(&model.Task{}).
				Where("id = ? AND user_id = ? AND task_id = ? AND status = ?", current.ID, task.UserId, task.TaskID, fromStatus).
				Updates(map[string]interface{}{
					"status":      task.Status,
					"fail_reason": task.FailReason,
					"data":        task.Data,
					"updated_at":  task.UpdatedAt,
					"finish_time": task.FinishTime,
					"progress":    task.Progress,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errPresentationTaskStatusRace
			}
		}
		artifactID = strings.TrimSpace(artifactID)
		if artifactID != "" {
			var artifact model.Artifact
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("user_id = ? AND public_id = ? AND task_id = ?", task.UserId, artifactID, task.TaskID).
				First(&artifact).Error; err != nil {
				return err
			}
			if artifact.Status == model.ArtifactStatusUploading {
				artifactResult := tx.Model(&model.Artifact{}).
					Where("id = ? AND user_id = ? AND status = ?", artifact.ID, task.UserId, model.ArtifactStatusUploading).
					Updates(map[string]interface{}{
						"status":      model.ArtifactStatusFailed,
						"storage_key": "",
						"size_bytes":  int64(0),
						"updated_at":  task.UpdatedAt,
					})
				if artifactResult.Error != nil {
					return artifactResult.Error
				}
				if artifactResult.RowsAffected != 1 {
					return errPresentationTaskStatusRace
				}
			} else if artifact.Status != model.ArtifactStatusDeleted && artifact.Status != model.ArtifactStatusFailed {
				return errPresentationTaskStatusRace
			}
			if err := tx.Model(&model.PresentationJobIdempotency{}).
				Where("user_id = ? AND task_id = ? AND dispatch_state = ?", task.UserId, task.TaskID, model.PresentationJobDispatchPending).
				Updates(map[string]interface{}{
					"dispatch_state": model.PresentationJobDispatchCancelled,
					"updated_at":     task.UpdatedAt,
				}).Error; err != nil {
				return err
			}
		}
		won = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if won {
		*task = pending
		publishPresentationBilling(ctx, task, billing, reason)
	}
	return won, nil
}

func markPresentationTimeout(task *model.Task, reason string) {
	if task == nil {
		return
	}
	data := make(map[string]any)
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &data); err != nil || data == nil {
			data = make(map[string]any)
		}
	}
	errorMessage := safePresentationFailReason("worker_timeout", reason)
	data["error_code"] = "worker_timeout"
	data["error_message"] = errorMessage
	payload, _ := common.Marshal(data)
	task.Data = payload
	task.FailReason = errorMessage
}

func failTimedOutPresentationTask(ctx context.Context, task *model.Task, reason string, now int64) (bool, error) {
	if task == nil {
		return false, nil
	}
	fromStatus := task.Status
	if fromStatus == model.TaskStatusSuccess || fromStatus == model.TaskStatusFailure {
		return false, nil
	}
	pending := *task
	var data presentationTaskData
	if len(task.Data) > 0 {
		_ = common.Unmarshal(task.Data, &data)
	}
	pending.Status = model.TaskStatusFailure
	pending.Progress = "100%"
	pending.FinishTime = now
	pending.UpdatedAt = now
	markPresentationTimeout(&pending, reason)
	won, err := transitionPresentationTaskFailure(ctx, &pending, fromStatus, data.ArtifactID, true, reason)
	if err != nil || !won {
		return won, err
	}
	*task = pending
	return true, nil
}

func presentationTaskTimeoutSeconds(task *model.Task) int64 {
	return PresentationTaskTimeoutSeconds(task)
}

func PresentationTaskTimeoutSeconds(task *model.Task) int64 {
	if task == nil || len(task.Data) == 0 {
		return PresentationDefaultTimeoutSecs
	}
	var data presentationTaskData
	if err := common.Unmarshal(task.Data, &data); err != nil {
		return PresentationDefaultTimeoutSecs
	}
	if data.TimeoutSeconds > 0 {
		return data.TimeoutSeconds
	}
	return PresentationDefaultTimeoutSecs
}

func presentationTaskTimedOut(task *model.Task, now int64) (bool, string) {
	if task == nil {
		return false, ""
	}
	if task.Status == model.TaskStatusInProgress && task.UpdatedAt > 0 && now-task.UpdatedAt > PresentationHeartbeatTimeoutSecs {
		return true, "PPT worker 心跳超时"
	}
	timeoutSeconds := presentationTaskTimeoutSeconds(task)
	if timeoutSeconds <= 0 {
		timeoutSeconds = PresentationDefaultTimeoutSecs
	}
	start := task.SubmitTime
	if start == 0 {
		start = task.CreatedAt
	}
	if start > 0 && now-start > timeoutSeconds {
		return true, fmt.Sprintf("PPT 任务超时（%d秒）", timeoutSeconds)
	}
	return false, ""
}

func presentationTaskWasPreConsumed(task *model.Task) bool {
	if task == nil {
		return false
	}
	return task.PrivateData.BillingContext != nil && task.PrivateData.BillingContext.PreConsumed
}

func safePresentationFailReason(code string, message string) string {
	switch strings.TrimSpace(code) {
	case "invalid_task_data":
		return "任务数据格式错误"
	case "invalid_topic":
		return "PPT 主题不能为空"
	case "billing_not_preconsumed":
		return "PPT 任务计费状态异常"
	case "artifact_too_large":
		return "您生成的演示文稿内容过于丰富，当前版本暂不支持超过 50MB 的文件。请尝试精简内容，或联系团队获取支持。"
	case "artifact_storage_failed":
		return "文件保存失败，请稍后重试。如果问题持续，请联系支持团队。"
	case "worker_panic", "presentation_worker_failed":
		return "内部错误，请稍后重试"
	case "worker_timeout":
		return "PPT 生成超时，已自动处理计费。"
	}
	if strings.TrimSpace(message) == "" {
		return "任务处理失败，请稍后重试"
	}
	return "任务处理失败，请稍后重试"
}

func presentationPPTXOutputTooLarge(sizeBytes int64) bool {
	return sizeBytes > MaxPresentationPPTXOutputBytes
}

func findPresentationParentArtifactID(userID int, sourceArtifactIDs []string) string {
	for _, id := range sourceArtifactIDs {
		artifact, err := model.GetArtifactByPublicID(userID, id)
		if err == nil && artifact.Type == model.ArtifactTypePPTX {
			return artifact.PublicID
		}
	}
	return ""
}

func BuildPresentationPPTX(input PresentationJobInput) ([]byte, error) {
	slides := buildPresentationSlides(input)
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	files := map[string]string{
		"[Content_Types].xml":                          contentTypesXML(len(slides)),
		"_rels/.rels":                                  packageRelsXML(),
		"docProps/app.xml":                             appPropsXML(len(slides)),
		"docProps/core.xml":                            corePropsXML(input.Topic),
		"ppt/presentation.xml":                         presentationXML(len(slides)),
		"ppt/_rels/presentation.xml.rels":              presentationRelsXML(len(slides)),
		"ppt/theme/theme1.xml":                         themeXML(),
		"ppt/slideMasters/slideMaster1.xml":            slideMasterXML(),
		"ppt/slideMasters/_rels/slideMaster1.xml.rels": slideMasterRelsXML(),
		"ppt/slideLayouts/slideLayout1.xml":            slideLayoutXML(),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": slideLayoutRelsXML(),
	}
	for i, slide := range slides {
		num := i + 1
		files[fmt.Sprintf("ppt/slides/slide%d.xml", num)] = slideXML(slide, num)
		files[fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", num)] = slideRelsXML()
	}
	for name, body := range files {
		writer, err := archive.Create(name)
		if err != nil {
			_ = archive.Close()
			return nil, err
		}
		if _, err := writer.Write([]byte(body)); err != nil {
			_ = archive.Close()
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func buildPresentationSlides(input PresentationJobInput) []presentationSlide {
	topic := strings.TrimSpace(input.Topic)
	audience := strings.TrimSpace(input.Audience)
	if audience == "" {
		audience = "目标用户"
	}
	language := normalizePresentationLanguage(input.Language)
	count := normalizePresentationSlideCount(input.SlideCount)
	slides := make([]presentationSlide, 0, count)
	slides = append(slides, presentationSlide{
		Title: topic,
		Body: []string{
			"Audience: " + audience,
			"Language: " + language,
			"Generated by BeefAPI online presentation job.",
		},
	})
	if count > 1 {
		slides = append(slides, presentationSlide{
			Title: "Context",
			Body: []string{
				"Clarify the user problem and desired outcome.",
				"Keep scope narrow enough for an online first draft.",
			},
		})
	}
	if count > 2 {
		slides = append(slides, presentationSlide{
			Title: "Key Points",
			Body: []string{
				"Describe the strongest claims first.",
				"Group details into short, editable bullets.",
				"Attach source artifacts when available.",
			},
		})
	}
	for len(slides) < count-1 {
		idx := len(slides) + 1
		slides = append(slides, presentationSlide{
			Title: "Section " + strconv.Itoa(idx),
			Body: []string{
				"Add the main idea for this section.",
				"Replace this draft text with domain detail.",
			},
		})
	}
	if count > 1 {
		slides = append(slides, presentationSlide{
			Title: "Next Steps",
			Body: []string{
				"Review structure and wording.",
				"Add visuals, speaker notes, and supporting data.",
			},
		})
	}
	return slides
}

func normalizePresentationSlideCount(count int) int {
	if count < 1 {
		return 6
	}
	if count > 20 {
		return 20
	}
	return count
}

func normalizePresentationLanguage(language string) string {
	language = strings.TrimSpace(language)
	if language == "" {
		return "zh-CN"
	}
	return language
}

func presentationFilename(topic string) string {
	filename := SanitizeArtifactFilename(strings.TrimSpace(topic))
	if strings.EqualFold(filepath.Ext(filename), ".pptx") {
		return filename
	}
	return filename + ".pptx"
}

func xmlText(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"\"", "&quot;",
		"'", "&apos;",
	)
	return replacer.Replace(value)
}

func contentTypesXML(slideCount int) string {
	var builder strings.Builder
	builder.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	builder.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	builder.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	builder.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	builder.WriteString(`<Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>`)
	builder.WriteString(`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`)
	builder.WriteString(`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>`)
	builder.WriteString(`<Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>`)
	builder.WriteString(`<Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/>`)
	builder.WriteString(`<Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/>`)
	for i := 1; i <= slideCount; i++ {
		builder.WriteString(fmt.Sprintf(`<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, i))
	}
	builder.WriteString(`</Types>`)
	return builder.String()
}

func packageRelsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/><Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/></Relationships>`
}

func appPropsXML(slideCount int) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes"><Application>BeefAPI</Application><PresentationFormat>On-screen Show (16:9)</PresentationFormat><Slides>%d</Slides><Company>QuantumNous</Company></Properties>`, slideCount)
}

func corePropsXML(topic string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:dcmitype="http://purl.org/dc/dcmitype/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><dc:title>%s</dc:title><dc:creator>BeefAPI</dc:creator><cp:lastModifiedBy>BeefAPI</cp:lastModifiedBy></cp:coreProperties>`, xmlText(topic))
}

func presentationXML(slideCount int) string {
	var builder strings.Builder
	builder.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:presentation xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main">`)
	builder.WriteString(`<p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>`)
	for i := 1; i <= slideCount; i++ {
		builder.WriteString(fmt.Sprintf(`<p:sldId id="%d" r:id="rId%d"/>`, 255+i, i+1))
	}
	builder.WriteString(`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000" type="wide"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`)
	return builder.String()
}

func presentationRelsXML(slideCount int) string {
	var builder strings.Builder
	builder.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	builder.WriteString(`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>`)
	for i := 1; i <= slideCount; i++ {
		builder.WriteString(fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, i+1, i))
	}
	builder.WriteString(`</Relationships>`)
	return builder.String()
}

func slideXML(slide presentationSlide, index int) string {
	bodyY := 1700000
	var builder strings.Builder
	builder.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:bg><p:bgPr><a:solidFill><a:srgbClr val="F8FAFC"/></a:solidFill><a:effectLst/></p:bgPr></p:bg><p:spTree>`)
	builder.WriteString(groupShapeXML())
	builder.WriteString(shapeTextXML(index*10+1, "title", xmlText(slide.Title), 650000, 520000, 10800000, 740000, 3600, true))
	for i, line := range slide.Body {
		builder.WriteString(shapeTextXML(index*10+i+2, "body", xmlText(line), 980000, bodyY+(i*620000), 10200000, 520000, 2200, false))
	}
	builder.WriteString(`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`)
	return builder.String()
}

func groupShapeXML() string {
	return `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`
}

func shapeTextXML(id int, name string, text string, x int, y int, cx int, cy int, fontSize int, title bool) string {
	color := "0F172A"
	if !title {
		color = "334155"
	}
	bold := ""
	if title {
		bold = ` b="1"`
	}
	return fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="%d" name="%s %d"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/><a:ln><a:noFill/></a:ln></p:spPr><p:txBody><a:bodyPr wrap="square"/><a:lstStyle/><a:p><a:r><a:rPr lang="zh-CN" sz="%d"%s><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="Arial"/><a:ea typeface="Microsoft YaHei"/></a:rPr><a:t>%s</a:t></a:r><a:endParaRPr lang="zh-CN" sz="%d"/></a:p></p:txBody></p:sp>`, id, name, id, x, y, cx, cy, fontSize, bold, color, text, fontSize)
}

func slideRelsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`
}

func slideMasterXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sldMaster xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree>` + groupShapeXML() + `</p:spTree></p:cSld><p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst><p:txStyles><p:titleStyle/><p:bodyStyle/><p:otherStyle/></p:txStyles></p:sldMaster>`
}

func slideMasterRelsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme1.xml"/></Relationships>`
}

func slideLayoutXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sldLayout xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" type="blank" preserve="1"><p:cSld name="Blank"><p:spTree>` + groupShapeXML() + `</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`
}

func slideLayoutRelsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`
}

func themeXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="BeefAPI"><a:themeElements><a:clrScheme name="BeefAPI"><a:dk1><a:srgbClr val="0F172A"/></a:dk1><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="334155"/></a:dk2><a:lt2><a:srgbClr val="F8FAFC"/></a:lt2><a:accent1><a:srgbClr val="2563EB"/></a:accent1><a:accent2><a:srgbClr val="10B981"/></a:accent2><a:accent3><a:srgbClr val="F59E0B"/></a:accent3><a:accent4><a:srgbClr val="EF4444"/></a:accent4><a:accent5><a:srgbClr val="8B5CF6"/></a:accent5><a:accent6><a:srgbClr val="14B8A6"/></a:accent6><a:hlink><a:srgbClr val="2563EB"/></a:hlink><a:folHlink><a:srgbClr val="7C3AED"/></a:folHlink></a:clrScheme><a:fontScheme name="BeefAPI"><a:majorFont><a:latin typeface="Arial"/><a:ea typeface="Microsoft YaHei"/><a:cs typeface="Arial"/></a:majorFont><a:minorFont><a:latin typeface="Arial"/><a:ea typeface="Microsoft YaHei"/><a:cs typeface="Arial"/></a:minorFont></a:fontScheme><a:fmtScheme name="BeefAPI"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:fillStyleLst><a:lnStyleLst><a:ln w="6350" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/></a:ln></a:lnStyleLst><a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst><a:bgFillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`
}
