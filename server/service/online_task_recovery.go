package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	onlineExperienceErrorCancelled         = "cancelled"
	onlineExperienceErrorWorkerTimeout     = "worker_timeout"
	onlineExperienceErrorDispatchExhausted = "dispatch_exhausted"
)

const onlineExperienceCancellationRecoveryGrace = 30 * time.Second

type OnlineExperienceRecoveryResult struct {
	StaleExecutingFailed  int `json:"stale_executing_failed"`
	CancellingFinalized   int `json:"cancelling_finalized"`
	ExhaustedClaimsFailed int `json:"exhausted_claims_failed"`
	ObjectCleanupAttempts int `json:"object_cleanup_attempts"`
	UsageLogsEmitted      int `json:"usage_logs_emitted"`
}

type onlineExperienceTerminalFailureMode int

const (
	onlineExperienceTerminalFailureCancel onlineExperienceTerminalFailureMode = iota + 1
	onlineExperienceTerminalFailureStaleExecuting
	onlineExperienceTerminalFailureExhaustedClaims
)

type onlineExperienceTerminalFailureCommand struct {
	UserID       int
	TaskID       string
	Mode         onlineExperienceTerminalFailureMode
	Now          int64
	ErrorCode    string
	ErrorMessage string
}

type onlineExperienceTerminalFailureResult struct {
	Changed       bool
	WalletChanged bool
	ArtifactID    string
	StorageKey    string
}

type onlineExperienceExecutionRegistration struct {
	token  string
	cancel context.CancelFunc
}

var onlineExperienceExecutionCancels sync.Map

// CancelOnlineExperienceTask accepts cancellation durably. Active queued,
// claimed, or executing work is terminalized and refunded in one transaction.
// A process-local cancel signal is only an optimization; the database CAS is
// the correctness boundary and survives restarts.
func CancelOnlineExperienceTask(ctx context.Context, userID int, taskID string) (*OnlineExperienceTaskSnapshot, error) {
	taskID = strings.TrimSpace(taskID)
	if userID <= 0 || taskID == "" {
		return nil, ErrOnlineExperienceTaskNotFound
	}
	var operation model.OnlineTaskOperation
	lookup := model.DB.Where("user_id = ? AND task_id = ?", userID, taskID).Limit(1).Find(&operation)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 1 && IsOnlineExperienceVideoOperation(operation.Operation) {
		return nil, ErrOnlineExperienceVideoCancelUnsupported
	}
	pending, requested, err := requestOnlineExperienceTaskCancellation(ctx, userID, taskID, common.GetTimestamp())
	if err != nil {
		return nil, err
	}
	if pending {
		// Read the durable cancelling state before nudging the local executor so
		// the accepting POST has a stable response even when cancellation is
		// observed immediately in another goroutine.
		snapshot, snapshotErr := GetOnlineExperienceTaskSnapshot(userID, taskID)
		if snapshotErr != nil {
			return nil, snapshotErr
		}
		cancelOnlineExperienceExecution(taskID)
		return snapshot, nil
	}
	if requested {
		cancelOnlineExperienceExecution(taskID)
	}
	result, err := terminalizeOnlineExperienceTaskFailure(ctx, onlineExperienceTerminalFailureCommand{
		UserID:       userID,
		TaskID:       taskID,
		Mode:         onlineExperienceTerminalFailureCancel,
		Now:          common.GetTimestamp(),
		ErrorCode:    onlineExperienceErrorCancelled,
		ErrorMessage: "任务已取消。",
	})
	if err != nil {
		return nil, err
	}
	if result.Changed {
		cleanupOnlineExperienceTerminalObject(ctx, userID, result.ArtifactID, result.StorageKey)
	}
	return GetOnlineExperienceTaskSnapshot(userID, taskID)
}

// requestOnlineExperienceTaskCancellation records intent before any terminal
// action. Executing work stays in a visible cancelling state until the local
// executor observes cancellation or the recovery loop fences a dead worker.
// Queued/claimed work is returned to the caller for immediate terminalization.
func requestOnlineExperienceTaskCancellation(ctx context.Context, userID int, taskID string, now int64) (pending bool, changed bool, err error) {
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation model.OnlineTaskOperation
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND task_id = ?", userID, taskID).
			First(&operation)
		if errors.Is(query.Error, gorm.ErrRecordNotFound) {
			return ErrOnlineExperienceTaskNotFound
		}
		if query.Error != nil {
			return query.Error
		}
		if operation.DispatchPhase == model.OnlineTaskDispatchPhaseTerminal {
			return nil
		}
		if operation.DispatchPhase != model.OnlineTaskDispatchPhaseReady &&
			operation.DispatchPhase != model.OnlineTaskDispatchPhaseClaimed &&
			operation.DispatchPhase != model.OnlineTaskDispatchPhaseExecuting && operation.DispatchPhase != model.OnlineTaskDispatchPhaseImageRecovery {
			return errors.New("online experience task cannot be cancelled")
		}
		pending = operation.DispatchPhase == model.OnlineTaskDispatchPhaseExecuting
		if operation.CancelRequestedAt != 0 {
			return nil
		}
		result := tx.Model(&model.OnlineTaskOperation{}).
			Where("id = ? AND user_id = ? AND task_id = ? AND dispatch_phase = ? AND cancel_requested_at = ? AND lease_version = ?",
				operation.ID, userID, taskID, operation.DispatchPhase, 0, operation.LeaseVersion).
			Updates(map[string]interface{}{
				"cancel_requested_at": now,
				"updated_at":          now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		changed = true
		return nil
	})
	return pending, changed, err
}

// ReconcileStaleOnlineExperienceTasks converges crash windows without ever
// replaying an executing provider request. Expired executing work has an
// unknown upstream outcome, so it fails closed and refunds once. Claimed work
// below its attempt limit remains reclaimable by the normal worker.
func ReconcileStaleOnlineExperienceTasks(ctx context.Context, now int64, limit int) (OnlineExperienceRecoveryResult, error) {
	var result OnlineExperienceRecoveryResult
	var firstCandidateErr error
	if model.DB == nil {
		return result, errors.New("online experience database is unavailable")
	}
	if now <= 0 {
		now = common.GetTimestamp()
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	cleanupAttempts, cleanupErr := retryOnlineExperienceTerminalObjectCleanup(ctx, limit)
	result.ObjectCleanupAttempts += cleanupAttempts
	if cleanupErr != nil {
		firstCandidateErr = cleanupErr
	}
	emittedLogs, usageLogErr := FlushOnlineExperienceTaskUsageLogs(ctx, limit)
	result.UsageLogsEmitted += emittedLogs
	if usageLogErr != nil && firstCandidateErr == nil {
		firstCandidateErr = usageLogErr
	}

	type candidate struct {
		UserID int    `gorm:"column:user_id"`
		TaskID string `gorm:"column:task_id"`
	}
	cancelCutoff := now - int64(onlineExperienceCancellationRecoveryGrace/time.Second)
	var cancelling []candidate
	if err := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Select("user_id", "task_id").
		Where("operation IN ?", onlineExperienceImageDispatchOperations()).
		Where("dispatch_phase IN ?", []string{
			model.OnlineTaskDispatchPhaseReady,
			model.OnlineTaskDispatchPhaseClaimed,
			model.OnlineTaskDispatchPhaseExecuting,
		}).
		Where("cancel_requested_at > ? AND cancel_requested_at <= ?", 0, cancelCutoff).
		Order("updated_at ASC, id ASC").
		Limit(limit).
		Find(&cancelling).Error; err != nil {
		return result, err
	}
	for _, candidate := range cancelling {
		terminal, err := terminalizeOnlineExperienceTaskFailure(ctx, onlineExperienceTerminalFailureCommand{
			UserID:       candidate.UserID,
			TaskID:       candidate.TaskID,
			Mode:         onlineExperienceTerminalFailureCancel,
			Now:          now,
			ErrorCode:    onlineExperienceErrorCancelled,
			ErrorMessage: "任务已取消。",
		})
		if err != nil {
			if firstCandidateErr == nil {
				firstCandidateErr = err
			}
			logger.LogError(ctx, "online experience recovery candidate failed task_id="+candidate.TaskID)
			continue
		}
		if terminal.Changed {
			result.CancellingFinalized++
			cleanupOnlineExperienceTerminalObject(ctx, candidate.UserID, terminal.ArtifactID, terminal.StorageKey)
			result.ObjectCleanupAttempts++
		}
	}

	remaining := limit - len(cancelling)
	if remaining <= 0 {
		return result, firstCandidateErr
	}
	var stale []candidate
	if err := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Select("user_id", "task_id").
		Where("operation IN ?", onlineExperienceImageDispatchOperations()).
		Where("dispatch_phase = ? AND lease_expires_at > ? AND lease_expires_at <= ?",
			model.OnlineTaskDispatchPhaseExecuting, 0, now).
		Order("lease_expires_at ASC, id ASC").
		Limit(remaining).
		Find(&stale).Error; err != nil {
		return result, err
	}
	for _, candidate := range stale {
		if !onlineExperienceTaskCancellationRequested(ctx, candidate.UserID, candidate.TaskID) {
			handled, err := recoverStaleOnlineImage(ctx, candidate.UserID, candidate.TaskID, now)
			if err != nil {
				if firstCandidateErr == nil {
					firstCandidateErr = err
				}
				continue
			}
			if handled {
				continue
			}
		}
		mode := onlineExperienceTerminalFailureStaleExecuting
		errorCode := onlineExperienceErrorWorkerTimeout
		errorMessage := "图片生成超时，请重试。"
		if onlineExperienceTaskCancellationRequested(ctx, candidate.UserID, candidate.TaskID) {
			mode = onlineExperienceTerminalFailureCancel
			errorCode = onlineExperienceErrorCancelled
			errorMessage = "任务已取消。"
		}
		terminal, err := terminalizeOnlineExperienceTaskFailure(ctx, onlineExperienceTerminalFailureCommand{
			UserID:       candidate.UserID,
			TaskID:       candidate.TaskID,
			Mode:         mode,
			Now:          now,
			ErrorCode:    errorCode,
			ErrorMessage: errorMessage,
		})
		if err != nil {
			if firstCandidateErr == nil {
				firstCandidateErr = err
			}
			logger.LogError(ctx, "online experience recovery candidate failed task_id="+candidate.TaskID)
			continue
		}
		if terminal.Changed {
			if mode == onlineExperienceTerminalFailureCancel {
				result.CancellingFinalized++
			} else {
				result.StaleExecutingFailed++
			}
			cleanupOnlineExperienceTerminalObject(ctx, candidate.UserID, terminal.ArtifactID, terminal.StorageKey)
			result.ObjectCleanupAttempts++
		}
	}

	remaining -= len(stale)
	if remaining <= 0 {
		return result, firstCandidateErr
	}
	var exhausted []candidate
	if err := model.DB.WithContext(ctx).Model(&model.OnlineTaskOperation{}).
		Select("user_id", "task_id").
		Where("operation IN ?", onlineExperienceImageDispatchOperations()).
		Where("dispatch_phase IN ? AND claim_count >= max_claims",
			[]string{model.OnlineTaskDispatchPhaseReady, model.OnlineTaskDispatchPhaseClaimed}).
		Where("dispatch_phase = ? OR lease_expires_at <= ?", model.OnlineTaskDispatchPhaseReady, now).
		Order("updated_at ASC, id ASC").
		Limit(remaining).
		Find(&exhausted).Error; err != nil {
		return result, err
	}
	for _, candidate := range exhausted {
		terminal, err := terminalizeOnlineExperienceTaskFailure(ctx, onlineExperienceTerminalFailureCommand{
			UserID:       candidate.UserID,
			TaskID:       candidate.TaskID,
			Mode:         onlineExperienceTerminalFailureExhaustedClaims,
			Now:          now,
			ErrorCode:    onlineExperienceErrorDispatchExhausted,
			ErrorMessage: "图片任务暂时无法执行，额度已退回。",
		})
		if err != nil {
			if firstCandidateErr == nil {
				firstCandidateErr = err
			}
			logger.LogError(ctx, "online experience recovery candidate failed task_id="+candidate.TaskID)
			continue
		}
		if terminal.Changed {
			result.ExhaustedClaimsFailed++
			cleanupOnlineExperienceTerminalObject(ctx, candidate.UserID, terminal.ArtifactID, terminal.StorageKey)
			result.ObjectCleanupAttempts++
		}
	}
	return result, firstCandidateErr
}

func terminalizeOnlineExperienceTaskFailure(ctx context.Context, command onlineExperienceTerminalFailureCommand) (onlineExperienceTerminalFailureResult, error) {
	var terminal onlineExperienceTerminalFailureResult
	command.TaskID = strings.TrimSpace(command.TaskID)
	if command.UserID <= 0 || command.TaskID == "" {
		return terminal, ErrOnlineExperienceTaskNotFound
	}
	if command.Now <= 0 {
		command.Now = common.GetTimestamp()
	}
	walletMarket := ""
	subRefunded := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation model.OnlineTaskOperation
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND task_id = ?", command.UserID, command.TaskID).
			First(&operation)
		if errors.Is(query.Error, gorm.ErrRecordNotFound) {
			return ErrOnlineExperienceTaskNotFound
		}
		if query.Error != nil {
			return query.Error
		}
		terminal.ArtifactID = operation.ArtifactPublicID
		if operation.DispatchPhase == model.OnlineTaskDispatchPhaseTerminal {
			return nil
		}
		if !onlineExperienceTerminalFailureFenceMatches(&operation, command) {
			return nil
		}

		var task model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND task_id = ?", command.UserID, command.TaskID).
			First(&task).Error; err != nil {
			return err
		}
		var artifact model.Artifact
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND task_id = ? AND public_id = ?", command.UserID, command.TaskID, operation.ArtifactPublicID).
			First(&artifact).Error; err != nil {
			return err
		}
		var ledger model.OnlineTaskBillingLedger
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND task_id = ?", command.UserID, command.TaskID).
			First(&ledger).Error; err != nil {
			return err
		}
		terminal.StorageKey = artifact.StorageKey

		if task.Status == model.TaskStatus(model.TaskStatusSuccess) || ledger.State == model.OnlineTaskBillingStateSettled {
			return nil
		}
		validTaskStatus := task.Status == model.TaskStatus(model.TaskStatusQueued) || task.Status == model.TaskStatus(model.TaskStatusInProgress)
		if !validTaskStatus || artifact.Status != model.ArtifactStatusUploading || ledger.State != model.OnlineTaskBillingStateReserved {
			return errors.New("online experience lifecycle is not terminalizable")
		}

		walletChanged, appliedPostDelta, err := refundOnlineExperienceReservationWithDB(tx, &ledger, task.PrivateData.WalletMarket)
		if err != nil {
			return err
		}
		terminal.WalletChanged = walletChanged
		subRefunded = appliedPostDelta < 0 && onlineExperienceLedgerInvolvesSubscription(&ledger)
		walletMarket = task.PrivateData.WalletMarket
		command.ErrorCode, command.ErrorMessage = prepareOnlineImageFailure(operation.Model, command.ErrorCode, command.ErrorMessage, &task.PrivateData, SyncImageUpstreamIdentity{})

		artifactResult := tx.Model(&model.Artifact{}).
			Where("id = ? AND user_id = ? AND status = ?", artifact.ID, command.UserID, model.ArtifactStatusUploading).
			Updates(map[string]interface{}{
				"status":     model.ArtifactStatusFailed,
				"updated_at": command.Now,
			})
		if artifactResult.Error != nil {
			return artifactResult.Error
		}
		if artifactResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}

		taskResult := tx.Model(&model.Task{}).
			Where("id = ? AND user_id = ? AND status = ?", task.ID, command.UserID, task.Status).
			Updates(map[string]interface{}{
				"status":       model.TaskStatusFailure,
				"private_data": task.PrivateData,
				"fail_reason":  command.ErrorMessage,
				"finish_time":  command.Now,
				"progress":     "100%",
				"updated_at":   command.Now,
			})
		if taskResult.Error != nil {
			return taskResult.Error
		}
		if taskResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}

		ledgerResult := tx.Model(&model.OnlineTaskBillingLedger{}).
			Where("id = ? AND user_id = ? AND state = ? AND version = ?",
				ledger.ID, command.UserID, model.OnlineTaskBillingStateReserved, ledger.Version).
			Updates(map[string]interface{}{
				"state":              model.OnlineTaskBillingStateRefunded,
				"actual_quota":       int64(0),
				"applied_post_delta": appliedPostDelta,
				"shortfall_quota":    int64(0),
				"version":            gorm.Expr("version + ?", 1),
				"terminal_at":        command.Now,
				"updated_at":         command.Now,
			})
		if ledgerResult.Error != nil {
			return ledgerResult.Error
		}
		if ledgerResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}

		operationUpdates := map[string]interface{}{
			"dispatch_phase":   model.OnlineTaskDispatchPhaseTerminal,
			"lease_owner":      "",
			"lease_token":      "",
			"lease_expires_at": int64(0),
			"error_code":       command.ErrorCode,
			"error_message":    command.ErrorMessage,
			"updated_at":       command.Now,
		}
		if command.Mode == onlineExperienceTerminalFailureCancel {
			operationUpdates["cancel_requested_at"] = command.Now
		}
		operationResult := tx.Model(&model.OnlineTaskOperation{}).
			Where("id = ? AND user_id = ? AND task_id = ? AND dispatch_phase = ? AND lease_version = ?",
				operation.ID, command.UserID, command.TaskID, operation.DispatchPhase, operation.LeaseVersion).
			Updates(operationUpdates)
		if operationResult.Error != nil {
			return operationResult.Error
		}
		if operationResult.RowsAffected != 1 {
			return ErrOnlineExperienceTaskLeaseLost
		}
		terminal.Changed = true
		return nil
	})
	if err == nil && terminal.WalletChanged {
		_ = model.InvalidateUserCache(command.UserID)
		model.ResetWalletQuotaAlertIfRecovered(command.UserID, walletMarket)
	}
	if err == nil && subRefunded {
		model.ResetUserSubscriptionQuotaAlertsIfRecovered(command.UserID)
	}
	return terminal, err
}

func onlineExperienceTerminalFailureFenceMatches(operation *model.OnlineTaskOperation, command onlineExperienceTerminalFailureCommand) bool {
	if operation == nil {
		return false
	}
	switch command.Mode {
	case onlineExperienceTerminalFailureCancel:
		return operation.DispatchPhase == model.OnlineTaskDispatchPhaseReady ||
			operation.DispatchPhase == model.OnlineTaskDispatchPhaseClaimed ||
			operation.DispatchPhase == model.OnlineTaskDispatchPhaseExecuting || operation.DispatchPhase == model.OnlineTaskDispatchPhaseImageRecovery
	case onlineExperienceTerminalFailureStaleExecuting:
		return operation.DispatchPhase == model.OnlineTaskDispatchPhaseExecuting &&
			operation.LeaseExpiresAt > 0 && operation.LeaseExpiresAt <= command.Now
	case onlineExperienceTerminalFailureExhaustedClaims:
		if operation.ClaimCount < operation.MaxClaims {
			return false
		}
		if operation.DispatchPhase == model.OnlineTaskDispatchPhaseReady {
			return true
		}
		return operation.DispatchPhase == model.OnlineTaskDispatchPhaseClaimed && operation.LeaseExpiresAt <= command.Now
	default:
		return false
	}
}

func refundOnlineExperienceReservationWithDB(tx *gorm.DB, ledger *model.OnlineTaskBillingLedger, walletMarket string) (walletChanged bool, appliedDelta int64, err error) {
	if tx == nil || ledger == nil {
		return false, 0, errors.New("invalid online experience billing reservation")
	}
	if walletMarket == model.WalletMarketGlobal && (ledger.BillingReservationRequestId != "" || ledger.SubscriptionReserved != 0 || ledger.FundingSource == model.OnlineTaskFundingSourceSubscription) {
		return false, 0, errors.New("global image task cannot refund domestic funding")
	}
	if reservationRequestId := strings.TrimSpace(ledger.BillingReservationRequestId); reservationRequestId != "" {
		if reservationRequestId != strings.TrimSpace(ledger.TaskID) {
			return false, 0, errors.New("online experience billing reservation request mismatch")
		}
		reservation, changed, err := model.RefundBillingReservationWithDB(tx, reservationRequestId)
		if err != nil {
			return false, 0, err
		}
		// AppliedPostDelta is the physical mutation made to the current wallet
		// or subscription period. A release absorbed by a ResetEpoch change is
		// intentionally reported through allocation.AbsorbedAmount instead of
		// this field so the outer ledger matches the legacy cross-period
		// contract and never implies that the new cycle was credited.
		applied := int64(0)
		if reservation.WalletReserved > 0 {
			applied -= reservation.WalletReserved
		}
		for _, allocation := range reservation.Allocations {
			applied += allocation.AppliedDelta
		}
		return changed, applied, nil
	}
	switch ledger.FundingSource {
	case model.OnlineTaskFundingSourceFree:
		return false, 0, nil
	case model.OnlineTaskFundingSourceWallet:
		if ledger.WalletReserved < 0 || ledger.WalletReserved > model.MaxSingleQuotaIncrease {
			return false, 0, errors.New("invalid online experience wallet reservation")
		}
		if ledger.WalletReserved == 0 {
			return false, 0, nil
		}
		if walletMarket == model.WalletMarketGlobal {
			if err := model.IncreaseUserQuotaForMarketWithDB(tx, ledger.UserId, walletMarket, int(ledger.WalletReserved)); err != nil {
				return false, 0, err
			}
			return true, -ledger.WalletReserved, nil
		}
		result := tx.Model(&model.User{}).Where("id = ?", ledger.UserId).
			Update("quota", gorm.Expr("quota + ?", ledger.WalletReserved))
		if result.Error != nil {
			return false, 0, result.Error
		}
		if result.RowsAffected != 1 {
			return false, 0, gorm.ErrRecordNotFound
		}
		return true, -ledger.WalletReserved, nil
	case model.OnlineTaskFundingSourceSubscription:
		applied, err := model.RefundSubscriptionPreConsumeWithDBResult(tx, ledger.SubscriptionRequestId)
		if err != nil {
			return false, 0, err
		}
		return false, applied, nil
	default:
		return false, 0, errors.New("invalid online experience funding source")
	}
}

func registerOnlineExperienceExecution(taskID string, token string, cancel context.CancelFunc) func() {
	taskID = strings.TrimSpace(taskID)
	registration := &onlineExperienceExecutionRegistration{token: token, cancel: cancel}
	onlineExperienceExecutionCancels.Store(taskID, registration)
	// Close the register-after-cancel race using durable state readback.
	var operation model.OnlineTaskOperation
	if err := model.DB.Select("dispatch_phase", "cancel_requested_at").
		Where("task_id = ?", taskID).First(&operation).Error; err == nil &&
		(operation.CancelRequestedAt != 0 || operation.DispatchPhase == model.OnlineTaskDispatchPhaseTerminal) {
		cancel()
	}
	return func() {
		onlineExperienceExecutionCancels.CompareAndDelete(taskID, registration)
	}
}

func cancelOnlineExperienceExecution(taskID string) {
	if value, ok := onlineExperienceExecutionCancels.Load(strings.TrimSpace(taskID)); ok {
		if registration, ok := value.(*onlineExperienceExecutionRegistration); ok && registration.cancel != nil {
			registration.cancel()
		}
	}
}

func completeOnlineExperienceTaskCancellation(ctx context.Context, userID int, taskID string) error {
	result, err := terminalizeOnlineExperienceTaskFailure(ctx, onlineExperienceTerminalFailureCommand{
		UserID:       userID,
		TaskID:       taskID,
		Mode:         onlineExperienceTerminalFailureCancel,
		Now:          common.GetTimestamp(),
		ErrorCode:    onlineExperienceErrorCancelled,
		ErrorMessage: "任务已取消。",
	})
	if err != nil {
		return err
	}
	if result.Changed {
		cleanupOnlineExperienceTerminalObject(ctx, userID, result.ArtifactID, result.StorageKey)
	}
	return nil
}

func onlineExperienceTaskCancellationRequested(ctx context.Context, userID int, taskID string) bool {
	var operation model.OnlineTaskOperation
	err := model.DB.WithContext(ctx).
		Select("cancel_requested_at").
		Where("user_id = ? AND task_id = ?", userID, taskID).
		First(&operation).Error
	return err == nil && operation.CancelRequestedAt != 0
}

func cleanupOnlineExperienceTerminalObject(ctx context.Context, userID int, artifactID string, storageKey string) {
	cleanupOnlineExperienceTerminalObjectWithStore(ctx, GetArtifactObjectStore(), userID, artifactID, storageKey)
}

func cleanupOnlineExperienceTerminalObjectWithStore(ctx context.Context, store ObjectStore, userID int, artifactID string, storageKey string) {
	if strings.TrimSpace(storageKey) == "" {
		storageKey, _ = onlineExperienceImageStorageKey(userID, artifactID)
	}
	if strings.TrimSpace(storageKey) != "" && store != nil {
		if err := store.Delete(ctx, storageKey); err != nil {
			return
		}
		_ = model.MarkOnlineExperienceTerminalArtifactObjectDeleted(userID, artifactID, storageKey)
	}
}

func retryOnlineExperienceTerminalObjectCleanup(ctx context.Context, limit int) (int, error) {
	artifacts, err := model.ListOnlineExperienceTerminalArtifactsForCleanup(limit)
	if err != nil {
		return 0, err
	}
	attempts := 0
	var firstErr error
	for _, artifact := range artifacts {
		if artifact == nil || strings.TrimSpace(artifact.StorageKey) == "" {
			continue
		}
		attempts++
		if err := GetArtifactObjectStore().Delete(ctx, artifact.StorageKey); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := model.MarkOnlineExperienceTerminalArtifactObjectDeleted(artifact.UserId, artifact.PublicID, artifact.StorageKey); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return attempts, firstErr
}
