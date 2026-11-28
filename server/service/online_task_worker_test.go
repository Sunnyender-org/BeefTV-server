package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceImageExecutionFailureDiagnosticIsTaskScopedAndRedacted(t *testing.T) {
	const providerSecret = "PRIVATE_PROVIDER_BODY_MUST_NOT_BE_LOGGED"
	executionErr := types.NewError(
		errors.New(providerSecret),
		types.ErrorCodeBadResponseStatusCode,
		types.ErrOptionWithStatusCode(http.StatusUnsupportedMediaType),
	)
	diagnostic := onlineExperienceImageExecutionFailureDiagnostic(
		"task_safe_diagnostic",
		&model.Channel{Id: 188, Type: constant.ChannelTypeOpenAI},
		executionErr,
	)

	require.Contains(t, diagnostic, "task_id=task_safe_diagnostic")
	require.Contains(t, diagnostic, "channel_id=188")
	require.Contains(t, diagnostic, "channel_type=1")
	require.Contains(t, diagnostic, "error_code=bad_response_status_code")
	require.Contains(t, diagnostic, "status=415")
	require.NotContains(t, diagnostic, providerSecret)
}

func TestOnlineExperienceWorkerClaimAllowsOnlyOneLeaseOwner(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_claim_once", model.OnlineTaskFundingSourceFree, 0)

	first, err := ClaimOnlineExperienceTask(context.Background(), "worker-a", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.Equal(t, operation.TaskID, first.TaskID)
	require.Equal(t, "worker-a", first.LeaseOwner)
	require.NotEmpty(t, first.LeaseToken)
	require.EqualValues(t, 1, first.LeaseVersion)

	second, err := ClaimOnlineExperienceTask(context.Background(), "worker-b", time.Minute)
	require.NoError(t, err)
	require.Nil(t, second)

	var stored model.OnlineTaskOperation
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&stored).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseClaimed, stored.DispatchPhase)
	require.Equal(t, "worker-a", stored.LeaseOwner)
	require.Equal(t, first.LeaseToken, stored.LeaseToken)
	require.EqualValues(t, 1, stored.ClaimCount)
}

func TestOnlineExperienceWorkerLeaseFencesExecutionAndRenewal(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_lease_fence", model.OnlineTaskFundingSourceFree, 0)
	lease, err := ClaimOnlineExperienceTask(context.Background(), "worker-a", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)

	stale := *lease
	stale.LeaseToken = "stale-token"
	renewed, err := RenewOnlineExperienceTaskLease(context.Background(), &stale, 2*time.Minute)
	require.NoError(t, err)
	require.False(t, renewed)

	marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), &stale, 101, time.Minute)
	require.NoError(t, err)
	require.False(t, marked)

	renewed, err = RenewOnlineExperienceTaskLease(context.Background(), lease, 2*time.Minute)
	require.NoError(t, err)
	require.True(t, renewed)
	marked, err = MarkOnlineExperienceTaskExecuting(context.Background(), lease, 101, time.Minute)
	require.NoError(t, err)
	require.True(t, marked)

	var storedOperation model.OnlineTaskOperation
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&storedOperation).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, storedOperation.DispatchPhase)
	require.Greater(t, storedOperation.LeaseExpiresAt, common.GetTimestamp())

	var task model.Task
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&task).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusInProgress), task.Status)
	require.Equal(t, 101, task.ChannelId)
	require.NotZero(t, task.StartTime)
}

func TestOnlineExperienceSafeRequeueConvergesImmediatelyWhenCancelIntentWonRace(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 232, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_safe_requeue_cancel_race", model.OnlineTaskFundingSourceWallet, 100)
	lease, err := ClaimOnlineExperienceTask(context.Background(), "worker-cancel-race", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)
	marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 232, time.Minute)
	require.NoError(t, err)
	require.True(t, marked)
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Update("cancel_requested_at", now).Error)

	requeued, err := requeueOnlineExperienceTaskSafeChannelFailure(context.Background(), lease, 232, -1)
	require.False(t, requeued)
	require.ErrorIs(t, err, ErrOnlineExperienceTaskCancellationRequested)
	require.NoError(t, completeOnlineExperienceTaskCancellation(context.Background(), operation.UserId, operation.TaskID))
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
	require.Equal(t, "cancelled", snapshot.Operation.ErrorCode)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func TestOnlineExperienceWorkerSelectsOnlyOperationEligibleChannel(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	now := common.GetTimestamp()
	disabledOperations, err := common.Marshal(dto.ChannelSettings{OnlineImageOperations: []string{}})
	require.NoError(t, err)
	generateOnly, err := common.Marshal(dto.ChannelSettings{OnlineImageOperations: []string{constant.GptImageActionGenerate}})
	require.NoError(t, err)
	disabledGptImage, err := common.Marshal(dto.ChannelSettings{GptImageDisabled: true})
	require.NoError(t, err)

	seedOnlineExperienceWorkerChannel(t, db, 101, constant.ChannelTypeOpenAI, 100, disabledOperations, 0)
	seedOnlineExperienceWorkerChannel(t, db, 102, constant.ChannelTypeOpenAI, 90, generateOnly, now+300)
	seedOnlineExperienceWorkerChannel(t, db, 103, constant.ChannelTypeGptImage, 80, disabledGptImage, 0)
	seedOnlineExperienceWorkerChannel(t, db, 104, constant.ChannelTypeChatGPTWeb, 70, nil, 0)

	operation := &model.OnlineTaskOperation{
		Operation:    constant.GptImageActionGenerate,
		Model:        "gpt-image-2",
		RoutingGroup: "member",
	}
	selected, err := SelectOnlineExperienceImageChannel(context.Background(), operation, nil, 0)
	require.NoError(t, err)
	require.NotNil(t, selected)
	require.Equal(t, 104, selected.Id)

	selected, err = SelectOnlineExperienceImageChannel(context.Background(), operation, []int{104}, 0)
	var cooldownErr *OnlineExperienceChannelCooldownError
	require.ErrorAs(t, err, &cooldownErr)
	require.Greater(t, cooldownErr.ReadyAt, now)
	require.Nil(t, selected)
}

func TestOnlineExperienceWorkerDefaultsOpenAIImage2ModelsToGenerateAndEdit(t *testing.T) {
	for _, modelName := range []string{"gpt-image-2", "gpt-image-2-firefly"} {
		for _, operationName := range []string{constant.GptImageActionGenerate, constant.GptImageActionEdit} {
			t.Run(modelName+"_"+operationName, func(t *testing.T) {
				db := setupOnlineExperienceWorkerDB(t)
				seedOnlineExperienceWorkerChannel(t, db, 188, constant.ChannelTypeOpenAI, 100, nil, 0)
				if modelName != "gpt-image-2" {
					require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 188).Update("models", modelName).Error)
					require.NoError(t, db.Where("channel_id = ?", 188).Delete(&model.Ability{}).Error)
					priority := int64(100)
					require.NoError(t, db.Create(&model.Ability{
						Group:     "member",
						Model:     modelName,
						ChannelId: 188,
						Enabled:   true,
						Priority:  &priority,
						Weight:    10,
					}).Error)
				}

				selected, err := SelectOnlineExperienceImageChannel(context.Background(), &model.OnlineTaskOperation{
					Operation:    operationName,
					Model:        modelName,
					RoutingGroup: "member",
				}, nil, 0)
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.Equal(t, 188, selected.Id)
			})
		}
	}
}

func TestOnlineExperienceWorkerDurablyExcludesSafeFailedChannelThenSucceeds(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 217, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerChannel(t, db, 218, constant.ChannelTypeChatGPTWeb, 90, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_retry_exclusion", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	var channelCalls []int
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-retry-exclusion",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			channelCalls = append(channelCalls, input.Channel.Id)
			if input.Channel.Id == 217 {
				return OnlineExperienceImageExecutionResult{}, types.NewError(
					&OnlineExperienceSafeChannelRetryError{Cause: errors.New("local request conversion failed")},
					types.ErrorCodeConvertRequestFailed,
				)
			}
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nretry-success"), MimeType: "image/png"}, nil
		},
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	intermediate, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, intermediate.Operation.DispatchPhase)
	require.Equal(t, model.TaskStatus(model.TaskStatusQueued), intermediate.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateReserved, intermediate.Ledger.State)
	require.Equal(t, 1, intermediate.Operation.ClaimCount)
	excluded, _, err := activeOnlineExperienceChannelExclusions(intermediate.Operation, common.GetTimestamp())
	require.NoError(t, err)
	require.Equal(t, []int{217}, excluded)

	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, []int{217, 218}, channelCalls)
	terminal, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), terminal.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateSettled, terminal.Ledger.State)
	require.Equal(t, 2, terminal.Operation.ClaimCount)
}

func TestOnlineExperienceWorkerMultiKeyFailureDisablesSelectedKeyWithoutExcludingHealthySibling(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 222, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 222).Updates(map[string]interface{}{
		"key": "healthy-key\nexpired-key",
		"channel_info": model.ChannelInfo{
			IsMultiKey:           true,
			MultiKeySize:         2,
			MultiKeyPollingIndex: 1,
			MultiKeyMode:         constant.MultiKeyModePolling,
		},
	}).Error)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_multikey_retry", model.OnlineTaskFundingSourceWallet, 100)
	calls := 0
	worker := successfulOnlineExperienceTestWorker(t, "worker-multikey-retry", 222)
	worker.Executor = func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		calls++
		if calls == 1 {
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(
				&OnlineExperienceSafeChannelRetryError{
					Cause:              errors.New("authorization rejected"),
					ChannelKeyIndex:    1,
					HasChannelKeyIndex: true,
				},
				types.ErrorCodeDoRequestFailed,
				http.StatusUnauthorized,
			)
		}
		return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nmultikey-success"), MimeType: "image/png"}, nil
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	var channel model.Channel
	require.NoError(t, db.First(&channel, 222).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status)
	require.NotContains(t, channel.ChannelInfo.MultiKeyStatusList, 0)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.ChannelInfo.MultiKeyStatusList[1])
	var intermediate model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&intermediate).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, intermediate.DispatchPhase)
	require.NotContains(t, intermediate.ChannelExclusionsJSON, "222")

	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 2, calls)
	terminal, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateSettled, terminal.Ledger.State)
}

func TestOnlineExperienceWorkerAutoBanFalseExcludesMultiKeyChannelInsteadOfReplayingSameKey(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 225, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerChannel(t, db, 226, constant.ChannelTypeChatGPTWeb, 90, nil, 0)
	autoBanOff := 0
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 225).Updates(map[string]interface{}{
		"key":      "first-key\nrejected-key",
		"auto_ban": autoBanOff,
		"channel_info": model.ChannelInfo{
			IsMultiKey:   true,
			MultiKeySize: 2,
		},
	}).Error)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_multikey_autoban_off", model.OnlineTaskFundingSourceWallet, 100)
	var calls []int
	worker := successfulOnlineExperienceTestWorker(t, "worker-multikey-autoban-off", 226)
	worker.Executor = func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		calls = append(calls, input.Channel.Id)
		if input.Channel.Id == 225 {
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(
				&OnlineExperienceSafeChannelRetryError{
					Cause:              errors.New("authorization rejected before acceptance"),
					ChannelKeyIndex:    1,
					HasChannelKeyIndex: true,
				},
				types.ErrorCodeDoRequestFailed,
				http.StatusUnauthorized,
			)
		}
		return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nautoban-off-success"), MimeType: "image/png"}, nil
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	var firstChannel model.Channel
	require.NoError(t, db.First(&firstChannel, 225).Error)
	require.Equal(t, common.ChannelStatusEnabled, firstChannel.Status)
	require.Empty(t, firstChannel.ChannelInfo.MultiKeyStatusList)
	var waiting model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&waiting).Error)
	require.Contains(t, waiting.ChannelExclusionsJSON, "225")

	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, []int{225, 226}, calls)
}

func TestOnlineExperienceWorkerDuplicateRawKeysDisableExactAttemptIndex(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 227, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerChannel(t, db, 228, constant.ChannelTypeChatGPTWeb, 90, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 227).Updates(map[string]interface{}{
		"key": "duplicate-key\nduplicate-key",
		"channel_info": model.ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       2,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled},
		},
	}).Error)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_multikey_duplicate_raw", model.OnlineTaskFundingSourceWallet, 100)
	var calls []int
	worker := successfulOnlineExperienceTestWorker(t, "worker-multikey-duplicate-raw", 228)
	worker.Executor = func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		calls = append(calls, input.Channel.Id)
		if input.Channel.Id == 227 {
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(
				&OnlineExperienceChannelAttemptError{
					Cause: &OnlineExperienceSafeChannelRetryError{
						Cause:              errors.New("second duplicate key rejected"),
						ChannelKeyIndex:    1,
						HasChannelKeyIndex: true,
					},
					ChannelKeyIndex:    1,
					HasChannelKeyIndex: true,
				},
				types.ErrorCodeDoRequestFailed,
				http.StatusUnauthorized,
			)
		}
		return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nduplicate-key-success"), MimeType: "image/png"}, nil
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	var disabled model.Channel
	require.NoError(t, db.First(&disabled, 227).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, disabled.Status)
	require.Equal(t, common.ChannelStatusAutoDisabled, disabled.ChannelInfo.MultiKeyStatusList[0])
	require.Equal(t, common.ChannelStatusAutoDisabled, disabled.ChannelInfo.MultiKeyStatusList[1])
	var waiting model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&waiting).Error)
	require.Contains(t, waiting.ChannelExclusionsJSON, "227")

	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, []int{227, 228}, calls)
}

func TestOnlineExperienceConcurrentExactMultiKeyDisablesPreserveEveryIndex(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 229, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 229).Updates(map[string]interface{}{
		"key": "key-zero\nkey-one",
		"channel_info": model.ChannelInfo{
			IsMultiKey:   true,
			MultiKeySize: 2,
		},
	}).Error)
	start := make(chan struct{})
	results := make(chan bool, 2)
	for index := 0; index < 2; index++ {
		index := index
		go func() {
			<-start
			results <- model.UpdateChannelStatusByKeyIndex(229, index, common.ChannelStatusAutoDisabled, "concurrent exact disable")
		}()
	}
	close(start)
	require.True(t, <-results)
	require.True(t, <-results)

	var channel model.Channel
	require.NoError(t, db.First(&channel, 229).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.ChannelInfo.MultiKeyStatusList[0])
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.ChannelInfo.MultiKeyStatusList[1])
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
	var ability model.Ability
	require.NoError(t, db.Where("channel_id = ?", 229).First(&ability).Error)
	require.False(t, ability.Enabled)
}

func TestOnlineExperienceExactKeyDisablePreservesCooldownUntilHealthySiblingCanRecover(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	now := common.GetTimestamp()
	seedOnlineExperienceWorkerChannel(t, db, 230, constant.ChannelTypeChatGPTWeb, 100, nil, now+60)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 230).Updates(map[string]interface{}{
		"key":    "healthy-sibling\npermanent-failure",
		"status": common.ChannelStatusAutoDisabled,
		"channel_info": model.ChannelInfo{
			IsMultiKey:   true,
			MultiKeySize: 2,
		},
	}).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 230).Update("enabled", false).Error)
	require.True(t, model.UpdateChannelStatusByKeyIndex(230, 1, common.ChannelStatusAutoDisabled, "permanent key failure during cooldown"))
	var cooling model.Channel
	require.NoError(t, db.First(&cooling, 230).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, cooling.Status)
	require.Equal(t, now+60, cooling.CooldownUntil)
	require.NotContains(t, cooling.ChannelInfo.MultiKeyStatusList, 0)
	require.Equal(t, common.ChannelStatusAutoDisabled, cooling.ChannelInfo.MultiKeyStatusList[1])
	var ability model.Ability
	require.NoError(t, db.Where("channel_id = ?", 230).First(&ability).Error)
	require.False(t, ability.Enabled)

	// Selector recovery is independent of reaper cadence: once the preserved
	// cooldown expires, the enabled sibling is immediately usable.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 230).Update("cooldown_until", now-1).Error)
	selected, err := SelectOnlineExperienceImageChannel(context.Background(), &model.OnlineTaskOperation{
		Operation: constant.GptImageActionGenerate, Model: "gpt-image-2", RoutingGroup: "member",
	}, nil, 0)
	require.NoError(t, err)
	require.Equal(t, 230, selected.Id)
	key, index, keyErr := selected.GetNextEnabledKey()
	require.Nil(t, keyErr)
	require.Equal(t, "healthy-sibling", key)
	require.Zero(t, index)

	seedOnlineExperienceWorkerChannel(t, db, 231, constant.ChannelTypeChatGPTWeb, 90, nil, now+60)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 231).Updates(map[string]interface{}{
		"key":    "already-disabled\nlast-failure",
		"status": common.ChannelStatusAutoDisabled,
		"channel_info": model.ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       2,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled},
		},
	}).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 231).Update("enabled", false).Error)
	require.True(t, model.UpdateChannelStatusByKeyIndex(231, 1, common.ChannelStatusAutoDisabled, "last key failed"))
	var permanent model.Channel
	require.NoError(t, db.First(&permanent, 231).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, permanent.Status)
	require.Zero(t, permanent.CooldownUntil, "last disabled key converts cooldown into permanent disable")
}

func TestOnlineExperienceWorkerCooldownWaitDoesNotConsumeDispatchAttempts(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	now := common.GetTimestamp()
	seedOnlineExperienceWorkerChannel(t, db, 219, constant.ChannelTypeChatGPTWeb, 100, nil, now+60)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 219).Update("status", common.ChannelStatusAutoDisabled).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", 219).Update("enabled", false).Error)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_cooldown_wait", model.OnlineTaskFundingSourceWallet, 100)
	executorCalls := 0
	worker := successfulOnlineExperienceTestWorker(t, "worker-cooldown-wait", 219)
	worker.Executor = func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		executorCalls++
		return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\ncooldown-success"), MimeType: "image/png"}, nil
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Zero(t, executorCalls)
	var waiting model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&waiting).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, waiting.DispatchPhase)
	require.Zero(t, waiting.ClaimCount)
	require.GreaterOrEqual(t, waiting.AvailableAt, now+60)

	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 219).Updates(map[string]interface{}{
		"cooldown_until": now - 1,
		"status":         common.ChannelStatusAutoDisabled,
	}).Error)
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Update("available_at", now-1).Error)
	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 1, executorCalls)
	terminal, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskBillingStateSettled, terminal.Ledger.State)
	require.Equal(t, 1, terminal.Operation.ClaimCount)
}

func TestOnlineExperienceWorkerLocalAccountPoolPressureWaitsWithoutChannelPenalty(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 223, constant.ChannelTypeGptImage, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_local_pool_wait", model.OnlineTaskFundingSourceWallet, 100)
	now := common.GetTimestamp()
	readyAt := now + 30
	executorCalls := 0
	worker := successfulOnlineExperienceTestWorker(t, "worker-local-pool-wait", 223)
	worker.Executor = func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		executorCalls++
		return OnlineExperienceImageExecutionResult{}, types.NewError(
			&OnlineExperienceSafeChannelRetryError{Cause: &OnlineExperienceChannelCooldownError{
				ReadyAt: readyAt,
				Cause:   errors.New("local account pool at capacity"),
			}},
			types.ErrorCodeDoRequestFailed,
		)
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 1, executorCalls)
	var waiting model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&waiting).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, waiting.DispatchPhase)
	require.Zero(t, waiting.ClaimCount, "proven pre-send capacity waits must preserve the claim budget")
	require.GreaterOrEqual(t, waiting.AvailableAt, readyAt)
	require.NotContains(t, waiting.ChannelExclusionsJSON, "223")
	var channel model.Channel
	require.NoError(t, db.First(&channel, 223).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
}

func TestOnlineExperienceWorkerNonSafeMultiKeyAttemptMetadataDoesNotDefaultToKeyZero(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 224, constant.ChannelTypeGptImage, 100, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 224).Updates(map[string]interface{}{
		"key": "healthy-key\nconfigured-failure-key",
		"channel_info": model.ChannelInfo{
			IsMultiKey:   true,
			MultiKeySize: 2,
		},
	}).Error)
	seedOnlineExperienceWorkerOperation(t, db, "task_worker_multikey_attempt_metadata", model.OnlineTaskFundingSourceFree, 0)
	worker := successfulOnlineExperienceTestWorker(t, "worker-multikey-attempt-metadata", 224)
	worker.Executor = func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(
			&OnlineExperienceChannelAttemptError{
				Cause:              errors.New("configured channel failure"),
				ChannelKeyIndex:    1,
				HasChannelKeyIndex: true,
			},
			types.ErrorCodeChannelModelMappedError,
			http.StatusUnprocessableEntity,
		)
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	var channel model.Channel
	require.NoError(t, db.First(&channel, 224).Error)
	require.NotContains(t, channel.ChannelInfo.MultiKeyStatusList, 0)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.ChannelInfo.MultiKeyStatusList[1])
}

func TestOnlineExperienceWorkerSuccessPersistsFixedArtifactAndSettlesOnce(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 201, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_success", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	executorCalls := 0
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-success",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			executorCalls++
			require.Equal(t, operation.TaskID, input.TaskID)
			require.Equal(t, operation.UserId, input.UserID)
			require.Equal(t, "PRIVATE_PROMPT_SENTINEL", input.Request.Prompt)
			require.Nil(t, input.Source)
			require.Equal(t, 201, input.Channel.Id)
			return OnlineExperienceImageExecutionResult{
				Bytes:    []byte("\x89PNG\r\n\x1a\nworker-result"),
				MimeType: "image/png",
			}, nil
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 1, executorCalls)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
	require.Equal(t, "100%", snapshot.Task.Progress)
	require.Empty(t, snapshot.Task.Data)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
	require.Empty(t, snapshot.Operation.LeaseToken)
	require.Equal(t, operation.ArtifactPublicID, snapshot.Artifact.PublicID)
	require.Equal(t, model.ArtifactStatusReady, snapshot.Artifact.Status)
	require.Equal(t, "image/png", snapshot.Artifact.MimeType)
	require.NotEmpty(t, snapshot.Artifact.StorageKey)
	require.Equal(t, model.OnlineTaskBillingStateSettled, snapshot.Ledger.State)
	require.EqualValues(t, 100, snapshot.Ledger.ActualQuota)
	require.Zero(t, snapshot.Ledger.AppliedPostDelta)
	require.Zero(t, snapshot.Ledger.ShortfallQuota)
	require.EqualValues(t, 1, snapshot.Ledger.Version)

	reader, meta, err := store.Get(context.Background(), snapshot.Artifact.StorageKey)
	require.NoError(t, err)
	require.Equal(t, snapshot.Artifact.SizeBytes, meta.SizeBytes)
	require.NoError(t, reader.Close())

	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
	require.Equal(t, 100, user.UsedQuota)
	require.Equal(t, 1, user.RequestCount)
	var channel model.Channel
	require.NoError(t, db.First(&channel, 201).Error)
	require.EqualValues(t, 100, channel.UsedQuota)
}

func TestOnlineExperienceWorkerUsageLogOutboxEmitsExactlyOnceAcrossReplay(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	previousDataExportEnabled := common.DataExportEnabled
	common.LogConsumeEnabled = true
	common.DataExportEnabled = true
	t.Cleanup(func() {
		common.LogConsumeEnabled = previousLogConsumeEnabled
		common.DataExportEnabled = previousDataExportEnabled
	})

	previousLogDB := model.LOG_DB
	logDSN := fmt.Sprintf("file:%s_log?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	logDB, err := gorm.Open(sqlite.Open(logDSN), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	model.LOG_DB = logDB
	t.Cleanup(func() {
		model.LOG_DB = previousLogDB
		if sqlDB, err := logDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	seedOnlineExperienceWorkerChannel(t, db, 214, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_usage_log", model.OnlineTaskFundingSourceWallet, 25)
	worker := successfulOnlineExperienceTestWorker(t, "worker-usage-log", 214)
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	var ledger model.OnlineTaskBillingLedger
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&ledger).Error)
	require.Equal(t, model.OnlineTaskUsageLogStateEmitted, ledger.UsageLogState)
	require.Equal(t, 1, ledger.UsagePromptTokens)
	require.Equal(t, 1, ledger.UsageTotalTokens)
	var count int64
	require.NoError(t, logDB.Model(&model.Log{}).
		Where("type = ? AND request_id = ?", model.LogTypeConsume, operation.TaskID).
		Count(&count).Error)
	require.EqualValues(t, 1, count)
	var consumeLog model.Log
	require.NoError(t, logDB.Where("type = ? AND request_id = ?", model.LogTypeConsume, operation.TaskID).First(&consumeLog).Error)
	require.Equal(t, 25, consumeLog.Quota)
	require.Equal(t, 214, consumeLog.ChannelId)
	require.NotNil(t, consumeLog.BillingKey)
	var other map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(consumeLog.Other, &other))
	require.Equal(t, model.OnlineTaskFundingSourceWallet, other["billing_source"])
	require.Equal(t, true, other["billing_observed"])
	require.EqualValues(t, 25, other["wallet_quota_deducted"])
	require.EqualValues(t, 0, other["subscription_consumed"])

	var projection model.OnlineTaskQuotaProjection
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&projection).Error)
	var quotaData model.QuotaData
	require.NoError(t, db.Where("user_id = ? AND username = ? AND model_name = ?", operation.UserId, "online-worker-user", "gpt-image-2").First(&quotaData).Error)
	require.Equal(t, 1, quotaData.Count)
	require.Equal(t, 25, quotaData.Quota)
	require.Equal(t, 1, quotaData.TokenUsed)
	var primaryLogCount int64
	require.NoError(t, db.Model(&model.Log{}).Where("request_id = ?", operation.TaskID).Count(&primaryLogCount).Error)
	require.Zero(t, primaryLogCount)

	// Simulate a crash after the independent LOG_DB insert and primary quota
	// projection but before the outbox acknowledgement is observed. Both
	// inboxes must make replay safe without relying on RowsAffected semantics.
	require.NoError(t, db.Model(&model.OnlineTaskBillingLedger{}).Where("id = ?", ledger.ID).Updates(map[string]interface{}{
		"usage_log_state":            model.OnlineTaskUsageLogStateEmitting,
		"usage_log_lease_token":      "crashed-emitter",
		"usage_log_lease_expires_at": common.GetTimestamp() - 1,
	}).Error)
	emitted, err := FlushOnlineExperienceTaskUsageLogs(context.Background(), 2)
	require.NoError(t, err)
	require.Equal(t, 1, emitted)
	require.NoError(t, logDB.Model(&model.Log{}).
		Where("type = ? AND request_id = ?", model.LogTypeConsume, operation.TaskID).
		Count(&count).Error)
	require.EqualValues(t, 1, count)
	var projectionCount int64
	require.NoError(t, db.Model(&model.OnlineTaskQuotaProjection{}).Where("task_id = ?", operation.TaskID).Count(&projectionCount).Error)
	require.EqualValues(t, 1, projectionCount)
	require.NoError(t, db.First(&quotaData, quotaData.Id).Error)
	require.Equal(t, 1, quotaData.Count)
	require.Equal(t, 25, quotaData.Quota)
	require.Equal(t, 1, quotaData.TokenUsed)
	require.NoError(t, db.First(&ledger, ledger.ID).Error)
	require.Equal(t, model.OnlineTaskUsageLogStateEmitted, ledger.UsageLogState)
}

func TestOnlineExperienceWorkerSubscriptionUsageLogProjectsSettledBillingFields(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })
	seedOnlineExperienceWorkerChannel(t, db, 221, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_subscription_usage_log", model.OnlineTaskFundingSourceSubscription, 100)
	setOnlineExperienceWorkerPricingSnapshot(t, db, operation.TaskID, OnlineExperienceTaskPricingSnapshot{ModelRatio: 2, GroupRatio: 3})
	worker := successfulOnlineExperienceTestWorker(t, "worker-subscription-usage-log", 221)
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	var consumeLog model.Log
	require.NoError(t, db.Where("type = ? AND request_id = ?", model.LogTypeConsume, operation.TaskID).First(&consumeLog).Error)
	var other map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(consumeLog.Other, &other))
	require.Equal(t, model.OnlineTaskFundingSourceSubscription, other["billing_source"])
	require.Equal(t, true, other["billing_observed"])
	require.EqualValues(t, 100, other["subscription_pre_consumed"])
	require.EqualValues(t, -94, other["subscription_post_delta"])
	require.EqualValues(t, 6, other["subscription_consumed"])
	require.EqualValues(t, 0, other["wallet_quota_deducted"])
	require.EqualValues(t, 6, consumeLog.Quota)
}

func TestOnlineExperienceWorkerRatioWalletSettlementUsesExecutorUsageExactlyOnce(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 211, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_ratio_wallet", model.OnlineTaskFundingSourceWallet, 100)
	setOnlineExperienceWorkerPricingSnapshot(t, db, operation.TaskID, OnlineExperienceTaskPricingSnapshot{
		ModelRatio:           2,
		GroupRatio:           3,
		QuotaPerUnit:         500_000,
		CompletionRatio:      1,
		CacheRatio:           1,
		ImageRatio:           1,
		CacheCreationRatio:   1,
		CacheCreation5mRatio: 1,
		CacheCreation1hRatio: 1,
	})
	worker := successfulOnlineExperienceTestWorker(t, "worker-ratio-wallet", 211)
	worker.Executor = func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		require.Equal(t, 211, input.Channel.Id)
		return OnlineExperienceImageExecutionResult{
			Bytes:    []byte("\x89PNG\r\n\x1a\nonline-ratio-usage-result"),
			MimeType: "image/png",
			Usage: dto.Usage{
				PromptTokens: 10,
				TotalTokens:  10,
			},
		}, nil
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.False(t, worked)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.EqualValues(t, 60, snapshot.Ledger.ActualQuota)
	require.EqualValues(t, -40, snapshot.Ledger.AppliedPostDelta)
	require.Zero(t, snapshot.Ledger.ShortfallQuota)
	require.EqualValues(t, 1, snapshot.Ledger.Version)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 940, user.Quota)
	require.Equal(t, 60, user.UsedQuota)
	var channel model.Channel
	require.NoError(t, db.First(&channel, 211).Error)
	require.EqualValues(t, 60, channel.UsedQuota)
}

func TestOnlineExperienceWorkerRatioSubscriptionSettlementReturnsReservationDeltaExactlyOnce(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 212, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_ratio_subscription", model.OnlineTaskFundingSourceSubscription, 100)
	setOnlineExperienceWorkerPricingSnapshot(t, db, operation.TaskID, OnlineExperienceTaskPricingSnapshot{
		ModelRatio:      2,
		GroupRatio:      3,
		QuotaPerUnit:    500_000,
		CompletionRatio: 1,
		CacheRatio:      1,
		ImageRatio:      1,
	})
	worker := successfulOnlineExperienceTestWorker(t, "worker-ratio-subscription", 212)
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.EqualValues(t, 6, snapshot.Ledger.ActualQuota)
	require.EqualValues(t, -94, snapshot.Ledger.AppliedPostDelta)
	require.Zero(t, snapshot.Ledger.ShortfallQuota)
	require.EqualValues(t, 1, snapshot.Ledger.Version)
	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
	require.EqualValues(t, 6, subscription.AmountUsed)
	var reservation model.SubscriptionPreConsumeRecord
	require.NoError(t, db.Where("request_id = ?", operation.TaskID).First(&reservation).Error)
	require.Equal(t, "settled", reservation.Status)
	require.EqualValues(t, 100, reservation.PreConsumed)
	require.EqualValues(t, 6, reservation.SettledAmount)
}

func TestOnlineExperienceWorkerCrossPeriodSubscriptionSettlementDoesNotTouchNewPeriod(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 213, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_ratio_subscription_reset", model.OnlineTaskFundingSourceSubscription, 100)
	setOnlineExperienceWorkerPricingSnapshot(t, db, operation.TaskID, OnlineExperienceTaskPricingSnapshot{
		ModelRatio: 2,
		GroupRatio: 3,
	})
	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", subscription.Id).Updates(map[string]interface{}{
		"reset_epoch": subscription.ResetEpoch + 1,
		"amount_used": int64(17),
	}).Error)
	worker := successfulOnlineExperienceTestWorker(t, "worker-ratio-subscription-reset", 213)
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.EqualValues(t, 6, snapshot.Ledger.ActualQuota)
	require.Zero(t, snapshot.Ledger.AppliedPostDelta)
	require.Zero(t, snapshot.Ledger.ShortfallQuota)
	require.NoError(t, db.First(&subscription, subscription.Id).Error)
	require.EqualValues(t, 17, subscription.AmountUsed)
}

func TestOnlineExperienceWorkerOverrunSettlementRecordsWalletDebtOrSubscriptionShortfall(t *testing.T) {
	tests := []struct {
		name                   string
		fundingSource          string
		reserved               int64
		actualTokens           int
		crossPeriodAmount      *int64
		wantWalletQuota        int
		wantSubscriptionAmount int64
		wantAppliedDelta       int64
		wantShortfall          int64
	}{
		{name: "wallet headroom", fundingSource: model.OnlineTaskFundingSourceWallet, reserved: 5, actualTokens: 10, wantWalletQuota: 990, wantAppliedDelta: 5},
		{name: "wallet can become negative", fundingSource: model.OnlineTaskFundingSourceWallet, reserved: 999, actualTokens: 1005, wantWalletQuota: -5, wantAppliedDelta: 6},
		{name: "subscription headroom", fundingSource: model.OnlineTaskFundingSourceSubscription, reserved: 5, actualTokens: 10, wantWalletQuota: 1000, wantSubscriptionAmount: 10, wantAppliedDelta: 5},
		{name: "subscription all or error becomes audited shortfall", fundingSource: model.OnlineTaskFundingSourceSubscription, reserved: 999, actualTokens: 1005, wantWalletQuota: 1000, wantSubscriptionAmount: 999, wantShortfall: 6},
		{name: "subscription cross period never charges new cycle", fundingSource: model.OnlineTaskFundingSourceSubscription, reserved: 5, actualTokens: 10, crossPeriodAmount: func() *int64 { value := int64(17); return &value }(), wantWalletQuota: 1000, wantSubscriptionAmount: 17, wantShortfall: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db := setupOnlineExperienceWorkerDB(t)
			seedOnlineExperienceWorkerChannel(t, db, 215, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
			operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_overrun_"+strings.ReplaceAll(test.name, " ", "_"), test.fundingSource, test.reserved)
			setOnlineExperienceWorkerPricingSnapshot(t, db, operation.TaskID, OnlineExperienceTaskPricingSnapshot{
				ModelRatio:      1,
				GroupRatio:      1,
				CompletionRatio: 1,
				CacheRatio:      1,
				ImageRatio:      1,
			})
			if test.crossPeriodAmount != nil {
				var subscription model.UserSubscription
				require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
				require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", subscription.Id).Updates(map[string]interface{}{
					"reset_epoch": subscription.ResetEpoch + 1,
					"amount_used": *test.crossPeriodAmount,
				}).Error)
			}
			worker := successfulOnlineExperienceTestWorker(t, "worker-overrun", 215)
			worker.Executor = func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
				return OnlineExperienceImageExecutionResult{
					Bytes:    []byte("\x89PNG\r\n\x1a\noverrun"),
					MimeType: "image/png",
					Usage: dto.Usage{
						PromptTokens: test.actualTokens,
						TotalTokens:  test.actualTokens,
					},
				}, nil
			}
			worked, err := worker.RunOnce(context.Background())
			require.NoError(t, err)
			require.True(t, worked)
			worked, err = worker.RunOnce(context.Background())
			require.NoError(t, err)
			require.False(t, worked)

			snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
			require.NoError(t, err)
			require.EqualValues(t, test.actualTokens, snapshot.Ledger.ActualQuota)
			require.Equal(t, test.wantAppliedDelta, snapshot.Ledger.AppliedPostDelta)
			require.Equal(t, test.wantShortfall, snapshot.Ledger.ShortfallQuota)
			require.EqualValues(t, 1, snapshot.Ledger.Version)
			var user model.User
			require.NoError(t, db.First(&user, operation.UserId).Error)
			require.Equal(t, test.wantWalletQuota, user.Quota)
			if test.fundingSource == model.OnlineTaskFundingSourceSubscription {
				var subscription model.UserSubscription
				require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
				require.Equal(t, test.wantSubscriptionAmount, subscription.AmountUsed)
			}
		})
	}
}

func TestOnlineExperienceWorkerFreeSuccessDoesNotDependOnMySQLNoOpRowsAffected(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 206, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_free_success", model.OnlineTaskFundingSourceFree, 0)
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:mysql_channel_no_change_rows", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "channels" {
			tx.RowsAffected = 0
		}
	}))
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-free-success",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nfree-success"), MimeType: "image/png"}, nil
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateSettled, snapshot.Ledger.State)
	require.Zero(t, snapshot.Ledger.ActualQuota)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
	require.Equal(t, 1, user.RequestCount)
}

func TestOnlineExperienceWorkerFailureRefundsWalletOnceAndRedactsRawError(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 202, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_failure", model.OnlineTaskFundingSourceWallet, 100)
	executorCalls := 0
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-failure",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			executorCalls++
			return OnlineExperienceImageExecutionResult{}, types.NewOpenAIError(
				errors.New("PRIVATE_PROMPT_SENTINEL Authorization: Bearer secret raw upstream body"),
				types.ErrorCodeBadResponse,
				http.StatusBadGateway,
			)
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.False(t, worked)
	require.Equal(t, 1, executorCalls)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
	require.Equal(t, "图片生成失败，请稍后重试。", snapshot.Task.FailReason)
	require.Empty(t, snapshot.Task.Data)
	require.NotContains(t, snapshot.Task.FailReason, "PRIVATE_PROMPT_SENTINEL")
	require.NotContains(t, snapshot.Task.FailReason, "Bearer")
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
	require.Equal(t, "upstream_failed", snapshot.Operation.ErrorCode)
	require.Equal(t, "图片生成失败，请稍后重试。", snapshot.Operation.ErrorMessage)
	require.Equal(t, model.ArtifactStatusFailed, snapshot.Artifact.Status)
	require.Empty(t, snapshot.Artifact.StorageKey)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	require.EqualValues(t, 0, snapshot.Ledger.ActualQuota)
	require.EqualValues(t, -100, snapshot.Ledger.AppliedPostDelta)
	require.EqualValues(t, 1, snapshot.Ledger.Version)

	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
	require.Zero(t, user.UsedQuota)
	require.Zero(t, user.RequestCount)
	var channel model.Channel
	require.NoError(t, db.First(&channel, 202).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status, "plain semantic/provider failures must not be misclassified as transport")
	require.Zero(t, channel.CooldownUntil)
}

func TestOnlineExperienceWorkerPermanent401DisablesAutoBanChannelWithoutRawReason(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 206, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerOperation(t, db, "task_worker_permanent_401", model.OnlineTaskFundingSourceFree, 0)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-permanent-401",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{}, types.WithOpenAIError(types.OpenAIError{
				Message: "PRIVATE_PROMPT_SENTINEL Authorization: Bearer permanent-secret",
				Type:    "request_error",
			}, http.StatusUnauthorized)
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	var channel model.Channel
	require.NoError(t, db.First(&channel, 206).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
	require.NotContains(t, channel.OtherInfo, "PRIVATE_PROMPT_SENTINEL")
	require.NotContains(t, channel.OtherInfo, "Bearer")
	require.Equal(t, "online_image_upstream_permanent_failure", channel.GetOtherInfo()["status_reason"])
	var ability model.Ability
	require.NoError(t, db.Where("channel_id = ?", 206).First(&ability).Error)
	require.False(t, ability.Enabled)
}

func TestOnlineExperienceWorkerPermanentErrorCodeDisablesAutoBanChannel(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 207, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerOperation(t, db, "task_worker_permanent_code", model.OnlineTaskFundingSourceFree, 0)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-permanent-code",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{}, types.WithOpenAIError(types.OpenAIError{
				Message: "PRIVATE_PROMPT_SENTINEL upstream account detail",
				Type:    "request_error",
				Code:    "account_deactivated",
			}, http.StatusBadRequest)
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	var channel model.Channel
	require.NoError(t, db.First(&channel, 207).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
	require.Equal(t, "online_image_upstream_permanent_failure", channel.GetOtherInfo()["status_reason"])
	require.NotContains(t, channel.OtherInfo, "PRIVATE_PROMPT_SENTINEL")
}

func TestOnlineExperienceWorkerInvalidAPIKeyDisablesAutoBanChannel(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 210, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerOperation(t, db, "task_worker_invalid_api_key", model.OnlineTaskFundingSourceFree, 0)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-invalid-api-key",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{}, types.WithOpenAIError(types.OpenAIError{
				Message: "Authorization: Bearer invalid-key-secret raw upstream body",
				Type:    "authentication_error",
				Code:    "invalid_api_key",
			}, http.StatusBadRequest)
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	var channel model.Channel
	require.NoError(t, db.First(&channel, 210).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
	require.Equal(t, "online_image_upstream_permanent_failure", channel.GetOtherInfo()["status_reason"])
	require.NotContains(t, channel.OtherInfo, "Bearer")
	require.NotContains(t, channel.OtherInfo, "raw upstream body")
}

func TestOnlineExperienceWorkerRateLimitOnlyCoolsAutoBanChannel(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 208, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerOperation(t, db, "task_worker_rate_limit", model.OnlineTaskFundingSourceFree, 0)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-rate-limit",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{}, types.WithOpenAIError(types.OpenAIError{
				Message: "PRIVATE_PROMPT_SENTINEL rate limited raw upstream body",
				Type:    "rate_limit_error",
				Code:    "rate_limit_exceeded",
			}, http.StatusTooManyRequests)
		},
	}

	before := common.GetTimestamp()
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	var channel model.Channel
	require.NoError(t, db.First(&channel, 208).Error)
	require.Equal(t, common.ChannelStatusAutoDisabled, channel.Status)
	require.Greater(t, channel.CooldownUntil, before)
	require.Contains(t, channel.GetOtherInfo()["status_reason"], "online_image_upstream_cooldown")
	require.NotContains(t, channel.OtherInfo, "PRIVATE_PROMPT_SENTINEL")
	require.NotContains(t, channel.OtherInfo, "raw upstream body")
}

func TestOnlineExperienceWorkerAutoBanFalseLeavesChannelAndAbilityUnchanged(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	enableOnlineExperienceChannelAutoManagement(t)
	seedOnlineExperienceWorkerChannel(t, db, 209, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 209).Update("auto_ban", 0).Error)
	seedOnlineExperienceWorkerOperation(t, db, "task_worker_auto_ban_false", model.OnlineTaskFundingSourceFree, 0)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-auto-ban-false",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{}, types.WithOpenAIError(types.OpenAIError{
				Message: "PRIVATE_PROMPT_SENTINEL Authorization: Bearer untouched-secret",
				Code:    "invalid_api_key",
			}, http.StatusUnauthorized)
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)

	var channel model.Channel
	require.NoError(t, db.First(&channel, 209).Error)
	require.Equal(t, common.ChannelStatusEnabled, channel.Status)
	require.Zero(t, channel.CooldownUntil)
	require.Empty(t, channel.OtherInfo)
	var ability model.Ability
	require.NoError(t, db.Where("channel_id = ?", 209).First(&ability).Error)
	require.True(t, ability.Enabled)
}

func TestOnlineExperienceWorkerFailureRefundsSubscriptionOnce(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 203, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_subscription_failure", model.OnlineTaskFundingSourceSubscription, 75)
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-subscription-failure",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(
				errors.New("subscription upstream failed"),
				types.ErrorCodeBadResponse,
				http.StatusBadGateway,
			)
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	worked, err = worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.False(t, worked)

	var subscription model.UserSubscription
	require.NoError(t, db.Where("user_id = ?", operation.UserId).First(&subscription).Error)
	require.Zero(t, subscription.AmountUsed)
	var reservation model.SubscriptionPreConsumeRecord
	require.NoError(t, db.Where("request_id = ?", operation.TaskID).First(&reservation).Error)
	require.Equal(t, "refunded", reservation.Status)
	var ledger model.OnlineTaskBillingLedger
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&ledger).Error)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, ledger.State)
}

func TestOnlineExperienceWorkerDeletesStoredObjectWhenTerminalCASLoses(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 204, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_cas_cleanup", model.OnlineTaskFundingSourceWallet, 100)
	store := &onlineExperienceHookObjectStore{delegate: NewLocalObjectStore(t.TempDir())}
	store.afterPut = func() {
		require.NoError(t, db.Model(&model.OnlineTaskOperation{}).
			Where("task_id = ?", operation.TaskID).
			Update("lease_token", "superseded-token").Error)
	}
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-cas-cleanup",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\ncas-cleanup"), MimeType: "image/png"}, nil
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.True(t, worked)
	require.ErrorIs(t, err, ErrOnlineExperienceTaskLeaseLost)
	require.Equal(t, 1, store.deleteCount)
	require.NotEmpty(t, store.deletedKey)
	_, _, getErr := store.delegate.Get(context.Background(), store.deletedKey)
	require.Error(t, getErr)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusInProgress), snapshot.Task.Status)
	require.Equal(t, model.ArtifactStatusUploading, snapshot.Artifact.Status)
	require.Equal(t, model.OnlineTaskBillingStateReserved, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
}

func TestOnlineExperienceWorkerKeepsAcceptedGenerationWhenStorageOvershoots(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 205, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_storage_overshoot", model.OnlineTaskFundingSourceWallet, 100)
	store := &onlineExperienceHookObjectStore{delegate: NewLocalObjectStore(t.TempDir())}
	previousLimit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 1
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = previousLimit
	})
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-storage-overshoot",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nstorage-cap"), MimeType: "image/png"}, nil
		},
	}

	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Zero(t, store.deleteCount)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
	require.Equal(t, model.ArtifactStatusReady, snapshot.Artifact.Status)
	require.NotEmpty(t, snapshot.Artifact.StorageKey)
	require.Greater(t, snapshot.Artifact.SizeBytes, int64(1))
	require.Equal(t, model.OnlineTaskBillingStateSettled, snapshot.Ledger.State)
	_, _, getErr := store.delegate.Get(context.Background(), snapshot.Artifact.StorageKey)
	require.NoError(t, getErr)

	_, err = CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:   "art_blocked_after_overshoot",
		UserId:     operation.UserId,
		Type:       model.ArtifactTypeText,
		Filename:   "notes.txt",
		StorageKey: "1/art_blocked_after_overshoot/notes.txt",
		SizeBytes:  1,
		Status:     model.ArtifactStatusReady,
	})
	require.ErrorIs(t, err, ErrArtifactStorageCapExceeded)
}

func TestOnlineExperienceWorkerReclaimsExpiredClaimedButNeverExecuting(t *testing.T) {
	t.Run("claimed is safe to reclaim", func(t *testing.T) {
		db := setupOnlineExperienceWorkerDB(t)
		operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_reclaim_claimed", model.OnlineTaskFundingSourceFree, 0)
		require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).Updates(map[string]interface{}{
			"dispatch_phase":   model.OnlineTaskDispatchPhaseClaimed,
			"lease_owner":      "dead-worker",
			"lease_token":      "dead-token",
			"lease_version":    int64(1),
			"lease_expires_at": common.GetTimestamp() - 1,
			"claim_count":      1,
		}).Error)

		lease, err := ClaimOnlineExperienceTask(context.Background(), "replacement-worker", time.Minute)
		require.NoError(t, err)
		require.NotNil(t, lease)
		require.Equal(t, operation.TaskID, lease.TaskID)
		require.EqualValues(t, 2, lease.LeaseVersion)
	})

	t.Run("executing outcome stays unknown", func(t *testing.T) {
		db := setupOnlineExperienceWorkerDB(t)
		operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_no_replay_executing", model.OnlineTaskFundingSourceFree, 0)
		lease, err := ClaimOnlineExperienceTask(context.Background(), "original-worker", time.Minute)
		require.NoError(t, err)
		require.NotNil(t, lease)
		marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 999, time.Minute)
		require.NoError(t, err)
		require.True(t, marked)
		require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).
			Update("lease_expires_at", common.GetTimestamp()-1).Error)

		replacement, err := ClaimOnlineExperienceTask(context.Background(), "replacement-worker", time.Minute)
		require.NoError(t, err)
		require.Nil(t, replacement)
	})
}

func TestOnlineExperienceWorkerHeartbeatRenewsSlowExecutionLease(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 205, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_heartbeat", model.OnlineTaskFundingSourceFree, 0)
	started := make(chan struct{})
	release := make(chan struct{})
	clock := newOnlineExperienceTestClock(common.GetTimestamp())
	const leaseDuration = 3 * time.Second
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-heartbeat",
		LeaseDuration: leaseDuration,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Now:           clock.Now,
		Executor: func(ctx context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			close(started)
			select {
			case <-release:
				return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nheartbeat"), MimeType: "image/png"}, nil
			case <-ctx.Done():
				return OnlineExperienceImageExecutionResult{}, types.NewError(ctx.Err(), types.ErrorCodeDoRequestFailed)
			}
		},
	}
	type runResult struct {
		worked bool
		err    error
	}
	done := make(chan runResult, 1)
	go func() {
		worked, err := worker.RunOnce(context.Background())
		done <- runResult{worked: worked, err: err}
	}()
	<-started
	var initial model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&initial).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, initial.DispatchPhase)
	require.Equal(t, clock.Now()+int64(leaseDuration/time.Second), initial.LeaseExpiresAt)

	// Move the worker clock forward but keep the lease live. Every renewal
	// written from now on must equal exactly this instant plus the lease, so
	// the expected value is fixed instead of depending on which wall-clock
	// second the heartbeat happens to fire in.
	renewedAt := clock.Advance(2)
	expectedRenewal := renewedAt + int64(leaseDuration/time.Second)
	require.Greater(t, expectedRenewal, initial.LeaseExpiresAt)
	var current model.OnlineTaskOperation
	require.Eventually(t, func() bool {
		current = model.OnlineTaskOperation{}
		if err := db.Where("id = ?", operation.ID).First(&current).Error; err != nil {
			return false
		}
		return current.LeaseExpiresAt > initial.LeaseExpiresAt
	}, 5*time.Second, 50*time.Millisecond)
	require.Equal(t, expectedRenewal, current.LeaseExpiresAt)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, current.DispatchPhase)
	close(release)
	result := <-done
	require.NoError(t, result.err)
	require.True(t, result.worked)
	requireNoOnlineExperienceHeartbeatGoroutines(t)
	var terminal model.OnlineTaskOperation
	require.NoError(t, db.Where("id = ?", operation.ID).First(&terminal).Error)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, terminal.DispatchPhase)
	require.Zero(t, terminal.LeaseExpiresAt)
}

func TestOnlineExperienceWorkerUnavailableSelectionRequeuesThenRefundsAtClaimLimit(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_selection_retry", model.OnlineTaskFundingSourceWallet, 100)
	executorCalls := 0
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-selection-retry",
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, _ OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			executorCalls++
			return OnlineExperienceImageExecutionResult{}, nil
		},
	}

	for attempt := 1; attempt <= 3; attempt++ {
		worked, err := worker.RunOnce(context.Background())
		require.NoError(t, err)
		require.True(t, worked)
		var current model.OnlineTaskOperation
		require.NoError(t, db.Where("id = ?", operation.ID).First(&current).Error)
		require.Equal(t, attempt, current.ClaimCount)
		if attempt < 3 {
			require.Equal(t, model.OnlineTaskDispatchPhaseReady, current.DispatchPhase)
			require.Empty(t, current.LeaseToken)
			require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", operation.ID).
				Update("available_at", common.GetTimestamp()-1).Error)
		} else {
			require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, current.DispatchPhase)
			require.Equal(t, "channel_unavailable", current.ErrorCode)
		}
	}
	require.Zero(t, executorCalls)

	snapshot, err := GetOnlineExperienceTaskSnapshot(operation.UserId, operation.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	var user model.User
	require.NoError(t, db.First(&user, operation.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
}

func enableOnlineExperienceChannelAutoManagement(t *testing.T) {
	t.Helper()
	previous := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previous })
}

func setupOnlineExperienceWorkerDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Task{},
		&model.Artifact{},
		&model.OnlineTaskOperation{},
		&model.OnlineTaskPayload{},
		&model.OnlineTaskBillingLedger{},
		&model.Channel{},
		&model.Ability{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionPreConsumeRecord{},
		&model.Log{},
		&model.QuotaData{},
		&model.OnlineTaskQuotaProjection{},
	))
	t.Cleanup(func() {
		requireNoOnlineExperienceHeartbeatGoroutines(t)
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedisEnabled
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// onlineExperienceTestClock replaces the wall clock behind
// OnlineExperienceTaskWorker.Now so lease arithmetic in a test is exact and
// immune to the host clock stepping between a worker write and a test read.
type onlineExperienceTestClock struct {
	mu  sync.Mutex
	now int64
}

func newOnlineExperienceTestClock(now int64) *onlineExperienceTestClock {
	return &onlineExperienceTestClock{now: now}
}

func (c *onlineExperienceTestClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *onlineExperienceTestClock) Advance(seconds int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += seconds
	return c.now
}

func onlineExperienceHeartbeatGoroutineStacks() []byte {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, len(buf)*2)
	}
	if !bytes.Contains(buf, []byte("startLeaseHeartbeat")) {
		return nil
	}
	return buf
}

// requireNoOnlineExperienceHeartbeatGoroutines fails the test if a lease
// heartbeat started by this test is still alive. Because every test in this
// package shares the process-wide model.DB, a heartbeat that outlives its test
// would renew or expire leases against the next test's database.
func requireNoOnlineExperienceHeartbeatGoroutines(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		stacks := onlineExperienceHeartbeatGoroutineStacks()
		if stacks == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("online experience lease heartbeat goroutine outlived the test:\n%s", stacks)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func setOnlineExperienceWorkerPricingSnapshot(t *testing.T, db *gorm.DB, taskID string, snapshot OnlineExperienceTaskPricingSnapshot) {
	t.Helper()
	encoded, err := common.Marshal(snapshot)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.OnlineTaskBillingLedger{}).
		Where("task_id = ?", taskID).
		Update("pricing_snapshot_json", string(encoded)).Error)
}

func successfulOnlineExperienceTestWorker(t *testing.T, workerID string, channelID int) *OnlineExperienceTaskWorker {
	t.Helper()
	return &OnlineExperienceTaskWorker{
		WorkerID:      workerID,
		LeaseDuration: time.Minute,
		ObjectStore:   NewLocalObjectStore(t.TempDir()),
		Executor: func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			require.Equal(t, channelID, input.Channel.Id)
			return OnlineExperienceImageExecutionResult{
				Bytes:    []byte("\x89PNG\r\n\x1a\nonline-ratio-result"),
				MimeType: "image/png",
			}, nil
		},
	}
}

func seedOnlineExperienceWorkerOperation(t *testing.T, db *gorm.DB, taskID string, fundingSource string, reservedQuota int64) *model.OnlineTaskOperation {
	t.Helper()
	now := common.GetTimestamp()
	walletQuota := 1_000
	if fundingSource == model.OnlineTaskFundingSourceWallet {
		walletQuota -= int(reservedQuota)
	}
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "online-worker-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "member",
		Quota:    walletQuota,
	}).Error)
	operation := &model.OnlineTaskOperation{
		UserId:             1,
		TaskID:             taskID,
		ArtifactPublicID:   "art_" + taskID,
		IdempotencyKeyHash: strings.Repeat("a", 64),
		RequestHash:        strings.Repeat("b", 64),
		Operation:          "generate",
		Model:              "gpt-image-2",
		RoutingGroup:       "member",
		DispatchPhase:      model.OnlineTaskDispatchPhaseReady,
		AvailableAt:        now - 1,
		MaxClaims:          3,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	require.NoError(t, db.Create(operation).Error)
	require.NoError(t, db.Create(&model.Task{
		TaskID:     taskID,
		Platform:   constant.TaskPlatformOnlineImage,
		UserId:     operation.UserId,
		Group:      operation.RoutingGroup,
		Quota:      int(reservedQuota),
		Action:     operation.Operation,
		Status:     model.TaskStatusQueued,
		SubmitTime: now,
		Progress:   "0%",
		Properties: model.Properties{OriginModelName: operation.Model},
		CreatedAt:  now,
		UpdatedAt:  now,
	}).Error)
	storageKey, err := onlineExperienceImageStorageKey(operation.UserId, operation.ArtifactPublicID)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:   operation.ArtifactPublicID,
		UserId:     operation.UserId,
		TaskID:     taskID,
		Type:       model.ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   operation.ArtifactPublicID + ".png",
		StorageKey: storageKey,
		Status:     model.ArtifactStatusUploading,
		CreatedAt:  now,
		UpdatedAt:  now,
	}).Error)
	group := operation.RoutingGroup
	one := uint(1)
	payload, err := common.Marshal(dto.OnlineExperienceTaskSubmitRequest{
		Operation: operation.Operation,
		Model:     operation.Model,
		Group:     &group,
		Prompt:    "PRIVATE_PROMPT_SENTINEL",
		N:         &one,
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.OnlineTaskPayload{
		TaskID:        taskID,
		UserId:        operation.UserId,
		SchemaVersion: 1,
		PayloadJSON:   string(payload),
		CreatedAt:     now,
		UpdatedAt:     now,
	}).Error)
	var subscriptionID int
	var subscriptionRequestID string
	var subscriptionPeriodEpoch int64
	var subscriptionReserved int64
	if fundingSource == model.OnlineTaskFundingSourceSubscription {
		plan := &model.SubscriptionPlan{
			Title:            "online worker plan",
			PriceAmount:      1,
			Currency:         "USD",
			DurationUnit:     model.SubscriptionDurationMonth,
			DurationValue:    1,
			Enabled:          true,
			TotalAmount:      1_000,
			QuotaResetPeriod: model.SubscriptionResetNever,
		}
		require.NoError(t, db.Create(plan).Error)
		subscription := &model.UserSubscription{
			UserId:      operation.UserId,
			PlanId:      plan.Id,
			AmountTotal: 1_000,
			AmountUsed:  reservedQuota,
			ResetEpoch:  3,
			StartTime:   now - 60,
			EndTime:     now + 86_400,
			Status:      "active",
			Source:      "test",
		}
		require.NoError(t, db.Create(subscription).Error)
		require.NoError(t, db.Create(&model.SubscriptionPreConsumeRecord{
			RequestId:          taskID,
			UserId:             operation.UserId,
			UserSubscriptionId: subscription.Id,
			PreConsumed:        reservedQuota,
			PeriodEpoch:        subscription.ResetEpoch,
			Status:             "consumed",
		}).Error)
		subscriptionID = subscription.Id
		subscriptionRequestID = taskID
		subscriptionPeriodEpoch = subscription.ResetEpoch
		subscriptionReserved = reservedQuota
	}
	walletReserved := int64(0)
	if fundingSource == model.OnlineTaskFundingSourceWallet {
		walletReserved = reservedQuota
	}
	pricingSnapshot, err := common.Marshal(OnlineExperienceTaskPricingSnapshot{
		FreeModel:    fundingSource == model.OnlineTaskFundingSourceFree,
		UsePrice:     fundingSource != model.OnlineTaskFundingSourceFree,
		ModelPrice:   float64(reservedQuota),
		GroupRatio:   1,
		QuotaPerUnit: 1,
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{
		TaskID:                  taskID,
		UserId:                  operation.UserId,
		State:                   model.OnlineTaskBillingStateReserved,
		FundingSource:           fundingSource,
		EstimatedQuota:          reservedQuota,
		ReservedQuota:           reservedQuota,
		WalletReserved:          walletReserved,
		SubscriptionReserved:    subscriptionReserved,
		SubscriptionId:          subscriptionID,
		SubscriptionRequestId:   subscriptionRequestID,
		SubscriptionPeriodEpoch: subscriptionPeriodEpoch,
		PricingSnapshotJSON:     string(pricingSnapshot),
		CreatedAt:               now,
		UpdatedAt:               now,
	}).Error)
	return operation
}

func TestOnlineExperienceWorkerForwardsTwoReferenceImages(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 401, constant.ChannelTypeGptImage, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_two_refs", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	first := putWorkerSourceImage(t, db, store, operation.UserId, "art_ref_one", []byte("png-one"))
	second := putWorkerSourceImage(t, db, store, operation.UserId, "art_ref_two", []byte("png-two"))
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", operation.TaskID).Update("operation", constant.GptImageActionEdit).Error)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", operation.TaskID).Update("action", constant.GptImageActionEdit).Error)
	group := "member"
	one := uint(1)
	payload, err := common.Marshal(dto.OnlineExperienceTaskSubmitRequest{
		Operation:         constant.GptImageActionEdit,
		Model:             "gpt-image-2",
		Group:             &group,
		Prompt:            "edit two",
		N:                 &one,
		SourceArtifactID:  &first,
		SourceArtifactIDs: []string{second},
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.OnlineTaskPayload{}).Where("task_id = ?", operation.TaskID).Updates(map[string]any{
		"payload_json":              string(payload),
		"source_artifact_public_id": first,
	}).Error)

	var got []OnlineExperienceImageSource
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-two-refs",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			got = append([]OnlineExperienceImageSource(nil), input.Sources...)
			require.NotNil(t, input.Source)
			require.Equal(t, []byte("png-one"), input.Source.Bytes)
			return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nresult"), MimeType: "image/png"}, nil
		},
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Len(t, got, 2)
	require.Equal(t, []byte("png-one"), got[0].Bytes)
	require.Equal(t, []byte("png-two"), got[1].Bytes)
}

func TestOnlineExperienceWorkerStopsWhenSecondReferenceDisappears(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 402, constant.ChannelTypeGptImage, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_worker_missing_ref", model.OnlineTaskFundingSourceWallet, 100)
	store := NewLocalObjectStore(t.TempDir())
	first := putWorkerSourceImage(t, db, store, operation.UserId, "art_ref_keep", []byte("png-keep"))
	missing := "art_ref_gone"
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", operation.TaskID).Update("operation", constant.GptImageActionEdit).Error)
	group := "member"
	one := uint(1)
	payload, err := common.Marshal(dto.OnlineExperienceTaskSubmitRequest{
		Operation:         constant.GptImageActionEdit,
		Model:             "gpt-image-2",
		Group:             &group,
		Prompt:            "missing second",
		N:                 &one,
		SourceArtifactID:  &first,
		SourceArtifactIDs: []string{missing},
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.OnlineTaskPayload{}).Where("task_id = ?", operation.TaskID).Updates(map[string]any{
		"payload_json":              string(payload),
		"source_artifact_public_id": first,
	}).Error)

	called := false
	worker := &OnlineExperienceTaskWorker{
		WorkerID:      "worker-missing-ref",
		LeaseDuration: time.Minute,
		ObjectStore:   store,
		Executor: func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			called = true
			return OnlineExperienceImageExecutionResult{}, nil
		},
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.False(t, called)
}

func TestSelectOnlineExperienceImageChannelSkipsChannelsBelowReferenceLimit(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 501, constant.ChannelTypeChatGPTWeb, 100, nil, 0)
	seedOnlineExperienceWorkerChannel(t, db, 502, constant.ChannelTypeGptImage, 90, nil, 0)
	op := &model.OnlineTaskOperation{Operation: constant.GptImageActionEdit, Model: "gpt-image-2", RoutingGroup: "member"}
	selected, err := SelectOnlineExperienceImageChannel(context.Background(), op, nil, 1)
	require.NoError(t, err)
	require.Equal(t, 501, selected.Id)
	selected, err = SelectOnlineExperienceImageChannel(context.Background(), op, nil, 5)
	require.NoError(t, err)
	require.Equal(t, 502, selected.Id)
}

func putWorkerSourceImage(t *testing.T, db *gorm.DB, store ObjectStore, userID int, publicID string, data []byte) string {
	t.Helper()
	key, err := BuildArtifactStorageKey(userID, publicID, "source.png")
	require.NoError(t, err)
	stored, err := store.Put(context.Background(), key, bytes.NewReader(data), "image/png")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID:   publicID,
		UserId:     userID,
		Type:       model.ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   publicID + ".png",
		StorageKey: stored.Key,
		SizeBytes:  int64(len(data)),
		Status:     model.ArtifactStatusReady,
	}).Error)
	return publicID
}

func seedOnlineExperienceWorkerChannel(t *testing.T, db *gorm.DB, id int, channelType int, priority int64, setting []byte, cooldownUntil int64) {
	t.Helper()
	weight := uint(10)
	autoBan := 1
	settingString := string(setting)
	channel := &model.Channel{
		Id:            id,
		Type:          channelType,
		Key:           "test-key",
		Status:        common.ChannelStatusEnabled,
		Name:          fmt.Sprintf("online-worker-%d", id),
		Weight:        &weight,
		Models:        "gpt-image-2",
		Group:         "member",
		Priority:      &priority,
		AutoBan:       &autoBan,
		CooldownUntil: cooldownUntil,
	}
	if setting != nil {
		channel.Setting = &settingString
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "member",
		Model:     "gpt-image-2",
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

type onlineExperienceHookObjectStore struct {
	delegate    ObjectStore
	afterPut    func()
	deleteCount int
	deletedKey  string
}

func (s *onlineExperienceHookObjectStore) Put(ctx context.Context, key string, reader io.Reader, contentType string) (StoredObject, error) {
	stored, err := s.delegate.Put(ctx, key, reader, contentType)
	if err == nil && s.afterPut != nil {
		s.afterPut()
	}
	return stored, err
}

func (s *onlineExperienceHookObjectStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	return s.delegate.Get(ctx, key)
}

func (s *onlineExperienceHookObjectStore) Delete(ctx context.Context, key string) error {
	s.deleteCount++
	s.deletedKey = key
	return s.delegate.Delete(ctx, key)
}

func (s *onlineExperienceHookObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return s.delegate.SignedURL(ctx, key, ttl)
}

func TestOnlineGenerateDoesNotLoadOrRouteOnLineageImage(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 601, constant.ChannelTypeGptImage, 100, nil, 0)
	operation := seedOnlineExperienceWorkerOperation(t, db, "task_lineage_only", model.OnlineTaskFundingSourceWallet, 100)
	var payload model.OnlineTaskPayload
	require.NoError(t, db.Where("task_id = ?", operation.TaskID).First(&payload).Error)
	var request dto.OnlineExperienceTaskSubmitRequest
	require.NoError(t, common.UnmarshalJsonStr(payload.PayloadJSON, &request))
	parent := "art_deleted_after_submit"
	request.SourceArtifactID = &parent
	body, err := common.Marshal(request)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.OnlineTaskPayload{}).Where("task_id = ?", operation.TaskID).Updates(map[string]any{"payload_json": string(body), "source_artifact_public_id": parent}).Error)
	called := false
	worker := &OnlineExperienceTaskWorker{WorkerID: "lineage-worker", LeaseDuration: time.Minute, ObjectStore: NewLocalObjectStore(t.TempDir()), Executor: func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		called = true
		require.Empty(t, input.Sources)
		require.Nil(t, input.Source)
		return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nresult"), MimeType: "image/png"}, nil
	}}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.True(t, called)
}
