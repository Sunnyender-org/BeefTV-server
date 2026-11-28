package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func pendingOnlineVideo(t *testing.T) *OnlineExperienceTaskSubmitResult {
	t.Helper()
	db := setupOnlineExperienceVideoSubmitDB(t)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "queued-video-owner", Quota: 5000}).Error)
	result, err := SubmitOnlineExperienceVideoTask(OnlineExperienceVideoSubmitCommand{UserID: 1, WalletMarket: model.WalletMarketGlobal, IdempotencyKey: "queued-video-review-0001", Request: dto.OnlineExperienceTaskSubmitRequest{Operation: constant.TaskActionText2Video, Model: "sd2.5", Group: common.GetPointer("member"), Prompt: "queued prompt"}})
	require.NoError(t, err)
	return result
}

func TestOnlineVideoPendingSurvivesRestartWithoutRequestContext(t *testing.T) {
	result := pendingOnlineVideo(t)
	var calls int
	dispatch := func(ctx context.Context, snapshot *OnlineExperienceTaskSnapshot, request dto.OnlineExperienceTaskSubmitRequest) error {
		calls++
		require.Equal(t, "queued prompt", request.Prompt)
		require.Equal(t, model.WalletMarketGlobal, snapshot.Task.PrivateData.WalletMarket)
		return model.DB.Model(&model.Task{}).Where("id = ?", snapshot.Task.ID).Update("status", model.TaskStatusNotStart).Error
	}
	worked, err := RunOnlineVideoDispatchOnce(context.Background(), "fresh-process", time.Minute, dispatch)
	require.NoError(t, err)
	require.True(t, worked)
	worked, err = RunOnlineVideoDispatchOnce(context.Background(), "another-process", time.Minute, dispatch)
	require.NoError(t, err)
	require.False(t, worked)
	require.Equal(t, 1, calls)
	snapshot, err := GetOnlineExperienceTaskSnapshot(1, result.Task.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.OnlineTaskDispatchPhaseLinked, snapshot.Operation.DispatchPhase)
}

func TestOnlineVideoConcurrentClaimsHaveOneOwnerAndStaleClaimCannotDispatch(t *testing.T) {
	pendingOnlineVideo(t)
	var winners atomic.Int32
	var owned *model.OnlineTaskOperation
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			op, err := claimOnlineVideoDispatch(context.Background(), "concurrent", time.Second, 100)
			require.NoError(t, err)
			if op != nil {
				winners.Add(1)
				mu.Lock()
				owned = op
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), winners.Load())
	replacement, err := claimOnlineVideoDispatch(context.Background(), "restarted", time.Minute, 102)
	require.NoError(t, err)
	require.NotNil(t, replacement)
	require.ErrorIs(t, beginOnlineVideoDispatch(context.Background(), owned, 102), ErrOnlineExperienceTaskLeaseLost)
	require.NoError(t, beginOnlineVideoDispatch(context.Background(), replacement, 102))
	reclaimed, err := claimOnlineVideoDispatch(context.Background(), "never-replay", time.Minute, 99999)
	require.NoError(t, err)
	require.Nil(t, reclaimed)
}

func TestOnlineVideoCrashAfterDispatchIsUnknownNeverResentOrRefunded(t *testing.T) {
	result := pendingOnlineVideo(t)
	op, err := claimOnlineVideoDispatch(context.Background(), "crashed", time.Minute, 100)
	require.NoError(t, err)
	require.NoError(t, beginOnlineVideoDispatch(context.Background(), op, 100))
	private := model.TaskPrivateData{WalletMarket: model.WalletMarketGlobal, VideoSubmissionID: result.Task.TaskID, VideoDispatchStarted: true, WalletPreConsumed: 1000}
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", result.Task.ID).Updates(map[string]any{"status": model.TaskStatusSubmitting, "submit_time": 100, "quota": 1000, "private_data": private}).Error)
	require.NoError(t, recoverOnlineVideoDispatches(context.Background(), 1000))
	snapshot, err := GetOnlineExperienceTaskSnapshot(1, result.Task.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusReconciling, snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskDispatchPhaseVideoUnknown, snapshot.Operation.DispatchPhase)
	require.Equal(t, 1000, snapshot.Task.Quota)
	worked, err := RunOnlineVideoDispatchOnce(context.Background(), "restart", time.Minute, func(context.Context, *OnlineExperienceTaskSnapshot, dto.OnlineExperienceTaskSubmitRequest) error {
		t.Fatal("unknown submission replayed")
		return nil
	})
	require.NoError(t, err)
	require.False(t, worked)
}

func TestOnlineVideoCrashBeforeFundingConvergesWithoutCallingProvider(t *testing.T) {
	result := pendingOnlineVideo(t)
	op, err := claimOnlineVideoDispatch(context.Background(), "crashed", time.Minute, 100)
	require.NoError(t, err)
	require.NoError(t, beginOnlineVideoDispatch(context.Background(), op, 100))
	require.NoError(t, recoverOnlineVideoDispatches(context.Background(), 1000))
	snapshot, err := GetOnlineExperienceTaskSnapshot(1, result.Task.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
	var owner model.User
	require.NoError(t, model.DB.First(&owner, 1).Error)
	require.Equal(t, 5000, owner.Quota)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
}

func TestOnlineVideoPendingIsInvisibleToProviderPollers(t *testing.T) {
	result := pendingOnlineVideo(t)
	require.Equal(t, constant.TaskPlatform(constant.TaskPlatformOnlineVideoPending), result.Task.Platform)
	require.Empty(t, model.GetAllUnFinishSyncTasks(100))
	last, err := model.DiscoverVideoPolls(context.Background(), 0, 100)
	require.NoError(t, err)
	require.Zero(t, last)
}

func TestOnlineVideoDurableSendRemainsLinkedWhileDispatcherWaits(t *testing.T) {
	result := pendingOnlineVideo(t)
	op, err := claimOnlineVideoDispatch(context.Background(), "worker", time.Minute, 100)
	require.NoError(t, err)
	require.NoError(t, beginOnlineVideoDispatch(context.Background(), op, 100))
	private := model.TaskPrivateData{WalletMarket: model.WalletMarketGlobal, VideoSubmissionID: result.Task.TaskID, WalletPreConsumed: 1000}
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", result.Task.ID).Updates(map[string]any{"status": model.TaskStatusSubmitting, "quota": 1000, "submit_time": 100, "private_data": private}).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmitPlan{TaskID: result.Task.ID, SubmissionID: result.Task.TaskID, CreatedAt: 100}).Error)
	require.NoError(t, recoverOnlineVideoDispatches(context.Background(), 1000))
	snapshot, err := GetOnlineExperienceTaskSnapshot(1, result.Task.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSubmitting, snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskDispatchPhaseLinked, snapshot.Operation.DispatchPhase)
	require.Equal(t, 1000, snapshot.Task.Quota)
	require.False(t, snapshot.Task.PrivateData.VideoDispatchStarted)
}
