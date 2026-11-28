package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type onlineExperienceFlakyDeleteStore struct {
	delegate     ObjectStore
	failuresLeft int
}

func (s *onlineExperienceFlakyDeleteStore) Put(ctx context.Context, key string, reader io.Reader, contentType string) (StoredObject, error) {
	return s.delegate.Put(ctx, key, reader, contentType)
}

func (s *onlineExperienceFlakyDeleteStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	return s.delegate.Get(ctx, key)
}

func (s *onlineExperienceFlakyDeleteStore) Delete(ctx context.Context, key string) error {
	if s.failuresLeft > 0 {
		s.failuresLeft--
		return errors.New("transient object delete failure")
	}
	return s.delegate.Delete(ctx, key)
}

func (s *onlineExperienceFlakyDeleteStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.delegate.SignedURL(ctx, key, ttl)
}

func TestOnlineExperienceCancelQueuedRefundsExactlyOnceAndReturnsStableSnapshot(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_queued", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)

	first, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), first.Task.Status)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, first.Operation.DispatchPhase)
	require.Equal(t, onlineExperienceErrorCancelled, first.Operation.ErrorCode)
	require.NotZero(t, first.Operation.CancelRequestedAt)
	require.Equal(t, model.ArtifactStatusFailed, first.Artifact.Status)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, first.Ledger.State)
	require.EqualValues(t, 1, first.Ledger.Version)

	second, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, first.Operation.UpdatedAt, second.Operation.UpdatedAt)
	require.EqualValues(t, 1, second.Ledger.Version)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)

	_, err = CancelOnlineExperienceTask(context.Background(), operation.UserId+1, operation.TaskID)
	require.ErrorIs(t, err, ErrOnlineExperienceTaskNotFound)
}

func TestOnlineExperienceCancelQueuedRefundsSubscriptionExactlyOnce(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_subscription", model.OnlineTaskFundingSourceSubscription, 75)
	first, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, first.Ledger.State)
	_, err = CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
	require.Zero(t, subscription.AmountUsed)
	var reservation model.SubscriptionPreConsumeRecord
	require.NoError(t, db.Where("request_id = ?", operation.TaskID).First(&reservation).Error)
	require.Equal(t, "refunded", reservation.Status)
}

func TestOnlineExperienceCancelCrossPeriodSubscriptionRecordsNoAppliedRefund(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_subscription_cross_period", model.OnlineTaskFundingSourceSubscription, 75)
	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", subscription.Id).Updates(map[string]interface{}{
		"reset_epoch": subscription.ResetEpoch + 1,
		"amount_used": int64(17),
	}).Error)
	snapshot, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	require.Zero(t, snapshot.Ledger.AppliedPostDelta)
	require.NoError(t, db.First(&subscription, subscription.Id).Error)
	require.EqualValues(t, 17, subscription.AmountUsed)
}

func TestOnlineExperienceCancelZeroWalletReservationIgnoresMySQLNoOpRows(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_zero_wallet", model.OnlineTaskFundingSourceWallet, 0)
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:mysql_zero_wallet_rows", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "users" {
			tx.RowsAffected = 0
		}
	}))
	snapshot, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	require.Equal(t, onlineExperienceErrorCancelled, snapshot.Operation.ErrorCode)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceCancelExecutingCancelsLocalContextAndWinsSuccessCAS(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 301, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_executing", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)
	started := make(chan struct{})
	cancelObserved := make(chan struct{})
	worker := &OnlineExperienceTaskWorker{
		WorkerID:         "worker-cancel-local",
		LeaseDuration:    time.Minute,
		ExecutionTimeout: time.Minute,
		ObjectStore:      store,
		Executor: func(ctx context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			close(started)
			<-ctx.Done()
			close(cancelObserved)
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(ctx.Err(), types.ErrorCodeBadResponse, http.StatusGatewayTimeout)
		},
	}
	done := make(chan error, 1)
	go func() {
		_, err := worker.RunOnce(context.Background())
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("executor did not start")
	}

	snapshot, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, snapshot.Operation.DispatchPhase)
	require.NotZero(t, snapshot.Operation.CancelRequestedAt)
	require.Empty(t, snapshot.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateReserved, snapshot.Ledger.State)
	select {
	case <-cancelObserved:
	case <-time.After(time.Second):
		t.Fatal("running executor did not observe cancellation")
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("worker did not return after cancellation")
	}

	final, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, onlineExperienceErrorCancelled, final.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, final.Ledger.State)
	require.Equal(t, model.ArtifactStatusFailed, final.Artifact.Status)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceCancelAfterSuccessIsIdempotentAndDoesNotRefund(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 302, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_after_success", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-success-before-cancel",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nsuccess-before-cancel"), MimeType: "image/png"}, nil
		},
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	snapshot, err := CancelOnlineExperienceTask(context.Background(), operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateSettled, snapshot.Ledger.State)
	require.Empty(t, snapshot.Operation.ErrorCode)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
	require.Equal(t, 100, user.UsedQuota)
}

func TestOnlineExperienceWorkerExecutionDeadlineFailsAndRefunds(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 303, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_deadline", model.OnlineTaskFundingSourceWallet, 100)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:         "worker-deadline",
		LeaseDuration:    time.Minute,
		ExecutionTimeout: 30 * time.Millisecond,
		ObjectStore:      NewLocalObjectStore(t.TempDir()),
		Executor: func(ctx context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			<-ctx.Done()
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(ctx.Err(), types.ErrorCodeBadResponse, http.StatusGatewayTimeout)
		},
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, onlineExperienceErrorWorkerTimeout, snapshot.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceWorkerExecutorPanicExpiresLeaseForImmediateRecovery(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 220, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_executor_panic", model.OnlineTaskFundingSourceWallet, 100)
	clock := newOnlineExperienceTestClock(common.GetTimestamp())
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-executor-panic",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Now:           clock.Now,
		Executor: func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			panic("malformed provider response")
		},
	}
	func() {
		defer func() {
			require.Equal(t, "malformed provider response", recover())
		}()
		_, _ = worker.RunOnce(context.Background())
	}()
	requireNoOnlineExperienceHeartbeatGoroutines(t)
	var executing model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&executing).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, executing.DispatchPhase)
	require.LessOrEqual(t, executing.LeaseExpiresAt, clock.Now())
	require.Equal(t, clock.Now(), executing.LeaseExpiresAt)

	now := clock.Advance(1)
	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, result.StaleExecutingFailed)
	terminal, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, terminal.Ledger.State)
	require.Equal(t, onlineExperienceErrorWorkerTimeout, terminal.Operation.ErrorCode)
}

func TestOnlineExperienceRecoveryNeverReplaysExpiredExecutingAndCleansKnownObject(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_recover_executing", model.OnlineTaskFundingSourceSubscription, 75)
	lease, err := ClaimOnlineExperienceTask(context.Background(), "dead-worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)
	marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 999, time.Minute)
	require.NoError(t, err)
	require.True(t, marked)
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Update("lease_expires_at", now-1).Error)
	store := NewLocalObjectStore(t.TempDir())
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)
	key, err := onlineExperienceImageStorageKey(operation.UserId, operation.ArtifactPublicID)
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("orphan")), "image/png")
	require.NoError(t, err)

	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, result.StaleExecutingFailed)
	require.Equal(t, 1, result.ObjectCleanupAttempts)
	_, _, err = store.Get(context.Background(), key)
	require.Error(t, err)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, onlineExperienceErrorWorkerTimeout, snapshot.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
	require.Zero(t, subscription.AmountUsed)

	result, err = ReconcileStaleOnlineExperienceTasks(context.Background(), now+1, 10)
	require.NoError(t, err)
	require.Zero(t, result.StaleExecutingFailed)
	var reservation model.SubscriptionPreConsumeRecord
	require.NoError(t, db.Where("request_id = ?", operation.TaskID).First(&reservation).Error)
	require.Equal(t, "refunded", reservation.Status)
}

func TestOnlineExperienceRecoveryCleansPutThenProcessCrashWithoutObjectListing(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 304, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_recover_after_put_crash", model.OnlineTaskFundingSourceWallet, 100)
	store := &onlineExperienceHookObjectStore{delegate: NewLocalObjectStore(t.TempDir())}
	store.afterPut = func() { panic("simulated process crash after Put") }
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-crash-after-put",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\ncrash-after-put"), MimeType: "image/png"}, nil
		},
	}
	func() {
		defer func() {
			require.Equal(t, "simulated process crash after Put", recover())
		}()
		_, _ = worker.RunOnce(context.Background())
	}()
	var executing model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&executing).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, executing.DispatchPhase)
	key, err := onlineExperienceImageStorageKey(operation.UserId, operation.ArtifactPublicID)
	require.NoError(t, err)
	reader, _, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Update("lease_expires_at", now-1).Error)

	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, result.StaleExecutingFailed)
	_, _, err = store.Get(context.Background(), key)
	require.Error(t, err)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceRecoveryRetriesTerminalObjectDeleteUntilDurablyCleared(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_recover_flaky_delete", model.OnlineTaskFundingSourceWallet, 100)
	lease, err := ClaimOnlineExperienceTask(context.Background(), "dead-flaky-delete-worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)
	marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 999, time.Minute)
	require.NoError(t, err)
	require.True(t, marked)
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Update("lease_expires_at", now-1).Error)
	store := &onlineExperienceFlakyDeleteStore{
		delegate:     NewLocalObjectStore(t.TempDir()),
		failuresLeft: 1,
	}
	restoreStore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restoreStore)
	key, err := onlineExperienceImageStorageKey(operation.UserId, operation.ArtifactPublicID)
	require.NoError(t, err)
	_, err = store.Put(context.Background(), key, bytes.NewReader([]byte("private-orphan")), "image/png")
	require.NoError(t, err)

	first, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, first.StaleExecutingFailed)
	require.Equal(t, 1, first.ObjectCleanupAttempts)
	var failedArtifact model.Artifact
	require.NoError(t, db.Where("public_id = ?", operation.ArtifactPublicID).First(&failedArtifact).Error)
	require.Equal(t, model.ArtifactStatusFailed, failedArtifact.Status)
	require.Equal(t, key, failedArtifact.StorageKey)
	reader, _, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	second, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now+1, 10)
	require.NoError(t, err)
	require.Equal(t, 1, second.ObjectCleanupAttempts)
	require.NoError(t, db.Where("public_id = ?", operation.ArtifactPublicID).First(&failedArtifact).Error)
	require.Empty(t, failedArtifact.StorageKey)
	_, _, err = store.Get(context.Background(), key)
	require.Error(t, err)
}

func TestOnlineExperienceRecoveryFinalizesExpiredClaimAtAttemptLimit(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_recover_claim_limit", model.OnlineTaskFundingSourceWallet, 100)
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Updates(map[string]interface{}{
		"dispatch_phase":   model.OnlineTaskDispatchPhaseClaimed,
		"lease_owner":      "dead-claim-worker",
		"lease_token":      "dead-claim-token",
		"lease_version":    int64(3),
		"lease_expires_at": now - 1,
		"claim_count":      3,
	}).Error)

	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, result.ExhaustedClaimsFailed)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, onlineExperienceErrorDispatchExhausted, snapshot.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceRecoveryFinalizesHungCancellationAfterGrace(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_recover_hung_cancel", model.OnlineTaskFundingSourceWallet, 100)
	lease, err := ClaimOnlineExperienceTask(context.Background(), "hung-cancel-worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)
	marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 999, time.Minute)
	require.NoError(t, err)
	require.True(t, marked)
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).
		Update("cancel_requested_at", now-int64(onlineExperienceCancellationRecoveryGrace/time.Second)-1).Error)

	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, result.CancellingFinalized)
	require.Zero(t, result.StaleExecutingFailed)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, onlineExperienceErrorCancelled, snapshot.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceRecoveryFinalizesQueuedCancelIntentAfterCrashWindow(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_recover_queued_cancel_intent", model.OnlineTaskFundingSourceWallet, 100)
	now := common.GetTimestamp()
	pending, changed, err := requestOnlineExperienceTaskCancellation(context.Background(), operation.UserId, operation.TaskID, now)
	require.NoError(t, err)
	require.False(t, pending)
	require.True(t, changed)

	// Simulate a process death between durable intent and the immediate queued
	// terminal transaction. The periodic reconciler must close this window.
	result, err := ReconcileStaleOnlineExperienceTasks(
		context.Background(),
		now+int64(onlineExperienceCancellationRecoveryGrace/time.Second)+1,
		10,
	)
	require.NoError(t, err)
	require.Equal(t, 1, result.CancellingFinalized)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, onlineExperienceErrorCancelled, snapshot.Operation.ErrorCode)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceRecoveryPoisonRowDoesNotStarveFollowingTask(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	poison := seedOnlineExperienceWorkerOperation(t, db, "task_recovery_poison", model.OnlineTaskFundingSourceWallet, 100)
	now := common.GetTimestamp()
	validTaskID := "task_recovery_after_poison"
	validArtifactID := "art_" + validTaskID
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", poison.UserId).Update("quota", gorm.Expr("quota - ?", 100)).Error)
	require.NoError(t, db.Create(&model.OnlineTaskOperation{
		UserId:             poison.UserId,
		TaskID:             validTaskID,
		ArtifactPublicID:   validArtifactID,
		IdempotencyKeyHash: strings.Repeat("c", 64),
		RequestHash:        strings.Repeat("d", 64),
		Operation:          "generate",
		Model:              "gpt-image-2",
		RoutingGroup:       "member",
		DispatchPhase:      model.OnlineTaskDispatchPhaseReady,
		AvailableAt:        now - 1,
		MaxClaims:          3,
		CancelRequestedAt:  now - int64(onlineExperienceCancellationRecoveryGrace/time.Second) - 2,
		CreatedAt:          now,
		UpdatedAt:          now,
	}).Error)
	require.NoError(t, db.Create(&model.Task{
		TaskID:     validTaskID,
		Platform:   constant.TaskPlatformOnlineImage,
		UserId:     poison.UserId,
		Group:      "member",
		Quota:      100,
		Action:     "generate",
		Status:     model.TaskStatusQueued,
		SubmitTime: now,
		Progress:   "0%",
		CreatedAt:  now,
		UpdatedAt:  now,
	}).Error)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:  validArtifactID,
		UserId:    poison.UserId,
		TaskID:    validTaskID,
		Type:      model.ArtifactTypeImage,
		Status:    model.ArtifactStatusUploading,
		CreatedAt: now,
		UpdatedAt: now,
	}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{
		TaskID:              validTaskID,
		UserId:              poison.UserId,
		State:               model.OnlineTaskBillingStateReserved,
		FundingSource:       model.OnlineTaskFundingSourceWallet,
		EstimatedQuota:      100,
		ReservedQuota:       100,
		WalletReserved:      100,
		PricingSnapshotJSON: `{}`,
		CreatedAt:           now,
		UpdatedAt:           now,
	}).Error)

	oldCancel := now - int64(onlineExperienceCancellationRecoveryGrace/time.Second) - 3
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", poison.ID).Updates(map[string]interface{}{
		"cancel_requested_at": oldCancel,
		"updated_at":          now - 10,
	}).Error)
	// This historical inconsistency makes the first row fail terminalization.
	require.NoError(t, db.Where("task_id = ?", poison.TaskID).Delete(&model.Artifact{}).Error)

	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.Error(t, err)
	require.Equal(t, 1, result.CancellingFinalized)
	valid, snapshotErr := GetOnlineExperienceTaskSnapshot(poison.UserId, validTaskID)
	require.NoError(t, snapshotErr)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, valid.Operation.DispatchPhase)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, valid.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, poison.UserId).Error)
	require.Equal(t, 900, user.Quota)
}

func TestOnlineExperienceCancelRejectsInvalidIdentityWithoutMutation(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_cancel_invalid_identity", model.OnlineTaskFundingSourceWallet, 100)
	_, err := CancelOnlineExperienceTask(context.Background(), 0, operation.TaskID)
	require.ErrorIs(t, err, ErrOnlineExperienceTaskNotFound)
	_, err = CancelOnlineExperienceTask(context.Background(), operation.UserId, "")
	require.ErrorIs(t, err, ErrOnlineExperienceTaskNotFound)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateReserved, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
}

func TestOnlineExperienceLegacyTaskPollingAndTimeoutSweepCannotMutateDurableTasks(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_legacy_poller_exclusion", model.OnlineTaskFundingSourceWallet, 100)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", operation.TaskID).
		Update("submit_time", common.GetTimestamp()-3_600).Error)
	require.NoError(t, db.Create(&model.Task{
		TaskID:     "legacy_sync_task",
		Platform:   constant.TaskPlatformSuno,
		UserId:     operation.UserId,
		Status:     model.TaskStatusQueued,
		Progress:   "0%",
		SubmitTime: common.GetTimestamp() - 3_600,
	}).Error)
	for i := 0; i < 99; i++ {
		require.NoError(t, db.Create(&model.Task{
			TaskID:     fmt.Sprintf("task_online_backlog_%03d", i),
			Platform:   constant.TaskPlatformOnlineImage,
			UserId:     operation.UserId,
			Status:     model.TaskStatusQueued,
			Progress:   "0%",
			SubmitTime: common.GetTimestamp() - 7_200 - int64(i),
		}).Error)
	}

	unfinished := model.GetAllUnFinishSyncTasks(100)
	require.Len(t, unfinished, 1)
	require.Equal(t, "legacy_sync_task", unfinished[0].TaskID)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })
	sweepTimedOutTasks(context.Background())
	var legacy model.Task
	require.NoError(t, db.Where("task_id = ?", "legacy_sync_task").First(&legacy).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), legacy.Status)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusQueued), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateReserved, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
	require.False(t, taskRefundAllowed(snapshot.Task))
}
