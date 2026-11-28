package service

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type onlineImageRecoveryFixture struct {
	db        *gorm.DB
	operation *model.OnlineTaskOperation
	worker    *OnlineExperienceTaskWorker
	store     ObjectStore
	creates   int
	puts      int
}

func newOnlineImageRecoveryFixture(t *testing.T) *onlineImageRecoveryFixture {
	t.Helper()
	db := setupOnlineExperienceWorkerDB(t)
	require.NoError(t, db.AutoMigrate(&model.VideoPoll{}))
	oldMemoryCache, oldConsume := common.MemoryCacheEnabled, common.LogConsumeEnabled
	common.MemoryCacheEnabled, common.LogConsumeEnabled = false, true
	t.Cleanup(func() { common.MemoryCacheEnabled, common.LogConsumeEnabled = oldMemoryCache, oldConsume })
	f := &onlineImageRecoveryFixture{db: db}
	f.operation = seedOnlineExperienceWorkerOperation(t, db, "online-original-image", model.OnlineTaskFundingSourceWallet, 100)
	seedOnlineExperienceWorkerChannel(t, db, 910, constant.ChannelTypeTencent, 100, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 910).Updates(map[string]any{
		"key": "vod|123|synthetic-id|synthetic-secret", "base_url": "https://vod.example.invalid",
		"model_mapping": `{"gpt-image-2":"vod/OG/image2"}`,
	}).Error)
	f.store = &onlineExperienceHookObjectStore{
		delegate: NewLocalObjectStore(t.TempDir()),
		afterPut: func() { f.puts++ },
	}
	t.Cleanup(SetArtifactObjectStoreForTest(f.store))
	f.worker = &OnlineExperienceTaskWorker{
		WorkerID: "original-image-worker", LeaseDuration: time.Minute, ObjectStore: f.store,
		Executor: func(ctx context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			f.accept(t, ctx, input)
			return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(
				NewOnlineImageResultUnknownError(SyncImageUpstreamIdentity{TaskID: "accepted-original-task", RequestID: "accepted-original-request"}, errors.New("synthetic interrupted query")),
				types.ErrorCode(OnlineImageResultUnknownCode), 502, types.ErrOptionWithSkipRetry(),
			)
		},
	}
	oldResume := ResumeSyncImage
	t.Cleanup(func() { ResumeSyncImage = oldResume })
	return f
}

func (f *onlineImageRecoveryFixture) accept(t *testing.T, ctx context.Context, input OnlineExperienceImageExecutionInput) {
	t.Helper()
	f.creates++
	require.Equal(t, f.operation.TaskID, input.TaskID)
	require.Equal(t, 910, input.Channel.Id)
	// These are the provider acceptance boundary's real persistence operations;
	// generation and DescribeTaskDetail themselves are synthetic seams.
	require.NoError(t, PrepareOnlineImageRecovery(ctx, input.TaskID, input.UserID, model.ImageRecovery{
		BaseURL: "https://vod.example.invalid", CredentialFingerprint: "synthetic-account-fingerprint",
		SubAppID: 123, ModelName: "OG", OutputCount: 1,
	}))
	require.NoError(t, persistOnlineImageIdentity(ctx, input.TaskID, input.UserID, SyncImageUpstreamIdentity{
		TaskID: "accepted-original-task", RequestID: "accepted-original-request",
	}))
}

func (f *onlineImageRecoveryFixture) snapshot(t *testing.T) *OnlineExperienceTaskSnapshot {
	t.Helper()
	snapshot, err := GetOnlineExperienceTaskSnapshot(f.operation.UserId, f.operation.TaskID)
	require.NoError(t, err)
	return snapshot
}

func (f *onlineImageRecoveryFixture) startUnknown(t *testing.T) {
	t.Helper()
	worked, err := f.worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 1, f.creates, "the VOD route must reach the provider acceptance seam")
	f.requireReserved(t)
}

func (f *onlineImageRecoveryFixture) requireReserved(t *testing.T) {
	t.Helper()
	snapshot := f.snapshot(t)
	require.Equal(t, model.OnlineTaskDispatchPhaseImageRecovery, snapshot.Operation.DispatchPhase)
	require.Equal(t, model.TaskStatus(model.TaskStatusInProgress), snapshot.Task.Status)
	require.Equal(t, "accepted-original-task", snapshot.Task.PrivateData.UpstreamTaskID)
	require.Equal(t, model.OnlineTaskBillingStateReserved, snapshot.Ledger.State)
	require.EqualValues(t, 100, snapshot.Ledger.ReservedQuota)
	require.EqualValues(t, 100, snapshot.Ledger.WalletReserved)
	require.Zero(t, snapshot.Ledger.ActualQuota)
	require.Zero(t, snapshot.Ledger.Version)
	require.Equal(t, model.ArtifactStatusUploading, snapshot.Artifact.Status)
	var user model.User
	require.NoError(t, f.db.First(&user, f.operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
	require.Equal(t, 1, f.creates)
	require.Zero(t, f.puts)
}

func (f *onlineImageRecoveryFixture) requireNoReplay(t *testing.T) {
	t.Helper()
	restartedWorker := &OnlineExperienceTaskWorker{
		WorkerID: "replacement-process-worker", LeaseDuration: time.Minute,
		Executor: func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			f.creates++
			return OnlineExperienceImageExecutionResult{}, types.NewError(errors.New("unexpected second generation"), types.ErrorCodeBadResponse)
		},
	}
	worked, err := restartedWorker.RunOnce(context.Background())
	require.NoError(t, err)
	require.False(t, worked)
	require.Equal(t, 1, f.creates)
}

func (f *onlineImageRecoveryFixture) poll(t *testing.T) error {
	t.Helper()
	// Reload all durable state instead of retaining the original worker's Task.
	task := f.snapshot(t).Task
	var channel model.Channel
	require.NoError(t, f.db.First(&channel, 910).Error)
	return PollSyncImage(context.Background(), task, &channel)
}

func onlineRecoveryImageResponse(t *testing.T) ([]byte, []byte) {
	t.Helper()
	png := testSyncImagePNG(t)
	body, err := common.Marshal(dto.ImageResponse{Data: []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(png)}}})
	require.NoError(t, err)
	return body, png
}

func (f *onlineImageRecoveryFixture) requireSettledOnce(t *testing.T, png []byte) {
	t.Helper()
	snapshot := f.snapshot(t)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
	require.Equal(t, model.OnlineTaskBillingStateSettled, snapshot.Ledger.State)
	require.EqualValues(t, 100, snapshot.Ledger.ActualQuota)
	require.EqualValues(t, 1, snapshot.Ledger.Version)
	require.Equal(t, model.ArtifactStatusReady, snapshot.Artifact.Status)
	require.Equal(t, f.operation.ArtifactPublicID, snapshot.Artifact.PublicID)
	reader, _, err := f.store.Get(context.Background(), snapshot.Artifact.StorageKey)
	require.NoError(t, err)
	saved, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, png, saved)
	var user model.User
	require.NoError(t, f.db.First(&user, f.operation.UserId).Error)
	require.Equal(t, 900, user.Quota)
	require.Equal(t, 100, user.UsedQuota)
	require.Equal(t, 1, user.RequestCount)
	for _, row := range []any{&model.Task{}, &model.Artifact{}, &model.OnlineTaskBillingLedger{}} {
		var count int64
		require.NoError(t, f.db.Model(row).Count(&count).Error)
		require.EqualValues(t, 1, count)
	}
	var logs int64
	require.NoError(t, f.db.Model(&model.Log{}).Where("type = ? AND request_id = ?", model.LogTypeConsume, f.operation.TaskID).Count(&logs).Error)
	require.EqualValues(t, 1, logs)
	require.Equal(t, 1, f.creates)
	require.Equal(t, 1, f.puts)
}

func TestOnlineImageRecoveryUnknownQueryErrorsAndLateSuccessSettleOriginalOnce(t *testing.T) {
	f := newOnlineImageRecoveryFixture(t)
	f.startUnknown(t)
	f.requireNoReplay(t)
	body, png := onlineRecoveryImageResponse(t)
	queries := 0
	ResumeSyncImage = func(_ context.Context, task *model.Task, channel *model.Channel) ([]byte, *types.NewAPIError, error) {
		queries++
		require.Equal(t, f.operation.TaskID, task.TaskID)
		require.Equal(t, "accepted-original-task", task.PrivateData.UpstreamTaskID)
		require.Equal(t, "synthetic-account-fingerprint", task.PrivateData.ImageRecovery.CredentialFingerprint)
		require.Equal(t, 910, channel.Id)
		switch queries {
		case 1:
			return nil, nil, errors.New("synthetic DescribeTaskDetail transport failure")
		case 2:
			return nil, nil, nil // The provider still reports a non-terminal task.
		default:
			return body, nil, nil
		}
	}
	require.ErrorContains(t, f.poll(t), "transport failure")
	f.requireReserved(t)
	require.NoError(t, f.poll(t))
	f.requireReserved(t)
	f.requireNoReplay(t)
	require.NoError(t, f.poll(t))
	f.requireSettledOnce(t, png)
	require.NoError(t, f.poll(t))
	_, err := ReconcileStaleOnlineExperienceTasks(context.Background(), common.GetTimestamp()+1, 10)
	require.NoError(t, err)
	f.requireSettledOnce(t, png)
	require.Equal(t, 3, queries)
}

func TestOnlineImageRecoveryRestartQueriesAcceptedIdentityWithoutNewGeneration(t *testing.T) {
	f := newOnlineImageRecoveryFixture(t)
	f.worker.Executor = func(ctx context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		f.accept(t, ctx, input)
		panic("synthetic process loss after provider acceptance")
	}
	require.Panics(t, func() { _, _ = f.worker.RunOnce(context.Background()) })
	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), common.GetTimestamp()+1, 10)
	require.NoError(t, err)
	require.Zero(t, result.StaleExecutingFailed)
	f.requireReserved(t)
	f.requireNoReplay(t)
	body, png := onlineRecoveryImageResponse(t)
	queries := 0
	ResumeSyncImage = func(_ context.Context, task *model.Task, _ *model.Channel) ([]byte, *types.NewAPIError, error) {
		queries++
		require.Equal(t, "accepted-original-task", task.PrivateData.UpstreamTaskID)
		return body, nil, nil
	}
	require.NoError(t, f.poll(t))
	require.NoError(t, f.poll(t))
	f.requireSettledOnce(t, png)
	require.Equal(t, 1, queries)
}

func TestOnlineImageRecoveryAuthoritativeFailureRefundsOriginalLedgerOnce(t *testing.T) {
	f := newOnlineImageRecoveryFixture(t)
	f.startUnknown(t)
	queries := 0
	ResumeSyncImage = func(context.Context, *model.Task, *model.Channel) ([]byte, *types.NewAPIError, error) {
		queries++
		return nil, types.NewErrorWithStatusCode(errors.New("synthetic provider terminal failure"), types.ErrorCodeBadResponse, 422), nil
	}
	require.NoError(t, f.poll(t))
	require.NoError(t, f.poll(t))
	_, err := ReconcileStaleOnlineExperienceTasks(context.Background(), common.GetTimestamp()+1, 10)
	require.NoError(t, err)
	snapshot := f.snapshot(t)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	require.EqualValues(t, 1, snapshot.Ledger.Version)
	require.Zero(t, snapshot.Ledger.ActualQuota)
	var user model.User
	require.NoError(t, f.db.First(&user, 1).Error)
	require.Equal(t, 1000, user.Quota)
	require.Equal(t, 1, queries)
	require.Equal(t, 1, f.creates)
	require.Zero(t, f.puts)
}

func TestOnlineImageRecoveryCanBeCancelledWithoutQueryOrDoubleRefund(t *testing.T) {
	f := newOnlineImageRecoveryFixture(t)
	f.startUnknown(t)
	queries := 0
	ResumeSyncImage = func(context.Context, *model.Task, *model.Channel) ([]byte, *types.NewAPIError, error) {
		queries++
		return nil, nil, errors.New("cancelled task must not be queried")
	}
	for i := 0; i < 2; i++ {
		snapshot, err := CancelOnlineExperienceTask(context.Background(), f.operation.UserId, f.operation.TaskID)
		require.NoError(t, err)
		require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
		require.Equal(t, onlineExperienceErrorCancelled, snapshot.Operation.ErrorCode)
		require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
		require.EqualValues(t, 1, snapshot.Ledger.Version)
	}
	require.NoError(t, f.poll(t))
	f.requireNoReplay(t)
	var user model.User
	require.NoError(t, f.db.First(&user, 1).Error)
	require.Equal(t, 1000, user.Quota)
	require.Zero(t, queries)
	require.Zero(t, f.puts)
}

func TestOnlineImageRecoverySafeRejectionClearsSnapshotBeforeOrdinaryOpenAI(t *testing.T) {
	f := newOnlineImageRecoveryFixture(t)
	seedOnlineExperienceWorkerChannel(t, f.db, 911, constant.ChannelTypeOpenAI, 90, nil, 0)
	var channels []int
	f.worker.Executor = func(ctx context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		channels = append(channels, input.Channel.Id)
		if input.Channel.Id == 910 {
			require.NoError(t, PrepareOnlineImageRecovery(ctx, input.TaskID, input.UserID, model.ImageRecovery{OutputCount: 1, ModelName: "OG"}))
			return OnlineExperienceImageExecutionResult{}, types.NewError(
				&OnlineExperienceSafeChannelRetryError{Cause: errors.New("synthetic proven rejection before acceptance")}, types.ErrorCodeConvertRequestFailed,
			)
		}
		require.Equal(t, constant.ChannelTypeOpenAI, input.Channel.Type)
		// An ordinary provider's storage failure must retain its existing terminal
		// handling. A stale Tencent snapshot would incorrectly capture it for polling.
		return OnlineExperienceImageExecutionResult{}, nil
	}
	worked, err := f.worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	snapshot := f.snapshot(t)
	require.Equal(t, model.OnlineTaskDispatchPhaseReady, snapshot.Operation.DispatchPhase)
	require.Equal(t, model.OnlineTaskBillingStateReserved, snapshot.Ledger.State)
	require.Zero(t, snapshot.Ledger.Version)
	require.Nil(t, snapshot.Task.PrivateData.ImageRecovery)
	require.Empty(t, snapshot.Task.PrivateData.UpstreamTaskID)
	require.Empty(t, snapshot.Task.PrivateData.UpstreamRequestID)
	var poll model.VideoPoll
	require.NoError(t, f.db.Where("task_id = ?", snapshot.Task.ID).First(&poll).Error)
	require.False(t, poll.Active)
	worked, err = f.worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	snapshot = f.snapshot(t)
	require.Equal(t, []int{910, 911}, channels)
	require.Equal(t, model.OnlineTaskDispatchPhaseTerminal, snapshot.Operation.DispatchPhase)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
	require.Nil(t, snapshot.Task.PrivateData.ImageRecovery)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	require.EqualValues(t, 1, snapshot.Ledger.Version)
	var user model.User
	require.NoError(t, f.db.First(&user, 1).Error)
	require.Equal(t, 1000, user.Quota)
}

func TestOnlineImageRecoveryWithCOSImageTransferEnabledStoresBytesDirectly(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	f := newOnlineImageRecoveryFixture(t)
	f.startUnknown(t)
	body, png := onlineRecoveryImageResponse(t)
	ResumeSyncImage = func(_ context.Context, task *model.Task, _ *model.Channel) ([]byte, *types.NewAPIError, error) {
		require.Equal(t, "accepted-original-task", task.PrivateData.UpstreamTaskID)
		return body, nil, nil
	}
	require.NoError(t, f.poll(t))
	f.requireSettledOnce(t, png)
}
