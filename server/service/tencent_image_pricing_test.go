package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTencentImageWorkerFreezesPriceAndRefundsFailureWithoutReplay(t *testing.T) {
	for _, outcome := range []string{"success", "failure", "unknown", "timeout"} {
		fail, unknown := outcome != "success", outcome == "unknown"
		t.Run(outcome, func(t *testing.T) {
			db := setupOnlineExperienceWorkerDB(t)
			op := seedOnlineExperienceWorkerOperation(t, db, "task-tencent-frozen", model.OnlineTaskFundingSourceWallet, 150000)
			const name = "tencent-og-image2.5-flare"
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 1000000).Error)
			require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", op.TaskID).Update("model", name).Error)
			payload, err := common.Marshal(dto.OnlineExperienceTaskSubmitRequest{Model: name, Operation: "generate", Prompt: "test", N: common.GetPointer(uint(1)), Size: common.GetPointer("1K"), Quality: common.GetPointer("medium")})
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.OnlineTaskPayload{}).Where("task_id = ?", op.TaskID).Update("payload_json", string(payload)).Error)
			mapping := `{"tencent-og-image2.5-flare":"vod/OG/image2.5_flare"}`
			require.NoError(t, db.Create(&model.Channel{Id: 910, Type: constant.ChannelTypeTencent, Key: "vod|123|fixture|fixture", Models: name, Group: "member", Status: common.ChannelStatusEnabled, ModelMapping: &mapping}).Error)
			require.NoError(t, db.Create(&model.Ability{ChannelId: 910, Model: name, Group: "member", Enabled: true}).Error)
			setOnlineExperienceWorkerPricingSnapshot(t, db, op.TaskID, OnlineExperienceTaskPricingSnapshot{UsePrice: true, ModelPrice: .2, GroupRatio: 1, QuotaPerUnit: common.QuotaPerUnit, ImagePricing: &types.ImagePricing{Model: name, Quality: "medium", Size: "1024x1024", Resolution: "1K", OutputCount: 1, OutputPrice: .2}})
			calls := 0
			identityWrites := 0
			if unknown {
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("tencent_fail_first_identity", func(tx *gorm.DB) {
					if values, ok := tx.Statement.Dest.(map[string]interface{}); ok && tx.Statement.Table == "tasks" {
						if _, ok := values["private_data"]; ok {
							identityWrites++
							if identityWrites == 1 {
								tx.AddError(errors.New("fixture identity write failed"))
							}
						}
					}
				}))
			}
			worker := &OnlineExperienceTaskWorker{WorkerID: "tencent-worker", LeaseDuration: time.Minute, ObjectStore: NewLocalObjectStore(t.TempDir()), Executor: func(execCtx context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
				calls++
				require.NotNil(t, input.Pricing)
				require.Equal(t, .2, input.Pricing.ModelPrice)
				require.Equal(t, "medium", input.Pricing.ImagePricing.Quality)
				if unknown {
					id := SyncImageUpstreamIdentity{TaskID: "original-provider-task", RequestID: "original-provider-request"}
					require.Error(t, persistOnlineImageIdentity(execCtx, input.TaskID, input.UserID, id))
					return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(NewOnlineImageResultUnknownError(id, errors.New("PRIVATE_PROVIDER_SENTINEL")), types.ErrorCode(OnlineImageResultUnknownCode), 502, types.ErrOptionWithSkipRetry())
				}
				if outcome == "timeout" {
					require.NoError(t, persistOnlineImageIdentity(execCtx, input.TaskID, input.UserID, SyncImageUpstreamIdentity{TaskID: "original-provider-task", RequestID: "original-provider-request"}))
					<-execCtx.Done()
					return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(execCtx.Err(), types.ErrorCodeDoRequestFailed, 502)
				}
				if fail {
					return OnlineExperienceImageExecutionResult{}, types.NewErrorWithStatusCode(errors.New("fixture upstream rejection"), types.ErrorCodeBadResponse, 400, types.ErrOptionWithSkipRetry())
				}
				return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nfixture"), MimeType: "image/png", Usage: dto.Usage{PromptTokens: 1, TotalTokens: 1}}, nil
			}}
			if outcome == "timeout" {
				worker.ExecutionTimeout = 100 * time.Millisecond
			}
			worked, err := worker.RunOnce(context.Background())
			require.NoError(t, err)
			require.True(t, worked)
			snapshot, err := GetOnlineExperienceTaskSnapshot(1, op.TaskID)
			require.NoError(t, err)
			wantQuota := 100000
			if fail {
				wantQuota = 0
				require.Equal(t, model.TaskStatus(model.TaskStatusFailure), snapshot.Task.Status)
			} else {
				require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
			}
			require.EqualValues(t, wantQuota, snapshot.Ledger.ActualQuota)
			if unknown || outcome == "timeout" {
				require.Equal(t, OnlineImageResultUnknownCode, snapshot.Operation.ErrorCode)
				require.Contains(t, snapshot.Operation.ErrorMessage, "请勿重复提交")
				require.Contains(t, snapshot.Operation.ErrorMessage, "original-provider-task")
				require.Equal(t, "original-provider-task", snapshot.Task.PrivateData.UpstreamTaskID)
				require.Equal(t, "original-provider-request", snapshot.Task.PrivateData.UpstreamRequestID)
				require.NotContains(t, snapshot.Operation.ErrorMessage, "PRIVATE_PROVIDER_SENTINEL")
				if unknown {
					require.GreaterOrEqual(t, identityWrites, 2)
				}
			}
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			require.Equal(t, 1150000-wantQuota, user.Quota)
			worked, err = worker.RunOnce(context.Background())
			require.NoError(t, err)
			require.False(t, worked)
			require.Equal(t, 1, calls)
		})
	}
}

func TestTencentImageIdentityPreservesPrivateDataAndRejectsWrongOwner(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	task := &model.Task{TaskID: "online-identity", UserId: 1, PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise, FundingRequestID: "original-funding"}}
	require.NoError(t, db.Create(task).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/", nil)
	ObserveOnlineImageIdentity(ctx, task.TaskID, 1)
	require.NoError(t, SetSyncImageUpstreamIdentity(ctx, "original-upstream-task", "original-request"))
	var got model.Task
	require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&got).Error)
	require.Equal(t, "original-upstream-task", got.PrivateData.UpstreamTaskID)
	require.Equal(t, "original-request", got.PrivateData.UpstreamRequestID)
	require.Equal(t, model.WalletMarketEnterprise, got.PrivateData.WalletMarket)
	require.Equal(t, "original-funding", got.PrivateData.FundingRequestID)
	ObserveOnlineImageIdentity(ctx, task.TaskID, 2)
	require.Error(t, SetSyncImageUpstreamIdentity(ctx, "other-task", "other-request"))
}

func TestTencentImageRestartRecoveryPreservesUnknownIdentityAndRefundsOnce(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	op := seedOnlineExperienceWorkerOperation(t, db, "task-tencent-restart", model.OnlineTaskFundingSourceWallet, 100)
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", op.ID).Update("model", "tencent-og-image2.5-flare").Error)
	lease, err := ClaimOnlineExperienceTask(context.Background(), "dead-tencent-worker", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, lease)
	marked, err := MarkOnlineExperienceTaskExecuting(context.Background(), lease, 910, time.Minute)
	require.NoError(t, err)
	require.True(t, marked)
	require.NoError(t, persistOnlineImageIdentity(context.Background(), op.TaskID, op.UserId, SyncImageUpstreamIdentity{TaskID: "original-provider-task", RequestID: "original-provider-request"}))
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("id = ?", op.ID).Update("lease_expires_at", now-1).Error)
	restoreStore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	t.Cleanup(restoreStore)

	result, err := ReconcileStaleOnlineExperienceTasks(context.Background(), now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, result.StaleExecutingFailed)
	snapshot, err := GetOnlineExperienceTaskSnapshot(op.UserId, op.TaskID)
	require.NoError(t, err)
	require.Equal(t, OnlineImageResultUnknownCode, snapshot.Operation.ErrorCode)
	require.Contains(t, snapshot.Operation.ErrorMessage, "请勿重复提交")
	require.Contains(t, snapshot.Operation.ErrorMessage, "original-provider-task")
	require.Equal(t, "original-provider-task", snapshot.Task.PrivateData.UpstreamTaskID)
	require.Equal(t, "original-provider-request", snapshot.Task.PrivateData.UpstreamRequestID)
	require.Equal(t, model.OnlineTaskBillingStateRefunded, snapshot.Ledger.State)
	require.EqualValues(t, 1, snapshot.Ledger.Version)

	result, err = ReconcileStaleOnlineExperienceTasks(context.Background(), now+1, 10)
	require.NoError(t, err)
	require.Zero(t, result.StaleExecutingFailed)
	recovered, err := ClaimOnlineExperienceTask(context.Background(), "new-tencent-worker", time.Minute)
	require.NoError(t, err)
	require.Nil(t, recovered, "an already submitted Tencent generation must never be replayed")
	var user model.User
	require.NoError(t, db.First(&user, op.UserId).Error)
	require.Equal(t, 1_000, user.Quota)
	snapshot, err = GetOnlineExperienceTaskSnapshot(op.UserId, op.TaskID)
	require.NoError(t, err)
	require.EqualValues(t, 1, snapshot.Ledger.Version)
}

func TestTencentImageQuoteAndSettlementChargeReferencesOnce(t *testing.T) {
	for _, n := range []float64{1, 2, 8} {
		p := types.PriceData{UsePrice: true, ModelPrice: 1.1, OtherRatios: map[string]float64{"n": n}, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}, ImagePricing: &types.ImagePricing{Model: "tencent-og-image2.5-flare", Quality: "high", Size: "2048x2048", Resolution: "2K", ReferenceCount: 3, ReferencePrice: 0.2}}
		want := common.QuotaFromFloat((1.1*n + 0.6) * common.QuotaPerUnit)
		ctx, _ := gin.CreateTestContext(nil)
		info := &relaycommon.RelayInfo{OriginModelName: p.ImagePricing.Model, StartTime: time.Now(), PriceData: p}
		usage := dto.Usage{PromptTokens: 1, TotalTokens: 1}
		require.Equal(t, want, calculateTextQuotaSummary(ctx, info, &usage).Quota)
		frozen := NewOnlineExperienceTaskPricingSnapshot(p)
		actual, err := calculateOnlineExperienceImageActualQuota(frozen, usage)
		require.NoError(t, err)
		require.EqualValues(t, want, actual)
		quote, approximate, err := OnlineExperienceImageReservationEstimate(p)
		require.NoError(t, err)
		require.False(t, approximate)
		require.EqualValues(t, want, quote)
		p.ImagePricing.ReferencePrice = 99
		require.Equal(t, .2, frozen.ImagePricing.ReferencePrice, "snapshot must not share mutable pricing")
	}
}
