package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
)

var (
	ErrPresentationIdempotencyConflict = errors.New("presentation idempotency conflict")
	ErrPresentationJobNotFound         = errors.New("presentation job not found")
)

type PresentationJobSubmitCommand struct {
	UserID         int
	IdempotencyKey string
	Input          PresentationJobInput
	Quota          int
}

type PresentationJobSubmitResult struct {
	Task     *model.Task
	Artifact *model.Artifact
	Replayed bool
}

func presentationJobDigests(idempotencyKey string, input PresentationJobInput) (string, string, error) {
	if err := ValidateOnlineExperienceIdempotencyKey(idempotencyKey); err != nil {
		return "", "", err
	}
	payload, err := common.Marshal(input)
	if err != nil {
		return "", "", err
	}
	keyDigest := sha256.Sum256([]byte(idempotencyKey))
	requestMAC := hmac.New(sha256.New, []byte(idempotencyKey))
	_, _ = requestMAC.Write(payload)
	return hex.EncodeToString(keyDigest[:]), hex.EncodeToString(requestMAC.Sum(nil)), nil
}

// ReplayPresentationJob resolves a committed owner-scoped submission without
// repeating mutable source validation, quota reservation, or task creation.
func ReplayPresentationJob(userID int, idempotencyKey string, input PresentationJobInput) (*PresentationJobSubmitResult, error) {
	if userID <= 0 {
		return nil, ErrPresentationJobNotFound
	}
	if input.UserID != 0 && input.UserID != userID {
		return nil, ErrPresentationJobNotFound
	}
	input.UserID = userID
	keyHash, requestHash, err := presentationJobDigests(idempotencyKey, input)
	if err != nil {
		return nil, err
	}
	result, err := replayPresentationJobByDigest(model.DB, userID, keyHash, requestHash)
	if err != nil {
		return nil, err
	}
	result.Replayed = true
	return result, nil
}

// SubmitPresentationJobIdempotent atomically claims the owner/key pair,
// reserves wallet quota, and persists the queued task. The transaction is the
// money boundary: idempotency, wallet, Task, and placeholder Artifact either
// all commit, or none do.
func SubmitPresentationJobIdempotent(ctx context.Context, command PresentationJobSubmitCommand) (*PresentationJobSubmitResult, error) {
	if command.UserID <= 0 {
		return nil, errors.New("invalid presentation user")
	}
	if command.Quota < 0 {
		return nil, errors.New("invalid presentation quota")
	}
	if command.Input.UserID != 0 && command.Input.UserID != command.UserID {
		return nil, errors.New("presentation input owner mismatch")
	}
	command.Input.UserID = command.UserID
	keyHash, requestHash, err := presentationJobDigests(command.IdempotencyKey, command.Input)
	if err != nil {
		return nil, err
	}
	if existing, replayErr := replayPresentationJobByDigest(model.DB, command.UserID, keyHash, requestHash); replayErr == nil {
		existing.Replayed = true
		return existing, nil
	} else if !errors.Is(replayErr, ErrPresentationJobNotFound) {
		return nil, replayErr
	}

	var result *PresentationJobSubmitResult
	var walletChanged bool
	var transactionErr error
	for attempt := 0; attempt < 5; attempt++ {
		result = nil
		walletChanged = false
		transactionErr = withArtifactStorageMutation(func() error {
			return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				created, changed, createErr := createPresentationJobTx(tx, command, keyHash, requestHash)
				if createErr != nil {
					return createErr
				}
				result = created
				walletChanged = changed
				return nil
			})
		})
		if transactionErr == nil {
			break
		}
		if existing, replayErr := replayPresentationJobByDigest(model.DB, command.UserID, keyHash, requestHash); replayErr == nil {
			existing.Replayed = true
			return existing, nil
		} else if !errors.Is(replayErr, ErrPresentationJobNotFound) {
			return nil, replayErr
		}
		if !isRetryableOnlineExperienceTaskTransactionError(transactionErr) || attempt == 4 {
			return nil, transactionErr
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	if result == nil {
		return nil, transactionErr
	}
	if walletChanged {
		if err := model.InvalidateUserCache(command.UserID); err != nil {
			common.SysLog(fmt.Sprintf("presentation wallet cache invalidation failed userId=%d task_id=%s", command.UserID, result.Task.TaskID))
		}
	}
	return result, nil
}

func createPresentationJobTx(
	tx *gorm.DB,
	command PresentationJobSubmitCommand,
	keyHash string,
	requestHash string,
) (*PresentationJobSubmitResult, bool, error) {
	if tx == nil {
		return nil, false, errors.New("presentation transaction is nil")
	}
	if existing, err := replayPresentationJobByDigest(tx, command.UserID, keyHash, requestHash); err == nil {
		existing.Replayed = true
		return existing, false, nil
	} else if !errors.Is(err, ErrPresentationJobNotFound) {
		return nil, false, err
	}

	now := common.GetTimestamp()
	taskID := model.GenerateTaskID()
	artifactID := model.GenerateArtifactID()
	claim := &model.PresentationJobIdempotency{
		CreatedAt:          now,
		UpdatedAt:          now,
		UserId:             command.UserID,
		IdempotencyKeyHash: keyHash,
		RequestHash:        requestHash,
		TaskID:             taskID,
		ArtifactPublicID:   artifactID,
		DispatchState:      model.PresentationJobDispatchPending,
	}
	// Claim idempotency before mutating money. Unique violations abort the
	// transaction on PostgreSQL; the outer retry then resolves the winner.
	if err := tx.Create(claim).Error; err != nil {
		return nil, false, err
	}
	if err := model.DecreaseUserQuotaStrictWithDB(tx, command.UserID, command.Quota); err != nil {
		if errors.Is(err, model.ErrInsufficientWalletQuota) {
			return nil, false, ErrPresentationInsufficientQuota
		}
		return nil, false, err
	}
	taskPayload, err := common.Marshal(presentationTaskData{
		PresentationJobInput: command.Input,
		ArtifactID:           artifactID,
	})
	if err != nil {
		return nil, false, err
	}
	task := &model.Task{
		CreatedAt:  now,
		UpdatedAt:  now,
		TaskID:     taskID,
		Platform:   constant.TaskPlatformPresentation,
		UserId:     command.UserID,
		Action:     constant.PresentationActionCreate,
		Quota:      command.Quota,
		Status:     model.TaskStatusQueued,
		SubmitTime: now,
		Progress:   "0%",
		Properties: model.Properties{
			OriginModelName: PresentationBillingModelName,
		},
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet,
			BillingContext: &model.TaskBillingContext{
				ModelPrice:      float64(command.Quota),
				GroupRatio:      1,
				OriginModelName: PresentationBillingModelName,
				PerCallBilling:  true,
				PreConsumed:     true,
			},
		},
		Data: taskPayload,
	}
	if err := tx.Create(task).Error; err != nil {
		return nil, false, err
	}
	parentPublicID, err := findPresentationParentArtifactIDWithDB(tx, command.UserID, command.Input.SourceArtifactIDs)
	if err != nil {
		return nil, false, err
	}
	reservedBytes, err := ReserveGeneratedArtifactBytes(tx, command.UserID, GeneratedArtifactReservationBytes(model.ArtifactTypePPTX))
	if err != nil {
		return nil, false, err
	}
	artifact, err := model.CreateArtifactWithDB(tx, &model.Artifact{
		PublicID:        artifactID,
		UserId:          command.UserID,
		SessionPublicID: command.Input.SessionID,
		MessagePublicID: command.Input.MessageID,
		TaskID:          taskID,
		ParentPublicID:  parentPublicID,
		Type:            model.ArtifactTypePPTX,
		MimeType:        PresentationPPTXMimeType,
		Filename:        presentationFilename(command.Input.Topic),
		SizeBytes:       reservedBytes,
		Status:          model.ArtifactStatusUploading,
	})
	if err != nil {
		return nil, false, err
	}
	return &PresentationJobSubmitResult{Task: task, Artifact: artifact}, command.Quota > 0, nil
}

func replayPresentationJobByDigest(db *gorm.DB, userID int, keyHash string, requestHash string) (*PresentationJobSubmitResult, error) {
	if db == nil {
		return nil, errors.New("presentation database is unavailable")
	}
	var claim model.PresentationJobIdempotency
	query := db.Where("user_id = ? AND idempotency_key_hash = ?", userID, keyHash).Limit(1).Find(&claim)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected == 0 {
		return nil, ErrPresentationJobNotFound
	}
	if !hmac.Equal([]byte(claim.RequestHash), []byte(requestHash)) {
		return nil, ErrPresentationIdempotencyConflict
	}
	var task model.Task
	if err := db.Where("user_id = ? AND task_id = ? AND platform = ?", userID, claim.TaskID, constant.TaskPlatformPresentation).
		First(&task).Error; err != nil {
		return nil, err
	}
	var artifact model.Artifact
	if err := db.Where("user_id = ? AND public_id = ? AND task_id = ?", userID, claim.ArtifactPublicID, claim.TaskID).
		First(&artifact).Error; err != nil {
		return nil, err
	}
	return &PresentationJobSubmitResult{Task: &task, Artifact: &artifact}, nil
}

func findPresentationParentArtifactIDWithDB(db *gorm.DB, userID int, sourceArtifactIDs []string) (string, error) {
	if db == nil {
		return "", errors.New("presentation database is unavailable")
	}
	for _, id := range sourceArtifactIDs {
		var artifact model.Artifact
		err := db.Select("public_id").
			Where("user_id = ? AND public_id = ? AND type = ? AND status != ?", userID, strings.TrimSpace(id), model.ArtifactTypePPTX, model.ArtifactStatusDeleted).
			First(&artifact).Error
		if err == nil {
			return artifact.PublicID, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", err
		}
	}
	return "", nil
}

func PresentationJobDispatchPending(userID int, taskID string) (bool, error) {
	var count int64
	err := model.DB.Model(&model.PresentationJobIdempotency{}).
		Where("user_id = ? AND task_id = ? AND dispatch_state = ?", userID, strings.TrimSpace(taskID), model.PresentationJobDispatchPending).
		Count(&count).Error
	return count == 1, err
}

// ClaimPresentationJobDispatch is the exactly-once local-start fence for
// concurrent requests and replays. Only the transaction winner may invoke the
// controller's worker launcher.
func ClaimPresentationJobDispatch(ctx context.Context, userID int, taskID string) (bool, error) {
	var claimed bool
	// Submission and dispatch update the same idempotency table. Share the
	// existing SQLite write boundary so dispatch cannot deadlock a submission.
	err := withArtifactStorageMutation(func() error {
		now := common.GetTimestamp()
		result := model.DB.WithContext(ctx).Model(&model.PresentationJobIdempotency{}).
			Where("user_id = ? AND task_id = ? AND dispatch_state = ?", userID, strings.TrimSpace(taskID), model.PresentationJobDispatchPending).
			Updates(map[string]interface{}{
				"dispatch_state": model.PresentationJobDispatchStarted,
				"dispatched_at":  now,
				"updated_at":     now,
			})
		claimed = result.RowsAffected == 1
		return result.Error
	})
	return claimed && err == nil, err
}
